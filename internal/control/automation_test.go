package control

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

const routeFixture = `
harnesses:
  dsh: {skills: [doc], mcp: [search], project_skills: true}
executors:
  remote-dsh:
    host: remote
    harness: dsh
    concurrency: 1
    models:
      glm: {id: glm-a, provider: demo, reasoning: [high, max]}
  remote-codex:
    host: remote
    harness: codex
    models:
      glm: {id: glm-b, reasoning: [max]}
  remote-agy:
    host: remote
    harness: agy
    models:
      gemini: {id: gemini-a}
presets:
  quick: {model: glm, reasoning: max}
roles:
  analyst: {preset: quick, prefer: [remote-dsh, remote-codex], read_only: true, skills: []}
  reviewer: {preset: quick, prefer: [remote-codex], read_only: true, isolation: clean}
  planner: {executor: remote-agy, model: gemini, read_only: true}
`

func routeControl(t *testing.T) *Control {
	t.Helper()
	s := testControl(t)
	put(t, filepath.Join(s.Home, "agents.yaml"), routeFixture)
	s.projects["demo"] = defaults.Project{ID: "demo", PrimaryHost: "remote"}
	s.projects["other"] = defaults.Project{ID: "other", PrimaryHost: "another"}
	s.hosts["remote"] = HostView{State: protocol.HostOnline, HostHello: protocol.HostHello{
		HostID: "remote", SyncHash: "s1", Entries: map[string]protocol.Entry{
			"dsh":             {Runtime: "dsh", TemplateHash: "d", Resume: true},
			"codex-cli":       {Runtime: "codex", TemplateHash: "c", Resume: true},
			"antigravity-cli": {Runtime: "agy", TemplateHash: "a"},
		}}}
	return s
}
func TestRoutingResolvesCompatibleEntryAndPreservesIsolation(t *testing.T) {
	s := routeControl(t)
	q := protocol.TaskDispatch{Role: "analyst", ProjectID: "demo"}
	if err := s.resolveExecution(&q); err != nil {
		t.Fatal(err)
	}
	a := q.Execution.Assets
	if q.Execution.ModelID != "glm-a" || q.Execution.Reasoning != "max" || len(a.Skills) != 0 || len(a.MCP) != 1 || !a.ProjectSkills || !q.VCSAndScope.ReadOnly || a.SyncHash != "s1" {
		t.Fatal(q, a)
	}
	q.DispatchID = "dispatched"
	s.tasks["busy"] = TaskView{Request: q, State: protocol.StateRunning}
	next := protocol.TaskDispatch{Role: "analyst", ProjectID: "demo"}
	if err := s.resolveExecution(&next); err != nil || next.AgentName != "codex-cli" {
		t.Fatal(next, err)
	}
	delete(s.tasks, "busy")
	for _, bad := range []protocol.TaskDispatch{
		{Selection: protocol.Selection{Model: "glm", Reasoning: "max"}},
		{Selection: protocol.Selection{Model: "glm", Reasoning: "low"}},
		{Selection: protocol.Selection{Model: "gemini", Executor: "remote-dsh"}},
		{Selection: protocol.Selection{Preset: "quick", Model: "glm"}},
		{Role: "analyst", AgentName: "dsh"},
		{Role: "planner", SessionMode: "new_clean"},
		{Role: "reviewer", Selection: protocol.Selection{Model: "gemini", Executor: "remote-agy"}},
	} {
		if err := s.resolveExecution(&bad); err == nil {
			t.Fatal("错误接受", bad)
		}
	}
	q = protocol.TaskDispatch{Role: "reviewer", ProjectID: "demo", DispatchID: "old"}
	if err := s.resolveExecution(&q); err != nil || q.Execution.Isolation != "clean" || q.SessionMode != "new_clean" {
		t.Fatal(q, err)
	}
	s.tasks["old"] = TaskView{Request: q, State: protocol.StateCompleted, Event: protocol.TaskEvent{Event: "completed", SessionID: "resume-me"}}
	resume := protocol.TaskDispatch{ProjectID: "demo", SessionMode: "resume", SessionID: "resume-me"}
	if err := s.resolveExecution(&resume); err != nil || resume.Execution.Isolation != "clean" || resume.Role != "reviewer" || !resume.VCSAndScope.ReadOnly {
		t.Fatal(resume, err)
	}
	resume.ProjectID = "other"
	if s.resolveExecution(&resume) == nil {
		t.Fatal("跨项目续接")
	}
	resume.ProjectID = "demo"
	s.hosts["remote"].Entries["codex-cli"] = protocol.Entry{Runtime: "codex", TemplateHash: "changed", Resume: true}
	if s.resolveExecution(&resume) == nil {
		t.Fatal("模板漂移后续接")
	}
}

func TestReferencePolicyIsLiveAndBound(t *testing.T) {
	s := routeControl(t)
	q := protocol.TaskDispatch{ProjectID: "demo", TargetHost: "remote", Role: "analyst", Mode: "background", AgentName: "dsh", OwnerSessionID: "main", References: []string{"other"}}
	g := Grant{Source: "demo", Owner: "main", Project: "other", Action: "add", Scope: "session"}
	if err := s.bindReferencesLocked(&q); err != nil {
		t.Fatal("普通开发项目应默认可读", err)
	}
	if err := s.grant(g); err != nil {
		t.Fatal(err)
	}
	if err := s.bindReferencesLocked(&q); err != nil {
		t.Fatal(err)
	}
	s.tasks["active"] = TaskView{State: protocol.StateRunning, Request: q}
	ask := protocol.BrowseCode{Action: "read", Path: "docs/a.md", Project: "other", DispatchID: "active"}
	check := func(fragment string) {
		t.Helper()
		if _, err := s.browseCode(context.Background(), ask, true); err == nil || !strings.Contains(err.Error(), fragment) {
			t.Fatal(fragment, err)
		}
	}
	check("断开")
	g.Action = "remove"
	if err := s.grant(g); err != nil {
		t.Fatal(err)
	}
	check("断开") // 移除常用关联不改变默认读取能力。
	s.projects["demo"] = defaults.Project{ID: "demo", PrimaryHost: "remote", References: []protocol.Reference{{Project: "other", Paths: []string{"docs/**"}, Roles: []string{"analyst"}}}}
	check("范围已变化")
	if err := s.bindReferencesLocked(&q); err != nil {
		t.Fatal(err)
	}
	s.tasks["active"] = TaskView{State: protocol.StateRunning, Request: q}
	ask.Path = "src/a.go"
	check("授权范围")
	q.Role = "reviewer"
	if s.bindReferencesLocked(&q) == nil {
		t.Fatal("角色越权")
	}
	q.Role = "analyst"
	q.SessionMode = "new_clean"
	if s.bindReferencesLocked(&q) == nil {
		t.Fatal("走查带入了参考资料")
	}
}

func TestFlowOutcomeAndIndependentHandoff(t *testing.T) {
	event := protocol.TaskEvent{Event: "completed", Summary: "observed", StructuredResult: map[string]any{"verdict": "pass"}}
	task := TaskView{State: protocol.StateCompleted, Event: event}
	if v, why := outcome(task); v != "pass" || why != "" {
		t.Fatal(v, why)
	}
	for _, result := range []map[string]any{nil, {"verdict": "fail"}, {"verdict": "pass", "scope_changed": true}, {"verdict": "pass", "tests": map[string]any{"passed": 111.0, "total": 112.0}}, {"verdict": "pass", "tests": map[string]any{"failed": 1.0}}} {
		task.Event.StructuredResult = result
		if _, why := outcome(task); why == "" {
			t.Fatal("异常证据被认作通过", result)
		}
	}
	f := Workflow{Input: &WorkflowInput{Prompt: "public", References: []string{"other"}}, Stages: []WorkflowStage{{ID: "develop", Result: "private", Note: "history"}, {ID: "review", Independent: true, ReadOnly: true, Note: "prior"}}}
	q := f.buildTask(f.Stages[1])
	if len(q.References) != 0 || q.SessionMode != "new_clean" || strings.Contains(q.Payload.Prompt, "private") || strings.Contains(q.Payload.Prompt, "prior") || strings.Contains(q.Payload.Prompt, "history") {
		t.Fatal(q)
	}
}

func TestFlowRecoveryRequiresAReceipt(t *testing.T) {
	s := routeControl(t)
	id := "wf-state"
	st := WorkflowStage{ID: "review", Role: "reviewer", Status: "dispatching", DispatchID: "dsp-one"}
	f := Workflow{WorkflowID: id, ProjectID: "demo", Mode: "automatic", Status: "active", CurrentStage: "review", DecisionOwner: "main", Input: &WorkflowInput{Prompt: "read"}, Stages: []WorkflowStage{st}}
	s.workflows[id] = f
	h := s.hosts["remote"]
	h.LastHelloAt = time.Now()
	s.hosts["remote"] = h
	for i := 0; i < 3; i++ {
		if err := s.reconcileFlow(context.Background(), id); err != nil {
			t.Fatal(err)
		}
	}
	f = s.workflows[id]
	if f.current().Verdict != "unknown" || len(s.taskEvents) != 1 || s.taskEvents[0].Decision != "unknown" || len(s.tasks) != 0 {
		t.Fatal(f, s.taskEvents)
	}
	if _, err := s.Workflow(WorkflowRequest{Action: "retry", WorkflowID: id, StageID: st.ID, DispatchID: st.DispatchID, Note: "repeat"}); err == nil {
		t.Fatal("重复派单")
	}
	if _, err := os.Stat(filepath.Join(s.Home, "workflows", id+".json")); err != nil {
		t.Fatal(err)
	}
}

func TestStateViewsOmitRepeatedHistory(t *testing.T) {
	s := routeControl(t)
	h := s.hosts["remote"]
	h.RecentRuns = []protocol.ActiveRun{{DispatchID: "duplicate"}}
	s.hosts["remote"] = h
	q := protocol.TaskDispatch{DispatchID: "one", ProjectID: "demo", OwnerSessionID: "main", Payload: protocol.DispatchPayload{Prompt: strings.Repeat("指令", 2000)}, Execution: &protocol.Execution{Instructions: "long hint"}}
	s.tasks["one"] = TaskView{State: protocol.StateCompleted, Request: q, UpdatedAt: time.Now(), Event: protocol.TaskEvent{Event: "completed", StructuredResult: map[string]any{"verdict": "fail", "large": strings.Repeat("a", 8192)}}}
	for _, view := range []string{"registry", "hosts", "summary", "panel"} {
		body := apiTest(t, s, "GET", "/local/state?view="+view, nil).Body.String()
		if strings.Contains(body, "duplicate") || strings.Contains(body, "large") || strings.Contains(body, "指令") || strings.Contains(body, "long hint") {
			t.Fatal(view, "未精简")
		}
		if (view == "summary" || view == "panel") && (!strings.Contains(body, "fail") || !strings.Contains(body, "prompt_chars")) {
			t.Fatal(view, body)
		}
	}
	var data struct {
		Tasks []TaskView `json:"tasks"`
	}
	r := apiTest(t, s, "GET", "/local/state?view=detail&dispatch_id=one", nil)
	if json.Unmarshal(r.Body.Bytes(), &data) != nil || len(data.Tasks) != 1 || data.Tasks[0].Request.Payload.Prompt != q.Payload.Prompt || data.Tasks[0].Request.Execution.Instructions != "long hint" {
		t.Fatal("原始请求已丢失")
	}
}
