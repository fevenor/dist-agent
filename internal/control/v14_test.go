package control

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func apiStatus(t *testing.T, s *Control, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(b)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:7701"+path, reader)
	req.RemoteAddr = "127.0.0.1:12345"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	s.LocalHandler().ServeHTTP(w, req)
	return w
}

func TestV14R01CommentEditAndPlanSnapshot(t *testing.T) {
	s := routeControl(t)
	put(t, filepath.Join(s.Home, "workflows.yaml"), `
workflows:
  two-step:
    label: Two Step
    mode: automatic
    stages:
      - {id: analyze, label: Analyze, role: analyst, read_only: true, decision: auto}
      - {id: accept, label: Accept, decision: user}
`)
	wf, err := s.Workflow(WorkflowRequest{
		Action:    "init",
		Template:  "two-step",
		ProjectID: "demo",
		SessionID: "main",
		Title:     "R01",
		Reason:    "test",
		Input:     &WorkflowInput{Prompt: "check"},
	})
	if err != nil || wf.Plan == nil {
		t.Fatalf("init failed: %+v err=%v", wf, err)
	}
	// 修改注释和无关角色不得拦截已建账流程。
	orig, _ := os.ReadFile(filepath.Join(s.Home, "agents.yaml"))
	put(t, filepath.Join(s.Home, "agents.yaml"), "# comment updated\n"+string(orig)+"\n  extra: {preset: quick, read_only: true}\n")
	if _, err := s.Workflow(WorkflowRequest{
		Action:     "start",
		WorkflowID: wf.WorkflowID,
		StageID:    "analyze",
	}); err != nil {
		t.Fatalf("comment/unrelated edit must not block workflow start: %v", err)
	}
}

func TestV14R02StaticVsRuntimeAvailabilityAndR03QueuedClose(t *testing.T) {
	s := routeControl(t)
	h := s.hosts["remote"]
	h.HostID = "later-host"
	h.State = protocol.HostOffline
	s.hosts["later-host"] = h
	put(t, filepath.Join(s.Home, "agents.yaml"), `
executors:
  remote-dsh: {host: remote, harness: dsh, models: {m1: {id: a, provider: demo}}}
  later-dsh: {host: later-host, harness: dsh, models: {m2: {id: b, provider: demo}}}
roles:
  first: {executor: remote-dsh, model: m1, read_only: true}
  second: {executor: later-dsh, model: m2, read_only: true}
`)
	// 验证 routeLocked 静态模式允许离线主机通过，运行模式返回 tempUnavailableError。
	q := protocol.TaskDispatch{Role: "second", ProjectID: "demo", TargetHost: "later-host"}
	report, err := defaults.LoadAgentsReport(s.Home)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.routeLocked(report.ValidAgents, &q, true); err != nil {
		t.Fatalf("static check should pass for offline host: %v", err)
	}
	q2 := protocol.TaskDispatch{Role: "second", ProjectID: "demo", TargetHost: "later-host"}
	if err := s.routeLocked(report.ValidAgents, &q2, false); err == nil {
		t.Fatal("runtime check must fail when host is offline")
	} else if _, ok := isTempUnavailable(err); !ok {
		t.Fatalf("expected tempUnavailableError, got %T: %v", err, err)
	}

	// R02: 排队等待离线主机不分配 dispatch_id、不增加 Attempts。
	wf := Workflow{
		WorkflowID: "wf-wait", ProjectID: "demo", Mode: "automatic", Status: "active",
		CurrentStage: "step1", Input: &WorkflowInput{Prompt: "go"},
		Stages: []WorkflowStage{{ID: "step1", Role: "first", Status: "queued"}},
	}
	rh := s.hosts["remote"]
	rh.State = protocol.HostOffline
	s.hosts["remote"] = rh
	s.workflows["wf-wait"] = wf
	if err := s.reconcileFlow(context.Background(), "wf-wait"); err != nil {
		t.Fatal(err)
	}
	got := s.workflows["wf-wait"]
	if got.current().Attempts != 0 || got.current().DispatchID != "" || got.current().WaitReason == "" {
		t.Fatalf("waiting queued stage mutated dispatch/attempts: %+v", got.current())
	}

	// R03: 未分配派单的 queued 流程允许带 note 撤销关闭。
	closed, err := s.Workflow(WorkflowRequest{Action: "close", WorkflowID: "wf-wait", Note: "cancelled before send"})
	if err != nil || closed.Status != "closed" {
		t.Fatalf("expected un-dispatched queued workflow to close, got %+v err=%v", closed, err)
	}
}

func TestV14R04TerminalConfirmedBeforeTrim(t *testing.T) {
	s := routeControl(t)
	f, task := decisionFixture()
	f.Stages[0].Status = "blocked"
	f.Stages[0].AwaitingTerminal = true
	f.Stages[0].Verdict = "needs_input"
	s.workflows[f.WorkflowID] = f
	s.tasks[task.Request.DispatchID] = TaskView{
		Request: task.Request,
		State:   protocol.StateWaitingInput,
		Event:   protocol.TaskEvent{DispatchID: task.Request.DispatchID, Event: "needs_input"},
	}
	// 终态到达先写回台账，再解除裁剪保护。
	s.mu.Lock()
	s.recordLocked("remote", task.Request, protocol.TaskEvent{DispatchID: task.Request.DispatchID, Event: "cancelled", Summary: "done cancel"})
	s.mu.Unlock()
	updated := s.workflows[f.WorkflowID]
	if updated.Stages[0].TerminalEvent != "cancelled" || updated.Stages[0].AwaitingTerminal {
		t.Fatalf("terminal event not persisted on stage: %+v", updated.Stages[0])
	}
	// 模拟任务被裁剪后仍允许 retry 和 close。
	delete(s.tasks, task.Request.DispatchID)
	if _, err := s.Workflow(WorkflowRequest{
		Action: "close", WorkflowID: f.WorkflowID, Note: "done after trim",
	}); err != nil {
		t.Fatalf("expected close after terminal confirmation & trim: %v", err)
	}
}

func TestV14R05IdempotentDispatchAndR06ResumeNormalizeAndR09HostFirst(t *testing.T) {
	s := routeControl(t)
	// R09: 默认先解析项目主工作机，显式冲突主机报错。
	conflict := protocol.TaskDispatch{
		ProjectID:  "demo",
		TargetHost: "another",
		Role:       "analyst",
		Payload:    protocol.DispatchPayload{Prompt: "test"},
	}
	if _, err := s.Dispatch(context.Background(), conflict); err == nil {
		t.Fatal("expected conflicting host/executor error")
	}

	// R05: 已存在 dispatch_id 幂等复用原 task_id，改 prompt 冲突。
	orig := protocol.TaskDispatch{
		DispatchID: "dsp-idem-1",
		TaskID:     "tsk-orig-1",
		ProjectID:  "demo",
		TargetHost: "remote",
		Mode:       "background",
		AgentName:  "dsh",
		Payload:    protocol.DispatchPayload{Prompt: "same prompt"},
	}
	s.tasks["dsp-idem-1"] = TaskView{
		Request: orig,
		State:   protocol.StateRunning,
		Event:   protocol.TaskEvent{DispatchID: "dsp-idem-1", Event: "started"},
	}
	retry := protocol.TaskDispatch{
		DispatchID: "dsp-idem-1",
		ProjectID:  "demo",
		Mode:       "background",
		AgentName:  "dsh",
		Payload:    protocol.DispatchPayload{Prompt: "same prompt"},
	}
	raw, err := s.Dispatch(context.Background(), retry)
	if err != nil || !strings.Contains(string(raw), "tsk-orig-1") {
		t.Fatalf("expected idempotent response reusing tsk-orig-1, got %s err=%v", raw, err)
	}
	bad := retry
	bad.Payload.Prompt = "different prompt"
	if _, err := s.Dispatch(context.Background(), bad); err == nil {
		t.Fatal("expected conflict for changed prompt on same dispatch_id")
	}

	// R06: 续接按有效绑定与集合比较 write paths 与 references。
	q := protocol.TaskDispatch{
		DispatchID: "r6-prev",
		Role:       "analyst",
		ProjectID:  "demo",
		References: []string{"other"},
		VCSAndScope: protocol.VCSAndScope{
			AllowedWritePaths: []string{"src/**", "docs/**"},
		},
	}
	if err := s.resolveExecution(&q); err != nil {
		t.Fatal(err)
	}
	s.tasks["r6-prev"] = TaskView{
		Request: q,
		State:   protocol.StateCompleted,
		Event:   protocol.TaskEvent{Event: "completed", SessionID: "s-r6"},
	}
	resume := protocol.TaskDispatch{
		DispatchID:  "r6-next",
		ProjectID:   "demo",
		SessionMode: "resume",
		SessionID:   "s-r6",
		References:  []string{"other"},
		Selection:   protocol.Selection{Model: "glm", Reasoning: "max"}, // 显式等价于 preset quick
		VCSAndScope: protocol.VCSAndScope{
			AllowedWritePaths: []string{"docs/**", "src/**"}, // 换序
		},
	}
	if err := s.resolveExecution(&resume); err != nil {
		t.Fatalf("equivalent selection and reordered sets must pass resume: %v", err)
	}
}

func TestV14R07BrokenRoleAndR08CorruptWorkflowAndR15R16(t *testing.T) {
	// R08: 单条损坏流程隔离，不阻断 Control 启动，且阻止同名重建并暂停孤儿 tmp 清理。
	home := t.TempDir()
	put(t, filepath.Join(home, "workflows", "bad-wf.json"), "{broken-json")
	cfg := defaults.ControlConfig{ProjectsRoot: t.TempDir(), AuthToken: "tok", DefaultMCPBackend: "serena", DefaultPrimaryHost: "remote"}
	s, err := New(home, cfg, "dev")
	if err != nil {
		t.Fatalf("corrupt single workflow must not block startup: %v", err)
	}
	if _, ok := s.corruptedWorkflows["bad-wf"]; !ok {
		t.Fatal("expected bad-wf in corruptedWorkflows")
	}
	s.projects["demo"] = defaults.Project{ID: "demo", RelPath: "demo", PrimaryHost: "remote"}
	if _, err := s.Workflow(WorkflowRequest{Action: "init", WorkflowID: "bad-wf", ProjectID: "demo", Title: "x", Reason: "y", Level: "L1"}); err == nil {
		t.Fatal("must reject recreating corrupted workflow ID")
	}

	// R07: 坏角色禁止回退 agent_name。
	put(t, filepath.Join(home, "agents.yaml"), `
executors:
  r-dsh: {host: remote, harness: dsh, models: {ok: {id: a, provider: demo}, bad: {id: "<placeholder>"}}}
roles:
  good: {executor: r-dsh, model: ok}
  broken: {executor: r-dsh, model: bad}
`)
	q := protocol.TaskDispatch{Role: "broken", AgentName: "dsh", ProjectID: "demo", TargetHost: "remote"}
	if err := s.resolveExecution(&q); err == nil {
		t.Fatal("broken role must not fall back to legacy agent_name")
	}

	// R15: 最具体已登记项目匹配。
	s.hosts["remote"] = HostView{State: protocol.HostOnline, HostHello: protocol.HostHello{HostID: "remote"}}
	s.projects["parent"] = defaults.Project{ID: "parent", RelPath: "mono", PrimaryHost: "remote"}
	s.projects["child"] = defaults.Project{ID: "child", RelPath: "mono/apps/sub", PrimaryHost: "remote"}
	s.mu.Lock()
	resolved, err := s.resolveDirectoryLocked("demo", "", "remote", "mono/apps/sub/pkg")
	s.mu.Unlock()
	if err != nil || resolved.ID != "child" {
		t.Fatalf("expected most-specific project child, got %+v err=%v", resolved, err)
	}

	// R16: 移除磁盘覆盖后若为 discovered 则保留发现态。
	s.diskProjects["disc"] = true
	s.discoveredProjects["disc"] = true
	s.projects["disc"] = defaults.Project{ID: "disc", RelPath: "disc", PrimaryHost: "remote", Workflow: "wf"}
	put(t, filepath.Join(home, "projects.yaml"), "projects: []\n")
	if err := s.reloadProjects(); err != nil {
		t.Fatal(err)
	}
	if _, still := s.projects["disc"]; !still || s.diskProjects["disc"] || s.projects["disc"].Workflow != "" {
		t.Fatalf("expected discovered fallback without disk override, got %+v disk=%v", s.projects["disc"], s.diskProjects["disc"])
	}
}

func TestV14ConfigAPIPreviewSave409422RebindAndNoProgress(t *testing.T) {
	s := routeControl(t)
	getResp := apiStatus(t, s, "GET", "/local/config/agents", nil)
	if getResp.Code != 200 {
		t.Fatalf("GET config failed: %d %s", getResp.Code, getResp.Body.String())
	}
	var loaded struct {
		Revision string `json:"revision"`
	}
	_ = json.Unmarshal(getResp.Body.Bytes(), &loaded)

	// 422 on invalid draft syntax.
	badResp := apiStatus(t, s, "POST", "/local/config/save", map[string]any{
		"kind": "agents", "base_revision": loaded.Revision, "raw_yaml": "harnesses: [invalid",
	})
	if badResp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d %s", badResp.Code, badResp.Body.String())
	}

	// 409 on stale base_revision.
	staleResp := apiStatus(t, s, "POST", "/local/config/save", map[string]any{
		"kind": "agents", "base_revision": "stale-rev", "raw_yaml": "harnesses: {}\n",
	})
	if staleResp.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d %s", staleResp.Code, staleResp.Body.String())
	}

	// Valid preview + save.
	previewResp := apiStatus(t, s, "POST", "/local/config/preview", map[string]any{
		"kind": "workflows", "base_revision": "", "raw_yaml": "workflows:\n  demo-flow:\n    label: Demo\n    mode: automatic\n    stages:\n      - {id: s1, label: S1, role: analyst, read_only: true, decision: auto}\n",
	})
	if previewResp.Code != 200 || !strings.Contains(previewResp.Body.String(), `"valid":true`) {
		t.Fatalf("preview failed: %d %s", previewResp.Code, previewResp.Body.String())
	}

	// Rebind preview/confirm on pending stage.
	wf := Workflow{
		WorkflowID: "wf-rebind", ProjectID: "demo", Mode: "automatic", Status: "active", Revision: 1,
		CurrentStage: "s1", Input: &WorkflowInput{Prompt: "p"},
		Stages: []WorkflowStage{{ID: "s1", Role: "analyst", ReadOnly: true, Status: "pending"}},
		Plan:   &WorkflowPlan{Version: 1, Roles: map[string]RolePlan{"analyst": {ReadOnly: true}}, Stages: map[string]StagePlan{"s1": {RoleKey: "analyst", ReadOnly: true}}},
	}
	s.workflows["wf-rebind"] = wf
	rbResp := apiStatus(t, s, "POST", "/local/workflow/rebind", map[string]any{
		"workflow_id": "wf-rebind", "revision": 1, "preview": true,
	})
	if rbResp.Code != 200 || !strings.Contains(rbResp.Body.String(), `"s1"`) {
		t.Fatalf("rebind preview failed: %d %s", rbResp.Code, rbResp.Body.String())
	}

	// No-progress reminder fires once and resets on new progress.
	s.Config.NoProgressMin = 5
	start := time.Now().Add(-10 * time.Minute)
	s.tasks["stuck"] = TaskView{
		State:          protocol.StateRunning,
		StartedAt:      start,
		LastProgressAt: start,
		Request:        protocol.TaskDispatch{DispatchID: "stuck", ProjectID: "demo", OwnerSessionID: "main"},
	}
	before := len(s.taskEvents)
	s.checkNoProgress(time.Now())
	s.checkNoProgress(time.Now())
	if len(s.taskEvents) != before+1 || s.taskEvents[len(s.taskEvents)-1].Event != "no_progress" {
		t.Fatalf("expected single no_progress reminder, got %+v", s.taskEvents)
	}
}

func TestV14CatalogHidesRoleInstructions(t *testing.T) {
	s := routeControl(t)
	put(t, filepath.Join(s.Home, "agents.yaml"), `
harnesses:
  dsh: {skills: [s1], mcp: [m1], project_skills: true}
executors:
  w-dsh:
    host: remote
    harness: dsh
    models:
      m: {id: real-m, provider: demo, reasoning: [high]}
presets:
  p: {executor: w-dsh, model: m, reasoning: high}
roles:
  inherit_role:
    label: 继承角色
    preset: p
    read_only: true
    instructions: 保留我的角色说明
`)
	catResp := apiStatus(t, s, "GET", "/local/catalog", nil)
	if catResp.Code != 200 || strings.Contains(catResp.Body.String(), "保留我的角色说明") {
		t.Fatalf("catalog leaked instructions: %d %s", catResp.Code, catResp.Body.String())
	}
}

func TestV14ACPResumeTightensReadOnlyModeToPlan(t *testing.T) {
	s := routeControl(t)
	s.hosts["remote"] = HostView{
		State: protocol.HostOnline,
		HostHello: protocol.HostHello{
			HostID: "remote",
			Entries: map[string]protocol.Entry{
				"z-cli": {Runtime: "acp", Kind: "harness", Resume: true, TemplateHash: "th1"},
			},
		},
	}
	prevExec := &protocol.Execution{Runtime: "acp", TemplateHash: "th1", ModelID: "m1", Mode: "guarded"}
	s.tasks["prev-write"] = TaskView{
		State:     protocol.StateCompleted,
		StartedAt: time.Now().Add(-time.Minute),
		Request: protocol.TaskDispatch{
			DispatchID: "prev-write", ProjectID: "demo", TargetHost: "remote", Mode: "background",
			AgentName: "z-cli", SessionMode: "new", Execution: prevExec,
		},
		Event: protocol.TaskEvent{DispatchID: "prev-write", Event: "completed", SessionID: "sid-1"},
	}
	q := protocol.TaskDispatch{
		DispatchID: "resume-ro", ProjectID: "demo", TargetHost: "remote", Mode: "background",
		SessionMode: "resume", SessionID: "sid-1",
		VCSAndScope: protocol.VCSAndScope{ReadOnly: true},
	}
	s.mu.Lock()
	err := s.restoreLocked(&q)
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if q.Execution == nil || q.Execution.Mode != "plan" {
		t.Fatalf("expected resumed read-only ACP mode=plan, got %+v", q.Execution)
	}
	if prevExec.Mode != "guarded" {
		t.Fatalf("must not mutate original prev.Execution.Mode, got %q", prevExec.Mode)
	}
}

func TestV14DSHACPResumeUsesReadOnlyPresetWithoutMode(t *testing.T) {
	s := routeControl(t)
	s.hosts["remote"] = HostView{State: protocol.HostOnline, HostHello: protocol.HostHello{
		HostID:  "remote",
		Entries: map[string]protocol.Entry{"dsh": {Runtime: "dsh", Capabilities: []string{"acp"}, Resume: true, TemplateHash: "dsh-th"}},
	}}
	s.tasks["prev-write"] = TaskView{
		State: protocol.StateCompleted, StartedAt: time.Now().Add(-time.Minute),
		Request: protocol.TaskDispatch{DispatchID: "prev-write", ProjectID: "demo", TargetHost: "remote", Mode: "background", AgentName: "dsh", SessionMode: "new", Execution: &protocol.Execution{Runtime: "dsh", Transport: "acp", TemplateHash: "dsh-th", Mode: ""}},
		Event:   protocol.TaskEvent{DispatchID: "prev-write", Event: "completed", SessionID: "sid-dsh"},
	}
	q := protocol.TaskDispatch{DispatchID: "resume-dsh-ro", ProjectID: "demo", TargetHost: "remote", Mode: "background", AgentName: "dsh", SessionMode: "resume", SessionID: "sid-dsh", VCSAndScope: protocol.VCSAndScope{ReadOnly: true}}
	s.mu.Lock()
	err := s.restoreLocked(&q)
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if q.Execution == nil || q.Execution.Mode != "" || q.Execution.Runtime != "dsh" {
		t.Fatalf("DSH ACP has no mode option and should rely on its read-only permission preset: %+v", q.Execution)
	}
}

func freeTCPAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestFallbackControlYieldsToServiceTakeover(t *testing.T) {
	home := t.TempDir()
	lanAddr := freeTCPAddr(t)
	localAddr := freeTCPAddr(t)

	cfg := defaults.ControlConfig{
		ControlListen: lanAddr,
		LocalAPI:      localAddr,
		AuthToken:     "test-token",
		ProjectsRoot:  t.TempDir(),
	}
	fb, err := New(home, cfg, "dev")
	if err != nil {
		t.Fatal(err)
	}
	fb.ManagedBy = "plugin-fallback"
	fb.WithTray = false
	fbCtx, fbCancel := context.WithCancel(context.Background())
	fb.SetShutdown(fbCancel)
	fbDone := make(chan error, 1)
	go func() { fbDone <- fb.Run(fbCtx) }()

	base := "http://" + localAddr
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, gerr := http.Get(base + "/local/health")
		if gerr == nil {
			var h map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&h)
			resp.Body.Close()
			if h["ok"] == true && h["managed_by"] == "plugin-fallback" && h["tray"] == false {
				break
			}
		}
		if time.Now().After(deadline) {
			fbCancel()
			t.Fatal("fallback control did not become healthy in time")
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 非法 reason 与不匹配 home 必须返回 403。
	for _, body := range []string{`{"reason":"other","home":"` + home + `"}`, `{"reason":"takeover","home":"/tmp/wrong-home"}`} {
		resp, perr := http.Post(base+"/local/shutdown", "application/json", strings.NewReader(body))
		if perr != nil {
			t.Fatal(perr)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for %s, got %d", body, resp.StatusCode)
		}
	}

	// 同目录 systemd 实例接管端口并优雅停止 fallback。
	svc, err := New(home, cfg, "dev")
	if err != nil {
		t.Fatal(err)
	}
	svc.ManagedBy = "systemd"
	svc.WithTray = true
	svcCtx, svcCancel := context.WithCancel(context.Background())
	defer svcCancel()
	svc.SetShutdown(svcCancel)
	svcDone := make(chan error, 1)
	go func() { svcDone <- svc.Run(svcCtx) }()

	select {
	case err := <-fbDone:
		if err != nil {
			t.Fatalf("fallback exit error: %v", err)
		}
	case <-time.After(4 * time.Second):
		fbCancel()
		t.Fatal("fallback did not exit after takeover")
	}

	deadline = time.Now().Add(3 * time.Second)
	for {
		resp, gerr := http.Get(base + "/local/health")
		if gerr == nil {
			var h map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&h)
			resp.Body.Close()
			if h["ok"] == true && h["managed_by"] == "systemd" && h["tray"] == true {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("systemd control did not take over health endpoint")
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 非 fallback 进程拒绝 takeover。
	resp, perr := http.Post(base+"/local/shutdown", "application/json", strings.NewReader(`{"reason":"takeover","home":"`+home+`"}`))
	if perr != nil {
		t.Fatal(perr)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for systemd shutdown takeover, got %d", resp.StatusCode)
	}
	svcCancel()
	if err := <-svcDone; err != nil {
		t.Fatalf("service exit error: %v", err)
	}
}

func TestConfigSaveRejectsRemovalOfModelAliasUsedByRolesAndPresets(t *testing.T) {
	s := routeControl(t)
	get := apiStatus(t, s, "GET", "/local/config/agents", nil)
	var loaded struct {
		Revision string         `json:"revision"`
		Data     map[string]any `json:"data"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &loaded); err != nil {
		t.Fatal(err)
	}
	executors := loaded.Data["executors"].(map[string]any)
	for _, id := range []string{"remote-dsh", "remote-codex"} {
		models := executors[id].(map[string]any)["models"].(map[string]any)
		delete(models, "glm")
	}
	preview := apiStatus(t, s, "POST", "/local/config/preview", map[string]any{
		"kind": "agents", "base_revision": loaded.Revision, "data": loaded.Data,
	})
	if preview.Code != http.StatusOK || !strings.Contains(preview.Body.String(), `"can_save":false`) {
		t.Fatalf("referenced model removal was not blocked in preview: %d %s", preview.Code, preview.Body.String())
	}
	saved := apiStatus(t, s, "POST", "/local/config/save", map[string]any{
		"kind": "agents", "base_revision": loaded.Revision, "data": loaded.Data,
	})
	if saved.Code != http.StatusUnprocessableEntity {
		t.Fatalf("referenced model removal was not blocked on save: %d %s", saved.Code, saved.Body.String())
	}
}

func TestACPTransportRemainsSeparateFromRuntimeFamilyInExecutionPlan(t *testing.T) {
	s := routeControl(t)
	put(t, filepath.Join(s.Home, "agents.yaml"), `
harnesses:
  dsh: {runtime: dsh, project_skills: false}
executors:
  remote-dsh:
    host: remote
    harness: dsh
    agent: dsh
    models: {glm: {id: glm-5.4, provider: axonhub, reasoning: [max]}}
roles:
  acp-dsh: {executor: remote-dsh, model: glm, reasoning: max, read_only: true}
`)
	h := s.hosts["remote"]
	h.Entries["dsh"] = protocol.Entry{Runtime: "dsh", Kind: "harness", Capabilities: []string{"acp"}, TemplateHash: "dsh-acp"}
	s.hosts["remote"] = h
	q := protocol.TaskDispatch{Role: "acp-dsh", ProjectID: "demo"}
	if err := s.resolveExecution(&q); err != nil {
		t.Fatal(err)
	}
	if q.AgentName != "dsh" || q.Execution == nil || q.Execution.Runtime != "dsh" || q.Execution.Transport != "acp" || q.Execution.Mode != "" {
		t.Fatalf("unexpected DSH ACP execution identity: agent=%q execution=%+v", q.AgentName, q.Execution)
	}
}
