package control

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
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

func TestFinalAutoStageCompletesWorkflowWithoutManualAdvance(t *testing.T) {
	s := routeControl(t)
	stage := WorkflowStage{ID: "review", Role: "reviewer", Label: "独立评审", Surface: "cli", HostID: "remote", Status: "running", DispatchID: "dsp-final"}
	f := Workflow{
		WorkflowID: "wf-final-auto", ProjectID: "demo", Status: "running",
		CurrentStage: stage.ID, DecisionOwner: "main", Input: &WorkflowInput{Prompt: "finish"},
		Stages: []WorkflowStage{stage},
	}
	putFlow(t, s, f)
	s.tasks[stage.DispatchID] = TaskView{
		Request: f.buildTask(stage, defaults.DefaultAgentsConfig(), defaults.Project{ID: "demo", PrimaryHost: "remote"}), State: protocol.StateCompleted, UpdatedAt: time.Now(),
		Event: protocol.TaskEvent{Event: "completed", DispatchID: stage.DispatchID, Summary: "review passed", StructuredResult: map[string]any{"verdict": "pass"}},
	}
	if err := s.reconcileFlow(context.Background(), f.WorkflowID); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	f = s.workflows[f.WorkflowID]
	events := slices.Clone(s.taskEvents)
	s.mu.Unlock()
	if f.Status != "completed" || f.CurrentStage != "" || f.Stages[0].Status != "done" {
		t.Fatalf("final automatic stage did not complete the workflow: %+v", f)
	}
	if len(events) != 1 || events[0].Decision != "finished" || events[0].Verdict != "pass" {
		t.Fatalf("finished workflow did not emit one terminal decision callback: %+v", events)
	}
	// 阶段摘要完整落盘为报告（0700 目录 / 0600 文件），供下游阶段与侧边栏读取全文。
	st := f.Stages[0]
	if st.ArtifactPath != "artifacts/review-report.md" {
		t.Fatalf("stage report was not recorded: %+v", st)
	}
	path := filepath.Join(s.Home, "workflows", f.WorkflowID, filepath.FromSlash(st.ArtifactPath))
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "review passed" {
		t.Fatal(string(data), err)
	}
	for p, want := range map[string]os.FileMode{filepath.Dir(path): 0700, path: 0600} {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s must be %o: %v", p, want, err)
		}
	}
}

func TestLoadWorkflowsFinalizesEmptyCurrentStage(t *testing.T) {
	s := testControl(t)
	f := Workflow{
		WorkflowID: "wf-final-recovery", ProjectID: "demo", Status: "running",
		CurrentStage: "", Input: &WorkflowInput{Prompt: "finish"},
		Stages: []WorkflowStage{{ID: "implement", Role: "implementer", Status: "done", Verdict: "pass"}},
	}
	path := filepath.Join(s.Home, "workflows", f.WorkflowID+".json")
	if err := worker.WriteJSON(path, f); err != nil {
		t.Fatal(err)
	}
	if err := s.loadWorkflows(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved Workflow
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Status != "completed" || saved.CurrentStage != "" {
		t.Fatalf("completed flow with empty current stage was not finalized: %+v", saved)
	}
	if _, ok := s.workflows[f.WorkflowID]; ok {
		t.Fatal("completed workflow should not be reloaded as open")
	}
}

func TestFlowDisconnectedMarksUnknownWithoutRedispatch(t *testing.T) {
	s := routeControl(t)
	st := WorkflowStage{ID: "review", Role: "reviewer", Label: "独立评审", Surface: "cli", HostID: "remote", Status: "running", DispatchID: "one", Attempts: 1}
	f := Workflow{WorkflowID: "wf", ProjectID: "demo", Status: "running", CurrentStage: st.ID, DecisionOwner: "main", Input: &WorkflowInput{Prompt: "test"}, Stages: []WorkflowStage{st}}
	f.UpdatedAt = time.Now().Add(-time.Minute)
	putFlow(t, s, f)
	s.tasks["one"] = TaskView{Request: f.buildTask(st, defaults.DefaultAgentsConfig(), defaults.Project{}), State: protocol.StateRunning, UpdatedAt: time.Now(), Event: protocol.TaskEvent{Event: "started", DispatchID: "one"}}
	p := &peer{}
	s.peers["remote"] = p
	s.disconnected("remote", p)
	s.mu.Lock()
	events := slices.Clone(s.taskEvents)
	s.mu.Unlock()
	if len(events) != 1 || events[0].Decision != "unknown" || events[0].State != "unknown" || events[0].StageID != "review" {
		t.Fatal(events)
	}
	// 重连后的 hello 没有带回执行事实：对账只标记 unknown（同一条事件不重复登记），绝不分配新派单。
	h := s.hosts["remote"]
	h.LastHelloAt, h.State = time.Now(), protocol.HostOnline
	s.hosts["remote"] = h
	for i := 0; i < 2; i++ {
		if err := s.reconcileFlow(context.Background(), "wf"); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	f = s.workflows["wf"]
	events = slices.Clone(s.taskEvents)
	s.mu.Unlock()
	cur := f.current()
	// 断线时的 unknown 事件与随后的 waiting_triage 分诊事件各一条，重复对账不再新增。
	if len(events) != 2 || events[0].Decision != "unknown" || events[1].Decision != "waiting_triage" || f.Status != "waiting_triage" || cur.Verdict != "unknown" || cur.Status != "waiting_triage" || cur.DispatchID != "one" || cur.Attempts != 1 {
		t.Fatalf("unverified dispatch must stay parked: %+v %+v", f, events)
	}
}

func TestFlowWaitingInputBlocksCloseUntilSettled(t *testing.T) {
	s := routeControl(t)
	st := WorkflowStage{ID: "review", Role: "reviewer", Label: "独立评审", Surface: "cli", HostID: "remote", Status: "running", DispatchID: "one", Attempts: 1}
	f := Workflow{WorkflowID: "wf", ProjectID: "demo", Status: "running", CurrentStage: st.ID, DecisionOwner: "main", Input: &WorkflowInput{Prompt: "test"}, Stages: []WorkflowStage{st}}
	putFlow(t, s, f)
	task := TaskView{Request: f.buildTask(st, defaults.DefaultAgentsConfig(), defaults.Project{}), State: protocol.StateWaitingInput, UpdatedAt: time.Now(), Event: protocol.TaskEvent{Event: "needs_input", DispatchID: "one", Summary: "which file?"}}
	s.tasks["one"] = task
	if err := s.reconcileFlow(context.Background(), "wf"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	f = s.workflows["wf"]
	s.mu.Unlock()
	cur := *f.current()
	if !cur.AwaitingTerminal || cur.Status != "waiting_triage" || cur.Verdict != "blocked" {
		t.Fatalf("waiting-input task must park the stage: %+v", cur)
	}
	q := WorkflowRequest{WorkflowID: "wf", Note: "stop"}
	if _, err := s.CloseWorkflow(context.Background(), q); err == nil || !slices.Contains([]string{"原派单尚未确认终态，请先对账", "请先处理在途及等待输入的派单"}, err.Error()) {
		t.Fatal("等待输入的任务还未收尾", err)
	}
	task.State, task.Event.Event = protocol.StateCancelled, "cancelled"
	s.tasks["one"] = task
	closed, err := s.CloseWorkflow(context.Background(), q)
	if err != nil || closed.Status != "closed" || closed.Stages[0].Note != "stop" {
		t.Fatal(closed, err)
	}
	if _, open := s.workflows["wf"]; open {
		t.Fatal("closed workflow must leave the open registry")
	}
	if _, err := os.Stat(filepath.Join(s.Home, "workflows", "archive", "wf.json")); err != nil {
		t.Fatal(err)
	}
}

func TestStageTaskCarriesCandidateEvidenceAndWriteScope(t *testing.T) {
	agents := defaults.DefaultAgentsConfig()
	proj := defaults.Project{ID: "demo", PrimaryHost: "remote"}
	// 只读验收阶段：继承候选基准与待验内容指纹，并要求回报改动清单与内容指纹。
	f := Workflow{WorkflowID: "wf", ProjectID: "demo", Input: &WorkflowInput{Prompt: "test", Scope: protocol.VCSAndScope{ReadOnly: true}}, Candidate: &protocol.Candidate{ProjectID: "demo", TreeHash: "tree", BaselineCommit: "base"}}
	for _, role := range []string{"analyst", "reviewer"} {
		st := WorkflowStage{ID: role, Role: role, Label: role, Surface: "cli", ReadOnly: true}
		q := f.buildTask(st, agents, proj)
		if q.TargetHost != "remote" || !q.VCSAndScope.ReadOnly || q.VCSAndScope.BaselineCommit != "base" || q.VCSAndScope.CandidateTreeHash != "tree" {
			t.Fatal(role, q.TargetHost, q.VCSAndScope)
		}
		if rep := stageReporting(q.VCSAndScope, st.FreezeTree); !rep.RequireChangedFiles || !rep.RequireTreeHash {
			t.Fatal(role, rep)
		}
	}
	// 阶段显式绑定主机时覆盖项目主工作机。
	st := WorkflowStage{ID: "analyst", Role: "analyst", Label: "分析", Surface: "cli", ReadOnly: true, HostID: "another"}
	if q := f.buildTask(st, agents, proj); q.TargetHost != "another" {
		t.Fatal(q.TargetHost)
	}
	// 可写阶段不继承候选指纹；受限写入岗位自动套用角色白名单，冻结树时仍要求改动清单。
	writable := Workflow{WorkflowID: "wf", ProjectID: "demo", Input: &WorkflowInput{Prompt: "build"}, Candidate: &protocol.Candidate{ProjectID: "demo", TreeHash: "tree", BaselineCommit: "base"}}
	st = WorkflowStage{ID: "design", Role: "designer", Label: "设计", Surface: "cli", FreezeTree: true}
	q := writable.buildTask(st, agents, proj)
	if q.VCSAndScope.ReadOnly || q.VCSAndScope.CandidateTreeHash != "" || q.VCSAndScope.BaselineCommit != "" || !slices.Equal(q.VCSAndScope.AllowedWritePaths, []string{"docs/**", "openspec/**", "tmp/**"}) {
		t.Fatal(q.VCSAndScope)
	}
	if rep := stageReporting(q.VCSAndScope, st.FreezeTree); !rep.RequireChangedFiles || rep.RequireTreeHash {
		t.Fatal(rep)
	}
}

func TestResumeRestoresExecutionAndEvidence(t *testing.T) {
	s := routeControl(t)
	q := protocol.TaskDispatch{DispatchID: "one", Role: "analyst", ProjectID: "demo", VCSAndScope: protocol.VCSAndScope{
		BaselineCommit: "abc", CandidateTreeHash: "def", AllowedWritePaths: []string{"src/**"},
	}, Reporting: protocol.ReportingSpec{RequireChangedFiles: true, RequireTreeHash: true}}
	if err := s.resolveExecution(&q); err != nil {
		t.Fatal(err)
	}
	if q.Execution == nil || q.Execution.Harness == "" {
		t.Fatal("routing must produce an execution snapshot", q)
	}
	one := TaskView{Request: q, State: protocol.StateRunning, StartedAt: time.Now(), Event: protocol.TaskEvent{Event: "started", SessionID: "child"}}
	s.tasks["one"] = one
	next := protocol.TaskDispatch{ProjectID: "demo", SessionMode: "resume", SessionID: "child", DispatchID: "two"}
	if s.resolveExecution(&next) == nil {
		t.Fatal("原会话仍在运行时不允许重复续接")
	}
	one.State, one.Event.Event = protocol.StateWaitingInput, "needs_input"
	s.tasks["one"] = one
	if err := s.resolveExecution(&next); err != nil || next.ResumeFrom != "one" || next.VCSAndScope.BaselineCommit != "abc" || next.VCSAndScope.CandidateTreeHash != "def" || next.Reporting != q.Reporting || next.Execution == nil || *next.Execution != *q.Execution {
		t.Fatal(next, err)
	}
	for _, scope := range []protocol.VCSAndScope{{BaselineCommit: "other"}, {CandidateTreeHash: "other"}, {AllowedWritePaths: []string{"docs/**"}}} {
		bad := next
		bad.VCSAndScope = scope
		if s.resolveExecution(&bad) == nil {
			t.Fatal("续接覆盖原基准、待验编号或写入范围", scope)
		}
	}
	// 续接不可切换执行入口、模型或角色。
	for _, bad := range []protocol.TaskDispatch{
		{ProjectID: "demo", SessionMode: "resume", SessionID: "child", Selection: protocol.Selection{Harness: "codex-cli"}},
		{ProjectID: "demo", SessionMode: "resume", SessionID: "child", Role: "reviewer"},
		{ProjectID: "demo", SessionMode: "resume", SessionID: "child", Selection: protocol.Selection{Model: "gpt-5.2"}},
	} {
		if s.resolveExecution(&bad) == nil {
			t.Fatal("续接切换了执行入口、模型或角色", bad)
		}
	}
	s.tasks["two"] = TaskView{Request: next, State: protocol.StateRunning, StartedAt: time.Now(), Event: protocol.TaskEvent{Event: "accepted"}}
	next.DispatchID = "three"
	if s.resolveExecution(&next) == nil {
		t.Fatal("续单已接收但尚未上报会话编号时重复派单")
	}
	if _, err := s.Dispatch(context.Background(), protocol.TaskDispatch{ProjectID: "demo", SessionMode: "resume", SessionID: "missing"}); err == nil {
		t.Fatal("找不到原会话快照时必须拒绝续接")
	}
}
