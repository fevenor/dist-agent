package control

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
)

// routeControl 构造带默认 agents.yaml 的控制面：远端 remote 在线且具备 dsh / codex-cli / agy-cli / zcode-cli 的
// CLI 能力池（含真实模型与思考档位），项目 demo 归属 remote。
func routeControl(t *testing.T) *Control {
	t.Helper()
	s := testControl(t)
	s.projects["demo"] = defaults.Project{ID: "demo", PrimaryHost: "remote"}
	s.projects["other"] = defaults.Project{ID: "other", PrimaryHost: "another"}
	s.hosts["remote"] = HostView{State: protocol.HostOnline, HostHello: protocol.HostHello{
		HostID: "remote", SyncHash: "s1",
		Harnesses: []protocol.HarnessCapability{
			{Name: "dsh", Driver: "acp", Surface: "cli", Runtime: "dsh", Resume: true, Available: true, Models: []protocol.ModelCapability{{ID: "glm-5", Label: "GLM-5", Provider: "glm", ReasoningLevels: []string{"low", "high", "max"}, DefaultReasoning: "high"}}},
			{Name: "codex-cli", Driver: "codex", Surface: "cli", Runtime: "codex", Resume: true, Available: true, Models: []protocol.ModelCapability{{ID: "gpt-6.3-astra", Label: "GPT 6.3 Astra", Provider: "gpt", ReasoningLevels: []string{"low", "high", "xhigh"}, DefaultReasoning: "high"}}},
			{Name: "agy-cli", Driver: "acp", Surface: "cli", Runtime: "agy", Resume: true, Available: true, Models: []protocol.ModelCapability{{ID: "gemini-helium", Label: "Gemini Helium", Provider: "gemini", ReasoningLevels: []string{"low", "high"}, DefaultReasoning: "high"}}},
			{Name: "zcode-cli", Driver: "acp", Surface: "cli", Runtime: "acp", Resume: true, Available: true, Models: []protocol.ModelCapability{{ID: "glm-5.4", Label: "GLM 5.4", Provider: "glm", ReasoningLevels: []string{"low", "high", "max"}, DefaultReasoning: "high"}}},
		},
	}}
	return s
}

func TestRoutingResolvesRoleIsolationReadOnlyAndWhitelist(t *testing.T) {
	s := routeControl(t)
	// 只读岗位：按预设槽位解析到 agy-cli / gemini-helium，思考档位就近对齐到探测池里的真实档位。
	q := protocol.TaskDispatch{Role: "analyst", ProjectID: "demo"}
	if err := s.resolveExecution(&q); err != nil {
		t.Fatal(err)
	}
	if !q.VCSAndScope.ReadOnly || q.Execution == nil || q.Execution.ModelID != "gemini-helium" || q.Execution.Harness != "agy-cli" || q.Execution.Reasoning != "high" || q.Harness != "agy-cli" || q.SessionMode != "new" || q.TargetHost != "remote" {
		t.Fatalf("unexpected analyst dispatch: %+v", q)
	}
	// 显式选模：具体模型在路由工具上不可用时改用能力池里确实提供该模型的工具。
	q = protocol.TaskDispatch{Role: "analyst", ProjectID: "demo", Selection: protocol.Selection{Model: "glm-5.4", Reasoning: "max"}}
	if err := s.resolveExecution(&q); err != nil || q.Execution == nil || q.Execution.Harness != "zcode-cli" || q.Execution.Reasoning != "max" {
		t.Fatalf("explicit model must land on a harness that provides it: %+v %v", q, err)
	}
	// 探测池里没有的模型：保留请求并写告警，不静默换成别的模型。
	q = protocol.TaskDispatch{Role: "analyst", ProjectID: "demo", Selection: protocol.Selection{Model: "no-such-model"}}
	if err := s.resolveExecution(&q); err != nil || q.Execution == nil || q.Execution.ModelID != "no-such-model" {
		t.Fatal(q, err)
	}
	// 独立只读岗位：强制 new_clean 独立会话。
	q = protocol.TaskDispatch{Role: "reviewer", ProjectID: "demo"}
	if err := s.resolveExecution(&q); err != nil {
		t.Fatal(err)
	}
	if q.SessionMode != "new_clean" || !q.VCSAndScope.ReadOnly || q.Execution == nil || q.Execution.Isolation != "independent_ro" || q.Execution.Harness != "codebuddy" {
		t.Fatalf("unexpected reviewer dispatch: %+v", q)
	}
	// 受限写入岗位 designer：可写，但自动套用角色的 docs / openspec / tmp 白名单。
	q = protocol.TaskDispatch{Role: "designer", ProjectID: "demo"}
	if err := s.resolveExecution(&q); err != nil {
		t.Fatal(err)
	}
	if q.VCSAndScope.ReadOnly || !slices.Equal(q.VCSAndScope.AllowedWritePaths, []string{"docs/**", "openspec/**", "tmp/**"}) {
		t.Fatalf("designer must be writable within its whitelist: %+v", q.VCSAndScope)
	}
	// 调用方显式限定写入范围时以调用方为准。
	q = protocol.TaskDispatch{Role: "designer", ProjectID: "demo", VCSAndScope: protocol.VCSAndScope{AllowedWritePaths: []string{"docs/**"}}}
	if err := s.resolveExecution(&q); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(q.VCSAndScope.AllowedWritePaths, []string{"docs/**"}) {
		t.Fatalf("explicit write scope must win: %+v", q.VCSAndScope)
	}
	for _, bad := range []protocol.TaskDispatch{
		{ProjectID: "demo", Selection: protocol.Selection{Preset: "no-such-preset"}},
		{ProjectID: "demo", Selection: protocol.Selection{Preset: "balanced-mix", Model: "glm-5"}},
		{ProjectID: "demo", Role: "ghost-role"},
		{ProjectID: "demo"},
	} {
		if err := s.resolveExecution(&bad); err == nil {
			t.Fatal("错误接受", bad)
		}
	}
	// 直接指定 harness 且不带角色或选模参数：原样透传给工作机校验。
	raw := protocol.TaskDispatch{ProjectID: "demo", Selection: protocol.Selection{Harness: "dsh"}}
	if err := s.resolveExecution(&raw); err != nil || raw.Execution != nil {
		t.Fatal(raw, err)
	}
}

func TestReferencePolicyIsLiveAndBound(t *testing.T) {
	s := routeControl(t)
	q := protocol.TaskDispatch{ProjectID: "demo", TargetHost: "remote", Role: "analyst", Mode: "background", Selection: protocol.Selection{Harness: "dsh"}, OwnerSessionID: "main", References: []string{"other"}}
	if err := s.bindReferencesLocked(&q); err != nil {
		t.Fatal("普通开发项目应默认可读", err)
	}
	s.tasks["active"] = TaskView{State: protocol.StateRunning, Request: q}
	ask := protocol.BrowseCode{Action: "read", Path: "docs/a.md", Project: "other", DispatchID: "active"}
	check := func(fragment string) {
		t.Helper()
		if _, err := s.browseCode(context.Background(), ask, true); err == nil || !strings.Contains(err.Error(), fragment) {
			t.Fatal(fragment, err)
		}
	}
	check("断开")
	s.projects["demo"] = defaults.Project{ID: "demo", PrimaryHost: "remote", References: []protocol.Reference{{Project: "other", Paths: []string{"docs/**"}, Roles: []string{"analyst"}}}}
	check("范围已变化")
	if err := s.bindReferencesLocked(&q); err != nil {
		t.Fatal(err)
	}
	s.tasks["active"] = TaskView{State: protocol.StateRunning, Request: q}
	ask.Path = "src/a.go"
	check("授权范围")
	q.Role = "reviewer"
	if s.bindReferencesLocked(&q) == nil {
		t.Fatal("角色越权")
	}
	q.Role = "analyst"
	q.SessionMode = "new_clean"
	if s.bindReferencesLocked(&q) == nil {
		t.Fatal("独立会话带入了参考资料")
	}
}

func TestFlowOutcomeAndIndependentHandoff(t *testing.T) {
	agents := defaults.DefaultAgentsConfig()
	event := protocol.TaskEvent{Event: "completed", Summary: "observed", StructuredResult: map[string]any{"verdict": "pass"}}
	task := TaskView{State: protocol.StateCompleted, Event: event}
	if v, why := outcome(task); v != "pass" || why != "" {
		t.Fatal(v, why)
	}
	for _, result := range []map[string]any{nil, {"verdict": "fail"}, {"verdict": "pass", "scope_changed": true}, {"verdict": "pass", "tests": map[string]any{"passed": 111.0, "total": 112.0}}, {"verdict": "pass", "tests": map[string]any{"failed": 1.0}}} {
		task.Event.StructuredResult = result
		if _, why := outcome(task); why == "" {
			t.Fatal("异常证据被认作通过", result)
		}
	}
	f := Workflow{Input: &WorkflowInput{Prompt: "public", References: []string{"other"}}, Stages: []WorkflowStage{
		{ID: "design", Role: "designer", Label: "设计", Result: "private", Note: "history", Status: "done"},
		{ID: "implement", Role: "implementer", Label: "执行", Result: "diff summary", ChangedFiles: []string{"src/a.go"}, ArtifactPath: "artifacts/implement-report.md", Status: "done"},
		{ID: "review", Role: "reviewer", Label: "评审", Independent: true, ReadOnly: true},
	}}
	// 独立只读阶段：全新干净会话，不带上游交接、决定、参考项目与产出路径提示。
	q := f.buildTask(f.Stages[2], agents, defaults.Project{})
	if len(q.References) != 0 || q.SessionMode != "new_clean" || strings.Contains(q.Payload.Prompt, "private") || strings.Contains(q.Payload.Prompt, "history") || strings.Contains(q.Payload.Prompt, "src/a.go") || strings.Contains(q.Payload.Prompt, "implement-report.md") {
		t.Fatal(q)
	}
	// 常规阶段：带上参考项目、上游交接（含决定）与完整产出路径提示（改动文件 + 主控报告）。
	q = f.buildTask(f.Stages[1], agents, defaults.Project{})
	if len(q.References) != 1 || !strings.Contains(q.Payload.Prompt, "private") || !strings.Contains(q.Payload.Prompt, "决定：history") {
		t.Fatal(q)
	}
	q = f.buildTask(f.Stages[2-1], agents, defaults.Project{})
	q2 := f.buildTask(WorkflowStage{ID: "audit", Role: "analyst", Label: "审计"}, agents, defaults.Project{})
	if !strings.Contains(q2.Payload.Prompt, "src/a.go") || !strings.Contains(q2.Payload.Prompt, "artifacts/implement-report.md") {
		t.Fatal(q2.Payload.Prompt)
	}
	// 单阶段摘要最多 8 KiB、交接总计最多 24 KiB（UTF-8 安全截断），完整内容靠路径提示读全文。
	long := strings.Repeat("长", 6000)
	f.Stages[0].Result = long
	f.Stages[1].Result = long
	q2 = f.buildTask(WorkflowStage{ID: "audit", Role: "analyst", Label: "审计"}, agents, defaults.Project{})
	if strings.Count(q2.Payload.Prompt, long) != 0 || len(q2.Payload.Prompt) > handoffTotalMaxBytes+4096 || !utf8.ValidString(q2.Payload.Prompt) {
		t.Fatalf("handoff must be bounded: %d bytes", len(q2.Payload.Prompt))
	}
	for _, part := range []string{"设计：", "执行："} {
		if !strings.Contains(q2.Payload.Prompt, part) {
			t.Fatal("missing", part)
		}
	}
}

func TestFlowRecoveryRequiresAReceipt(t *testing.T) {
	s := routeControl(t)
	id := "wf-state"
	st := WorkflowStage{ID: "review", Role: "reviewer", Surface: "cli", Harness: "codebuddy", HostID: "remote", Status: "dispatching", DispatchID: "dsp-one", Attempts: 1}
	f := Workflow{WorkflowID: id, ProjectID: "demo", Status: "running", CurrentStage: "review", DecisionOwner: "main", Input: &WorkflowInput{Prompt: "read"}, Stages: []WorkflowStage{st}}
	f.UpdatedAt = time.Now().Add(-time.Minute)
	putFlow(t, s, f)
	// 主机重连后的 hello 没有带回该派单的执行事实：只标记 unknown 并唤醒对账，绝不分配新派单。
	h := s.hosts["remote"]
	h.LastHelloAt = time.Now()
	s.hosts["remote"] = h
	for i := 0; i < 3; i++ {
		if err := s.reconcileFlow(context.Background(), id); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	f = s.workflows[id]
	events, taskCount := len(s.taskEvents), len(s.tasks)
	s.mu.Unlock()
	// 首条事件固定是 unknown 对账标记（随后流程转入 waiting_triage 并发一条分诊事件），不产生任何新派单。
	if f.current().Verdict != "unknown" || f.current().DispatchID != "dsp-one" || f.current().Attempts != 1 || events < 1 || events > 2 || taskCount != 0 || s.taskEvents[0].Decision != "unknown" {
		t.Fatal(f, events, taskCount, s.taskEvents)
	}
	// 原派单未核对前禁止重派（返工与冷接手一律拒绝）。
	for _, action := range []string{"takeover", "auto_fix"} {
		if _, err := s.TriageWorkflow(context.Background(), TriageRequest{WorkflowID: id, Action: action, Note: "retry"}); err == nil || !strings.Contains(err.Error(), "先对账") {
			t.Fatalf("%s must be rejected while the original dispatch is unverified: %v", action, err)
		}
	}
	// 终态写回台账后（即使任务记录已被裁剪）才允许冷接手换人。
	s.mu.Lock()
	s.recordLocked("remote", protocol.TaskDispatch{DispatchID: "dsp-one", WorkflowID: id, StageID: "review"}, protocol.TaskEvent{DispatchID: "dsp-one", Event: "cancelled", Summary: "confirmed gone"})
	s.mu.Unlock()
	s.tasks = map[string]TaskView{}
	if _, err := s.TriageWorkflow(context.Background(), TriageRequest{WorkflowID: id, Action: "takeover", Note: "new assistant"}); err != nil {
		t.Fatalf("takeover must be allowed once the terminal event is confirmed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Home, "workflows", id+".json")); err != nil {
		t.Fatal(err)
	}
}

func TestStateViewsOmitRepeatedHistory(t *testing.T) {
	s := routeControl(t)
	h := s.hosts["remote"]
	h.RecentRuns = []protocol.ActiveRun{{DispatchID: "duplicate"}}
	s.hosts["remote"] = h
	q := protocol.TaskDispatch{DispatchID: "one", ProjectID: "demo", OwnerSessionID: "main", Payload: protocol.DispatchPayload{Prompt: strings.Repeat("指令", 2000)}, Execution: &protocol.Execution{Instructions: "long hint"}}
	s.tasks["one"] = TaskView{State: protocol.StateCompleted, Request: q, UpdatedAt: time.Now(), Event: protocol.TaskEvent{Event: "completed", StructuredResult: map[string]any{"verdict": "fail", "large": strings.Repeat("a", 8192)}}}
	for _, view := range []string{"registry", "hosts", "summary", "panel"} {
		body := apiTest(t, s, "GET", "/local/state?view="+view, nil).Body.String()
		if strings.Contains(body, "duplicate") || strings.Contains(body, "large") || strings.Contains(body, "指令") || strings.Contains(body, "long hint") {
			t.Fatal(view, "未精简")
		}
		if (view == "summary" || view == "panel") && (!strings.Contains(body, "fail") || !strings.Contains(body, "prompt_chars")) {
			t.Fatal(view, body)
		}
	}
	var data struct {
		Tasks []TaskView `json:"tasks"`
	}
	r := apiTest(t, s, "GET", "/local/state?view=detail&dispatch_id=one", nil)
	if json.Unmarshal(r.Body.Bytes(), &data) != nil || len(data.Tasks) != 1 || data.Tasks[0].Request.Payload.Prompt != q.Payload.Prompt || data.Tasks[0].Request.Execution.Instructions != "long hint" {
		t.Fatal("原始请求已丢失")
	}
}

// putFlow 把流程快照直接写入台账（绕过计划合成），用于对账与状态机测试。
func putFlow(t *testing.T, s *Control, f Workflow) {
	t.Helper()
	if err := worker.WriteJSON(filepath.Join(s.Home, "workflows", f.WorkflowID+".json"), f); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.workflows[f.WorkflowID] = f
	s.mu.Unlock()
}
