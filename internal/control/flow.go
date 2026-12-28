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
	Prompt     string               `json:"prompt"`
	References []string             `json:"references,omitempty"`
	Scope      protocol.VCSAndScope `json:"vcs_and_scope,omitempty"`
	TimeoutSec int                  `json:"timeout_sec,omitempty"`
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

// nextPendingGroup 返回下一组待执行阶段的下标：无 parallel_group 的单个阶段，或连续同组阶段。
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

func (f *Workflow) current() *WorkflowStage {
	for i := range f.Stages {
		if f.Stages[i].ID == f.CurrentStage {
			return &f.Stages[i]
		}
	}
	return nil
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

// 交接摘要上限：单阶段 8 KiB、总计 24 KiB（UTF-8 安全截断）；完整产出通过路径提示引导下游直接读全文。
const (
	handoffStageMaxBytes = 8192
	handoffTotalMaxBytes = 24 << 10
)

// buildTask 把阶段计划绑定、岗位装备、隔离级别与上游交接合成为派单（不触网）。
func (f Workflow) buildTask(st WorkflowStage, agents defaults.AgentsConfig, project defaults.Project) protocol.TaskDispatch {
	role, _ := lookupRole(agents, st.Role)
	timeoutSec, timeoutSrc := resolveTimeout(0, st.TimeoutSec, role.TimeoutSec)
	if f.Input != nil && f.Input.TimeoutSec > 0 {
		timeoutSec, timeoutSrc = resolveTimeout(f.Input.TimeoutSec, st.TimeoutSec, role.TimeoutSec)
	}

	mode := "background"
	completionMode := "process_exit"
	harnessName := defaults.CanonicalHarnessName(st.Harness)
	if st.Surface == "desktop" {
		mode = "desktop"
		completionMode = "hook"
	}
	isolation := defaults.NormalizeIsolation(role.Isolation)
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

	readOnly := st.ReadOnly || role.ReadOnly
	var scope protocol.VCSAndScope
	if f.Input != nil {
		scope = f.Input.Scope
	}
	scope.ReadOnly = scope.ReadOnly || readOnly
	// 角色受限写入白名单：流程未显式限定写入范围且角色可写时，自动套用角色的 allowed_write_paths。
	if !scope.ReadOnly && len(scope.AllowedWritePaths) == 0 && len(role.AllowedWritePaths) > 0 {
		scope.AllowedWritePaths = slices.Clone(role.AllowedWritePaths)
	}
	if !scope.ReadOnly {
		scope.CandidateTreeHash = ""
	} else if f.Candidate != nil {
		if f.Candidate.BaselineCommit != "" {
			scope.BaselineCommit = f.Candidate.BaselineCommit
		}
		scope.CandidateTreeHash = f.Candidate.TreeHash
	}
	if mode == "desktop" && isolation == "zero_spoiler" {
		scope.BaselineCommit = ""
		scope.CandidateTreeHash = ""
	}

	// 参考项目只随常规会话下发：独立只读（new_clean）与零剧透会话都不可自动加载参考项目。
	var refs []string
	if isolation == "standard" && !st.Independent && f.Input != nil {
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
	// zero_spoiler 绝不注入上游交接；independent_ro 保持全新独立只读对话，同样不带入上游摘要。
	if isolation != "zero_spoiler" && !st.Independent {
		var handoff strings.Builder
		var fullTextHints []string
		for _, prev := range f.Stages {
			if prev.ID == st.ID {
				break
			}
			if prev.Result != "" {
				fmt.Fprintf(&handoff, "\n%s：%s", prev.Label, worker.BoundedText(prev.Result, handoffStageMaxBytes))
			}
			if prev.Note != "" && prev.ReasoningNote == "" {
				fmt.Fprintf(&handoff, "\n决定：%s", prev.Note)
			}
			if prev.Status != "skipped" {
				fullTextHints = append(fullTextHints, upstreamFullTextHints(prev)...)
			}
		}
		if handoff.Len() > 0 {
			promptBuf.WriteString("\n上游交接摘要（作为参考资料）：" + worker.BoundedText(handoff.String(), handoffTotalMaxBytes))
		}
		if len(fullTextHints) > 0 {
			promptBuf.WriteString("\n上游完整产出（请直接读取全文，不要只依赖摘要）：\n" + strings.Join(fullTextHints, "\n"))
		}
	}
	if st.Note != "" {
		promptBuf.WriteString("\n阶段要求/接手说明：" + st.Note)
	}

	targetHost := firstString(st.HostID, project.PrimaryHost)
	return protocol.TaskDispatch{
		WorkflowID:     f.WorkflowID,
		StageID:        st.ID,
		OwnerSessionID: f.DecisionOwner,
		DispatchID:     st.DispatchID,
		TaskID:         f.WorkflowID,
		Title:          st.Label + " · " + f.Title,
		Role:           st.Role,
		TargetHost:     targetHost,
		ProjectID:      f.ProjectID,
		ProjectRelPath: project.RelPath,
		Mode:           mode,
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
			Harness:      harnessName,
			Driver:       driver,
			Surface:      st.Surface,
			Runtime:      runtimeName,
			Transport:    transportForDriver(driver),
			Preset:       f.ActivePreset,
			Model:        st.ModelFamily,
			Provider:     st.Provider,
			ModelID:      st.ModelID,
			Reasoning:    st.Reasoning,
			Mode:         defaults.ACPMode(harnessName, runtimeName, scope.ReadOnly),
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
		},
	}
}

// upstreamFullTextHints 列出上游阶段可供下游直接读取全文的产出：项目内的改动/新增文档路径，以及归档在主控的完整报告。
func upstreamFullTextHints(prev WorkflowStage) []string {
	var hints []string
	if files := splitListUnique(prev.ChangedFiles); len(files) > 0 {
		hints = append(hints, fmt.Sprintf("- %s 改动文件（相对项目目录）：%s", prev.Label, strings.Join(files, ", ")))
	}
	if prev.ArtifactPath != "" {
		hints = append(hints, fmt.Sprintf("- %s 完整报告：%s（主控 workflows/<workflow_id>/ 目录下，仅主控本机项目可直接读取）", prev.Label, prev.ArtifactPath))
	}
	return hints
}

func splitListUnique(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// StartWorkflow 锁定已确认的 plan_draft 草案并启动底座自动接力引擎。
func (s *Control) StartWorkflow(ctx context.Context, q WorkflowRequest) (Workflow, error) {
	if !defaults.ValidID(q.WorkflowID) {
		return Workflow{}, errors.New("需要合法 workflow_id")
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
	relaySession(&f, q.SessionID)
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

// ApproveWorkflow 处理人工确认/驳回/暂停/跳过（plan_draft 状态下的一键批准等同启动）。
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
	relaySession(&f, q.SessionID)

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
			if q.SessionID == "" || q.SessionID != f.DecisionOwner {
				s.emitWorkflowEventLocked(&f, *st, "finished", firstString(st.Note, "流程已验收完成"))
			}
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
			if q.SessionID == "" || q.SessionID != f.DecisionOwner {
				s.emitWorkflowEventLocked(&f, *gate, "waiting_user", "等待人工确认："+gate.Label)
			}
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
		if unverifiedDispatchFrom(&f, start) >= 0 {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, errors.New("原派单状态未核对，禁止重派；请先对账原任务")
		}
		resetStagesFrom(&f, start)
		if clearsCandidateFrom(&f, start) {
			f.Candidate = nil
		}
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
			if q.SessionID == "" || q.SessionID != f.DecisionOwner {
				s.emitWorkflowEventLocked(&f, *st, "finished", "流程已完成")
			}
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
			if q.SessionID == "" || q.SessionID != f.DecisionOwner {
				s.emitWorkflowEventLocked(&f, *gate, "waiting_user", "等待人工确认："+gate.Label)
			}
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

// clearsCandidateFrom 判断从 start 起是否会重跑写阶段或定格阶段；纯重跑只读审查阶段须保留候选树供防漂移校验。
func clearsCandidateFrom(f *Workflow, start int) bool {
	for i := start; i < len(f.Stages); i++ {
		st := f.Stages[i]
		if st.Status == "skipped" {
			continue
		}
		if (st.Role != "" && !st.ReadOnly) || st.FreezeTree {
			return true
		}
	}
	return false
}

// unverifiedDispatchFrom 返回 from 起第一个「结论 unknown 且终态尚未写回台账」的阶段下标；-1 表示原派单均已核对。
// 工作机断线或超时后没有执行事实时，原派单可能仍在执行，重派会造成两个写操作同时改同一工作区。
func unverifiedDispatchFrom(f *Workflow, from int) int {
	for i := from; i < len(f.Stages); i++ {
		if st := f.Stages[i]; st.Verdict == "unknown" && st.TerminalEvent == "" && st.DispatchID != "" {
			return i
		}
	}
	return -1
}

// resetStagesFrom 把 start 及之后的非跳过阶段恢复为待执行：清空派单事实、会话续接点与报告归档路径。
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
		st.TimeoutResumes = 0
		st.ResumeSameStage = false
		st.SessionID = ""
		// 保留 LastSessionID / LastSessionKey 供返工与增量复审在主机/工具/模型未变时原地续接（takeover 会显式清空）。
		st.ArtifactPath = ""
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
	agents, err := s.loadAgentsConfigOrDefault()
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
	if f.Status != "waiting_triage" && f.Status != "blocked" && f.Status != "waiting_user" && f.Status != "running" {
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
	relaySession(&f, req.SessionID)

	needReconcile := false
	// 重派类动作（返工 / 冷接手）必须先核对原派单：结论为 unknown 且终态尚未写回台账时禁止再派一次同样的写操作。
	if req.Action == "auto_fix" || req.Action == "takeover" {
		from := 0
		if req.Action == "takeover" {
			from = targetIdx
		}
		if unverifiedDispatchFrom(&f, from) >= 0 {
			s.mu.Unlock()
			s.flowMu.Unlock()
			return Workflow{}, errors.New("原派单状态未核对，禁止重派；请先对账原任务")
		}
	}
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
		if clearsCandidateFrom(&f, start) {
			f.Candidate = nil
		}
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
		role, hasRole := lookupRole(agents, "dispute_reviewer")
		if !hasRole {
			role = defaults.RoleConfig{Label: "争议仲裁复核者", Archetype: "plan", Surface: "cli", ReadOnly: true, Isolation: "independent_ro", TimeoutSec: 1800, Persona: "dispute-reviewer"}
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
			Label:          firstString(role.Label, "争议仲裁复核"),
			Role:           "dispute_reviewer",
			Archetype:      defaults.NormalizeArchetype(role.Archetype),
			Surface:        firstString(role.Surface, "cli"),
			HostID:         req.HostID,
			ReadOnly:       true,
			Independent:    true,
			ReturnToTriage: true,
			TimeoutSec:     role.TimeoutSec,
			Prompt:         evidence.String(),
			Status:         "queued",
		}
		activePreset := firstString(f.ActivePreset, s.effectiveActivePresetLocked(agents))
		defaultHost := s.defaultPlanHostLocked(f.ProjectID, req.HostID)
		if err := s.resolveStageBindingLocked(agents, activePreset, nil, &disputeStage, role, defaultHost, req.HostID != "", false); err != nil {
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
		// 若由主控会话自身调用 ask_user，不向同一主会话回弹重复回调；侧边栏或外部触发时正常通知。
		if req.SessionID == "" || req.SessionID != f.DecisionOwner {
			s.emitWorkflowEventLocked(&f, *st, "waiting_user", firstString(st.Note, "需要人工拍板"))
		}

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
		if req.SessionID == "" || req.SessionID != f.DecisionOwner {
			s.emitWorkflowEventLocked(&f, *gate, "waiting_user", firstString(gate.Note, "准备交付验收"))
		}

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
			role, _ := lookupRole(agents, st.Role)
			activePreset := firstString(f.ActivePreset, s.effectiveActivePresetLocked(agents))
			defaultHost := s.defaultPlanHostLocked(f.ProjectID, st.HostID)
			if err := s.resolveStageBindingLocked(agents, activePreset, nil, st, role, defaultHost, req.HostID != "", true); err != nil {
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
		st.TimeoutResumes = 0
		st.ResumeSameStage = false
		st.SessionID = ""
		st.LastSessionID = ""
		st.LastSessionKey = ""
		st.ArtifactPath = ""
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
					baseRef = f.Input.Scope.BaselineCommit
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
