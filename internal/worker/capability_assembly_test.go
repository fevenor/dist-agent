package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func TestDirSnapshotAndNonGitFreeze(t *testing.T) {
	projRoot := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(projRoot))
	dir := filepath.Join(projRoot, "notes-proj")
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "tmp"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "report.md"), []byte("hello v1"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tmp", "scratch.txt"), []byte("ignored tmp"), 0600); err != nil {
		t.Fatal(err)
	}
	// 制造指向自身父目录的符号链接循环，验证 DirSnapshot 跳过符号链接不陷入死循环。
	_ = os.Symlink(dir, filepath.Join(dir, "docs", "loop"))

	fp1, files1, err := DirSnapshot(dir)
	if err != nil {
		t.Fatalf("DirSnapshot failed: %v", err)
	}
	if !strings.HasPrefix(fp1, "sha256:") || len(files1) != 1 || files1["docs/report.md"] == "" {
		t.Fatalf("unexpected snapshot: fp=%q files=%+v", fp1, files1)
	}
	if _, hasTmp := files1["tmp/scratch.txt"]; hasTmp {
		t.Fatal("tmp/ should be excluded from DirSnapshot")
	}

	// 修改 tmp/ 内文件不应改变指纹。
	if err := os.WriteFile(filepath.Join(dir, "tmp", "scratch.txt"), []byte("changed tmp"), 0600); err != nil {
		t.Fatal(err)
	}
	tree1, err := Tree(dir)
	if err != nil || tree1 != fp1 {
		t.Fatalf("Tree on non-git dir changed after tmp write: got=%q want=%q err=%v", tree1, fp1, err)
	}

	// 通过 Worker.Git 进行非 Git 冻结与校验，并保存到 policy.json。
	home := t.TempDir()
	w, err := New(home, defaults.WorkerConfig{HostID: "w1", ProjectsRoot: projRoot, AuthToken: "tok"}, "dev", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.ConfigureProject(defaults.Project{ID: "notes", RelPath: "notes-proj", MCPBackend: "none"}); err != nil {
		t.Fatal(err)
	}
	candAny, err := w.Git("task.freeze", protocol.GitRequest{ProjectID: "notes", TaskID: "tsk-1"})
	if err != nil {
		t.Fatalf("non-git task.freeze failed: %v", err)
	}
	cand := candAny.(protocol.Candidate)
	if cand.TreeHash != fp1 || cand.BaselineCommit != "" {
		t.Fatalf("unexpected candidate: %+v", cand)
	}
	if _, err := w.Git("task.verify", protocol.GitRequest{ProjectID: "notes", TaskID: "tsk-1", CandidateTreeHash: fp1}); err != nil {
		t.Fatalf("non-git task.verify failed: %v", err)
	}
	if _, err := w.Git("task.commit", protocol.GitRequest{ProjectID: "notes", TaskID: "tsk-1", BaselineCommit: "abc", CandidateTreeHash: fp1, Message: "msg"}); err == nil {
		t.Fatal("non-git task.commit should fail clearly")
	}

	// 修改业务文件后 Verify 应拦截漂移。
	if err := os.WriteFile(filepath.Join(dir, "docs", "report.md"), []byte("hello v2"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Verify(dir, protocol.GitRequest{CandidateTreeHash: fp1}); err == nil || !strings.Contains(err.Error(), "漂移") {
		t.Fatalf("expected drift error, got: %v", err)
	}

	// 验证 runner.go 在非 Git 目录可对比启动前后快照算出 task_changed_files 与指纹。
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip(err)
	}
	store := Store{Home: home}
	r := Run{
		ProjectDir: dir,
		Request: protocol.TaskDispatch{
			DispatchID: "nongit-run",
			TaskID:     "t-nongit",
			ProjectID:  "notes",
			Mode:       "background",
			TimeoutSec: 30,
			Reporting:  protocol.ReportingSpec{RequireTreeHash: true, RequireChangedFiles: true},
		},
		Template: defaults.AgentTemplate{
			Runtime: "custom",
			Cmd:     []string{python, "-c", "open('docs/summary.txt','w').write('done')"},
		},
	}
	if err := store.Create(&r); err != nil {
		t.Fatal(err)
	}
	if err := ExecuteRun(home, "nongit-run"); err != nil {
		t.Fatal(err)
	}
	got, err := store.Read("nongit-run")
	if err != nil {
		t.Fatal(err)
	}
	if got.Event.Event != "completed" || !got.Event.TaskChangedFilesKnown || !slices.Equal(got.Event.TaskChangedFiles, []string{"docs/summary.txt"}) {
		t.Fatalf("non-git runner incremental changes failed: %+v", got.Event)
	}
	if !strings.HasPrefix(got.Event.NewTreeHash, "sha256:") || got.Event.ContentFingerprint != got.Event.NewTreeHash {
		t.Fatalf("non-git runner fingerprints missing: %+v", got.Event)
	}
}

func TestDesktopDispatchIncludesTarget(t *testing.T) {
	w := newTestWorker(t)
	w.Desktop = true
	if err := os.MkdirAll(filepath.Join(w.Config.ProjectsRoot, "demo"), 0700); err != nil {
		t.Fatal(err)
	}
	q := protocol.TaskDispatch{
		DispatchID:  "dsp-desktop-target",
		TaskID:      "tsk-walk",
		ProjectID:   "demo",
		Mode:        "desktop",
		AgentName:   "zcode-desktop",
		SessionMode: "new",
		Selection: protocol.Selection{
			Model:     "fallback-model",
			Reasoning: "medium",
		},
		Execution: &protocol.Execution{
			Harness:   "antigravity-app",
			Driver:    "cua-desktop",
			Surface:   "desktop",
			ModelID:   "gemini-3-pro",
			Reasoning: "high",
			Loadout: &protocol.Loadout{
				Persona:      "walkthrough",
				Instructions: "仅按用户视角试用界面",
				BlockNative:  []string{"repo-context", "memory"},
				Isolation:    "zero_spoiler",
			},
		},
		Payload: protocol.DispatchPayload{
			Prompt:         "验证登录流程",
			CompletionMode: "file_sentinel",
		},
	}
	accepted, err := w.Dispatch(q)
	if err != nil {
		t.Fatalf("desktop Dispatch failed: %v", err)
	}
	target, ok := accepted["desktop_target"].(map[string]any)
	if !ok {
		t.Fatalf("missing desktop_target in accepted: %+v", accepted)
	}
	if target["harness"] != "antigravity-app" || target["model"] != "gemini-3-pro" || target["reasoning"] != "high" || target["zero_spoiler"] != true {
		t.Fatalf("unexpected desktop_target: %+v", target)
	}
	prompt, _ := accepted["ignition_prompt"].(string)
	for _, want := range []string{"antigravity-app", "gemini-3-pro", "high", "零剧透隔离要求", "/internal/hook", "dsp-desktop-target.done"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("ignition_prompt missing %q:\n%s", want, prompt)
		}
	}
	// 验证存储中完整保留了 Execution 与 Loadout。
	saved, err := w.Store.Read(q.DispatchID)
	if err != nil || saved.Request.Execution == nil || saved.Request.Execution.Loadout == nil || saved.Request.Execution.Loadout.Isolation != "zero_spoiler" {
		t.Fatalf("desktop Dispatch did not persist Execution/Loadout: %+v err=%v", saved.Request, err)
	}
	// 幂等重入仍返回 desktop_target。
	again, err := w.Dispatch(q)
	if err != nil || again["already_exists"] != true || again["desktop_target"] == nil {
		t.Fatalf("idempotent desktop Dispatch failed: %+v err=%v", again, err)
	}
}

func TestPrepareRuntimeThreeLayerAssembly(t *testing.T) {
	home, native, project := t.TempDir(), t.TempDir(), t.TempDir()
	_ = AtomicWrite(filepath.Join(home, "synced/dev/AGENTS.md"), []byte("dev base rules"), 0600)
	_ = AtomicWrite(filepath.Join(home, "synced/walkthrough/AGENTS.md"), []byte("walkthrough minimal"), 0600)
	_ = AtomicWrite(filepath.Join(home, "synced/dev/skills/clear-expression/SKILL.md"), []byte("# Clear Expression\nWrite clearly."), 0600)
	_ = AtomicWrite(filepath.Join(home, "synced/dev/global-mcp.yaml"), []byte("mcpServers:\n  playwright-heavy:\n    transport: stdio\n    cmd: [\"npx\", \"-y\", \"@playwright/mcp@latest\"]\n  remote-http:\n    transport: http\n    url: http://heavy.invalid/mcp\n"), 0600)

	// 1) 普通模式默认放行：AGY ACP 加 --include-default-customizations=true；未声明 EnableHeavyMCPs 不挂重型 MCP。
	agyStd, err := prepareRuntime(home, "dev", "agy-cli", "new", project, map[string]string{
		"dispatch_id": "agy-std", "executable": "agy", "runtime": "agy", "transport": "acp",
	}, &protocol.Execution{
		Harness: "agy-cli",
		Loadout: &protocol.Loadout{Persona: "designer", Isolation: "standard"},
	})
	if err != nil {
		t.Fatalf("AGY standard failed: %v", err)
	}
	if !slices.Contains(agyStd.Args, "--include-default-customizations=true") || len(agyStd.MCPServers) != 0 {
		t.Fatalf("unexpected AGY standard runtime: %+v", agyStd)
	}

	// 2) AGY zero_spoiler 自动加 --include-default-customizations=false，不注入 dev skill 与重型 MCP。
	agyZero, err := prepareRuntime(home, "dev", "agy-cli", "new", project, map[string]string{
		"dispatch_id": "agy-zero", "executable": "agy", "runtime": "agy", "transport": "acp",
	}, &protocol.Execution{
		Harness: "agy-cli",
		Loadout: &protocol.Loadout{
			Isolation:    "zero_spoiler",
			InjectSkills: []string{"clear-expression"},
			BlockNative:  []string{"repo-context", "memory"},
		},
	})
	if err != nil {
		t.Fatalf("AGY zero_spoiler failed: %v", err)
	}
	if !slices.Contains(agyZero.Args, "--include-default-customizations=false") {
		t.Fatalf("AGY zero_spoiler missing flag: %+v", agyZero.Args)
	}
	if strings.Contains(agyZero.PromptPrefix, "Clear Expression") || !strings.Contains(agyZero.PromptPrefix, "零剧透隔离模式") || len(agyZero.MCPServers) != 0 {
		t.Fatalf("AGY zero_spoiler leaked dev skill or mcp: %+v", agyZero)
	}

	// 3) 通用 ACP（zcode-cli）注入全局 Skill 前置指导、缺失 Skill 降级不报错、并按需挂载重型 MCP。
	zcodeRT, err := prepareRuntime(home, "dev", "zcode-cli", "new", project, map[string]string{
		"dispatch_id": "zcode-heavy", "executable": "z-cli", "runtime": "acp", "transport": "acp",
	}, &protocol.Execution{
		Harness: "zcode-cli",
		Loadout: &protocol.Loadout{
			Persona:         "executor",
			Instructions:    "保持测试覆盖",
			InjectSkills:    []string{"clear-expression", "non-existent-skill"},
			EnableHeavyMCPs: []string{"playwright-heavy", "remote-http"},
		},
	})
	if err != nil {
		t.Fatalf("zcode-cli loadout failed: %v", err)
	}
	for _, want := range []string{"dev base rules", "角色人设：executor", "保持测试覆盖", "Clear Expression", "Write clearly."} {
		if !strings.Contains(zcodeRT.PromptPrefix, want) {
			t.Fatalf("zcode PromptPrefix missing %q:\n%s", want, zcodeRT.PromptPrefix)
		}
	}
	if len(zcodeRT.MCPServers) != 2 {
		t.Fatalf("expected 2 heavy MCPs, got %+v", zcodeRT.MCPServers)
	}

	// 4) 验证 buildACPMCPServers 根据服务端 caps 过滤 http MCP、保留 stdio MCP。
	filtered, warnings := buildACPMCPServers(zcodeRT.MCPServers, map[string]bool{"mcp_http": false})
	if len(filtered) != 1 || filtered[0]["name"] != "playwright-heavy" || len(warnings) != 1 {
		t.Fatalf("unexpected caps filtering: servers=%+v warnings=%v", filtered, warnings)
	}
	allAllowed, warnings2 := buildACPMCPServers(zcodeRT.MCPServers, map[string]bool{"mcp_http": true})
	if len(allAllowed) != 2 || len(warnings2) != 0 {
		t.Fatalf("expected both stdio and http MCPs when mcp_http=true: %+v warnings=%v", allAllowed, warnings2)
	}

	// 5) 验证 Codex 在 standard 下不挂未声明的 heavy MCP，在 block_native 时精确屏蔽对应能力。
	codexStd, err := prepareRuntime(home, "dev", "codex-cli", "new", project, map[string]string{
		"dispatch_id": "codex-std", "user_home": native,
	}, &protocol.Execution{
		Loadout: &protocol.Loadout{BlockNative: []string{"memory"}},
	})
	if err != nil {
		t.Fatalf("codex block_native failed: %v", err)
	}
	cfgBytes, err := os.ReadFile(filepath.Join(strings.TrimPrefix(codexStd.Env[0], "CODEX_HOME="), "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cfgBytes), "playwright-heavy") || !strings.Contains(string(cfgBytes), "memories = false") {
		t.Fatalf("unexpected codex config.toml:\n%s", cfgBytes)
	}
}

func TestHarnessProbeHelperProcess(t *testing.T) {
	switch os.Getenv("DIST_AGENT_HARNESS_PROBE_MODE") {
	case "acp":
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentInfo":{"name":"zcode-acp","version":"1.2.3"},"agentCapabilities":{"sessionCapabilities":{"close":{}}}}}`+"\n", req.ID)
			case "session/new":
				fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"sess-p1","configOptions":[{"id":"model","category":"model","currentValue":"glm-5","options":[{"value":"glm-5","name":"GLM-5"}]},{"id":"thought_level","category":"thought_level","currentValue":"high","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"}]}]}}`+"\n", req.ID)
			case "session/close":
				fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%s,"result":{}}`+"\n", req.ID)
			}
		}
		os.Exit(0)
	case "codex":
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				fmt.Fprintf(os.Stdout, `{"id":%s,"result":{"userAgent":"codex-cli/2.0"}}`+"\n", req.ID)
			case "model/list":
				fmt.Fprintf(os.Stdout, `{"id":%s,"result":{"data":[{"id":"gpt-5.3","displayName":"GPT-5.3","isDefault":true,"supportedReasoningEfforts":["low","medium","high"]}]}}`+"\n", req.ID)
			}
		}
		os.Exit(0)
	}
}

func TestProbeAllHarnessesCanonicalNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX wrapper script test")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home, proj := t.TempDir(), t.TempDir()

	// 创建仅触发相应模式 helper 的轻量包装脚本，分别伪装 z-cli / agy / codex / cua-driver。
	// 使用隔离 PATH 避免单测拉起宿主机真实安装的外部 CLI 导致慢超时。
	binDir := t.TempDir()
	writeWrapper := func(name, mode string) string {
		p := filepath.Join(binDir, name)
		script := fmt.Sprintf("#!/bin/sh\nDIST_AGENT_HARNESS_PROBE_MODE=%s exec %q -test.run=^TestHarnessProbeHelperProcess$ \"$@\"\n", mode, exe)
		if err := os.WriteFile(p, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	zcliExe := writeWrapper("z-cli", "acp")
	agyExe := writeWrapper("agy", "acp")
	codexExe := writeWrapper("codex", "codex")
	cuaExe := writeWrapper("cua-driver", "acp")
	t.Setenv("PATH", binDir)

	cfg := defaults.WorkerConfig{
		HostID:       "w-probe",
		ProjectsRoot: proj,
		AuthToken:    "tok",
		Overrides: defaults.Overrides{
			AgentTemplates: map[string]defaults.AgentTemplate{
				"z-cli":           {Driver: "acp", Surface: "cli", Runtime: "acp", Transport: "acp", Cmd: []string{zcliExe}},
				"antigravity-cli": {Driver: "acp", Surface: "cli", Runtime: "agy", Transport: "acp", Cmd: []string{agyExe}},
				"codex":           {Driver: "codex", Surface: "cli", Runtime: "codex", Cmd: []string{codexExe}},
			},
			DesktopApps: map[string]defaults.DesktopAppSpec{
				"zcode-desktop": {
					DisplayName: "ZCode Desktop",
					Models: []protocol.ModelCapability{
						{ID: "glm-5", Label: "GLM-5", ReasoningLevels: []string{"low", "high"}, DefaultReasoning: "high"},
					},
				},
			},
		},
	}
	_ = cuaExe
	w, err := New(home, cfg, "dev", true)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 刚 New 完成时：已完成同步去重归一并标 unprobed，包含 desktop_apps，且未拉起外部进程。
	initHello := w.Hello()
	names := make([]string, 0, len(initHello.Harnesses))
	byName := map[string]protocol.HarnessCapability{}
	for _, h := range initHello.Harnesses {
		names = append(names, h.Name)
		byName[h.Name] = h
	}
	for _, canonical := range []string{"codex-cli", "agy-cli", "zcode-cli", "zcode-desktop"} {
		if _, ok := byName[canonical]; !ok {
			t.Fatalf("missing canonical harness %q in %v", canonical, names)
		}
	}
	for _, alias := range []string{"z-cli", "antigravity-cli", "codex"} {
		if _, dup := byName[alias]; dup {
			t.Fatalf("alias %q was not deduplicated into canonical name: %v", alias, names)
		}
	}
	if byName["zcode-cli"].Status != "unprobed" || byName["zcode-desktop"].Surface != "desktop" || byName["zcode-desktop"].Driver != "cua-desktop" {
		t.Fatalf("unexpected initial harnesses state: %+v", byName)
	}
	// 未安装的内置默认模板（如 codebuddy / dsh）不应作为 unavailable 噪声上报。
	for _, missing := range []string{"codebuddy", "dsh"} {
		if _, leaked := byName[missing]; leaked {
			t.Fatalf("uninstalled built-in CLI %q should not be reported: %+v", missing, byName[missing])
		}
	}

	// 用户显式覆盖配置但命令缺失的入口仍应上报 unavailable 供排查（且清空 PATH 确保不混入测试环境里的假二进制）。
	t.Setenv("PATH", t.TempDir())
	missingOverrideCfg := defaults.WorkerConfig{
		HostID:       "w-override-missing",
		ProjectsRoot: proj,
		AuthToken:    "tok",
		Overrides: defaults.Overrides{
			AgentTemplates: map[string]defaults.AgentTemplate{
				"custom-missing": {Driver: "acp", Surface: "cli", Runtime: "acp", Transport: "acp", Cmd: []string{"no-such-cli-bin-xyz"}},
			},
		},
	}
	wMissing, err := New(t.TempDir(), missingOverrideCfg, "dev", false)
	if err != nil {
		t.Fatal(err)
	}
	missingMap := map[string]protocol.HarnessCapability{}
	for _, h := range wMissing.Hello().Harnesses {
		missingMap[h.Name] = h
	}
	if len(missingMap) != 1 || missingMap["custom-missing"].Status != "unavailable" || missingMap["custom-missing"].Available {
		t.Fatalf("expected only explicit missing override to be reported unavailable, got: %+v", missingMap)
	}

	// 2. 执行 ProbeAllHarnesses 并验证自动补发 host.hello 与模型/思考档位缓存更新。
	var mu sync.Mutex
	var emitted []protocol.Envelope
	w.SetEmitter(func(env protocol.Envelope) {
		mu.Lock()
		emitted = append(emitted, env)
		mu.Unlock()
	})
	probed := w.ProbeAllHarnesses(context.Background())
	probedMap := map[string]protocol.HarnessCapability{}
	for _, h := range probed {
		probedMap[h.Name] = h
	}
	if z := probedMap["zcode-cli"]; !z.Available || z.Status != "available" || z.Version != "1.2.3" || len(z.Models) != 1 || z.Models[0].ID != "glm-5" || z.Models[0].DefaultReasoning != "high" {
		t.Fatalf("unexpected probed zcode-cli: %+v", z)
	}
	if cx := probedMap["codex-cli"]; !cx.Available || len(cx.Models) != 1 || cx.Models[0].ID != "gpt-5.3" || !reflect.DeepEqual(cx.Models[0].ReasoningLevels, []string{"low", "medium", "high"}) {
		t.Fatalf("unexpected probed codex-cli: %+v", cx)
	}
	mu.Lock()
	emittedCount := len(emitted)
	var lastHello protocol.HostHello
	if emittedCount > 0 {
		_ = json.Unmarshal(emitted[emittedCount-1].Payload, &lastHello)
	}
	mu.Unlock()
	if emittedCount == 0 || len(lastHello.Harnesses) == 0 {
		t.Fatalf("expected ProbeAllHarnesses to emit host.hello update, count=%d", emittedCount)
	}

	// 3. 通过 HandleCommand("capabilities.probe") 刷新返回最新清单。
	res, err := w.HandleCommand(context.Background(), "capabilities.probe", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("capabilities.probe failed: %v", err)
	}
	resMap := res.(map[string]any)
	if len(resMap["harnesses"].([]protocol.HarnessCapability)) == 0 {
		t.Fatalf("capabilities.probe returned empty harnesses: %+v", resMap)
	}
}

func TestIndependentRONotZeroSpoilerAndHeavyMCPSpecs(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	skillDir := filepath.Join(home, "synced", "dev", "skills", "clear-expression")
	if err := os.MkdirAll(skillDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: clear-expression\n---\n清晰表达"), 0600); err != nil {
		t.Fatal(err)
	}
	plan := &protocol.Execution{
		Harness:   "codebuddy",
		Runtime:   "acp",
		Transport: "acp",
		Isolation: "independent_ro",
		Loadout: &protocol.Loadout{
			Isolation:       "independent_ro",
			InjectSkills:    []string{"clear-expression"},
			EnableHeavyMCPs: []string{"playwright"},
			HeavyMCPSpecs: map[string]protocol.HeavyMCPSpec{
				"playwright": {
					Name:      "playwright",
					Transport: "stdio",
					Cmd:       []string{"npx", "-y", "@playwright/mcp"},
				},
			},
		},
	}
	rt, err := prepareRuntime(home, "dev", "codebuddy", "new_clean", proj, map[string]string{
		"dispatch_id": "dsp-ro-1",
		"runtime":     "acp",
		"transport":   "acp",
		"executable":  "codebuddy",
	}, plan)
	if err != nil {
		t.Fatalf("prepareRuntime failed for independent_ro: %v", err)
	}
	if !strings.Contains(rt.PromptPrefix, "清晰表达") {
		t.Fatalf("independent_ro should retain injected skills, got promptPrefix=%q", rt.PromptPrefix)
	}
	if len(rt.MCPServers) != 1 || rt.MCPServers[0].Name != "playwright" || len(rt.MCPServers[0].Cmd) != 3 {
		t.Fatalf("expected heavy MCP spec passed through, got %+v", rt.MCPServers)
	}
	if isZeroSpoilerDispatch(protocol.TaskDispatch{SessionMode: "new_clean", Execution: plan}, "dev") {
		t.Fatal("independent_ro must not be misclassified as zero_spoiler")
	}
	if !isZeroSpoilerDispatch(protocol.TaskDispatch{
		SessionMode: "new_clean",
		Execution:   &protocol.Execution{Loadout: &protocol.Loadout{Isolation: "zero_spoiler"}},
	}, "dev") {
		t.Fatal("zero_spoiler loadout must be classified as zero_spoiler")
	}
}

func TestResolveACPModelChoiceWithoutProvider(t *testing.T) {
	opt := protocol.ACPConfigOption{
		ID:       "model",
		Category: "model",
		Options: []protocol.ACPConfigOptionValue{
			{Value: `["axonhub","glm-5.4"]`, Name: "GLM 5.4"},
			{Value: `["axonhub","deepseek-v4.1-flash"]`, Name: "DeepSeek"},
		},
	}
	got, _, ok := resolveACPModelChoice(opt, "", "glm-5.4", "max")
	if !ok || got != `["axonhub","glm-5.4"]` {
		t.Fatalf("expected match without provider, got ok=%v value=%q", ok, got)
	}
	got2, _, ok2 := resolveACPModelChoice(opt, "", "axonhub/deepseek-v4.1-flash", "max")
	if !ok2 || got2 != `["axonhub","deepseek-v4.1-flash"]` {
		t.Fatalf("expected match with provider/model, got ok=%v value=%q", ok2, got2)
	}
}

func TestDisabledHarnessesFiltered(t *testing.T) {
	home := t.TempDir()
	w, err := New(home, defaults.WorkerConfig{
		HostID:            "macos",
		ProjectsRoot:      t.TempDir(),
		DisabledHarnesses: []string{"dsh"},
	}, "dev", false)
	if err != nil {
		t.Fatal(err)
	}
	h := w.hello(false)
	for _, item := range h.Harnesses {
		if item.Name == "dsh" {
			t.Fatalf("expected dsh excluded from harnesses when disabled, got %+v", h.Harnesses)
		}
	}
	for _, name := range h.Agents {
		if name == "dsh" {
			t.Fatalf("expected dsh excluded from agents when disabled, got %v", h.Agents)
		}
	}
}
