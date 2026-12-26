package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"github.com/coder/websocket"
)

func TestGatewayFailures(t *testing.T) {
	for _, s := range []string{`522 {"type":"api_error","request_id":"","error":{"type":"api_error","message":""}}`, "HTTP/1.1 502", "Gateway 503", "status code: 504", "timeout", "Timed out", "ECONNRESET", "ECONNREFUSED", "dsh: server: unavailable"} {
		if got := classifyFailure(s); got != "network_error" {
			t.Errorf("%q: %s", s, got)
		}
	}
	for _, s := range []string{"foo.go:522: error in assertion", "expected 522 got 502", "http_test.go:503", "HTTP 5041", "522 != 45", "hash e522ab"} {
		if got := classifyFailure(s); got != "business_or_test_failed" {
			t.Errorf("%q: %s", s, got)
		}
	}
}

func TestQuarantineBadRun(t *testing.T) {
	w := newTestWorker(t)
	if err := w.Store.Create(&Run{Request: protocol.TaskDispatch{DispatchID: "good"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.Store.Path("bad"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	runs, err := w.Store.Active()
	if err != nil || len(runs) != 1 || runs[0].Request.DispatchID != "good" {
		t.Fatal(runs, err)
	}
	dir := filepath.Join(w.Home, "runs", "quarantine")
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || !strings.HasPrefix(files[0].Name(), "bad.json.") {
		t.Fatal(files, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, files[0].Name())); err != nil || string(b) != "{" {
		t.Fatal(string(b), err)
	}
	if _, err := os.Stat(w.Store.Path("bad")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestOutputRotationAndTruncation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "output.log")
	l, err := openOutputLog(dir, 36)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var r agentLogReader
	var e protocol.TaskEvent
	for _, s := range []string{"12345678901234567890\n", `{"session_id":"cross-boundary"}` + "\n"} {
		if _, err := l.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
		r.read(path, &e, false)
	}
	if e.SessionID != "cross-boundary" {
		t.Fatal(e)
	}
	if _, err := l.Write([]byte(strings.Repeat("x", 80))); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path + ".1"); err != nil || string(b) != strings.Repeat("x", 36) {
		t.Fatal(string(b), err)
	}
	if _, err := os.Stat(path + ".2"); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	r.read(path, &e, false)
	if err := os.WriteFile(path, []byte(`{"thread_id":"a"}`), 0600); err != nil {
		t.Fatal(err)
	}
	r.read(path, &e, true)
	if e.SessionID != "a" {
		t.Fatal(e)
	}
}

func TestBadSentinelAndHookAppend(t *testing.T) {
	for i, b := range []string{"{", `{"dispatch_id":"other"}`} {
		w := newTestWorker(t)
		w.Desktop = true
		id := fmt.Sprintf("desktop-%d", i)
		q := protocol.TaskDispatch{DispatchID: id, TaskID: id, ProjectID: "demo", Mode: "desktop"}
		q.Payload.CompletionMode = "file_sentinel"
		if _, err := w.Dispatch(q); err != nil {
			t.Fatal(err)
		}
		if err := w.Hook(protocol.Hook{DispatchID: id, Event: "started", Summary: "first"}); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(w.Home, "runs", id+".done")
		if err := os.WriteFile(path, []byte(b), 0600); err != nil {
			t.Fatal(err)
		}
		failures := map[string]int{}
		for n := 1; n <= 3; n++ {
			if w.checkSentinel(id, failures) != (n == 3) {
				t.Fatal("解析次数", n)
			}
		}
		r, err := w.Store.Read(id)
		if err != nil || r.Event.Event != "failed" || r.Event.ErrorCategory != "tool_error" || !strings.Contains(r.Event.Summary, path) {
			t.Fatal(r.Event, err)
		}
		if err = w.Store.Ack(id); err != nil {
			t.Fatal(err)
		}
		if raw, err := os.ReadFile(path); err != nil || string(raw) != b {
			t.Fatal(string(raw), err)
		}
		log, err := os.ReadFile(filepath.Join(w.Store.LogDir(id), "output.log"))
		if err != nil || !strings.HasPrefix(string(log), "first\n\n--- hook failed ") || !strings.Contains(string(log), r.Event.Summary) {
			t.Fatal(string(log), err)
		}
	}
}

func TestPolicySkipUnchanged(t *testing.T) {
	w := newTestWorker(t)
	p := defaults.Project{ID: "demo"}
	path := filepath.Join(w.Home, "policy.json")
	if err := w.ConfigureProject(p); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	p.RelPath, p.MCPBackend = "demo", "serena"
	if err = w.ConfigureProject(p); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("配置重复写入", err)
	}
}

func TestReadTimeoutReconnect(t *testing.T) {
	w := newTestWorker(t)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	hello := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(rw, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_, data, err := c.Read(ctx)
		var m protocol.Envelope
		if err != nil || json.Unmarshal(data, &m) != nil || m.Type != "host.hello" {
			return
		}
		select {
		case hello <- struct{}{}:
		case <-ctx.Done():
		}
		<-ctx.Done()
	}))
	defer server.Close()
	w.Config.ControlWSURL = "ws" + strings.TrimPrefix(server.URL, "http")
	done := make(chan struct{})
	go func() { defer close(done); w.connect(ctx, nil, 80*time.Millisecond, time.Millisecond) }()
	for range 2 {
		select {
		case <-hello:
		case <-ctx.Done():
			t.Fatal("未收到重连 hello")
		}
	}
	cancel()
	<-done
	if w.Connected() {
		t.Fatal("会话结束后仍在线")
	}
}

func TestUpgradeReplaceExecutableBacksUp(t *testing.T) {
	for _, platform := range []string{"linux", "darwin"} {
		exe := filepath.Join(t.TempDir(), "dist-agent")
		for name, content := range map[string]string{exe: "old", exe + ".new": "new", exe + ".prev": "obsolete"} {
			if err := os.WriteFile(name, []byte(content), 0755); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := replaceExecutable(t.Context(), exe, platform); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{exe: "new", exe + ".prev": "old"} {
			if b, err := os.ReadFile(name); err != nil || string(b) != want {
				t.Fatal(string(b), err)
			}
		}
	}
}

func TestUpgradeDoesNotBlockOnActiveBackgroundOrSetDraining(t *testing.T) {
	w := newTestWorker(t)
	// 模拟存在在途后台任务：升级不得被 waitBackground 阻塞，也不得置 Hello().Draining = true。
	if err := w.Store.Create(&Run{Request: protocol.TaskDispatch{DispatchID: "bg-active", Mode: "background"}, Event: protocol.TaskEvent{Event: "started"}}); err != nil {
		t.Fatal(err)
	}
	var helloFrames []protocol.Envelope
	w.SetEmitter(func(m protocol.Envelope) {
		if m.Type == "host.hello" {
			helloFrames = append(helloFrames, m)
		}
	})

	exeDir := t.TempDir()
	exe := filepath.Join(exeDir, "dist-agent")
	if err := os.WriteFile(exe, []byte("old-binary"), 0755); err != nil {
		t.Fatal(err)
	}
	w.executable = func() (string, error) { return exe, nil }
	restarted := make(chan struct{}, 1)
	w.Restart = func() error {
		select {
		case restarted <- struct{}{}:
		default:
		}
		return nil
	}

	newScript := []byte("#!/bin/sh\necho \"version=dev protocol_version=1\"\n")
	sum := digest(newScript)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/releases/fail" {
			fmt.Fprint(rw, "bad")
			return
		}
		_, _ = rw.Write(newScript)
	}))
	defer server.Close()
	w.Config.ControlWSURL = "ws" + strings.TrimPrefix(server.URL, "http")

	// 1. 失败时重置并发锁，且不发 draining hello。
	if err := w.Upgrade(t.Context(), UpgradeRequest{Version: "dev", DownloadURL: "/v1/releases/fail", SHA256: "wrong"}); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatal(err)
	}
	if w.Hello().Draining || len(helloFrames) != 0 {
		t.Fatalf("upgrade failure must not set draining or emit draining hello: draining=%v frames=%d", w.Hello().Draining, len(helloFrames))
	}

	// 2. 在途后台任务存在时仍立即完成升级下载、校验与替换，不阻塞。
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := w.Upgrade(ctx, UpgradeRequest{Version: "dev", DownloadURL: "/v1/releases/ok", SHA256: sum}); err != nil {
		t.Fatalf("upgrade should not block on active background task: %v", err)
	}
	if w.Hello().Draining || len(helloFrames) != 0 {
		t.Fatalf("upgrade must not set Draining=true: draining=%v frames=%d", w.Hello().Draining, len(helloFrames))
	}
	if got, err := os.ReadFile(exe); err != nil || string(got) != string(newScript) {
		t.Fatalf("expected replaced executable, err=%v got=%q", err, string(got))
	}
	// 3. 并发防重入：升级进行中（success 后尚未重启退出）再次触发升级返回提示。
	if err := w.Upgrade(ctx, UpgradeRequest{Version: "dev", DownloadURL: "/v1/releases/ok", SHA256: sum}); err == nil || !strings.Contains(err.Error(), "已有升级进行中") {
		t.Fatalf("expected re-entrancy guard error, got %v", err)
	}
}
