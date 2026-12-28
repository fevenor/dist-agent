package control

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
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

func TestQueuedStageWaitsForOfflineHostAndUndispatchedClose(t *testing.T) {
	s := routeControl(t)
	// 排队等待离线主机：不分配 dispatch_id、不增加 Attempts，只写等待原因。
	h := s.hosts["remote"]
	h.State = protocol.HostOffline
	s.hosts["remote"] = h
	st := WorkflowStage{ID: "step1", Role: "analyst", Label: "分析", Surface: "cli", HostID: "remote", Status: "queued"}
	wf := Workflow{WorkflowID: "wf-wait", ProjectID: "demo", Status: "running", CurrentStage: st.ID, DecisionOwner: "main", Input: &WorkflowInput{Prompt: "go"}, Stages: []WorkflowStage{st}}
	putFlow(t, s, wf)
	if err := s.reconcileFlow(context.Background(), "wf-wait"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	got := s.workflows["wf-wait"]
	s.mu.Unlock()
	if cur := got.current(); cur.Attempts != 0 || cur.DispatchID != "" || cur.WaitReason == "" || cur.WaitTarget != "remote" || cur.WaitingSince.IsZero() || got.Status != "running" {
		t.Fatalf("waiting queued stage mutated dispatch/attempts: %+v", cur)
	}
	// 未分配派单的 queued 流程允许带 note 撤销关闭。
	closed, err := s.CloseWorkflow(context.Background(), WorkflowRequest{WorkflowID: "wf-wait", Note: "cancelled before send"})
	if err != nil || closed.Status != "closed" || closed.Stages[0].Status != "cancelled" {
		t.Fatalf("expected un-dispatched queued workflow to close, got %+v err=%v", closed, err)
	}
}

func TestTerminalEventIsRecordedBeforeTaskTrim(t *testing.T) {
	s := routeControl(t)
	st := WorkflowStage{ID: "review", Role: "reviewer", Label: "独立评审", Surface: "cli", HostID: "remote", Status: "blocked", DispatchID: "one", Attempts: 1, AwaitingTerminal: true, Verdict: "blocked"}
	f := Workflow{WorkflowID: "wf", ProjectID: "demo", Status: "waiting_triage", CurrentStage: st.ID, DecisionOwner: "main", Input: &WorkflowInput{Prompt: "p"}, Stages: []WorkflowStage{st}}
	putFlow(t, s, f)
	s.tasks["one"] = TaskView{Request: f.buildTask(st, defaults.DefaultAgentsConfig(), defaults.Project{}), State: protocol.StateWaitingInput, Event: protocol.TaskEvent{DispatchID: "one", Event: "needs_input"}}
	// 终态到达先写回阶段台账，再解除关闭与重派保护。
	s.mu.Lock()
	s.recordLocked("remote", protocol.TaskDispatch{DispatchID: "one", WorkflowID: "wf", StageID: "review", ProjectID: "demo", Mode: "background"}, protocol.TaskEvent{DispatchID: "one", Event: "cancelled", Summary: "done cancel"})
	s.mu.Unlock()
	s.mu.Lock()
	updated := s.workflows["wf"]
	s.mu.Unlock()
	if updated.Stages[0].TerminalEvent != "cancelled" || updated.Stages[0].AwaitingTerminal || updated.Stages[0].TerminalAt.IsZero() {
		t.Fatalf("terminal event not persisted on stage: %+v", updated.Stages[0])
	}
	// 模拟任务被裁剪后仍允许关闭。
	delete(s.tasks, "one")
	if _, err := s.CloseWorkflow(context.Background(), WorkflowRequest{WorkflowID: "wf", Note: "done after trim"}); err != nil {
		t.Fatalf("expected close after terminal confirmation & trim: %v", err)
	}
}

func TestIdempotentDispatchResumeNormalizeAndUnknownHost(t *testing.T) {
	s := routeControl(t)
	// 显式指定的目标主机必须已登记，避免把写操作派到拼错的主机。
	conflict := protocol.TaskDispatch{ProjectID: "demo", TargetHost: "another", Role: "analyst", Payload: protocol.DispatchPayload{Prompt: "test"}}
	if _, err := s.Dispatch(context.Background(), conflict); err == nil || !strings.Contains(err.Error(), "未知主机") {
		t.Fatalf("expected unknown host error, got %v", err)
	}

	// 已存在 dispatch_id 幂等复用原 task_id，改 prompt 冲突。
	orig := protocol.TaskDispatch{DispatchID: "dsp-idem-1", TaskID: "tsk-orig-1", ProjectID: "demo", TargetHost: "remote", Mode: "background", Selection: protocol.Selection{Harness: "dsh"}, Payload: protocol.DispatchPayload{Prompt: "same prompt"}}
	s.tasks["dsp-idem-1"] = TaskView{Request: orig, State: protocol.StateRunning, Event: protocol.TaskEvent{DispatchID: "dsp-idem-1", Event: "started"}}
	retry := protocol.TaskDispatch{DispatchID: "dsp-idem-1", ProjectID: "demo", Mode: "background", Selection: protocol.Selection{Harness: "dsh"}, Payload: protocol.DispatchPayload{Prompt: "same prompt"}}
	raw, err := s.Dispatch(context.Background(), retry)
	if err != nil || !strings.Contains(string(raw), "tsk-orig-1") {
		t.Fatalf("expected idempotent response reusing tsk-orig-1, got %s err=%v", raw, err)
	}
	bad := retry
	bad.Payload.Prompt = "different prompt"
	if _, err := s.Dispatch(context.Background(), bad); err == nil {
		t.Fatal("expected conflict for changed prompt on same dispatch_id")
	}

	// 续接按规范化集合比较 write paths 与 references。
	q := protocol.TaskDispatch{DispatchID: "r6-prev", Role: "analyst", ProjectID: "demo", References: []string{"other"}, VCSAndScope: protocol.VCSAndScope{AllowedWritePaths: []string{"src/**", "docs/**"}}}
	if err := s.resolveExecution(&q); err != nil {
		t.Fatal(err)
	}
	s.tasks["r6-prev"] = TaskView{Request: q, State: protocol.StateCompleted, Event: protocol.TaskEvent{Event: "completed", SessionID: "s-r6"}}
	resume := protocol.TaskDispatch{DispatchID: "r6-next", ProjectID: "demo", SessionMode: "resume", SessionID: "s-r6", References: []string{"other"}, VCSAndScope: protocol.VCSAndScope{AllowedWritePaths: []string{"docs/**", "src/**"}}}
	if err := s.resolveExecution(&resume); err != nil {
		t.Fatalf("reordered sets must pass resume: %v", err)
	}
	resume.References = []string{"other", "third"}
	if s.resolveExecution(&resume) == nil {
		t.Fatal("resume must keep the same reference set")
	}
}

func TestCorruptWorkflowUnknownRoleAndProjectResolution(t *testing.T) {
	// 单条损坏流程隔离，不阻断 Control 启动，且阻止同名重建并暂停孤儿 tmp 清理。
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
	if _, err := s.PlanWorkflow(context.Background(), WorkflowPlanRequest{WorkflowID: "bad-wf", ProjectID: "demo", Title: "x", Prompt: "y", Template: "l1-quick"}); err == nil {
		t.Fatal("must reject recreating corrupted workflow ID")
	}

	// 未定义岗位且没有显式入口/选模参数时拒绝派单，不静默兜底。
	q := protocol.TaskDispatch{Role: "ghost", ProjectID: "demo", TargetHost: "remote"}
	if err := s.resolveExecution(&q); err == nil {
		t.Fatal("unknown role must be rejected")
	}

	// 最具体已登记项目匹配。
	s.hosts["remote"] = HostView{State: protocol.HostOnline, HostHello: protocol.HostHello{HostID: "remote"}}
	s.projects["parent"] = defaults.Project{ID: "parent", RelPath: "mono", PrimaryHost: "remote"}
	s.projects["child"] = defaults.Project{ID: "child", RelPath: "mono/apps/sub", PrimaryHost: "remote"}
	s.mu.Lock()
	resolved, err := s.resolveDirectoryLocked("demo", "", "remote", "mono/apps/sub/pkg")
	s.mu.Unlock()
	if err != nil || resolved.ID != "child" {
		t.Fatalf("expected most-specific project child, got %+v err=%v", resolved, err)
	}

	// 移除磁盘覆盖后若为 discovered 则保留发现态。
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

func TestConfigAPIPreviewSave409422AndNoProgress(t *testing.T) {
	s := routeControl(t)
	getResp := apiStatus(t, s, "GET", "/local/config/agents", nil)
	if getResp.Code != 200 {
		t.Fatalf("GET config failed: %d %s", getResp.Code, getResp.Body.String())
	}
	var loaded struct {
		Revision string                `json:"revision"`
		Exists   bool                  `json:"exists"`
		Data     defaults.AgentsConfig `json:"data"`
	}
	_ = json.Unmarshal(getResp.Body.Bytes(), &loaded)
	if loaded.Revision == "" || loaded.Exists || loaded.Data.Presets["balanced-mix"].Label == "" {
		t.Fatalf("unexpected config payload: %s", getResp.Body.String())
	}

	// 422 on invalid draft syntax.
	badResp := apiStatus(t, s, "POST", "/local/config/save", map[string]any{
		"kind": "agents", "base_revision": loaded.Revision, "raw_yaml": "roles: [invalid",
	})
	if badResp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d %s", badResp.Code, badResp.Body.String())
	}

	// 409 on stale base_revision.
	staleResp := apiStatus(t, s, "POST", "/local/config/save", map[string]any{
		"kind": "agents", "base_revision": "stale-rev", "raw_yaml": "roles: {}\n",
	})
	if staleResp.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d %s", staleResp.Code, staleResp.Body.String())
	}

	// 语义非法的 agents 草稿（岗位 preferred_host 非法）在保存阶段被拦截。
	if saved := apiStatus(t, s, "POST", "/local/config/save", map[string]any{"kind": "agents", "base_revision": "", "raw_yaml": "roles:\n  scribe:\n    preferred_host: \"Bad Host\"\n"}); saved.Code != http.StatusUnprocessableEntity {
		t.Fatalf("semantic error must be 422, got %d %s", saved.Code, saved.Body.String())
	}

	// Valid save (agents 与 workflows)。
	if saved := apiStatus(t, s, "POST", "/local/config/save", map[string]any{"kind": "workflows", "raw_yaml": "workflows:\n  demo-flow:\n    label: Demo\n    stages:\n      - {id: s1, label: S1, role: analyst}\n"}); saved.Code != 200 {
		t.Fatalf("save failed: %d %s", saved.Code, saved.Body.String())
	}
	agentsRaw := "roles:\n  scribe:\n    label: 文书\n    preferred_host: remote\n    allowed_write_paths: [\"docs/**\"]\n"
	if saved := apiStatus(t, s, "POST", "/local/config/save", map[string]any{"kind": "agents", "raw_yaml": agentsRaw}); saved.Code != 200 {
		t.Fatalf("agents save failed: %d %s", saved.Code, saved.Body.String())
	}
	after := apiStatus(t, s, "GET", "/local/config/agents", nil)
	if !strings.Contains(after.Body.String(), "文书") {
		t.Fatalf("saved agents.yaml not served: %s", after.Body.String())
	}
	// 流程模板里引用未定义岗位时保存被拒。
	if saved := apiStatus(t, s, "POST", "/local/config/save", map[string]any{"kind": "workflows", "raw_yaml": "workflows:\n  demo-flow:\n    label: Demo\n    stages:\n      - {id: s1, role: nobody}\n"}); saved.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown role in workflow must be rejected: %d %s", saved.Code, saved.Body.String())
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

func TestCatalogHidesRoleInstructionsAndRedactsMCPs(t *testing.T) {
	s := routeControl(t)
	put(t, filepath.Join(s.Home, "agents.yaml"), `
mcps:
  search:
    transport: streamable-http
    url: http://127.0.0.1:9/mcp
    headers: {Authorization: "Bearer secret-token"}
roles:
  scribe:
    label: 文书
    archetype: plan
    preferred_host: remote
    instructions: 保留我的角色说明
    enable_mcps: [search]
`)
	catResp := apiStatus(t, s, "GET", "/local/catalog", nil)
	body := catResp.Body.String()
	if catResp.Code != 200 || strings.Contains(body, "保留我的角色说明") {
		t.Fatalf("catalog leaked instructions: %d %s", catResp.Code, body)
	}
	var catalog struct {
		MCPs  map[string]protocol.MCPSpec    `json:"mcps"`
		Roles map[string]defaults.RoleConfig `json:"roles"`
	}
	if err := json.Unmarshal([]byte(body), &catalog); err != nil || catalog.MCPs["search"].Headers["Authorization"] != "<redacted>" || catalog.Roles["scribe"].PreferredHost != "remote" || catalog.Roles["scribe"].Instructions != "" || catalog.Roles["scribe"].EnableMCPs[0] != "search" {
		t.Fatalf("catalog must redact MCP secrets and expose role schema: %v %s", err, body)
	}
	for _, key := range []string{`"mcps"`, `"roles"`, `"presets"`, `"model_routing"`, `"harnesses"`, `"workflow_templates"`} {
		if !strings.Contains(body, key) {
			t.Fatalf("catalog missing %s: %s", key, body)
		}
	}
}

func TestACPResumeTightensReadOnlyModeToPlan(t *testing.T) {
	s := routeControl(t)
	s.hosts["remote"] = HostView{
		State: protocol.HostOnline,
		HostHello: protocol.HostHello{
			HostID: "remote",
			Harnesses: []protocol.HarnessCapability{
				{Name: "zcode-cli", Driver: "acp", Surface: "cli", Runtime: "acp", Resume: true, Available: true},
			},
		},
	}
	prevExec := &protocol.Execution{Harness: "zcode-cli", Runtime: "acp", ModelID: "m1", Mode: "guarded"}
	s.tasks["prev-write"] = TaskView{
		State:     protocol.StateCompleted,
		StartedAt: time.Now().Add(-time.Minute),
		Request: protocol.TaskDispatch{
			DispatchID: "prev-write", ProjectID: "demo", TargetHost: "remote", Mode: "background",
			Selection: protocol.Selection{Harness: "zcode-cli"}, SessionMode: "new", Execution: prevExec,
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
	// 原入口不再声明支持续接时拒绝续接。
	s.hosts["remote"] = HostView{State: protocol.HostOnline, HostHello: protocol.HostHello{HostID: "remote", Harnesses: []protocol.HarnessCapability{{Name: "zcode-cli", Driver: "acp", Surface: "cli", Runtime: "acp", Resume: false, Available: true}}}}
	stale := q
	stale.DispatchID = "resume-stale"
	if s.resolveExecution(&stale) == nil {
		t.Fatal("entry without resume support must reject resume")
	}
}

func TestDSHACPResumeUsesReadOnlyPresetWithoutMode(t *testing.T) {
	s := routeControl(t)
	s.hosts["remote"] = HostView{State: protocol.HostOnline, HostHello: protocol.HostHello{
		HostID:    "remote",
		Harnesses: []protocol.HarnessCapability{{Name: "dsh", Driver: "acp", Surface: "cli", Runtime: "dsh", Resume: true, Available: true}},
	}}
	s.tasks["prev-write"] = TaskView{
		State: protocol.StateCompleted, StartedAt: time.Now().Add(-time.Minute),
		Request: protocol.TaskDispatch{DispatchID: "prev-write", ProjectID: "demo", TargetHost: "remote", Mode: "background", Selection: protocol.Selection{Harness: "dsh"}, SessionMode: "new", Execution: &protocol.Execution{Harness: "dsh", Runtime: "dsh", Transport: "acp", Mode: ""}},
		Event:   protocol.TaskEvent{DispatchID: "prev-write", Event: "completed", SessionID: "sid-dsh"},
	}
	q := protocol.TaskDispatch{DispatchID: "resume-dsh-ro", ProjectID: "demo", TargetHost: "remote", Mode: "background", Selection: protocol.Selection{Harness: "dsh"}, SessionMode: "resume", SessionID: "sid-dsh", VCSAndScope: protocol.VCSAndScope{ReadOnly: true}}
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
			t.Fatal("service control did not take over health endpoint")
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

func TestACPTransportRemainsSeparateFromRuntimeFamilyInExecutionPlan(t *testing.T) {
	s := routeControl(t)
	put(t, filepath.Join(s.Home, "agents.yaml"), `
model_routing:
  glm: {cli: dsh, desktop: zcode-desktop}
presets:
  acp-only:
    label: ACP Only
    default: {model_family: glm, model: glm-5}
roles:
  acp-dsh: {archetype: review, read_only: true}
`)
	q := protocol.TaskDispatch{Role: "acp-dsh", ProjectID: "demo", Selection: protocol.Selection{Preset: "acp-only"}}
	if err := s.resolveExecution(&q); err != nil {
		t.Fatal(err)
	}
	if q.Harness != "dsh" || q.Execution == nil || q.Execution.Runtime != "dsh" || q.Execution.Transport != "acp" || q.Execution.Mode != "" || q.Execution.ModelID != "glm-5" {
		t.Fatalf("unexpected DSH ACP execution identity: harness=%q execution=%+v", q.Harness, q.Execution)
	}
}

func TestDirectWalkthroughAutoSelectsDesktopAndClearsBaseline(t *testing.T) {
	s, _, _ := setupPeerControl(t, standardHarnesses(), nil)
	// 主工作机 remote 没有桌面能力；先挂一台 macos (walkthrough) 和 control-local (desktop)。
	desktopHarnesses := []protocol.HarnessCapability{
		{
			Name: "chatgpt-desktop", Driver: "cua-desktop", Surface: "desktop", Available: true,
			Models: []protocol.ModelCapability{{ID: "gpt-6.3-astra", Label: "GPT-6.3 Astra", Provider: "gpt", ReasoningLevels: []string{"low", "medium", "high"}, IsDefault: true}},
		},
	}
	scriptedPeer(t, s, "macos", func(m protocol.Envelope) (any, string, bool) {
		if m.Type == "task.dispatch" {
			var q protocol.TaskDispatch
			_ = json.Unmarshal(m.Payload, &q)
			return map[string]any{"dispatch_id": q.DispatchID, "event": "accepted", "facts": protocol.RunFacts{Mode: "desktop"}}, "", false
		}
		return map[string]any{"ok": true}, "", false
	})
	s.mu.Lock()
	// 去掉 remote 的桌面能力，模拟 worker 无桌面。
	rem := s.hosts["remote"]
	rem.Harnesses = []protocol.HarnessCapability{{Name: "zcode-cli", Driver: "acp", Surface: "cli", Available: true}}
	s.hosts["remote"] = rem
	mac := s.hosts["macos"]
	mac.SyncBundle = "walkthrough"
	mac.DesktopCapable = true
	mac.Harnesses = desktopHarnesses
	s.hosts["macos"] = mac
	s.bundles["walkthrough"] = Bundle{Hash: "h1", Data: []byte("ok")}
	s.hosts["control-local"] = HostView{
		State: protocol.HostOnline,
		HostHello: protocol.HostHello{
			HostID: "control-local", DesktopCapable: true, Harnesses: desktopHarnesses,
		},
	}
	s.mu.Unlock()

	q := protocol.TaskDispatch{
		DispatchID: "dsp-wt-mac", TaskID: "tsk-wt-1", ProjectID: "demo", Mode: "desktop",
		Role: "walkthrough_verifier", SessionMode: "new_clean",
		VCSAndScope: protocol.VCSAndScope{ReadOnly: true, BaselineCommit: "deadbeef"},
		Payload:     protocol.DispatchPayload{Prompt: "walkthrough", CompletionMode: "hook"},
	}
	if _, err := s.Dispatch(context.Background(), q); err != nil {
		t.Fatalf("walkthrough dispatch should auto-select macos: %v", err)
	}
	s.mu.Lock()
	gotMac := s.tasks["dsp-wt-mac"].Request
	s.mu.Unlock()
	if gotMac.TargetHost != "macos" || gotMac.VCSAndScope.BaselineCommit != "" {
		t.Fatalf("expected macos and cleared baseline_commit, got host=%q base=%q", gotMac.TargetHost, gotMac.VCSAndScope.BaselineCommit)
	}

	// macos 离线时自动回落到 control-local（通过 resolveExecution 直接校验选机结果与清空 baseline）。
	s.mu.Lock()
	mac = s.hosts["macos"]
	mac.State = protocol.HostOffline
	s.hosts["macos"] = mac
	s.mu.Unlock()
	q2 := q
	q2.DispatchID = "dsp-wt-local"
	if err := s.resolveExecution(&q2); err != nil {
		t.Fatalf("walkthrough resolveExecution should fall back to control-local when macos offline: %v", err)
	}
	if q2.TargetHost != "control-local" || q2.VCSAndScope.BaselineCommit != "" {
		t.Fatalf("expected fallback to control-local with cleared baseline, got host=%q base=%q", q2.TargetHost, q2.VCSAndScope.BaselineCommit)
	}
}

func TestRejectReviewPreservesCandidateWhileExecuteClears(t *testing.T) {
	s, _, _ := setupPeerControl(t, standardHarnesses(), nil)
	cand := &protocol.Candidate{ProjectID: "demo", TaskID: "wf-cand", TreeHash: "tree-abc", BaselineCommit: "base-1"}
	f := Workflow{
		WorkflowID: "wf-cand", ProjectID: "demo", Status: "waiting_user", CurrentStage: "accept",
		Candidate: cand, DecisionOwner: "main", Input: &WorkflowInput{Prompt: "build"},
		Stages: []WorkflowStage{
			{ID: "execute", Label: "实施", Role: "implementer", Surface: "cli", HostID: "remote", Harness: "zcode-cli", FreezeTree: true, Status: "done"},
			{ID: "review", Label: "审查", Role: "reviewer", Surface: "cli", HostID: "remote", Harness: "codebuddy", ReadOnly: true, Independent: true, Status: "done"},
			{ID: "accept", Label: "验收", HumanGate: "accept", Status: "waiting_user"},
		},
	}
	putFlow(t, s, f)
	got, err := s.ApproveWorkflow(context.Background(), WorkflowRequest{WorkflowID: "wf-cand", StageID: "accept", Decision: "reject", RetryFrom: "review", Note: "重审"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Candidate == nil || got.Candidate.TreeHash != "tree-abc" {
		t.Fatalf("reject retry_from=review must preserve candidate tree, got %+v", got.Candidate)
	}

	// 退回 execute 必须清空候选树。
	s.mu.Lock()
	f2 := s.workflows["wf-cand"]
	f2.Status = "waiting_user"
	f2.CurrentStage = "accept"
	f2.Stages = slices.Clone(f2.Stages)
	f2.Stages[2].Status = "waiting_user"
	s.workflows["wf-cand"] = f2
	s.mu.Unlock()
	got2, err := s.ApproveWorkflow(context.Background(), WorkflowRequest{WorkflowID: "wf-cand", StageID: "accept", Decision: "reject", RetryFrom: "execute", Note: "重做"})
	if err != nil {
		t.Fatal(err)
	}
	if got2.Candidate != nil {
		t.Fatalf("reject retry_from=execute must clear candidate tree, got %+v", got2.Candidate)
	}
}

func TestRejectConcurrentWritableDispatchesAndSkipDesktopNoProgress(t *testing.T) {
	s, _, _ := setupPeerControl(t, standardHarnesses(), nil)
	s.Config.NoProgressMin = 5
	s.mu.Lock()
	s.tasks["dsp-w1"] = TaskView{
		State: protocol.StateRunning,
		Request: protocol.TaskDispatch{
			DispatchID: "dsp-w1", ProjectID: "demo", TargetHost: "remote", Mode: "background",
			VCSAndScope: protocol.VCSAndScope{ReadOnly: false},
		},
		Event: protocol.TaskEvent{DispatchID: "dsp-w1", Event: "started"},
	}
	// 桌面任务即使长期无 LastProgressAt 也不应触发 no_progress 提醒。
	old := time.Now().Add(-20 * time.Minute)
	s.tasks["dsp-desk"] = TaskView{
		State: protocol.StateRunning, StartedAt: old,
		Request: protocol.TaskDispatch{DispatchID: "dsp-desk", ProjectID: "demo", TargetHost: "remote", Mode: "desktop", OwnerSessionID: "main"},
	}
	beforeEv := len(s.taskEvents)
	s.mu.Unlock()

	s.checkNoProgress(time.Now())
	if len(s.taskEvents) != beforeEv {
		t.Fatalf("desktop hook task must not emit no_progress, got %+v", s.taskEvents[beforeEv:])
	}

	// 同项目第二个可写后台任务被拦截。
	_, err := s.Dispatch(context.Background(), protocol.TaskDispatch{
		DispatchID: "dsp-w2", TaskID: "tsk-2", ProjectID: "demo", TargetHost: "remote",
		Mode: "background", Harness: "zcode-cli",
		VCSAndScope: protocol.VCSAndScope{ReadOnly: false},
		Payload:     protocol.DispatchPayload{Prompt: "write again", CompletionMode: "process_exit"},
	})
	if err == nil || !strings.Contains(err.Error(), "dsp-w1") {
		t.Fatalf("expected concurrent writable dispatch rejected with conflicting id, got %v", err)
	}

	// 只读后台任务仍允许并发。
	_, err = s.Dispatch(context.Background(), protocol.TaskDispatch{
		DispatchID: "dsp-r1", TaskID: "tsk-3", ProjectID: "demo", TargetHost: "remote",
		Mode: "background", Harness: "zcode-cli",
		VCSAndScope: protocol.VCSAndScope{ReadOnly: true},
		Payload:     protocol.DispatchPayload{Prompt: "read ok", CompletionMode: "process_exit"},
	})
	if err != nil {
		t.Fatalf("read-only dispatch must remain allowed concurrently, got %v", err)
	}
}
