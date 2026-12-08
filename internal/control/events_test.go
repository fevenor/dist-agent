package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"dist-agent/internal/protocol"
)

func onlineRemote(s *Control) {
	s.mu.Lock()
	s.hosts["remote"] = HostView{State: protocol.HostOnline}
	s.mu.Unlock()
}

func transitionEvents(s *Control) []TaskTransitionEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]TaskTransitionEvent{}, s.taskEvents...)
}

func decodeEvents(t *testing.T, w *httptest.ResponseRecorder) (int64, []map[string]any) {
	t.Helper()
	var body struct {
		LatestSeq int64            `json:"latest_seq"`
		Events    []map[string]any `json:"events"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Events == nil {
		t.Fatalf("events 必须是数组: %s", w.Body.String())
	}
	return body.LatestSeq, body.Events
}

func TestHelloBackfillNeverProducesTransitionEvents(t *testing.T) {
	s := testControl(t)
	onlineRemote(s)
	q := protocol.TaskDispatch{DispatchID: "d-history", TaskID: "t-history", ProjectID: "demo", Mode: "background", OwnerSessionID: "owner-history"}
	hello := protocol.HostHello{ProtocolVersion: protocol.ProtocolVersion, HostID: "remote", OS: "linux", Arch: "amd64", DaemonVersion: "dev", ActiveRuns: []protocol.ActiveRun{{DispatchID: q.DispatchID, TaskID: q.TaskID, ProjectID: "demo", Mode: "background", Request: &q, Result: &protocol.TaskEvent{DispatchID: q.DispatchID, Event: "completed", Summary: "历史结果"}, LastEvent: "completed"}}}
	// RecentRuns：已归档任务的回填同样属于历史。
	archived := protocol.TaskDispatch{DispatchID: "d-archived", TaskID: "t-archived", ProjectID: "demo", Mode: "background", OwnerSessionID: "owner-archived"}
	hello.RecentRuns = []protocol.ActiveRun{{DispatchID: archived.DispatchID, TaskID: archived.TaskID, ProjectID: "demo", Mode: "background", Request: &archived, Result: &protocol.TaskEvent{DispatchID: archived.DispatchID, Event: "failed", Summary: "归档结果"}, LastEvent: "failed", UpdatedAt: time.Now().UTC()}}
	if err := s.hello(hello, nil); err != nil {
		t.Fatal(err)
	}
	// 重连与周期 hello 重复回填同样不产生事件。
	if err := s.hello(hello, nil); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	task, recorded := s.tasks[q.DispatchID]
	archivedTask, archivedRecorded := s.tasks[archived.DispatchID]
	seq, kept := s.eventSeq, len(s.taskEvents)
	s.mu.Unlock()
	if !recorded || task.State != protocol.StateCompleted {
		t.Fatal("历史回填未重建任务", task.State, recorded)
	}
	if !archivedRecorded || archivedTask.State != protocol.StateFailed {
		t.Fatal("归档回填未重建任务", archivedTask.State, archivedRecorded)
	}
	if seq != 0 || kept != 0 {
		t.Fatal("历史回填产生了事件", seq, kept)
	}
	w := apiTest(t, s, "GET", "/local/events?since=0&timeout_sec=0", nil)
	if latest, events := decodeEvents(t, w); w.Code != 200 || latest != 0 || len(events) != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestLiveTransitionProducesExactlyOneCompleteEvent(t *testing.T) {
	s := testControl(t)
	onlineRemote(s)
	q := protocol.TaskDispatch{DispatchID: "d-live", TaskID: "t-live", ProjectID: "demo", Mode: "background", OwnerSessionID: "owner-live", WorkflowID: "wf-live", Title: "门禁实现", Phase: "implement", Role: "implementer", VCSAndScope: protocol.VCSAndScope{AllowedWritePaths: []string{"backend/**"}}}
	s.mu.Lock()
	s.recordLocked("remote", q, protocol.TaskEvent{DispatchID: q.DispatchID, Event: "accepted", SessionID: "agent-session"})
	running := len(s.taskEvents)
	s.recordLocked("remote", q, protocol.TaskEvent{DispatchID: q.DispatchID, Event: "completed", SessionID: "agent-session", Summary: "已实现", NewTreeHash: "tree-hash", ChangedFiles: []string{"backend/a.go", "README.md"}})
	s.recordLocked("remote", q, protocol.TaskEvent{DispatchID: q.DispatchID, Event: "completed", SessionID: "agent-session", Summary: "重复上报"})
	s.mu.Unlock()
	if running != 0 {
		t.Fatal("running 状态产生了事件", running)
	}
	events := transitionEvents(s)
	if len(events) != 1 {
		t.Fatal("running→completed 应恰好产生 1 条事件，重复状态不应再入队", events)
	}
	got := events[0]
	if got.UpdatedAt.IsZero() {
		t.Fatal("缺少 updated_at")
	}
	got.UpdatedAt = time.Time{}
	want := TaskTransitionEvent{Seq: 1, DispatchID: "d-live", OwnerSessionID: "owner-live", ProjectID: "demo", WorkflowID: "wf-live", Title: "门禁实现", Phase: "implement", Role: "implementer", State: "completed", Event: "completed", Summary: "已实现", NewTreeHash: "tree-hash", SessionID: "agent-session", OutOfScopeCount: 1}
	if got != want {
		t.Fatalf("事件字段不符:\n got %+v\nwant %+v", got, want)
	}
	// 字段固定输出：零值也不省略，保证消费端解析形状稳定。
	raw, _ := json.Marshal(TaskTransitionEvent{})
	for _, key := range []string{"seq", "dispatch_id", "owner_session_id", "project_id", "workflow_id", "title", "phase", "role", "state", "event", "summary", "new_tree_hash", "session_id", "needs_input_reason", "error_category", "out_of_scope_count", "updated_at"} {
		if !strings.Contains(string(raw), `"`+key+`":`) {
			t.Fatal("事件缺少固定字段", key, string(raw))
		}
	}
}

func TestAttentionStatesEmitEventsAndSummaryIsBounded(t *testing.T) {
	for _, tc := range []struct{ event, state string }{{"needs_input", "waiting_input"}, {"paused", "paused"}, {"failed", "failed"}, {"cancelled", "cancelled"}} {
		t.Run(tc.state, func(t *testing.T) {
			s := testControl(t)
			onlineRemote(s)
			q := protocol.TaskDispatch{DispatchID: "d-" + tc.state, TaskID: "t", ProjectID: "demo", Mode: "background", OwnerSessionID: "owner"}
			summary := strings.Repeat("中文摘要", 4000)
			s.mu.Lock()
			s.recordLocked("remote", q, protocol.TaskEvent{DispatchID: q.DispatchID, Event: "accepted"})
			s.recordLocked("remote", q, protocol.TaskEvent{DispatchID: q.DispatchID, Event: tc.event, Summary: summary, NeedsInputReason: "需要确认", ErrorCategory: "business_or_test_failed"})
			s.mu.Unlock()
			events := transitionEvents(s)
			if len(events) != 1 || events[0].State != tc.state || events[0].Event != tc.event || events[0].Seq != 1 {
				t.Fatal(events)
			}
			if len(events[0].Summary) > taskEventSummaryMaxBytes || !utf8.ValidString(events[0].Summary) || !strings.HasSuffix(events[0].Summary, "[内容超过上限，已截断]") || !strings.HasPrefix(events[0].Summary, "中文摘要") {
				t.Fatal("摘要未按 UTF-8 安全截断到 2 KiB", len(events[0].Summary))
			}
			if events[0].NeedsInputReason != "需要确认" || events[0].ErrorCategory != "business_or_test_failed" {
				t.Fatal(events[0])
			}
		})
	}
}

func TestTransitionEventRingBoundAndDedupLifetime(t *testing.T) {
	s := testControl(t)
	onlineRemote(s)
	s.mu.Lock()
	defer s.mu.Unlock()
	record := func(id, event string) {
		s.recordLocked("remote", protocol.TaskDispatch{DispatchID: id, TaskID: id, ProjectID: "demo", Mode: "background"}, protocol.TaskEvent{DispatchID: id, Event: event})
	}
	record("d-a", "completed")
	if s.eventSeq != 1 {
		t.Fatal(s.eventSeq)
	}
	// 模拟任务状态回退后再次进入同一状态。
	setRunning := func(id string) {
		task := s.tasks[id]
		task.State = protocol.StateRunning
		s.tasks[id] = task
	}
	// 同一 (dispatch_id, state) 在队列保留期内去重。
	setRunning("d-a")
	record("d-a", "completed")
	if s.eventSeq != 1 {
		t.Fatal("重复状态未被去重", s.eventSeq)
	}
	for i := 0; i < taskEventRingSize; i++ {
		record(fmt.Sprintf("d-%03d", i), "completed")
	}
	if len(s.taskEvents) != taskEventRingSize || s.eventSeq != taskEventRingSize+1 {
		t.Fatal("队列未限定在最近 200 条", len(s.taskEvents), s.eventSeq)
	}
	for i, event := range s.taskEvents {
		if want := int64(i + 2); event.Seq != want {
			t.Fatal("事件未按 seq 升序保留", i, event.Seq, want)
		}
	}
	// 原事件被淘汰后，同一状态再次发生视为新事件。
	setRunning("d-a")
	record("d-a", "completed")
	last := s.taskEvents[len(s.taskEvents)-1]
	if s.eventSeq != taskEventRingSize+2 || last.Seq != taskEventRingSize+2 || last.DispatchID != "d-a" || s.taskEvents[0].Seq != 3 {
		t.Fatal("淘汰后的去重生命周期错误", s.eventSeq, last)
	}
}

func TestEventsQueryParsing(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int64
		err  string
	}{{"", -1, ""}, {"-1", -1, ""}, {"0", 0, ""}, {"42", 42, ""}, {"abc", 0, "since 必须为整数"}, {"1.5", 0, "since 必须为整数"}, {"-2", 0, "since 必须为 -1 或非负整数"}} {
		got, err := parseEventsSince(tc.raw)
		if tc.err != "" {
			if err == nil || err.Error() != tc.err {
				t.Fatalf("since=%q: got %v want %q", tc.raw, err, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("since=%q: got %d %v want %d", tc.raw, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		raw  string
		want time.Duration
		err  string
	}{{"", 25 * time.Second, ""}, {"0", 0, ""}, {"7", 7 * time.Second, ""}, {"30", 30 * time.Second, ""}, {"31", 30 * time.Second, ""}, {"999", 30 * time.Second, ""}, {"x", 0, "timeout_sec 必须为整数"}, {"1.5", 0, "timeout_sec 必须为整数"}, {"-1", 0, "timeout_sec 不能为负数"}} {
		got, err := parseEventsTimeout(tc.raw)
		if tc.err != "" {
			if err == nil || err.Error() != tc.err {
				t.Fatalf("timeout_sec=%q: got %v want %q", tc.raw, err, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("timeout_sec=%q: got %v %v want %v", tc.raw, got, err, tc.want)
		}
	}
}

func TestLocalEventsWatermarkAheadAndValidation(t *testing.T) {
	s := testControl(t)
	onlineRemote(s)
	s.mu.Lock()
	s.recordLocked("remote", protocol.TaskDispatch{DispatchID: "d-1", TaskID: "d-1", ProjectID: "demo", Mode: "background", OwnerSessionID: "owner"}, protocol.TaskEvent{DispatchID: "d-1", Event: "completed", Summary: "完成"})
	s.mu.Unlock()
	// 无 since：立即同步水位，不重放历史事件。
	start := time.Now()
	w := apiTest(t, s, "GET", "/local/events", nil)
	if latest, events := decodeEvents(t, w); w.Code != 200 || latest != 1 || len(events) != 0 || time.Since(start) > time.Second {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = apiTest(t, s, "GET", "/local/events?since=-1&timeout_sec=25", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"events":[]`) {
		t.Fatal(w.Code, w.Body.String())
	}
	// 已有新事件时立即返回并按 seq 升序。
	w = apiTest(t, s, "GET", "/local/events?since=0&timeout_sec=25", nil)
	latest, events := decodeEvents(t, w)
	if w.Code != 200 || latest != 1 || len(events) != 1 || events[0]["dispatch_id"] != "d-1" || events[0]["summary"] != "完成" || events[0]["owner_session_id"] != "owner" || time.Since(start) > 2*time.Second {
		t.Fatal(w.Code, w.Body.String())
	}
	// since 超前（如 control 重启后序号回退）：不阻塞。
	start = time.Now()
	w = apiTest(t, s, "GET", "/local/events?since=99&timeout_sec=25", nil)
	if latest, events = decodeEvents(t, w); w.Code != 200 || latest != 1 || len(events) != 0 || time.Since(start) > time.Second {
		t.Fatal(w.Code, w.Body.String())
	}
	// timeout_sec=0 只查询当前事件，不等待。
	start = time.Now()
	w = apiTest(t, s, "GET", "/local/events?since=1&timeout_sec=0", nil)
	if latest, events = decodeEvents(t, w); w.Code != 200 || latest != 1 || len(events) != 0 || time.Since(start) > time.Second {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range []struct{ query, message string }{{"since=abc", "since 必须为整数"}, {"since=1.5", "since 必须为整数"}, {"since=-2", "since 必须为 -1 或非负整数"}, {"timeout_sec=x", "timeout_sec 必须为整数"}, {"timeout_sec=1.5", "timeout_sec 必须为整数"}, {"timeout_sec=-1", "timeout_sec 不能为负数"}} {
		if w = apiTest(t, s, "GET", "/local/events?"+tc.query, nil); w.Code != 400 || !strings.Contains(w.Body.String(), tc.message) {
			t.Fatal(tc.query, w.Code, w.Body.String())
		}
	}
}

func TestLocalEventsLongPollWakesTimeoutAndCancel(t *testing.T) {
	s := testControl(t)
	onlineRemote(s)
	s.mu.Lock()
	s.recordLocked("remote", protocol.TaskDispatch{DispatchID: "d-1", TaskID: "d-1", ProjectID: "demo", Mode: "background"}, protocol.TaskEvent{DispatchID: "d-1", Event: "completed"})
	s.mu.Unlock()

	// 无关广播不重置总时长，也不会把旧事件带回响应：超时返回空 events。
	start := time.Now()
	w := apiTest(t, s, "GET", "/local/events?since=1&timeout_sec=1", nil)
	if latest, events := decodeEvents(t, w); w.Code != 200 || latest != 1 || len(events) != 0 || time.Since(start) < 800*time.Millisecond || time.Since(start) > 3*time.Second {
		t.Fatal("超时未在约 1 秒返回空事件", w.Code, w.Body.String(), time.Since(start))
	}

	// 状态变更即时唤醒并返回新事件。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := httptest.NewRequest("GET", "/local/events?since=1&timeout_sec=5", nil).WithContext(ctx)
	r.RemoteAddr = "127.0.0.1:12345"
	recorder := httptest.NewRecorder()
	done := make(chan struct{})
	start = time.Now()
	go func() { defer close(done); s.LocalHandler().ServeHTTP(recorder, r) }()
	time.Sleep(100 * time.Millisecond)
	s.mu.Lock()
	s.recordLocked("remote", protocol.TaskDispatch{DispatchID: "d-2", TaskID: "d-2", ProjectID: "demo", Mode: "background", OwnerSessionID: "owner-2"}, protocol.TaskEvent{DispatchID: "d-2", Event: "needs_input", NeedsInputReason: "确认方案"})
	s.mu.Unlock()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("状态变更未唤醒长轮询")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatal("唤醒不及时", elapsed)
	}
	if recorder.Code != 200 {
		t.Fatal(recorder.Code, recorder.Body.String())
	}
	latest, events := decodeEvents(t, recorder)
	if latest != 2 || len(events) != 1 || events[0]["dispatch_id"] != "d-2" || events[0]["state"] != "waiting_input" || events[0]["needs_input_reason"] != "确认方案" {
		t.Fatal(recorder.Body.String())
	}

	// 客户端取消：不写响应。
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	r = httptest.NewRequest("GET", "/local/events?since=2&timeout_sec=5", nil).WithContext(ctx)
	r.RemoteAddr = "127.0.0.1:123"
	recorder = httptest.NewRecorder()
	done = make(chan struct{})
	go func() { defer close(done); s.LocalHandler().ServeHTTP(recorder, r) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case <-done:
		if recorder.Body.Len() != 0 {
			t.Fatal("取消请求仍写入响应", recorder.Body.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消请求未结束")
	}
}

func TestLocalEventsConcurrentPollersAndWriters(t *testing.T) {
	s := testControl(t)
	onlineRemote(s)
	const writers, perWriter, pollers = 4, 5, 8
	started := make(chan struct{})
	var wg sync.WaitGroup
	responses := make(chan *httptest.ResponseRecorder, pollers)
	for i := 0; i < pollers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := httptest.NewRequest("GET", "/local/events?since=0&timeout_sec=5", nil)
			r.RemoteAddr = "127.0.0.1:12345"
			w := httptest.NewRecorder()
			s.LocalHandler().ServeHTTP(w, r)
			responses <- w
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(started)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(writer int) {
			defer wg.Done()
			<-started
			for j := 0; j < perWriter; j++ {
				id := fmt.Sprintf("d-%d-%d", writer, j)
				s.mu.Lock()
				s.recordLocked("remote", protocol.TaskDispatch{DispatchID: id, TaskID: id, ProjectID: "demo", Mode: "background"}, protocol.TaskEvent{DispatchID: id, Event: "completed"})
				s.mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	close(responses)
	for w := range responses {
		latest, events := decodeEvents(t, w)
		previous := int64(0)
		for _, event := range events {
			seq, _ := event["seq"].(float64)
			if int64(seq) <= previous || w.Code != 200 {
				t.Fatalf("事件未按 seq 升序或响应异常: %d %s", w.Code, w.Body.String())
			}
			previous = int64(seq)
		}
		// 长轮询在首个新事件到达时即返回；水位与事件必须自洽（不小于最后一条事件的序号）。
		if len(events) == 0 {
			t.Fatalf("长轮询未被实时变更唤醒: %d %s", w.Code, w.Body.String())
		}
		if last, _ := events[len(events)-1]["seq"].(float64); latest < int64(last) || latest > writers*perWriter {
			t.Fatalf("水位与事件不一致: %d %s", w.Code, w.Body.String())
		}
	}
	if latest, events := decodeEvents(t, apiTest(t, s, "GET", "/local/events?since=0&timeout_sec=0", nil)); latest != writers*perWriter || len(events) != writers*perWriter {
		t.Fatal(latest, len(events))
	}
}

// backfillHello 构造工作机重连时的 host.hello：active_runs 携带任务原单与最新结果。
func backfillHello(q protocol.TaskDispatch, event protocol.TaskEvent) protocol.HostHello {
	return protocol.HostHello{ProtocolVersion: protocol.ProtocolVersion, HostID: "remote", OS: "linux", Arch: "amd64", DaemonVersion: "dev", ActiveRuns: []protocol.ActiveRun{{DispatchID: q.DispatchID, TaskID: q.TaskID, ProjectID: q.ProjectID, Mode: q.Mode, Request: &q, Result: &event, LastEvent: event.Event}}}
}

func TestReconnectBackfillAnnouncesTrackedTaskCompletion(t *testing.T) {
	s := testControl(t)
	onlineRemote(s)
	q := protocol.TaskDispatch{DispatchID: "d-reconnect", TaskID: "t-reconnect", ProjectID: "demo", Mode: "background", TargetHost: "remote", OwnerSessionID: "owner", WorkflowID: "wf-reconnect", Title: "门禁实现", Phase: "implement", Role: "implementer", VCSAndScope: protocol.VCSAndScope{AllowedWritePaths: []string{"backend/**"}}}
	p := &peer{pending: map[string]chan protocol.CommandResult{}}
	s.mu.Lock()
	s.recordLocked("remote", q, protocol.TaskEvent{DispatchID: q.DispatchID, Event: "accepted"})
	s.peers["remote"] = p
	s.mu.Unlock()
	// 主机失联：在途任务转为 unknown，长轮询仍在新等待。
	s.disconnected("remote", p)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := httptest.NewRequest("GET", "/local/events?since=0&timeout_sec=5", nil).WithContext(ctx)
	r.RemoteAddr = "127.0.0.1:12345"
	recorder := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); s.LocalHandler().ServeHTTP(recorder, r) }()
	time.Sleep(50 * time.Millisecond)
	if events := transitionEvents(s); len(events) != 0 {
		t.Fatal("失联本身不应产生事件", events)
	}
	// 断线期间任务完成：重连回填使已跟踪任务进入终态，必须产生恰好 1 条事件并唤醒等待方。
	result := protocol.TaskEvent{DispatchID: q.DispatchID, Event: "completed", SessionID: "agent-session", Summary: "断线期间完成", NewTreeHash: "tree-hash", ChangedFiles: []string{"backend/a.go", "README.md"}}
	if err := s.hello(backfillHello(q, result), nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("回填产生的终态未唤醒长轮询")
	}
	cancel()
	events := transitionEvents(s)
	if len(events) != 1 {
		t.Fatalf("应恰好产生 1 条事件，实际 %d: %+v", len(events), events)
	}
	got := events[0]
	if got.UpdatedAt.IsZero() {
		t.Fatal("缺少 updated_at")
	}
	got.UpdatedAt = time.Time{}
	want := TaskTransitionEvent{Seq: 1, DispatchID: "d-reconnect", OwnerSessionID: "owner", ProjectID: "demo", WorkflowID: "wf-reconnect", Title: "门禁实现", Phase: "implement", Role: "implementer", State: "completed", Event: "completed", Summary: "断线期间完成", NewTreeHash: "tree-hash", SessionID: "agent-session", OutOfScopeCount: 1}
	if got != want {
		t.Fatalf("事件字段不符:\n got %+v\nwant %+v", got, want)
	}
	if latest, list := decodeEvents(t, recorder); latest != 1 || len(list) != 1 || list[0]["dispatch_id"] != "d-reconnect" || list[0]["owner_session_id"] != "owner" {
		t.Fatal(recorder.Code, recorder.Body.String())
	}
	s.mu.Lock()
	state := s.tasks[q.DispatchID].State
	s.mu.Unlock()
	if state != protocol.StateCompleted {
		t.Fatal(state)
	}
}

func TestReplayedTaskEventAfterBackfillIsNotDuplicated(t *testing.T) {
	s := testControl(t)
	onlineRemote(s)
	q := protocol.TaskDispatch{DispatchID: "d-replay", TaskID: "t-replay", ProjectID: "demo", Mode: "background", TargetHost: "remote", OwnerSessionID: "owner"}
	s.mu.Lock()
	s.recordLocked("remote", q, protocol.TaskEvent{DispatchID: q.DispatchID, Event: "accepted"})
	s.mu.Unlock()
	if err := s.hello(backfillHello(q, protocol.TaskEvent{DispatchID: q.DispatchID, Event: "completed", Summary: "回填结果"}), nil); err != nil {
		t.Fatal(err)
	}
	if events := transitionEvents(s); len(events) != 1 {
		t.Fatal(events)
	}
	// Worker 重启后 Watch 循环会重放同一终态的实时 task.event：不重复入队，但任务视图照常更新。
	s.event("remote", nil, protocol.Message("task.event", "", protocol.TaskEvent{DispatchID: q.DispatchID, Event: "completed", Summary: "重放结果"}))
	if err := s.hello(backfillHello(q, protocol.TaskEvent{DispatchID: q.DispatchID, Event: "completed", Summary: "周期回填"}), nil); err != nil {
		t.Fatal(err)
	}
	events := transitionEvents(s)
	s.mu.Lock()
	summary := s.tasks[q.DispatchID].Event.Summary
	s.mu.Unlock()
	if len(events) != 1 || events[0].Summary != "回填结果" || summary != "周期回填" {
		t.Fatalf("回放或周期回填造成重复事件: %+v summary=%q", events, summary)
	}
}

func TestBackfillWithoutStateChangeEmitsNothing(t *testing.T) {
	s := testControl(t)
	onlineRemote(s)
	running := protocol.TaskDispatch{DispatchID: "d-running", TaskID: "t-running", ProjectID: "demo", Mode: "background", TargetHost: "remote", OwnerSessionID: "owner"}
	started := protocol.TaskEvent{DispatchID: running.DispatchID, Event: "started", Facts: protocol.RunFacts{Mode: "background", ProcessAlive: true}}
	s.mu.Lock()
	s.recordLocked("remote", running, protocol.TaskEvent{DispatchID: running.DispatchID, Event: "accepted"})
	s.mu.Unlock()
	// 仍在运行：周期 hello 重复回填同一状态不发事件。
	for i := 0; i < 2; i++ {
		if err := s.hello(backfillHello(running, started), nil); err != nil {
			t.Fatal(err)
		}
	}
	// 已是同一终态：实时事件发过一次后，回填同一终态不再发。
	waiting := protocol.TaskDispatch{DispatchID: "d-waiting", TaskID: "t-waiting", ProjectID: "demo", Mode: "background", TargetHost: "remote", OwnerSessionID: "owner"}
	s.mu.Lock()
	s.recordLocked("remote", waiting, protocol.TaskEvent{DispatchID: waiting.DispatchID, Event: "needs_input", NeedsInputReason: "确认方案"})
	s.mu.Unlock()
	if err := s.hello(backfillHello(waiting, protocol.TaskEvent{DispatchID: waiting.DispatchID, Event: "needs_input", NeedsInputReason: "确认方案"}), nil); err != nil {
		t.Fatal(err)
	}
	// 断线转 unknown 后重连恢复为此前已通报过的 waiting_input：环内去重，不重复唤醒。
	p := &peer{pending: map[string]chan protocol.CommandResult{}}
	s.mu.Lock()
	s.peers["remote"] = p
	s.mu.Unlock()
	s.disconnected("remote", p)
	if err := s.hello(backfillHello(waiting, protocol.TaskEvent{DispatchID: waiting.DispatchID, Event: "needs_input", NeedsInputReason: "确认方案"}), nil); err != nil {
		t.Fatal(err)
	}
	events := transitionEvents(s)
	if len(events) != 1 || events[0].DispatchID != "d-waiting" || events[0].State != "waiting_input" {
		t.Fatalf("状态未变的回填不应产生事件: %+v", events)
	}
}
