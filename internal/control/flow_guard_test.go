package control

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"dist-agent/internal/protocol"
)

func TestFlowRejectsMalformedTestCounts(t *testing.T) {
	result := map[string]any{"verdict": "pass"}
	task := TaskView{State: protocol.StateCompleted, Event: protocol.TaskEvent{Event: "completed", Summary: "done", StructuredResult: result}}
	for _, stats := range []any{nil, "失败", []any{}, map[string]any{"failed": "1"}, map[string]any{"passed": nil}, map[string]any{"total": 1.5, "passed": 1.5}, map[string]any{"failed": -1.0}} {
		result["tests"] = stats
		if v, why := outcome(task); v == "pass" || why == "" {
			t.Fatal(stats, v, why)
		}
	}
	result["tests"] = map[string]any{"total": 3.0, "passed": 3.0, "failed": 0.0}
	if v, why := outcome(task); v != "pass" || why != "" {
		t.Fatal(v, why)
	}
}

func decisionFixture() (Workflow, TaskView) {
	st := WorkflowStage{ID: "review", Role: "analyst", Status: "running", Decision: "orchestrator", DispatchID: "one"}
	f := Workflow{WorkflowID: "wf", ProjectID: "demo", Mode: "automatic", Status: "active", DecisionOwner: "main",
		Input: &WorkflowInput{Prompt: "test"}, CurrentStage: st.ID, Stages: []WorkflowStage{
			st, {ID: "accept", Decision: "user", Status: "pending"}, {ID: "deliver", Decision: "user", Status: "pending"},
		}}
	task := TaskView{Request: f.buildTask(st), State: protocol.StateCompleted, UpdatedAt: time.Now(),
		Event: protocol.TaskEvent{Event: "completed", DispatchID: st.DispatchID, Summary: "done", StructuredResult: map[string]any{"verdict": "pass"}}}
	task.Request.TargetHost = "remote"
	return f, task
}

func TestFlowSharedDispatchDecisions(t *testing.T) {
	s := routeControl(t)
	f, task := decisionFixture()
	s.tasks["one"] = task
	if err := s.consumeLocked(&f, task); err != nil {
		t.Fatal(err)
	}
	q := WorkflowRequest{Action: "continue", WorkflowID: "wf", StageID: "review", DispatchID: "one", Note: "ok", SessionID: "other"}
	if _, err := s.Workflow(q); err != nil {
		t.Fatal(err)
	}
	delete(s.tasks, "one") // 人工确认前派单已过归档保留期。
	q.Action, q.SessionID = "approve", ""
	for _, id := range []string{"accept", "deliver"} {
		q.StageID = id
		if _, err := s.decide(q, true); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.taskEvents) != 4 {
		t.Fatal(s.taskEvents)
	}
	for i, want := range []string{"waiting_orchestrator", "waiting_user", "waiting_user", "finished"} {
		ev := s.taskEvents[i]
		if ev.Decision != want || ev.StageID != []string{"review", "accept", "deliver", "deliver"}[i] || (i > 0 && ev.OwnerSessionID != "other") || ev.Verdict != "pass" {
			t.Fatal(ev)
		}
	}
}

func TestFlowDisconnectedAndWaitingClose(t *testing.T) {
	s := routeControl(t)
	s.projects["demo"] = s.Project("demo")
	f, task := decisionFixture()
	task.State, task.Event = protocol.StateRunning, protocol.TaskEvent{Event: "started", DispatchID: "one"}
	s.tasks["one"], s.workflows["wf"] = task, f
	p := &peer{}
	s.peers["remote"] = p
	s.disconnected("remote", p)
	if len(s.taskEvents) != 1 || s.taskEvents[0].Decision != "unknown" || s.taskEvents[0].State != "unknown" {
		t.Fatal(s.taskEvents)
	}
	h := s.hosts["remote"]
	h.LastHelloAt, h.State = time.Now(), protocol.HostOnline
	s.hosts["remote"] = h
	if err := s.reconcileFlow(context.Background(), "wf"); err != nil || len(s.taskEvents) != 1 {
		t.Fatal(err, s.taskEvents)
	}
	task.State, task.Event.Event = protocol.StateWaitingInput, "needs_input"
	s.tasks["one"] = task
	if err := s.reconcileFlow(context.Background(), "wf"); err != nil {
		t.Fatal(err)
	}
	q := WorkflowRequest{Action: "close", WorkflowID: "wf", Note: "stop"}
	if _, err := s.Workflow(q); err == nil {
		t.Fatal("等待输入的任务还未收尾")
	}
	task.State, task.Event.Event = protocol.StateCancelled, "cancelled"
	s.tasks["one"] = task
	if closed, err := s.Workflow(q); err != nil || closed.current().Note != "stop" {
		t.Fatal(closed, err)
	}
}

func TestFlowPrimaryHostAndCandidateEvidence(t *testing.T) {
	s := routeControl(t)
	h := s.hosts["remote"]
	h.HostID = "another"
	s.hosts["another"] = h
	put(t, filepath.Join(s.Home, "agents.yaml"), `
executors:
  another-dsh: {host: another, harness: dsh, models: {shared: {id: sample, provider: demo}}}
  remote-dsh: {host: remote, harness: dsh, models: {shared: {id: sample, provider: demo}}}
roles:
  analyst: {model: shared, read_only: true, prefer: [another-dsh, remote-dsh]}
`)
	f, _ := decisionFixture()
	f.CatalogHash, _ = s.flowCatalogHash()
	f.Candidate = &protocol.Candidate{BaselineCommit: "base", TreeHash: "tree"}
	if err := s.validateInputLocked(f); err != nil {
		t.Fatal(err)
	}
	for _, explicit := range []bool{false, true} {
		st := *f.current()
		st.ReadOnly = explicit
		q := f.buildTask(st)
		if err := s.prepareStage(context.Background(), &q, &f, st); err != nil {
			t.Fatal(err)
		}
		if q.TargetHost != "remote" || q.VCSAndScope.BaselineCommit != "base" || q.VCSAndScope.CandidateTreeHash != "tree" || !q.Reporting.RequireTreeHash || !q.Reporting.RequireChangedFiles {
			t.Fatal(q)
		}
	}
}

func TestResumeExecutorAndEvidence(t *testing.T) {
	s := routeControl(t)
	q := protocol.TaskDispatch{DispatchID: "one", Role: "analyst", ProjectID: "demo", VCSAndScope: protocol.VCSAndScope{
		BaselineCommit: "abc", CandidateTreeHash: "def", AllowedWritePaths: []string{"src/**"},
	}, Reporting: protocol.ReportingSpec{RequireChangedFiles: true, RequireTreeHash: true}}
	if err := s.resolveExecution(&q); err != nil {
		t.Fatal(err)
	}
	one := TaskView{Request: q, State: protocol.StateCompleted, Event: protocol.TaskEvent{Event: "completed", SessionID: "child"}}
	s.tasks["one"] = one
	busy := q
	busy.DispatchID = "busy"
	s.tasks["busy"] = TaskView{Request: busy, State: protocol.StateRunning, Event: protocol.TaskEvent{Event: "started", SessionID: "other"}}
	next := protocol.TaskDispatch{ProjectID: "demo", SessionMode: "resume", SessionID: "child", DispatchID: "two", ResumeFrom: "busy"}
	if s.resolveExecution(&next) == nil {
		t.Fatal("续接超过执行入口并发上限")
	}
	delete(s.tasks, "busy")
	one.State, one.Event.Event = protocol.StateWaitingInput, "needs_input"
	s.tasks["one"] = one
	if err := s.resolveExecution(&next); err != nil || next.ResumeFrom != "one" || next.VCSAndScope.BaselineCommit != "abc" || next.VCSAndScope.CandidateTreeHash != "def" || next.Reporting != q.Reporting {
		t.Fatal(next, err)
	}
	for _, scope := range []protocol.VCSAndScope{{BaselineCommit: "other"}, {CandidateTreeHash: "other"}} {
		bad := next
		bad.VCSAndScope = scope
		if s.resolveExecution(&bad) == nil {
			t.Fatal("续接覆盖原基准或待验编号")
		}
	}
	s.tasks["two"] = TaskView{Request: next, State: protocol.StateRunning, StartedAt: time.Now(), Event: protocol.TaskEvent{Event: "accepted"}}
	next.DispatchID = "three"
	if s.resolveExecution(&next) == nil {
		t.Fatal("续单已接收但尚未上报会话编号时重复派单")
	}
}
