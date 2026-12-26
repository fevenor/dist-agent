package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
)

// 状态变更触发对账。空闲时不轮询，启动时扫描持久台账。
// queued 尚未尝试发送，dispatching/running 只认相同编号的执行事实。
func (s *Control) runFlows(ctx context.Context) {
	for {
		s.mu.Lock()
		type queueKey struct {
			id   string
			wait time.Time
		}
		items := []queueKey{}
		for id, f := range s.workflows {
			if f.Mode == "automatic" && f.Input != nil && (f.Status == "active" || f.Status == "running") {
				wt := f.UpdatedAt
				if st := f.current(); st != nil && !st.WaitingSince.IsZero() {
					wt = st.WaitingSince
				}
				items = append(items, queueKey{id: id, wait: wt})
			}
		}
		s.mu.Unlock()
		// 按入队时间与流程 ID 稳定排序（§5.2）。
		sort.Slice(items, func(i, j int) bool {
			if !items[i].wait.Equal(items[j].wait) {
				return items[i].wait.Before(items[j].wait)
			}
			return items[i].id < items[j].id
		})
		for _, item := range items {
			if ctx.Err() != nil {
				return
			}
			if err := s.reconcileFlow(ctx, item.id); err != nil {
				log.Printf("流程 %s 对账失败：%v", item.id, err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.flowWake:
		}
	}
}

func (s *Control) reconcileFlow(ctx context.Context, id string) error {
	s.flowMu.Lock()
	defer s.flowMu.Unlock()
	s.mu.Lock()
	f, ok := s.workflows[id]
	if !ok || f.Input == nil || f.Mode != "automatic" {
		s.mu.Unlock()
		return nil
	}
	if f.PlanVersion >= 2 {
		s.mu.Unlock()
		return s.reconcileFlowV2(ctx, id)
	}
	f.Stages = slices.Clone(f.Stages)
	st := f.current()
	if st == nil {
		s.mu.Unlock()
		return nil
	}
	switch st.Status {
	case "queued":
		// R02：等待临时容量不分配 dispatch_id、不增加 Attempts、不启动计时。
		pHost := s.projectLocked(f.ProjectID).PrimaryHost
		host := s.hosts[pHost]
		if host.State != protocol.HostOnline && host.State != protocol.HostBusy {
			if st.WaitReason == "" || st.WaitTarget != pHost {
				st.WaitReason = "等待主机上线或重连"
				if st.WaitingSince.IsZero() {
					st.WaitingSince = time.Now().UTC()
				}
				st.WaitTarget = pHost
				_ = s.saveFlowLocked(&f)
			}
			s.mu.Unlock()
			return nil
		}
		// 预先检查当前阶段运行时可用性（如入口满额）。
		probe := f.buildTask(*st)
		probe.TargetHost = pHost
		if report, rerr := defaults.LoadAgentsReport(s.Home); rerr == nil && report.SyntaxError == "" {
			if _, broken := report.BrokenRoles[st.Role]; !broken {
				if err := s.routeLocked(report.ValidAgents, &probe, false); err != nil {
					if temp, ok := isTempUnavailable(err); ok {
						if st.WaitReason != temp.Reason || st.WaitTarget != temp.Target {
							st.WaitReason = temp.Reason
							if st.WaitingSince.IsZero() {
								st.WaitingSince = time.Now().UTC()
							}
							st.WaitTarget = temp.Target
							_ = s.saveFlowLocked(&f)
						}
						s.mu.Unlock()
						return nil
					}
				}
			}
		}
		st.WaitReason, st.WaitingSince, st.WaitTarget = "", time.Time{}, ""
		st.Status = "dispatching"
		st.DispatchID = "dsp-" + protocol.ID()
		st.Attempts++
		if err := s.saveFlowLocked(&f); err != nil {
			s.mu.Unlock()
			return err
		}
		s.mu.Unlock()
		return s.sendStage(ctx, f, *st)
	case "running", "dispatching":
		defer s.mu.Unlock()
		t, found := s.tasks[st.DispatchID]
		if !found || t.State == protocol.StateUnknown {
			host := s.hosts[s.projectLocked(f.ProjectID).PrimaryHost]
			if (host.State == protocol.HostOnline || host.State == protocol.HostBusy) && host.LastHelloAt.After(f.UpdatedAt) && st.Verdict != "unknown" {
				st.Result, st.Verdict = "未收到确定的执行事实，等待核对原派单，禁止重派。", "unknown"
				if err := s.saveFlowLocked(&f); err != nil {
					return err
				}
				t.Request = f.buildTask(*st)
				t.State, t.Event.Summary, t.UpdatedAt = protocol.StateUnknown, st.Result, f.UpdatedAt
				s.decisionEventLocked(t, "unknown")
			}
			return nil
		}
		if t.Request.WorkflowID != id || t.Request.ProjectID != f.ProjectID || t.Request.StageID != st.ID {
			return errors.New("阶段派单记录不匹配")
		}
		if t.State == protocol.StateRunning {
			if st.Status == "running" && st.Verdict != "unknown" {
				return nil
			}
			st.Status, st.Result, st.Verdict = "running", "", ""
			return s.saveFlowLocked(&f)
		}
		return s.consumeLocked(&f, t)
	default:
		s.mu.Unlock()
		return nil
	}
}

func (s *Control) sendStage(ctx context.Context, f Workflow, st WorkflowStage) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	q := f.buildTask(st)
	s.dispatchMu.Lock()
	err := s.prepareStage(ctx, &q, &f, st)
	if err == nil {
		_, err = s.dispatchLocked(ctx, q, true)
	}
	s.dispatchMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.workflows[f.WorkflowID]
	if !ok || current.current() == nil || current.current().DispatchID != st.DispatchID {
		return nil
	}
	cur := f.current()
	t, known := s.tasks[st.DispatchID]
	if err != nil && !known {
		if temp, ok := isTempUnavailable(err); ok {
			// 临时容量不足或排水退回 queued，不增加派单次数。
			cur.Status = "queued"
			cur.DispatchID = ""
			if cur.Attempts > 0 {
				cur.Attempts--
			}
			cur.WaitReason = temp.Reason
			if cur.WaitingSince.IsZero() {
				cur.WaitingSince = time.Now().UTC()
			}
			cur.WaitTarget = temp.Target
			return s.saveFlowLocked(&f)
		}
		cur.Status, cur.Result, cur.Verdict = "blocked", worker.BoundedText(err.Error(), 2048), "blocked"
		if e := s.saveFlowLocked(&f); e != nil {
			return e
		}
		t = TaskView{State: protocol.StateFailed, Request: q, UpdatedAt: time.Now().UTC(), Event: protocol.TaskEvent{DispatchID: q.DispatchID, Event: "failed", ErrorCategory: "tool_error", Summary: cur.Result}}
		s.decisionEventLocked(t, cur.Status)
		return nil
	}
	if err != nil {
		cur.Result = "回执不明确，等待工作机对账。" + err.Error()
	} else {
		cur.Status = "running"
	}
	if e := s.saveFlowLocked(&f); e != nil {
		return e
	}
	if known && t.State != protocol.StateRunning && t.State != protocol.StateUnknown {
		f.Stages = slices.Clone(f.Stages)
		return s.consumeLocked(&f, t)
	}
	return nil
}

func (s *Control) prepareStage(ctx context.Context, q *protocol.TaskDispatch, f *Workflow, st WorkflowStage) error {
	p, err := s.crossHostProject(f.ProjectID)
	if err != nil {
		return err
	}
	q.TargetHost = p.PrimaryHost
	// R01：不再校验 agents.yaml 全文件字节哈希。按流程快照执行并叠加实时撤销约束（收紧 read_only / clean、移除入口实时阻断）。
	if f.Plan != nil {
		if rp, ok := f.Plan.Roles[st.Role]; ok {
			q.Selection = rp.Selection
			if rp.ReadOnly {
				q.VCSAndScope.ReadOnly = true
			}
			if rp.Isolation == "clean" {
				q.SessionMode = "new_clean"
			}
			q.TimeoutSec, q.TimeoutSource = resolveTimeout(f.Input.TimeoutSec, st.TimeoutSec, rp.TimeoutSec)
		}
	}
	if err = s.resolveExecution(q); err != nil {
		return err
	}
	if f.Plan != nil {
		if rp, ok := f.Plan.Roles[st.Role]; ok && q.Execution != nil {
			if rp.Instructions != "" {
				q.Execution.Instructions = rp.Instructions
			}
		}
	}
	if q.Execution == nil {
		return errors.New("自动阶段缺少执行入口")
	}
	if q.Execution.Isolation == "clean" && !st.Independent {
		st.Independent = true
		q.Payload.Prompt = f.buildTask(st).Payload.Prompt
		q.References = nil
	}
	if !q.VCSAndScope.ReadOnly {
		if q.VCSAndScope.BaselineCommit == "" {
			return errors.New("写入阶段须指定 input.vcs_and_scope.baseline_commit")
		}
		f.Candidate = nil
		q.VCSAndScope.CandidateTreeHash = ""
	} else if f.Candidate != nil {
		// 只读约束可能由角色提供，必须等选型完成后才继承前一阶段的定格。
		q.VCSAndScope.BaselineCommit, q.VCSAndScope.CandidateTreeHash = f.Candidate.BaselineCommit, f.Candidate.TreeHash
	}
	if st.Freeze || q.VCSAndScope.BaselineCommit != "" || q.VCSAndScope.CandidateTreeHash != "" {
		q.Reporting = protocol.ReportingSpec{RequireTreeHash: true, RequireChangedFiles: true}
	}
	if st.Freeze {
		if err = s.configureProject(ctx, p.PrimaryHost, p); err != nil {
			return err
		}
		raw, err := s.Call(ctx, p.PrimaryHost, "task.freeze", protocol.GitRequest{ProjectID: p.ID, TaskID: f.WorkflowID, BaselineCommit: q.VCSAndScope.BaselineCommit})
		if err != nil {
			return err
		}
		var c protocol.Candidate
		if json.Unmarshal(raw, &c) != nil || c.TreeHash == "" || c.TaskID != f.WorkflowID || c.ProjectID != p.ID {
			return errors.New("定格结果无效")
		}
		f.Candidate = &c
		q.VCSAndScope.BaselineCommit, q.VCSAndScope.CandidateTreeHash = c.BaselineCommit, c.TreeHash
		s.mu.Lock()
		s.candidates[p.ID] = c
		err = s.saveFlowLocked(f)
		s.mu.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

func outcome(t TaskView) (string, string) {
	v := t.Event.Verdict()
	switch {
	case t.State != protocol.StateCompleted:
		return "blocked", "执行状态为 " + string(t.State)
	case t.OutOfScopeWarning:
		return "blocked", "存在越界文件"
	case t.Request.Reporting.RequireTreeHash && (t.Event.NewTreeHash == "" || !t.Event.TaskChangedFilesKnown):
		return "blocked", "缺少可核验的 Git 证据"
	case t.Request.VCSAndScope.CandidateTreeHash != "" && t.Event.NewTreeHash != t.Request.VCSAndScope.CandidateTreeHash:
		return "blocked", "候选树已变化"
	case v == "":
		return "inconclusive", "缺少明确业务结论"
	case strings.TrimSpace(t.Event.Summary) == "":
		return "inconclusive", "缺少执行摘要"
	case v != "pass":
		return v, "业务结论为 " + v
	}
	result := t.Event.StructuredResult
	for _, key := range []string{"requires_user_decision", "scope_changed"} {
		if b, exists := result[key]; exists && b != false {
			return "needs_input", "需要统筹确认 " + key
		}
	}
	if raw, exists := result["tests"]; exists {
		tests, ok := raw.(map[string]any)
		if !ok {
			return "inconclusive", "测试统计格式无效"
		}
		for _, key := range []string{"total", "passed", "failed"} {
			if value, exists := tests[key]; exists {
				n, ok := value.(float64)
				if !ok || n < 0 || n > 1<<53-1 || math.Trunc(n) != n {
					return "inconclusive", "测试统计格式无效"
				}
			}
		}
		if tests["failed"] != nil && tests["failed"] != 0.0 || tests["passed"] != nil && tests["total"] != nil && tests["passed"] != tests["total"] {
			return "inconclusive", "测试统计与通过结论冲突"
		}
	}
	return v, ""
}

func (s *Control) consumeLocked(f *Workflow, t TaskView) error {
	st := f.current()
	verdict, reason := outcome(t)
	st.Result, st.Verdict = worker.BoundedText(t.Event.Summary, 4096), verdict
	st.AwaitingTerminal = t.State == protocol.StateWaitingInput || t.State == protocol.StatePaused
	if protocol.IsTerminal(t.Event.Event) {
		st.TerminalEvent = t.Event.Event
		st.TerminalAt = time.Now().UTC()
		st.AwaitingTerminal = false
	}
	if reason != "" {
		st.Status = "blocked"
		st.Result = worker.BoundedText(reason+"\n"+st.Result, 4096)
	} else if st.Decision == "auto" {
		f.next()
		if f.CurrentStage == "" {
			// 最后一个自动阶段完成后直接结案并发送 finished 通知，避免空阶段的流程永久保持 active。
			f.Status = "completed"
		}
	} else {
		st.Status = "waiting_" + st.Decision
	}
	if err := s.saveFlowLocked(f); err != nil {
		return err
	}
	t.Event.Summary = st.Result
	if reason != "" {
		t.Event.Summary = fmt.Sprintf("阶段暂停。%s", st.Result)
	}
	s.notifyDecisionLocked(f, t)
	return nil
}

func (s *Control) notifyDecisionLocked(f *Workflow, t TaskView) {
	decision := "finished"
	if n := f.current(); n != nil {
		decision = n.Status
	}
	if decision != "queued" {
		s.decisionEventLocked(t, decision)
	}
}

func (s *Control) decisionEventLocked(t TaskView, decision string) {
	if f, ok := s.workflows[t.Request.WorkflowID]; ok {
		t.Request.OwnerSessionID = f.DecisionOwner
		if st := f.current(); st != nil {
			t.Request.StageID = st.ID
			if st.Verdict != "" {
				t.Event.StructuredResult = map[string]any{"verdict": st.Verdict}
			}
		}
	}
	seq := s.eventSeq
	s.recordTransitionLocked(t.Request.DispatchID, TaskView{}, false, t, decision)
	if seq != s.eventSeq {
		s.notifyWaitersLocked()
	}
}


func isSmokeRetryable(t TaskView, verdict string) bool {
	if t.Event.Event == "cancelled" || t.State == protocol.StateCancelled || t.State == protocol.StateWaitingInput || t.State == protocol.StatePaused {
		return false
	}
	if t.OutOfScopeWarning || t.Event.ErrorCategory == "quota_exceeded" || verdict == "needs_input" {
		return false
	}
	return true
}

func outcomeV2(f Workflow, st WorkflowStage, t TaskView) (string, string) {
	v := t.Event.Verdict()
	actualHash := firstString(t.Event.NewTreeHash, t.Event.ContentFingerprint)
	switch {
	case t.State != protocol.StateCompleted:
		return "blocked", "执行状态为 " + string(t.State)
	case t.OutOfScopeWarning:
		return "blocked", "存在越界文件"
	case t.Event.EvidenceError != "":
		return "blocked", "证据核验失败：" + t.Event.EvidenceError
	case t.Request.Reporting.RequireTreeHash && actualHash == "":
		return "blocked", "缺少可核验的内容指纹"
	case t.Request.VCSAndScope.CandidateTreeHash != "" && actualHash != t.Request.VCSAndScope.CandidateTreeHash:
		return "blocked", "候选内容指纹已变化"
	case v == "":
		return "inconclusive", "缺少明确业务结论"
	case strings.TrimSpace(t.Event.Summary) == "":
		return "inconclusive", "缺少执行摘要"
	case v != "pass":
		return v, "业务结论为 " + v
	}
	result := t.Event.StructuredResult
	for _, key := range []string{"requires_user_decision", "scope_changed"} {
		if b, exists := result[key]; exists && b != false {
			return "needs_input", "需要统筹确认 " + key
		}
	}
	if raw, exists := result["tests"]; exists {
		tests, ok := raw.(map[string]any)
		if !ok {
			return "inconclusive", "测试统计格式无效"
		}
		for _, key := range []string{"total", "passed", "failed"} {
			if value, exists := tests[key]; exists {
				n, ok := value.(float64)
				if !ok || n < 0 || n > 1<<53-1 || math.Trunc(n) != n {
					return "inconclusive", "测试统计格式无效"
				}
			}
		}
		if tests["failed"] != nil && tests["failed"] != 0.0 || tests["passed"] != nil && tests["total"] != nil && tests["passed"] != tests["total"] {
			return "inconclusive", "测试统计与通过结论冲突"
		}
	}
	return v, ""
}

// reconcileFlowV2 处理 V2 计划流程的并发组派发、全部收齐、冒烟自修、桌面点火与人工关口流转（调用方持有 s.flowMu）。
func (s *Control) reconcileFlowV2(ctx context.Context, id string) error {
	agentsV2, err := s.loadAgentsV2OrDefault()
	if err != nil {
		return err
	}
	for pass := 0; pass < 3; pass++ {
		s.mu.Lock()
		f, ok := s.workflows[id]
		if !ok || f.Input == nil || f.Mode != "automatic" || f.PlanVersion < 2 || f.Status != "running" {
			s.mu.Unlock()
			return nil
		}
		f.Stages = slices.Clone(f.Stages)
		group := activeGroupIndices(&f)
		if len(group) == 0 {
			next := nextPendingGroup(&f)
			if len(next) == 0 {
				f.Status = "completed"
				f.CurrentStage = ""
				if err := s.saveFlowLocked(&f); err != nil {
					s.mu.Unlock()
					return err
				}
				s.emitWorkflowEventLocked(&f, WorkflowStage{}, "finished", "流程已完成")
				s.mu.Unlock()
				return nil
			}
			if len(next) == 1 && f.Stages[next[0]].Role == "" {
				gate := &f.Stages[next[0]]
				gate.Status = "waiting_user"
				gate.WaitReason = firstString(gate.HumanGate, "accept")
				f.CurrentStage = gate.ID
				f.Status = "waiting_user"
				if err := s.saveFlowLocked(&f); err != nil {
					s.mu.Unlock()
					return err
				}
				s.emitWorkflowEventLocked(&f, *gate, "waiting_user", "等待人工确认："+gate.Label)
				s.mu.Unlock()
				return nil
			}
			for _, idx := range next {
				f.Stages[idx].Status = "queued"
			}
			f.CurrentStage = f.Stages[next[0]].ID
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				return err
			}
			group = next
		}

		// Step 1: 收集同组内所有处于 queued 状态的阶段并发派发。
		type pendingSend struct {
			idx int
			st  WorkflowStage
		}
		toSend := []pendingSend{}
		dirty := false
		for _, idx := range group {
			st := &f.Stages[idx]
			if st.Status != "queued" {
				continue
			}
			if st.Role == "" {
				st.Status = "waiting_user"
				st.WaitReason = firstString(st.HumanGate, "accept")
				f.CurrentStage = st.ID
				f.Status = "waiting_user"
				if err := s.saveFlowLocked(&f); err != nil {
					s.mu.Unlock()
					return err
				}
				s.emitWorkflowEventLocked(&f, *st, "waiting_user", "等待人工确认："+st.Label)
				s.mu.Unlock()
				return nil
			}
			pHost := firstString(st.HostID, s.defaultPlanHostLocked(f.ProjectID, ""))
			if st.HostID == "" {
				st.HostID = pHost
			}
			host := s.hosts[pHost]
			if host.State != protocol.HostOnline && host.State != protocol.HostBusy {
				if st.WaitReason == "" || st.WaitTarget != pHost {
					st.WaitReason = "等待主机上线或重连"
					if st.WaitingSince.IsZero() {
						st.WaitingSince = time.Now().UTC()
					}
					st.WaitTarget = pHost
					dirty = true
				}
				continue
			}
			st.WaitReason, st.WaitingSince, st.WaitTarget = "", time.Time{}, ""
			st.Status = "dispatching"
			st.DispatchStatus = "dispatching"
			st.DispatchID = "dsp-" + protocol.ID()
			st.Attempts++
			dirty = true
			toSend = append(toSend, pendingSend{idx: idx, st: *st})
		}
		if dirty {
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				return err
			}
		}
		proj := s.projectLocked(f.ProjectID)
		s.mu.Unlock()

		for _, item := range toSend {
			if err := s.sendStageV2(ctx, f, item.st, agentsV2, proj); err != nil {
				return err
			}
		}

		// Step 2: 核对同组内所有在途阶段是否到达终态（支持多路全部收齐）。
		s.mu.Lock()
		f, ok = s.workflows[id]
		if !ok || f.Status != "running" {
			s.mu.Unlock()
			return nil
		}
		f.Stages = slices.Clone(f.Stages)
		group = activeGroupIndices(&f)
		if len(group) == 0 {
			s.mu.Unlock()
			return nil
		}
		stepDirty := false
		needAnotherPass := false
		for _, idx := range group {
			st := &f.Stages[idx]
			if st.Status != "dispatching" && st.Status != "running" && st.Status != "needs_ignition" {
				continue
			}
			t, found := s.tasks[st.DispatchID]
			if !found || t.State == protocol.StateUnknown {
				host := s.hosts[firstString(st.HostID, s.defaultPlanHostLocked(f.ProjectID, ""))]
				if (host.State == protocol.HostOnline || host.State == protocol.HostBusy) && host.LastHelloAt.After(f.UpdatedAt) && st.Verdict != "unknown" {
					st.Result = "未收到确定的执行事实，等待核对原派单，禁止重派。"
					st.Verdict = "unknown"
					st.Status = "blocked"
					stepDirty = true
					t.Request = f.buildTaskV2(*st, agentsV2, s.projectLocked(f.ProjectID))
					t.State, t.Event.Summary, t.UpdatedAt = protocol.StateUnknown, st.Result, f.UpdatedAt
					s.decisionEventLocked(t, "unknown")
				}
				continue
			}
			if t.State == protocol.StateRunning {
				if st.Status == "needs_ignition" {
					if t.Event.Event == "started" && st.DispatchStatus != "running" {
						st.DispatchStatus = "running"
						stepDirty = true
					}
				} else if st.Status == "dispatching" {
					st.Status = "running"
					st.DispatchStatus = "running"
					stepDirty = true
				}
				continue
			}

			// 到达终态或等待人工/暂停，消费此单阶段结果（若同组仍有其他路在跑，先暂存结论，暂不推进/唤醒）。
			verdict, reason := outcomeV2(f, *st, t)
			st.Result = worker.BoundedText(t.Event.Summary, 4096)
			st.Verdict = verdict
			st.DispatchStatus = string(t.State)
			if t.Event.TaskChangedFilesKnown {
				st.ChangedFiles = slices.Clone(t.Event.TaskChangedFiles)
			} else if len(t.Event.ChangedFiles) > 0 {
				st.ChangedFiles = slices.Clone(t.Event.ChangedFiles)
			}
			st.AwaitingTerminal = t.State == protocol.StateWaitingInput || t.State == protocol.StatePaused
			if protocol.IsTerminal(t.Event.Event) {
				st.TerminalEvent = t.Event.Event
				st.TerminalAt = time.Now().UTC()
				st.AwaitingTerminal = false
			}
			stepDirty = true

			if reason != "" {
				if st.SmokeCheck && !st.SmokeRetried && !st.ReadOnly && isSmokeRetryable(t, verdict) {
					st.SmokeRetried = true
					st.Status = "queued"
					st.DispatchID = ""
					st.DispatchStatus = ""
					st.Verdict = ""
					st.TerminalEvent = ""
					st.TerminalAt = time.Time{}
					st.AwaitingTerminal = false
					st.Note = "冒烟检查未通过，自动内部返修一次：" + worker.BoundedText(reason+"\n"+t.Event.Summary, 1024)
					needAnotherPass = true
					continue
				}
				st.Status = "blocked"
				st.Result = worker.BoundedText(reason+"\n"+st.Result, 4096)
				continue
			}

			// 阶段通过
			if st.FreezeTree {
				if hash := firstString(t.Event.NewTreeHash, t.Event.ContentFingerprint); hash != "" {
					base := ""
					if f.Input != nil {
						base = f.Input.Scope.BaselineCommit
					}
					c := protocol.Candidate{ProjectID: f.ProjectID, TaskID: f.WorkflowID, TreeHash: hash, BaselineCommit: base}
					f.Candidate = &c
					s.candidates[f.ProjectID] = c
				}
			}
			if st.ReturnToTriage {
				st.Status = "done"
				f.Status = "waiting_triage"
				f.CurrentStage = st.ID
				if err := s.saveFlowLocked(&f); err != nil {
					s.mu.Unlock()
					return err
				}
				s.emitWorkflowEventLocked(&f, *st, "waiting_triage", st.Result)
				s.mu.Unlock()
				return nil
			}
			if st.HumanGate != "" {
				st.Status = "waiting_user"
				st.WaitReason = st.HumanGate
			} else {
				st.Status = "done"
			}
		}

		// Step 3: 检查同组是否全部收齐（不存在 pending/queued/dispatching/running/needs_ignition）。
		allSettled := true
		for _, idx := range group {
			st := f.Stages[idx]
			if st.Status == "pending" || isStageActiveStatus(st.Status) {
				allSettled = false
				break
			}
		}
		if !allSettled {
			if stepDirty {
				if err := s.saveFlowLocked(&f); err != nil {
					s.mu.Unlock()
					return err
				}
			}
			s.mu.Unlock()
			if needAnotherPass {
				continue
			}
			return nil
		}

		// 组内全部阶段均已到达终态，统一收齐判定！
		firstFailedIdx := -1
		firstGateIdx := -1
		var triageSummary strings.Builder
		for _, idx := range group {
			st := &f.Stages[idx]
			if st.Status == "blocked" {
				st.Status = "waiting_triage"
				if firstFailedIdx < 0 {
					firstFailedIdx = idx
				}
				fmt.Fprintf(&triageSummary, "[%s] %s; ", st.Label, worker.BoundedText(st.Result, 400))
			} else if st.Status == "waiting_user" && firstGateIdx < 0 {
				firstGateIdx = idx
			}
		}
		if firstFailedIdx >= 0 {
			f.Status = "waiting_triage"
			f.CurrentStage = f.Stages[firstFailedIdx].ID
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				return err
			}
			s.emitWorkflowEventLocked(&f, f.Stages[firstFailedIdx], "waiting_triage", strings.TrimSpace(triageSummary.String()))
			s.mu.Unlock()
			return nil
		}
		if firstGateIdx >= 0 {
			gate := f.Stages[firstGateIdx]
			f.Status = "waiting_user"
			f.CurrentStage = gate.ID
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				return err
			}
			s.emitWorkflowEventLocked(&f, gate, "waiting_user", firstString(gate.Result, "等待人工确认："+gate.Label))
			s.mu.Unlock()
			return nil
		}

		// 组内全部 pass，推入下一阶段或终态！
		lastGroupStage := f.Stages[group[len(group)-1]]
		next := nextPendingGroup(&f)
		if len(next) == 0 {
			f.Status = "completed"
			f.CurrentStage = ""
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				return err
			}
			s.emitWorkflowEventLocked(&f, lastGroupStage, "finished", lastGroupStage.Result)
			s.mu.Unlock()
			return nil
		}
		if len(next) == 1 && f.Stages[next[0]].Role == "" {
			gate := &f.Stages[next[0]]
			gate.Status = "waiting_user"
			gate.WaitReason = firstString(gate.HumanGate, "accept")
			gate.DispatchID = lastGroupStage.DispatchID
			gate.Result = lastGroupStage.Result
			gate.Verdict = "pass"
			f.CurrentStage = gate.ID
			f.Status = "waiting_user"
			if err := s.saveFlowLocked(&f); err != nil {
				s.mu.Unlock()
				return err
			}
			s.emitWorkflowEventLocked(&f, *gate, "waiting_user", firstString(gate.Result, "等待人工确认："+gate.Label))
			s.mu.Unlock()
			return nil
		}
		for _, idx := range next {
			f.Stages[idx].Status = "queued"
		}
		f.CurrentStage = f.Stages[next[0]].ID
		if err := s.saveFlowLocked(&f); err != nil {
			s.mu.Unlock()
			return err
		}
		s.mu.Unlock()
		// 立即进入下一轮循环，自动派发下一阶段（或下一并发组）。
	}
	return nil
}

func (s *Control) sendStageV2(ctx context.Context, f Workflow, st WorkflowStage, agents defaults.AgentsV2, proj defaults.Project) error {
	cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	if st.HostID != "" {
		proj.PrimaryHost = st.HostID
	}
	q := f.buildTaskV2(st, agents, proj)
	if !q.VCSAndScope.ReadOnly && q.VCSAndScope.BaselineCommit == "" && st.PreTreeHash == "" {
		// 非 Git 或未提供 baseline_commit 时正常放行；若存在候选基线则由 Worker 记录指纹。
	}
	if st.FreezeTree || q.VCSAndScope.BaselineCommit != "" || q.VCSAndScope.CandidateTreeHash != "" {
		q.Reporting = protocol.ReportingSpec{
			RequireChangedFiles: true,
			RequireTreeHash:     q.VCSAndScope.BaselineCommit != "" || q.VCSAndScope.CandidateTreeHash != "",
		}
	}

	var data json.RawMessage
	var err error
	if st.Surface == "desktop" && st.Harness == "" {
		err = errors.New(firstString(st.Warning, "桌面阶段缺少可用工具载体，请切换工具后重试"))
	} else {
		s.dispatchMu.Lock()
		data, err = s.dispatchLocked(cctx, q, true)
		s.dispatchMu.Unlock()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	curFlow, ok := s.workflows[f.WorkflowID]
	if !ok {
		return nil
	}
	curFlow.Stages = slices.Clone(curFlow.Stages)
	var cur *WorkflowStage
	for i := range curFlow.Stages {
		if curFlow.Stages[i].ID == st.ID && curFlow.Stages[i].DispatchID == st.DispatchID {
			cur = &curFlow.Stages[i]
			break
		}
	}
	if cur == nil {
		return nil
	}
	_, known := s.tasks[st.DispatchID]
	if err != nil && !known {
		if temp, isTemp := isTempUnavailable(err); isTemp {
			cur.Status = "queued"
			cur.DispatchID = ""
			cur.DispatchStatus = ""
			if cur.Attempts > 0 {
				cur.Attempts--
			}
			cur.WaitReason = temp.Reason
			if cur.WaitingSince.IsZero() {
				cur.WaitingSince = time.Now().UTC()
			}
			cur.WaitTarget = temp.Target
			return s.saveFlowLocked(&curFlow)
		}
		cur.Status = "blocked"
		cur.DispatchStatus = "failed"
		cur.Result = worker.BoundedText(err.Error(), 2048)
		cur.Verdict = "blocked"
		return s.saveFlowLocked(&curFlow)
	}
	if err != nil {
		cur.Result = "回执不明确，等待工作机对账。" + err.Error()
		return s.saveFlowLocked(&curFlow)
	}

	if st.Surface == "desktop" {
		var acc struct {
			IgnitionPrompt string `json:"ignition_prompt"`
		}
		_ = json.Unmarshal(data, &acc)
		cur.Status = "needs_ignition"
		cur.DispatchStatus = "needs_ignition"
		cur.IgnitionPrompt = firstString(acc.IgnitionPrompt, q.Payload.Prompt)
		cur.DesktopTarget = map[string]any{
			"harness":      st.Harness,
			"driver":       st.Driver,
			"model_id":     st.ModelID,
			"model_family": st.ModelFamily,
			"reasoning":    st.Reasoning,
			"host_id":      q.TargetHost,
			"isolation":    q.Execution.Isolation,
		}
		if e := s.saveFlowLocked(&curFlow); e != nil {
			return e
		}
		summary := fmt.Sprintf("桌面阶段 %s 已锁屏待点火（工具=%s，模型=%s，档位=%s，派单=%s）", cur.Label, st.Harness, firstString(st.ModelID, st.ModelFamily), st.Reasoning, cur.DispatchID)
		s.emitWorkflowEventLocked(&curFlow, *cur, "needs_ignition", summary)
		return nil
	}

	cur.Status = "running"
	cur.DispatchStatus = "running"
	return s.saveFlowLocked(&curFlow)
}
