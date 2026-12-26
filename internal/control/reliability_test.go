package control

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func TestMissingPongDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		last := start
		attempts := 0
		monitorPongs(t.Context(), func(ctx context.Context) error {
			attempts++
			if attempts == 1 {
				return nil
			}
			<-ctx.Done()
			return ctx.Err()
		}, func(now time.Time) { last = now })
		if last.Sub(start) != 15*time.Second || time.Since(last) != 45*time.Second || attempts != 3 {
			t.Fatal(last.Sub(start), time.Since(last), attempts)
		}
	})
}

func TestHelloCacheAndDraining(t *testing.T) {
	s := testControl(t)
	s.projects["demo"] = defaults.Project{ID: "demo", PrimaryHost: "remote", MCPBackend: "none"}
	var calls atomic.Int32
	scriptedPeer(t, s, "remote", func(m protocol.Envelope) (any, string, bool) {
		if m.Type == "project.configure" {
			calls.Add(1)
		}
		if m.Type == "project.meta_pull" {
			return ProjectMeta{}, "", false
		}
		if m.Type == "task.dispatch" {
			var q protocol.TaskDispatch
			_ = json.Unmarshal(m.Payload, &q)
			return protocol.TaskEvent{DispatchID: q.DispatchID, Event: "accepted"}, "", false
		}
		return nil, "", false
	})
	poll(t, func() bool { return calls.Load() == 1 })
	s.backgroundWG.Wait()
	s.mu.Lock()
	p := s.peers["remote"]
	v := s.hosts["remote"]
	v.LastPongAt = time.Now()
	s.hosts["remote"] = v
	s.mu.Unlock()
	h := v.HostHello
	check := func(want int32) {
		t.Helper()
		if err := s.hello(h, p); err != nil {
			t.Fatal(err)
		}
		s.backgroundWG.Wait()
		if calls.Load() != want {
			t.Fatal("project.configure", calls.Load(), want)
		}
	}
	// 即使兼容字段 Draining 为 true，控制端也不再阻断派单，且 hello 仍走缓存。
	h.Draining = true
	check(1)
	if _, err := s.Dispatch(t.Context(), protocol.TaskDispatch{ProjectID: "demo"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	got := s.hosts["remote"]
	project := s.projects["demo"]
	project.MCPBackend = "serena"
	s.projects["demo"] = project
	s.mu.Unlock()
	if !got.LastPongAt.Equal(v.LastPongAt) || !got.LastHelloAt.After(v.LastHelloAt) {
		t.Fatal(got)
	}
	h.Draining = false
	check(2)
	h.InstanceID = "new-instance"
	check(3)
	check(3)
}
