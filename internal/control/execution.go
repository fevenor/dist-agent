package control

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func inheritSelection(base, override protocol.Selection) protocol.Selection {
	if override.Preset != "" || override.Model != "" {
		return override
	}
	if override.Executor != "" {
		base.Executor = override.Executor
	}
	if override.Reasoning != "" {
		base.Reasoning = override.Reasoning
	}
	return base
}

// 续接以原始执行事实为准。历史不可核实时不能退回普通开发会话。
func (s *Control) restoreLocked(q *protocol.TaskDispatch) error {
	if q.SessionID == "" {
		return errors.New("resume 缺少 session_id")
	}
	var last *TaskView
	for _, t := range s.tasks {
		// 接收回执可以早于首次上报会话编号，此时也不能重复续接。
		session := t.Event.SessionID
		if session == "" && t.Request.SessionMode == "resume" {
			session = t.Request.SessionID
		}
		if t.Request.ProjectID != q.ProjectID || session != q.SessionID || t.Request.Mode != q.Mode {
			continue
		}
		if q.TargetHost != "" && t.Request.TargetHost != q.TargetHost {
			continue
		}
		if last != nil && last.Request.TargetHost != t.Request.TargetHost {
			return errors.New("会话编号有歧义，请指定 host_id")
		}
		if last == nil || t.StartedAt.After(last.StartedAt) {
			last = &t
		}
	}
	if last == nil {
		return errors.New("找不到可校验的原会话快照，请用交接摘要新建会话")
	}
	prev := last.Request
	if q.AgentName != "" && q.AgentName != prev.AgentName || q.Role != "" && q.Role != prev.Role || q.Selection != (protocol.Selection{}) && q.Selection != prev.Selection {
		return errors.New("续接不可切换执行入口、模型或角色，请新建会话")
	}
	if !protocol.IsTerminal(last.Event.Event) && last.State != protocol.StateWaitingInput && q.DispatchID != prev.DispatchID {
		return errors.New("原会话仍在运行或状态未知，请先对账")
	}
	q.AgentName, q.Role, q.TargetHost, q.Selection = prev.AgentName, prev.Role, prev.TargetHost, prev.Selection
	q.Execution = prev.Execution
	if q.DispatchID != "" && q.DispatchID == prev.DispatchID {
		q.ResumeFrom = prev.ResumeFrom
	} else if last.State == protocol.StateWaitingInput {
		q.ResumeFrom = prev.DispatchID
	}
	if !slices.Equal(q.References, prev.References) {
		return errors.New("续接需保持相同的参考项目，请显式声明原 references 或新建会话")
	}
	q.RequireVerdict = q.RequireVerdict || prev.RequireVerdict
	if q.Execution == nil && (prev.SessionMode == "new_clean" || prev.VCSAndScope.ReadOnly) {
		if len(s.hosts[q.TargetHost].Entries) == 0 {
			return errors.New("该工作机尚不支持续接隔离")
		}
		q.Execution = &protocol.Execution{}
		if prev.SessionMode == "new_clean" {
			q.Execution.Isolation = "clean"
		}
	}
	q.VCSAndScope.ReadOnly = q.VCSAndScope.ReadOnly || prev.VCSAndScope.ReadOnly
	if base := prev.VCSAndScope.BaselineCommit; base != "" {
		if q.VCSAndScope.BaselineCommit != "" && q.VCSAndScope.BaselineCommit != base {
			return errors.New("续接不可更换基准提交")
		}
		q.VCSAndScope.BaselineCommit = base
	}
	if tree := prev.VCSAndScope.CandidateTreeHash; tree != "" {
		if q.VCSAndScope.CandidateTreeHash != "" && q.VCSAndScope.CandidateTreeHash != tree {
			return errors.New("续接不可更换待验内容编号")
		}
		q.VCSAndScope.CandidateTreeHash = tree
	}
	q.Reporting.RequireChangedFiles = q.Reporting.RequireChangedFiles || prev.Reporting.RequireChangedFiles
	q.Reporting.RequireTreeHash = q.Reporting.RequireTreeHash || prev.Reporting.RequireTreeHash
	if len(prev.VCSAndScope.AllowedWritePaths) > 0 {
		if len(q.VCSAndScope.AllowedWritePaths) > 0 && !slices.Equal(q.VCSAndScope.AllowedWritePaths, prev.VCSAndScope.AllowedWritePaths) {
			return errors.New("续接不可更换写入范围")
		}
		q.VCSAndScope.AllowedWritePaths = prev.VCSAndScope.AllowedWritePaths
	}
	if h := s.hosts[q.TargetHost]; q.Execution != nil && q.Execution.TemplateHash != "" {
		entry, ok := h.Entries[q.AgentName]
		if !ok || !entry.Resume || entry.TemplateHash != q.Execution.TemplateHash {
			return errors.New("原入口不可续接或模板已变化")
		}
	}
	if q.Execution != nil && q.Execution.Executor != "" && (q.DispatchID == "" || q.DispatchID != prev.DispatchID) {
		a, err := defaults.LoadAgents(s.Home)
		if err != nil {
			return err
		}
		x, ok := a.Executors[q.Execution.Executor]
		if !ok || x.Host != q.TargetHost {
			return errors.New("原执行入口已移除或更换主机")
		}
		if s.executorFullLocked(q.Execution.Executor, x.Limit, q) {
			return errors.New("原执行入口并发已满，请稍后续接")
		}
	}
	return nil
}

func (s *Control) executorFullLocked(name string, limit int, q *protocol.TaskDispatch) bool {
	if limit == 0 {
		return false
	}
	for id, t := range s.tasks {
		if id == q.DispatchID || id == q.ResumeFrom || t.Request.Execution == nil || t.Request.Execution.Executor != name || protocol.IsTerminal(t.Event.Event) {
			continue
		}
		limit--
		if limit == 0 {
			return true
		}
	}
	return false
}

func (s *Control) resolveExecution(q *protocol.TaskDispatch) error {
	q.Execution = nil // 快照只由 control 生成
	q.ResumeFrom = ""
	if q.Mode == "" {
		q.Mode = "background"
	}
	if q.SessionMode == "resume" && q.Mode == "background" {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.restoreLocked(q)
	}
	if q.Mode == "desktop" {
		if q.Selection != (protocol.Selection{}) {
			return errors.New("桌面点火不使用 CLI 执行预设")
		}
		return nil
	}
	if q.Role == "" && q.Selection == (protocol.Selection{}) {
		return nil
	}
	a, err := defaults.LoadAgents(s.Home)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.routeLocked(a, q)
}

func (s *Control) routeLocked(a defaults.Agents, q *protocol.TaskDispatch) error {
	role, configured := a.Roles[q.Role]
	if !configured && q.AgentName != "" && q.Selection == (protocol.Selection{}) {
		return nil
	}
	if q.Role != "" && !configured && q.Selection == (protocol.Selection{}) {
		return fmt.Errorf("尚未配置角色 %q，请指定 agent_name 或执行预设", q.Role)
	}
	if q.AgentName != "" && q.Selection != (protocol.Selection{}) {
		return errors.New("agent_name 不能与执行预设、入口或模型同时指定")
	}
	if role.ReadOnly {
		q.VCSAndScope.ReadOnly = true
	}
	if role.Isolation == "clean" {
		q.SessionMode = "new_clean"
	}
	if q.AgentName != "" {
		return errors.New("已配置的角色请使用 preset 或模型绑定，不能用 agent_name 绕过资源策略")
	}
	sel, err := a.Choose(inheritSelection(role.Selection, q.Selection))
	if err != nil {
		return err
	}
	order := append([]string(nil), role.Prefer...)
	if sel.Executor != "" {
		order = []string{sel.Executor}
	}
	if len(order) == 0 {
		for id := range a.Executors {
			order = append(order, id)
		}
		sort.Strings(order)
	}
	var matches []protocol.TaskDispatch
	var reasons []string
	for _, name := range order {
		x := a.Executors[name]
		if q.TargetHost != "" && x.Host != q.TargetHost {
			continue
		}
		m, ok := x.Models[sel.Model]
		if !ok {
			continue
		}
		effort := sel.Reasoning
		if effort == "" && len(m.Reasoning) == 1 {
			effort = m.Reasoning[0]
		}
		if effort != "" && !slices.Contains(m.Reasoning, effort) || effort == "" && len(m.Reasoning) > 0 {
			continue
		}
		h := a.Harness(x.Harness)
		entry := m.Agent
		if entry == "" {
			entry = x.Agent
		}
		if entry == "" {
			entry = h.Agent
		}
		host := s.hosts[x.Host]
		capability, exists := host.Entries[entry]
		if !exists || capability.Runtime != h.Runtime || host.Draining || (host.State != protocol.HostOnline && host.State != protocol.HostBusy) {
			reasons = append(reasons, name+" 离线、排水或入口不匹配")
			continue
		}
		if s.executorFullLocked(name, x.Limit, q) {
			reasons = append(reasons, name+" 并发已满")
			continue
		}
		assets := protocol.Assets{Skills: h.Skills, MCP: h.MCP, ProjectSkills: h.ProjectSkills, SyncHash: host.SyncHash}
		if role.Skills != nil {
			assets.Skills = role.Skills
		}
		if role.MCP != nil {
			assets.MCP = role.MCP
		}
		if role.ProjectSkills != nil {
			assets.ProjectSkills = *role.ProjectSkills
		}
		isolation := ""
		if q.SessionMode == "new_clean" || host.SyncBundle == "walkthrough" {
			isolation = "clean"
			assets = protocol.Assets{}
		}
		if (h.Runtime == "agy" || h.Runtime == "custom") && (len(assets.Skills)+len(assets.MCP) > 0 || assets.ProjectSkills || isolation == "clean") {
			reasons = append(reasons, name+" 不支持所需资源或独立隔离")
			continue
		}
		candidate := *q
		candidate.AgentName, candidate.TargetHost = entry, x.Host
		candidate.Execution = &protocol.Execution{Executor: name, Harness: x.Harness, Runtime: h.Runtime, TemplateHash: capability.TemplateHash, Preset: sel.Preset, Model: sel.Model, ModelID: m.ID, Provider: m.Provider, Reasoning: effort, Isolation: isolation, Assets: &assets, Instructions: role.Instructions}
		matches = append(matches, candidate)
		if len(role.Prefer) > 0 {
			break
		}
	}
	if len(matches) == 0 {
		return fmt.Errorf("没有可用的兼容执行入口 %s/%s，检查主机、角色偏好及模型绑定。%s", sel.Model, sel.Reasoning, strings.Join(reasons, "，"))
	}
	if len(matches) > 1 {
		var names []string
		for _, q := range matches {
			names = append(names, q.Execution.Executor)
		}
		return fmt.Errorf("有多个可用入口，请指定 executor 或配置 prefer（%s）", strings.Join(names, "、"))
	}
	*q = matches[0]
	return nil
}
