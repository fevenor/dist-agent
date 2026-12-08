package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTaskDispatchTitleIsOptional(t *testing.T) {
	raw, err := json.Marshal(TaskDispatch{DispatchID: "d", TaskID: "t", ProjectID: "demo", Title: "门禁实现"})
	if err != nil || !strings.Contains(string(raw), `"title":"门禁实现"`) {
		t.Fatal(string(raw), err)
	}
	raw, _ = json.Marshal(TaskDispatch{DispatchID: "d", TaskID: "t", ProjectID: "demo"})
	if strings.Contains(string(raw), "title") {
		t.Fatal("空标题不应输出", string(raw))
	}
	// 解析端向后兼容：未知字段忽略，缺失的 title 取零值。
	var q TaskDispatch
	if err = json.Unmarshal([]byte(`{"dispatch_id":"d","task_id":"t","project_id":"demo","title":"审查","future_field":1}`), &q); err != nil || q.Title != "审查" {
		t.Fatal(q.Title, err)
	}
	if ProtocolVersion != 1 {
		t.Fatal("协议号不得变更", ProtocolVersion)
	}
}

func TestTaskEventIncrementalFields(t *testing.T) {
	// 本轮零改动：known=true 且列表省略，消费端按空列表处理。
	raw, err := json.Marshal(TaskEvent{DispatchID: "d", Event: "completed", TaskChangedFiles: []string{}, TaskChangedFilesKnown: true})
	if err != nil || !strings.Contains(string(raw), `"task_changed_files_known":true`) || strings.Contains(string(raw), "task_changed_files") && strings.Contains(string(raw), `"task_changed_files":[`) {
		t.Fatal(string(raw), err)
	}
	var empty TaskEvent
	if err = json.Unmarshal(raw, &empty); err != nil || !empty.TaskChangedFilesKnown || len(empty.TaskChangedFiles) != 0 {
		t.Fatal(empty, err)
	}
	// 旧版 Worker 不上报：两个字段都不出现。
	raw, _ = json.Marshal(TaskEvent{DispatchID: "d", Event: "completed", ChangedFiles: []string{"a.go"}})
	var legacy TaskEvent
	if err = json.Unmarshal(raw, &legacy); err != nil || legacy.TaskChangedFilesKnown || len(legacy.TaskChangedFiles) != 0 || len(legacy.ChangedFiles) != 1 {
		t.Fatal(legacy, err)
	}
	raw, err = json.Marshal(TaskEvent{DispatchID: "d", Event: "completed", ChangedFiles: []string{"a.go", "b.go"}, TaskChangedFiles: []string{"b.go"}, TaskChangedFilesKnown: true})
	if err != nil || !strings.Contains(string(raw), `"task_changed_files":["b.go"]`) || !strings.Contains(string(raw), `"changed_files":["a.go","b.go"]`) {
		t.Fatal(string(raw), err)
	}
}

func TestGitStatusJSONShape(t *testing.T) {
	raw, err := json.Marshal(GitStatus{ChangedFiles: []string{}, UntrackedFiles: []string{}})
	want := `{"head":"","branch":"","dirty":false,"changed_files":[],"untracked_files":[],"last_commit":""}`
	if err != nil || strings.TrimSpace(string(raw)) != want {
		t.Fatalf("got %s want %s (%v)", raw, want, err)
	}
}
