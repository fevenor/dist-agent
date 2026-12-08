package control

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"dist-agent/internal/defaults"
)

func registerCrossHostProject(s *Control, id, host string) {
	s.mu.Lock()
	s.projects[id] = defaults.Project{ID: id, RelPath: id, PrimaryHost: host, MCPBackend: "none"}
	s.mu.Unlock()
}

func TestWorkflowInitRequiresRegisteredCrossHostProject(t *testing.T) {
	s := testControl(t)
	request := WorkflowRequest{Action: "init", WorkflowID: "wf-ghost", ProjectID: "ghost", SessionID: "session", Title: "work", Level: "L1", Reason: "small"}
	assertRejected := func(want string) {
		t.Helper()
		if _, err := s.Workflow(request); err == nil || err.Error() != want {
			t.Fatalf("got %v want %q", err, want)
		}
		if _, err := os.Stat(filepath.Join(s.Home, "workflows", "wf-ghost.json")); !os.IsNotExist(err) {
			t.Fatal("被拒绝的 init 仍落盘", err)
		}
		s.mu.Lock()
		count := len(s.workflows)
		s.mu.Unlock()
		if count != 0 {
			t.Fatal("被拒绝的 init 进入了内存台账", count)
		}
	}
	noProjects := "dist_workflow 仅允许已登记的跨机项目；当前没有已登记的跨机项目，请先在面板挂载跨机工作区"
	assertRejected(noProjects)
	// 仅登记主控本机项目（显式或沿用默认主机）时同样拒绝，且不计入可用项目。
	s.projects["local"] = defaults.Project{ID: "local", RelPath: "local", PrimaryHost: "control-local"}
	s.Config.DefaultPrimaryHost = "control-local"
	s.projects["inherited"] = defaults.Project{ID: "inherited", RelPath: "inherited"}
	assertRejected(noProjects)
	request.ProjectID = "local"
	assertRejected(noProjects)
	// 登记跨机项目后列出可用项目（按字典序），仍未登记的项目继续被拒。
	registerCrossHostProject(s, "zeta", "remote")
	registerCrossHostProject(s, "alpha", "remote")
	listed := "dist_workflow 仅允许已登记的跨机项目；可用项目：alpha、zeta"
	request.ProjectID = "ghost"
	assertRejected(listed)
	request.ProjectID = "local"
	assertRejected(listed)
	// 已登记的跨机项目通过，并保留首个会话。
	request.ProjectID, request.WorkflowID = "alpha", "wf-alpha"
	f, err := s.Workflow(request)
	if err != nil || f.ProjectID != "alpha" || f.SessionID != "session" || !reflect.DeepEqual(f.SessionIDs, []string{"session"}) {
		t.Fatal(f, err)
	}
	// init 自身的必填校验先于项目校验，文案保持不变。
	if _, err = s.Workflow(WorkflowRequest{Action: "init", WorkflowID: "wf-missing", ProjectID: "ghost", Title: "work", Level: "L1"}); err == nil || err.Error() != "init 需要 project_id、title 与 reason" {
		t.Fatal(err)
	}
}

func TestWorkflowSessionIDsFollowRelaySessions(t *testing.T) {
	s := testControl(t)
	registerCrossHostProject(s, "demo", "remote")
	f, err := s.Workflow(WorkflowRequest{Action: "init", WorkflowID: "wf-relay", ProjectID: "demo", SessionID: "session-a", Title: "目标", Level: "L2", Reason: "standard"})
	if err != nil || !reflect.DeepEqual(f.SessionIDs, []string{"session-a"}) {
		t.Fatal(f, err)
	}
	advance := func(stage, status, session string) Workflow {
		t.Helper()
		f, err := s.Workflow(WorkflowRequest{Action: "advance", WorkflowID: "wf-relay", StageID: stage, StageStatus: status, SessionID: session})
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	// 跨会话接力追加并去重，首建会话保持首位。
	if f = advance("intake", "done", "session-b"); !reflect.DeepEqual(f.SessionIDs, []string{"session-a", "session-b"}) || f.SessionID != "session-a" {
		t.Fatal(f.SessionIDs, f.SessionID)
	}
	if f = advance("detail_design", "in_progress", "session-b"); !reflect.DeepEqual(f.SessionIDs, []string{"session-a", "session-b"}) {
		t.Fatal("重复会话未去重", f.SessionIDs)
	}
	if f = advance("detail_design", "done", ""); !reflect.DeepEqual(f.SessionIDs, []string{"session-a", "session-b"}) {
		t.Fatal("空会话改变了列表", f.SessionIDs)
	}
	// 调级可同时接力新会话并更新目标名称。
	f, err = s.Workflow(WorkflowRequest{Action: "reclassify", WorkflowID: "wf-relay", Level: "L3", Reason: "larger", SessionID: "session-c", Title: "新目标"})
	if err != nil || f.Title != "新目标" || f.SessionID != "session-a" || !reflect.DeepEqual(f.SessionIDs, []string{"session-a", "session-b", "session-c"}) {
		t.Fatal(f, err)
	}
	// 不带标题的调级保留原标题。
	if f, err = s.Workflow(WorkflowRequest{Action: "reclassify", WorkflowID: "wf-relay", Level: "L1", Reason: "smaller", SessionID: "session-c"}); err != nil || f.Title != "新目标" || !reflect.DeepEqual(f.SessionIDs, []string{"session-a", "session-b", "session-c"}) {
		t.Fatal(f, err)
	}
	// 失败的推进不登记会话。
	if _, err = s.Workflow(WorkflowRequest{Action: "advance", WorkflowID: "wf-relay", StageID: "intake", StageStatus: "bogus", SessionID: "session-x"}); err == nil {
		t.Fatal("非法 stage_status 被接受")
	}
	raw, _ := json.Marshal(f)
	if !strings.Contains(string(raw), `"session_ids":["session-a","session-b","session-c"]`) || !strings.Contains(string(raw), `"session_id":"session-a"`) {
		t.Fatal(string(raw))
	}
	// 落盘重载后保持；旧流程文件没有 session_ids 时后续接力再补登记。
	s2, err := New(s.Home, s.Config, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if got := s2.workflows["wf-relay"]; got.Title != "新目标" || !reflect.DeepEqual(got.SessionIDs, []string{"session-a", "session-b", "session-c"}) {
		t.Fatal("session_ids 未持久化", got)
	}
	legacy, err := s.Workflow(WorkflowRequest{Action: "init", WorkflowID: "wf-legacy", ProjectID: "demo", Title: "旧流程", Level: "L1", Reason: "small"})
	if err != nil || legacy.SessionIDs != nil {
		t.Fatal(legacy, err)
	}
	raw, _ = json.Marshal(legacy)
	if strings.Contains(string(raw), "session_ids") {
		t.Fatal("空列表不应输出 session_ids", string(raw))
	}
	if legacy, err = s.Workflow(WorkflowRequest{Action: "advance", WorkflowID: "wf-legacy", StageID: "intake", StageStatus: "done", SessionID: "session-z"}); err != nil || !reflect.DeepEqual(legacy.SessionIDs, []string{"session-z"}) || legacy.SessionID != "" {
		t.Fatal(legacy, err)
	}
}

func TestWorkflowCurrentStagePrefersLatestActiveStage(t *testing.T) {
	s := testControl(t)
	registerCrossHostProject(s, "demo", "remote")
	f, err := s.Workflow(WorkflowRequest{Action: "init", WorkflowID: "wf-stage", ProjectID: "demo", Title: "阶段", Level: "L3", Reason: "complex"})
	if err != nil || f.CurrentStage != "intake" {
		t.Fatal(f.CurrentStage, err)
	}
	advance := func(stage, status, want string) {
		t.Helper()
		f, err := s.Workflow(WorkflowRequest{Action: "advance", WorkflowID: "wf-stage", StageID: stage, StageStatus: status})
		if err != nil || f.CurrentStage != want {
			t.Fatalf("%s=%s: current_stage=%q want %q (%v)", stage, status, f.CurrentStage, want, err)
		}
	}
	// 推进为非活跃状态时按「进行中 → 待用户确认 → 待开始」兜底扫描。
	advance("intake", "done", "outline")
	advance("outline", "waiting_user", "outline")
	advance("ui_design", "in_progress", "ui_design")
	advance("detail_design", "done", "ui_design")
	if f, err = s.Workflow(WorkflowRequest{Action: "reclassify", WorkflowID: "wf-stage", Level: "L2", Reason: "smaller"}); err != nil || f.CurrentStage != "ui_design" {
		t.Fatalf("调级后进行中阶段应优先于更早的待确认阶段: %q %v", f.CurrentStage, err)
	}
	advance("ui_design", "done", "outline")
	if f, err = s.Workflow(WorkflowRequest{Action: "advance", WorkflowID: "wf-stage", StageID: "outline", StageStatus: "skipped", Note: "无需概要评估"}); err != nil || f.CurrentStage != "implement" {
		t.Fatalf("无活跃阶段时应取第一个待开始阶段: %q %v", f.CurrentStage, err)
	}
	advance("detail_design", "in_progress", "detail_design")
	// 实机缺陷：deliver 先被标为 waiting_user，随后 verify 推进为 in_progress，当前阶段必须是 verify。
	advance("deliver", "waiting_user", "deliver")
	advance("verify", "in_progress", "verify")
	advance("detail_design", "done", "verify")
	advance("implement", "done", "verify")
	// verify 结束后回到仍待用户确认的 deliver；deliver 完成后取第一个待开始阶段。
	advance("verify", "done", "deliver")
	advance("deliver", "done", "freeze_smoke")
}

func TestWorkflowLoadBackfillsCreatorSession(t *testing.T) {
	s := testControl(t)
	// 旧版台账只有首建会话 session_id，没有 session_ids。
	legacy := `{"workflow_id":"wf-legacy","project_id":"demo","session_id":"session-first","title":"legacy","level":"L1","level_history":[],"current_stage":"intake","status":"active","stages":[{"id":"intake","label":"明确需求","status":"in_progress"},{"id":"implement","label":"开发实现","status":"pending"},{"id":"deliver","label":"交付验收","status":"pending"}]}`
	dir := filepath.Join(s.Home, "workflows")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "wf-legacy.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.loadWorkflows(); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	loaded := s.workflows["wf-legacy"]
	s.mu.Unlock()
	if !reflect.DeepEqual(loaded.SessionIDs, []string{"session-first"}) {
		t.Fatal("加载旧流程未补首建会话", loaded.SessionIDs)
	}
	// 其他会话接力后首建会话保持首位，并随推进落盘。
	got, err := s.Workflow(WorkflowRequest{Action: "advance", WorkflowID: "wf-legacy", SessionID: "session-second", StageID: "intake", StageStatus: "done"})
	if err != nil || !reflect.DeepEqual(got.SessionIDs, []string{"session-first", "session-second"}) {
		t.Fatal(got.SessionIDs, err)
	}
	if got.CurrentStage != "implement" {
		t.Fatal("首个 pending 阶段应成为当前阶段", got.CurrentStage)
	}
	b, err := os.ReadFile(filepath.Join(dir, "wf-legacy.json"))
	var stored Workflow
	if err != nil || json.Unmarshal(b, &stored) != nil || !reflect.DeepEqual(stored.SessionIDs, []string{"session-first", "session-second"}) {
		t.Fatal("接力会话未落盘", err, string(b))
	}
}
