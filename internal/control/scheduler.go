package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"time"

	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
)

// 状态变更触发对账。空闲时不轮询，启动时扫描持久台账。
// queued 尚未尝试发送，dispatching/running 只认相同编号的执行事实。
func (s *Control) runFlows(ctx context.Context) {
	for {
		s.mu.Lock()
		ids := []string{}
		for id, f := range s.workflows {
			if f.Mode == "automatic" && f.Input != nil {
				ids = append(ids, id)
			}
		}
		s.mu.Unlock()
		for _, id := range ids {
			if ctx.Err() != nil {
				return
			}
			if err := s.reconcileFlow(ctx, id); err != nil {
				log.Printf("流程 %s 对账失败：%v", id, err)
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
	f.Stages = slices.Clone(f.Stages)
	st := f.current()
	if st == nil {
		s.mu.Unlock()
		return nil
	}
	switch st.Status {
	case "queued":
		host := s.hosts[s.projectLocked(f.ProjectID).PrimaryHost]
		if host.State != protocol.HostOnline && host.State != protocol.HostBusy {
			// 等待上线对账，不能假定 Control 先于 Worker 启动就是一次执行失败。
			s.mu.Unlock()
			return nil
		}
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
	hash, err := s.flowCatalogHash()
	if err != nil || hash != f.CatalogHash {
		return errors.New("执行配置已变化，暂停自动派单")
	}
	p, err := s.crossHostProject(f.ProjectID)
	if err != nil {
		return err
	}
	q.TargetHost = p.PrimaryHost
	if err = s.resolveExecution(q); err != nil {
		return err
	}
	if q.Execution == nil {
		return errors.New("自动阶段缺少执行入口")
	}
	if hash, err = s.flowCatalogHash(); err != nil || hash != f.CatalogHash {
		return errors.New("派单期间执行配置已变化")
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
	if reason != "" {
		st.Status = "blocked"
		st.Result = worker.BoundedText(reason+"\n"+st.Result, 4096)
	} else if st.Decision == "auto" {
		f.next()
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
