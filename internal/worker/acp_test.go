package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

// TestACPHelperProcess 仅在子进程模式下充当伪造 ACP stdio 服务端，不访问任何外部模型。
func TestACPHelperProcess(t *testing.T) {
	mode := os.Getenv("DIST_AGENT_ACP_TEST_MODE")
	if mode == "" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	send := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(os.Stdout, "%s\n", b)
	}
	reply := func(id json.RawMessage, result any) {
		send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	notify := func(params map[string]any) {
		send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": params})
	}
	model := "provider-a/glm-5.4"
	reasoning := "high"
	modeOpt := "default"
	configOpts := func() []map[string]any {
		efforts := []map[string]any{{"value": "low", "name": "Low"}, {"value": "high", "name": "High"}}
		if model == "provider-b/glm-5.4" {
			efforts = []map[string]any{{"value": "max", "name": "Max"}}
		}
		return []map[string]any{
			{
				"id": "model", "name": "Model", "category": "model", "currentValue": model,
				"options": []map[string]any{
					{"value": "provider-a/glm-5.4", "name": "GLM-5.4"},
					{"value": "provider-b/glm-5.4", "name": "GLM-5.4"},
				},
			},
			{
				"id": "reasoning_effort", "name": "Effort", "category": "thought_level", "currentValue": reasoning,
				"options": efforts,
			},
			{
				"id": "mode", "name": "Mode", "category": "mode", "currentValue": modeOpt,
				"options": []map[string]any{
					{"value": "default", "name": "Default"},
					{"value": "guarded", "name": "Guarded"},
					{"value": "plan", "name": "Plan"},
				},
			},
		}
	}
	var lastPromptID json.RawMessage
	// 非交互权限回执：驱动对非白名单请求优先回 reject_once，累计超过上限才 cancelled。
	finishTurn := func(summary string) {
		notify(map[string]any{"update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": fmt.Sprintf(`{"event":"completed","summary":%q,"verdict":"pass"}`, summary)}}})
		reply(lastPromptID, map[string]any{"stopReason": "end_turn"})
	}
	askPermission := func(n int, toolCall map[string]any, options []map[string]any) {
		send(map[string]any{"jsonrpc": "2.0", "id": "perm-" + fmt.Sprint(n), "method": "session/request_permission", "params": map[string]any{
			"sessionId": "sess-test-1", "title": "Run a command?", "description": "Execute an unapproved command",
			"toolCall": toolCall, "options": options,
		}})
	}
	rejectOnly := []map[string]any{{"optionId": "reject-once", "name": "Reject", "kind": "reject_once"}}
	allowOrReject := []map[string]any{{"optionId": "allow-once", "name": "Allow", "kind": "allow_once"}, {"optionId": "reject-once", "name": "Reject", "kind": "reject_once"}}
	rejects := 0
	closedCalled := false
	for sc.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		if strings.HasPrefix(string(msg.ID), `"perm-`) {
			var decision struct {
				Result struct {
					Outcome struct {
						Outcome  string `json:"outcome"`
						OptionID string `json:"optionId"`
					} `json:"outcome"`
				} `json:"result"`
			}
			_ = json.Unmarshal(sc.Bytes(), &decision)
			outcome, optionID := decision.Result.Outcome.Outcome, decision.Result.Outcome.OptionID
			switch mode {
			case "permission-reject-once", "permission-cancel-ack":
				// 收到 reject_once 说明回合仍在继续；cancel-ack 持续追问直到驱动累计拒绝超限后 cancelled。
				if outcome == "selected" && optionID == "reject-once" {
					rejects++
					if mode == "permission-reject-once" {
						finishTurn("continued after reject_once")
					} else if rejects <= acpMaxRejectBeforeAbort {
						askPermission(rejects+1, map[string]any{"title": "Run tests", "kind": "execute", "toolCallId": fmt.Sprintf("exec-%d", rejects+1)}, rejectOnly)
					}
				}
			case "permission-safe-shell":
				// CodeBuddy 形态：授权请求省略 kind/title，只能靠 toolCallId 关联此前 tool_call 的命令元数据。
				if outcome == "selected" && optionID == "allow-once" {
					finishTurn("safe shell allowed in readOnly")
				} else {
					notify(map[string]any{"update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": `{"event":"failed","summary":"safe ls was not allowed","error_category":"tool_error"}`}}})
					reply(lastPromptID, map[string]any{"stopReason": "end_turn"})
				}
			}
			continue
		}
		if mode == "permission-read-allow" && string(msg.ID) == "99" {
			var decision struct {
				Result struct {
					Outcome struct {
						OptionID string `json:"optionId"`
					} `json:"outcome"`
				} `json:"result"`
			}
			_ = json.Unmarshal(sc.Bytes(), &decision)
			if decision.Result.Outcome.OptionID == "allow-once" {
				notify(map[string]any{"update": map[string]any{"sessionUpdate": "tool_call", "toolCallId": "permission-read-1", "kind": "read", "title": "Read workspace evidence"}})
				notify(map[string]any{"update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "permission-read-1", "kind": "read", "status": "completed"}})
				notify(map[string]any{"update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": `{"event":"completed","summary":"read-only review finished","verdict":"pass"}`}}})
				reply(lastPromptID, map[string]any{"stopReason": "end_turn"})
			}
			continue
		}
		switch msg.Method {
		case "initialize":
			if mode == "bad-json" {
				_, _ = fmt.Fprintln(os.Stdout, "{not-json")
				return
			}
			if mode == "eof" {
				return
			}
			caps := map[string]any{"loadSession": true}
			if mode != "no-close" && mode != "load-session" {
				caps["sessionCapabilities"] = map[string]any{"close": map[string]any{}, "resume": map[string]any{}}
			}
			reply(msg.ID, map[string]any{
				"protocolVersion":   1,
				"agentInfo":         map[string]any{"name": "fake-acp", "version": "1.0"},
				"agentCapabilities": caps,
			})
		case "session/new", "session/load", "session/resume":
			if mode == "load-session" && msg.Method != "session/load" {
				return
			}
			if mode == "missing-mode" {
				reply(msg.ID, map[string]any{"sessionId": "sess-test-1", "configOptions": configOpts()[:2]})
				continue
			}
			if mode == "load-session" && msg.Method == "session/load" {
				notify(map[string]any{"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": `{"event":"completed","summary":"stale replay","verdict":"pass"}`},
				}})
			}
			reply(msg.ID, map[string]any{"sessionId": "sess-test-1", "configOptions": configOpts()})
		case "session/set_config_option":
			var p struct {
				ConfigID string `json:"configId"`
				Value    string `json:"value"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			switch p.ConfigID {
			case "model":
				model = p.Value
			case "reasoning_effort":
				reasoning = p.Value
			case "mode":
				modeOpt = p.Value
			}
			if mode == "delayed-update" {
				reply(msg.ID, map[string]any{})
				go func() {
					time.Sleep(50 * time.Millisecond)
					notify(map[string]any{"update": map[string]any{"sessionUpdate": "config_option_update", "configOptions": configOpts()}})
				}()
			} else {
				reply(msg.ID, map[string]any{"configOptions": configOpts()})
			}
		case "session/prompt":
			lastPromptID = append(json.RawMessage(nil), msg.ID...)
			switch mode {
			case "permission":
				send(map[string]any{
					"jsonrpc": "2.0", "id": 99, "method": "session/request_permission",
					"params": map[string]any{"toolCall": map[string]any{"title": "write secret", "kind": "edit"}, "reason": "need approval"},
				})
				reply(msg.ID, map[string]any{"stopReason": "end_turn"})
			case "permission-reject-once", "permission-cancel-ack":
				askPermission(1, map[string]any{"title": "Run tests", "kind": "execute", "toolCallId": "exec-1"}, rejectOnly)
			case "permission-safe-shell":
				notify(map[string]any{"update": map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc-ls", "kind": "execute", "title": "List files",
					"rawInput": map[string]any{"command": "ls -la"}, "_meta": map[string]any{"codebuddy.ai/toolName": "Bash"}}})
				askPermission(1, map[string]any{"toolCallId": "tc-ls"}, allowOrReject)
			case "permission-read-allow":
				send(map[string]any{
					"jsonrpc": "2.0", "id": 99, "method": "session/request_permission",
					"params": map[string]any{"sessionId": "sess-test-1", "toolCall": map[string]any{"title": "Read workspace evidence", "kind": "read", "toolCallId": "read-1"}, "options": []map[string]any{{"optionId": "allow-once", "name": "Allow once", "kind": "allow_once"}, {"optionId": "allow-always", "name": "Always allow", "kind": "allow_always"}}},
				})
			case "hang-cancel":
				// 忽略 cancel，验证宽限到期后保留 termination_pending。
				time.Sleep(3 * time.Second)
			case "cancel-ack":
				// 等收到 session/cancel 后返回 cancelled。
			case "missing-summary":
				notify(map[string]any{"update": map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t1", "kind": "read"}})
				notify(map[string]any{"update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "kind": "other"}})
				notify(map[string]any{"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": `{"event":"completed","verdict":"pass"}`},
				}})
				reply(msg.ID, map[string]any{"stopReason": "end_turn"})
			case "stop-max-tokens", "stop-refusal", "stop-missing":
				notify(map[string]any{"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": `{"event":"completed","summary":"must not pass","verdict":"pass"}`},
				}})
				stopReason := map[string]string{"stop-max-tokens": "max_tokens", "stop-refusal": "refusal"}[mode]
				reply(msg.ID, map[string]any{"stopReason": stopReason})
			default:
				notify(map[string]any{"update": map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "SECRET_THOUGHT"}}})
				notify(map[string]any{"update": map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t1", "kind": "read"}})
				notify(map[string]any{"update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "kind": "other"}})
				notify(map[string]any{"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": "done\n" + `{"event":"completed","summary":"ok from ` + model + `/` + reasoning + `/` + modeOpt + `","verdict":"pass"}`},
				}})
				reply(msg.ID, map[string]any{"stopReason": "end_turn"})
			}
		case "session/cancel":
			if (mode == "cancel-ack" || mode == "permission-cancel-ack") && len(lastPromptID) > 0 {
				reply(lastPromptID, map[string]any{"stopReason": "cancelled"})
			}
		case "session/close":
			closedCalled = true
			reply(msg.ID, map[string]any{})
		}
	}
	if mode == "no-close" && closedCalled {
		os.Exit(9)
	}
}

func makeACPTestRun(t *testing.T, mode, dispatchID string, plan *protocol.Execution, readOnly bool) (string, Store, Run) {
	t.Helper()
	home := t.TempDir()
	proj := t.TempDir()
	store := Store{Home: home}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := Run{
		ProjectDir: proj,
		RuntimeEnv: []string{"DIST_AGENT_ACP_TEST_MODE=" + mode},
		Template: defaults.AgentTemplate{
			Cmd:     []string{exe, "-test.run=^TestACPHelperProcess$"},
			Runtime: "acp",
		},
		Request: protocol.TaskDispatch{
			DispatchID:  dispatchID,
			TaskID:      "tsk-" + dispatchID,
			ProjectID:   "demo",
			Mode:        "background",
			AgentName:   "z-cli",
			SessionMode: "new",
			TimeoutSec:  10,
			VCSAndScope: protocol.VCSAndScope{ReadOnly: readOnly},
			Payload:     protocol.DispatchPayload{Prompt: "hello", CompletionMode: "process_exit"},
			Execution:   plan,
		},
	}
	if err := store.Create(&r); err != nil {
		t.Fatal(err)
	}
	return home, store, r
}

func TestACPModelEffortDelayedUpdateAndToolKind(t *testing.T) {
	home, store, r := makeACPTestRun(t, "delayed-update", "acp-ok", &protocol.Execution{
		Runtime:   "acp",
		ModelID:   "provider-b/glm-5.4",
		Reasoning: "max",
		Mode:      "guarded",
	}, false)
	if err := ExecuteRun(home, r.Request.DispatchID); err != nil {
		t.Fatal(err)
	}
	got, err := store.Read(r.Request.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Event.Event != "completed" || !strings.Contains(got.Event.Summary, "provider-b/glm-5.4/max/guarded") {
		t.Fatalf("unexpected event: %+v", got.Event)
	}
	if strings.Contains(got.Event.Summary, "SECRET_THOUGHT") {
		t.Fatal("thought chunk leaked into summary")
	}
	// 初始 read 不得被后续 other 覆盖。
	if got.Event.ToolSummary["read"] != 1 || got.Event.ToolSummary["other"] != 0 {
		t.Fatalf("tool kind overwritten: %+v", got.Event.ToolSummary)
	}
	if got.Event.ACPMeta == nil || got.Event.ACPMeta.ReasoningID != "reasoning_effort" {
		t.Fatalf("missing ACP meta: %+v", got.Event.ACPMeta)
	}
}

func TestACPLoadSessionCapability(t *testing.T) {
	home, store, r := makeACPTestRun(t, "load-session", "acp-load-session", nil, true)
	r.Request.SessionMode = "resume"
	r.Request.SessionID = "sess-test-1"
	if err := store.Save(&r); err != nil {
		t.Fatal(err)
	}
	if err := ExecuteRun(home, r.Request.DispatchID); err != nil {
		t.Fatal(err)
	}
	got, err := store.Read(r.Request.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Event.Event != "completed" || got.Event.SessionID != "sess-test-1" || strings.Contains(got.Event.Summary, "stale replay") {
		t.Fatalf("ACP loadSession should resume the existing session: %+v", got.Event)
	}
}

func TestACPPermissionBoundaries(t *testing.T) {
	const selected, cancelled = "selected", "cancelled"
	for _, tc := range []struct {
		session, kind, option        string
		cancelled, denied, replaying bool
		want                         string
	}{
		{"other", "read", "allow_once", false, false, false, cancelled},
		{"", "read", "allow_once", false, false, false, cancelled},
		{"current", "read", "allow_once", false, false, false, selected},
		{"current", "read", "allow_once", true, false, false, cancelled},
		{"current", "read", "allow_once", false, true, false, cancelled},
		{"current", "read", "allow_once", false, false, true, cancelled},
		// 可写阶段：非高危的写入与执行放行。
		{"current", "edit", "allow_once", false, false, false, selected},
		{"current", "execute", "allow_once", false, false, false, selected},
		// 非交互派单一律不回会话级持久授权：仅提供 allow_always 的请求必须 cancelled。
		{"current", "read", "allow_always", false, false, false, cancelled},
		{"current", "edit", "allow_always", false, false, false, cancelled},
		{"current", "execute", "allow_always", false, false, false, cancelled},
		{"current", "", "allow_always", false, false, false, cancelled},
	} {
		state := acpSessionState{sessionID: "current", permCancel: tc.cancelled, replaying: tc.replaying}
		if tc.denied {
			state.permDenied = "earlier"
		}
		request := fmt.Sprintf(`{"sessionId":%q,"toolCall":{"kind":%q},"options":[{"optionId":"choose","kind":%q}]}`, tc.session, tc.kind, tc.option)
		decision := state.permission(json.RawMessage(request))
		if got := decision["outcome"].(map[string]string)["outcome"]; got != tc.want || tc.denied && state.permDenied != "earlier" || tc.cancelled && state.permDenied != "" {
			t.Fatalf("unexpected permission response for %+v: %v want=%s reason=%q", tc, decision, tc.want, state.permDenied)
		}
	}
}

func TestACPRequiresConfiguredMode(t *testing.T) {
	home, store, r := makeACPTestRun(t, "missing-mode", "acp-no-mode", nil, false)
	if err := ExecuteRun(home, r.Request.DispatchID); err != nil {
		t.Fatal(err)
	}
	got, err := store.Read(r.Request.DispatchID)
	if err != nil || got.Event.Event != "failed" || !strings.Contains(got.Event.Summary, "guarded") {
		t.Fatalf("missing writable mode: %+v err=%v", got.Event, err)
	}
}

func TestACPBadFrameEOFAndPermission(t *testing.T) {
	for _, tc := range []struct {
		mode, wantEvent string
		readOnly        bool
	}{
		{"bad-json", "failed", true},
		{"eof", "failed", true},
		{"permission", "needs_input", true},
		// 只读 + 仅提供 reject_once：前 3 次回 reject_once 让回合继续，第 4 次才 cancelled → needs_input。
		{"permission-cancel-ack", "needs_input", true},
		{"permission-reject-once", "completed", true},
		{"permission-reject-once", "completed", false},
		{"permission-safe-shell", "completed", true},
		{"permission-read-allow", "completed", true},
		{"permission-read-allow", "completed", false},
		{"stop-max-tokens", "failed", false},
		{"stop-refusal", "failed", false},
		{"stop-missing", "failed", false},
		{"no-close", "completed", true},
	} {
		t.Run(fmt.Sprintf("%s-readonly-%t", tc.mode, tc.readOnly), func(t *testing.T) {
			name := fmt.Sprintf("acp-%s-%t", tc.mode, tc.readOnly)
			home, store, r := makeACPTestRun(t, tc.mode, name, &protocol.Execution{
				Runtime: "acp", ModelID: "provider-a/glm-5.4", Reasoning: "high", Mode: "plan",
			}, tc.readOnly)
			if err := ExecuteRun(home, r.Request.DispatchID); err != nil {
				t.Fatal(err)
			}
			got, err := store.Read(r.Request.DispatchID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Event.Event != tc.wantEvent {
				t.Fatalf("mode=%s got=%s want=%s summary=%s", tc.mode, got.Event.Event, tc.wantEvent, got.Event.Summary)
			}
			if strings.HasPrefix(tc.mode, "stop-") && (got.Event.Verdict() == "pass" || !strings.Contains(got.Event.Summary, "ACP 回合异常结束")) {
				t.Fatalf("abnormal stop cannot pass: %+v", got.Event)
			}
			if tc.mode == "permission-cancel-ack" && (got.Event.NeedsInputReason == "" || got.Event.Facts.TerminationPending || !strings.Contains(got.Event.NeedsInputReason, "Run tests")) {
				t.Fatalf("permission rejection should close promptly as needs_input: %+v", got.Event)
			}
			if tc.mode == "permission-reject-once" && (got.Event.NeedsInputReason != "" || !strings.Contains(got.Event.Summary, "continued after reject_once")) {
				t.Fatalf("reject_once must let the turn continue instead of stalling: %+v", got.Event)
			}
			if tc.mode == "permission-safe-shell" && (got.Event.NeedsInputReason != "" || !strings.Contains(got.Event.Summary, "safe shell allowed in readOnly") || got.Event.ToolSummary["execute"] != 1) {
				t.Fatalf("read-only safe shell command should be allowed via toolCallId metadata: %+v", got.Event)
			}
			if tc.mode == "permission-read-allow" && (got.Event.ToolSummary["read"] != 1 || !strings.Contains(got.Event.Summary, "read-only review finished")) {
				t.Fatalf("allow_once read should continue the turn independent of read_only: %+v", got.Event)
			}
		})
	}
}

func TestACPCancelAckAndUnconfirmedGrace(t *testing.T) {
	origGrace := acpCancelGrace
	origClean := acpCleanupGrace
	acpCancelGrace = 300 * time.Millisecond
	acpCleanupGrace = 200 * time.Millisecond
	t.Cleanup(func() { acpCancelGrace, acpCleanupGrace = origGrace, origClean })

	// 1. 收到 cancel 回执 → cancelled
	home, store, r := makeACPTestRun(t, "cancel-ack", "acp-cancel-ok", nil, false)
	go func() {
		time.Sleep(250 * time.Millisecond)
		_ = AtomicWrite(filepath.Join(home, "runs", r.Request.DispatchID+".cancel"), []byte("cancel\n"), 0600)
	}()
	if err := ExecuteRun(home, r.Request.DispatchID); err != nil {
		t.Fatal(err)
	}
	got, _ := store.Read(r.Request.DispatchID)
	if got.Event.Event != "cancelled" || got.Event.Facts.TerminationPending {
		t.Fatalf("expected clean cancelled, got %+v", got.Event)
	}

	// 2. 服务端无回执 → unknown + termination_pending
	home2, store2, r2 := makeACPTestRun(t, "hang-cancel", "acp-cancel-hang", nil, false)
	go func() {
		time.Sleep(250 * time.Millisecond)
		_ = AtomicWrite(filepath.Join(home2, "runs", r2.Request.DispatchID+".cancel"), []byte("cancel\n"), 0600)
	}()
	if err := ExecuteRun(home2, r2.Request.DispatchID); err != nil {
		t.Fatal(err)
	}
	got2, _ := store2.Read(r2.Request.DispatchID)
	if !got2.Event.Facts.TerminationPending || got2.Event.Event != "unknown" {
		t.Fatalf("expected unknown+termination_pending, got %+v", got2.Event)
	}
}

func TestCancelAndUpgradeDrainDoNotDeadlockOnExitedUnknownOrWaiting(t *testing.T) {
	home := t.TempDir()
	w, err := New(home, defaults.WorkerConfig{HostID: "w1", ProjectsRoot: t.TempDir()}, "dev", false)
	if err != nil {
		t.Fatal(err)
	}
	var emitted []protocol.Envelope
	w.SetEmitter(func(env protocol.Envelope) { emitted = append(emitted, env) })
	rUnknown := Run{
		Stage:     "finished",
		RunnerPID: 0,
		Request:   protocol.TaskDispatch{DispatchID: "unk-1", TaskID: "t1", ProjectID: "demo", Mode: "background"},
		Event: protocol.TaskEvent{
			DispatchID: "unk-1",
			Event:      "unknown",
			Facts:      protocol.RunFacts{Mode: "background", ProcessAlive: false, TerminationPending: true},
		},
	}
	rWaiting := Run{
		Stage:     "finished",
		RunnerPID: 0,
		Request:   protocol.TaskDispatch{DispatchID: "wait-1", TaskID: "t2", ProjectID: "demo", Mode: "background"},
		Event: protocol.TaskEvent{
			DispatchID: "wait-1",
			Event:      "needs_input",
			Facts:      protocol.RunFacts{Mode: "background", ProcessAlive: false},
		},
	}
	if err := w.Store.Create(&rUnknown); err != nil {
		t.Fatal(err)
	}
	if err := w.Store.Create(&rWaiting); err != nil {
		t.Fatal(err)
	}
	// Cancel 已退出的 unknown/termination_pending 记录 -> cancelled，清除 termination_pending 并通知 control。
	res, err := w.Cancel("unk-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Event != "cancelled" || res.State != protocol.StateCancelled || res.TerminationPending {
		t.Fatalf("unexpected cancel response: %+v", res)
	}
	saved, err := w.Store.Read("unk-1")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Event.Event != "cancelled" || saved.Event.Facts.TerminationPending || saved.Stage != "finished" {
		t.Fatalf("unexpected saved state: %+v", saved)
	}
	if len(emitted) != 1 || emitted[0].Type != "task.event" {
		t.Fatalf("expected task.event emission, got %+v", emitted)
	}
}

func TestACPProbeEntryAndReload(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DIST_AGENT_ACP_TEST_MODE", "normal")
	cfgPath := filepath.Join(home, "worker.yaml")
	cfgYAML := fmt.Sprintf("host_id: w1\ncontrol_ws_url: ws://127.0.0.1:7700/v1/ws\nauth_token: tok\nprojects_root: %s\noverrides:\n  agent_templates:\n    z-cli:\n      runtime: acp\n      cmd: [%q, %q]\n    dsh:\n      runtime: dsh\n      transport: acp\n      cmd: [%q, %q]\n    antigravity-cli:\n      runtime: agy\n      transport: acp\n      cmd: [%q, %q]\n", proj, exe, "-test.run=^TestACPHelperProcess$", exe, "-test.run=^TestACPHelperProcess$", exe, "-test.run=^TestACPHelperProcess$")
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := defaults.LoadWorker(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	w, err := New(home, cfg, "dev", false)
	if err != nil {
		t.Fatal(err)
	}
	w.ConfigPath = cfgPath
	res, err := w.ProbeEntry(context.Background(), protocol.EntryProbeRequest{Agent: "z-cli", Level: "session"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "available" || len(res.Models) != 2 {
		t.Fatalf("unexpected probe result: %+v", res)
	}
	for agent, family := range map[string]string{"dsh": "dsh", "antigravity-cli": "agy"} {
		probe, err := w.ProbeEntry(context.Background(), protocol.EntryProbeRequest{Agent: agent, Level: "session"})
		if err != nil || probe.Status != "available" || probe.Runtime != family || len(probe.Models) != 2 {
			t.Fatalf("%s ACP probe should retain runtime family %q and discover models: %+v err=%v", agent, family, probe, err)
		}
		info := entryInfo(agent, w.agents[agent])
		if info.Runtime != family || !slices.Contains(info.Capabilities, "acp") {
			t.Fatalf("%s entry must advertise family and ACP independently: %+v", agent, info)
		}
	}
	// ReloadEntries with broken YAML preserves old template.
	if err := os.WriteFile(cfgPath, []byte("invalid: [yaml"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.ReloadEntries(); err == nil {
		t.Fatal("expected reload error on invalid yaml")
	}
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0600); err != nil {
		t.Fatal(err)
	}
	entries, _, err := w.ReloadEntries()
	if err != nil || entries["z-cli"].Runtime != "acp" {
		t.Fatalf("reload failed: entries=%+v err=%v", entries, err)
	}
	if got := entryInfo("z-cli", defaults.AgentTemplate{Runtime: "acp", Cmd: []string{"z-cli", "acp"}}).Kind; got != "harness" {
		t.Fatalf("expected builtin z-cli kind=harness, got %q", got)
	}
	if got := entryInfo("glm-max", defaults.AgentTemplate{Runtime: "dsh", Cmd: []string{"dsh"}}).Kind; got != "alias" {
		t.Fatalf("expected custom alias glm-max kind=alias, got %q", got)
	}
}

func TestClassifyFailureAndExtendControlFile(t *testing.T) {
	// R12: 显式误报反例与 HTTP 正例
	for _, tc := range []struct {
		text, want string
	}{
		{"generate case #429 failed assertion", "business_or_test_failed"},
		{"TestTimeout failed: expected 1 got 2", "business_or_test_failed"},
		{"HTTP 429 Too Many Requests", "quota_exceeded"},
		{"status code: 503 service unavailable", "network_error"},
		{"dial tcp 10.0.0.1:443: i/o timeout", "network_error"},
		{"permission denied opening file", "tool_error"},
	} {
		if got := classifyFailure(tc.text); got != tc.want {
			t.Fatalf("classifyFailure(%q) = %s, want %s", tc.text, got, tc.want)
		}
	}

	// Extend idempotency and revision conflict.
	home := t.TempDir()
	store := Store{Home: home}
	now := time.Now().UTC()
	r := Run{
		StartedAt:        now,
		DeadlineAt:       now.Add(10 * time.Second),
		DeadlineRevision: 1,
		Request:          protocol.TaskDispatch{DispatchID: "ext-1", TaskID: "t1", ProjectID: "demo", Mode: "background"},
		Event:            protocol.TaskEvent{DispatchID: "ext-1", Event: "started"},
	}
	if err := store.Create(&r); err != nil {
		t.Fatal(err)
	}
	op := protocol.ExtendRequest{DispatchID: "ext-1", OperationID: "op-1", ExpectedRevision: 1, AddSec: 30}
	if err := WriteJSON(filepath.Join(home, "runs", "ext-1.ctrl.op-1.json"), op); err != nil {
		t.Fatal(err)
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	if !processExtendRequests(home, "ext-1", store, &r, timer, false) {
		t.Fatal("expected extend to apply")
	}
	if r.DeadlineRevision != 2 {
		t.Fatalf("expected revision 2, got %d", r.DeadlineRevision)
	}
	// Duplicate operation_id returns original result without double-extending.
	if err := WriteJSON(filepath.Join(home, "runs", "ext-1.ctrl.op-1.json"), op); err != nil {
		t.Fatal(err)
	}
	if processExtendRequests(home, "ext-1", store, &r, timer, false) {
		t.Fatal("duplicate op must not double extend")
	}
	if r.DeadlineRevision != 2 {
		t.Fatalf("revision changed on duplicate op: %d", r.DeadlineRevision)
	}
	// Stale revision rejected.
	op2 := protocol.ExtendRequest{DispatchID: "ext-1", OperationID: "op-2", ExpectedRevision: 1, AddSec: 30}
	if err := WriteJSON(filepath.Join(home, "runs", "ext-1.ctrl.op-2.json"), op2); err != nil {
		t.Fatal(err)
	}
	if processExtendRequests(home, "ext-1", store, &r, timer, false) {
		t.Fatal("stale revision must be rejected")
	}
	if !r.AppliedOps["op-2"].OK && r.AppliedOps["op-2"].Error == "" {
		t.Fatal("expected error stored in applied op")
	}
}

func TestEntryInfoResumeProbeAndSyncItemDigests(t *testing.T) {
	// R11: 缺 ResumeCmd 可执行文件时仅禁续接，不隐藏新单入口。
	info := entryInfo("custom-tool", defaults.AgentTemplate{
		Cmd:       []string{"sh"},
		ResumeCmd: []string{"/definitely-missing-resume-bin-xyz"},
		Runtime:   "custom",
	})
	if info.Resume {
		t.Fatal("expected Resume=false when resume binary missing")
	}

	// R14: 逐项资源摘要。
	home := t.TempDir()
	skillDir := filepath.Join(home, "synced", "dev", "skills", "skill-a")
	if err := os.MkdirAll(skillDir, 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(home, "synced", "dev", "AGENTS.md"), []byte("rules"), 0600)
	_ = os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("v1"), 0600)
	d1 := syncItemDigests(home, "dev")
	if d1["rules:AGENTS.md"] == "" || d1["skill:skill-a"] == "" {
		t.Fatalf("missing item digests: %+v", d1)
	}
	// Adding unrelated skill-b does not alter skill-a digest.
	skillB := filepath.Join(home, "synced", "dev", "skills", "skill-b")
	_ = os.MkdirAll(skillB, 0700)
	_ = os.WriteFile(filepath.Join(skillB, "SKILL.md"), []byte("b1"), 0600)
	d2 := syncItemDigests(home, "dev")
	if d1["skill:skill-a"] != d2["skill:skill-a"] || d1["rules:AGENTS.md"] != d2["rules:AGENTS.md"] {
		t.Fatal("unrelated skill changed selected item digests")
	}
}

func TestACPGroupedOptionsAndModelResolution(t *testing.T) {
	raw := json.RawMessage(`[
		{
			"id": "model",
			"category": "model",
			"currentValue": "[\"axonhub\",\"glm-5.4\"]",
			"options": [
				{
					"group": "axonhub",
					"name": "axonhub",
					"options": [
						{"value": "[\"axonhub\",\"glm-5.4\"]", "name": "GLM-5.4"},
						{"value": "[\"axonhub\",\"deepseek-v4.1-flash\"]", "name": "DeepSeek V4.1 Flash"}
					]
				}
			]
		}
	]`)
	opts := parseACPConfigOptions(raw)
	if len(opts) != 1 || len(opts[0].Options) != 2 {
		t.Fatalf("unexpected grouped options: %+v", opts)
	}
	if opts[0].Options[0].Group != "axonhub" || opts[0].Options[0].GroupName != "axonhub" {
		t.Fatalf("group metadata lost: %+v", opts[0].Options[0])
	}
	m := parseACPModelOption(opts[0].Options[0], opts[0].CurrentValue, []string{"low", "high", "max"})
	if m.Provider != "axonhub" || m.ID != "glm-5.4" || !m.IsDefault {
		t.Fatalf("unexpected parsed model: %+v", m)
	}
	resolved, _, ok := resolveACPModelChoice(opts[0], "axonhub", "glm-5.4", "max")
	if !ok || resolved != `["axonhub","glm-5.4"]` {
		t.Fatalf("dsh pair resolve failed: ok=%v resolved=%q", ok, resolved)
	}
	agyOpt := protocol.ACPConfigOption{
		ID: "model", Category: "model", CurrentValue: "gemini-4-neon",
		Options: []protocol.ACPConfigOptionValue{{Value: "gemini-4-neon", Name: "Gemini Neon"}},
	}
	agyResolved, agyEffort, ok := resolveACPModelChoice(agyOpt, "", "gemini-4-neon-high", "")
	if !ok || agyResolved != "gemini-4-neon" || agyEffort != "high" {
		t.Fatalf("agy suffix resolve failed: ok=%v model=%q effort=%q", ok, agyResolved, agyEffort)
	}
	if defaults.ACPMode("antigravity-cli", "agy", true) != "plan" || defaults.ACPMode("agy-alias", "agy", false) != "accept-edits" || defaults.ACPMode("dsh-alias", "dsh", true) != "" {
		t.Fatal("unexpected defaultACPMode mapping")
	}
}

func TestACPStageTimeoutIsClassifiedAsRuntimeTimeout(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	summary, category, reason := acpStageFailure(ctx, "ACP 初始化", context.DeadlineExceeded)
	if summary != "ACP 初始化超过任务时限" || category != "runtime_crash" || reason != "timeout" {
		t.Fatalf("unexpected timeout classification: %q %q %q", summary, category, reason)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	summary, category, reason = acpStageFailure(ctx2, "ACP 初始化", errors.New("permission denied"))
	if summary != "permission denied" || category != "tool_error" || reason != "" {
		t.Fatalf("unexpected non-timeout classification: %q %q %q", summary, category, reason)
	}
}

func TestACPTransportOnlyUsesConfiguredACPAdapters(t *testing.T) {
	templates := defaults.DefaultAgentTemplates()
	for _, name := range []string{"dsh", "antigravity-cli", "z-cli", "codebuddy"} {
		if !isACPTransport(name, templates[name]) {
			t.Fatalf("%s default should use ACP transport", name)
		}
	}
	if agentRuntimeKind("dsh", templates["dsh"]) != "dsh" || agentRuntimeKind("antigravity-cli", templates["antigravity-cli"]) != "agy" {
		t.Fatal("DSH and Antigravity runtime families must remain distinct from transport")
	}
	if templates["dsh"].Runtime != "dsh" || templates["dsh"].Transport != "acp" || !reflect.DeepEqual(templates["dsh"].Cmd, []string{"dsh", "--profile", "acp"}) {
		t.Fatalf("unexpected DSH ACP template: %+v", templates["dsh"])
	}
	if templates["antigravity-cli"].Runtime != "agy" || templates["antigravity-cli"].Transport != "acp" || !reflect.DeepEqual(templates["antigravity-cli"].Cmd, []string{"agy", "acp", "--sandbox"}) {
		t.Fatalf("unexpected AGY ACP template: %+v", templates["antigravity-cli"])
	}
	for _, name := range []string{"dsh", "antigravity-cli", "z-cli", "codebuddy"} {
		entry := entryInfo(name, templates[name])
		if entry.Runtime != agentRuntimeKind(name, templates[name]) || !slices.Contains(entry.Capabilities, "acp") || !entry.Resume {
			t.Fatalf("entry should expose ACP and defer resume capability validation to session initialization: %+v", entry)
		}
	}
	if !isACPTransport("legacy-custom", defaults.AgentTemplate{Runtime: "acp", Cmd: []string{"custom-acp"}}) {
		t.Fatal("legacy explicit ACP runtime should remain extensible")
	}
	if !isACPTransport("custom-acp", defaults.AgentTemplate{Runtime: "acp", Cmd: []string{"custom", "--acp"}}) {
		t.Fatal("explicit ACP runtime should remain extensible")
	}

	if isACPTransport("codex-cli", templates["codex-cli"]) {
		t.Fatal("Codex must keep exec JSON")
	}
}

func TestDSHACPPermissionPatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("DSH --dump-config 测试桩依赖 POSIX shell")
	}
	home := t.TempDir()
	proj := t.TempDir()
	dshTrace := filepath.Join(home, "dsh-args.txt")
	dshExe := filepath.Join(home, "dsh")
	dshScript := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"" + dshTrace + "\"\ncat <<'YAML'\n- id: example-external-plugin\n  name: '@example/plugin'\nYAML\n"
	if err := os.WriteFile(dshExe, []byte(dshScript), 0700); err != nil {
		t.Fatal(err)
	}
	out, err := prepareRuntime(home, "dev", "dsh", "new", proj, map[string]string{
		"dispatch_id": "dsh-default", "read_only": "true", "executable": dshExe, "runtime": "dsh", "transport": "acp",
	}, &protocol.Execution{Runtime: "dsh", Transport: "acp", Assets: &protocol.Assets{}})
	if err != nil {
		t.Fatalf("prepareRuntime default DSH failed: %v", err)
	}
	if len(out.Args) != 2 || out.Args[0] != "--patch" {
		t.Fatalf("unexpected DSH runtime args: %v", out.Args)
	}
	patch, err := os.ReadFile(out.Args[1])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(patch), "defaultPreset: read-only") || !regexp.MustCompile(`read-only:\s+approval: never\s+sandbox: read-only`).Match(patch) {
		t.Fatalf("DSH ACP read-only mode must be injected through the permission preset:\n%s", patch)
	}
	if !strings.Contains(string(patch), "mode: read-only") || !strings.Contains(string(patch), "policy: never") {
		t.Fatalf("DSH ACP must combine a read-only sandbox with non-interactive approval handling:\n%s", patch)
	}
	trace, err := os.ReadFile(dshTrace)
	if err != nil || !strings.Contains(string(trace), "--profile acp --dump-config") {
		t.Fatalf("DSH ACP resource patch must inspect the ACP profile config, args=%q err=%v", trace, err)
	}
	writeOut, err := prepareRuntime(home, "dev", "dsh", "new", proj, map[string]string{
		"dispatch_id": "dsh-acp-write", "read_only": "false", "executable": dshExe, "runtime": "dsh", "transport": "acp",
	}, &protocol.Execution{Runtime: "dsh", Transport: "acp", Assets: &protocol.Assets{}})
	if err != nil {
		t.Fatalf("prepareRuntime writable DSH ACP failed: %v", err)
	}
	writePatch, err := os.ReadFile(writeOut.Args[1])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(writePatch), "defaultPreset: workspace-write") || !regexp.MustCompile(`workspace-write:\s+approval: never\s+sandbox: workspace-write`).Match(writePatch) {
		t.Fatalf("DSH ACP write mode must remain workspace-scoped:\n%s", writePatch)
	}
}

func TestAGYACPWithoutLegacySettings(t *testing.T) {
	home, proj := t.TempDir(), t.TempDir()
	agy, err := prepareRuntime(home, "dev", "antigravity-cli", "new", proj, map[string]string{
		"dispatch_id": "agy-acp", "read_only": "true", "executable": "agy", "runtime": "agy", "transport": "acp",
	}, nil)
	if err != nil || !slices.Equal(agy.Args, []string{"--include-default-customizations=true"}) || agy.PromptPrefix != "" {
		t.Fatalf("unexpected AGY ACP runtime injection: %+v err=%v", agy, err)
	}
	if _, err := os.Stat(filepath.Join(home, "runtime", "runs", "agy-acp", "runtime-settings.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("AGY ACP must not create legacy settings file, err=%v", err)
	}
}

func TestCodexAppServerHelper(t *testing.T) {
	if os.Getenv("DIST_AGENT_CODEX_PROBE_HELPER") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			fmt.Fprintf(os.Stdout, `{"id":%s,"result":{"userAgent":"codex-test/1.0"}}`+"\n", req.ID)
			fmt.Fprintln(os.Stdout, `{"method":"remoteControl/status/changed","params":{"status":"disabled"}}`)
		case "model/list":
			fmt.Fprintf(os.Stdout, `{"id":%s,"result":{"data":[{"id":"gpt-6.3-astra","displayName":"GPT-6.3 Astra","isDefault":true,"supportedReasoningEfforts":[{"reasoningEffort":"low"},{"reasoningEffort":"ultra"}]},{"model":"gpt-6.2-sol","name":"GPT-6.2 Sol","isDefault":false,"supportedReasoningEfforts":["high"]}]}}`+"\n", req.ID)
		}
	}
	os.Exit(0)
}

func TestProbeCodexModels(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DIST_AGENT_CODEX_PROBE_HELPER", "1")
	res := protocol.EntryProbeResult{HostID: "w1", Agent: "codex-cli", Runtime: "codex", Level: "session"}
	if err := probeCodexModels(context.Background(), []string{exe, "-test.run=^TestCodexAppServerHelper$"}, t.TempDir(), &res); err != nil {
		t.Fatalf("probeCodexModels failed: %v", err)
	}
	if len(res.Models) != 2 {
		t.Fatalf("expected 2 models, got %+v", res.Models)
	}
	if res.Models[0].ID != "gpt-6.3-astra" || !res.Models[0].IsDefault || strings.Join(res.Models[0].Reasoning, ",") != "low,ultra" {
		t.Fatalf("unexpected first model: %+v", res.Models[0])
	}
	if res.Models[1].ID != "gpt-6.2-sol" || res.Models[1].IsDefault || strings.Join(res.Models[1].Reasoning, ",") != "high" {
		t.Fatalf("unexpected second model: %+v", res.Models[1])
	}
}

func TestACPPermissionEngineAndDynamicMode(t *testing.T) {
	// 1. 只读模式下关联 toolCallId 元数据：CodeBuddy 的 Bash(ls -la) 应放行，危险或写命令回 reject_once。
	state := &acpSessionState{
		sessionID:    "sess-cb",
		readOnly:     true,
		permissionCh: make(chan struct{}, 1),
	}
	state.handleUpdate(json.RawMessage(`{
		"update": {
			"sessionUpdate": "tool_call",
			"toolCallId": "tc-ls",
			"kind": "execute",
			"title": "List files",
			"rawInput": {"command": "ls -la /tmp/demo"},
			"_meta": {"codebuddy.ai/toolName": "Bash"}
		}
	}`))
	res := state.permission(json.RawMessage(`{
		"sessionId": "sess-cb",
		"toolCall": {"toolCallId": "tc-ls"},
		"options": [
			{"optionId": "allow_once", "kind": "allow_once"},
			{"optionId": "reject", "kind": "reject_once"}
		]
	}`))
	outcome := res["outcome"].(map[string]string)
	if outcome["outcome"] != "selected" || outcome["optionId"] != "allow_once" {
		t.Fatalf("expected safe ls -la allowed in readOnly, got %+v", res)
	}

	// 重定向或管道命令必须拒绝并优先回 reject_once（不立刻 abort）。
	resPipe := state.permission(json.RawMessage(`{
		"sessionId": "sess-cb",
		"toolCall": {"toolCallId": "tc-bad", "kind": "execute", "rawInput": {"command": "echo hi > out.txt"}, "_meta": {"codebuddy.ai/toolName": "Bash"}},
		"options": [
			{"optionId": "allow_once", "kind": "allow_once"},
			{"optionId": "reject", "kind": "reject_once"}
		]
	}`))
	outcomePipe := resPipe["outcome"].(map[string]string)
	if outcomePipe["outcome"] != "selected" || outcomePipe["optionId"] != "reject" {
		t.Fatalf("expected redirect command to receive reject_once, got %+v", resPipe)
	}
	if state.permDenied != "" {
		t.Fatalf("expected reject_once not to abort immediately on first rejection, permDenied=%q", state.permDenied)
	}

	// 累计拒绝超过上限后才触发 abort。
	for range acpMaxRejectBeforeAbort {
		state.permission(json.RawMessage(`{
			"sessionId": "sess-cb",
			"toolCall": {"toolCallId": "tc-bad2", "kind": "execute", "rawInput": {"command": "rm -rf /tmp/foo"}},
			"options": [{"optionId": "reject", "kind": "reject_once"}]
		}`))
	}
	if state.permDenied == "" || !strings.Contains(state.permDenied, "rm -rf") {
		t.Fatalf("expected permDenied to contain descriptive command after threshold, got %q", state.permDenied)
	}

	// 2. 可写模式下非高危命令放行，高危命令（git push / rm -rf /）拒绝。
	rw := &acpSessionState{sessionID: "sess-rw", readOnly: false, permissionCh: make(chan struct{}, 1)}
	okWrite := rw.permission(json.RawMessage(`{
		"sessionId": "sess-rw",
		"toolCall": {"toolCallId": "tc-test", "kind": "execute", "rawInput": {"command": "go test ./..."}},
		"options": [{"optionId": "allow", "kind": "allow_once"}, {"optionId": "reject", "kind": "reject_once"}]
	}`))
	if okWrite["outcome"].(map[string]string)["optionId"] != "allow" {
		t.Fatalf("expected non-dangerous write command allowed, got %+v", okWrite)
	}
	denyPush := rw.permission(json.RawMessage(`{
		"sessionId": "sess-rw",
		"toolCall": {"toolCallId": "tc-push", "kind": "execute", "rawInput": {"command": "git push origin main"}},
		"options": [{"optionId": "allow", "kind": "allow_once"}, {"optionId": "reject", "kind": "reject_once"}]
	}`))
	if denyPush["outcome"].(map[string]string)["optionId"] != "reject" {
		t.Fatalf("expected git push rejected, got %+v", denyPush)
	}

	// 3. 动态模式协商。
	cbOpt := protocol.ACPConfigOption{ID: "mode", Category: "mode", Options: []protocol.ACPConfigOptionValue{
		{Value: "default"}, {Value: "acceptEdits"}, {Value: "plan"}, {Value: "dontAsk"},
	}}
	if got := resolveACPMode("codebuddy", "acp", true, "", cbOpt); got != "plan" {
		t.Fatalf("codebuddy readOnly expected plan, got %q", got)
	}
	if got := resolveACPMode("codebuddy", "acp", false, "", cbOpt); got != "acceptEdits" {
		t.Fatalf("codebuddy write expected acceptEdits, got %q", got)
	}
	zOpt := protocol.ACPConfigOption{ID: "mode", Category: "mode", Options: []protocol.ACPConfigOptionValue{
		{Value: "guarded"}, {Value: "plan"}, {Value: "build"},
	}}
	if got := resolveACPMode("z-cli", "acp", false, "", zOpt); got != "build" {
		t.Fatalf("z-cli write expected build, got %q", got)
	}
	if got := resolveACPMode("dsh", "dsh", true, "", zOpt); got != "" {
		t.Fatalf("dsh should return empty mode, got %q", got)
	}
}
