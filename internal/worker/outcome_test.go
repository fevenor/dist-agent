package worker

import (
	"dist-agent/internal/protocol"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentFinalRecord(t *testing.T) {
	const answer = `{"event":"completed","summary":"复测完成","verdict":"fail","tests":{"passed":111,"total":112},"recommendation":"fix"}`
	for _, text := range []string{answer, "正文\n\n" + answer + "\n", "正文\n```json\n" + answer + "\n```"} {
		var e protocol.TaskEvent
		parseAgentEvent(map[string]any{"type": "result", "result": text}, &e)
		if e.Event != "completed" || e.Summary != "复测完成" || e.StructuredResult["verdict"] != "fail" || e.StructuredResult["tests"] == nil {
			t.Fatalf("%+v", e)
		}
		parseAgentEvent(map[string]any{"type": "agent_message", "text": "still analyzing"}, &e)
		if e.StructuredResult != nil {
			t.Fatal("沿用了中间输出", e)
		}
	}
	for _, raw := range []string{answer + "\n尚在继续", "the answer is " + answer, `{"summary":"拒绝","verdict":"pass"}`, `{"event":"other","verdict":"pass"}`} {
		var e protocol.TaskEvent
		parseAgentEvent(map[string]any{"type": "result", "result": raw}, &e)
		if e.StructuredResult != nil {
			t.Fatal(e)
		}
	}
	var e protocol.TaskEvent
	parseAgentEvent(map[string]any{"type": "result", "result": strings.Replace(answer, "fix", strings.Repeat("x", 40960), 1)}, &e)
	if e.StructuredResult != nil {
		t.Fatal("oversized verdict must not be actionable")
	}
	var direct map[string]any
	_ = json.Unmarshal([]byte(answer), &direct)
	parseAgentEvent(direct, &e)
	if e.StructuredResult["verdict"] != "fail" {
		t.Fatal(e)
	}
}

func TestExecuteStructuredResult(t *testing.T) {
	home := t.TempDir()
	store := Store{Home: home}
	r := Run{ProjectDir: home, Request: protocol.TaskDispatch{ProjectID: "demo", DispatchID: "result-fail", Mode: "background"}}
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip(err)
	}
	r.Template.Cmd = []string{"cat", filepath.Join(home, "result")}
	raw, _ := json.Marshal(map[string]any{"type": "result", "result": "details\n" + `{"event":"completed","summary":"finished","verdict":"fail"}`})
	if err := os.WriteFile(filepath.Join(home, "result"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(&r); err != nil {
		t.Fatal(err)
	}
	if err := ExecuteRun(home, r.Request.DispatchID); err != nil {
		t.Fatal(err)
	}
	got, err := store.Read(r.Request.DispatchID)
	if err != nil || got.Event.StructuredResult["verdict"] != "fail" || got.Event.Event != "completed" {
		t.Fatal(got.Event, err)
	}
}
