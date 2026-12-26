package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
)

type WorkflowInput struct {
	Prompt     string                        `json:"prompt"`
	References []string                      `json:"references,omitempty"`
	Overrides  map[string]protocol.Selection `json:"overrides,omitempty"`
	Scope      protocol.VCSAndScope          `json:"vcs_and_scope,omitempty"`
	TimeoutSec int                           `json:"timeout_sec,omitempty"`
}
type Template struct {
	Label  string          `json:"label" yaml:"label"`
	Mode   string          `json:"mode" yaml:"mode"`
	Stages []WorkflowStage `json:"stages" yaml:"stages"`
}

func (s *Control) templates() (map[string]Template, error) {
	var file struct {
		Workflows map[string]Template `yaml:"workflows"`
	}
	if err := defaults.ReadOptional(s.Home, "workflows.yaml", &file); err != nil {
		return nil, err
	}
	for name, t := range file.Workflows {
		if t.Label == "" {
			t.Label = name
		}
		if t.Mode == "" {
			t.Mode = "manual"
		}
		if !defaults.ValidID(name) || !slices.Contains([]string{"automatic", "manual"}, t.Mode) || len(t.Stages) == 0 || len(t.Stages) > 32 {
			return nil, fmt.Errorf("流程 %q 的名称、模式或阶段数无效", name)
		}
		ids := map[string]bool{}
		for i := range t.Stages {
			st := &t.Stages[i]
			if st.Label == "" {
				st.Label = st.ID
			}
			if st.Decision == "" {
				st.Decision = "orchestrator"
			}
			if !defaults.ValidID(st.ID) || ids[st.ID] || !slices.Contains([]string{"auto", "orchestrator", "user"}, st.Decision) || len(st.Prompt) > 8192 {
				return nil, fmt.Errorf("流程 %s 的阶段 %q 配置错误", name, st.ID)
			}
			ids[st.ID] = true
			if t.Mode == "automatic" {
				if st.Role == "" {
					if i == 0 || st.Decision == "auto" || st.Freeze {
						return nil, fmt.Errorf("流程 %s 中的 %s 需要角色", name, st.ID)
					}
				} else if !defaults.ValidID(st.Role) {
					return nil, fmt.Errorf("非法角色 %s", st.Role)
				}
				if st.Independent || st.Freeze {
					st.ReadOnly = true
				}
			}
		}
		file.Workflows[name] = t
	}
	return file.Workflows, nil
}
func (s *Control) lookupTemplate(id string) (Template, error) {
	templates, err := s.templates()
	if err != nil {
		return Template{}, err
	}
	def, ok := templates[id]
	if !ok {
		return def, fmt.Errorf("未知工作流 %s", id)
	}
	return def, nil
}
func (s *Control) flowCatalogHash() (string, error) {
	report, err := defaults.LoadAgentsReport(s.Home)
	if err != nil {
		return "", err
	}
	return report.EffectiveHash, nil
}

// buildWorkflowPlan 为自动流程生成版本化执行快照（R01），不保存命令与凭据。
func (s *Control) buildWorkflowPlan(f Workflow) (*WorkflowPlan, error) {
	report, err := defaults.LoadAgentsReport(s.Home)
	if err != nil {
		return nil, err
	}
	if report.SyntaxError != "" {
		return nil, errors.New(report.SyntaxError)
	}
	plan := &WorkflowPlan{
		Version:        1,
		ConfigRevision: report.Revision,
		EffectiveHash:  report.EffectiveHash,
		Roles:          map[string]RolePlan{},
		Stages:         map[string]StagePlan{},
	}
	for _, st := range f.Stages {
		if st.Role == "" {
			continue
		}
		if reason, broken := report.BrokenRoles[st.Role]; broken {
			return nil, fmt.Errorf("角色 %s 配置损坏: %s", st.Role, reason)
		}
		r, ok := report.ValidAgents.Roles[st.Role]
		if !ok {
			return nil, fmt.Errorf("未定义角色 %s", st.Role)
		}
		sel := inheritSelection(r.Selection, f.Input.Overrides[st.Role])
		chosen, cerr := report.ValidAgents.Choose(sel)
		if cerr != nil {
			return nil, fmt.Errorf("阶段 %s 角色 %s: %w", st.ID, st.Role, cerr)
		}
		if _, exists := plan.Roles[st.Role]; !exists {
			// 快照固化已展开的 executor/model/reasoning，清空 preset 避免派单再次展开报冲突或受后续 preset 变更影响。
			chosen.Preset = ""
			plan.Roles[st.Role] = RolePlan{
				Selection:     chosen,
				Prefer:        slices.Clone(r.Prefer),
				Instructions:  r.Instructions,
				ReadOnly:      r.ReadOnly,
				Isolation:     r.Isolation,
				TimeoutSec:    r.TimeoutSec,
				Skills:        slices.Clone(r.Skills),
				MCP:           slices.Clone(r.MCP),
				ProjectSkills: r.ProjectSkills,
			}
		}
		timeoutSec, _ := resolveTimeout(f.Input.TimeoutSec, st.TimeoutSec, r.TimeoutSec)
		plan.Stages[st.ID] = StagePlan{
			RoleKey:     st.Role,
			TimeoutSec:  timeoutSec,
			ReadOnly:    st.ReadOnly || r.ReadOnly,
			Freeze:      st.Freeze,
			Independent: st.Independent || r.Isolation == "clean",
		}
	}
	return plan, nil
}

func (f *Workflow) current() *WorkflowStage {
	for i := range f.Stages {
		if f.Stages[i].ID == f.CurrentStage {
			return &f.Stages[i]
		}
	}
	return nil
}
func (f *Workflow) next() {
	st := f.current()
	st.Status = "done"
	for i := range f.Stages {
		n := &f.Stages[i]
		if n.Status != "pending" {
			continue
		}
		f.CurrentStage = n.ID
		if n.Role == "" {
			n.DispatchID = st.DispatchID
			n.Status = "waiting_" + n.Decision
			n.Result = st.Result
			n.Verdict = st.Verdict
		} else {
			n.Status = "queued"
		}
		return
	}
	f.CurrentStage = ""
}

func (s *Control) saveFlowLocked(f *Workflow) error {
	f.UpdatedAt = time.Now().UTC()
	if err := worker.WriteJSON(filepath.Join(s.Home, "workflows", f.WorkflowID+".json"), f); err != nil {
		return err
	}
	s.workflows[f.WorkflowID] = *f
	s.notifyWaitersLocked()
	hasQueued := false
	for _, st := range f.Stages {
		if st.Status == "queued" {
			hasQueued = true
			break
		}
	}
	if hasQueued {
		select {
		case s.flowWake <- struct{}{}:
		default:
		}
	}
	return nil
}

func (s *Control) decide(q WorkflowRequest, user bool) (Workflow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.workflows[q.WorkflowID]
	if !ok || f.Mode != "automatic" || f.Input == nil {
		return f, errors.New("需要活跃的自动流程")
	}
	if q.ProjectID != "" && q.ProjectID != f.ProjectID {
		return f, errors.New("流程项目不符")
	}
	f.Stages = slices.Clone(f.Stages)
	st := f.current()
	if st == nil || q.StageID != st.ID {
		return f, errors.New("当前阶段已变化，请重新核对")
	}
	if q.Action != "start" && (q.DispatchID != st.DispatchID || strings.TrimSpace(q.Note) == "") {
		return f, errors.New("必须核对当前 dispatch_id 并填写决定理由")
	}
	if q.SessionID != "" {
		f.SessionIDs = appendSessionID(slices.Clone(f.SessionIDs), q.SessionID)
		f.DecisionOwner = q.SessionID
	}
	switch q.Action {
	case "start":
		if st.Status != "pending" || st != &f.Stages[0] {
			return f, errors.New("流程已启动")
		}
		if err := s.validateInputLocked(f); err != nil {
			return f, err
		}
		st.Status = "queued"
	case "continue", "approve":
		if user && st.Status != "waiting_user" || !user && st.Status != "waiting_orchestrator" {
			return f, errors.New("人工确认只能由用户操作，异常结果需要返工或结案")
		}
		st.Note = worker.BoundedText(q.Note, 2048)
		f.next()
	case "retry":
		if st.Status != "blocked" && st.Status != "waiting_orchestrator" && st.Status != "waiting_user" {
			return f, errors.New("当前阶段不能返工")
		}
		if t, ok := s.tasks[st.DispatchID]; ok && !protocol.IsTerminal(t.Event.Event) {
			return f, errors.New("原任务状态未确定，禁止重派")
		}
		if st.DispatchID != "" && st.Verdict == "unknown" && st.TerminalEvent == "" {
			return f, errors.New("先核对原任务状态")
		}
		// R04：若终态已写回台账（TerminalEvent != ""），即使原任务已裁剪仍可重试。
		if st.AwaitingTerminal && st.TerminalEvent == "" {
			if t, ok := s.tasks[st.DispatchID]; !ok || !protocol.IsTerminal(t.Event.Event) {
				return f, errors.New("原派单尚未确认终态，请先对账")
			}
		}
		if q.RetryFrom == "" {
			q.RetryFrom = st.ID
		}
		start := -1
		for i := range f.Stages {
			if f.Stages[i].ID == q.RetryFrom && f.Stages[i].Role != "" {
				start = i
			}
			if &f.Stages[i] == st {
				break
			}
		}
		if start < 0 {
			return f, errors.New("返工必须从已执行的角色阶段开始")
		}
		for i := start; i < len(f.Stages); i++ {
			stage := &f.Stages[i]
			stage.Status, stage.DispatchID, stage.Result, stage.Verdict, stage.Note = "pending", "", "", "", ""
			stage.AwaitingTerminal = false
			stage.TerminalEvent, stage.TerminalAt = "", time.Time{}
			stage.WaitReason, stage.WaitingSince, stage.WaitTarget = "", time.Time{}, ""
		}
		f.Candidate = nil
		f.CurrentStage = f.Stages[start].ID
		st = f.current()
		st.Status, st.Note = "queued", worker.BoundedText(q.Note, 2048)
		if q.Input != nil && q.Input.Overrides != nil {
			next := *f.Input
			next.Overrides = q.Input.Overrides
			f.Input = &next
		}
		if err := s.validateInputLocked(f); err != nil {
			return f, err
		}
	default:
		return f, errors.New("未知决策")
	}
	err := s.saveFlowLocked(&f)
	if err == nil && (q.Action == "continue" || q.Action == "approve") {
		// 用户可能在派单归档过期后才决定，台账中保留的结论仍足以发出通知。
		t, ok := s.tasks[st.DispatchID]
		if !ok {
			t = TaskView{State: protocol.StateCompleted, Request: f.buildTask(*st), Event: protocol.TaskEvent{
				Event: "completed", Summary: st.Result, StructuredResult: map[string]any{"verdict": st.Verdict},
			}}
		}
		t.Request.StageID, t.UpdatedAt = st.ID, f.UpdatedAt
		s.notifyDecisionLocked(&f, t)
	}
	return f, err
}
func (s *Control) validateInputLocked(f Workflow) error {
	report, err := defaults.LoadAgentsReport(s.Home)
	if err != nil {
		return err
	}
	if report.SyntaxError != "" {
		return errors.New(report.SyntaxError)
	}
	// R01：不再比对 agents.yaml 全文件字节哈希。仅检查角色快照与实时撤销约束。
	for role := range f.Input.Overrides {
		if !slices.ContainsFunc(f.Stages, func(st WorkflowStage) bool { return st.Role == role }) {
			return fmt.Errorf("流程无此角色 %s", role)
		}
	}
	for _, st := range f.Stages {
		if st.Role == "" || st.Status == "done" {
			continue
		}
		if reason, broken := report.BrokenRoles[st.Role]; broken {
			return fmt.Errorf("角色 %s 配置损坏: %s", st.Role, reason)
		}
		if _, ok := report.ValidAgents.Roles[st.Role]; !ok {
			return fmt.Errorf("未定义角色 %s", st.Role)
		}
		q := f.buildTask(st)
		q.TargetHost = s.projectLocked(f.ProjectID).PrimaryHost
		// R02：预检仅做静态兼容性校验；后续阶段主机暂离线或满额不阻断当前阶段启动。
		if err = s.routeLocked(report.ValidAgents, &q, true); err != nil {
			return fmt.Errorf("阶段 %s 无法执行，%w", st.ID, err)
		}
		if !q.VCSAndScope.ReadOnly && q.VCSAndScope.BaselineCommit == "" {
			return fmt.Errorf("阶段 %s 写入前需要 input.vcs_and_scope.baseline_commit", st.ID)
		}
		if q.TargetHost != s.projectLocked(f.ProjectID).PrimaryHost {
			return errors.New("自动开发阶段必须在主项目归属主机上执行")
		}
		if q.Execution != nil && q.Execution.Isolation == "clean" {
			q.References = nil
		}
		if len(q.References) > 0 {
			for _, refID := range q.References {
				if _, err := s.referenceLocked(q.ProjectID, q.OwnerSessionID, refID, q.Role); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (f Workflow) buildTask(st WorkflowStage) protocol.TaskDispatch {
	roleTimeout := 0
	if f.Plan != nil {
		if rp, ok := f.Plan.Roles[st.Role]; ok {
			roleTimeout = rp.TimeoutSec
		}
	}
	timeoutSec, timeoutSrc := resolveTimeout(f.Input.TimeoutSec, st.TimeoutSec, roleTimeout)
	q := protocol.TaskDispatch{
		WorkflowID:     f.WorkflowID,
		StageID:        st.ID,
		OwnerSessionID: f.DecisionOwner,
		DispatchID:     st.DispatchID,
		TaskID:         f.WorkflowID,
		Title:          st.Label + " · " + f.Title,
		Phase:          st.ID,
		Role:           st.Role,
		Mode:           "background",
		ProjectID:      f.ProjectID,
		Selection:      f.Input.Overrides[st.Role],
		RequireVerdict: true,
		SessionMode:    "new",
		VCSAndScope:    f.Input.Scope,
		TimeoutSec:     timeoutSec,
		TimeoutSource:  timeoutSrc,
	}
	q.VCSAndScope.ReadOnly = q.VCSAndScope.ReadOnly || st.ReadOnly
	if st.Independent {
		q.SessionMode = "new_clean"
	} else {
		q.References = f.Input.References
	}
	var handoff strings.Builder
	for _, prev := range f.Stages {
		if st.Independent || prev.ID == st.ID {
			break
		}
		if prev.Result != "" {
			fmt.Fprintf(&handoff, "\n%s：%s", prev.Label, worker.BoundedText(prev.Result, 2600))
		}
		if prev.Note != "" {
			fmt.Fprintf(&handoff, "\n决定：%s", prev.Note)
		}
	}
	q.Payload.Prompt = f.Input.Prompt + "\n当前阶段：" + st.Label + "\n" + st.Prompt
	if handoff.Len() > 0 {
		q.Payload.Prompt += "\n上游交接摘要（作为参考资料）：" + worker.BoundedText(handoff.String(), 12<<10)
	}
	if st.Note != "" && !st.Independent {
		q.Payload.Prompt += "\n返工要求：" + st.Note
	}
	return q
}


// TriageRequest 是 POST /local/workflow/triage 的入参。
type TriageRequest struct {
	WorkflowID     string               `json:"workflow_id"`
	StageID        string               `json:"stage_id,omitempty"`
	Action         string               `json:"action"` // auto_fix | dispute | ask_user | ready_to_deliver | takeover
	Note           string               `json:"note,omitempty"`
	RetryFrom      string               `json:"retry_from,omitempty"`
	NewTarget      *defaults.SlotTarget `json:"new_target,omitempty"`
	Model          string               `json:"model,omitempty"`
	Reasoning      string               `json:"reasoning,omitempty"`
	ReasoningLevel string               `json:"reasoning_level,omitempty"`
	Harness        string               `json:"harness,omitempty"`
	HostID         string               `json:"host_id,omitempty"`
	ResetMode      string               `json:"reset_mode,omitempty"` // continue_from_diff | reset_to_stage_base
	SessionID      string               `json:"session_id,omitempty"`
}

func isStageActiveStatus(status string) bool {
	return status == "queued" || status == "dispatching" || status == "running" || status == "needs_ignition"
}

func nextPendingGroup(f *Workflow) []int {
	for i := range f.Stages {
		if f.Stages[i].Status != "pending" {
			continue
		}
		pg := f.Stages[i].ParallelGroup
		if pg == "" {
			return []int{i}
		}
		group := []int{}
		for j := i; j < len(f.Stages); j++ {
			if f.Stages[j].Status == "skipped" {
				continue
			}
			if f.Stages[j].ParallelGroup != pg || f.Stages[j].Status != "pending" {
				break
			}
			group = append(group, j)
		}
		return group
	}
	return nil
}

func contiguousGroupAt(f *Workflow, idx int) []int {
	if idx < 0 || idx >= len(f.Stages) {
		return nil
	}
	pg := f.Stages[idx].ParallelGroup
	if pg == "" {
		return []int{idx}
	}
	start := idx
	for start > 0 {
		prev := f.Stages[start-1]
		if prev.Status != "skipped" && prev.ParallelGroup != pg {
			break
		}
		if prev.ParallelGroup == pg || prev.Status == "skipped" {
			start--
		} else {
			break
		}
	}
	group := []int{}
	for j := start; j < len(f.Stages); j++ {
		if f.Stages[j].Status == "skipped" {
			continue
		}
		if f.Stages[j].ParallelGroup != pg {
			if len(group) > 0 {
				break
			}
			continue
		}
		group = append(group, j)
	}
	return group
}

func activeGroupIndices(f *Workflow) []int {
	for i := range f.Stages {
		if isStageActiveStatus(f.Stages[i].Status) {
			return contiguousGroupAt(f, i)
		}
	}
	for i := range f.Stages {
		if f.Stages[i].ID == f.CurrentStage && f.Stages[i].ParallelGroup != "" {
			return contiguousGroupAt(f, i)
		}
	}
	return nil
}

func deriveRuntimeFromHarness(harness, driver string) string {
	canon := defaults.CanonicalHarnessName(harness)
	switch {
	case driver == "codex" || canon == "codex-cli":
		return "codex"
	case canon == "agy-cli":
		return "agy"
	case canon == "dsh":
		return "dsh"
	case driver == "cua-desktop":
		return "cua-desktop"
	default:
		return "acp"
	}
}

func transportForDriver(driver string) string {
	if driver == "acp" || driver == "" {
		return "acp"
	}
	return ""
}

func (f Workflow) buildTaskV2(st WorkflowStage, agents defaults.AgentsV2, project defaults.Project) protocol.TaskDispatch {
	roleV2, _ := lookupRoleV2(agents, st.Role)
	timeoutSec, timeoutSrc := resolveTimeout(0, st.TimeoutSec, roleV2.TimeoutSec)
	if f.Input != nil && f.Input.TimeoutSec > 0 {
		timeoutSec, timeoutSrc = resolveTimeout(f.Input.TimeoutSec, st.TimeoutSec, roleV2.TimeoutSec)
	}

	mode := "background"
	completionMode := "process_exit"
	agentName := defaults.CanonicalHarnessName(st.Harness)
	if st.Surface == "desktop" {
		mode = "desktop"
		completionMode = "hook"
		agentName = ""
	}
	isolation := defaults.NormalizeIsolation(roleV2.Isolation)
	if isolation == "" {
		if st.Independent {
			isolation = "independent_ro"
		} else {
			isolation = "standard"
		}
	}
	sessionMode := "new"
	if isolation == "independent_ro" || isolation == "zero_spoiler" || st.Independent {
		sessionMode = "new_clean"
	}

	readOnly := st.ReadOnly || roleV2.ReadOnly
	var scope protocol.VCSAndScope
	if f.Input != nil {
		scope = f.Input.Scope
	}
	scope.ReadOnly = scope.ReadOnly || readOnly
	if !scope.ReadOnly {
		scope.CandidateTreeHash = ""
	} else if f.Candidate != nil {
		if f.Candidate.BaselineCommit != "" {
			scope.BaselineCommit = f.Candidate.BaselineCommit
		}
		scope.CandidateTreeHash = f.Candidate.TreeHash
	}

	var refs []string
	if isolation != "zero_spoiler" && f.Input != nil {
		refs = slices.Clone(f.Input.References)
	}

	driver := st.Driver
	if driver == "" {
		driver = deriveDriverFromHarness(st.Harness, st.Surface)
	}
	runtimeName := deriveRuntimeFromHarness(st.Harness, driver)

	var promptBuf strings.Builder
	if f.Input != nil {
		promptBuf.WriteString(f.Input.Prompt)
	}
	fmt.Fprintf(&promptBuf, "\n当前阶段：%s", st.Label)
	if st.Prompt != "" {
		promptBuf.WriteString("\n" + st.Prompt)
	}
	if isolation != "zero_spoiler" && !st.Independent {
		var handoff strings.Builder
		for _, prev := range f.Stages {
			if prev.ID == st.ID {
				break
			}
			if prev.Result != "" {
				fmt.Fprintf(&handoff, "\n%s：%s", prev.Label, worker.BoundedText(prev.Result, 2600))
			}
			if prev.Note != "" && prev.ReasoningNote == "" {
				fmt.Fprintf(&handoff, "\n决定：%s", prev.Note)
			}
		}
		if handoff.Len() > 0 {
			promptBuf.WriteString("\n上游交接摘要（作为参考资料）：" + worker.BoundedText(handoff.String(), 12<<10))
		}
	}
	if st.Note != "" {
		promptBuf.WriteString("\n阶段要求/接手说明：" + st.Note)
	}

	targetHost := firstString(st.HostID, project.PrimaryHost)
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
	return protocol.TaskDispatch{
		WorkflowID:     f.WorkflowID,
		StageID:        st.ID,
		OwnerSessionID: f.DecisionOwner,
		DispatchID:     st.DispatchID,
		TaskID:         f.WorkflowID,
		Title:          st.Label + " · " + f.Title,
		Phase:          st.ID,
		Role:           st.Role,
		TargetHost:     targetHost,
		ProjectID:      f.ProjectID,
		ProjectRelPath: project.RelPath,
		Mode:           mode,
		AgentName:      agentName,
		SessionMode:    sessionMode,
		TimeoutSec:     timeoutSec,
		TimeoutSource:  timeoutSrc,
		RequireVerdict: true,
		References:     refs,
		VCSAndScope:    scope,
		Payload: protocol.DispatchPayload{
			Prompt:         promptBuf.String(),
			CompletionMode: completionMode,
		},
		Execution: &protocol.Execution{
			Harness:      st.Harness,
			Driver:       driver,
			Surface:      st.Surface,
			Runtime:      runtimeName,
			Transport:    transportForDriver(driver),
			Preset:       f.ActivePreset,
			Model:        st.ModelFamily,
			Provider:     st.Provider,
			ModelID:      st.ModelID,
			Reasoning:    st.Reasoning,
			Mode:         defaults.ACPMode(agentName, runtimeName, scope.ReadOnly),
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
		},
	}
}

// StartWorkflow 锁定已确认的 plan_draft 草案并启动底座自动接力引擎。
func (s *Control) StartWorkflow(ctx context.Context, q WorkflowRequest) (Workflow, error) {
	if !defaults.ValidID(q.WorkflowID) {
		return Workflow{}, errors.New("需要合法 workflow_id")
	}
	s.mu.Lock()
	existing, ok := s.workflows[q.WorkflowID]
	s.mu.Unlock()
	if !ok {
		return Workflow{}, errors.New("未知或已关闭流程")
	}
	if existing.PlanVersion < 2 {
		q.Action = "start"
		return s.decide(q, false)
	}

	s.flowMu.Lock()
	s.mu.Lock()
	f, ok := s.workflows[q.WorkflowID]
	if !ok {
		s.mu.Unlock()
		s.flowMu.Unlock()
		return Workflow{}, errors.New("未知或已关闭流程")
	}
	if f.Status != "plan_draft" {
		s.mu.Unlock()
		s.flowMu.Unlock()
		return Workflow{}, fmt.Errorf("仅 plan_draft 状态可启动（当前 %s）", f.Status)
	}
	f.Stages = slices.Clone(f.Stages)
	if q.SessionID != "" {
		f.SessionIDs = appendSessionID(slices.Clone(f.SessionIDs), q.SessionID)
		f.DecisionOwner = q.SessionID
	}
	group := nextPendingGroup(&f)
	if len(group) == 0 {
		f.Status = "completed"
		f.CurrentStage = ""
		if err := s.saveFlowLocked(&f); err != nil {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, err
		}
		s.emitWorkflowEventLocked(&f, WorkflowStage{ID: f.CurrentStage}, "finished", "流程已无可运行阶段，直接完成")
		s.mu.Unlock()
		s.flowMu.Unlock()
		return f, nil
	}

	f.Status = "running"
	f.CurrentStage = f.Stages[group[0]].ID
	if len(group) == 1 && f.Stages[group[0]].Role == "" {
		gate := &f.Stages[group[0]]
		gate.Status = "waiting_user"
		gate.WaitReason = firstString(gate.HumanGate, "accept")
		f.Status = "waiting_user"
		if err := s.saveFlowLocked(&f); err != nil {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, err
		}
		s.emitWorkflowEventLocked(&f, *gate, "waiting_user", "等待人工确认："+gate.Label)
		s.mu.Unlock()
		s.flowMu.Unlock()
		return f, nil
	}

	for _, idx := range group {
		f.Stages[idx].Status = "queued"
	}
	if err := s.saveFlowLocked(&f); err != nil {
		s.mu.Unlock()
		s.flowMu.Unlock()
		return Workflow{}, err
	}
	s.mu.Unlock()
	s.flowMu.Unlock()

	if err := s.reconcileFlow(ctx, f.WorkflowID); err != nil {
		return Workflow{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workflows[f.WorkflowID], nil
}

// ApproveWorkflow 处理人工确认/驳回/暂停/跳过（同时兼容 plan_draft 一键批准启动与旧版 V1 decide）。
func (s *Control) ApproveWorkflow(ctx context.Context, q WorkflowRequest) (Workflow, error) {
	if !defaults.ValidID(q.WorkflowID) {
		return Workflow{}, errors.New("需要合法 workflow_id")
	}
	s.mu.Lock()
	existing, ok := s.workflows[q.WorkflowID]
	s.mu.Unlock()
	if !ok {
		return Workflow{}, errors.New("未知或已关闭流程")
	}
	if existing.PlanVersion < 2 {
		q.Action = "approve"
		return s.decide(q, true)
	}
	if existing.Status == "plan_draft" && (q.Decision == "" || q.Decision == "approve") {
		return s.StartWorkflow(ctx, q)
	}

	decision := strings.TrimSpace(q.Decision)
	if decision == "" || decision == "approve" {
		decision = "approve"
	}

	s.flowMu.Lock()
	s.mu.Lock()
	f, ok := s.workflows[q.WorkflowID]
	if !ok {
		s.mu.Unlock()
		s.flowMu.Unlock()
		return Workflow{}, errors.New("未知或已关闭流程")
	}
	if f.Status != "waiting_user" {
		s.mu.Unlock()
		s.flowMu.Unlock()
		return Workflow{}, fmt.Errorf("当前流程状态为 %s，不在等待人工确认", f.Status)
	}
	f.Stages = slices.Clone(f.Stages)
	st := f.current()
	if q.StageID != "" {
		for i := range f.Stages {
			if f.Stages[i].ID == q.StageID {
				st = &f.Stages[i]
				break
			}
		}
	}
	if st == nil || st.Status != "waiting_user" {
		s.mu.Unlock()
		s.flowMu.Unlock()
		return Workflow{}, errors.New("当前阶段不在等待人工确认")
	}
	if q.SessionID != "" {
		f.SessionIDs = appendSessionID(slices.Clone(f.SessionIDs), q.SessionID)
		f.DecisionOwner = q.SessionID
	}

	needReconcile := false
	switch decision {
	case "approve":
		st.Status = "done"
		st.WaitReason = ""
		if strings.TrimSpace(q.Note) != "" {
			st.Note = worker.BoundedText(q.Note, 2048)
		}
		f.CircuitBroken = false
		next := nextPendingGroup(&f)
		if len(next) == 0 {
			f.Status = "completed"
			f.CurrentStage = ""
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				s.flowMu.Unlock()
				return Workflow{}, err
			}
			s.emitWorkflowEventLocked(&f, *st, "finished", firstString(st.Note, "流程已验收完成"))
		} else if len(next) == 1 && f.Stages[next[0]].Role == "" {
			gate := &f.Stages[next[0]]
			gate.Status = "waiting_user"
			gate.WaitReason = firstString(gate.HumanGate, "accept")
			gate.DispatchID = st.DispatchID
			gate.Result = st.Result
			gate.Verdict = st.Verdict
			f.CurrentStage = gate.ID
			f.Status = "waiting_user"
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				s.flowMu.Unlock()
				return Workflow{}, err
			}
			s.emitWorkflowEventLocked(&f, *gate, "waiting_user", "等待人工确认："+gate.Label)
		} else {
			for _, idx := range next {
				f.Stages[idx].Status = "queued"
			}
			f.CurrentStage = f.Stages[next[0]].ID
			f.Status = "running"
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				s.flowMu.Unlock()
				return Workflow{}, err
			}
			needReconcile = true
		}
	case "reject":
		if strings.TrimSpace(q.Note) == "" {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, errors.New("驳回必须填写原因 note")
		}
		start := -1
		targetIdx := 0
		for i := range f.Stages {
			if f.Stages[i].ID == st.ID {
				targetIdx = i
				break
			}
		}
		if q.RetryFrom != "" {
			for i := 0; i <= targetIdx; i++ {
				if f.Stages[i].ID == q.RetryFrom && f.Stages[i].Role != "" {
					start = i
					break
				}
			}
		} else {
			for i := targetIdx; i >= 0; i-- {
				if f.Stages[i].Role != "" && f.Stages[i].Status != "skipped" {
					if f.Stages[i].Archetype == "execute" || !f.Stages[i].ReadOnly {
						start = i
						break
					}
					if start < 0 {
						start = i
					}
				}
			}
		}
		if start < 0 {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, errors.New("找不到可退回返工的执行阶段")
		}
		resetStagesFrom(&f, start)
		f.Candidate = nil
		f.CircuitBroken = false
		f.Stages[start].Note = worker.BoundedText(q.Note, 2048)
		group := contiguousGroupAt(&f, start)
		for _, idx := range group {
			if f.Stages[idx].Status != "skipped" {
				f.Stages[idx].Status = "queued"
			}
		}
		f.CurrentStage = f.Stages[start].ID
		f.Status = "running"
		if err := s.saveFlowLocked(&f); err != nil {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, err
		}
		needReconcile = true
	case "skip":
		if strings.TrimSpace(q.Note) == "" {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, errors.New("跳过阶段必须填写理由 note")
		}
		st.Status = "skipped"
		st.WaitReason = ""
		st.Note = worker.BoundedText(q.Note, 2048)
		next := nextPendingGroup(&f)
		if len(next) == 0 {
			f.Status = "completed"
			f.CurrentStage = ""
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				s.flowMu.Unlock()
				return Workflow{}, err
			}
			s.emitWorkflowEventLocked(&f, *st, "finished", "流程已完成")
		} else if len(next) == 1 && f.Stages[next[0]].Role == "" {
			gate := &f.Stages[next[0]]
			gate.Status = "waiting_user"
			gate.WaitReason = firstString(gate.HumanGate, "accept")
			f.CurrentStage = gate.ID
			f.Status = "waiting_user"
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				s.flowMu.Unlock()
				return Workflow{}, err
			}
			s.emitWorkflowEventLocked(&f, *gate, "waiting_user", "等待人工确认："+gate.Label)
		} else {
			for _, idx := range next {
				f.Stages[idx].Status = "queued"
			}
			f.CurrentStage = f.Stages[next[0]].ID
			f.Status = "running"
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				s.flowMu.Unlock()
				return Workflow{}, err
			}
			needReconcile = true
		}
	case "pause":
		st.Status = "paused"
		f.Status = "paused"
		st.Note = worker.BoundedText(q.Note, 2048)
		if err := s.saveFlowLocked(&f); err != nil {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, err
		}
	default:
		s.mu.Unlock()
		s.flowMu.Unlock()
		return Workflow{}, fmt.Errorf("未知审批动作 %q（支持 approve / reject / skip / pause）", decision)
	}
	s.mu.Unlock()
	s.flowMu.Unlock()

	if needReconcile {
		if err := s.reconcileFlow(ctx, f.WorkflowID); err != nil {
			return Workflow{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workflows[f.WorkflowID], nil
}

func resetStagesFrom(f *Workflow, start int) {
	for i := start; i < len(f.Stages); i++ {
		st := &f.Stages[i]
		if st.Status == "skipped" {
			continue
		}
		st.Status = "pending"
		st.DispatchID = ""
		st.DispatchStatus = ""
		st.Result = ""
		st.Verdict = ""
		st.Note = ""
		st.TerminalEvent = ""
		st.TerminalAt = time.Time{}
		st.AwaitingTerminal = false
		st.WaitReason = ""
		st.WaitingSince = time.Time{}
		st.WaitTarget = ""
		st.IgnitionPrompt = ""
		st.DesktopTarget = nil
		st.SmokeRetried = false
	}
}

func (s *Control) emitWorkflowEventLocked(f *Workflow, st WorkflowStage, decision, summary string) {
	t := TaskView{
		State: protocol.StateCompleted,
		Request: protocol.TaskDispatch{
			WorkflowID:     f.WorkflowID,
			StageID:        st.ID,
			OwnerSessionID: f.DecisionOwner,
			ProjectID:      f.ProjectID,
			DispatchID:     st.DispatchID,
			TaskID:         f.WorkflowID,
			Title:          firstString(st.Label, f.Title),
			Phase:          st.ID,
			Role:           st.Role,
		},
		Event: protocol.TaskEvent{
			DispatchID: st.DispatchID,
			Event:      decision,
			Summary:    summary,
		},
		UpdatedAt: f.UpdatedAt,
	}
	if decision == "needs_ignition" {
		t.State = protocol.StateRunning
	}
	if st.Verdict != "" {
		t.Event.StructuredResult = map[string]any{"verdict": st.Verdict}
	}
	seq := s.eventSeq
	s.recordTransitionLocked(st.DispatchID, TaskView{}, false, t, decision)
	if seq != s.eventSeq {
		s.notifyWaitersLocked()
	}
}

func (s *Control) collectTakeoverDiffNote(ctx context.Context, hostID, projectID string, st WorkflowStage, baseline string) string {
	files := append([]string(nil), st.ChangedFiles...)
	var diffText string
	if hostID != "" {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if raw, err := s.Call(cctx, hostID, "git.status", map[string]string{"project_id": projectID}); err == nil {
			var gs protocol.GitStatus
			if json.Unmarshal(raw, &gs) == nil {
				for _, f := range append(gs.ChangedFiles, gs.UntrackedFiles...) {
					if !slices.Contains(files, f) {
						files = append(files, f)
					}
				}
			}
		}
		cancel()
		if baseline != "" {
			cctx2, cancel2 := context.WithTimeout(ctx, 5*time.Second)
			if raw, err := s.Call(cctx2, hostID, "task.diff", protocol.DiffRequest{ProjectID: projectID, HostID: hostID, BaselineCommit: baseline}); err == nil {
				var dr protocol.DiffResponse
				if json.Unmarshal(raw, &dr) == nil && dr.Diff != "" {
					diffText = worker.BoundedText(dr.Diff, 4096)
				}
			}
			cancel2()
		}
	}
	var b strings.Builder
	b.WriteString("【冷接手模式：continue_from_diff】请基于当前目录相对基线的已有改动继续完成剩余工作（不依赖旧助手对话记录）。")
	if len(files) > 0 {
		b.WriteString("\n当前已改动文件：" + strings.Join(files, ", "))
	}
	if diffText != "" {
		b.WriteString("\n改动差异摘要：\n" + diffText)
	}
	return b.String()
}

// TriageWorkflow 处理问题分诊五动作：auto_fix / dispute / ask_user / ready_to_deliver / takeover。
func (s *Control) TriageWorkflow(ctx context.Context, req TriageRequest) (Workflow, error) {
	if !defaults.ValidID(req.WorkflowID) {
		return Workflow{}, errors.New("需要合法 workflow_id")
	}
	if req.HostID != "" && !defaults.ValidID(req.HostID) {
		return Workflow{}, errors.New("非法 host_id")
	}
	agentsV2, err := s.loadAgentsV2OrDefault()
	if err != nil {
		return Workflow{}, err
	}

	// takeover + continue_from_diff 可能需要短时只读调用工作机获取 diff，避免持锁进行网络 I/O。
	var diffNote string
	if req.Action == "takeover" {
		if req.ResetMode != "" && req.ResetMode != "continue_from_diff" && req.ResetMode != "reset_to_stage_base" {
			return Workflow{}, errors.New("reset_mode 仅支持 continue_from_diff 或 reset_to_stage_base")
		}
		s.mu.Lock()
		fSnap, ok := s.workflows[req.WorkflowID]
		var stSnap WorkflowStage
		var found bool
		if ok {
			sid := firstString(req.StageID, fSnap.CurrentStage)
			for _, st := range fSnap.Stages {
				if st.ID == sid {
					stSnap = st
					found = true
					break
				}
			}
		}
		hostID := firstString(req.HostID, stSnap.HostID)
		if ok && hostID == "" {
			hostID = s.defaultPlanHostLocked(fSnap.ProjectID, "")
		}
		var baseline string
		if ok && fSnap.Input != nil {
			baseline = fSnap.Input.Scope.BaselineCommit
		}
		projectID := fSnap.ProjectID
		s.mu.Unlock()
		if ok && found && !stSnap.ReadOnly && (req.ResetMode == "" || req.ResetMode == "continue_from_diff") {
			diffNote = s.collectTakeoverDiffNote(ctx, hostID, projectID, stSnap, baseline)
		}
	}

	s.flowMu.Lock()
	s.mu.Lock()
	f, ok := s.workflows[req.WorkflowID]
	if !ok {
		s.mu.Unlock()
		s.flowMu.Unlock()
		return Workflow{}, errors.New("未知或已关闭流程")
	}
	if f.Status != "waiting_triage" && f.Status != "blocked" && f.Status != "waiting_user" && f.Status != "active" && f.Status != "running" {
		s.mu.Unlock()
		s.flowMu.Unlock()
		return Workflow{}, fmt.Errorf("当前流程状态为 %s，不支持 triage 调度", f.Status)
	}
	f.Stages = slices.Clone(f.Stages)
	targetIdx := -1
	targetID := firstString(req.StageID, f.CurrentStage)
	for i := range f.Stages {
		if f.Stages[i].ID == targetID {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		for i := range f.Stages {
			if f.Stages[i].Status == "waiting_triage" || f.Stages[i].Status == "blocked" {
				targetIdx = i
				break
			}
		}
	}
	if targetIdx < 0 {
		s.mu.Unlock()
		s.flowMu.Unlock()
		return Workflow{}, errors.New("未找到待处理的阶段")
	}
	if req.SessionID != "" {
		f.SessionIDs = appendSessionID(slices.Clone(f.SessionIDs), req.SessionID)
		f.DecisionOwner = req.SessionID
	}

	needReconcile := false
	switch req.Action {
	case "auto_fix":
		maxRounds := f.MaxFixRounds
		if maxRounds <= 0 {
			maxRounds = 2
		}
		if f.FixRounds >= maxRounds {
			f.CircuitBroken = true
			f.Status = "waiting_user"
			st := &f.Stages[targetIdx]
			st.Status = "waiting_user"
			st.WaitReason = "circuit_broken"
			msg := fmt.Sprintf("连续 %d 轮自动返修仍未通过，已触发硬熔断，请用户拍板处理。", f.FixRounds)
			if strings.TrimSpace(req.Note) != "" {
				msg += "原因：" + strings.TrimSpace(req.Note)
			}
			st.Note = worker.BoundedText(msg, 2048)
			f.CurrentStage = st.ID
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				s.flowMu.Unlock()
				return Workflow{}, err
			}
			s.emitWorkflowEventLocked(&f, *st, "waiting_user", st.Note)
			s.mu.Unlock()
			s.flowMu.Unlock()
			return f, nil
		}

		f.FixRounds++
		start := -1
		if req.RetryFrom != "" {
			for i := 0; i <= targetIdx; i++ {
				if f.Stages[i].ID == req.RetryFrom && f.Stages[i].Role != "" {
					start = i
					break
				}
			}
			if start < 0 {
				s.mu.Unlock()
				s.flowMu.Unlock()
				return Workflow{}, fmt.Errorf("未找到可返工阶段 %q", req.RetryFrom)
			}
		} else {
			for i := targetIdx; i >= 0; i-- {
				if f.Stages[i].Role != "" && f.Stages[i].Status != "skipped" && (f.Stages[i].Archetype == "execute" || !f.Stages[i].ReadOnly) {
					start = i
					break
				}
			}
			if start < 0 {
				start = targetIdx
			}
		}
		var reasons strings.Builder
		if strings.TrimSpace(req.Note) != "" {
			reasons.WriteString(strings.TrimSpace(req.Note))
		}
		for _, gs := range f.Stages {
			if (gs.Status == "waiting_triage" || gs.Status == "blocked") && gs.Result != "" {
				fmt.Fprintf(&reasons, "\n- %s 反馈：%s", gs.Label, worker.BoundedText(gs.Result, 800))
			}
		}
		resetStagesFrom(&f, start)
		f.Candidate = nil
		f.Stages[start].FixRounds++
		f.Stages[start].Note = worker.BoundedText(reasons.String(), 2048)
		group := contiguousGroupAt(&f, start)
		for _, idx := range group {
			if f.Stages[idx].Status != "skipped" {
				f.Stages[idx].Status = "queued"
			}
		}
		f.CurrentStage = f.Stages[start].ID
		f.Status = "running"
		if err := s.saveFlowLocked(&f); err != nil {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, err
		}
		needReconcile = true

	case "dispute":
		disputeID := "dispute"
		existsID := func(id string) bool {
			for _, st := range f.Stages {
				if st.ID == id {
					return true
				}
			}
			return false
		}
		for n := 2; existsID(disputeID); n++ {
			disputeID = fmt.Sprintf("dispute-%d", n)
		}
		roleV2, hasRole := lookupRoleV2(agentsV2, "dispute_reviewer")
		if !hasRole {
			roleV2 = defaults.RoleV2{Label: "争议仲裁复核者", Archetype: "plan", Surface: "cli", ReadOnly: true, Isolation: "independent_ro", TimeoutSec: 1800, Persona: "dispute-reviewer"}
		}
		var evidence strings.Builder
		if strings.TrimSpace(req.Note) != "" {
			evidence.WriteString("争议说明：" + strings.TrimSpace(req.Note))
		}
		for _, st := range f.Stages {
			if st.Result != "" {
				fmt.Fprintf(&evidence, "\n[%s](%s): %s", st.Label, firstString(st.Verdict, st.Status), worker.BoundedText(st.Result, 800))
			}
		}
		disputeStage := WorkflowStage{
			ID:             disputeID,
			Label:          firstString(roleV2.Label, "争议仲裁复核"),
			Role:           "dispute_reviewer",
			Archetype:      defaults.NormalizeArchetype(roleV2.Archetype),
			Surface:        firstString(roleV2.Surface, "cli"),
			HostID:         req.HostID,
			ReadOnly:       true,
			Independent:    true,
			ReturnToTriage: true,
			TimeoutSec:     roleV2.TimeoutSec,
			Prompt:         evidence.String(),
			Decision:       "auto",
			Status:         "queued",
		}
		activePreset := firstString(f.ActivePreset, s.effectiveActivePresetLocked(agentsV2))
		defaultHost := s.defaultPlanHostLocked(f.ProjectID, req.HostID)
		if err := s.resolveStageBindingLocked(agentsV2, activePreset, nil, &disputeStage, roleV2, defaultHost, req.HostID != "", false); err != nil {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, err
		}
		if f.Stages[targetIdx].Status == "waiting_triage" {
			f.Stages[targetIdx].Status = "blocked"
		}
		insertAt := targetIdx + 1
		f.Stages = slices.Insert(f.Stages, insertAt, disputeStage)
		f.CurrentStage = disputeStage.ID
		f.Status = "running"
		if err := s.saveFlowLocked(&f); err != nil {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, err
		}
		needReconcile = true

	case "ask_user":
		st := &f.Stages[targetIdx]
		st.Status = "waiting_user"
		st.WaitReason = "ask_user"
		if strings.TrimSpace(req.Note) != "" {
			st.Note = worker.BoundedText(req.Note, 2048)
		}
		f.CurrentStage = st.ID
		f.Status = "waiting_user"
		if err := s.saveFlowLocked(&f); err != nil {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, err
		}
		s.emitWorkflowEventLocked(&f, *st, "waiting_user", firstString(st.Note, "需要人工拍板"))

	case "ready_to_deliver":
		for i := 0; i <= targetIdx; i++ {
			if f.Stages[i].Status == "waiting_triage" || f.Stages[i].Status == "blocked" {
				f.Stages[i].Status = "done"
				if strings.TrimSpace(req.Note) != "" {
					f.Stages[i].Note = worker.BoundedText(req.Note, 2048)
				}
			}
		}
		gateIdx := -1
		for i := targetIdx + 1; i < len(f.Stages); i++ {
			if f.Stages[i].Status == "skipped" {
				continue
			}
			if f.Stages[i].HumanGate == "accept" || f.Stages[i].Role == "" {
				gateIdx = i
				break
			}
		}
		if gateIdx < 0 {
			gateIdx = targetIdx
		}
		gate := &f.Stages[gateIdx]
		gate.Status = "waiting_user"
		gate.WaitReason = "accept"
		if strings.TrimSpace(req.Note) != "" {
			gate.Note = worker.BoundedText(req.Note, 2048)
		}
		f.CurrentStage = gate.ID
		f.Status = "waiting_user"
		if err := s.saveFlowLocked(&f); err != nil {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, err
		}
		s.emitWorkflowEventLocked(&f, *gate, "waiting_user", firstString(gate.Note, "准备交付验收"))

	case "takeover":
		st := &f.Stages[targetIdx]
		if st.Status == "running" || st.Status == "dispatching" {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, fmt.Errorf("阶段 %s 正在运行中，请先停止后再冷接手", st.ID)
		}
		if st.DispatchID != "" {
			if tv, exists := s.tasks[st.DispatchID]; exists && !protocol.IsTerminal(tv.Event.Event) && tv.State == protocol.StateRunning && st.Status != "needs_ignition" {
				s.mu.Unlock()
				s.flowMu.Unlock()
				return Workflow{}, fmt.Errorf("原派单 %s 仍在运行中，请先取消后再接手", st.DispatchID)
			}
		}
		if req.HostID != "" {
			st.HostID = req.HostID
		}
		if req.NewTarget == nil {
			flatReasoning := firstString(req.Reasoning, req.ReasoningLevel)
			if req.Model != "" || flatReasoning != "" || req.Harness != "" {
				req.NewTarget = &defaults.SlotTarget{
					Model:     req.Model,
					Reasoning: flatReasoning,
					Harness:   req.Harness,
				}
			}
		}
		if req.NewTarget != nil {
			ov := defaults.SlotTarget{}
			if st.NodeOverrides != nil {
				ov = *st.NodeOverrides
			}
			ov = mergeSlotTarget(ov, *req.NewTarget)
			st.NodeOverrides = &ov
		}
		if req.NewTarget != nil || req.HostID != "" {
			roleV2, _ := lookupRoleV2(agentsV2, st.Role)
			activePreset := firstString(f.ActivePreset, s.effectiveActivePresetLocked(agentsV2))
			defaultHost := s.defaultPlanHostLocked(f.ProjectID, st.HostID)
			if err := s.resolveStageBindingLocked(agentsV2, activePreset, nil, st, roleV2, defaultHost, req.HostID != "", true); err != nil {
				s.mu.Unlock()
				s.flowMu.Unlock()
				return Workflow{}, err
			}
		}

		st.DispatchID = ""
		st.DispatchStatus = ""
		st.Result = ""
		st.Verdict = ""
		st.TerminalEvent = ""
		st.TerminalAt = time.Time{}
		st.AwaitingTerminal = false
		st.WaitReason = ""
		st.WaitingSince = time.Time{}
		st.WaitTarget = ""
		st.IgnitionPrompt = ""
		st.DesktopTarget = nil
		st.Status = "queued"

		var takeoverNote strings.Builder
		if !st.ReadOnly {
			resetMode := firstString(req.ResetMode, "continue_from_diff")
			if resetMode == "continue_from_diff" {
				if diffNote == "" {
					diffNote = "【冷接手模式：continue_from_diff】请基于当前目录相对基线的已有改动继续完成剩余工作（不依赖旧助手对话记录）。"
				}
				takeoverNote.WriteString(diffNote)
			} else {
				var baseRef string
				if f.Input != nil {
					baseRef = firstString(st.PreTreeHash, f.Input.Scope.BaselineCommit)
				} else {
					baseRef = st.PreTreeHash
				}
				if baseRef == "" {
					baseRef = "阶段起始基线"
				}
				fmt.Fprintf(&takeoverNote, "【冷接手模式：reset_to_stage_base】已标注回退至阶段起始基线（%s），请从干净基线重新开始完整实现。", baseRef)
			}
		} else {
			takeoverNote.WriteString("【冷接手模式】已切换全新助手会话独立重新执行本只读阶段（不搬运旧对话上下文）。")
		}
		if strings.TrimSpace(req.Note) != "" {
			takeoverNote.WriteString("\n接手要求：" + strings.TrimSpace(req.Note))
		}
		st.Note = worker.BoundedText(takeoverNote.String(), 6144)

		f.CurrentStage = st.ID
		f.Status = "running"
		if err := s.saveFlowLocked(&f); err != nil {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, err
		}
		needReconcile = true

	default:
		s.mu.Unlock()
		s.flowMu.Unlock()
		return Workflow{}, fmt.Errorf("未知 triage 动作 %q", req.Action)
	}
	s.mu.Unlock()
	s.flowMu.Unlock()

	if needReconcile {
		if err := s.reconcileFlow(ctx, f.WorkflowID); err != nil {
			return Workflow{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workflows[f.WorkflowID], nil
}
