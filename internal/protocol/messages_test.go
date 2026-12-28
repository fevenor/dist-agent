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

func TestCapabilitiesAndLoadoutRoundTrip(t *testing.T) {
	hello := HostHello{
		ProtocolVersion: ProtocolVersion,
		HostID:          "linux-main",
		Harnesses: []HarnessCapability{
			{
				Name:      "zcode-cli",
				Driver:    "acp",
				Surface:   "cli",
				Available: true,
				Status:    "available",
				Version:   "1.2.0",
				Models: []ModelCapability{
					{
						ID:               "glm-5",
						Label:            "GLM-5",
						Provider:         "zhipu",
						ReasoningLevels:  []string{"low", "medium", "high"},
						DefaultReasoning: "high",
						IsDefault:        true,
					},
				},
			},
		},
	}
	b, err := json.Marshal(hello)
	if err != nil {
		t.Fatal(err)
	}
	var gotHello HostHello
	if err := json.Unmarshal(b, &gotHello); err != nil {
		t.Fatal(err)
	}
	if len(gotHello.Harnesses) != 1 || gotHello.Harnesses[0].Name != "zcode-cli" || len(gotHello.Harnesses[0].Models) != 1 || !gotHello.Harnesses[0].Models[0].IsDefault {
		t.Fatalf("unexpected hello roundtrip: %+v", gotHello)
	}

	exec := Execution{
		Harness: "zcode-cli",
		Driver:  "acp",
		Surface: "cli",
		Model:   "glm-5",
		Loadout: &Loadout{
			Persona:      "reviewer",
			Instructions: "只读核查",
			InjectSkills: []string{"clear-expression"},
			EnableMCPs:   []string{"db-inspector"},
			BlockNative:  []string{"memory"},
			Isolation:    "independent_ro",
		},
	}
	eb, err := json.Marshal(exec)
	if err != nil {
		t.Fatal(err)
	}
	var gotExec Execution
	if err := json.Unmarshal(eb, &gotExec); err != nil {
		t.Fatal(err)
	}
	if gotExec.Driver != "acp" || gotExec.Surface != "cli" || gotExec.Loadout == nil || gotExec.Loadout.Isolation != "independent_ro" {
		t.Fatalf("unexpected execution roundtrip: %+v", gotExec)
	}

	ev := TaskEvent{
		DispatchID:         "d1",
		Event:              "completed",
		NewTreeHash:        "sha256:abc",
		ContentFingerprint: "sha256:abc",
	}
	evb, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	var gotEv TaskEvent
	if err := json.Unmarshal(evb, &gotEv); err != nil || gotEv.ContentFingerprint != "sha256:abc" {
		t.Fatalf("unexpected task event roundtrip: %+v err=%v", gotEv, err)
	}
}

func TestVerdictCaseInsensitive(t *testing.T) {
	for raw, want := range map[string]string{
		"PASS":             "pass",
		" Fail ":           "fail",
		"CHANGES_REQUIRED": "changes_required",
		"NEEDS_INPUT":      "needs_input",
		"BLOCKED":          "blocked",
		"Inconclusive":     "inconclusive",
		"unknown":          "",
	} {
		ev := TaskEvent{StructuredResult: map[string]any{"verdict": raw}}
		if got := ev.Verdict(); got != want {
			t.Fatalf("Verdict(%q) = %q, want %q", raw, got, want)
		}
	}
}
