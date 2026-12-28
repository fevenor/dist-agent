package control

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func registerCrossHostProject(s *Control, id, host string) {
	s.mu.Lock()
	s.projects[id] = defaults.Project{ID: id, RelPath: id, PrimaryHost: host, MCPBackend: "none"}
	s.mu.Unlock()
}

func TestWorkflowPlanRequiresRegisteredProject(t *testing.T) {
	s := testControl(t)
	request := WorkflowPlanRequest{WorkflowID: "wf-ghost", ProjectID: "ghost", SessionID: "session", Title: "work", Prompt: "do it", Template: "l1-quick"}
	assertRejected := func(req WorkflowPlanRequest, want string) {
		t.Helper()
		if _, err := s.PlanWorkflow(context.Background(), req); err == nil || err.Error() != want {
			t.Fatalf("got %v want %q", err, want)
		}
		s.mu.Lock()
		count := len(s.workflows)
		s.mu.Unlock()
		if count != 0 {
			t.Fatal("被拒绝的计划进入了内存台账", count)
		}
		if _, err := os.Stat(filepath.Join(s.Home, "workflows", req.WorkflowID+".json")); !os.IsNotExist(err) {
			t.Fatal("被拒绝的计划仍落盘", err)
		}
	}
	// 已有成功计划之后的拒绝场景：台账数量保持不变。
	assertStillRejected := func(req WorkflowPlanRequest, want string) {
		t.Helper()
		if _, err := s.PlanWorkflow(context.Background(), req); err == nil || err.Error() != want {
			t.Fatalf("got %v want %q", err, want)
		}
		s.mu.Lock()
		count := len(s.workflows)
		s.mu.Unlock()
		if count != 1 {
			t.Fatal("被拒绝的计划改变了内存台账", count)
		}
	}
	assertRejected(request, `项目 "ghost" 尚未登记，请先在面板挂载工作区`)
	registerCrossHostProject(s, "demo", "remote")
	request.ProjectID = "demo"
	bad := request
	bad.Template = "no-such"
	assertRejected(bad, `未知流程模板 "no-such"`)
	bad = request
	bad.WorkflowID = "Bad ID"
	assertRejected(bad, "需要合法 workflow_id")
	bad = request
	bad.Prompt = " "
	assertRejected(bad, "计划合成需要 title 和 prompt")
	// 已登记项目通过：产出 plan_draft 草案，保留首建会话，尚未派单。
	f, err := s.PlanWorkflow(context.Background(), request)
	if err != nil || f.ProjectID != "demo" || f.SessionID != "session" || !reflect.DeepEqual(f.SessionIDs, []string{"session"}) || f.Status != "plan_draft" {
		t.Fatal(f, err)
	}
	for _, st := range f.Stages {
		if st.Status != "pending" && st.Status != "skipped" || st.DispatchID != "" {
			t.Fatalf("draft must not carry dispatch facts: %+v", st)
		}
	}
	assertStillRejected(request, "workflow_id 已存在")
	// 不带 workflow_id 时自动生成编号。
	auto, err := s.PlanWorkflow(context.Background(), WorkflowPlanRequest{ProjectID: "demo", Title: "work", Prompt: "do it", Template: "l1-quick"})
	if err != nil || !defaults.ValidID(auto.WorkflowID) || auto.WorkflowID == "wf-ghost" {
		t.Fatal(auto.WorkflowID, err)
	}
	// 模板引用未定义岗位时整份计划拒绝。
	put(t, filepath.Join(s.Home, "workflows.yaml"), "workflows:\n  broken:\n    label: Broken\n    stages:\n      - {id: s1, role: nobody}\n")
	bad = request
	bad.WorkflowID = "wf-broken"
	bad.Template = "broken"
	if _, err := s.PlanWorkflow(context.Background(), bad); err == nil || !strings.Contains(err.Error(), "未定义岗位角色") {
		t.Fatal(err)
	}
	s.mu.Lock()
	count := len(s.workflows)
	s.mu.Unlock()
	if count != 2 {
		t.Fatal("被拒绝的计划改变了内存台账", count)
	}
}

func TestWorkflowSessionIDsFollowRelaySessions(t *testing.T) {
	s := testControl(t)
	registerCrossHostProject(s, "demo", "remote")
	put(t, filepath.Join(s.Home, "workflows.yaml"), `
workflows:
  relay:
    label: 接力
    stages:
      - {id: implement, label: 开发, role: implementer}
      - {id: accept, label: 验收, human_gate: accept}
      - {id: audit, label: 审计, role: analyst}
      - {id: deliver, label: 交付, human_gate: accept}
`)
	f, err := s.PlanWorkflow(context.Background(), WorkflowPlanRequest{WorkflowID: "wf-relay", ProjectID: "demo", SessionID: "session-a", Title: "目标", Prompt: "build", Template: "relay"})
	if err != nil || !reflect.DeepEqual(f.SessionIDs, []string{"session-a"}) {
		t.Fatal(f, err)
	}
	// 主机离线：启动后首个阶段排队等待，不会产生派单。
	if f, err = s.StartWorkflow(context.Background(), WorkflowRequest{WorkflowID: "wf-relay", SessionID: "session-b"}); err != nil || f.Status != "running" || f.CurrentStage != "implement" {
		t.Fatal(f.Status, f.CurrentStage, err)
	}
	if !reflect.DeepEqual(f.SessionIDs, []string{"session-a", "session-b"}) || f.SessionID != "session-a" || f.DecisionOwner != "session-b" {
		t.Fatal(f.SessionIDs, f.SessionID, f.DecisionOwner)
	}
	f.Stages[0].Status, f.Stages[0].Verdict = "done", "pass"
	putFlow(t, s, f)
	if err := s.reconcileFlow(context.Background(), "wf-relay"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	f = s.workflows["wf-relay"]
	events := slices.Clone(s.taskEvents)
	s.mu.Unlock()
	if f.Status != "waiting_user" || f.CurrentStage != "accept" || len(events) != 1 || events[0].Decision != "waiting_user" || events[0].OwnerSessionID != "session-b" {
		t.Fatalf("gate must wait for the relayed owner: %+v %+v", f, events)
	}
	// 失败的审批不登记会话。
	if _, err := s.ApproveWorkflow(context.Background(), WorkflowRequest{WorkflowID: "wf-relay", StageID: "accept", Decision: "reject", SessionID: "session-x"}); err == nil {
		t.Fatal("驳回缺少原因被接受")
	}
	s.mu.Lock()
	f = s.workflows["wf-relay"]
	s.mu.Unlock()
	if !reflect.DeepEqual(f.SessionIDs, []string{"session-a", "session-b"}) {
		t.Fatal("失败的审批登记了会话", f.SessionIDs)
	}
	// 跨会话接力追加并去重，首建会话保持首位；决策事件续接新的所有者会话。
	if f, err = s.ApproveWorkflow(context.Background(), WorkflowRequest{WorkflowID: "wf-relay", StageID: "accept", Note: "ok", SessionID: "session-c"}); err != nil || !reflect.DeepEqual(f.SessionIDs, []string{"session-a", "session-b", "session-c"}) || f.SessionID != "session-a" {
		t.Fatal(f.SessionIDs, err)
	}
	s.mu.Lock()
	f = s.workflows["wf-relay"]
	events = slices.Clone(s.taskEvents)
	s.mu.Unlock()
	// 审计阶段在离线主机上排队等待，不产生新的决策事件。
	if len(events) != 1 || f.DecisionOwner != "session-c" || f.Status != "running" || f.Stages[2].Status != "queued" || f.Stages[2].WaitReason == "" {
		t.Fatal(events, f.Status, f.Stages[2])
	}
	s.mu.Lock()
	f = s.workflows["wf-relay"]
	s.mu.Unlock()
	f.Stages[2].Status, f.Stages[2].Verdict = "done", "pass"
	f.Stages[3].Status = "waiting_user"
	f.Status, f.CurrentStage = "waiting_user", "deliver"
	putFlow(t, s, f)
	if f, err = s.ApproveWorkflow(context.Background(), WorkflowRequest{WorkflowID: "wf-relay", StageID: "deliver", Note: "ship", SessionID: "session-c"}); err != nil || !reflect.DeepEqual(f.SessionIDs, []string{"session-a", "session-b", "session-c"}) || f.Status != "completed" {
		t.Fatal(f.SessionIDs, f.Status, err)
	}
	s.mu.Lock()
	events = slices.Clone(s.taskEvents)
	s.mu.Unlock()
	// 由同一决策所有者会话（session-c）自身 approve 结案时不再向自己回弹重复 finished 回调。
	if len(events) != 1 || f.DecisionOwner != "session-c" {
		t.Fatal(events)
	}
	raw, _ := json.Marshal(f)
	if !strings.Contains(string(raw), `"session_ids":["session-a","session-b","session-c"]`) || !strings.Contains(string(raw), `"session_id":"session-a"`) {
		t.Fatal(string(raw))
	}
	// 落盘内容保持（已完成流程不再作为活跃流程加载）。
	raw2, err := os.ReadFile(filepath.Join(s.Home, "workflows", "wf-relay.json"))
	var stored Workflow
	if err != nil || json.Unmarshal(raw2, &stored) != nil || stored.Title != "目标" || !reflect.DeepEqual(stored.SessionIDs, []string{"session-a", "session-b", "session-c"}) || stored.Status != "completed" {
		t.Fatal("session_ids 未持久化", err, string(raw2))
	}
	s2, err := New(s.Home, s.Config, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if _, loaded := s2.workflows["wf-relay"]; loaded {
		t.Fatal("completed workflow must not be reloaded as open")
	}
	// 不带会话的计划不输出 session_ids。
	registerCrossHostProject(s, "solo", "remote")
	legacy, err := s.PlanWorkflow(context.Background(), WorkflowPlanRequest{WorkflowID: "wf-solo", ProjectID: "solo", Title: "旧流程", Prompt: "x", Template: "l1-quick"})
	if err != nil || legacy.SessionIDs != nil {
		t.Fatal(legacy, err)
	}
	raw, _ = json.Marshal(legacy)
	if strings.Contains(string(raw), "session_ids") {
		t.Fatal("空列表不应输出 session_ids", string(raw))
	}
	if legacy, err = s.StartWorkflow(context.Background(), WorkflowRequest{WorkflowID: "wf-solo", SessionID: "session-z"}); err != nil || !reflect.DeepEqual(legacy.SessionIDs, []string{"session-z"}) || legacy.SessionID != "session-z" {
		t.Fatal(legacy, err)
	}
}

func TestWorkflowLoadBackfillsCreatorSession(t *testing.T) {
	s := testControl(t)
	// 台账只有首建会话 session_id，没有 session_ids 列表。
	legacy := `{"workflow_id":"wf-legacy","project_id":"demo","session_id":"session-first","title":"legacy","template":"l1-quick","mode":"automatic","status":"waiting_user","current_stage":"accept","decision_owner":"session-first","input":{"prompt":"x"},"stages":[{"id":"implement","label":"开发","role":"implementer","status":"done","verdict":"pass"},{"id":"accept","label":"交付验收","status":"waiting_user","wait_reason":"accept"},{"id":"audit","label":"审计","role":"analyst","status":"pending"}]}`
	dir := filepath.Join(s.Home, "workflows")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "wf-legacy.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	registerCrossHostProject(s, "demo", "remote")
	if err := s.loadWorkflows(); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	loaded := s.workflows["wf-legacy"]
	s.mu.Unlock()
	if !reflect.DeepEqual(loaded.SessionIDs, []string{"session-first"}) {
		t.Fatal("加载未补首建会话", loaded.SessionIDs)
	}
	// 其他会话接力后首建会话保持首位，并随审批落盘。
	got, err := s.ApproveWorkflow(context.Background(), WorkflowRequest{WorkflowID: "wf-legacy", SessionID: "session-second", StageID: "accept", Note: "ok"})
	if err != nil || !reflect.DeepEqual(got.SessionIDs, []string{"session-first", "session-second"}) {
		t.Fatal(got.SessionIDs, err)
	}
	if got.CurrentStage != "audit" || got.Status != "running" {
		t.Fatal("首个待执行阶段应成为当前阶段", got.CurrentStage, got.Status)
	}
	b, err := os.ReadFile(filepath.Join(dir, "wf-legacy.json"))
	var stored Workflow
	if err != nil || json.Unmarshal(b, &stored) != nil || !reflect.DeepEqual(stored.SessionIDs, []string{"session-first", "session-second"}) || stored.DecisionOwner != "session-second" {
		t.Fatal("接力会话未落盘", err, string(b))
	}
}

func TestTriageAskUserSuppressesSelfEchoAndFixedReasoningModel(t *testing.T) {
	s := testControl(t)
	s.mu.Lock()
	s.hosts["worker"] = HostView{
		State: protocol.HostOnline,
		HostHello: protocol.HostHello{
			HostID: "worker",
			Harnesses: []protocol.HarnessCapability{{
				Name: "agy-cli", Driver: "acp", Surface: "cli", Runtime: "agy", Available: true,
				Models: []protocol.ModelCapability{{ID: "gemini-pro-orchestrator-neon", Label: "Orchestrator (Neon)"}},
			}},
		},
	}
	f := Workflow{
		WorkflowID: "wf-echo", ProjectID: "demo", SessionID: "owner-1", DecisionOwner: "owner-1",
		Status: "waiting_triage", CurrentStage: "analyze",
		Stages: []WorkflowStage{{ID: "analyze", Label: "分析", Role: "analyst", Status: "waiting_triage"}},
	}
	s.workflows[f.WorkflowID] = f
	s.mu.Unlock()

	// 主控自己调用 ask_user 不回弹重复 waiting_user 事件。
	if _, err := s.TriageWorkflow(context.Background(), TriageRequest{WorkflowID: "wf-echo", SessionID: "owner-1", Action: "ask_user", Note: "need decision"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	if len(s.taskEvents) != 0 {
		t.Fatalf("self ask_user must not emit echo callback, got %+v", s.taskEvents)
	}
	f.Status = "waiting_triage"
	f.Stages[0].Status = "waiting_triage"
	s.workflows[f.WorkflowID] = f
	s.mu.Unlock()

	// 外部调用（无 SessionID）仍正常通知。
	if _, err := s.TriageWorkflow(context.Background(), TriageRequest{WorkflowID: "wf-echo", Action: "ask_user", Note: "external"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	if len(s.taskEvents) != 1 || s.taskEvents[0].Decision != "waiting_user" {
		t.Fatalf("external ask_user must emit waiting_user event, got %+v", s.taskEvents)
	}
	// planner 对已探测且无 ReasoningLevels 的模型清零 Reasoning 并写柔和说明。
	st := WorkflowStage{ID: "analyze", Role: "analyst", Archetype: "plan", Surface: "cli", HostID: "worker"}
	ov := &VerbalOverrides{All: &defaults.SlotTarget{ModelFamily: "gemini", Model: "gemini-pro-orchestrator-neon", Reasoning: "high"}}
	if err := s.resolveStageBindingLocked(defaults.DefaultAgentsConfig(), "balanced-mix", ov, &st, defaults.DefaultAgentsConfig().Roles["analyst"], "worker", true, false); err != nil {
		t.Fatal(err)
	}
	s.mu.Unlock()
	if st.Reasoning != "" || !strings.Contains(st.ReasoningNote, "固定推理") {
		t.Fatalf("expected fixed reasoning cleared with note, got reasoning=%q note=%q", st.Reasoning, st.ReasoningNote)
	}
}
