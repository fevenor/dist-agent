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

func entryTransport(entry protocol.Entry) string {
	if slices.Contains(entry.Capabilities, "acp") {
		return "acp"
	}
	return ""
}

// errTempUnavailable 区分临时离线、排水或满额与永久配置错误（R02）。
type tempUnavailableError struct {
	Reason string
	Target string
}

func (e *tempUnavailableError) Error() string { return e.Reason }

func isTempUnavailable(err error) (*tempUnavailableError, bool) {
	var t *tempUnavailableError
	if errors.As(err, &t) {
		return t, true
	}
	return nil, false
}

func normalizeSet(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := append([]string(nil), in...)
	sort.Strings(out)
	out = slices.Compact(out)
	return out
}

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

func effectiveSelectionEqual(a defaults.Agents, left, right protocol.Selection) bool {
	if left == right {
		return true
	}
	rl, errL := a.Choose(left)
	rr, errR := a.Choose(right)
	if errL != nil || errR != nil {
		return false
	}
	if rl.Model != rr.Model || rl.Reasoning != rr.Reasoning {
		return false
	}
	if rl.Executor != "" && rr.Executor != "" && rl.Executor != rr.Executor {
		return false
	}
	return true
}

// resolveTimeout 按 user/request > stage > role > 3600 优先级解析时限并记录来源。
func resolveTimeout(requestSec, stageSec, roleSec int) (int, string) {
	if requestSec > 0 {
		return requestSec, "request"
	}
	if stageSec > 0 {
		return stageSec, "stage"
	}
	if roleSec > 0 {
		return roleSec, "role"
	}
	return 3600, "default"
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
	// R06：按展开后的有效绑定与规范化集合比较参考项目和写路径，保留 prefer/主机/隔离/范围限制。
	selectionOK := q.Selection == (protocol.Selection{}) || q.Selection == prev.Selection
	if !selectionOK {
		if report, err := defaults.LoadAgentsReport(s.Home); err == nil && report.SyntaxError == "" {
			prevSel := prev.Selection
			if prevSel == (protocol.Selection{}) && prev.Execution != nil {
				prevSel = protocol.Selection{Executor: prev.Execution.Executor, Model: prev.Execution.Model, Reasoning: prev.Execution.Reasoning}
			}
			selectionOK = effectiveSelectionEqual(report.ValidAgents, q.Selection, prevSel)
		}
	}
	if q.AgentName != "" && q.AgentName != prev.AgentName || q.Role != "" && q.Role != prev.Role || !selectionOK {
		return errors.New("续接不可切换执行入口、模型或角色，请新建会话")
	}
	if !protocol.IsTerminal(last.Event.Event) && last.State != protocol.StateWaitingInput && q.DispatchID != prev.DispatchID {
		return errors.New("原会话仍在运行或状态未知，请先对账")
	}
	q.AgentName, q.Role, q.TargetHost, q.Selection = prev.AgentName, prev.Role, prev.TargetHost, prev.Selection
	if prev.Execution != nil {
		cp := *prev.Execution
		q.Execution = &cp
	} else {
		q.Execution = nil
	}
	if q.DispatchID != "" && q.DispatchID == prev.DispatchID {
		q.ResumeFrom = prev.ResumeFrom
	} else if last.State == protocol.StateWaitingInput {
		q.ResumeFrom = prev.DispatchID
	}
	if !slices.Equal(normalizeSet(q.References), normalizeSet(prev.References)) {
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
	if e := q.Execution; q.VCSAndScope.ReadOnly && e != nil && (e.Transport == "acp" || e.Runtime == "acp" || e.Runtime == "agy") {
		e.Mode = defaults.ACPMode(q.AgentName, e.Runtime, true)
	}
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
		if len(q.VCSAndScope.AllowedWritePaths) > 0 && !slices.Equal(normalizeSet(q.VCSAndScope.AllowedWritePaths), normalizeSet(prev.VCSAndScope.AllowedWritePaths)) {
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
		report, err := defaults.LoadAgentsReport(s.Home)
		if err != nil {
			return err
		}
		if report.SyntaxError != "" {
			return errors.New(report.SyntaxError)
		}
		x, ok := report.ValidAgents.Executors[q.Execution.Executor]
		if !ok || x.Host != q.TargetHost {
			return errors.New("原执行入口已移除或更换主机")
		}
		if s.executorFullLocked(q.Execution.Executor, x.Limit, q) {
			return &tempUnavailableError{Reason: "原执行入口并发已满，请稍后续接", Target: q.Execution.Executor}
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
		if q.Selection == (protocol.Selection{}) && q.Role == "" {
			return nil
		}
		if agentsV2, _, v2Err := defaults.LoadAgentsV2(s.Home); v2Err == nil {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.routeV2Locked(agentsV2, q)
		} else if !strings.Contains(v2Err.Error(), "旧版 harnesses/executors") {
			return v2Err
		}
		if q.Selection != (protocol.Selection{}) {
			return errors.New("桌面点火不使用 CLI 执行预设")
		}
		return nil
	}
	if q.Role == "" && q.Selection == (protocol.Selection{}) {
		return nil
	}
	if agentsV2, _, v2Err := defaults.LoadAgentsV2(s.Home); v2Err == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.routeV2Locked(agentsV2, q)
	} else if !strings.Contains(v2Err.Error(), "旧版 harnesses/executors") {
		return v2Err
	}
	report, err := defaults.LoadAgentsReport(s.Home)
	if err != nil {
		return err
	}
	if report.SyntaxError != "" {
		return errors.New(report.SyntaxError)
	}
	// R07：坏角色禁止退化为传统入口。
	if reason, broken := report.BrokenRoles[q.Role]; broken {
		return fmt.Errorf("角色 %q 配置损坏，禁止回退传统入口: %s", q.Role, reason)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.routeLocked(report.ValidAgents, q, false)
}

// routeV2Locked 使用新版正交 AgentsV2 配置与主机已探测能力池解析直接派单请求。
func (s *Control) routeV2Locked(agents defaults.AgentsV2, q *protocol.TaskDispatch) error {
	roleV2, hasRole := lookupRoleV2(agents, q.Role)
	if q.Role != "" && !hasRole && q.AgentName != "" && q.Selection == (protocol.Selection{}) {
		return nil
	}
	if q.Role != "" && !hasRole && q.Selection == (protocol.Selection{}) {
		return fmt.Errorf("尚未配置角色 %q，请指定 agent_name、preset 或 model", q.Role)
	}
	if q.AgentName != "" && q.Selection != (protocol.Selection{}) {
		return errors.New("agent_name 不能与执行预设、入口或模型同时指定")
	}

	activePreset := s.effectiveActivePresetLocked(agents)
	if q.Selection.Preset != "" {
		if _, ok := agents.Presets[q.Selection.Preset]; !ok {
			return fmt.Errorf("未知预设 %q", q.Selection.Preset)
		}
		if q.Selection.Model != "" || q.Selection.Reasoning != "" {
			return errors.New("预设与显式模型/推理参数冲突")
		}
		activePreset = q.Selection.Preset
	}

	st := WorkflowStage{
		ID:        firstString(q.StageID, firstString(q.Phase, "direct")),
		Role:      firstString(q.Role, "implementer"),
		Archetype: defaults.NormalizeArchetype(roleV2.Archetype),
		Surface:   firstString(roleV2.Surface, "cli"),
		HostID:    q.TargetHost,
		ReadOnly:  q.VCSAndScope.ReadOnly || roleV2.ReadOnly,
	}
	if !hasRole {
		roleV2 = defaults.RoleV2{
			Archetype: "execute",
			Surface:   "cli",
			ReadOnly:  q.VCSAndScope.ReadOnly,
			Isolation: "standard",
		}
		st.Archetype = "execute"
	}
	if q.Mode == "desktop" {
		roleV2.Surface = "desktop"
		st.Surface = "desktop"
	}
	if q.Selection.Model != "" || q.Selection.Reasoning != "" || q.Selection.Executor != "" {
		ov := defaults.SlotTarget{
			Model:     q.Selection.Model,
			Reasoning: q.Selection.Reasoning,
			Harness:   q.Selection.Executor,
		}
		st.NodeOverrides = &ov
	}
	defaultHost := s.defaultPlanHostLocked(q.ProjectID, q.TargetHost)
	if err := s.resolveStageBindingLocked(agents, activePreset, nil, &st, roleV2, defaultHost, st.HostID != "", false); err != nil {
		return err
	}
	if st.HostID != "" {
		q.TargetHost = st.HostID
	}
	if st.Harness == "" {
		return fmt.Errorf("未解析到可用执行工具（role=%s, model=%s）", q.Role, q.Selection.Model)
	}
	if q.Mode == "desktop" {
		q.AgentName = ""
	} else {
		q.AgentName = defaults.CanonicalHarnessName(st.Harness)
	}
	if roleV2.ReadOnly {
		q.VCSAndScope.ReadOnly = true
	}
	if q.TimeoutSec <= 0 && roleV2.TimeoutSec > 0 {
		q.TimeoutSec, q.TimeoutSource = resolveTimeout(q.TimeoutSec, 0, roleV2.TimeoutSec)
	}
	isolation := defaults.NormalizeIsolation(roleV2.Isolation)
	if isolation == "" {
		isolation = "standard"
	}
	if isolation == "independent_ro" || isolation == "zero_spoiler" {
		q.SessionMode = "new_clean"
	}
	driver := st.Driver
	if driver == "" {
		driver = deriveDriverFromHarness(st.Harness, st.Surface)
	}
	runtimeName := deriveRuntimeFromHarness(st.Harness, driver)
	var heavySpecs map[string]protocol.HeavyMCPSpec
	if len(roleV2.EnableHeavyMCPs) > 0 && len(agents.HeavyMCPs) > 0 {
		for _, mcpName := range roleV2.EnableHeavyMCPs {
			if spec, ok := agents.HeavyMCPs[mcpName]; ok {
				if heavySpecs == nil {
					heavySpecs = make(map[string]protocol.HeavyMCPSpec, len(roleV2.EnableHeavyMCPs))
				}
				heavySpecs[mcpName] = spec
			}
		}
	}
	q.Execution = &protocol.Execution{
		Harness:      st.Harness,
		Driver:       driver,
		Surface:      st.Surface,
		Runtime:      runtimeName,
		Transport:    transportForDriver(driver),
		Preset:       activePreset,
		Model:        st.ModelFamily,
		Provider:     st.Provider,
		ModelID:      st.ModelID,
		Reasoning:    st.Reasoning,
		Mode:         defaults.ACPMode(q.AgentName, runtimeName, q.VCSAndScope.ReadOnly),
		Isolation:    isolation,
		Instructions: roleV2.Instructions,
		Loadout: &protocol.Loadout{
			Persona:         roleV2.Persona,
			Instructions:    roleV2.Instructions,
			InjectSkills:    slices.Clone(roleV2.InjectSkills),
			EnableHeavyMCPs: slices.Clone(roleV2.EnableHeavyMCPs),
			HeavyMCPSpecs:   heavySpecs,
			BlockNative:     slices.Clone(roleV2.BlockNative),
			Isolation:       isolation,
		},
	}
	return nil
}

// selectItemDigests 按已选资源与有效规则提取细粒度摘要（R14）。
func selectItemDigests(host HostView, assets protocol.Assets) map[string]string {
	if len(host.SyncItemDigests) == 0 || !slices.Contains(host.Capabilities, "asset_digest") {
		return nil
	}
	out := map[string]string{}
	if d := host.SyncItemDigests["rules:AGENTS.md"]; d != "" {
		out["rules:AGENTS.md"] = d
	}
	for _, s := range assets.Skills {
		if d := host.SyncItemDigests["skill:"+s]; d != "" {
			out["skill:"+s] = d
		}
	}
	for _, m := range assets.MCP {
		if d := host.SyncItemDigests["mcp:"+m]; d != "" {
			out["mcp:"+m] = d
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// routeLocked 支持 staticOnly（仅检查静态兼容，用于预检）与完整运行时选型（区分临时不可用与永久错误）。
func (s *Control) routeLocked(a defaults.Agents, q *protocol.TaskDispatch, staticOnly bool) error {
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
	if q.TimeoutSec <= 0 && role.TimeoutSec > 0 {
		q.TimeoutSec, q.TimeoutSource = resolveTimeout(q.TimeoutSec, 0, role.TimeoutSec)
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
	var tempReasons []string
	var permReasons []string
	var tempTarget string
	for _, name := range order {
		x := a.Executors[name]
		if q.TargetHost != "" && x.Host != q.TargetHost {
			permReasons = append(permReasons, fmt.Sprintf("%s 主机 %s 与目标主机 %s 冲突", name, x.Host, q.TargetHost))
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
		isolationSource := ""
		if q.SessionMode == "new_clean" || host.SyncBundle == "walkthrough" {
			isolation = "clean"
			if q.SessionMode == "new_clean" {
				isolationSource = "session_mode"
			} else {
				isolationSource = "walkthrough_host"
			}
			assets = protocol.Assets{}
		}
		// ACP 入口当前不承诺 clean 独立隔离（需另行隔离验收）。
		if (h.Runtime == "agy" || h.Runtime == "custom" || h.Runtime == "acp") && (len(assets.Skills)+len(assets.MCP) > 0 || assets.ProjectSkills || isolation == "clean") {
			permReasons = append(permReasons, name+" 不支持所需资源或独立隔离")
			continue
		}
		if !staticOnly {
			if host.State != protocol.HostOnline && host.State != protocol.HostBusy {
				tempReasons = append(tempReasons, name+" 主机离线或失联")
				if tempTarget == "" {
					tempTarget = x.Host
				}
				continue
			}
			capability, exists := host.Entries[entry]
			if !exists || capability.Runtime != h.Runtime {
				permReasons = append(permReasons, name+" 入口未安装或运行时不匹配")
				continue
			}
			if s.executorFullLocked(name, x.Limit, q) {
				tempReasons = append(tempReasons, name+" 并发已满")
				if tempTarget == "" {
					tempTarget = name
				}
				continue
			}
			assets.ItemDigests = selectItemDigests(host, assets)
			candidate := *q
			candidate.AgentName, candidate.TargetHost = entry, x.Host
			mode := ""
			if entryTransport(capability) == "acp" || h.Runtime == "acp" {
				mode = defaults.ACPMode(entry, h.Runtime, q.VCSAndScope.ReadOnly)
			}
			candidate.Execution = &protocol.Execution{
				Executor:        name,
				Harness:         x.Harness,
				Runtime:         h.Runtime,
				Transport:       entryTransport(capability),
				TemplateHash:    capability.TemplateHash,
				Preset:          sel.Preset,
				Model:           sel.Model,
				ModelID:         m.ID,
				Provider:        m.Provider,
				Reasoning:       effort,
				Mode:            mode,
				Isolation:       isolation,
				IsolationSource: isolationSource,
				Assets:          &assets,
				Instructions:    role.Instructions,
			}
			matches = append(matches, candidate)
		} else {
			capability := host.Entries[entry]
			if len(host.Entries) > 0 && capability.Runtime != "" && capability.Runtime != h.Runtime {
				permReasons = append(permReasons, name+" 入口运行时不匹配")
				continue
			}
			candidate := *q
			candidate.AgentName, candidate.TargetHost = entry, x.Host
			candidate.Execution = &protocol.Execution{
				Executor:        name,
				Harness:         x.Harness,
				Runtime:         h.Runtime,
				Transport:       entryTransport(capability),
				Preset:          sel.Preset,
				Model:           sel.Model,
				ModelID:         m.ID,
				Provider:        m.Provider,
				Reasoning:       effort,
				Isolation:       isolation,
				IsolationSource: isolationSource,
				Assets:          &assets,
				Instructions:    role.Instructions,
			}
			matches = append(matches, candidate)
		}
		if len(role.Prefer) > 0 {
			break
		}
	}
	if len(matches) == 0 {
		if len(tempReasons) > 0 && len(permReasons) == 0 {
			return &tempUnavailableError{
				Reason: "等待临时可用性: " + strings.Join(tempReasons, "，"),
				Target: tempTarget,
			}
		}
		all := append(append([]string(nil), permReasons...), tempReasons...)
		return fmt.Errorf("没有可用的兼容执行入口 %s/%s，检查主机、角色偏好及模型绑定。%s", sel.Model, sel.Reasoning, strings.Join(all, "，"))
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
