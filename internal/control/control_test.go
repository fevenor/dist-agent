package control

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}
func poll(t *testing.T, fn func() bool) {
	t.Helper()
	end := time.Now().Add(10 * time.Second)
	for time.Now().Before(end) {
		if fn() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition timeout")
}
func TestDesktopControlMCPHookAndReconnect(t *testing.T) {
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("python3 fixture unavailable")
	}
	home := t.TempDir()
	t.Cleanup(func() {
		_ = filepath.WalkDir(home, func(p string, d os.DirEntry, e error) error {
			if e == nil && d.IsDir() {
				_ = os.Chmod(p, 0700)
			}
			return nil
		})
	})
	root := filepath.Join(home, "projects")
	_ = os.MkdirAll(filepath.Join(root, "demo"), 0700)
	script := filepath.Join(home, "desktop-mcp.py")
	_ = os.WriteFile(script, []byte(`import json,sys
for line in sys.stdin:
 r=json.loads(line)
 if 'id' not in r: continue
 m=r.get('method')
 if m=='initialize': result={'protocolVersion':'2025-11-25','capabilities':{'tools':{}},'serverInfo':{'name':'desktop-fixture','version':'1'}}
 elif m=='tools/list':result={'tools':[{'name':'get_window_state','inputSchema':{'type':'object'}}]}
 elif m=='tools/call':result={'content':[{'type':'text','text':'generation started'}]}
 else: result={}
 print(json.dumps({'jsonrpc':'2.0','id':r['id'],'result':result}),flush=True)
`), 0600)
	controlAddr, localAddr, workerAddr := freeAddr(t), freeAddr(t), freeAddr(t)
	s, e := New(filepath.Join(home, "control"), defaults.ControlConfig{ControlListen: controlAddr, LocalAPI: localAddr, AuthToken: "token", DefaultPrimaryHost: "desktop-test", DefaultMCPBackend: "none", ProjectsRoot: filepath.Join(home, "anchors"), Hosts: map[string]defaults.Host{}}, "dev")
	if e != nil {
		t.Fatal(e)
	}
	cfg := defaults.WorkerConfig{HostID: "desktop-test", HTTPListen: workerAddr, ControlWSURL: "ws://" + controlAddr + "/v1/ws", AuthToken: "token", ProjectsRoot: root, Overrides: defaults.Overrides{MCPUpstreams: map[string]defaults.MCPUpstream{"cua": {Cmd: []string{python, script}}}}}
	w, e := worker.New(filepath.Join(home, "worker"), cfg, "other-build", false)
	if e != nil {
		t.Fatal(e)
	}
	w.Desktop = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 2)
	go func() { errc <- s.Run(ctx) }()
	go func() { errc <- w.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		for i := 0; i < 2; i++ {
			select {
			case e := <-errc:
				if e != nil {
					t.Error(e)
				}
			case <-time.After(8 * time.Second):
				t.Error("server cleanup timed out")
			}
		}
	})
	poll(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.hosts["desktop-test"].State == protocol.HostOnline
	})
	s.mu.Lock()
	mismatch := s.hosts["desktop-test"].VersionMismatch
	s.mu.Unlock()
	if !mismatch {
		t.Fatal("version mismatch not warned")
	}
	api := func(route string, data any) (map[string]any, int) {
		t.Helper()
		b, _ := json.Marshal(data)
		resp, e := http.Post("http://"+localAddr+route, "application/json", bytes.NewReader(b))
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out, resp.StatusCode
	}
	q := protocol.TaskDispatch{DispatchID: "desktop-one", TaskID: "desktop-task", ProjectID: "demo", OwnerSessionID: "owner-session", Mode: "desktop", Payload: protocol.DispatchPayload{Prompt: "fixture desktop"}}
	out, status := api("/local/dispatch", q)
	if status != 200 || out["ignition_prompt"] == nil {
		t.Fatalf("dispatch: %d %v", status, out)
	}
	out, status = api("/local/cua/tools", map[string]string{"dispatch_id": "desktop-one"})
	if status != 200 || out["result"] == nil {
		t.Fatalf("tools: %d %v", status, out)
	}
	out, status = api("/local/cua/call", map[string]any{"dispatch_id": "desktop-one", "name": "get_window_state", "arguments": map[string]any{}})
	if status != 200 || out["result"] == nil {
		t.Fatalf("call: %d %v", status, out)
	}
	_, status = api("/local/desktop/event", protocol.Hook{DispatchID: "desktop-one", Event: "started", SessionID: "desktop-session", Summary: "已点火"})
	if status != 200 {
		t.Fatal(status)
	}
	if e = w.Pause(true); e != nil {
		t.Fatal(e)
	}
	out, status = api("/local/cua/call", map[string]any{"dispatch_id": "desktop-one", "name": "get_window_state", "arguments": map[string]any{}})
	if status == 200 && out["error"] == nil {
		t.Fatal("paused desktop allowed")
	}
	_ = w.Pause(false)
	b, _ := json.Marshal(protocol.Hook{DispatchID: "desktop-one", Event: "completed", SessionID: "desktop-session", Summary: "桌面任务已完成"})
	resp, e := http.Post("http://"+workerAddr+"/internal/hook", "application/json", bytes.NewReader(b))
	if e != nil {
		t.Fatal(e)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	poll(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.tasks["desktop-one"].State == protocol.StateCompleted
	})
	poll(t, func() bool {
		_, e := os.Stat(filepath.Join(w.Home, "runs", "archive", "desktop-one.json"))
		return e == nil
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	task := s.tasks["desktop-one"]
	if task.Request.OwnerSessionID != "owner-session" || task.Event.SessionID != "desktop-session" {
		t.Fatal(task)
	}
}
func TestAnchorPreservesOtherConfig(t *testing.T) {
	home := t.TempDir()
	s := &Control{Home: filepath.Join(home, "daemon"), Config: defaults.ControlConfig{ProjectsRoot: home, AuthToken: "test-token"}}
	dir := filepath.Join(home, "demo")
	_ = os.MkdirAll(filepath.Join(dir, ".codex"), 0700)
	_ = os.WriteFile(filepath.Join(dir, ".codex", "config.toml"), []byte("model = \"user-model\"\n"), 0600)
	p := defaults.Project{ID: "demo", RelPath: "demo", PrimaryHost: "remote", MCPBackend: "serena"}
	if e := s.Anchor(p, nil); e != nil {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(filepath.Join(dir, ".codex", "config.toml"))
	if !bytes.Contains(b, []byte("user-model")) || bytes.Contains(b, []byte("DIST_AGENT_TOKEN")) || !bytes.Contains(b, []byte("127.0.0.1:7701/local/mcp/code/demo")) {
		t.Fatal(string(b))
	}
	if e := s.Anchor(p, nil); e != nil {
		t.Fatal(e)
	}
	_ = os.Chmod(dir, 0700)
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
	_ = os.Mkdir(filepath.Join(dir, ".git"), 0700)
	if e := s.Anchor(p, nil); e == nil {
		t.Fatal("overwrote real working copy")
	}
}
