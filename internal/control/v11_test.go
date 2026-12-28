package control

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
	"github.com/coder/websocket"
)

func testControl(t *testing.T) *Control {
	t.Helper()
	home := t.TempDir()
	s, e := New(filepath.Join(home, "daemon"), defaults.ControlConfig{ProjectsRoot: filepath.Join(home, "anchors"), AuthToken: "fixture", DefaultPrimaryHost: "remote", DefaultMCPBackend: "serena", LocalAPI: "127.0.0.1:7701"}, "dev")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		_ = filepath.WalkDir(home, func(p string, d os.DirEntry, e error) error {
			if e == nil && d.IsDir() {
				_ = os.Chmod(p, 0700)
			}
			return nil
		})
	})
	return s
}
func put(t *testing.T, path, text string) {
	t.Helper()
	if e := worker.AtomicWrite(path, []byte(text), 0600); e != nil {
		t.Fatal(e)
	}
}
func apiTest(t *testing.T, s *Control, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.RemoteAddr = "127.0.0.1:12345"
	w := httptest.NewRecorder()
	s.LocalHandler().ServeHTTP(w, r)
	return w
}
func TestAnchorSharedMetadataAndPreservation(t *testing.T) {
	s := testControl(t)
	p := defaults.Project{ID: "demo", RelPath: "org/demo", PrimaryHost: "remote", MCPBackend: "serena"}
	s.projects[p.ID] = p
	meta := &ProjectMeta{HasOpenSpec: true, AgentsMD: "远端规则", Skills: []protocol.SkillMeta{{Name: "openspec-explore", Description: "调查"}}}
	if e := s.Anchor(p, meta); e != nil {
		t.Fatal(e)
	}
	dir, _ := s.anchorDir(p)
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0555 {
		t.Fatal(info.Mode())
	}
	for _, name := range []string{"AGENTS.md", ".codex/config.toml", ".mcp.json", "AGENTS.local.md", ".agents/plugins/dist-agent-remote/mcp_config.json"} {
		b, e := os.ReadFile(filepath.Join(dir, name))
		if e != nil || bytes.Contains(b, []byte("fixture")) || bytes.Contains(b, []byte("DIST_AGENT_TOKEN")) {
			t.Fatal(name, e)
		}
		info, _ := os.Stat(filepath.Join(dir, name))
		if info.Mode().Perm() != 0444 {
			t.Fatal(name, info.Mode())
		}
	}
	_ = os.Chmod(dir, 0700)
	b, _ := os.ReadFile(filepath.Join(dir, "AGENTS.local.md"))
	put(t, filepath.Join(dir, "AGENTS.local.md"), string(b)+"USER_TAIL\n")
	put(t, filepath.Join(dir, ".agents/skills/my-skill/SKILL.md"), "custom")
	put(t, filepath.Join(dir, ".mcp.json"), `{"mcpServers":{"user-server":{"url":"http://user.invalid"}}}`)
	put(t, filepath.Join(dir, ".agents/skills/openspec-old/SKILL.md"), "old mirror")
	if e := s.Anchor(p, &ProjectMeta{}); e != nil {
		t.Fatal(e)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "AGENTS.local.md"))
	if !strings.Contains(string(b), "USER_TAIL") || strings.Contains(string(b), "远端规则") {
		t.Fatal(string(b))
	}
	generic, _ := os.ReadFile(filepath.Join(dir, ".mcp.json"))
	if !bytes.Contains(generic, []byte("user-server")) {
		t.Fatal("user MCP lost")
	}
	if _, e := os.Stat(filepath.Join(dir, ".agents/skills/my-skill/SKILL.md")); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(dir, ".agents/skills/openspec-old")); !os.IsNotExist(e) {
		t.Fatal("old mirror retained")
	}
}
func TestAnchorRejectsForeignPathsAndRules(t *testing.T) {
	s := testControl(t)
	p := defaults.Project{ID: "demo", RelPath: "demo", PrimaryHost: "remote"}
	dir, _ := s.anchorDir(p)
	put(t, filepath.Join(dir, "AGENTS.md"), "user rules")
	if e := s.Anchor(p, nil); e == nil {
		t.Fatal("foreign AGENTS overwritten")
	}
	_ = os.Remove(filepath.Join(dir, "AGENTS.md"))
	outside := t.TempDir()
	_ = os.Symlink(outside, filepath.Join(dir, ".codex"))
	if e := s.Anchor(p, nil); e == nil {
		t.Fatal("followed config symlink")
	}
}
func TestWorkflowPersistenceEscalationAndTmpOwnership(t *testing.T) {
	s := testControl(t)
	p := defaults.Project{ID: "demo", RelPath: "demo", PrimaryHost: "remote"}
	s.projects[p.ID] = p
	if e := s.Anchor(p, nil); e != nil {
		t.Fatal(e)
	}
	dir, _ := s.anchorDir(p)
	plan := func(id, tpl string) Workflow {
		f, e := s.PlanWorkflow(context.Background(), WorkflowPlanRequest{WorkflowID: id, ProjectID: "demo", SessionID: "sess", Title: "work", Prompt: "do work", Template: tpl})
		if e != nil {
			t.Fatal(e)
		}
		return f
	}
	if f := plan("wf-a", "l1-quick"); f.Status != "plan_draft" || len(f.Stages) == 0 || f.SessionIDs[0] != "sess" {
		t.Fatal(f)
	}
	plan("wf-b", "l1-quick")
	put(t, filepath.Join(dir, "tmp/wf-a/file"), "a")
	put(t, filepath.Join(dir, "tmp/wf-b/file"), "b")
	put(t, filepath.Join(dir, "tmp/loose"), "c")
	// 启动后的流程持有 tmp/<workflow_id>/ 所有权；仍是草案的流程不持有任何临时目录。
	if _, e := s.StartWorkflow(context.Background(), WorkflowRequest{WorkflowID: "wf-a"}); e != nil {
		t.Fatal(e)
	}
	if n, e := s.CleanAnchorTmp(s.Home, p.RelPath, "wf-a", false); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if n, e := s.CleanAnchorTmp(s.Home, p.RelPath, "wf-b", false); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	if _, e := os.Stat(filepath.Join(dir, "tmp/wf-a/file")); e != nil {
		t.Fatal("running workflow lost its tmp dir", e)
	}
	if _, e := os.Stat(filepath.Join(dir, "tmp/wf-b")); !os.IsNotExist(e) {
		t.Fatal("draft tmp retained")
	}
	s2, e := New(s.Home, s.Config, "dev")
	if e != nil || len(s2.workflows) != 2 || s2.workflows["wf-a"].Status != "running" {
		t.Fatal(e, len(s2.workflows))
	}
	// 升级：原流程标记 escalated 并保留会话参与记录，新流程继承标题、提示词与升级历史。
	f, e := s.PlanWorkflow(context.Background(), WorkflowPlanRequest{ProjectID: "demo", Title: "bigger", Prompt: "more work", Template: "l2-standard", EscalateFrom: "wf-a", Reason: "larger"})
	if e != nil || f.EscalatedFrom != "wf-a" || f.Title != "bigger" || len(f.Escalations) != 1 || f.Escalations[0].Reason != "larger" || f.PriorSummary == "" || !slices.Contains(f.SessionIDs, "sess") {
		t.Fatal(f, e)
	}
	if old := s.workflows["wf-a"]; old.Status != "escalated" || old.EscalatedTo != f.WorkflowID {
		t.Fatal(old.Status, old.EscalatedTo)
	}
	if _, e := s.PlanWorkflow(context.Background(), WorkflowPlanRequest{ProjectID: "demo", Title: "again", Prompt: "x", Template: "l2-standard", EscalateFrom: "wf-a"}); e == nil {
		t.Fatal("escalated workflow escalated twice")
	}
	if n, e := s.CleanAnchorTmp(s.Home, p.RelPath, "wf-a", false); e != nil || n != 2 {
		t.Fatal(n, e)
	}
	if _, e := os.Stat(filepath.Join(dir, "tmp/wf-a")); !os.IsNotExist(e) {
		t.Fatal("escalated tmp retained")
	}
	for _, id := range []string{"wf-b", f.WorkflowID} {
		if _, e := s.CloseWorkflow(context.Background(), WorkflowRequest{WorkflowID: id}); e != nil {
			t.Fatal(e)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "tmp"))
	if len(entries) != 0 {
		t.Fatal(entries)
	}
}
func TestTmpPatrolAndUnknownTaskProtection(t *testing.T) {
	s := testControl(t)
	p := defaults.Project{ID: "demo", RelPath: "demo", PrimaryHost: "remote"}
	s.projects[p.ID] = p
	_ = s.Anchor(p, nil)
	dir, _ := s.anchorDir(p)
	put(t, filepath.Join(dir, "tmp/orphan"), "old")
	old := time.Now().Add(-25 * time.Hour)
	_ = os.Chtimes(filepath.Join(dir, "tmp/orphan"), old, old)
	s.tasks["task"] = TaskView{Request: protocol.TaskDispatch{ProjectID: "demo"}, State: protocol.StateUnknown}
	if e := s.cleanOrphanTmp(time.Now()); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(dir, "tmp/orphan")); e != nil {
		t.Fatal("active unknown task deleted", e)
	}
	delete(s.tasks, "task")
	if e := s.cleanOrphanTmp(time.Now()); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(dir, "tmp/orphan")); !os.IsNotExist(e) {
		t.Fatal("orphan retained")
	}
}
func TestScopeWarningAndDispatchRollback(t *testing.T) {
	s := testControl(t)
	s.hosts["remote"] = HostView{State: protocol.HostOnline}
	for _, tc := range []struct {
		ro    bool
		paths []string
		want  int
	}{{false, nil, 0}, {false, []string{"src/**"}, 1}, {true, []string{"**"}, 2}} {
		q := protocol.TaskDispatch{DispatchID: "d", ProjectID: "demo", VCSAndScope: protocol.VCSAndScope{ReadOnly: tc.ro, AllowedWritePaths: tc.paths}}
		delete(s.tasks, "d")
		s.recordLocked("remote", q, protocol.TaskEvent{DispatchID: "d", Event: "completed", ChangedFiles: []string{"src/a.go", "README.md"}})
		if len(s.tasks["d"].OutOfScopeFiles) != tc.want {
			t.Fatal(s.tasks["d"])
		}
	}
	_, e := s.Dispatch(context.Background(), protocol.TaskDispatch{DispatchID: "ghost", ProjectID: "demo"})
	if e == nil {
		t.Fatal("offline accepted")
	}
	if _, ok := s.tasks["ghost"]; ok {
		t.Fatal("configure failure left ghost")
	}
	cfg := defaults.WorkerConfig{HostID: "control-local", ProjectsRoot: t.TempDir()}
	s.Local, e = worker.New(filepath.Join(s.Home, "worker"), cfg, "dev", false)
	if e != nil {
		t.Fatal(e)
	}
	_ = os.MkdirAll(filepath.Join(cfg.ProjectsRoot, "demo"), 0700)
	_, e = s.Dispatch(context.Background(), protocol.TaskDispatch{DispatchID: "rejected", ProjectID: "demo", TargetHost: "control-local", Selection: protocol.Selection{Harness: "missing"}})
	if e == nil {
		t.Fatal("missing agent accepted")
	}
	if _, ok := s.tasks["rejected"]; ok {
		t.Fatal("business rejection left ghost")
	}
}
func TestSettingsAndStateContract(t *testing.T) {
	s := testControl(t)
	put(t, s.ConfigPath, "# preserved\nauth_token: fixture\nprojects_root: /original\nextra: keep\n")
	w := apiTest(t, s, "POST", "/local/settings", map[string]any{"sync_cron": "0 9,21 * * *", "default_primary_host": "node", "default_mcp_backend": "none"})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	before, _ := os.ReadFile(s.ConfigPath)
	w = apiTest(t, s, "POST", "/local/settings", map[string]any{"sync_cron": "@daily"})
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
	after, _ := os.ReadFile(s.ConfigPath)
	if !bytes.Equal(before, after) || !bytes.Contains(after, []byte("extra: keep")) {
		t.Fatal("settings modified on failure")
	}
	w = apiTest(t, s, "POST", "/local/settings", map[string]any{"sync_cron": ""})
	if w.Code != 200 || !s.nextSync.IsZero() {
		t.Fatal(w.Body.String())
	}
	w = apiTest(t, s, "GET", "/local/state", nil)
	var state map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &state)
	for _, key := range []string{"version", "hosts", "tasks", "candidates", "projects", "workflows", "release", "sync", "settings", "assets", "control_binary_hash"} {
		if _, ok := state[key]; !ok {
			t.Fatal("missing", key)
		}
	}
	if strings.Contains(w.Body.String(), "auth_token") {
		t.Fatal("secret in state")
	}
}
func TestCodeMCPProxyHeadersMethodsAndSSE(t *testing.T) {
	s := testControl(t)
	s.projects["demo"] = defaults.Project{ID: "demo", PrimaryHost: "remote", MCPBackend: "serena"}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("Origin") != "" || r.URL.RawQuery != "x=one%20two" || r.URL.Path != "/mcp/code/demo" {
			t.Errorf("bad forwarded request %s", r.URL)
		}
		w.Header().Set("Mcp-Session-Id", "session")
		w.Header().Set("MCP-Protocol-Version", "2025-11-25")
		if r.Method == "GET" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, ": first\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		b, _ := io.ReadAll(r.Body)
		w.WriteHeader(201)
		_, _ = w.Write(b)
	}))
	defer upstream.Close()
	s.hosts["remote"] = HostView{State: protocol.HostOnline, HostHello: protocol.HostHello{MCPBaseURL: upstream.URL}}
	server := httptest.NewServer(s.LocalHandler())
	defer server.Close()
	for _, method := range []string{"POST", "DELETE"} {
		req, _ := http.NewRequest(method, server.URL+"/local/mcp/code/demo?x=one%20two", strings.NewReader("payload"))
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 201 || string(b) != "payload" || res.Header.Get("Mcp-Session-Id") != "session" {
			t.Fatal(res.StatusCode, string(b))
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/local/mcp/code/demo?x=one%20two", nil)
	req.Header.Set("Accept", "text/event-stream")
	res, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	line, e := bufio.NewReader(res.Body).ReadString('\n')
	if e != nil || line != ": first\n" {
		t.Fatal(line, e)
	}
	cancel()
	res.Body.Close()
	req = httptest.NewRequest("POST", "http://localhost/local/mcp/code/demo", nil)
	req.RemoteAddr = "127.0.0.1:1"
	req.Header.Set("Origin", "https://evil.invalid")
	w := httptest.NewRecorder()
	s.LocalHandler().ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestWorkspaceHTTPAttachRefreshBrowseAndWorkflowArchive(t *testing.T) {
	s := testControl(t)
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "org/demo/openspec"), 0700)
	put(t, filepath.Join(root, "org/demo/AGENTS.md"), "remote")
	cw, lw, ww := freeAddr(t), freeAddr(t), freeAddr(t)
	s.Config.ControlListen = cw
	s.Config.LocalAPI = lw
	remote, e := worker.New(t.TempDir(), defaults.WorkerConfig{HostID: "remote", ProjectsRoot: root, ControlWSURL: "ws://" + cw + "/v1/ws", HTTPListen: ww, AuthToken: "fixture"}, "dev", false)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 2)
	go func() { done <- s.Run(ctx) }()
	go func() { done <- remote.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		for i := 0; i < 2; i++ {
			select {
			case e := <-done:
				if e != nil {
					t.Error(e)
				}
			case <-time.After(8 * time.Second):
				t.Error("shutdown timeout")
			}
		}
	})
	poll(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.hosts["remote"].State == protocol.HostOnline })
	w := apiTest(t, s, "POST", "/local/browse", map[string]any{"host_id": "remote", "rel_path": "org"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "has_openspec\":true") {
		t.Fatal(w.Body.String())
	}
	w = apiTest(t, s, "POST", "/local/workspace/attach", AttachRequest{HostID: "remote", RelPath: "org/demo", ProjectID: "demo", MCPBackend: "none"})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	var response struct {
		AnchorPath string      `json:"anchor_path"`
		Project    ProjectView `json:"project"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &response)
	if response.AnchorPath == "" || !response.Project.HasOpenSpec {
		t.Fatal(response)
	}
	w = apiTest(t, s, "POST", "/local/workspace/refresh", map[string]string{"project_id": "demo"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"refreshed":["demo"]`) {
		t.Fatal(w.Body.String())
	}
	w = apiTest(t, s, "POST", "/local/workspace/attach", AttachRequest{HostID: "remote", RelPath: "absent", ProjectID: "bad", MCPBackend: "none"})
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
	s.mu.Lock()
	_, exists := s.projects["bad"]
	s.mu.Unlock()
	if exists {
		t.Fatal("failed attach persisted")
	}
	for i := 0; i < 35; i++ {
		name := filepath.Join(s.Home, "workflows/archive", fmt.Sprintf("wf-%02d.json", i))
		put(t, name, "{}")
		past := time.Now().Add(-time.Duration(i) * time.Hour)
		_ = os.Chtimes(name, past, past)
	}
	old := filepath.Join(s.Home, "workflows/archive/expired.json")
	put(t, old, "{}")
	past := time.Now().Add(-8 * 24 * time.Hour)
	_ = os.Chtimes(old, past, past)
	if e = s.cleanupWorkflowArchive(time.Now()); e != nil {
		t.Fatal(e)
	}
	entries, _ := os.ReadDir(filepath.Dir(old))
	if len(entries) != 30 {
		t.Fatal(len(entries))
	}
	if _, e = os.Stat(old); !os.IsNotExist(e) {
		t.Fatal("old archive retained")
	}
}

func scriptedPeer(t *testing.T, s *Control, id string, handle func(protocol.Envelope) (any, string, bool), reported ...protocol.ProjectInfo) *websocket.Conn {
	t.Helper()
	server := httptest.NewServer(s.LANHandler())
	ctx, cancel := context.WithCancel(context.Background())
	conn, _, e := websocket.Dial(ctx, strings.Replace(server.URL, "http", "ws", 1)+"/v1/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer fixture"}}})
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(protocol.Message("host.hello", "", protocol.HostHello{ProtocolVersion: 1, HostID: id, OS: "linux", Arch: "amd64", DaemonVersion: "dev", BinaryHash: "fixture1", Projects: reported}))
	if e = conn.Write(ctx, websocket.MessageText, b); e != nil {
		t.Fatal(e)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, b, e := conn.Read(ctx)
			if e != nil {
				return
			}
			var m protocol.Envelope
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			data, message, drop := handle(m)
			if drop {
				continue
			}
			raw, _ := json.Marshal(data)
			reply, _ := json.Marshal(protocol.Message("command.result", m.ID, protocol.CommandResult{Data: raw, Error: message}))
			if conn.Write(ctx, websocket.MessageText, reply) != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		conn.CloseNow()
		server.Close()
		<-done
		s.mu.Lock()
		s.stopping = true
		s.mu.Unlock()
		s.backgroundWG.Wait()
	})
	poll(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.peers[id] != nil })
	return conn
}
func TestDispatchExplicitRejectionVersusUncertainTimeout(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		t.Run(fmt.Sprint(timeout), func(t *testing.T) {
			s := testControl(t)
			scriptedPeer(t, s, "remote", func(m protocol.Envelope) (any, string, bool) {
				if m.Type == "task.dispatch" {
					if timeout {
						return nil, "", true
					}
					return nil, "业务拒绝", false
				}
				return map[string]bool{"ok": true}, "", false
			})
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			_, e := s.Dispatch(ctx, protocol.TaskDispatch{DispatchID: "d-test", TaskID: "task-test", ProjectID: "demo", Selection: protocol.Selection{Harness: "fixture"}})
			if e == nil {
				t.Fatal("expected error")
			}
			s.mu.Lock()
			task, exists := s.tasks["d-test"]
			s.mu.Unlock()
			if exists != timeout || exists && task.State != protocol.StateUnknown {
				t.Fatal(exists, task)
			}
		})
	}
}
func TestUpgradeSelectionAndRelativeDownload(t *testing.T) {
	s := testControl(t)
	calls := make(chan protocol.Envelope, 4)
	scriptedPeer(t, s, "node-a", func(m protocol.Envelope) (any, string, bool) { calls <- m; return nil, "", false })
	scriptedPeer(t, s, "node-b", func(m protocol.Envelope) (any, string, bool) { calls <- m; return nil, "", false })
	put(t, filepath.Join(s.Home, "releases/linux-amd64"), "binary fixture")
	w := apiTest(t, s, "POST", "/local/upgrade", map[string]any{"host_id": "node-b", "host_ids": []string{"node-a", "node-a"}, "version": "dev"})
	if w.Code != 200 || strings.Contains(w.Body.String(), "node-b") {
		t.Fatal(w.Body.String())
	}
	select {
	case m := <-calls:
		var q worker.UpgradeRequest
		_ = json.Unmarshal(m.Payload, &q)
		if m.Type != "upgrade.trigger" || q.DownloadURL != "/v1/releases/linux-amd64" {
			t.Fatal(m)
		}
	case <-time.After(time.Second):
		t.Fatal("no upgrade")
	}
	if len(calls) != 0 {
		t.Fatal("duplicate or unwanted upgrade")
	}
}

func TestLegacyWorkerGetsAbsoluteDownloadURL(t *testing.T) {
	s := testControl(t)
	server := httptest.NewServer(s.LANHandler())
	ctx, cancel := context.WithCancel(context.Background())
	conn, _, e := websocket.Dial(ctx, strings.Replace(server.URL, "http", "ws", 1)+"/v1/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer fixture"}}})
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(protocol.Message("host.hello", "", protocol.HostHello{ProtocolVersion: 1, HostID: "legacy-node", OS: "linux", Arch: "amd64", DaemonVersion: "dev"}))
	if e = conn.Write(ctx, websocket.MessageText, b); e != nil {
		t.Fatal(e)
	}
	calls := make(chan protocol.Envelope, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, b, e := conn.Read(ctx)
			if e != nil {
				return
			}
			var m protocol.Envelope
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			calls <- m
			raw, _ := json.Marshal(map[string]bool{"ok": true})
			reply, _ := json.Marshal(protocol.Message("command.result", m.ID, protocol.CommandResult{Data: raw}))
			if conn.Write(ctx, websocket.MessageText, reply) != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		conn.CloseNow()
		server.Close()
		<-done
		s.mu.Lock()
		s.stopping = true
		s.mu.Unlock()
		s.backgroundWG.Wait()
	})
	poll(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.peers["legacy-node"] != nil })
	put(t, filepath.Join(s.Home, "releases/linux-amd64"), "binary fixture")
	w := apiTest(t, s, "POST", "/local/upgrade", map[string]any{"host_id": "legacy-node", "version": "dev"})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	select {
	case m := <-calls:
		var q worker.UpgradeRequest
		_ = json.Unmarshal(m.Payload, &q)
		if m.Type != "upgrade.trigger" || q.DownloadURL != server.URL+"/v1/releases/linux-amd64" {
			t.Fatalf("unexpected legacy upgrade url: %+v (want prefix %s)", q, server.URL)
		}
	case <-time.After(time.Second):
		t.Fatal("no legacy upgrade sent")
	}
}

func TestCronPushesOnlyChangedBundles(t *testing.T) {
	s := testControl(t)
	calls := make(chan worker.SyncRequest, 8)
	scriptedPeer(t, s, "remote", func(m protocol.Envelope) (any, string, bool) {
		if m.Type == "sync.trigger" {
			var q worker.SyncRequest
			_ = json.Unmarshal(m.Payload, &q)
			calls <- q
			s.mu.Lock()
			h := s.hosts["remote"]
			h.SyncHash = q.SyncHash
			s.hosts["remote"] = h
			s.mu.Unlock()
		}
		return nil, "", false
	})
	put(t, filepath.Join(s.Home, "global-sync/AGENTS.md"), "one")
	s.cron, _ = ParseCron("* * * * *")
	s.nextSync = time.Now().Add(-time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.runCron(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case q := <-calls:
		if !strings.HasPrefix(q.BundleURL, "/v1/sync/") {
			t.Fatal(q)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no cron sync")
	}
	if e := s.syncHost(ctx, "remote", false); e != nil {
		t.Fatal(e)
	}
	if len(calls) != 0 {
		t.Fatal("unchanged bundle sent")
	}
	put(t, filepath.Join(s.Home, "global-sync/AGENTS.md"), "two")
	s.mu.Lock()
	s.nextSync = time.Now().Add(-time.Minute)
	s.mu.Unlock()
	select {
	case <-calls:
	case <-time.After(3 * time.Second):
		t.Fatal("changed bundle not sent")
	}
	s.mu.Lock()
	last := s.lastSync
	s.mu.Unlock()
	if last.IsZero() {
		t.Fatal("missing sync timestamp")
	}
}

func TestAttachRemoteProjectIDLimits(t *testing.T) {
	s := testControl(t)
	for _, id := range []string{strings.Repeat("a", 26), "demo.project", "-demo", "_demo", ""} {
		_, err := s.Attach(context.Background(), AttachRequest{HostID: "remote", RelPath: "demo", ProjectID: id, MCPBackend: "serena"})
		if err == nil || !strings.Contains(err.Error(), "25") || !strings.Contains(err.Error(), "remote-") {
			t.Fatalf("project_id=%q: %v", id, err)
		}
	}
	if len(s.projects) != 0 {
		t.Fatal("非法项目写入了主控映射")
	}
	if _, err := os.Stat(filepath.Join(s.Home, "projects.yaml")); !os.IsNotExist(err) {
		t.Fatal("非法项目产生了 projects.yaml", err)
	}
	scriptedPeer(t, s, "remote", func(m protocol.Envelope) (any, string, bool) {
		if m.Type == "project.meta_pull" {
			return ProjectMeta{}, "", false
		}
		return nil, "", false
	})
	id := "A" + strings.Repeat("x", 22) + "_9"
	view, err := s.Attach(context.Background(), AttachRequest{HostID: "remote", RelPath: "demo", ProjectID: id, MCPBackend: "serena"})
	if err != nil || view.ID != id || view.AnchorPath == "" {
		t.Fatal(view, err)
	}
}

func TestReleaseStateCachesAndRefreshesFileFingerprint(t *testing.T) {
	s := testControl(t)
	name := "linux-amd64"
	path := filepath.Join(s.Home, "releases", name)
	payload := strings.Repeat("a", 1<<20)
	put(t, path, payload)
	platform := func() map[string]any { return s.releaseState()["platforms"].(map[string]any)[name].(map[string]any) }
	wantHash := strings.TrimPrefix(Hash([]byte(payload)), "sha256:")[:8]
	first := platform()
	if first["ready"] != true || first["binary_hash"] != wantHash || first["size_bytes"] != int64(len(payload)) {
		t.Fatal(first)
	}
	if again := platform(); !reflect.DeepEqual(again, first) {
		t.Fatal("重复查询指纹变化", again)
	}

	// 未修改文件元数据时，即使不再能读取内容，仍须直接命中已有缓存。
	t.Run("cache-hit-does-not-reopen", func(t *testing.T) {
		if err := os.Chmod(path, 0000); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(path, 0600)
		f, err := os.Open(path)
		if err == nil {
			f.Close()
			t.Skip("当前用户绕过文件权限，不能使用禁读探针")
		}
		if !os.IsPermission(err) {
			t.Fatal(err)
		}
		if again := platform(); !reflect.DeepEqual(again, first) {
			t.Fatal("轮询重新打开了未变化的发布包", again)
		}
	})

	// 内容等长但 mtime 改变时也须重算；mtime 不变而大小改变同样须刷新。
	stamp := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	payload = strings.Repeat("b", len(payload))
	put(t, path, payload)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	changed := platform()
	if changed["binary_hash"] == first["binary_hash"] || changed["binary_hash"] != strings.TrimPrefix(Hash([]byte(payload)), "sha256:")[:8] {
		t.Fatal(changed)
	}
	stamp = stamp.Add(time.Minute)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if touched := platform(); !reflect.DeepEqual(touched, changed) {
		t.Fatal(touched)
	}
	s.releaseMu.Lock()
	cachedStamp := s.releaseCache[name].modTime
	s.releaseMu.Unlock()
	if !cachedStamp.Equal(stamp) {
		t.Fatal("修改时间未更新", cachedStamp)
	}
	payload += "new-size"
	put(t, path, payload)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	changed = platform()
	if changed["size_bytes"] != int64(len(payload)) || changed["binary_hash"] != strings.TrimPrefix(Hash([]byte(payload)), "sha256:")[:8] {
		t.Fatal(changed)
	}

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if result := platform(); !reflect.DeepEqual(result, changed) {
				t.Error("并发缓存结果不一致", result)
			}
		}()
	}
	wg.Wait()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if missing := platform(); missing["ready"] != false || len(missing) != 1 {
		t.Fatal(missing)
	}
	s.releaseMu.Lock()
	_, cached := s.releaseCache[name]
	s.releaseMu.Unlock()
	if cached {
		t.Fatal("已删除文件仍留在发布缓存")
	}
	put(t, path, "replacement")
	if replaced := platform(); replaced["ready"] != true || replaced["binary_hash"] != strings.TrimPrefix(Hash([]byte("replacement")), "sha256:")[:8] {
		t.Fatal(replaced)
	}
}

func TestUpgradeAllExcludesControlLocalAndExplicitSelectionExplains(t *testing.T) {
	s := testControl(t)
	calls := make(chan string, 8)
	for _, id := range []string{"node-a", "node-b"} {
		scriptedPeer(t, s, id, func(m protocol.Envelope) (any, string, bool) {
			if m.Type == "upgrade.trigger" {
				calls <- id
			}
			return nil, "", false
		})
	}
	s.mu.Lock()
	s.hosts["control-local"] = HostView{State: protocol.HostOnline, HostHello: protocol.HostHello{HostID: "control-local", OS: "linux", Arch: "amd64"}}
	s.mu.Unlock()
	put(t, filepath.Join(s.Home, "releases/linux-amd64"), "fixture")
	w := apiTest(t, s, "POST", "/local/upgrade", map[string]any{})
	var result map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || !reflect.DeepEqual(result, map[string]string{"node-a": "accepted", "node-b": "accepted"}) {
		t.Fatal(w.Code, result)
	}
	if len(calls) != 2 {
		t.Fatal("远端升级调用数量错误", len(calls))
	}
	<-calls
	<-calls
	for _, q := range []map[string]any{{"host_id": "control-local"}, {"host_ids": []string{"control-local"}}, {"host_ids": []string{"node-a", "control-local"}}} {
		w = apiTest(t, s, "POST", "/local/upgrade", q)
		result = nil
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 || result["control-local"] != "control-local 随主控进程升级，不支持单独触发远程升级" {
			t.Fatal(w.Code, result)
		}
		if ids, ok := q["host_ids"].([]string); ok && len(ids) == 2 {
			if result["node-a"] != "accepted" {
				t.Fatal(result)
			}
		}
	}
	if len(calls) != 1 || <-calls != "node-a" {
		t.Fatal("显式主控选择不应触发远端调用")
	}
}

func TestAnchorUsesConfiguredLocalAPIAndCanonicalSharedHome(t *testing.T) {
	for _, localAPI := range []string{"127.0.0.1:17701", "http://127.0.0.1:17701/", ""} {
		t.Run(localAPI, func(t *testing.T) {
			s := testControl(t)
			realHome := s.Home
			if err := os.MkdirAll(realHome, 0700); err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(filepath.Dir(realHome), "home-alias")
			if err := os.Symlink(realHome, alias); err != nil {
				t.Skip(err)
			}
			s.Home, s.Config.LocalAPI = alias, localAPI
			p := defaults.Project{ID: "demo", RelPath: "org/demo", PrimaryHost: "remote", MCPBackend: "serena"}
			for i := 0; i < 2; i++ {
				if err := s.Anchor(p, nil); err != nil {
					t.Fatalf("第 %d 次 Anchor: %v", i+1, err)
				}
			}
			dir, err := s.anchorDir(p)
			if err != nil {
				t.Fatal(err)
			}
			endpoint := "http://127.0.0.1:17701/local/mcp/code/demo"
			if localAPI == "" {
				endpoint = "http://127.0.0.1:7701/local/mcp/code/demo"
			}
			for _, name := range []string{".mcp.json", ".codex/config.toml", ".agents/plugins/dist-agent-remote/mcp_config.json"} {
				b, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || !strings.Contains(string(b), endpoint) {
					t.Fatalf("%s endpoint: %s (%v)", name, b, err)
				}
			}
			actual, err := filepath.EvalSymlinks(filepath.Join(dir, "AGENTS.md"))
			if err != nil {
				t.Fatal(err)
			}
			want, err := filepath.EvalSymlinks(filepath.Join(realHome, "anchor-shared", "AGENTS.md"))
			if err != nil || actual != want {
				t.Fatal(actual, want, err)
			}
		})
	}
}

func TestWorkspaceRefreshReportsSortedPartialFailures(t *testing.T) {
	s := testControl(t)
	s.projects["z-failed"] = defaults.Project{ID: "z-failed", RelPath: "z-failed", PrimaryHost: "offline"}
	s.projects["a-failed"] = defaults.Project{ID: "a-failed", RelPath: "a-failed", PrimaryHost: "offline"}
	s.projects["good"] = defaults.Project{ID: "good", RelPath: "good", PrimaryHost: "remote"}
	scriptedPeer(t, s, "remote", func(m protocol.Envelope) (any, string, bool) {
		if m.Type == "project.meta_pull" {
			return ProjectMeta{}, "", false
		}
		return nil, "", false
	})
	poll(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.projectViews["good"].AnchorPath != "" })
	w := apiTest(t, s, "POST", "/local/workspace/refresh", map[string]string{})
	var result struct {
		OK        bool              `json:"ok"`
		Refreshed []string          `json:"refreshed"`
		Errors    map[string]string `json:"errors"`
		Error     string            `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || result.OK || !reflect.DeepEqual(result.Refreshed, []string{"good"}) || len(result.Errors) != 2 || result.Error != "a-failed: "+result.Errors["a-failed"]+"; z-failed: "+result.Errors["z-failed"] {
		t.Fatal(w.Code, result)
	}
	w = apiTest(t, s, "POST", "/local/workspace/refresh", map[string]string{"project_id": "good"})
	var success map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &success); err != nil {
		t.Fatal(err)
	}
	if success["ok"] != true || success["error"] != nil {
		t.Fatal(success)
	}
}

func TestHelloRefreshesControlProjectsAndDeduplicatesWorkerReports(t *testing.T) {
	s := testControl(t)
	s.projects["alpha"] = defaults.Project{ID: "alpha", RelPath: "org/alpha", PrimaryHost: "remote", MCPBackend: "none"}
	s.projects["bravo"] = defaults.Project{ID: "bravo", RelPath: "org/bravo", PrimaryHost: "remote", MCPBackend: "desktop-commander"}
	s.projects["foreign"] = defaults.Project{ID: "foreign", RelPath: "foreign", PrimaryHost: "another-host", MCPBackend: "none"}
	calls := make(chan string, 32)
	handle := func(m protocol.Envelope) (any, string, bool) {
		switch m.Type {
		case "project.configure":
			var p defaults.Project
			if err := json.Unmarshal(m.Payload, &p); err != nil {
				t.Error(err)
			}
			if p.ID == "bravo" && (p.MCPBackend != "desktop-commander" || p.RelPath != "org/bravo") {
				t.Error("Worker 上报覆盖了主控配置", p)
			}
			calls <- m.Type + ":" + p.ID
		case "project.meta_pull":
			var q protocol.ProjectMetaPull
			if err := json.Unmarshal(m.Payload, &q); err != nil {
				t.Error(err)
			}
			calls <- m.Type + ":" + q.ProjectID
			return ProjectMeta{HasOpenSpec: true}, "", false
		}
		return nil, "", false
	}
	conn := scriptedPeer(t, s, "remote", handle, protocol.ProjectInfo{ID: "charlie", RelPath: "org/charlie"}, protocol.ProjectInfo{ID: "bravo", RelPath: "old/bravo", MCPBackend: "serena"}, protocol.ProjectInfo{ID: "bravo"}, protocol.ProjectInfo{ID: "foreign"})
	assertRefreshed := func(ids []string) {
		t.Helper()
		poll(t, func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			for _, id := range ids {
				if s.projectViews[id].AnchorPath == "" {
					return false
				}
			}
			return true
		})
		want := []string{}
		for _, id := range ids {
			want = append(want, "project.configure:"+id, "project.meta_pull:"+id)
		}
		got := []string{}
		for range want {
			select {
			case call := <-calls:
				got = append(got, call)
			case <-time.After(time.Second):
				t.Fatal("缺少项目刷新命令", got)
			}
		}
		if !reflect.DeepEqual(got, want) || len(calls) != 0 {
			t.Fatalf("刷新未排序或去重: got %v want %v", got, want)
		}
		for _, id := range ids {
			dir, err := s.anchorDir(s.Project(id))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(filepath.Join(dir, "AGENTS.md")); err != nil {
				t.Fatal(id, err)
			}
		}
	}
	assertRefreshed([]string{"alpha", "bravo", "charlie"})
	if err := conn.CloseNow(); err != nil {
		t.Fatal(err)
	}
	poll(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.hosts["remote"].State == protocol.HostUnreachable
	})
	s.mu.Lock()
	s.projects["delta"] = defaults.Project{ID: "delta", RelPath: "org/delta", MCPBackend: "none"}
	s.projectViews = map[string]ProjectView{}
	s.mu.Unlock()
	scriptedPeer(t, s, "remote", handle)
	assertRefreshed([]string{"alpha", "bravo", "charlie", "delta"})
}

func TestRemoteMCPReinitializesExpiredSessionOnce(t *testing.T) {
	var mu sync.Mutex
	initCount, notificationCount, callCount := 0, 0, 0
	var requests []worker.RPC
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("认证头丢失")
		}
		var q worker.RPC
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		requests = append(requests, q)
		switch q.Method {
		case "initialize":
			initCount++
			if r.Header.Get("Mcp-Session-Id") != "" {
				t.Error("重连带入过期 session")
			}
			w.Header().Set("Mcp-Session-Id", fmt.Sprintf("session-%d", initCount))
			protocol.JSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": map[string]string{"protocolVersion": "2025-11-25"}})
		case "notifications/initialized":
			notificationCount++
			w.WriteHeader(202)
		case "tools/list", "tools/call":
			callCount++
			if callCount == 2 {
				http.Error(w, "expired session", 404)
				return
			}
			if r.Header.Get("Mcp-Session-Id") != fmt.Sprintf("session-%d", initCount) || r.Header.Get("MCP-Protocol-Version") != "2025-11-25" {
				t.Error("未使用新会话头")
			}
			protocol.JSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": map[string]any{"content": []any{map[string]string{"type": "text", "text": "ok"}}}})
		}
	}))
	defer server.Close()
	client := &RemoteMCP{URL: server.URL, Token: "fixture"}
	if reply, err := client.Call(context.Background(), "tools/list", map[string]any{}); err != nil || reply.Error != nil {
		t.Fatal(reply, err)
	}
	params := map[string]any{"name": "click", "arguments": map[string]any{"x": 10}}
	reply, err := client.Call(context.Background(), "tools/call", params)
	if err != nil || reply.Error != nil || !bytes.Contains(reply.Result, []byte("ok")) {
		t.Fatal(reply, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if initCount != 2 || notificationCount != 2 || callCount != 3 {
		t.Fatal(initCount, notificationCount, callCount)
	}
	if len(requests) != 7 || !reflect.DeepEqual(requests[3], requests[6]) {
		t.Fatal("没有重试原 RPC 或多次重试", requests)
	}
}
func TestRemoteMCPDoesNotRetryUncertainOrRepeatedFailures(t *testing.T) {
	for _, mode := range []string{"cold-404", "twice-404", "http-500", "rpc-error", "network-error"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			inits, calls := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				var q worker.RPC
				if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
					t.Error(err)
					return
				}
				switch q.Method {
				case "initialize":
					inits++
					w.Header().Set("Mcp-Session-Id", "new-session")
					protocol.JSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": map[string]string{"protocolVersion": "2025-11-25"}})
				case "notifications/initialized":
					w.WriteHeader(202)
				default:
					calls++
					switch mode {
					case "cold-404", "twice-404":
						http.Error(w, "expired", 404)
					case "http-500":
						http.Error(w, "upstream failure", 500)
					case "rpc-error":
						protocol.JSON(w, 200, worker.RPC{JSONRPC: "2.0", ID: q.ID, Error: &worker.RPCError{Code: -32123, Message: "unchanged", Data: json.RawMessage(`{"evidence":true}`)}})
					case "network-error":
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						conn.Close()
					}
				}
			}))
			defer server.Close()
			client := &RemoteMCP{URL: server.URL, session: "old-session", version: "2025-11-25"}
			if mode == "cold-404" {
				client.session = ""
			}
			reply, err := client.Call(context.Background(), "tools/call", map[string]any{"name": "click"})
			if mode == "rpc-error" {
				if err != nil || reply.Error == nil || reply.Error.Code != -32123 || !bytes.Contains(reply.Error.Data, []byte("evidence")) {
					t.Fatal(reply, err)
				}
			} else if err == nil {
				t.Fatal("失败被吞掉")
			}
			mu.Lock()
			defer mu.Unlock()
			wantCalls, wantInits := 1, 0
			if mode == "twice-404" {
				wantCalls, wantInits = 2, 1
			}
			if mode == "cold-404" {
				wantInits = 1
			}
			if calls != wantCalls || inits != wantInits {
				t.Fatal(calls, inits)
			}
			if strings.Contains(mode, "404") && (!errors.Is(err, errMCPSessionExpired) || client.session != "") {
				t.Fatal("会话失效未清理", client.session, err)
			}
		})
	}
}
func TestControlLogTailReturnsLatestUTF8AndMetadata(t *testing.T) {
	s := testControl(t)
	remote, err := worker.New(t.TempDir(), defaults.WorkerConfig{HostID: "remote", HTTPListen: freeAddr(t), AuthToken: "fixture", ProjectsRoot: t.TempDir()}, "dev", false)
	if err != nil {
		t.Fatal(err)
	}
	content := "OLD_HEAD\n" + strings.Repeat("中文测试", 100000) + "\nLATEST_FINAL_JSON"
	if err = worker.AtomicWrite(filepath.Join(remote.Store.LogDir("tail-test"), "output.log"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	base := "http://" + remote.Config.HTTPListen
	go func() { done <- remote.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("worker shutdown timeout")
		}
	})
	poll(t, func() bool {
		r, e := http.Get(base + "/health")
		if e != nil {
			return false
		}
		r.Body.Close()
		return r.StatusCode == 200
	})
	s.hosts["remote"] = HostView{HostHello: protocol.HostHello{MCPBaseURL: base}, State: protocol.HostOnline}
	s.tasks["tail-test"] = TaskView{Request: protocol.TaskDispatch{TargetHost: "remote", DispatchID: "tail-test"}}
	for _, q := range []string{"", "&tail_bytes=0", "&tail_bytes=32768", "&tail_bytes=19", "&tail_bytes=2097152"} {
		w := apiTest(t, s, "GET", "/local/logs?dispatch_id=tail-test"+q, nil)
		var body struct {
			Text      string `json:"text"`
			Truncated bool   `json:"truncated"`
			Total     int64  `json:"total_bytes"`
		}
		if err = json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 || !body.Truncated || body.Total != int64(len(content)) || !utf8.ValidString(body.Text) || !strings.HasSuffix(content, body.Text) || !strings.HasSuffix(body.Text, "LATEST_FINAL_JSON") || strings.Contains(body.Text, "OLD_HEAD") || len(body.Text) > 1<<20 {
			t.Fatalf("日志不是合法尾部：q=%s status=%d bytes=%d truncated=%t total=%d", q, w.Code, len(body.Text), body.Truncated, body.Total)
		}
		if q == "&tail_bytes=32768" && len(body.Text) > 32768 {
			t.Fatal("未传递 tail_bytes")
		}
		if q == "&tail_bytes=19" && len(body.Text) > 19 {
			t.Fatal("未传递小窗口")
		}
	}
	put(t, filepath.Join(remote.Store.LogDir("tail-test"), "runner.log"), "runner tail")
	w := apiTest(t, s, "GET", "/local/logs?dispatch_id=tail-test&file=runner.log", nil)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if body["text"] != "runner tail" || body["truncated"] != false || body["total_bytes"] != float64(11) {
		t.Fatal(body)
	}
	w = apiTest(t, s, "GET", "/local/logs?dispatch_id=tail-test&tail_bytes=no", nil)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
}
func TestOrchestratorSkillPrefersCodeMCPAndEvidenceBeforeCancel(t *testing.T) {
	s := testControl(t)
	if err := EnsureSharedAnchorAssets(s.Home); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(s.Home, "anchor-shared/skills/dist-orchestrator/SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"remote-<project_id>", "remote-project", "dist_wait", "dist_logs(tail_bytes)", "bash: sleep", "wait_agent", "未确认卡死前"} {
		if !bytes.Contains(b, []byte(text)) {
			t.Fatal("统筹纪律缺失", text)
		}
	}
}
func TestOrchestratorSkillSeparatesShortAndLongTasksAndUsesGitStatus(t *testing.T) {
	s := testControl(t)
	if err := EnsureSharedAnchorAssets(s.Home); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(s.Home, "anchor-shared/skills/dist-orchestrator/SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"预计 2 分钟内可完成的短任务",
		"最多调用 1–2 次 dist_wait",
		"超过 2 分钟的长耗时",
		"插件会自动回调唤醒本会话",
		"禁止用相同参数循环调用 dist_wait 触发宿主防死循环提醒",
		"一律调用 dist_git_status",
		"严禁为此派发一次性 CLI 代理",
		"派单时填写简明中文 title",
		"派发到非 primary_host 前先确认该主机存在目标项目目录",
	} {
		if !bytes.Contains(b, []byte(text)) {
			t.Fatal("统筹纪律缺失", text)
		}
	}
}
func TestAnchorAndOrchestratorSkillEnforceSearchDiagAndNoSourceTransfer(t *testing.T) {
	s := testControl(t)
	if err := EnsureSharedAnchorAssets(s.Home); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"anchor-shared/AGENTS.md", "anchor-shared/skills/dist-orchestrator/SKILL.md"} {
		b, err := os.ReadFile(filepath.Join(s.Home, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(rel, err)
		}
		for _, text := range []string{
			`list_dir(".")`,
			"skip_ignored_files: false",
			"不得向用户索要",
			"离线脚本",
			"详细信息",
			"git archive",
			"base64",
			"运行副本",
		} {
			if !bytes.Contains(b, []byte(text)) {
				t.Fatalf("%s 缺少约束关键词 %q", rel, text)
			}
		}
	}
	wf, err := os.ReadFile(filepath.Join(s.Home, "anchor-shared/skills/dist-workflow/SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`dist_plan(action: "create")`, `dist_plan(action: "start")`, `dist_workflow(action: "triage"`, "waiting_triage", "不要先用问答让用户选择模型额度或手选 L1/L2/L3 模板"} {
		if !bytes.Contains(wf, []byte(want)) {
			t.Fatalf("dist-workflow/SKILL.md 缺少 v1.4 契约 %q", want)
		}
	}
	for _, stale := range []string{"dist_workflow init", "waiting_orchestrator", "input.vcs_and_scope", "reclassify"} {
		if bytes.Contains(wf, []byte(stale)) {
			t.Fatalf("dist-workflow/SKILL.md 仍残留废弃指令 %q", stale)
		}
	}
}

func TestHelloInstanceIDChangeRefreshesProjects(t *testing.T) {
	s := testControl(t)
	s.projects["demo"] = defaults.Project{ID: "demo", RelPath: "demo", PrimaryHost: "remote", MCPBackend: "none"}
	var pulls atomic.Int32
	conn := scriptedPeer(t, s, "remote", func(m protocol.Envelope) (any, string, bool) {
		if m.Type == "project.meta_pull" {
			pulls.Add(1)
			return ProjectMeta{}, "", false
		}
		return nil, "", false
	})
	poll(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.projectViews["demo"].AnchorPath != "" })
	s.mu.Lock()
	before := s.projectViews["demo"].LastRefreshedAt
	h := s.hosts["remote"].HostHello
	s.mu.Unlock()
	h.InstanceID = "fresh-instance"
	b, _ := json.Marshal(protocol.Message("host.hello", "", h))
	if err := conn.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
	poll(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.hosts["remote"].InstanceID == "fresh-instance" && s.projectViews["demo"].LastRefreshedAt.After(before)
	})
	if pulls.Load() != 2 {
		t.Fatal("instance_id 切换未触发恰好一次刷新", pulls.Load())
	}
}
func TestDispatchSetsRunningImmediately(t *testing.T) {
	for _, ev := range []string{"", "accepted", "failed"} {
		t.Run(ev, func(t *testing.T) {
			s := testControl(t)
			scriptedPeer(t, s, "remote", func(m protocol.Envelope) (any, string, bool) {
				if m.Type == "task.dispatch" {
					return map[string]any{"event": ev, "facts": protocol.RunFacts{ResultReady: ev == "failed"}}, "", false
				}
				return nil, "", false
			})
			_, err := s.Dispatch(context.Background(), protocol.TaskDispatch{DispatchID: "immediate", TaskID: "immediate", ProjectID: "demo", Selection: protocol.Selection{Harness: "fixture"}})
			if err != nil {
				t.Fatal(err)
			}
			w := apiTest(t, s, "GET", "/local/state?dispatch_id=immediate", nil)
			var result struct {
				Tasks []TaskView `json:"tasks"`
			}
			if err = json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			want := protocol.StateRunning
			if ev == "failed" {
				want = protocol.StateFailed
			}
			if len(result.Tasks) != 1 || result.Tasks[0].State != want || result.Tasks[0].Event.Facts.Mode != "background" {
				t.Fatal(result.Tasks)
			}
		})
	}
}
func TestLateAcceptancePreservesStartedAndTerminalEvents(t *testing.T) {
	s := testControl(t)
	s.hosts["remote"] = HostView{State: protocol.HostOnline}
	q := protocol.TaskDispatch{DispatchID: "ordered", TaskID: "ordered", ProjectID: "demo", Mode: "background", TargetHost: "remote"}
	s.tasks[q.DispatchID] = TaskView{Request: q, State: protocol.StateUnknown}
	accepted := protocol.Message("task.accepted", "", map[string]any{"dispatch_id": q.DispatchID, "event": "accepted", "facts": protocol.RunFacts{}})
	s.event("remote", nil, accepted)
	if s.tasks[q.DispatchID].State != protocol.StateRunning {
		t.Fatal(s.tasks[q.DispatchID])
	}
	s.event("remote", nil, protocol.Message("task.started", "", map[string]string{"dispatch_id": q.DispatchID, "session_id": "new-session"}))
	s.event("remote", nil, accepted)
	s.mu.Lock()
	s.recordLocked("remote", q, protocol.TaskEvent{DispatchID: q.DispatchID, Event: "accepted"})
	task := s.tasks[q.DispatchID]
	s.mu.Unlock()
	if task.Event.Event != "started" || task.Event.SessionID != "new-session" {
		t.Fatal("接受回执覆盖 started", task)
	}
	s.mu.Lock()
	s.recordLocked("remote", q, protocol.TaskEvent{DispatchID: q.DispatchID, Event: "completed", Summary: "keep"})
	s.mu.Unlock()
	s.event("remote", nil, accepted)
	s.mu.Lock()
	s.recordAcceptanceLocked("remote", q, protocol.TaskEvent{DispatchID: q.DispatchID, Event: "accepted"})
	task = s.tasks[q.DispatchID]
	s.mu.Unlock()
	if task.State != protocol.StateCompleted || task.Event.Summary != "keep" {
		t.Fatal("接受回执覆盖终态", task)
	}
}
func TestTerminalTaskTrimAndDispatchIDFilter(t *testing.T) {
	s := testControl(t)
	now := time.Now().UTC()
	s.hosts["remote"] = HostView{State: protocol.HostOnline}
	for i := 0; i < 35; i++ {
		id := fmt.Sprintf("terminal-%02d", i)
		s.tasks[id] = TaskView{Request: protocol.TaskDispatch{DispatchID: id, TaskID: id, ProjectID: "demo", OwnerSessionID: "owner"}, Event: protocol.TaskEvent{DispatchID: id, Event: "completed"}, State: protocol.StateCompleted, UpdatedAt: now}
	}
	for _, state := range []protocol.TaskState{protocol.StateRunning, protocol.StateWaitingInput, protocol.StatePaused, protocol.StateUnknown} {
		id := string(state)
		s.tasks[id] = TaskView{Request: protocol.TaskDispatch{DispatchID: id, ProjectID: "demo"}, Event: protocol.TaskEvent{DispatchID: id}, State: state, UpdatedAt: now.Add(-30 * 24 * time.Hour)}
	}
	s.tasks["expired"] = TaskView{Request: protocol.TaskDispatch{DispatchID: "expired"}, Event: protocol.TaskEvent{Event: "failed"}, UpdatedAt: now.Add(-8 * 24 * time.Hour)}
	s.mu.Lock()
	s.recordLocked("remote", protocol.TaskDispatch{DispatchID: "new-terminal", TaskID: "new-terminal", ProjectID: "demo"}, protocol.TaskEvent{DispatchID: "new-terminal", Event: "cancelled"})
	s.mu.Unlock()
	if len(s.tasks) != 34 {
		t.Fatal("终态裁剪数量错误", len(s.tasks))
	}
	for _, id := range []string{"expired", "terminal-00", "terminal-01", "terminal-02", "terminal-03", "terminal-04", "terminal-05"} {
		if _, ok := s.tasks[id]; ok {
			t.Fatal("未淘汰旧终态", id)
		}
	}
	for _, id := range []string{"running", "waiting_input", "paused", "unknown", "terminal-06", "terminal-34", "new-terminal"} {
		if _, ok := s.tasks[id]; !ok {
			t.Fatal("误删非终态或较新条目", id)
		}
	}
	w := apiTest(t, s, "GET", "/local/state?dispatch_id=terminal-34&project_id=demo&owner_session_id=owner", nil)
	var result struct {
		Tasks []TaskView `json:"tasks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Tasks) != 1 || result.Tasks[0].Request.DispatchID != "terminal-34" {
		t.Fatal(result.Tasks)
	}
	w = apiTest(t, s, "GET", "/local/state?dispatch_id=absent", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Tasks) != 0 {
		t.Fatal(result, err)
	}
}
func TestLocalWait(t *testing.T) {
	setTask := func(s *Control, state protocol.TaskState) {
		s.mu.Lock()
		s.tasks["wait-one"] = TaskView{Request: protocol.TaskDispatch{DispatchID: "wait-one", ProjectID: "demo", TargetHost: "remote"}, State: state, Event: protocol.TaskEvent{DispatchID: "wait-one"}}
		s.notifyWaitersLocked()
		s.mu.Unlock()
	}
	for _, state := range []protocol.TaskState{protocol.StateCompleted, protocol.StateFailed, protocol.StateCancelled, protocol.StateWaitingInput, protocol.StatePaused, protocol.StateUnknown} {
		t.Run(string(state), func(t *testing.T) {
			s := testControl(t)
			setTask(s, state)
			start := time.Now()
			w := apiTest(t, s, "GET", "/local/wait?dispatch_id=wait-one", nil)
			var body map[string]any
			_ = json.Unmarshal(w.Body.Bytes(), &body)
			if w.Code != 200 || body["state"] != string(state) || body["timed_out"] != false || time.Since(start) > time.Second {
				t.Fatal(w.Code, body)
			}
		})
	}
	t.Run("broadcast-wakes-all", func(t *testing.T) {
		s := testControl(t)
		setTask(s, protocol.StateRunning)
		var wg sync.WaitGroup
		errs := make(chan string, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				w := apiTest(t, s, "GET", "/local/wait?dispatch_id=wait-one&timeout_sec=5", nil)
				var body map[string]any
				_ = json.Unmarshal(w.Body.Bytes(), &body)
				if w.Code != 200 || body["state"] != "completed" || body["timed_out"] != false {
					errs <- w.Body.String()
				}
			}()
		}
		time.Sleep(50 * time.Millisecond)
		s.mu.Lock()
		s.recordLocked("remote", protocol.TaskDispatch{DispatchID: "wait-one", TaskID: "wait-one", Mode: "background"}, protocol.TaskEvent{DispatchID: "wait-one", Event: "completed"})
		s.mu.Unlock()
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Error(err)
		}
	})
	t.Run("timeout-tail-and-total-budget", func(t *testing.T) {
		s := testControl(t)
		setTask(s, protocol.StateRunning)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("tail_bytes") != "4096" || r.URL.Query().Get("file") != "output.log" {
				t.Error(r.URL)
			}
			w.Header().Set("X-Log-Total-Bytes", "10000")
			w.Header().Set("X-Log-Truncated", "true")
			_, _ = io.WriteString(w, "中文 latest")
		}))
		defer srv.Close()
		s.mu.Lock()
		s.hosts["remote"] = HostView{HostHello: protocol.HostHello{MCPBaseURL: srv.URL}}
		s.mu.Unlock()
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			tick := time.NewTicker(15 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-stop:
					return
				case <-tick.C:
					s.mu.Lock()
					s.notifyWaitersLocked()
					s.mu.Unlock()
				}
			}
		}()
		start := time.Now()
		w := apiTest(t, s, "GET", "/local/wait?dispatch_id=wait-one&timeout_sec=1", nil)
		close(stop)
		<-done
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != 200 || body["state"] != "running" || body["timed_out"] != true || body["log_tail"] != "中文 latest" || body["log_truncated"] != true || body["log_total_bytes"] != float64(10000) || time.Since(start) > 2*time.Second {
			t.Fatal(w.Code, body, time.Since(start))
		}
	})
	t.Run("unreachable-and-client-cancel", func(t *testing.T) {
		s := testControl(t)
		setTask(s, protocol.StateRunning)
		p := &peer{pending: map[string]chan protocol.CommandResult{}}
		s.peers["remote"] = p
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- apiTest(t, s, "GET", "/local/wait?dispatch_id=wait-one&timeout_sec=3", nil) }()
		time.Sleep(30 * time.Millisecond)
		s.disconnected("remote", p)
		select {
		case w := <-done:
			var b map[string]any
			_ = json.Unmarshal(w.Body.Bytes(), &b)
			if b["state"] != "unknown" || b["timed_out"] != false {
				t.Fatal(b)
			}
		case <-time.After(time.Second):
			t.Fatal("失联未唤醒")
		}
		for _, raw := range []string{"", "0", "-1", "999"} {
			setTask(s, protocol.StateRunning)
			ctx, cancel := context.WithCancel(context.Background())
			r := httptest.NewRequest("GET", "/local/wait?dispatch_id=wait-one&timeout_sec="+raw, nil).WithContext(ctx)
			r.RemoteAddr = "127.0.0.1:123"
			w := httptest.NewRecorder()
			ended := make(chan struct{})
			go func() { s.LocalHandler().ServeHTTP(w, r); close(ended) }()
			cancel()
			select {
			case <-ended:
				if w.Body.Len() != 0 {
					t.Fatal("取消请求仍写入响应")
				}
			case <-time.After(time.Second):
				t.Fatal("取消请求未结束")
			}
		}
	})
	t.Run("log-failure-is-best-effort-and-invalid-input", func(t *testing.T) {
		s := testControl(t)
		setTask(s, protocol.StateRunning)
		w := apiTest(t, s, "GET", "/local/wait?dispatch_id=wait-one&timeout_sec=1", nil)
		var b map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &b)
		if w.Code != 200 || b["timed_out"] != true || b["log_tail"] != nil {
			t.Fatal(w.Code, b)
		}
		for _, q := range []string{"", "dispatch_id=missing", "dispatch_id=wait-one&timeout_sec=no", "dispatch_id=wait-one&timeout_sec=1.5"} {
			w := apiTest(t, s, "GET", "/local/wait?"+q, nil)
			if w.Code != 400 {
				t.Fatal(q, w.Code)
			}
			if strings.Contains(q, "timeout_sec") && !strings.Contains(w.Body.String(), "timeout_sec 必须为整数") {
				t.Fatal(w.Body.String())
			}
		}
	})
}
func TestMissingOptionalLogErrorMessages(t *testing.T) {
	s := testControl(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	s.hosts["remote"] = HostView{HostHello: protocol.HostHello{MCPBaseURL: srv.URL}}
	s.tasks["log-one"] = TaskView{Request: protocol.TaskDispatch{DispatchID: "log-one", TargetHost: "remote"}}
	for file, want := range map[string]string{"runner.log": "runner.log 尚未生成", "result.json": "result.json 不存在", "output.log": "日志 HTTP 404"} {
		w := apiTest(t, s, "GET", "/local/logs?dispatch_id=log-one&file="+file, nil)
		if w.Code != 400 || !strings.Contains(w.Body.String(), want) {
			t.Fatal(file, w.Code, w.Body.String())
		}
	}
}
