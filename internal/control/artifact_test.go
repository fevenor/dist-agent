package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func artifactRequest(t *testing.T, s *Control, workflowID, stageID string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", "/local/workflow/artifact?workflow_id="+workflowID+"&stage_id="+stageID, nil)
	r.RemoteAddr = "127.0.0.1:12345"
	w := httptest.NewRecorder()
	s.LocalHandler().ServeHTTP(w, r)
	return w
}

func TestStageReportArtifactAPI(t *testing.T) {
	s := routeControl(t)
	// 活跃流程的阶段报告：收齐执行事实时落盘，接口按 workflow_id + stage_id 读取全文。
	path, err := writeStageReport(s.Home, "wf-live", "review", "# 完整报告\n\n- 结论：通过\n")
	if err != nil || path != "artifacts/review-report.md" {
		t.Fatal(path, err)
	}
	resp := artifactRequest(t, s, "wf-live", "review")
	var out struct {
		WorkflowID string `json:"workflow_id"`
		StageID    string `json:"stage_id"`
		Path       string `json:"path"`
		Content    string `json:"content"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil || resp.Code != 200 || out.WorkflowID != "wf-live" || out.StageID != "review" || out.Path != path || out.Content != "# 完整报告\n\n- 结论：通过\n" {
		t.Fatalf("unexpected artifact response: %d %s (%v)", resp.Code, resp.Body.String(), err)
	}
	// 归档后的流程同样可读。
	if err := moveArtifactDir(s.Home, "wf-live"); err != nil {
		t.Fatal(err)
	}
	if resp := artifactRequest(t, s, "wf-live", "review"); resp.Code != 200 || !strings.Contains(resp.Body.String(), "完整报告") {
		t.Fatalf("archived report must stay readable: %d %s", resp.Code, resp.Body.String())
	}
	// 不存在返回 404；非法标识（含目录穿越）返回 4xx 且绝不越出 workflows/。
	for _, tc := range [][2]string{{"wf-live", "missing"}, {"missing", "review"}} {
		if resp := artifactRequest(t, s, tc[0], tc[1]); resp.Code != http.StatusNotFound || !strings.Contains(resp.Body.String(), "阶段报告不存在或已随归档清理") {
			t.Fatalf("expected 404 for %v, got %d %s", tc, resp.Code, resp.Body.String())
		}
	}
	for _, tc := range [][2]string{{"..", "review"}, {"wf-live", "../../agents"}, {"wf/..", "review"}, {"wf-live%2F..%2F..", "review"}, {"", ""}} {
		if resp := artifactRequest(t, s, tc[0], tc[1]); resp.Code < 400 || resp.Code > 499 {
			t.Fatalf("expected 4xx for %v, got %d %s", tc, resp.Code, resp.Body.String())
		}
	}
	// 软链接指向流程目录之外：解析真实路径后拒绝。
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.md")
	if err := os.WriteFile(secret, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(artifactDir(s.Home, "wf-link"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(artifactDir(s.Home, "wf-link"), "leak-report.md")); err != nil {
		t.Fatal(err)
	}
	if resp := artifactRequest(t, s, "wf-link", "leak"); resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "越出流程目录") || strings.Contains(resp.Body.String(), "outside") {
		t.Fatalf("symlink escaping workflows/ must be rejected without leaking content: %d %s", resp.Code, resp.Body.String())
	}
	if _, err := s.resolveArtifact("wf-link", "leak"); err == nil {
		t.Fatal("escaping symlink must not resolve")
	}
	// 非环回来源照旧拒绝。
	r := httptest.NewRequest("GET", "/local/workflow/artifact?workflow_id=wf-live&stage_id=review", nil)
	r.RemoteAddr = "10.0.0.8:4444"
	w := httptest.NewRecorder()
	s.LocalHandler().ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("loopback-only endpoint answered a LAN client: %d", w.Code)
	}
}

func TestArchiveCarriesAndPrunesStageArtifacts(t *testing.T) {
	s := testControl(t)
	if path, err := writeStageReport(s.Home, "wf-keep", "review", "keep"); err != nil || path == "" {
		t.Fatal(path, err)
	}
	if _, err := writeStageReport(s.Home, "wf-old", "review", "old"); err != nil {
		t.Fatal(err)
	}
	if _, err := writeStageReport(s.Home, "wf-orphans", "review", "orphan"); err != nil {
		t.Fatal(err)
	}
	// 没有报告的流程归档时静默跳过。
	if err := moveArtifactDir(s.Home, "wf-none"); err != nil {
		t.Fatal("moving a missing artifact dir must be a no-op", err)
	}
	for _, id := range []string{"wf-keep", "wf-old", "wf-orphans"} {
		if err := moveArtifactDir(s.Home, id); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(artifactDir(s.Home, id)); !os.IsNotExist(err) {
			t.Fatal("active artifact dir must be moved, not copied", id)
		}
		if _, err := os.Stat(filepath.Join(s.Home, "workflows", id)); !os.IsNotExist(err) {
			t.Fatal("now-empty active workflow dir must be removed after archiving", id)
		}
		if _, err := os.Stat(filepath.Join(s.Home, "workflows", "archive", id, "artifacts", "review-report.md")); err != nil {
			t.Fatal(err)
		}
	}
	archive := filepath.Join(s.Home, "workflows", "archive")
	now := time.Now()
	put(t, filepath.Join(archive, "wf-keep.json"), "{}")
	_ = os.Chtimes(filepath.Join(archive, "wf-keep.json"), now, now)
	put(t, filepath.Join(archive, "wf-old.json"), "{}")
	stale := now.Add(-(defaults.ArchiveMaxAge + time.Hour))
	_ = os.Chtimes(filepath.Join(archive, "wf-old.json"), stale, stale)
	// 孤儿目录：没有对应归档台账的阶段报告目录。
	if err := s.cleanupWorkflowArchive(now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(archive, "wf-keep", "artifacts", "review-report.md")); err != nil {
		t.Fatal("kept archive must keep its artifacts", err)
	}
	for _, gone := range []string{filepath.Join(archive, "wf-old"), filepath.Join(archive, "wf-orphans"), filepath.Join(archive, "wf-old.json")} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("pruned archive artifacts must be deleted: %s (%v)", gone, err)
		}
	}
	// 归档目录尚不存在时清理为空操作。
	if err := cleanupWorkflowArchiveAt(t.TempDir(), now); err != nil {
		t.Fatal(err)
	}
}

func cleanupWorkflowArchiveAt(home string, now time.Time) error {
	s := &Control{Home: home}
	return s.cleanupWorkflowArchive(now)
}

// dispatchStageFor 把「前一阶段已 done、后一阶段待派发」的两阶段流程交给调度器，返回实际发出的派单。
// entryResumes 控制目标入口是否声明支持续接。
func dispatchStageFor(t *testing.T, prev, next WorkflowStage, entryResumes bool, agentsYAML string) protocol.TaskDispatch {
	t.Helper()
	s, dispatched, mu := setupPeerControl(t, standardHarnesses(), nil)
	s.mu.Lock()
	second := s.hosts["remote"]
	second.HostID = "another"
	s.hosts["another"] = second
	h := s.hosts["remote"]
	h.Harnesses = slices.Clone(h.Harnesses)
	for i := range h.Harnesses {
		h.Harnesses[i].Resume = entryResumes
	}
	s.hosts["remote"] = h
	s.mu.Unlock()
	if agentsYAML != "" {
		put(t, filepath.Join(s.Home, "agents.yaml"), agentsYAML)
	}
	next.Status = "queued"
	f := Workflow{WorkflowID: "wf-resume", ProjectID: "demo", Status: "running", CurrentStage: next.ID, DecisionOwner: "main", Input: &WorkflowInput{Prompt: "build"}, Stages: []WorkflowStage{prev, next}}
	putFlow(t, s, f)
	if err := s.reconcileFlow(context.Background(), f.WorkflowID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*dispatched) != 1 {
		t.Fatalf("expected exactly one dispatch, got %d", len(*dispatched))
	}
	return (*dispatched)[0]
}

func TestAutoResumeConsecutiveStandardCLIStages(t *testing.T) {
	cli := func(id, role, host, harness, model, status, session string, attempts int) WorkflowStage {
		st := WorkflowStage{ID: id, Label: id, Role: role, Surface: "cli", HostID: host, Harness: harness, ModelID: model, Status: status, SessionID: session, Attempts: attempts}
		if status == "done" {
			st.Verdict = "pass"
		}
		return st
	}
	prev := cli("analyze", "analyst", "remote", "zcode-cli", "glm-5", "done", "sess-1", 1)
	next := cli("design", "designer", "remote", "zcode-cli", "glm-5", "queued", "", 0)
	// 连续 standard CLI 阶段：同主机 / 工具 / 模型、前序 done 且留有会话编号、本阶段首次派单 → 自动续接上一会话。
	if q := dispatchStageFor(t, prev, next, true, ""); q.SessionMode != "resume" || q.SessionID != "sess-1" || q.ResumeFrom != "" {
		t.Fatalf("consecutive standard CLI stages must resume the previous session: %+v", q)
	}
	// 中间隔着被跳过的纯人工关口时仍取最近一个真正执行过的阶段。
	s, dispatched, mu := setupPeerControl(t, standardHarnesses(), nil)
	s.mu.Lock()
	h := s.hosts["remote"]
	h.Harnesses = slices.Clone(h.Harnesses)
	for i := range h.Harnesses {
		if h.Harnesses[i].Name == "zcode-cli" {
			h.Harnesses[i].Resume = true
		}
	}
	s.hosts["remote"] = h
	s.mu.Unlock()
	next.Status = "queued"
	gate := WorkflowStage{ID: "accept", Label: "验收", HumanGate: "accept", Status: "skipped", Note: "无需验收"}
	f := Workflow{WorkflowID: "wf-gate", ProjectID: "demo", Status: "running", CurrentStage: next.ID, DecisionOwner: "main", Input: &WorkflowInput{Prompt: "build"}, Stages: []WorkflowStage{prev, gate, next}}
	putFlow(t, s, f)
	if err := s.reconcileFlow(context.Background(), f.WorkflowID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	q := (*dispatched)[0]
	mu.Unlock()
	if len(*dispatched) != 1 || q.SessionMode != "resume" || q.SessionID != "sess-1" {
		t.Fatalf("skipped human gates must not break session continuity: %+v", q)
	}
	// 独立只读 / 零剧透 / 跨机 / 换工具 / 换模型 / 前序无会话 / 前序未完成 / 重试 / 前序已重置 / 入口不支持续接：一律新开会话。
	zeroSpoiler := "roles:\n  blind:\n    label: 盲测\n    archetype: walkthrough\n    surface: cli\n    read_only: true\n    isolation: zero_spoiler\n"
	cases := []struct {
		name    string
		prev    WorkflowStage
		next    WorkflowStage
		resumes bool
		yaml    string
	}{
		{"independent_ro 保持独立会话", prev, WorkflowStage{ID: "review", Label: "review", Role: "reviewer", Surface: "cli", HostID: "remote", Harness: "zcode-cli", ModelID: "glm-5", Independent: true}, true, ""},
		{"zero_spoiler 全新会话", prev, cli("walk", "blind", "remote", "zcode-cli", "glm-5", "queued", "", 0), true, zeroSpoiler},
		{"跨机不复用", cli("analyze", "analyst", "another", "zcode-cli", "glm-5", "done", "sess-1", 1), next, true, ""},
		{"换工具不复用", prev, cli("design", "designer", "remote", "agy-cli", "glm-5", "queued", "", 0), true, ""},
		{"换模型不复用", prev, cli("design", "designer", "remote", "zcode-cli", "glm-5.4", "queued", "", 0), true, ""},
		{"前序无会话编号", cli("analyze", "analyst", "remote", "zcode-cli", "glm-5", "done", "", 1), next, true, ""},
		{"前序未完成", cli("analyze", "analyst", "remote", "zcode-cli", "glm-5", "blocked", "sess-1", 1), next, true, ""},
		{"重试派单不复用", prev, cli("design", "designer", "remote", "zcode-cli", "glm-5", "queued", "", 1), true, ""},
		{"返工后前序已重置", cli("analyze", "analyst", "remote", "zcode-cli", "glm-5", "done", "", 1), next, true, ""},
		{"入口不支持续接", prev, next, false, ""},
	}
	for _, tc := range cases {
		q := dispatchStageFor(t, tc.prev, tc.next, tc.resumes, tc.yaml)
		if q.SessionMode == "resume" {
			t.Fatalf("%s: must start a fresh session, got %+v", tc.name, q)
		}
		if tc.name == "independent_ro 保持独立会话" && q.SessionMode != "new_clean" {
			t.Fatalf("independent_ro must use a clean session: %+v", q)
		}
	}
}

func TestStageResultPreservesFullHandoffLimit(t *testing.T) {
	s, dispatched, mu := setupPeerControl(t, standardHarnesses(), nil)
	summary := strings.Repeat("a", 6000)
	f := Workflow{
		WorkflowID: "wf-long-summary", ProjectID: "demo", Status: "running",
		CurrentStage: "analyze", DecisionOwner: "main", Input: &WorkflowInput{Prompt: "build"},
		Stages: []WorkflowStage{
			{ID: "analyze", Label: "拆解要求", Role: "analyst", Surface: "cli", HostID: "remote", Harness: "agy-cli", ModelID: "gemini-helium", Status: "running", DispatchID: "dsp-analyze", Attempts: 1},
			{ID: "design", Label: "出方案", Role: "designer", Surface: "cli", HostID: "remote", Harness: "agy-cli", ModelID: "gemini-helium", Status: "pending"},
		},
	}
	s.mu.Lock()
	s.tasks["dsp-analyze"] = TaskView{
		State: protocol.StateCompleted,
		Request: protocol.TaskDispatch{
			DispatchID: "dsp-analyze", WorkflowID: f.WorkflowID, ProjectID: "demo", StageID: "analyze",
			Role: "analyst", TargetHost: "remote", Mode: "background",
		},
		Event: protocol.TaskEvent{
			DispatchID:       "dsp-analyze",
			Event:            "completed",
			Summary:          summary,
			StructuredResult: map[string]any{"verdict": "pass"},
		},
	}
	s.mu.Unlock()
	putFlow(t, s, f)
	if err := s.reconcileFlow(context.Background(), f.WorkflowID); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	gotResult := s.workflows[f.WorkflowID].Stages[0].Result
	s.mu.Unlock()
	if len(gotResult) != len(summary) {
		t.Fatalf("stage result must preserve up to handoffStageMaxBytes (%d), got len=%d (expected %d)", handoffStageMaxBytes, len(gotResult), len(summary))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*dispatched) != 1 {
		t.Fatalf("expected next stage dispatched once, got %d", len(*dispatched))
	}
	if !strings.Contains((*dispatched)[0].Payload.Prompt, summary) {
		t.Fatalf("next stage handoff prompt must contain the full 6000-byte summary without premature 4096-byte truncation (prompt len=%d)", len((*dispatched)[0].Payload.Prompt))
	}
}

func TestTimeoutSameStageAutoResumeAndLimit(t *testing.T) {
	s, dispatched, mu := setupPeerControl(t, standardHarnesses(), nil)
	s.mu.Lock()
	h := s.hosts["remote"]
	h.Harnesses = slices.Clone(h.Harnesses)
	for i := range h.Harnesses {
		if h.Harnesses[i].Name == "zcode-cli" {
			h.Harnesses[i].Resume = true
		}
	}
	s.hosts["remote"] = h
	s.mu.Unlock()

	f := Workflow{
		WorkflowID: "wf-timeout-resume", ProjectID: "demo", Status: "running",
		CurrentStage: "execute", DecisionOwner: "main", Input: &WorkflowInput{Prompt: strings.Repeat("BIG_INIT ", 50)},
		Stages: []WorkflowStage{
			{ID: "execute", Label: "实施", Role: "implementer", Surface: "cli", HostID: "remote", Harness: "zcode-cli", ModelID: "glm-5.4", SmokeCheck: true, Status: "running", DispatchID: "dsp-exec-1", Attempts: 1},
		},
	}
	putFlow(t, s, f)

	// 第一次超时 -> 保留 SessionID，同阶段原地 resume，精简 prompt，不走 SmokeCheck 返修文案。
	emitTaskEvent(s, "remote", protocol.TaskEvent{
		DispatchID: "dsp-exec-1", Event: "failed", ErrorCategory: "runtime_crash",
		TerminationReason: "timeout", SessionID: "sess-exec-1", Summary: "任务超过 timeout_sec",
	})
	if err := s.reconcileFlow(context.Background(), f.WorkflowID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if len(*dispatched) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 resume dispatch, got %d", len(*dispatched))
	}
	q := (*dispatched)[0]
	mu.Unlock()
	if q.SessionMode != "resume" || q.SessionID != "sess-exec-1" {
		t.Fatalf("expected same-stage timeout resume, got mode=%s sid=%s", q.SessionMode, q.SessionID)
	}
	if strings.Contains(q.Payload.Prompt, "BIG_INIT") || !strings.Contains(q.Payload.Prompt, "自动续接原会话第 1 次") {
		t.Fatalf("expected concise resume prompt, got %q", q.Payload.Prompt)
	}
	s.mu.Lock()
	mid := s.workflows[f.WorkflowID].Stages[0]
	s.mu.Unlock()
	if mid.TimeoutResumes != 1 || mid.SmokeRetried || mid.ResumeSameStage || strings.Contains(mid.Note, "冒烟") {
		t.Fatalf("unexpected stage state after timeout resume: %+v", mid)
	}

	// 第二次超时 -> 达上限，不再自动续接也不走 SmokeCheck，直接进入 waiting_triage。
	emitTaskEvent(s, "remote", protocol.TaskEvent{
		DispatchID: mid.DispatchID, Event: "failed", ErrorCategory: "runtime_crash",
		TerminationReason: "timeout", SessionID: "sess-exec-1", Summary: "任务超过 timeout_sec",
	})
	if err := s.reconcileFlow(context.Background(), f.WorkflowID); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	after := s.workflows[f.WorkflowID]
	s.mu.Unlock()
	if after.Status != "waiting_triage" || after.Stages[0].SmokeRetried || !strings.Contains(after.Stages[0].Result, "上限") {
		t.Fatalf("expected waiting_triage after second timeout, got status=%s stage=%+v", after.Status, after.Stages[0])
	}
}

func TestTimeoutDoesNotFallIntoSmokeRetryWhenResumeUnsupported(t *testing.T) {
	s, _, _ := setupPeerControl(t, standardHarnesses(), nil)
	s.mu.Lock()
	h := s.hosts["remote"]
	h.Harnesses = slices.Clone(h.Harnesses)
	for i := range h.Harnesses {
		if h.Harnesses[i].Name == "zcode-cli" {
			h.Harnesses[i].Resume = false
		}
	}
	s.hosts["remote"] = h
	s.mu.Unlock()

	f := Workflow{
		WorkflowID: "wf-timeout-no-resume", ProjectID: "demo", Status: "running",
		CurrentStage: "execute", DecisionOwner: "main", Input: &WorkflowInput{Prompt: "build"},
		Stages: []WorkflowStage{
			{ID: "execute", Label: "实施", Role: "implementer", Surface: "cli", HostID: "remote", Harness: "zcode-cli", ModelID: "glm-5.4", SmokeCheck: true, Status: "running", DispatchID: "dsp-exec-nr", Attempts: 1},
		},
	}
	putFlow(t, s, f)
	emitTaskEvent(s, "remote", protocol.TaskEvent{
		DispatchID: "dsp-exec-nr", Event: "failed", ErrorCategory: "runtime_crash",
		TerminationReason: "timeout", SessionID: "sess-nr", Summary: "任务超过 timeout_sec",
	})
	if err := s.reconcileFlow(context.Background(), f.WorkflowID); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	after := s.workflows[f.WorkflowID]
	s.mu.Unlock()
	if after.Status != "waiting_triage" || after.Stages[0].SmokeRetried || !strings.Contains(after.Stages[0].Result, "不支持会话续接") {
		t.Fatalf("unsupported resume timeout must go straight to waiting_triage, got status=%s stage=%+v", after.Status, after.Stages[0])
	}
}
