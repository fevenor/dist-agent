package control

import (
	"errors"
	"fmt"
	"slices"
	"sort"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func normalizeSet(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := append([]string(nil), in...)
	sort.Strings(out)
	out = slices.Compact(out)
	return out
}

// resolveTimeout 按 request > stage > role > 3600 优先级解析时限并记录来源。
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

// restoreLocked 续接以原始执行事实为准：沿用原派单的入口、模型、隔离与内容基准；历史不可核实时不能退回普通开发会话。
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
	prevHarness := defaults.CanonicalHarnessName(prev.ResolvedHarness())
	// 续接不可切换执行入口、模型或角色；参考项目与写路径按规范化集合比较。
	selectionOK := (q.Selection.Preset == "" || q.Selection.Preset == prev.Selection.Preset) &&
		(q.Selection.Model == "" || q.Selection.Model == prev.Selection.Model) &&
		(q.Selection.Reasoning == "" || q.Selection.Reasoning == prev.Selection.Reasoning) &&
		(q.Selection.Harness == "" || defaults.CanonicalHarnessName(q.Selection.Harness) == prevHarness)
	if q.Role != "" && q.Role != prev.Role || !selectionOK {
		return errors.New("续接不可切换执行入口、模型或角色，请新建会话")
	}
	if !protocol.IsTerminal(last.Event.Event) && last.State != protocol.StateWaitingInput && q.DispatchID != prev.DispatchID {
		return errors.New("原会话仍在运行或状态未知，请先对账")
	}
	q.Role, q.TargetHost, q.Selection = prev.Role, prev.TargetHost, prev.Selection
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
	q.VCSAndScope.ReadOnly = q.VCSAndScope.ReadOnly || prev.VCSAndScope.ReadOnly
	if e := q.Execution; q.VCSAndScope.ReadOnly && e != nil && (e.Transport == "acp" || e.Runtime == "acp" || e.Runtime == "agy") {
		e.Mode = defaults.ACPMode(prevHarness, e.Runtime, true)
	}
	// 原执行入口必须仍支持续接（ACP session/resume 或 session/load，或配置了 resume_cmd）。
	if q.Execution != nil && prevHarness != "" {
		if hc, ok := s.hosts[q.TargetHost].harness(prevHarness); ok && !hc.Resume {
			return errors.New("原入口不支持续接")
		}
	}
	prevTerminal := protocol.IsTerminal(last.Event.Event)
	if base := prev.VCSAndScope.BaselineCommit; base != "" {
		if q.VCSAndScope.BaselineCommit != "" && q.VCSAndScope.BaselineCommit != base {
			if !prevTerminal {
				return errors.New("续接不可更换基准提交")
			}
		} else {
			q.VCSAndScope.BaselineCommit = base
		}
	}
	if tree := prev.VCSAndScope.CandidateTreeHash; tree != "" {
		if q.VCSAndScope.CandidateTreeHash != "" && q.VCSAndScope.CandidateTreeHash != tree {
			if !prevTerminal {
				return errors.New("续接不可更换待验内容编号")
			}
		} else {
			q.VCSAndScope.CandidateTreeHash = tree
		}
	}
	q.Reporting.RequireChangedFiles = q.Reporting.RequireChangedFiles || prev.Reporting.RequireChangedFiles
	q.Reporting.RequireTreeHash = q.Reporting.RequireTreeHash || prev.Reporting.RequireTreeHash
	if len(prev.VCSAndScope.AllowedWritePaths) > 0 {
		if len(q.VCSAndScope.AllowedWritePaths) > 0 && !slices.Equal(normalizeSet(q.VCSAndScope.AllowedWritePaths), normalizeSet(prev.VCSAndScope.AllowedWritePaths)) {
			return errors.New("续接不可更换写入范围")
		}
		q.VCSAndScope.AllowedWritePaths = prev.VCSAndScope.AllowedWritePaths
	}
	return nil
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
	// 直接指定 harness（含自定义/测试工具或直派桌面应用）且不带角色或选模参数时原样透传给工作机。
	if q.Role == "" && q.Selection.Preset == "" && q.Selection.Model == "" && q.Selection.Reasoning == "" {
		if q.Selection.Harness != "" || q.Mode == "desktop" {
			q.Harness = defaults.CanonicalHarnessName(q.Harness)
			return nil
		}
		return errors.New("需要指定 role、preset、model 或 harness")
	}
	agents, err := s.loadAgentsConfigOrDefault()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.routeLocked(agents, q)
}

// findReusableRoleSessionLocked 为直接派单的 standard 角色查找最近已完成、同主机/工具/模型且未被占用的可续接会话（调用方持有 s.mu）。
func (s *Control) findReusableRoleSessionLocked(q *protocol.TaskDispatch, canonHarness, modelID, isolation string) string {
	if q.Mode != "background" || q.SessionMode != "" || q.SessionID != "" || q.OwnerSessionID == "" || q.Role == "" || isolation != "standard" {
		return ""
	}
	if hc, ok := s.hosts[q.TargetHost].harness(canonHarness); !ok || !hc.Resume {
		return ""
	}
	activeSessions := map[string]bool{}
	for _, t := range s.tasks {
		if !protocol.IsTerminal(t.Event.Event) {
			if t.Event.SessionID != "" {
				activeSessions[t.Event.SessionID] = true
			}
			if t.Request.SessionID != "" {
				activeSessions[t.Request.SessionID] = true
			}
		}
	}
	wantRefs := normalizeSet(q.References)
	var best *TaskView
	for _, t := range s.tasks {
		if t.Request.OwnerSessionID != q.OwnerSessionID || t.Request.ProjectID != q.ProjectID ||
			t.Request.Mode != "background" || t.Request.Role != q.Role || t.Request.TargetHost != q.TargetHost {
			continue
		}
		if t.State != protocol.StateCompleted || t.Event.SessionID == "" || activeSessions[t.Event.SessionID] {
			continue
		}
		if defaults.CanonicalHarnessName(t.Request.ResolvedHarness()) != canonHarness {
			continue
		}
		if modelID != "" && t.Request.Execution != nil && t.Request.Execution.ModelID != "" && t.Request.Execution.ModelID != modelID {
			continue
		}
		if !slices.Equal(wantRefs, normalizeSet(t.Request.References)) {
			continue
		}
		if best == nil || t.UpdatedAt.After(best.UpdatedAt) {
			tv := t
			best = &tv
		}
	}
	if best == nil {
		return ""
	}
	return best.Event.SessionID
}

// routeLocked 使用 agents.yaml 与主机已探测能力池解析直接派单请求（调用方持有 s.mu）。
func (s *Control) routeLocked(agents defaults.AgentsConfig, q *protocol.TaskDispatch) error {
	role, hasRole := lookupRole(agents, q.Role)
	if q.Role != "" && !hasRole && q.Selection == (protocol.Selection{}) {
		return fmt.Errorf("尚未配置角色 %q，请指定 preset、model 或 harness", q.Role)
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
		ID:        firstString(q.StageID, "direct"),
		Role:      firstString(q.Role, "implementer"),
		Archetype: defaults.NormalizeArchetype(role.Archetype),
		Surface:   firstString(role.Surface, "cli"),
		HostID:    q.TargetHost,
		ReadOnly:  q.VCSAndScope.ReadOnly || role.ReadOnly,
	}
	if !hasRole {
		role = defaults.RoleConfig{
			Archetype: "execute",
			Surface:   "cli",
			ReadOnly:  q.VCSAndScope.ReadOnly,
			Isolation: "standard",
		}
		st.Archetype = "execute"
	}
	if q.Mode == "desktop" {
		role.Surface = "desktop"
		st.Surface = "desktop"
	}
	if q.Selection.Model != "" || q.Selection.Reasoning != "" || q.Selection.Harness != "" {
		ov := defaults.SlotTarget{
			Model:     q.Selection.Model,
			Reasoning: q.Selection.Reasoning,
			Harness:   q.Selection.Harness,
		}
		st.NodeOverrides = &ov
	}
	if st.HostID != "" && !s.knownHostLocked(st.HostID) {
		return fmt.Errorf("未知主机 %q", st.HostID)
	}
	defaultHost := s.defaultPlanHostLocked(q.ProjectID, q.TargetHost)
	if err := s.resolveStageBindingLocked(agents, activePreset, nil, &st, role, defaultHost, st.HostID != "", false); err != nil {
		return err
	}
	if st.HostID != "" {
		q.TargetHost = st.HostID
	}
	if st.Harness == "" {
		return fmt.Errorf("未解析到可用执行工具（role=%s, model=%s）", q.Role, q.Selection.Model)
	}
	canonHarness := defaults.CanonicalHarnessName(st.Harness)
	q.Harness = canonHarness
	if role.ReadOnly {
		q.VCSAndScope.ReadOnly = true
	} else if len(q.VCSAndScope.AllowedWritePaths) == 0 && len(role.AllowedWritePaths) > 0 {
		// 直接派单同样套用角色的受限写入白名单。
		q.VCSAndScope.AllowedWritePaths = slices.Clone(role.AllowedWritePaths)
	}
	if q.TimeoutSec <= 0 && role.TimeoutSec > 0 {
		q.TimeoutSec, q.TimeoutSource = resolveTimeout(q.TimeoutSec, 0, role.TimeoutSec)
	}
	isolation := defaults.NormalizeIsolation(role.Isolation)
	if isolation == "" {
		isolation = "standard"
	}
	switch {
	case isolation == "independent_ro" || isolation == "zero_spoiler":
		q.SessionMode = "new_clean"
	case q.SessionMode == "":
		if sid := s.findReusableRoleSessionLocked(q, canonHarness, st.ModelID, isolation); sid != "" {
			q.SessionMode = "resume"
			q.SessionID = sid
		} else {
			q.SessionMode = "new"
		}
	}
	if q.Mode == "desktop" && isolation == "zero_spoiler" {
		// 零剧透桌面走查不接触源码目录，也不依赖 Git 仓库校验。
		q.VCSAndScope.BaselineCommit = ""
		q.VCSAndScope.CandidateTreeHash = ""
	}
	driver := st.Driver
	if driver == "" {
		driver = deriveDriverFromHarness(st.Harness, st.Surface)
	}
	runtimeName := deriveRuntimeFromHarness(st.Harness, driver)
	q.Execution = &protocol.Execution{
		Harness:      canonHarness,
		Driver:       driver,
		Surface:      st.Surface,
		Runtime:      runtimeName,
		Transport:    transportForDriver(driver),
		Preset:       activePreset,
		Model:        st.ModelFamily,
		Provider:     st.Provider,
		ModelID:      st.ModelID,
		Reasoning:    st.Reasoning,
		Mode:         defaults.ACPMode(canonHarness, runtimeName, q.VCSAndScope.ReadOnly),
		Isolation:    isolation,
		Instructions: role.Instructions,
		Loadout: &protocol.Loadout{
			Persona:      role.Persona,
			Instructions: role.Instructions,
			InjectSkills: slices.Clone(role.InjectSkills),
			EnableMCPs:   slices.Clone(role.EnableMCPs),
			MCPSpecs:     mcpSpecsFor(agents, role.EnableMCPs),
			BlockNative:  slices.Clone(role.BlockNative),
			Isolation:    isolation,
		},
	}
	return nil
}

// mcpSpecsFor 按角色声明的 enable_mcps 从 agents.yaml 的 mcps 定义里挑出随派单下发的规格。
func mcpSpecsFor(agents defaults.AgentsConfig, enable []string) map[string]protocol.MCPSpec {
	if len(enable) == 0 || len(agents.MCPs) == 0 {
		return nil
	}
	specs := make(map[string]protocol.MCPSpec, len(enable))
	for _, name := range enable {
		if spec, ok := agents.MCPs[name]; ok {
			specs[name] = spec
		}
	}
	return specs
}
