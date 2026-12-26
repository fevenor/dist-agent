package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func setupV2PeerControl(t *testing.T, harnesses []protocol.HarnessCapability, onDispatch func(protocol.TaskDispatch) (any, string)) (*Control, *[]protocol.TaskDispatch, *sync.Mutex) {
	t.Helper()
	s := testControl(t)
	s.projects["demo"] = defaults.Project{ID: "demo", RelPath: "demo", PrimaryHost: "remote"}
	var mu sync.Mutex
	dispatched := []protocol.TaskDispatch{}

	scriptedPeer(t, s, "remote", func(m protocol.Envelope) (any, string, bool) {
		switch m.Type {
		case "capabilities.probe":
			return map[string]any{"harnesses": harnesses}, "", false
		case "git.status":
			return protocol.GitStatus{Head: "base123", Branch: "main", Dirty: true, ChangedFiles: []string{"main.go", "util.go"}}, "", false
		case "task.diff":
			return protocol.DiffResponse{Diff: "diff --git a/main.go b/main.go\n+fmt.Println(1)", Bytes: 42}, "", false
		case "project.meta_pull":
			return ProjectMeta{}, "", false
		case "task.dispatch":
			var q protocol.TaskDispatch
			_ = json.Unmarshal(m.Payload, &q)
			mu.Lock()
			dispatched = append(dispatched, q)
			mu.Unlock()
			if onDispatch != nil {
				data, errMsg := onDispatch(q)
				if errMsg != "" {
					return nil, errMsg, false
				}
				if data != nil {
					return data, "", false
				}
			}
			resp := map[string]any{
				"dispatch_id": q.DispatchID,
				"event":       "accepted",
				"facts":       protocol.RunFacts{Mode: q.Mode},
			}
			if q.Mode == "desktop" {
				resp["ignition_prompt"] = "IGNITE:" + q.Execution.Harness + ":" + q.Execution.ModelID + ":" + q.Execution.Reasoning
			}
			return resp, "", false
		}
		return map[string]any{"ok": true}, "", false
	})

	s.mu.Lock()
	h := s.hosts["remote"]
	h.Harnesses = harnesses
	s.hosts["remote"] = h
	s.mu.Unlock()

	return s, &dispatched, &mu
}

func standardV2Harnesses() []protocol.HarnessCapability {
	return []protocol.HarnessCapability{
		{
			Name: "agy-cli", Driver: "acp", Surface: "cli", Available: true,
			Models: []protocol.ModelCapability{
				{ID: "gemini-3-pro", Label: "Gemini 3 Pro", Provider: "gemini", ReasoningLevels: []string{"low", "medium", "high"}, DefaultReasoning: "high", IsDefault: true},
			},
		},
		{
			Name: "zcode-cli", Driver: "acp", Surface: "cli", Available: true,
			Models: []protocol.ModelCapability{
				{ID: "glm-5", Label: "GLM-5", Provider: "glm", ReasoningLevels: []string{"low", "medium", "high"}, DefaultReasoning: "high", IsDefault: true},
			},
		},
		{
			Name: "codebuddy", Driver: "acp", Surface: "cli", Available: true,
			Models: []protocol.ModelCapability{
				{ID: "deepseek-v4", Label: "DeepSeek V4", Provider: "deepseek", ReasoningLevels: []string{"low", "high", "max"}, DefaultReasoning: "high", IsDefault: true},
				// 内置预设的 review 槽位写明了具体型号 deepseek-v4.1-flash，探测池需能核对到它。
				{ID: "deepseek-v4.1-flash", Label: "DeepSeek V4.1 Flash", Provider: "deepseek", ReasoningLevels: []string{"low", "high", "max"}, DefaultReasoning: "max"},
			},
		},
		{
			Name: "codex-cli", Driver: "codex", Surface: "cli", Available: true,
			Models: []protocol.ModelCapability{
				{ID: "gpt-5.2", Label: "GPT-5.2", Provider: "gpt", ReasoningLevels: []string{"low", "medium", "high", "xhigh"}, DefaultReasoning: "high", IsDefault: true},
			},
		},
		{
			Name: "antigravity-app", Driver: "cua-desktop", Surface: "desktop", Available: true,
			Models: []protocol.ModelCapability{
				{ID: "gemini-3-pro", Label: "Gemini 3 Pro", Provider: "gemini", ReasoningLevels: []string{"low", "medium", "high"}, DefaultReasoning: "high", IsDefault: true},
			},
		},
		{
			Name: "chatgpt-desktop", Driver: "cua-desktop", Surface: "desktop", Available: true,
			Models: []protocol.ModelCapability{
				{ID: "gpt-5.2", Label: "GPT-5.2", Provider: "gpt", ReasoningLevels: []string{"low", "medium", "high", "xhigh"}, DefaultReasoning: "high", IsDefault: true},
			},
		},
		{
			Name: "zcode-desktop", Driver: "cua-desktop", Surface: "desktop", Available: true,
			Models: []protocol.ModelCapability{
				{ID: "glm-5", Label: "GLM-5", Provider: "glm", ReasoningLevels: []string{"low", "medium", "high"}, DefaultReasoning: "high", IsDefault: true},
			},
		},
	}
}

func TestActivePresetPersistenceCatalogAndCapabilitiesRefresh(t *testing.T) {
	probed := standardV2Harnesses()
	s, _, _ := setupV2PeerControl(t, nil, nil)

	// 清空初始 harnesses，验证 POST /local/capabilities/refresh 主动探测并更新内存清单。
	s.mu.Lock()
	hv := s.hosts["remote"]
	hv.Harnesses = nil
	s.hosts["remote"] = hv
	s.mu.Unlock()

	// 重新注册一个会返回标准 probed 清单的 peer（setupV2PeerControl 已注册 capabilities.probe）。
	_ = probed
	s2, _, _ := setupV2PeerControl(t, probed, nil)
	s2.mu.Lock()
	hv2 := s2.hosts["remote"]
	hv2.Harnesses = nil
	s2.hosts["remote"] = hv2
	s2.mu.Unlock()

	// 默认 active_preset 为 balanced-mix。
	catResp := apiStatus(t, s2, "GET", "/local/catalog", nil)
	if catResp.Code != 200 {
		t.Fatalf("GET /local/catalog failed: %d %s", catResp.Code, catResp.Body.String())
	}
	var cat map[string]any
	if err := json.Unmarshal(catResp.Body.Bytes(), &cat); err != nil {
		t.Fatal(err)
	}
	if cat["active_preset"] != "balanced-mix" {
		t.Fatalf("expected default active_preset=balanced-mix, got %v", cat["active_preset"])
	}
	for _, key := range []string{"presets", "model_routing", "harnesses", "roles_v2", "heavy_mcps", "workflow_templates"} {
		if _, ok := cat[key]; !ok {
			t.Fatalf("catalog missing %q", key)
		}
	}

	// 写入自定义 workflows.yaml 验证与 DefaultWorkflowTemplates 合并。
	put(t, filepath.Join(s2.Home, "workflows.yaml"), `
workflows:
  custom-fast:
    label: "自定义快速流"
    max_fix_rounds: 3
    stages:
      - {id: execute, label: "执行", role: implementer}
`)

	// POST /local/capabilities/refresh 探测并更新 harnesses。
	refResp := apiStatus(t, s2, "POST", "/local/capabilities/refresh", map[string]any{"host_id": "remote"})
	if refResp.Code != 200 {
		t.Fatalf("refresh failed: %d %s", refResp.Code, refResp.Body.String())
	}

	// 切换预设并持久化到 state.json。
	badPreset := apiStatus(t, s2, "POST", "/local/preset/active", map[string]any{"preset": "not-exist"})
	if badPreset.Code != 400 {
		t.Fatalf("expected 400 for unknown preset, got %d", badPreset.Code)
	}
	setResp := apiStatus(t, s2, "POST", "/local/preset/active", map[string]any{"preset": "gpt-prime"})
	if setResp.Code != 200 || !strings.Contains(setResp.Body.String(), `"active_preset":"gpt-prime"`) {
		t.Fatalf("set active preset failed: %d %s", setResp.Code, setResp.Body.String())
	}

	// 验证 state.json 落盘与重启后恢复。
	stateBytes, err := os.ReadFile(filepath.Join(s2.Home, "state.json"))
	if err != nil || !strings.Contains(string(stateBytes), "gpt-prime") {
		t.Fatalf("state.json not persisted: %v %s", err, string(stateBytes))
	}
	reloaded, err := New(s2.Home, s2.Config, "dev")
	if err != nil {
		t.Fatal(err)
	}
	reloaded.hosts["remote"] = s2.hosts["remote"]

	panelResp := apiStatus(t, reloaded, "GET", "/local/state?view=panel", nil)
	if panelResp.Code != 200 {
		t.Fatalf("panel state failed: %d %s", panelResp.Code, panelResp.Body.String())
	}
	var panel map[string]any
	if err := json.Unmarshal(panelResp.Body.Bytes(), &panel); err != nil {
		t.Fatal(err)
	}
	if panel["active_preset"] != "gpt-prime" {
		t.Fatalf("reloaded active_preset mismatch: %v", panel["active_preset"])
	}
	tpls := panel["workflow_templates"].(map[string]any)
	if _, ok := tpls["l2-standard"]; !ok {
		t.Fatal("missing built-in l2-standard template")
	}
	if _, ok := tpls["custom-fast"]; !ok {
		t.Fatal("missing merged custom-fast template")
	}
	harnessesMap := panel["harnesses"].(map[string]any)
	remoteHarnesses, ok := harnessesMap["remote"].([]any)
	if !ok || len(remoteHarnesses) != len(probed) {
		t.Fatalf("expected %d harnesses on remote, got %v", len(probed), harnessesMap["remote"])
	}
}

func TestPlannerOverridesAlignmentDesktopWarningAndEscalate(t *testing.T) {
	s, _, _ := setupV2PeerControl(t, standardV2Harnesses(), nil)

	// 注册一个 control-local 普通非 Git 目录，确保不会更改目录权限。
	localDir := filepath.Join(s.Config.ProjectsRoot, "local-doc")
	if err := os.MkdirAll(localDir, 0755); err != nil {
		t.Fatal(err)
	}
	s.projects["local-doc"] = defaults.Project{ID: "local-doc", RelPath: "local-doc", PrimaryHost: "control-local"}
	s.hosts["control-local"] = HostView{State: protocol.HostOnline, HostHello: protocol.HostHello{HostID: "control-local", Harnesses: standardV2Harnesses()}}

	// 1. 测试三级覆盖（preset < verbal_overrides < node_overrides）、思考档位智能对齐、以及桌面工具缺失 warning 不阻断。
	planResp := apiStatus(t, s, "POST", "/local/workflow/plan", map[string]any{
		"workflow_id": "wf-plan-test",
		"project_id":  "local-doc",
		"template":    "l3-full",
		"title":       "桌面与多模型协同测试",
		"prompt":      "写一份产品方案并设计原型",
		"ui_changed":  true,
		"session_id":  "main-sess",
		"verbal_overrides": map[string]any{
			"all": map[string]any{"model_family": "deepseek", "reasoning": "xhigh"},
			"by_archetype": map[string]any{
				"execute": map[string]any{"model_family": "glm", "reasoning": "xhigh"},
			},
			"by_stage": map[string]any{
				"analyze": map[string]any{"model_family": "gpt", "reasoning": "xhigh"},
			},
		},
		"node_overrides": map[string]any{
			"analyze": map[string]any{"reasoning": "medium"},
		},
	})
	if planResp.Code != 200 {
		t.Fatalf("plan failed: %d %s", planResp.Code, planResp.Body.String())
	}
	var planned struct {
		Workflow Workflow `json:"workflow"`
	}
	if err := json.Unmarshal(planResp.Body.Bytes(), &planned); err != nil {
		t.Fatal(err)
	}
	wf := planned.Workflow
	if wf.Status != "plan_draft" || wf.PlanVersion != 2 {
		t.Fatalf("expected plan_draft v2, got status=%s plan_version=%d", wf.Status, wf.PlanVersion)
	}
	info, err := os.Stat(localDir)
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("control-local directory permissions must never be modified, got %v err=%v", info.Mode().Perm(), err)
	}

	byID := map[string]WorkflowStage{}
	for _, st := range wf.Stages {
		byID[st.ID] = st
	}
	// analyze: node_overrides(medium) 覆盖 verbal_overrides.by_stage(gpt/xhigh)
	if st := byID["analyze"]; st.Harness != "codex-cli" || st.ModelID != "gpt-5.2" || st.Reasoning != "medium" {
		t.Fatalf("unexpected analyze stage: %+v", st)
	}
	// execute: verbal_overrides.by_archetype(glm/xhigh) -> zcode-cli 仅支持 low/medium/high -> 对齐到 high
	if st := byID["execute"]; st.Harness != "zcode-cli" || st.ModelID != "glm-5" || st.Reasoning != "high" || st.ReasoningNote == "" {
		t.Fatalf("expected execute reasoning aligned to high with note, got %+v", st)
	}
	// review: 预设写明的具体型号 deepseek-v4.1-flash 在同家族口头覆盖下保留；codebuddy 支持 low/high/max -> xhigh 对齐到 max
	if st := byID["review"]; st.Harness != "codebuddy" || st.ModelID != "deepseek-v4.1-flash" || st.Reasoning != "max" || st.ReasoningNote == "" {
		t.Fatalf("expected review reasoning xhigh->max alignment, got %+v", st)
	}
	// ui_design & walkthrough: desktop 阶段遇到 deepseek 无桌面载体，不阻断并给出 warning + candidates
	for _, did := range []string{"ui_design", "walkthrough"} {
		st := byID[did]
		if st.Warning == "" || len(st.Candidates) == 0 {
			t.Fatalf("expected desktop warning and candidates on %s, got %+v", did, st)
		}
	}

	// 2. 通过 /local/workflow/update-node 切换桌面阶段为 antigravity-app，warning 清空。
	updResp := apiStatus(t, s, "POST", "/local/workflow/update-node", map[string]any{
		"workflow_id":  "wf-plan-test",
		"stage_id":     "ui_design",
		"model_family": "gemini",
		"model":        "gemini-3-pro", // 侧边栏下拉会同时写明具体型号；同家族的口头 / 节点覆盖保留预设里的具体型号
		"harness":      "antigravity-app",
		"reasoning":    "high",
	})
	if updResp.Code != 200 {
		t.Fatalf("update-node failed: %d %s", updResp.Code, updResp.Body.String())
	}
	var updated struct {
		Workflow Workflow `json:"workflow"`
	}
	_ = json.Unmarshal(updResp.Body.Bytes(), &updated)
	for _, st := range updated.Workflow.Stages {
		if st.ID == "ui_design" && (st.Warning != "" || st.Harness != "antigravity-app" || st.ModelID != "gemini-3-pro") {
			t.Fatalf("ui_design not updated cleanly: %+v", st)
		}
	}

	// 3. 测试 L1 -> L2 动态升级（escalate_from）。
	l1Resp := apiStatus(t, s, "POST", "/local/workflow/plan", map[string]any{
		"workflow_id":         "wf-l1",
		"project_id":          "demo",
		"template":            "l1-quick",
		"title":               "小修一个函数",
		"prompt":              "修改 foo.go",
		"baseline_commit":     "abc111",
		"allowed_write_paths": []string{"src/**"},
		"session_id":          "sess-1",
	})
	if l1Resp.Code != 200 {
		t.Fatalf("l1 plan failed: %d %s", l1Resp.Code, l1Resp.Body.String())
	}
	// 模拟 L1 执行产出了部分摘要与改动文件。
	s.mu.Lock()
	l1 := s.workflows["wf-l1"]
	l1.Stages[0].Result = "发现涉及多个模块接口变更"
	s.workflows["wf-l1"] = l1
	s.tasks["dsp-l1"] = TaskView{
		Request: protocol.TaskDispatch{DispatchID: "dsp-l1", WorkflowID: "wf-l1", ProjectID: "demo"},
		Event:   protocol.TaskEvent{DispatchID: "dsp-l1", TaskChangedFilesKnown: true, TaskChangedFiles: []string{"src/foo.go"}},
	}
	s.mu.Unlock()

	l2Resp := apiStatus(t, s, "POST", "/local/workflow/plan", map[string]any{
		"workflow_id":   "wf-l2-esc",
		"template":      "l2-standard",
		"escalate_from": "wf-l1",
		"reason":        "改动波及跨模块契约",
		"session_id":    "sess-2",
	})
	if l2Resp.Code != 200 {
		t.Fatalf("escalate plan failed: %d %s", l2Resp.Code, l2Resp.Body.String())
	}
	var esc struct {
		Workflow Workflow `json:"workflow"`
	}
	_ = json.Unmarshal(l2Resp.Body.Bytes(), &esc)
	if esc.Workflow.EscalatedFrom != "wf-l1" || esc.Workflow.Input.Scope.BaselineCommit != "abc111" || len(esc.Workflow.LevelHistory) != 1 {
		t.Fatalf("escalation inheritance broken: %+v", esc.Workflow)
	}
	if !strings.Contains(esc.Workflow.Input.Prompt, "src/foo.go") || !strings.Contains(esc.Workflow.Input.Prompt, "发现涉及多个模块接口变更") {
		t.Fatalf("escalation prompt missing prior summary/changed files: %s", esc.Workflow.Input.Prompt)
	}
	s.mu.Lock()
	oldL1 := s.workflows["wf-l1"]
	s.mu.Unlock()
	if oldL1.Status != "escalated" || oldL1.EscalatedTo != "wf-l2-esc" {
		t.Fatalf("old workflow not marked escalated: %+v", oldL1)
	}
}

func emitTaskEvent(s *Control, host string, ev protocol.TaskEvent) {
	s.mu.Lock()
	s.recordLocked(host, protocol.TaskDispatch{}, ev)
	s.recomputeHostLocked(host)
	s.mu.Unlock()
}

func TestSchedulerParallelGroupAndCircuitBreaker(t *testing.T) {
	s, dispatched, dmu := setupV2PeerControl(t, standardV2Harnesses(), nil)

	// 编写一个包含 execute -> parallel(review, walkthrough) -> accept 的紧凑流程进行端到端测试。
	put(t, filepath.Join(s.Home, "workflows.yaml"), `
workflows:
  verify-parallel:
    label: "并发收齐测试"
    max_fix_rounds: 2
    stages:
      - {id: execute, label: "执行", role: implementer, freeze_tree: true}
      - {id: review, label: "独立检查", role: reviewer, parallel_group: verify}
      - {id: walkthrough, label: "盲测走查", role: walkthrough_verifier, parallel_group: verify}
      - {id: accept, label: "验收", human_gate: accept}
`)

	planResp := apiStatus(t, s, "POST", "/local/workflow/plan", map[string]any{
		"workflow_id":     "wf-para",
		"project_id":      "demo",
		"template":        "verify-parallel",
		"title":           "并发与熔断测试",
		"prompt":          "实现并检验",
		"baseline_commit": "base-sha",
		"session_id":      "main",
	})
	if planResp.Code != 200 {
		t.Fatalf("plan failed: %d %s", planResp.Code, planResp.Body.String())
	}

	startResp := apiStatus(t, s, "POST", "/local/workflow/start", map[string]any{
		"workflow_id": "wf-para",
		"session_id":  "main",
	})
	if startResp.Code != 200 {
		t.Fatalf("start failed: %d %s", startResp.Code, startResp.Body.String())
	}
	var started struct {
		Workflow Workflow `json:"workflow"`
	}
	_ = json.Unmarshal(startResp.Body.Bytes(), &started)
	if started.Workflow.Status != "running" || started.Workflow.Stages[0].Status != "running" {
		t.Fatalf("expected execute running, got %+v", started.Workflow)
	}

	completeExecuteAndVerifyParallel := func(reviewVerdict string) (reviewDSP, walkDSP string) {
		t.Helper()
		s.mu.Lock()
		execDSP := s.workflows["wf-para"].Stages[0].DispatchID
		s.mu.Unlock()
		emitTaskEvent(s, "remote", protocol.TaskEvent{
			DispatchID:            execDSP,
			Event:                 "completed",
			Summary:               "execute ok",
			NewTreeHash:           "tree-exec-1",
			TaskChangedFilesKnown: true,
			TaskChangedFiles:      []string{"a.go"},
			StructuredResult:      map[string]any{"verdict": "pass"},
		})
		if err := s.reconcileFlow(context.Background(), "wf-para"); err != nil {
			t.Fatal(err)
		}

		// verify 组（review + walkthrough）应同时被派发，且 walkthrough 进入 needs_ignition。
		s.mu.Lock()
		cur := s.workflows["wf-para"]
		s.mu.Unlock()
		if cur.Stages[1].Status != "running" || cur.Stages[2].Status != "needs_ignition" {
			t.Fatalf("expected parallel group dispatched (running + needs_ignition), got review=%s walkthrough=%s", cur.Stages[1].Status, cur.Stages[2].Status)
		}
		if cur.Stages[2].IgnitionPrompt == "" || cur.Stages[2].DesktopTarget == nil {
			t.Fatalf("missing desktop ignition fields: %+v", cur.Stages[2])
		}
		// 检查发出过 needs_ignition 事件。
		hasIgnitionEv := false
		s.mu.Lock()
		for _, ev := range s.taskEvents {
			if ev.Decision == "needs_ignition" && ev.StageID == "walkthrough" && ev.DispatchID == cur.Stages[2].DispatchID {
				hasIgnitionEv = true
			}
		}
		s.mu.Unlock()
		if !hasIgnitionEv {
			t.Fatal("expected needs_ignition event for walkthrough")
		}

		reviewDSP = cur.Stages[1].DispatchID
		walkDSP = cur.Stages[2].DispatchID

		// review 先失败结束，此时 walkthrough 仍在等结果，绝不能提前进入 waiting_triage！
		emitTaskEvent(s, "remote", protocol.TaskEvent{
			DispatchID:            reviewDSP,
			Event:                 "completed",
			Summary:               "review found bug",
			NewTreeHash:           "tree-exec-1",
			TaskChangedFilesKnown: true,
			StructuredResult:      map[string]any{"verdict": reviewVerdict},
		})
		if err := s.reconcileFlow(context.Background(), "wf-para"); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		mid := s.workflows["wf-para"]
		s.mu.Unlock()
		if mid.Status != "running" {
			t.Fatalf("must wait for all parallel stages before waiting_triage, got status=%s", mid.Status)
		}

		// 现在 walkthrough 结束，组内全部收齐！
		emitTaskEvent(s, "remote", protocol.TaskEvent{
			DispatchID:            walkDSP,
			Event:                 "completed",
			Summary:               "walkthrough ok",
			NewTreeHash:           "tree-exec-1",
			TaskChangedFilesKnown: true,
			StructuredResult:      map[string]any{"verdict": "pass"},
		})
		if err := s.reconcileFlow(context.Background(), "wf-para"); err != nil {
			t.Fatal(err)
		}
		return reviewDSP, walkDSP
	}

	// 第 1 轮失败 -> 进入 waiting_triage，auto_fix (round 1)
	completeExecuteAndVerifyParallel("fail")
	s.mu.Lock()
	w1 := s.workflows["wf-para"]
	s.mu.Unlock()
	if w1.Status != "waiting_triage" {
		t.Fatalf("expected waiting_triage after parallel settle, got %s", w1.Status)
	}
	fix1 := apiStatus(t, s, "POST", "/local/workflow/triage", map[string]any{
		"workflow_id": "wf-para", "action": "auto_fix", "note": "修复第 1 轮问题",
	})
	if fix1.Code != 200 {
		t.Fatalf("auto_fix 1 failed: %d %s", fix1.Code, fix1.Body.String())
	}

	// 第 2 轮失败 -> 进入 waiting_triage，auto_fix (round 2)
	completeExecuteAndVerifyParallel("fail")
	fix2 := apiStatus(t, s, "POST", "/local/workflow/triage", map[string]any{
		"workflow_id": "wf-para", "action": "auto_fix", "note": "修复第 2 轮问题",
	})
	if fix2.Code != 200 {
		t.Fatalf("auto_fix 2 failed: %d %s", fix2.Code, fix2.Body.String())
	}

	// 第 3 轮失败 -> 再次调用 auto_fix，已达 max_fix_rounds=2，触发硬熔断转 waiting_user！
	completeExecuteAndVerifyParallel("fail")
	fix3 := apiStatus(t, s, "POST", "/local/workflow/triage", map[string]any{
		"workflow_id": "wf-para", "action": "auto_fix", "note": "尝试第 3 轮",
	})
	if fix3.Code != 200 {
		t.Fatalf("auto_fix 3 failed: %d %s", fix3.Code, fix3.Body.String())
	}
	var broken struct {
		Workflow Workflow `json:"workflow"`
	}
	_ = json.Unmarshal(fix3.Body.Bytes(), &broken)
	if !broken.Workflow.CircuitBroken || broken.Workflow.Status != "waiting_user" || broken.Workflow.FixRounds != 2 {
		t.Fatalf("expected hard circuit breaker to waiting_user, got %+v", broken.Workflow)
	}

	// 验证总派单次数合理且 walkthrough 是 zero_spoiler (new_clean + 无内部历史)。
	dmu.Lock()
	defer dmu.Unlock()
	foundZeroSpoiler := false
	for _, q := range *dispatched {
		if q.StageID == "walkthrough" {
			foundZeroSpoiler = true
			if q.SessionMode != "new_clean" || strings.Contains(q.Payload.Prompt, "execute ok") {
				t.Fatalf("walkthrough violated zero_spoiler: mode=%s prompt=%s", q.SessionMode, q.Payload.Prompt)
			}
		}
	}
	if !foundZeroSpoiler {
		t.Fatal("walkthrough was never dispatched")
	}
}

func TestSchedulerSmokeCheckDisputeTakeoverAndArchiveCleanup(t *testing.T) {
	s, dispatched, dmu := setupV2PeerControl(t, standardV2Harnesses(), nil)

	planResp := apiStatus(t, s, "POST", "/local/workflow/plan", map[string]any{
		"workflow_id":     "wf-l2",
		"project_id":      "demo",
		"template":        "l2-standard",
		"title":           "冒烟自修与冷接手测试",
		"prompt":          "实现核心模块",
		"baseline_commit": "base-1",
		"session_id":      "main",
	})
	if planResp.Code != 200 {
		t.Fatalf("plan failed: %d %s", planResp.Code, planResp.Body.String())
	}
	if r := apiStatus(t, s, "POST", "/local/workflow/start", map[string]any{"workflow_id": "wf-l2"}); r.Code != 200 {
		t.Fatalf("start failed: %d %s", r.Code, r.Body.String())
	}

	// 快速推进 analyze -> design -> execute
	for _, stageIdx := range []int{0, 1} {
		s.mu.Lock()
		dsp := s.workflows["wf-l2"].Stages[stageIdx].DispatchID
		s.mu.Unlock()
		emitTaskEvent(s, "remote", protocol.TaskEvent{
			DispatchID: dsp, Event: "completed", Summary: "ok",
			NewTreeHash: "base-tree", TaskChangedFilesKnown: true,
			StructuredResult: map[string]any{"verdict": "pass"},
		})
		if err := s.reconcileFlow(context.Background(), "wf-l2"); err != nil {
			t.Fatal(err)
		}
	}

	// execute 阶段（idx=2, smoke_check=true）首次低级失败 -> 内部自动打回自修 1 次，不产生 waiting_triage / waiting_user 事件！
	s.mu.Lock()
	execDSP1 := s.workflows["wf-l2"].Stages[2].DispatchID
	eventsBefore := len(s.taskEvents)
	s.mu.Unlock()
	emitTaskEvent(s, "remote", protocol.TaskEvent{
		DispatchID: execDSP1, Event: "failed", ErrorCategory: "business_or_test_failed", Summary: "lint error",
		NewTreeHash: "tree-smoke", TaskChangedFilesKnown: true,
	})
	if err := s.reconcileFlow(context.Background(), "wf-l2"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	afterSmoke := s.workflows["wf-l2"]
	eventsAfter := len(s.taskEvents)
	s.mu.Unlock()
	if afterSmoke.Status != "running" || !afterSmoke.Stages[2].SmokeRetried || afterSmoke.Stages[2].DispatchID == execDSP1 || afterSmoke.Stages[2].DispatchID == "" {
		t.Fatalf("expected smoke_check auto retry once, got %+v", afterSmoke.Stages[2])
	}
	if eventsAfter != eventsBefore {
		t.Fatalf("smoke_check retry must not wake user/orchestrator, got events %+v", s.taskEvents[eventsBefore:])
	}

	// execute 第二次失败 -> 进入 waiting_triage，测试 takeover (continue_from_diff) 换 codex-cli/gpt-5.2 冷接手。
	execDSP2 := afterSmoke.Stages[2].DispatchID
	emitTaskEvent(s, "remote", protocol.TaskEvent{
		DispatchID: execDSP2, Event: "completed", Summary: "quota near limit",
		NewTreeHash: "tree-partial", TaskChangedFilesKnown: true, TaskChangedFiles: []string{"partial.go"},
		StructuredResult: map[string]any{"verdict": "changes_required"},
	})
	if err := s.reconcileFlow(context.Background(), "wf-l2"); err != nil {
		t.Fatal(err)
	}
	takeResp := apiStatus(t, s, "POST", "/local/workflow/triage", map[string]any{
		"workflow_id": "wf-l2",
		"stage_id":    "execute",
		"action":      "takeover",
		"reset_mode":  "continue_from_diff",
		"new_target":  map[string]any{"model_family": "gpt", "model": "gpt-5.2", "reasoning": "xhigh"},
		"note":        "原助手额度不足，换 GPT 继续",
	})
	if takeResp.Code != 200 {
		t.Fatalf("takeover failed: %d %s", takeResp.Code, takeResp.Body.String())
	}
	dmu.Lock()
	lastQ := (*dispatched)[len(*dispatched)-1]
	dmu.Unlock()
	if lastQ.SessionMode != "new" || lastQ.Execution.Harness != "codex-cli" || lastQ.Execution.ModelID != "gpt-5.2" || !strings.Contains(lastQ.Payload.Prompt, "continue_from_diff") || !strings.Contains(lastQ.Payload.Prompt, "partial.go") {
		t.Fatalf("takeover dispatch mismatch: %+v", lastQ)
	}

	// 新助手完成 execute -> review 失败 -> 触发 dispute 仲裁，仲裁完成后回流 waiting_triage。
	emitTaskEvent(s, "remote", protocol.TaskEvent{
		DispatchID: lastQ.DispatchID, Event: "completed", Summary: "execute done",
		NewTreeHash: "tree-final", TaskChangedFilesKnown: true, TaskChangedFiles: []string{"partial.go"},
		StructuredResult: map[string]any{"verdict": "pass"},
	})
	if err := s.reconcileFlow(context.Background(), "wf-l2"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	revDSP := s.workflows["wf-l2"].Stages[3].DispatchID
	s.mu.Unlock()
	emitTaskEvent(s, "remote", protocol.TaskEvent{
		DispatchID: revDSP, Event: "completed", Summary: "disputed point",
		NewTreeHash: "tree-final", TaskChangedFilesKnown: true,
		StructuredResult: map[string]any{"verdict": "changes_required"},
	})
	if err := s.reconcileFlow(context.Background(), "wf-l2"); err != nil {
		t.Fatal(err)
	}
	dispResp := apiStatus(t, s, "POST", "/local/workflow/triage", map[string]any{
		"workflow_id": "wf-l2", "action": "dispute", "note": "检查 reviewer 的疑点是否成立",
	})
	if dispResp.Code != 200 {
		t.Fatalf("dispute failed: %d %s", dispResp.Code, dispResp.Body.String())
	}
	s.mu.Lock()
	wfCur := s.workflows["wf-l2"]
	disputeStage := wfCur.current()
	s.mu.Unlock()
	if disputeStage == nil || disputeStage.Role != "dispute_reviewer" || !disputeStage.ReturnToTriage {
		t.Fatalf("expected dispute_reviewer stage, got %+v", disputeStage)
	}
	emitTaskEvent(s, "remote", protocol.TaskEvent{
		DispatchID: disputeStage.DispatchID, Event: "completed", Summary: "reviewer 疑点不成立，可以交付",
		NewTreeHash: "tree-final", TaskChangedFilesKnown: true,
		StructuredResult: map[string]any{"verdict": "pass"},
	})
	if err := s.reconcileFlow(context.Background(), "wf-l2"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	afterDisp := s.workflows["wf-l2"]
	s.mu.Unlock()
	if afterDisp.Status != "waiting_triage" {
		t.Fatalf("expected return to waiting_triage after dispute, got %s", afterDisp.Status)
	}

	// ready_to_deliver -> waiting_user(accept) -> approve -> completed -> close 归档与 30 条 / 7 天裁剪。
	rtdResp := apiStatus(t, s, "POST", "/local/workflow/triage", map[string]any{
		"workflow_id": "wf-l2", "action": "ready_to_deliver", "note": "仲裁通过，申请交付",
	})
	if rtdResp.Code != 200 {
		t.Fatalf("ready_to_deliver failed: %d %s", rtdResp.Code, rtdResp.Body.String())
	}
	appResp := apiStatus(t, s, "POST", "/local/workflow/approve", map[string]any{
		"workflow_id": "wf-l2", "note": "同意验收",
	})
	if appResp.Code != 200 || !strings.Contains(appResp.Body.String(), `"status":"completed"`) {
		t.Fatalf("approve accept failed: %d %s", appResp.Code, appResp.Body.String())
	}

	// 预先制造 32 个归档文件和 1 个超 7 天归档文件，close 时自动裁剪至 30 条并清掉过期文件。
	archDir := filepath.Join(s.Home, "workflows", "archive")
	for i := 0; i < 32; i++ {
		p := filepath.Join(archDir, fmt.Sprintf("old-%02d.json", i))
		put(t, p, "{}")
		tm := time.Now().Add(-time.Duration(i+1) * time.Hour)
		_ = os.Chtimes(p, tm, tm)
	}
	expired := filepath.Join(archDir, "expired-8d.json")
	put(t, expired, "{}")
	oldTime := time.Now().Add(-8 * 24 * time.Hour)
	_ = os.Chtimes(expired, oldTime, oldTime)

	closeResp := apiStatus(t, s, "POST", "/local/workflow/close", map[string]any{
		"workflow_id": "wf-l2", "note": "验收结案",
	})
	if closeResp.Code != 200 {
		t.Fatalf("close failed: %d %s", closeResp.Code, closeResp.Body.String())
	}
	entries, err := os.ReadDir(archDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != defaults.ArchiveMaxCount {
		t.Fatalf("expected archive trimmed to %d, got %d", defaults.ArchiveMaxCount, len(entries))
	}
	if _, err := os.Stat(expired); !os.IsNotExist(err) {
		t.Fatal("expired >7d archive file was not removed")
	}
	if _, err := os.Stat(filepath.Join(archDir, "wf-l2.json")); err != nil {
		t.Fatalf("closed workflow wf-l2.json should be retained as newest archive: %v", err)
	}
}

func TestCatalogV2CleanAndCompatFieldsAndDirectV2Resolve(t *testing.T) {
	s := testControl(t)
	s.projects["demo"] = defaults.Project{ID: "demo", RelPath: "demo", PrimaryHost: "worker"}
	// 写入新版 V2 agents.yaml 与 workflows.yaml，验证 /local/catalog 无旧版 syntax_error / workflows_error。
	put(t, filepath.Join(s.Home, "agents.yaml"), `
model_routing:
  glm: { cli: zcode-cli }
heavy_mcps:
  playwright:
    transport: stdio
    cmd: ["npx", "-y", "@playwright/mcp"]
presets:
  glm-only:
    label: 全 GLM
    default: { model_family: glm, reasoning: high }
roles:
  implementer:
    label: 执行者
    archetype: execute
    enable_heavy_mcps: [playwright]
`)
	put(t, filepath.Join(s.Home, "workflows.yaml"), `
workflows:
  l1-quick:
    label: L1 轻量直通
    max_fix_rounds: 2
    stages:
      - id: execute
        label: 执行
        role: implementer
        freeze_tree: true
`)
	s.mu.Lock()
	s.hosts["worker"] = HostView{
		HostHello: protocol.HostHello{
			HostID: "worker",
			Harnesses: []protocol.HarnessCapability{{
				Name:      "zcode-cli",
				Driver:    "acp",
				Surface:   "cli",
				Available: true,
				Status:    "available",
				Models: []protocol.ModelCapability{{
					ID: "glm-5.4", Label: "GLM 5.4", Provider: "axonhub",
					ReasoningLevels: []string{"low", "high", "max"}, DefaultReasoning: "high",
				}},
			}},
		},
		State: protocol.HostOnline,
	}
	s.mu.Unlock()

	catResp := apiStatus(t, s, "GET", "/local/catalog", nil)
	if catResp.Code != 200 {
		t.Fatalf("catalog failed: %d %s", catResp.Code, catResp.Body.String())
	}
	body := catResp.Body.String()
	if strings.Contains(body, `"syntax_error"`) || strings.Contains(body, `"workflows_error"`) || strings.Contains(body, `"agents_v2_error"`) {
		t.Fatalf("expected clean V2 catalog without legacy errors, got: %s", body)
	}

	// 验证 direct resolveExecution 兼容 V2 agents.yaml 并透传 HeavyMCPSpecs。
	dispatch := protocol.TaskDispatch{
		ProjectID:  "demo",
		TargetHost: "worker",
		Role:       "implementer",
		Selection:  protocol.Selection{Preset: "glm-only"},
	}
	if err := s.resolveExecution(&dispatch); err != nil {
		t.Fatalf("resolveExecution V2 failed: %v", err)
	}
	if dispatch.AgentName != "zcode-cli" || dispatch.Execution == nil || dispatch.Execution.ModelID != "glm-5.4" || dispatch.Execution.Provider != "axonhub" {
		t.Fatalf("unexpected V2 resolved dispatch: agent=%q exec=%+v", dispatch.AgentName, dispatch.Execution)
	}
	if dispatch.Execution.Loadout == nil || len(dispatch.Execution.Loadout.HeavyMCPSpecs) != 1 {
		t.Fatalf("expected HeavyMCPSpecs populated in direct V2 dispatch: %+v", dispatch.Execution.Loadout)
	}

	// 验证 plan vcs_and_scope、update-node reasoning_level 兼容字段。
	planResp := apiStatus(t, s, "POST", "/local/workflow/plan", map[string]any{
		"workflow_id":   "wf-compat",
		"project_id":    "demo",
		"template":      "l1-quick",
		"title":         "兼容字段测试",
		"prompt":        "检查参数",
		"vcs_and_scope": map[string]any{"baseline_commit": "abc123", "allowed_write_paths": []string{"src/**"}},
	})
	if planResp.Code != 200 {
		t.Fatalf("plan compat failed: %d %s", planResp.Code, planResp.Body.String())
	}
	updResp := apiStatus(t, s, "POST", "/local/workflow/update-node", map[string]any{
		"workflow_id":     "wf-compat",
		"stage_id":        "execute",
		"model":           "glm-5.4",
		"reasoning_level": "max",
	})
	if updResp.Code != 200 || !strings.Contains(updResp.Body.String(), `"reasoning":"max"`) {
		t.Fatalf("update-node reasoning_level compat failed: %d %s", updResp.Code, updResp.Body.String())
	}

	// 验证 V2 配置下直派 mode=desktop 携带 model/reasoning/executor 可正确解析桌面目标，且 walkthrough 主机 task_target.zero_spoiler=true。
	s.mu.Lock()
	s.hosts["macos"] = HostView{
		HostHello: protocol.HostHello{
			HostID: "macos",
			Harnesses: []protocol.HarnessCapability{{
				Name:      "zcode-desktop",
				Driver:    "cua-desktop",
				Surface:   "desktop",
				Available: true,
				Status:    "available",
				Models: []protocol.ModelCapability{{
					ID: "glm-5.4", Label: "GLM-5.4",
					ReasoningLevels: []string{"low", "high", "max"}, DefaultReasoning: "max",
				}},
			}},
		},
		SyncBundle: "walkthrough",
		State:      protocol.HostOnline,
	}
	s.mu.Unlock()
	deskDispatch := protocol.TaskDispatch{
		DispatchID: "dsp-desk-v2",
		ProjectID:  "demo",
		TargetHost: "macos",
		Mode:       "desktop",
		Role:       "walkthrough_verifier",
		Selection:  protocol.Selection{Model: "glm-5.4", Reasoning: "max", Executor: "zcode-desktop"},
	}
	if err := s.resolveExecution(&deskDispatch); err != nil {
		t.Fatalf("resolveExecution V2 desktop failed: %v", err)
	}
	if deskDispatch.AgentName != "" || deskDispatch.Execution == nil || deskDispatch.Execution.Harness != "zcode-desktop" || deskDispatch.Execution.ModelID != "glm-5.4" || deskDispatch.Execution.Reasoning != "max" {
		t.Fatalf("unexpected V2 desktop dispatch: agent=%q exec=%+v", deskDispatch.AgentName, deskDispatch.Execution)
	}

	// 验证 POST /local/config/save 校验并保存新版 V2 agents.yaml，且被 /local/catalog 立即读出。
	saveBad := apiStatus(t, s, "POST", "/local/config/save", map[string]any{
		"kind": "agents",
		"data": map[string]any{
			"roles": map[string]any{
				"bad_blind": map[string]any{"archetype": "walkthrough", "isolation": "zero_spoiler", "inject_skills": []string{"secret"}},
			},
		},
	})
	if saveBad.Code != 422 {
		t.Fatalf("expected 422 for invalid V2 zero_spoiler role with skills, got %d %s", saveBad.Code, saveBad.Body.String())
	}
	saveOK := apiStatus(t, s, "POST", "/local/config/save", map[string]any{
		"kind": "agents",
		"data": map[string]any{
			"model_routing": map[string]any{
				"glm": map[string]any{"cli": "dsh", "desktop": "zcode-desktop"},
			},
			"presets": map[string]any{
				"ui-saved": map[string]any{
					"label":   "界面保存预设",
					"default": map[string]any{"model_family": "glm", "reasoning": "max"},
				},
			},
		},
	})
	if saveOK.Code != 200 {
		t.Fatalf("expected 200 saving V2 agents.yaml, got %d %s", saveOK.Code, saveOK.Body.String())
	}
	catAfter := apiStatus(t, s, "GET", "/local/catalog", nil)
	if !strings.Contains(catAfter.Body.String(), `"ui-saved"`) || !strings.Contains(catAfter.Body.String(), `"cli":"dsh"`) {
		t.Fatalf("catalog did not reflect saved V2 agents.yaml: %s", catAfter.Body.String())
	}

	// 侧边栏「设置」依据 GET /local/config/agents 的 builtin_presets 禁用内置预设的删除：
	// 内置预设与用户配置按 ID 合并，删掉后会由内置默认补回；用户自建预设则可真正删除。
	getResp := apiStatus(t, s, "GET", "/local/config/agents", nil)
	var got struct {
		Revision       string            `json:"revision"`
		BuiltinPresets []string          `json:"builtin_presets"`
		Data           defaults.AgentsV2 `json:"data"`
	}
	if err := json.Unmarshal(getResp.Body.Bytes(), &got); err != nil || getResp.Code != 200 {
		t.Fatalf("config/get agents failed: %d %v %s", getResp.Code, err, getResp.Body.String())
	}
	if got.Revision == "" || strings.Join(got.BuiltinPresets, ",") != "balanced-mix,gemini-all,gpt-prime" {
		t.Fatalf("unexpected revision / builtin_presets: %q %v", got.Revision, got.BuiltinPresets)
	}
	if _, ok := got.Data.Presets["ui-saved"]; !ok {
		t.Fatalf("config/get should return merged presets incl. ui-saved: %+v", got.Data.Presets)
	}
	delete(got.Data.Presets, "ui-saved")
	delete(got.Data.Presets, "gemini-all")
	rt := apiStatus(t, s, "POST", "/local/config/save", map[string]any{"kind": "agents", "base_revision": got.Revision, "data": got.Data})
	if rt.Code != 200 {
		t.Fatalf("expected 200 saving merged data round-trip, got %d %s", rt.Code, rt.Body.String())
	}
	merged, _, err := defaults.LoadAgentsV2(s.Home)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := merged.Presets["ui-saved"]; ok {
		t.Fatalf("user preset ui-saved should be removed after round-trip save: %+v", merged.Presets)
	}
	if _, ok := merged.Presets["gemini-all"]; !ok {
		t.Fatalf("builtin preset gemini-all must be restored by default merge (hence not deletable): %+v", merged.Presets)
	}
}

func TestSlotExactModelWithFamilyRoutingAndHarnessOverride(t *testing.T) {
	s := testControl(t)
	s.projects["demo"] = defaults.Project{ID: "demo", RelPath: "demo", PrimaryHost: "worker"}
	put(t, filepath.Join(s.Home, "agents.yaml"), `
model_routing:
  glm:
    cli: zcode-cli
presets:
  glm-flagship:
    label: GLM 顶配
    default: { model_family: glm, model: GLM-5.4, reasoning: xhigh }
  turbo-review:
    label: 快速档审查
    default: { model_family: glm, model: glm-5.4-turbo, reasoning: high }
  pinned-zcli:
    label: 岗位指定工具
    default: { model_family: glm, model: glm-5.3-flash, harness: zcode-cli, reasoning: high }
  family-only:
    label: 只写家族
    default: { model_family: glm, reasoning: high }
`)
	s.mu.Lock()
	s.hosts["worker"] = HostView{HostHello: protocol.HostHello{
		HostID: "worker",
		Harnesses: []protocol.HarnessCapability{
			{Name: "zcode-cli", Driver: "acp", Surface: "cli", Available: true, Models: []protocol.ModelCapability{{
				ID: "account%3Abigmodel-individual-coding-plan/GLM-5.4", Label: "BigModel Individual Coding Plan: GLM-5.4",
				ReasoningLevels: []string{"low", "high", "max"}, DefaultReasoning: "max",
			}}},
			{Name: "dsh", Driver: "acp", Surface: "cli", Available: true, Models: []protocol.ModelCapability{
				{ID: "glm-5.3-flash", Label: "GLM-5.3-Flash", ReasoningLevels: []string{"off", "low", "high", "max"}, DefaultReasoning: "high"},
				{ID: "glm-5.4-turbo", Label: "GLM-5.4-Turbo", ReasoningLevels: []string{"off", "low", "high", "max"}, DefaultReasoning: "high"},
			}},
			// codebuddy 是 deepseek 家族的默认载体，同时也提供 GLM：家族推断应以模型 ID 为准而非工具载体。
			{Name: "codebuddy", Driver: "acp", Surface: "cli", Available: true, Models: []protocol.ModelCapability{
				{ID: "deepseek-v4.1-flash", Label: "DeepSeek-V4.1-Flash", ReasoningLevels: []string{"low", "high", "max"}, DefaultReasoning: "max"},
				{ID: "glm-5.4", Label: "GLM-5.4", ReasoningLevels: []string{"low", "high", "max"}, DefaultReasoning: "max"},
			}},
		},
	}, State: protocol.HostOnline}
	s.mu.Unlock()

	for _, tc := range []struct {
		name, preset, executor, model, wantHarness, wantModelID, wantFamily string
	}{
		{"槽位具体模型走家族路由，账号前缀 ID 按归一化匹配", "glm-flagship", "", "", "zcode-cli", "account%3Abigmodel-individual-coding-plan/GLM-5.4", "glm"},
		{"家族载体没有该模型时回退到提供该模型的工具", "turbo-review", "", "", "dsh", "glm-5.4-turbo", "glm"},
		{"岗位显式 harness 覆盖时不替换", "pinned-zcli", "", "", "zcode-cli", "glm-5.3-flash", "glm"},
		{"只写家族时沿用家族载体的默认型号", "family-only", "", "", "zcode-cli", "account%3Abigmodel-individual-coding-plan/GLM-5.4", "glm"},
		{"家族推断以模型 ID 为准而非工具默认载体", "", "codebuddy", "glm-5.4", "codebuddy", "glm-5.4", "glm"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dispatch := protocol.TaskDispatch{ProjectID: "demo", TargetHost: "worker", Selection: protocol.Selection{Preset: tc.preset, Executor: tc.executor, Model: tc.model}}
			if err := s.resolveExecution(&dispatch); err != nil {
				t.Fatalf("resolveExecution failed: %v", err)
			}
			exec := dispatch.Execution
			if exec == nil || exec.Harness != tc.wantHarness || exec.ModelID != tc.wantModelID || exec.Model != tc.wantFamily {
				t.Fatalf("unexpected resolution: %+v (want harness=%s model_id=%s family=%s)", exec, tc.wantHarness, tc.wantModelID, tc.wantFamily)
			}
		})
	}

	// 岗位显式指定的工具没有该模型：保留指定工具并给出告警，而不是悄悄换工具。
	agents, err := s.loadAgentsV2OrDefault()
	if err != nil {
		t.Fatalf("load agents: %v", err)
	}
	flow := &Workflow{ProjectID: "demo", Stages: []WorkflowStage{{ID: "review", Role: "reviewer"}}}
	if err := s.resolveStageBindingLocked(agents, "pinned-zcli", nil, &flow.Stages[0], agents.Roles["reviewer"], "worker", false, false); err != nil {
		t.Fatalf("resolveStageBindingLocked failed: %v", err)
	}
	stage := flow.Stages[0]
	if stage.Harness != "zcode-cli" || !strings.Contains(stage.Warning, "glm-5.3-flash") {
		t.Fatalf("expected pinned harness with an unprobed-model warning, got %+v", stage)
	}
}

func TestPanelStateReturnsRecentWorkflows(t *testing.T) {
	s := testControl(t)
	archive := filepath.Join(s.Home, "workflows", "archive")
	if err := os.MkdirAll(archive, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	write := func(id string, updated time.Time, extra string) {
		raw := fmt.Sprintf(`{"workflow_id":%q,"project_id":"demo","session_id":"sess-%s","title":"流程 %s","template":"l2-standard","level":"L2","status":"completed","active_preset":"balanced-mix",
			"created_at":%q,"updated_at":%q,"input":{"prompt":"原始目标"},"catalog_hash":"sha256:deadbeef",
			"plan":{"version":1,"roles":{"executor":{"instructions":"很长的角色说明"}}},
			"stages":[{"id":"execute","label":"动手执行","role":"executor","archetype":"execute","status":"done","verdict":"pass","model_id":"glm-5.4","model_family":"glm","harness":"zcode-cli","reasoning":"max","prompt":"很长的阶段提示词","result":"%s","candidates":[{"harness":"dsh"}]}]%s}`,
			id, id, id, now.Add(-2*time.Hour).Format(time.RFC3339), updated.Format(time.RFC3339), strings.Repeat("结论", 900), extra)
		if err := os.WriteFile(filepath.Join(archive, id+".json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("wf-fresh", now.Add(-1*time.Minute), "")
	write("wf-stale", now.Add(-90*time.Minute), `,"session_ids":["sess-other"]`)
	write("wf-expired", now.Add(-(defaults.ArchiveMaxAge + time.Hour)), "")
	if err := os.WriteFile(filepath.Join(archive, "wf-broken.json"), []byte(`{"workflow_id":"wf-broken","title":`), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < defaults.ArchiveMaxCount+5; i++ {
		write(fmt.Sprintf("wf-bulk-%02d", i), now.Add(-time.Duration(i+2)*time.Minute), "")
	}

	recent := s.loadRecentWorkflows(now)
	if len(recent) != defaults.ArchiveMaxCount {
		t.Fatalf("expected at most %d recent workflows, got %d", defaults.ArchiveMaxCount, len(recent))
	}
	// 最新的排最前；超出 30 条上限的（wf-stale 与 bulk-29）和超过 7 天的（wf-expired）都不返回。
	if recent[0].WorkflowID != "wf-fresh" || recent[1].WorkflowID != "wf-bulk-00" || recent[len(recent)-1].WorkflowID != "wf-bulk-28" {
		t.Fatalf("recent workflows must be ordered by updated_at desc: first=%s second=%s last=%s", recent[0].WorkflowID, recent[1].WorkflowID, recent[len(recent)-1].WorkflowID)
	}
	for _, f := range recent {
		if f.WorkflowID == "wf-expired" || f.WorkflowID == "wf-stale" || f.WorkflowID == "wf-bulk-29" {
			t.Fatalf("workflow %s beyond the archive limits must be excluded", f.WorkflowID)
		}
	}
	fresh := recent[0]
	if fresh.Input != nil || fresh.Plan != nil || fresh.CatalogHash != "" || fresh.Stages[0].Prompt != "" || fresh.Stages[0].Candidates != nil {
		t.Fatalf("recent workflow must drop prompt, input, plan snapshot and candidates: %+v", fresh)
	}
	if len(fresh.Stages[0].Result) > 1100 || fresh.Stages[0].Verdict != "pass" || fresh.Stages[0].ModelID != "glm-5.4" || fresh.Title != "流程 wf-fresh" {
		t.Fatalf("recent workflow must keep truncated stage results: %+v", fresh.Stages[0])
	}
	// 归档文件本身不被修改：只读加载。
	if _, err := os.Stat(filepath.Join(archive, "wf-expired.json")); err != nil {
		t.Fatalf("loadRecentWorkflows must not touch archive files: %v", err)
	}

	// 无归档目录时返回空数组而不是 null。
	empty := testControl(t)
	if got := empty.loadRecentWorkflows(now); got == nil || len(got) != 0 {
		t.Fatalf("expected empty slice without archive dir, got %#v", got)
	}

	rec := httptest.NewRecorder()
	s.state(rec, httptest.NewRequest(http.MethodGet, "/local/state?view=panel", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("panel state: %d %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		RecentWorkflows   []Workflow                           `json:"recent_workflows"`
		WorkflowTemplates map[string]defaults.WorkflowTemplate `json:"workflow_templates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.RecentWorkflows == nil || len(payload.RecentWorkflows) != defaults.ArchiveMaxCount || payload.WorkflowTemplates == nil {
		t.Fatalf("panel state must include recent_workflows array and workflow_templates: recent=%d templates=%d", len(payload.RecentWorkflows), len(payload.WorkflowTemplates))
	}
	if strings.Contains(rec.Body.String(), "很长的阶段提示词") || strings.Contains(rec.Body.String(), "原始目标") {
		t.Fatal("panel state must not leak archived prompts")
	}
}

func TestCrossHostRoutingAndWorkflowPreview(t *testing.T) {
	s := testControl(t)
	s.projects["demo"] = defaults.Project{ID: "demo", RelPath: "demo", PrimaryHost: "worker"}
	s.mu.Lock()
	s.hosts["worker"] = HostView{
		State:       protocol.HostOnline,
		DisplayName: "Linux worker",
		HostHello: protocol.HostHello{
			HostID: "worker",
			Harnesses: []protocol.HarnessCapability{
				{
					Name: "agy-cli", Driver: "acp", Surface: "cli", Available: true,
					Models: []protocol.ModelCapability{
						{ID: "gemini-helium", Label: "Gemini Helium", Provider: "gemini", ReasoningLevels: []string{"low", "high"}, DefaultReasoning: "high"},
					},
				},
				{
					Name: "zcode-cli", Driver: "acp", Surface: "cli", Available: true,
					Models: []protocol.ModelCapability{
						{ID: "account%3Abigmodel-individual-coding-plan/GLM-5.4", Label: "BigModel Individual Coding Plan: GLM-5.4", Provider: "glm", ReasoningLevels: []string{"low", "high", "max"}, DefaultReasoning: "high"},
					},
				},
				{
					Name: "dsh", Driver: "acp", Surface: "cli", Available: true,
					Models: []protocol.ModelCapability{
						{ID: "glm-5.4-turbo", Label: "GLM-5.4-Turbo", Provider: "glm", ReasoningLevels: []string{"low", "high", "max"}, DefaultReasoning: "high"},
					},
				},
				{
					Name: "codebuddy", Driver: "acp", Surface: "cli", Available: true,
					Models: []protocol.ModelCapability{
						{ID: "deepseek-v4.1-flash", Label: "DeepSeek V4.1 Flash", Provider: "deepseek", ReasoningLevels: []string{"low", "high", "max"}, DefaultReasoning: "max"},
					},
				},
			},
		},
	}
	s.hosts["macos"] = HostView{
		State:       protocol.HostOnline,
		DisplayName: "MacBook Pro",
		HostHello: protocol.HostHello{
			HostID: "macos",
			Harnesses: []protocol.HarnessCapability{
				{
					Name: "antigravity-app", Driver: "cua-desktop", Surface: "desktop", Available: true,
					Models: []protocol.ModelCapability{
						{ID: "gemini-helium", Label: "Gemini Helium", Provider: "gemini", ReasoningLevels: []string{"low", "high"}, DefaultReasoning: "high"},
					},
				},
				{
					Name: "chatgpt-desktop", Driver: "cua-desktop", Surface: "desktop", Available: true,
					Models: []protocol.ModelCapability{
						{ID: "gpt-6.3-astra", Label: "GPT-6.3-Astra", Provider: "gpt", ReasoningLevels: []string{"low", "medium", "high", "xhigh"}, DefaultReasoning: "medium"},
					},
				},
			},
		},
	}
	s.mu.Unlock()

	// 1. l3-full 计划在主工作机为无头 worker、桌面机 macos 在线时，桌面阶段自动路由到 macos 且零告警。
	planResp := apiStatus(t, s, "POST", "/local/workflow/plan", map[string]any{
		"workflow_id": "wf-l3-cross",
		"project_id":  "demo",
		"template":    "l3-full",
		"title":       "跨机桌面自动路由",
		"prompt":      "完整协同验证",
		"ui_changed":  true,
		"session_id":  "main",
	})
	if planResp.Code != 200 {
		t.Fatalf("plan l3-full failed: %d %s", planResp.Code, planResp.Body.String())
	}
	var planned struct {
		Workflow Workflow `json:"workflow"`
	}
	if err := json.Unmarshal(planResp.Body.Bytes(), &planned); err != nil {
		t.Fatal(err)
	}
	byStage := map[string]WorkflowStage{}
	for _, st := range planned.Workflow.Stages {
		byStage[st.ID] = st
	}
	for _, desktopStage := range []string{"ui_design", "walkthrough"} {
		st := byStage[desktopStage]
		if st.HostID != "macos" || st.Warning != "" || st.WarningLevel != "" {
			t.Fatalf("stage %s should route to macos with zero warning, got %+v", desktopStage, st)
		}
	}
	if st := byStage["execute"]; st.HostID != "worker" || st.ModelLabel != "GLM-5.4" || st.Warning != "" {
		t.Fatalf("execute stage should stay on worker with cleaned model label GLM-5.4, got %+v", st)
	}

	// 2. POST /local/workflow/preview 返回桌面阶段路由到 macos、host_name 与清洗后的 model_label。
	prevResp := apiStatus(t, s, "POST", "/local/workflow/preview", map[string]any{
		"template":   "l3-full",
		"project_id": "demo",
	})
	if prevResp.Code != 200 {
		t.Fatalf("preview failed: %d %s", prevResp.Code, prevResp.Body.String())
	}
	var preview WorkflowPreviewResponse
	if err := json.Unmarshal(prevResp.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	l3 := preview.Templates["l3-full"]
	pByID := map[string]WorkflowPreviewStage{}
	for _, st := range l3.Stages {
		pByID[st.ID] = st
	}
	for _, id := range []string{"ui_design", "walkthrough"} {
		st := pByID[id]
		if st.HostID != "macos" || st.HostName != "MacBook Pro" || st.Warning != "" || st.WarningLevel != "" {
			t.Fatalf("preview %s mismatch: %+v", id, st)
		}
	}
	if st := pByID["execute"]; st.HostID != "worker" || st.HostName != "Linux worker" || st.ModelLabel != "GLM-5.4" || st.Warning != "" || st.WarningLevel != "" {
		t.Fatalf("preview execute mismatch: %+v", st)
	}
	if !pByID["accept"].GateOnly || pByID["accept"].HumanGate != "accept" {
		t.Fatalf("preview accept should be gate_only: %+v", pByID["accept"])
	}

	// 3. preset_override / model_routing 覆盖实时生效且无任何磁盘或内存流程副作用。
	s.mu.Lock()
	wfCountBefore := len(s.workflows)
	s.mu.Unlock()
	draftResp := apiStatus(t, s, "POST", "/local/workflow/preview", map[string]any{
		"template":   "l1-quick",
		"project_id": "demo",
		"model_routing": map[string]any{
			"glm": map[string]any{"cli": "dsh"},
		},
		"preset_override": map[string]any{
			"label": "草稿预设",
			"slots": map[string]any{
				"execute": map[string]any{"model_family": "glm", "model": "glm-5.4-turbo", "reasoning": "max"},
			},
		},
	})
	if draftResp.Code != 200 {
		t.Fatalf("draft preview failed: %d %s", draftResp.Code, draftResp.Body.String())
	}
	var draft WorkflowPreviewResponse
	if err := json.Unmarshal(draftResp.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	execDraft := draft.Templates["l1-quick"].Stages[0]
	if execDraft.Harness != "dsh" || execDraft.ModelID != "glm-5.4-turbo" || execDraft.ModelLabel != "GLM-5.4-Turbo" || execDraft.Reasoning != "max" {
		t.Fatalf("draft preview override mismatch: %+v", execDraft)
	}
	s.mu.Lock()
	wfCountAfter := len(s.workflows)
	s.mu.Unlock()
	if wfCountAfter != wfCountBefore {
		t.Fatalf("preview must not mutate s.workflows: before=%d after=%d", wfCountBefore, wfCountAfter)
	}
	if _, err := os.Stat(filepath.Join(s.Home, "agents.yaml")); !os.IsNotExist(err) {
		t.Fatalf("preview must not write agents.yaml: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Home, "state.json")); !os.IsNotExist(err) {
		t.Fatalf("preview must not write state.json: %v", err)
	}

	// 4. GET /local/state?view=panel 返回 workflow_previews 且保留 workflow_templates / recent_workflows。
	panelResp := apiStatus(t, s, "GET", "/local/state?view=panel&project_id=demo", nil)
	if panelResp.Code != 200 {
		t.Fatalf("panel state failed: %d %s", panelResp.Code, panelResp.Body.String())
	}
	var panel struct {
		WorkflowTemplates map[string]defaults.WorkflowTemplate `json:"workflow_templates"`
		RecentWorkflows   []Workflow                           `json:"recent_workflows"`
		WorkflowPreviews  map[string]WorkflowPreviewTemplate   `json:"workflow_previews"`
	}
	if err := json.Unmarshal(panelResp.Body.Bytes(), &panel); err != nil {
		t.Fatal(err)
	}
	if len(panel.WorkflowTemplates) == 0 || panel.RecentWorkflows == nil || len(panel.WorkflowPreviews) == 0 {
		t.Fatalf("panel state missing expected workflow fields: templates=%d recent=%v previews=%d", len(panel.WorkflowTemplates), panel.RecentWorkflows != nil, len(panel.WorkflowPreviews))
	}
	pL3 := panel.WorkflowPreviews["l3-full"].Stages
	foundMacWalk := false
	for _, st := range pL3 {
		if st.ID == "walkthrough" && st.HostID == "macos" && st.HostName == "MacBook Pro" && st.WarningLevel == "" {
			foundMacWalk = true
		}
	}
	if !foundMacWalk {
		t.Fatalf("panel workflow_previews did not route walkthrough to macos: %+v", pL3)
	}
}
