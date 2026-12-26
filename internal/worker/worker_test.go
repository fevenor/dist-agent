package worker

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func tempProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "test@example.invalid"}, {"config", "user.name", "Test"}} {
		if _, e := git(dir, nil, args...); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("base"), 0600); e != nil {
		t.Fatal(e)
	}
	_, _ = git(dir, nil, "add", ".")
	if _, e := git(dir, nil, "commit", "-qm", "baseline"); e != nil {
		t.Fatal(e)
	}
	return dir
}
func TestFreezeDriftAndCommit(t *testing.T) {
	dir := tempProject(t)
	base, _ := Head(dir)
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("new"), 0600)
	before, _ := git(dir, nil, "diff", "--cached")
	q := protocol.GitRequest{ProjectID: "test", TaskID: "task-a", BaselineCommit: base}
	c, e := Freeze(dir, q)
	if e != nil {
		t.Fatal(e)
	}
	after, _ := Head(dir)
	if after != base {
		t.Fatal("freeze created commit")
	}
	index, _ := git(dir, nil, "diff", "--cached")
	if index != before {
		t.Fatal("freeze modified real index")
	}
	q.CandidateTreeHash = c.TreeHash
	q.Message = "accepted"
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("drift"), 0600)
	if Verify(dir, q) == nil {
		t.Fatal("missed drift")
	}
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("new"), 0600)
	commit, e := Commit(dir, q)
	if e != nil {
		t.Fatal(e)
	}
	tree, _ := git(dir, nil, "rev-parse", commit+"^{tree}")
	if tree != c.TreeHash {
		t.Fatal("commit tree mismatch")
	}
	status, _ := git(dir, nil, "status", "--porcelain")
	if status != "" {
		t.Fatal(status)
	}
}
func TestArchiveRetentionAndDuplicate(t *testing.T) {
	s := Store{t.TempDir()}
	for i := 0; i < 35; i++ {
		r := Run{Request: protocol.TaskDispatch{DispatchID: fmt.Sprintf("d-%02d", i)}, Event: protocol.TaskEvent{Event: "completed"}}
		if e := s.Create(&r); e != nil {
			t.Fatal(e)
		}
		if e := s.Create(&r); e == nil {
			t.Fatal("duplicate create succeeded")
		}
		if e := s.Ack(r.Request.DispatchID); e != nil {
			t.Fatal(e)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(s.Home, "runs", "archive"))
	if len(entries) != 30 {
		t.Fatalf("got %d", len(entries))
	}
	old := time.Now().Add(-8 * 24 * time.Hour)
	_ = os.Chtimes(filepath.Join(s.Home, "runs", "archive", entries[0].Name()), old, old)
	if e := s.Cleanup(time.Now()); e != nil {
		t.Fatal(e)
	}
	entries, _ = os.ReadDir(filepath.Join(s.Home, "runs", "archive"))
	if len(entries) != 29 {
		t.Fatal(len(entries))
	}
}
func newTestWorker(t *testing.T) *Worker {
	t.Helper()
	root := t.TempDir()
	_ = os.Mkdir(filepath.Join(root, "demo"), 0700)
	w, e := New(t.TempDir(), defaults.WorkerConfig{HostID: "test", AuthToken: "test-token", HTTPListen: "127.0.0.1:7710", ProjectsRoot: root}, "dev", false)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(w.proxy.Close)
	return w
}
func TestDesktopHookPauseAndCancel(t *testing.T) {
	w := newTestWorker(t)
	w.Desktop = true
	q := protocol.TaskDispatch{DispatchID: "d-one", TaskID: "task-one", ProjectID: "demo", Mode: "desktop", Payload: protocol.DispatchPayload{Prompt: "test"}}
	if _, e := w.Dispatch(q); e != nil {
		t.Fatal(e)
	}
	if _, e := w.Dispatch(q); e != nil {
		t.Fatal("idempotency", e)
	}
	if e := w.Pause(true); e != nil {
		t.Fatal(e)
	}
	if e := w.proxy.desktopAllowed(q.DispatchID); e == nil || e.Error() != "PAUSED_BY_HUMAN" {
		t.Fatal(e)
	}
	_ = w.Pause(false)
	if _, e := w.Cancel(q.DispatchID); e != nil {
		t.Fatal(e)
	}
	r, _ := w.Store.Read(q.DispatchID)
	if r.Event.Event != "needs_input" {
		t.Fatal("cancel falsely declares desktop stopped")
	}
	if e := w.Hook(protocol.Hook{DispatchID: q.DispatchID, Event: "cancelled"}); e != nil {
		t.Fatal(e)
	}
	if e := w.Hook(protocol.Hook{DispatchID: q.DispatchID, Event: "completed"}); e == nil {
		t.Fatal("accepted late callback")
	}
	if e := w.Store.Ack(q.DispatchID); e != nil {
		t.Fatal(e)
	}
}
func TestHookAuthBoundary(t *testing.T) {
	w := newTestWorker(t)
	for _, tc := range []struct {
		addr, path, token string
		status            int
	}{{"192.0.2.1:123", "/internal/hook", "test-token", 403}, {"192.0.2.1:123", "/health", "", 401}, {"192.0.2.1:123", "/health", "test-token", 200}, {"127.0.0.1:123", "/health", "", 200}, {"[::1]:123", "/health", "", 200}} {
		req := httptest.NewRequest("GET", tc.path, nil)
		req.RemoteAddr = tc.addr
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		rec := httptest.NewRecorder()
		w.Handler().ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("%s got %d", tc.path, rec.Code)
		}
	}
}
func TestMCPPoliciesAndErrors(t *testing.T) {
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("python3 fixture unavailable")
	}
	w := newTestWorker(t)
	script := filepath.Join(t.TempDir(), "mcp.py")
	code := `import sys,json
for line in sys.stdin:
 r=json.loads(line)
 if 'id' not in r: continue
 m=r.get('method'); result={}
 if m=='initialize': result={'protocolVersion':'2025-11-25','capabilities':{'tools':{}},'serverInfo':{'name':'fixture','version':'1'}}
 elif m=='tools/list': result={'tools':[{'name':n,'inputSchema':{'type':'object'}} for n in ['read_file','write_file','execute_command','unknown_tool']]}
 elif m=='tools/call':
  if r['params']['arguments'].get('fail'):
   print(json.dumps({'jsonrpc':'2.0','id':r['id'],'error':{'code':-32123,'message':'upstream failure','data':{'fixture':True}}}),flush=True);continue
  result={'content':[{'type':'text','text':'ok'}]}
 print(json.dumps({'jsonrpc':'2.0','id':r['id'],'result':result}),flush=True)
`
	_ = os.WriteFile(script, []byte(code), 0600)
	w.upstreams["serena"] = defaults.MCPUpstream{Cmd: []string{python, script}, ReadTools: []string{"read_file", "dist_openspec"}, WriteTools: []string{"write_file"}, DenyTools: []string{"execute_command"}}
	srv := httptest.NewServer(w.Handler())
	defer srv.Close()
	sid := ""
	call := func(method string, params any, id any) RPC {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if id == nil {
			b, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
		}
		req, _ := http.NewRequest("POST", srv.URL+"/mcp/code/demo", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		if res.StatusCode >= 400 {
			t.Fatalf("HTTP %d", res.StatusCode)
		}
		if v := res.Header.Get("Mcp-Session-Id"); v != "" {
			sid = v
		}
		var result RPC
		if res.StatusCode != 202 {
			if e = json.NewDecoder(res.Body).Decode(&result); e != nil {
				t.Fatal(e)
			}
		}
		return result
	}
	r := call("initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "test", "version": "1"}}, 1)
	if r.Error != nil {
		t.Fatal(r.Error)
	}
	call("notifications/initialized", map[string]any{}, nil)
	_ = os.MkdirAll(filepath.Join(w.Config.ProjectsRoot, "demo", "openspec"), 0700)
	r = call("tools/list", map[string]any{}, 2)
	if strings.Contains(string(r.Result), "execute_command") || strings.Contains(string(r.Result), "unknown_tool") {
		t.Fatal(string(r.Result))
	}
	if !strings.Contains(string(r.Result), "dist_openspec") {
		t.Fatal("OpenSpec virtual tool absent")
	}
	if e = w.SetReadonly("demo", true); e != nil {
		t.Fatal(e)
	}
	r = call("tools/call", map[string]any{"name": "dist_openspec", "arguments": map[string]any{"subcommand": "new", "args": []string{"change", "demo-change"}}}, 8)
	if r.Error == nil || r.Error.Code != -32001 {
		t.Fatal("readonly OpenSpec new allowed", r)
	}
	r = call("tools/call", map[string]any{"name": "write_file", "arguments": map[string]any{}}, 3)
	if r.Error == nil || r.Error.Code != -32001 {
		t.Fatal(r)
	}
	r = call("tools/call", map[string]any{"name": "read_file", "arguments": map[string]any{"fail": true}}, 4)
	if r.Error == nil || r.Error.Code != -32123 || !strings.Contains(string(r.Error.Data), "fixture") {
		t.Fatal(r)
	}
	r = call("tools/call", map[string]any{"name": "read_file", "arguments": map[string]any{"path": "../../secret"}}, 5)
	if r.Error == nil || r.Error.Code != -32001 {
		t.Fatal(r)
	}
}
func syncArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	tw := tar.NewWriter(z)
	for name, text := range files {
		_ = tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(text)), Mode: 0600})
		_, _ = tw.Write([]byte(text))
	}
	_ = tw.Close()
	_ = z.Close()
	return b.Bytes()
}
func TestSyncIntegrityAndIsolation(t *testing.T) {
	w := newTestWorker(t)
	home := t.TempDir()
	t.Setenv("DIST_AGENT_SYNC_HOME", home)
	b := syncArchive(t, map[string]string{"AGENTS.md": "中文规则", "skills/demo/SKILL.md": "demo"})
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { _, _ = rw.Write(b) }))
	defer srv.Close()
	w.Config.ControlWSURL = strings.Replace(srv.URL, "http://", "ws://", 1) + "/v1/ws"
	q := SyncRequest{Bundle: "dev", SyncHash: digest(b), BundleURL: "/v1/sync/dev.tar.gz"}
	if e := w.ApplySync(context.Background(), q); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(home, ".agents", "AGENTS.md")
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	_ = os.WriteFile(path, []byte("用户后续修改"), 0600)
	if e := w.ApplySync(context.Background(), q); e != nil {
		t.Fatal(e)
	}
	if data, _ := os.ReadFile(path); string(data) != "用户后续修改" {
		t.Fatal("native rules overwritten")
	}
	if data, _ := os.ReadFile(filepath.Join(w.Home, "synced", "dev", "AGENTS.md")); string(data) != "中文规则" {
		t.Fatal("missing isolated rules")
	}
	q.SyncHash = "wrong"
	if e := w.ApplySync(context.Background(), q); e == nil {
		t.Fatal("accepted wrong hash")
	}
	if _, e := unpackSync(syncArchive(t, map[string]string{"../escape": "bad"}), "dev"); e == nil {
		t.Fatal("tar traversal")
	}
	if _, e := unpackSync(b, "walkthrough"); e == nil {
		t.Fatal("walkthrough got development skills")
	}
}

func TestAgentJSONEvents(t *testing.T) {
	for _, tc := range []struct {
		name, raw               string
		session, event, summary string
	}{
		{"codex", `{"type":"item.completed","item":{"type":"agent_message","text":"{\"event\":\"completed\",\"summary\":\"passed\"}"}}`, "", "completed", "passed"},
		{"dsh", `{"type":"final","sessionId":"session-dsh","text":"{\"event\":\"needs_input\",\"summary\":\"need permission\"}"}`, "session-dsh", "needs_input", "need permission"},
		{"agy", `{"type":"result","session_id":"session-agy","result":"{\"event\":\"failed\",\"summary\":\"test failed\",\"error_category\":\"business_or_test_failed\"}"}`, "session-agy", "failed", "test failed"},
		{"codex nonfatal config warning", `{"type":"item.completed","item":{"type":"error","message":"deprecated flag"}}`, "", "", ""},
		{"tool result not terminal", `{"type":"tool_result","result":"{\"event\":\"completed\",\"summary\":\"not final\"}"}`, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input map[string]any
			_ = json.Unmarshal([]byte(tc.raw), &input)
			var event protocol.TaskEvent
			parseAgentEvent(input, &event)
			if event.SessionID != tc.session || event.Event != tc.event || event.Summary != tc.summary {
				t.Fatalf("got %+v", event)
			}
		})
	}
}
func TestSyncPreservesNativeMCPAndRulesLink(t *testing.T) {
	w := newTestWorker(t)
	home := t.TempDir()
	t.Setenv("DIST_AGENT_SYNC_HOME", home)
	_ = os.MkdirAll(filepath.Join(home, ".agents"), 0700)
	_ = os.MkdirAll(filepath.Join(home, ".codex"), 0700)
	source := filepath.Join(home, ".agents", "AGENTS.md")
	_ = os.WriteFile(source, []byte("本机原有规则\n"), 0600)
	if e := os.Symlink(source, filepath.Join(home, ".codex", "AGENTS.md")); e != nil {
		t.Skip(e)
	}
	_ = os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("model = \"local\"\n[mcp_servers.other]\nurl = \"http://localhost:9999/mcp\"\n[mcp_servers.shared]\nurl = \"http://localhost:9998/mcp\"\n"), 0600)
	b := syncArchive(t, map[string]string{"AGENTS.md": "中文偏好", "global-mcp.yaml": "mcpServers:\n  shared:\n    url: http://localhost:1234/mcp\n"})
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { _, _ = rw.Write(b) }))
	defer srv.Close()
	w.Config.ControlWSURL = strings.Replace(srv.URL, "http://", "ws://", 1) + "/v1/ws"
	q := SyncRequest{Bundle: "dev", SyncHash: digest(b), BundleURL: "/v1/sync/dev.tar.gz"}
	if e := w.ApplySync(context.Background(), q); e != nil {
		t.Fatal(e)
	}
	if e := w.ApplySync(context.Background(), q); e != nil {
		t.Fatal("repeat sync", e)
	}
	info, e := os.Lstat(filepath.Join(home, ".codex", "AGENTS.md"))
	if e != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("rule symlink replaced")
	}
	raw, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if !strings.Contains(string(raw), "local") || !strings.Contains(string(raw), "other") || strings.Contains(string(raw), "1234") || !strings.Contains(string(raw), "9998") {
		t.Fatal(string(raw))
	}
}
func TestDesktopFileSentinel(t *testing.T) {
	w := newTestWorker(t)
	w.Desktop = true
	q := protocol.TaskDispatch{DispatchID: "sentinel-one", TaskID: "sentinel-task", ProjectID: "demo", Mode: "desktop", Payload: protocol.DispatchPayload{Prompt: "fixture", CompletionMode: "file_sentinel"}}
	if _, e := w.Dispatch(q); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Watch(ctx) }()
	_ = WriteJSON(filepath.Join(w.Home, "runs", q.DispatchID+".done"), protocol.Hook{DispatchID: q.DispatchID, Event: "completed", Summary: "sentinel complete"})
	end := time.Now().Add(5 * time.Second)
	for time.Now().Before(end) {
		r, e := w.Store.Read(q.DispatchID)
		if e == nil && r.Event.Event == "completed" {
			cancel()
			<-done
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("sentinel not collected")
}

func TestCommitRejectsBranchSwitch(t *testing.T) {
	w := newTestWorker(t)
	dir := tempProject(t)
	w.Config.ProjectsRoot = filepath.Dir(dir)
	id := filepath.Base(dir)
	if e := w.ConfigureProject(defaults.Project{ID: "branch-test", RelPath: id}); e != nil {
		t.Fatal(e)
	}
	base, _ := Head(dir)
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("changed"), 0600)
	q := protocol.GitRequest{ProjectID: "branch-test", TaskID: "branch-task", BaselineCommit: base}
	value, e := w.Git("task.freeze", q)
	if e != nil {
		t.Fatal(e)
	}
	candidate := value.(protocol.Candidate)
	q.CandidateTreeHash = candidate.TreeHash
	q.Message = "accept"
	if _, e = git(dir, nil, "checkout", "-qb", "another"); e != nil {
		t.Fatal(e)
	}
	if _, e = w.Git("task.commit", q); e == nil {
		t.Fatal("committed to changed branch")
	}
	if current, _ := Head(dir); current != base {
		t.Fatal("HEAD changed")
	}
}

func TestConcurrentDispatchKeepsSingleDesktopRun(t *testing.T) {
	w := newTestWorker(t)
	w.Desktop = true
	q := protocol.TaskDispatch{DispatchID: "parallel-one", TaskID: "parallel-task", ProjectID: "demo", Mode: "desktop"}
	results := make(chan error, 20)
	for i := 0; i < 20; i++ {
		go func() { _, e := w.Dispatch(q); results <- e }()
	}
	for i := 0; i < 20; i++ {
		if e := <-results; e != nil {
			t.Fatal(e)
		}
	}
	runs, e := w.Store.Active()
	if e != nil || len(runs) != 1 {
		t.Fatal(runs, e)
	}
	q.DispatchID = "parallel-two"
	if _, e = w.Dispatch(q); e == nil {
		t.Fatal("second desktop writer accepted")
	}
}
