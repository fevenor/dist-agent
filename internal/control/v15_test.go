package control

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func TestCompactCUAToolsResult(t *testing.T) {
	raw := json.RawMessage(`{
		"capability_version": "1",
		"enforcement_adapters": [{"very": "verbose", "padding": "` + strings.Repeat("x", 500) + `"}],
		"tools": [
			{
				"name": "click",
				"description": "` + strings.Repeat("Click an element on screen carefully. ", 12) + `",
				"annotations": {"readOnlyHint": false},
				"inputSchema": {
					"type": "object",
					"required": ["x", "y"],
					"properties": {
						"x": {"type": "integer", "description": "` + strings.Repeat("Horizontal pixel coordinate. ", 6) + `"},
						"y": {"type": "integer", "description": "Y"},
						"button": {"type": "string", "enum": ["left", "right"]},
						"keys": {"type": "array", "items": {"type": "string", "description": "key name"}}
					}
				}
			}
		]
	}`)
	compacted := compactCUAToolsResult(raw)
	if len(compacted) >= len(raw)/2 {
		t.Fatalf("expected significant compaction: raw=%d compacted=%d", len(raw), len(compacted))
	}
	var doc struct {
		Tools []map[string]any `json:"tools"`
	}
	if err := json.Unmarshal(compacted, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Tools) != 1 || doc.Tools[0]["name"] != "click" {
		t.Fatalf("unexpected compacted tools: %s", string(compacted))
	}
	if _, ok := doc.Tools[0]["annotations"]; ok {
		t.Fatalf("expected annotations stripped: %s", string(compacted))
	}
	schema := doc.Tools[0]["inputSchema"].(map[string]any)
	props := schema["properties"].(map[string]any)
	if len(props) != 4 {
		t.Fatalf("expected all 4 properties kept: %+v", props)
	}
	if len(schema["required"].([]any)) != 2 {
		t.Fatalf("expected required preserved: %+v", schema["required"])
	}
	if strings.Contains(string(compacted), "enforcement_adapters") {
		t.Fatalf("unexpected extra top-level field retained")
	}
}

func TestSameStageRetryAndIncrementalReviewResume(t *testing.T) {
	// 1. standard 阶段返工：resetStagesFrom 保留 LastSessionID/LastSessionKey，下次派单自动 resume。
	st := WorkflowStage{
		ID: "execute", Label: "实施", Role: "implementer", Surface: "cli",
		HostID: "remote", Harness: "zcode-cli", ModelID: "glm-5.4",
		Status: "done", SessionID: "sess-impl-1", LastSessionID: "sess-impl-1",
		LastSessionKey: "remote|zcode-cli|glm-5.4", Attempts: 1,
	}
	f := Workflow{
		WorkflowID: "wf-retry", ProjectID: "demo", Status: "running",
		CurrentStage: "execute", DecisionOwner: "main",
		Input:  &WorkflowInput{Prompt: "fix it"},
		Stages: []WorkflowStage{st},
	}
	resetStagesFrom(&f, 0)
	if f.Stages[0].SessionID != "" || f.Stages[0].LastSessionID != "sess-impl-1" {
		t.Fatalf("resetStagesFrom must clear SessionID while preserving LastSessionID: %+v", f.Stages[0])
	}
	f.Stages[0].Attempts = 2
	f.Stages[0].Note = "补一个边界检查"
	q := f.buildTask(f.Stages[0], defaults.DefaultAgentsConfig(), defaults.Project{ID: "demo", PrimaryHost: "remote"})
	applyAutoResume(&q, &f, &f.Stages[0], true)
	if q.SessionMode != "resume" || q.SessionID != "sess-impl-1" || !strings.Contains(q.Payload.Prompt, "同阶段返工续接") {
		t.Fatalf("expected standard retry resume, got mode=%s sid=%s", q.SessionMode, q.SessionID)
	}

	// 2. independent_ro reviewer：首审保持 new_clean，同工作流复审自动续接上一轮 reviewer 会话。
	rev := WorkflowStage{
		ID: "review", Label: "独立审查", Role: "reviewer", Surface: "cli",
		HostID: "remote", Harness: "codebuddy", ModelID: "deepseek-v4.1-flash",
		Independent: true, ReadOnly: true, Status: "queued", Attempts: 1,
	}
	f2 := Workflow{
		WorkflowID: "wf-rev", ProjectID: "demo", Status: "running",
		CurrentStage: "review", DecisionOwner: "main",
		Input:  &WorkflowInput{Prompt: "review it"},
		Stages: []WorkflowStage{rev},
	}
	q1 := f2.buildTask(f2.Stages[0], defaults.DefaultAgentsConfig(), defaults.Project{ID: "demo", PrimaryHost: "remote"})
	applyAutoResume(&q1, &f2, &f2.Stages[0], true)
	if q1.SessionMode != "new_clean" {
		t.Fatalf("first review must stay new_clean, got %s", q1.SessionMode)
	}
	f2.Stages[0].LastSessionID = "sess-rev-1"
	f2.Stages[0].LastSessionKey = stageSessionKey(f2.Stages[0])
	f2.Stages[0].Attempts = 2
	q2 := f2.buildTask(f2.Stages[0], defaults.DefaultAgentsConfig(), defaults.Project{ID: "demo", PrimaryHost: "remote"})
	applyAutoResume(&q2, &f2, &f2.Stages[0], true)
	if q2.SessionMode != "resume" || q2.SessionID != "sess-rev-1" || !strings.Contains(q2.Payload.Prompt, "增量复审") {
		t.Fatalf("second review must resume previous reviewer session, got mode=%s sid=%s", q2.SessionMode, q2.SessionID)
	}

	// 3. zero_spoiler 绝不续接。
	zs := f2.Stages[0]
	q3 := protocol.TaskDispatch{
		Mode: "background", SessionMode: "new_clean",
		Execution: &protocol.Execution{Isolation: "zero_spoiler"},
	}
	applyAutoResume(&q3, &f2, &zs, true)
	if q3.SessionMode == "resume" {
		t.Fatalf("zero_spoiler must never auto-resume")
	}
}

func TestDirectDispatchAutoReusesStandardRoleSession(t *testing.T) {
	s, _, _ := setupPeerControl(t, standardHarnesses(), nil)
	s.mu.Lock()
	h := s.hosts["remote"]
	h.Harnesses = slices.Clone(h.Harnesses)
	for i := range h.Harnesses {
		if h.Harnesses[i].Name == "agy-cli" || h.Harnesses[i].Name == "zcode-cli" {
			h.Harnesses[i].Resume = true
		}
	}
	s.hosts["remote"] = h
	now := time.Now().UTC()
	s.tasks["dsp-prev-des"] = TaskView{
		State:     protocol.StateCompleted,
		StartedAt: now.Add(-10 * time.Minute),
		UpdatedAt: now.Add(-5 * time.Minute),
		Request: protocol.TaskDispatch{
			DispatchID:     "dsp-prev-des",
			OwnerSessionID: "main-sess",
			ProjectID:      "demo",
			Role:           "designer",
			TargetHost:     "remote",
			Mode:           "background",
			SessionMode:    "new",
			Selection:      protocol.Selection{Harness: "agy-cli"},
			Execution: &protocol.Execution{
				Harness:   "agy-cli",
				ModelID:   "gemini-pro-orchestrator-neon",
				Isolation: "standard",
			},
		},
		Event: protocol.TaskEvent{
			DispatchID: "dsp-prev-des",
			Event:      "completed",
			SessionID:  "sess-des-99",
		},
	}
	s.mu.Unlock()

	agents := defaults.DefaultAgentsConfig()
	agents.Presets["p1"] = defaults.LineupPreset{
		Label: "Test",
		Slots: map[string]defaults.SlotTarget{
			"plan": {Model: "gemini-pro-orchestrator-neon", Harness: "agy-cli"},
		},
	}
	s.mu.Lock()
	s.activePreset = "p1"
	q := protocol.TaskDispatch{
		OwnerSessionID: "main-sess",
		ProjectID:      "demo",
		Role:           "designer",
		TargetHost:     "remote",
		Mode:           "background",
	}
	err := s.routeLocked(agents, &q)
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if q.SessionMode != "resume" || q.SessionID != "sess-des-99" {
		t.Fatalf("expected auto-resume of designer session, got mode=%s sid=%s", q.SessionMode, q.SessionID)
	}

	// 显式指定 session_mode="new" 时不复用。
	s.mu.Lock()
	qNew := protocol.TaskDispatch{
		OwnerSessionID: "main-sess",
		ProjectID:      "demo",
		Role:           "designer",
		TargetHost:     "remote",
		Mode:           "background",
		SessionMode:    "new",
	}
	err = s.routeLocked(agents, &qNew)
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if qNew.SessionMode != "new" || qNew.SessionID != "" {
		t.Fatalf("explicit new must not auto-resume, got mode=%s sid=%s", qNew.SessionMode, qNew.SessionID)
	}
}

func TestRestoreLockedAllowsNewCandidateWhenPrevTerminal(t *testing.T) {
	s := testControl(t)
	s.mu.Lock()
	s.tasks["dsp-term"] = TaskView{
		State:     protocol.StateCompleted,
		StartedAt: time.Now().Add(-time.Minute),
		Request: protocol.TaskDispatch{
			DispatchID: "dsp-term", ProjectID: "demo", TargetHost: "remote", Mode: "background",
			Role: "implementer", Selection: protocol.Selection{Harness: "zcode-cli"},
			Execution:   &protocol.Execution{Harness: "zcode-cli", Isolation: "standard"},
			VCSAndScope: protocol.VCSAndScope{BaselineCommit: "base-1", CandidateTreeHash: "tree-1"},
		},
		Event: protocol.TaskEvent{DispatchID: "dsp-term", Event: "completed", SessionID: "s-1"},
	}
	q := protocol.TaskDispatch{
		DispatchID: "dsp-next", ProjectID: "demo", TargetHost: "remote", Mode: "background",
		SessionMode: "resume", SessionID: "s-1",
		VCSAndScope: protocol.VCSAndScope{BaselineCommit: "base-2", CandidateTreeHash: "tree-2"},
	}
	if err := s.restoreLocked(&q); err != nil {
		s.mu.Unlock()
		t.Fatalf("terminal session resume should allow new baseline/tree: %v", err)
	}
	if q.VCSAndScope.BaselineCommit != "base-2" || q.VCSAndScope.CandidateTreeHash != "tree-2" {
		s.mu.Unlock()
		t.Fatalf("expected updated baseline/tree, got %+v", q.VCSAndScope)
	}
	// waiting_input 仍严格拒绝更换 candidate_tree_hash。
	s.tasks["dsp-wait"] = TaskView{
		State:     protocol.StateWaitingInput,
		StartedAt: time.Now(),
		Request: protocol.TaskDispatch{
			DispatchID: "dsp-wait", ProjectID: "demo", TargetHost: "remote", Mode: "background",
			Role: "implementer", Selection: protocol.Selection{Harness: "zcode-cli"},
			Execution:   &protocol.Execution{Harness: "zcode-cli", Isolation: "standard"},
			VCSAndScope: protocol.VCSAndScope{BaselineCommit: "base-1", CandidateTreeHash: "tree-1"},
		},
		Event: protocol.TaskEvent{DispatchID: "dsp-wait", Event: "needs_input", SessionID: "s-2"},
	}
	qBad := protocol.TaskDispatch{
		DispatchID: "dsp-next2", ProjectID: "demo", TargetHost: "remote", Mode: "background",
		SessionMode: "resume", SessionID: "s-2",
		VCSAndScope: protocol.VCSAndScope{CandidateTreeHash: "tree-2"},
	}
	err := s.restoreLocked(&qBad)
	s.mu.Unlock()
	if err == nil {
		t.Fatalf("waiting_input resume must still reject changing candidate_tree_hash")
	}
}

func TestCallbackSuppressionRules(t *testing.T) {
	s := testControl(t)
	s.mu.Lock()
	// 1. 内部续接取消回调抑制。
	s.recordTransitionLocked("dsp-old", TaskView{}, false, TaskView{
		State: protocol.StateCancelled,
		Request: protocol.TaskDispatch{
			DispatchID: "dsp-old", OwnerSessionID: "main", ProjectID: "demo", Mode: "background",
		},
		Event: protocol.TaskEvent{DispatchID: "dsp-old", Event: "cancelled", Summary: "已由派单 dsp-new 续接。"},
	}, "")
	// 2. 陈旧桌面超时失败回调抑制。
	s.recordTransitionLocked("dsp-zombie", TaskView{}, false, TaskView{
		State:     protocol.StateFailed,
		StartedAt: time.Now().Add(-4 * time.Hour),
		Request: protocol.TaskDispatch{
			DispatchID: "dsp-zombie", OwnerSessionID: "main", ProjectID: "demo", Mode: "desktop", TimeoutSec: 3600,
		},
		Event: protocol.TaskEvent{DispatchID: "dsp-zombie", Event: "failed", Summary: "桌面任务等待回调超时；请核对桌面应用实际状态"},
	}, "")
	if len(s.taskEvents) != 0 {
		s.mu.Unlock()
		t.Fatalf("expected suppressed events, got %+v", s.taskEvents)
	}
	s.mu.Unlock()

	// 3. ApproveWorkflow 由 DecisionOwner 触发不回弹 finished；由侧边栏（空 SessionID）触发正常通知。
	putFlow(t, s, Workflow{
		WorkflowID: "wf-self-approve", ProjectID: "demo", Status: "waiting_user",
		CurrentStage: "accept", DecisionOwner: "owner-1",
		Stages: []WorkflowStage{{ID: "accept", Label: "验收", HumanGate: "accept", Status: "waiting_user"}},
	})
	if _, err := s.ApproveWorkflow(context.Background(), WorkflowRequest{WorkflowID: "wf-self-approve", SessionID: "owner-1", Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	if len(s.taskEvents) != 0 {
		s.mu.Unlock()
		t.Fatalf("self-approve must not emit redundant finished callback: %+v", s.taskEvents)
	}
	s.mu.Unlock()

	putFlow(t, s, Workflow{
		WorkflowID: "wf-ui-approve", ProjectID: "demo", Status: "waiting_user",
		CurrentStage: "accept", DecisionOwner: "owner-1",
		Stages: []WorkflowStage{{ID: "accept", Label: "验收", HumanGate: "accept", Status: "waiting_user"}},
	})
	if _, err := s.ApproveWorkflow(context.Background(), WorkflowRequest{WorkflowID: "wf-ui-approve", SessionID: "", Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	n := len(s.taskEvents)
	s.mu.Unlock()
	if n != 1 {
		t.Fatalf("sidebar approve must emit finished callback, got %d", n)
	}
}
