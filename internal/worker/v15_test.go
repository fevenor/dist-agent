package worker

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

func TestDesktopStartedResetsClockAndLateHookArchives(t *testing.T) {
	home := t.TempDir()
	w := &Worker{Home: home, Store: Store{Home: home}, Config: defaults.WorkerConfig{HostID: "local"}}
	id := "dsp-desk-clock"
	oldStart := time.Now().UTC().Add(-25 * time.Minute)
	r := Run{
		CreatedAt: oldStart,
		StartedAt: oldStart,
		Request:   protocol.TaskDispatch{DispatchID: id, ProjectID: "demo", Mode: "desktop", TimeoutSec: 3600},
		Stage:     "accepted",
		Event:     protocol.TaskEvent{DispatchID: id, Event: "accepted", Facts: protocol.RunFacts{Mode: "desktop"}},
	}
	if err := w.Store.Create(&r); err != nil {
		t.Fatal(err)
	}
	if err := w.Hook(protocol.Hook{DispatchID: id, Event: "started", Summary: "已点火"}); err != nil {
		t.Fatal(err)
	}
	after, err := w.Store.Read(id)
	if err != nil {
		t.Fatal(err)
	}
	if !after.StartedAt.After(oldStart.Add(20 * time.Minute)) {
		t.Fatalf("expected StartedAt reset on started hook, got %v (old=%v)", after.StartedAt, oldStart)
	}
	if after.DeadlineAt.Before(after.StartedAt.Add(59 * time.Minute)) {
		t.Fatalf("expected DeadlineAt derived from new StartedAt, got %v", after.DeadlineAt)
	}

	// 模拟超时 failed 终态，再收到迟到的 completed 回调：正文必须追加进 output.log。
	if err := w.Hook(protocol.Hook{DispatchID: id, Event: "failed", ErrorCategory: "runtime_crash", Summary: "桌面任务等待回调超时"}); err != nil {
		t.Fatal(err)
	}
	lateErr := w.Hook(protocol.Hook{DispatchID: id, Event: "completed", Summary: "迟到的完整走查报告正文"})
	if lateErr == nil || !strings.Contains(lateErr.Error(), "output.log") {
		t.Fatalf("expected late hook error mentioning output.log, got %v", lateErr)
	}
	logBytes, err := os.ReadFile(filepath.Join(w.Store.LogDir(id), "output.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logBytes), "late hook completed") || !strings.Contains(string(logBytes), "迟到的完整走查报告正文") {
		t.Fatalf("expected late hook body archived in output.log, got:\n%s", string(logBytes))
	}
}

func TestCUAClipboardPrefersUpstreamThenFallsBack(t *testing.T) {
	home := t.TempDir()
	var fallbackWritten string
	w := &Worker{
		Home:  home,
		Store: Store{Home: home},
		ClipboardWrite: func(text string) error {
			fallbackWritten = text
			return nil
		},
		ClipboardRead: func() (string, error) {
			return "fallback-read", nil
		},
	}
	// 无真实 CUA 上游时，cuaClipboard 必须自动回退到本地 ClipboardWrite/ClipboardRead。
	p := NewProxy(w)
	s := &mcpSession{key: "cua", dispatch: "dsp-none"}
	res := p.cuaClipboard(context.Background(), s, json.RawMessage(`1`), "dist_set_clipboard", map[string]any{"text": "hello-wayland"})
	if res.Error != nil {
		t.Fatalf("expected fallback clipboard write ok, got %+v", res.Error)
	}
	if fallbackWritten != "hello-wayland" {
		t.Fatalf("expected fallbackWritten=hello-wayland, got %q", fallbackWritten)
	}
	bad := p.cuaClipboard(context.Background(), s, json.RawMessage(`2`), "dist_set_clipboard", map[string]any{"text": 123})
	if bad.Error == nil || bad.Error.Code != -32602 {
		t.Fatalf("expected invalid params error, got %+v", bad)
	}
	readRes := p.cuaClipboard(context.Background(), s, json.RawMessage(`3`), "dist_get_clipboard", map[string]any{})
	if readRes.Error != nil || !strings.Contains(string(readRes.Result), "fallback-read") {
		t.Fatalf("expected fallback read, got %+v", readRes)
	}
}
