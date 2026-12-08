package control

import (
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func fileList(files []string) string { return strings.Join(files, "|") }

func TestScopeCheckUsesPerDispatchIncrementalChanges(t *testing.T) {
	s := testControl(t)
	s.hosts["remote"] = HostView{State: protocol.HostOnline}
	// 开工前已存在的未跟踪提案与上一轮合法改动：不属于本派单的增量。
	preexisting := []string{"openspec/proposal.md", "frontend/page.txt"}
	q := protocol.TaskDispatch{DispatchID: "d", TaskID: "d", ProjectID: "demo", Mode: "background", VCSAndScope: protocol.VCSAndScope{AllowedWritePaths: []string{"backend/**"}}}
	for _, tc := range []struct {
		name    string
		changed []string
		task    []string
		known   bool
		want    string
	}{
		{"known-authorized", []string{"openspec/proposal.md", "frontend/page.txt", "backend/a.go"}, []string{"backend/a.go"}, true, ""},
		{"known-zero-changes", preexisting, []string{}, true, ""},
		{"known-zero-changes-after-json", preexisting, nil, true, ""},
		{"known-unauthorized", []string{"openspec/proposal.md", "backend/a.go", "README.md"}, []string{"backend/a.go", "README.md"}, true, "README.md"},
		{"legacy-fallback", []string{"openspec/proposal.md", "backend/a.go"}, nil, false, "openspec/proposal.md"},
		{"legacy-ignores-task-list", []string{"README.md"}, []string{"backend/a.go"}, false, "README.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.mu.Lock()
			s.recordLocked("remote", q, protocol.TaskEvent{DispatchID: "d", Event: "completed", ChangedFiles: tc.changed, TaskChangedFiles: tc.task, TaskChangedFilesKnown: tc.known})
			task := s.tasks["d"]
			s.mu.Unlock()
			if fileList(task.OutOfScopeFiles) != tc.want || task.OutOfScopeWarning != (tc.want != "") {
				t.Fatalf("越界判定错误: got %q want %q", fileList(task.OutOfScopeFiles), tc.want)
			}
		})
	}
	// 只读任务：本轮零改动不告警，本轮任何改动均越界；开工前已有的改动不计入。
	readOnly := protocol.TaskDispatch{DispatchID: "ro", TaskID: "ro", ProjectID: "demo", Mode: "background", VCSAndScope: protocol.VCSAndScope{ReadOnly: true}}
	for _, tc := range []struct{ task, want string }{{"", ""}, {"backend/a.go|README.md", "backend/a.go|README.md"}} {
		changedThisRound := []string{}
		if tc.task != "" {
			changedThisRound = strings.Split(tc.task, "|")
		}
		s.mu.Lock()
		s.recordLocked("remote", readOnly, protocol.TaskEvent{DispatchID: "ro", Event: "completed", ChangedFiles: preexisting, TaskChangedFiles: changedThisRound, TaskChangedFilesKnown: true})
		view := s.tasks["ro"]
		s.mu.Unlock()
		if fileList(view.OutOfScopeFiles) != tc.want || view.OutOfScopeWarning != (tc.want != "") {
			t.Fatalf("只读任务越界判定错误: got %q want %q", fileList(view.OutOfScopeFiles), tc.want)
		}
	}
}

type peerCall struct{ peer, kind, payload string }

type callLog struct {
	mu    sync.Mutex
	calls []peerCall
}

func (l *callLog) take() []peerCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := append([]peerCall{}, l.calls...)
	l.calls = nil
	return out
}

// recordingPeer 在 scriptedPeer 外记录到达的命令类型与载荷，供断言转发目标。
func recordingPeer(t *testing.T, s *Control, log *callLog, id string, reply func(protocol.Envelope) (any, string, bool)) {
	scriptedPeer(t, s, id, func(m protocol.Envelope) (any, string, bool) {
		log.mu.Lock()
		log.calls = append(log.calls, peerCall{peer: id, kind: m.Type, payload: string(m.Payload)})
		log.mu.Unlock()
		return reply(m)
	})
}

func onlyGitCommands(calls []peerCall) []peerCall {
	out := []peerCall{}
	for _, call := range calls {
		if strings.HasPrefix(call.kind, "task.") || call.kind == "git.status" {
			out = append(out, call)
		}
	}
	return out
}

func TestGitRoutesRequireRegisteredCrossHostProject(t *testing.T) {
	s := testControl(t)
	s.projects["local"] = defaults.Project{ID: "local", RelPath: "local", PrimaryHost: "control-local"}
	s.projects["demo"] = defaults.Project{ID: "demo", RelPath: "demo", PrimaryHost: "remote"}
	log := &callLog{}
	replies := map[string]any{
		"task.freeze":       protocol.Candidate{ProjectID: "demo", TaskID: "task-demo", TreeHash: "tree-hash", BaselineCommit: "base", Branch: "main"},
		"task.verify":       map[string]bool{"verified": true},
		"task.commit":       map[string]string{"commit": "commit-hash"},
		"task.diff":         protocol.DiffResponse{Diff: "diff --git a/a b/a", Bytes: 19},
		"project.meta_pull": ProjectMeta{},
	}
	recordingPeer(t, s, log, "remote", func(m protocol.Envelope) (any, string, bool) {
		return replies[m.Type], "", false
	})
	gitRequest := func(id string) map[string]any {
		return map[string]any{"project_id": id, "task_id": "task-demo", "baseline_commit": "base", "candidate_tree_hash": "tree-hash", "message": "accepted"}
	}
	for _, route := range []string{"freeze", "verify", "commit", "diff"} {
		for _, id := range []string{"absent", "local", ""} {
			w := apiTest(t, s, "POST", "/local/"+route, gitRequest(id))
			if w.Code != 400 || !strings.Contains(w.Body.String(), "需要已登记的跨机项目") {
				t.Fatalf("/local/%s project_id=%q: %d %s", route, id, w.Code, w.Body.String())
			}
		}
	}
	if got := onlyGitCommands(log.take()); len(got) != 0 {
		t.Fatal("被拒绝的请求仍下发了工作机命令", got)
	}
	var forwarded []string
	for _, route := range []string{"freeze", "verify", "commit", "diff"} {
		if w := apiTest(t, s, "POST", "/local/"+route, gitRequest("demo")); w.Code != 200 {
			t.Fatalf("/local/%s: %d %s", route, w.Code, w.Body.String())
		}
		forwarded = append(forwarded, "task."+route)
	}
	var got []string
	for _, call := range onlyGitCommands(log.take()) {
		if call.peer != "remote" || !strings.Contains(call.payload, `"project_id":"demo"`) {
			t.Fatal("未按项目主工作机转发或丢失 project_id", call)
		}
		got = append(got, call.kind)
	}
	if !reflect.DeepEqual(got, forwarded) {
		t.Fatal("转发命令与顺序不符", got)
	}
	s.mu.Lock()
	candidate, frozen := s.candidates["demo"]
	s.mu.Unlock()
	if frozen || candidate.TreeHash != "" {
		t.Fatal("提交后待验内容编号未清理", candidate)
	}
}

func TestGitStatusRouteValidatesProjectAndForwards(t *testing.T) {
	s := testControl(t)
	s.projects["local"] = defaults.Project{ID: "local", RelPath: "local", PrimaryHost: "control-local"}
	s.projects["demo"] = defaults.Project{ID: "demo", RelPath: "demo", PrimaryHost: "remote"}
	s.projects["failing"] = defaults.Project{ID: "failing", RelPath: "failing", PrimaryHost: "remote"}
	status := protocol.GitStatus{Head: "abc123", Branch: "main", Dirty: true, ChangedFiles: []string{"a.txt"}, UntrackedFiles: []string{"new.txt"}, LastCommit: "abc123 baseline"}
	log := &callLog{}
	for _, id := range []string{"remote", "other"} {
		recordingPeer(t, s, log, id, func(m protocol.Envelope) (any, string, bool) {
			switch {
			case m.Type == "git.status" && strings.Contains(string(m.Payload), "failing"):
				return nil, "主机 remote 不存在项目目录 ~/projects/failing (lstat /home/user/projects/failing: no such file or directory)", false
			case m.Type == "git.status":
				return status, "", false
			case m.Type == "project.meta_pull":
				return ProjectMeta{}, "", false
			}
			return nil, "", false
		})
	}
	for _, body := range []map[string]any{{}, {"project_id": "absent"}, {"project_id": "local"}, {"project_id": ""}, {"host_id": "remote"}} {
		w := apiTest(t, s, "POST", "/local/git-status", body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "需要已登记的跨机项目") {
			t.Fatalf("%v: %d %s", body, w.Code, w.Body.String())
		}
	}
	if got := onlyGitCommands(log.take()); len(got) != 0 {
		t.Fatal("被拒绝的请求仍转发了 git.status", got)
	}
	for _, tc := range []struct {
		body map[string]any
		host string
	}{
		{map[string]any{"project_id": "demo"}, "remote"},
		{map[string]any{"project_id": "demo", "host_id": "other"}, "other"},
	} {
		w := apiTest(t, s, "POST", "/local/git-status", tc.body)
		var got protocol.GitStatus
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		calls := onlyGitCommands(log.take())
		if w.Code != 200 || len(calls) != 1 || calls[0].kind != "git.status" || calls[0].peer != tc.host || !strings.Contains(calls[0].payload, `"project_id":"demo"`) {
			t.Fatalf("%v: %d %s forwarded=%v", tc.body, w.Code, w.Body.String(), calls)
		}
		if !reflect.DeepEqual(got, status) {
			t.Fatalf("响应字段不符: got %+v want %+v", got, status)
		}
	}
	w := apiTest(t, s, "POST", "/local/git-status", map[string]any{"project_id": "demo", "host_id": "offline-node"})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "工作机连接断开") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = apiTest(t, s, "POST", "/local/git-status", map[string]any{"project_id": "failing"})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "主机 remote 不存在项目目录 ~/projects/failing") {
		t.Fatal("工作机错误未原样透传", w.Code, w.Body.String())
	}
}

func TestFilesRouteKeepsCrossHostProjectGate(t *testing.T) {
	s := testControl(t)
	s.projects["local"] = defaults.Project{ID: "local", RelPath: "local", PrimaryHost: "control-local"}
	for _, route := range []string{"list", "stat", "read", "read-bytes", "search"} {
		for _, id := range []string{"absent", "local"} {
			w := apiTest(t, s, "POST", "/local/files/"+route, map[string]any{"project_id": id})
			if w.Code != 400 || !strings.Contains(w.Body.String(), "需要已登记的跨机项目") {
				t.Fatalf("/local/files/%s %s: %d %s", route, id, w.Code, w.Body.String())
			}
		}
	}
}
