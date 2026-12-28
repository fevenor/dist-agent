package defaults

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestAgentsExample(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "configs", "agents.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "agents.yaml"), b, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, exists, err := LoadAgentsConfig(home)
	if err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatal("expected exists=true for agents.example.yaml")
	}
	if _, ok := cfg.MCPs["playwright"]; !ok {
		t.Fatal("expected playwright in example mcps")
	}
	if _, ok := cfg.Presets["balanced-mix"]; !ok {
		t.Fatal("expected balanced-mix preset")
	}
	if _, ok := cfg.Roles["dispute_reviewer"]; !ok {
		t.Fatal("expected dispute_reviewer role")
	}
	// 示例里的 designer 受限可写：只能改文档与提案目录，不碰业务源码。
	designer := cfg.Roles["designer"]
	if designer.ReadOnly || !reflect.DeepEqual(designer.AllowedWritePaths, []string{"docs/**", "openspec/**", "tmp/**"}) {
		t.Fatalf("unexpected designer in example: %+v", designer)
	}
	for id, role := range cfg.Roles {
		if len(role.InjectSkills) != 0 {
			t.Fatalf("example role %s must not bind a ghost skill by default: %+v", id, role.InjectSkills)
		}
	}
}

func TestLoadControlLocalWorkerOptionalFields(t *testing.T) {
	home := t.TempDir()
	// 文件不存在：零配置默认值。
	c, err := LoadControlLocalWorker(filepath.Join(home, "control-local", "worker.yaml"))
	if err != nil || !reflect.DeepEqual(c, WorkerConfig{}) {
		t.Fatal(c, err)
	}
	path := filepath.Join(home, "control-local", "worker.yaml")
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	_ = os.WriteFile(path, []byte("host_id: rogue\nauth_token: stolen\nhttp_listen: 0.0.0.0:9999\nprojects_root: /tmp\nmax_code_processes: 3\ncua_enabled: false\ndisabled_harnesses: [zcode-desktop]\noverrides:\n  desktop_apps:\n    chatgpt-desktop: {models: [{id: gpt-local}]}\n"), 0600)
	c, err = LoadControlLocalWorker(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.HostID != "" || c.AuthToken != "" || c.HTTPListen != "" || c.ProjectsRoot != "" {
		t.Fatalf("identity fields must never come from the optional file: %+v", c)
	}
	if c.MaxCodeProcesses != 3 || c.CUAEnabled == nil || *c.CUAEnabled || len(c.DisabledHarnesses) != 1 || c.Overrides.DesktopApps["chatgpt-desktop"].Models[0].ID != "gpt-local" {
		t.Fatalf("optional fields not loaded: %+v", c)
	}
	_ = os.WriteFile(path, []byte("max_code_processes: -1\n"), 0600)
	if _, err = LoadControlLocalWorker(path); err == nil {
		t.Fatal("negative max_code_processes must be rejected")
	}
	_ = os.WriteFile(path, []byte("overrides: {desktop_apps: {\"Bad Name\": {}}}\n"), 0600)
	if _, err = LoadControlLocalWorker(path); err == nil {
		t.Fatal("invalid desktop app id must be rejected")
	}
}

func TestWorkerThreeRequiredLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.yaml")
	_ = os.WriteFile(path, []byte("host_id: worker-a\ncontrol_ws_url: ws://127.0.0.1:7700/v1/ws\nauth_token: fixture\n"), 0600)
	c, e := LoadWorker(path)
	if e != nil {
		t.Fatal(e)
	}
	if c.HTTPListen != "0.0.0.0:7710" || c.ProjectsRoot == "" {
		t.Fatal(c)
	}
	projects, e := LoadProjects(filepath.Join(t.TempDir(), "missing.yaml"))
	if e != nil || len(projects) != 0 {
		t.Fatal(projects, e)
	}
}
func TestProjectBoundary(t *testing.T) {
	root := t.TempDir()
	_ = os.Mkdir(filepath.Join(root, "demo"), 0700)
	if _, e := ProjectDir(root, "demo"); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{"../other", "/absolute", `..\other`, "demo/../../other", "C:/other", ""} {
		if _, e := ProjectDir(root, p); e == nil {
			t.Fatal("accepted", p)
		}
	}
	outside := t.TempDir()
	if e := os.Symlink(outside, filepath.Join(root, "linked")); e == nil {
		if _, e := ProjectDir(root, "linked"); e == nil {
			t.Fatal("accepted escaping symlink")
		}
	}
}

func TestControlCronDefaultAndExplicitDisable(t *testing.T) {
	for _, tc := range []struct{ extra, want string }{{"", "0 9,21 * * *"}, {"sync_cron: \"\"\n", ""}, {"sync_cron: '*/5 * * * *'\n", "*/5 * * * *"}} {
		path := filepath.Join(t.TempDir(), "control.yaml")
		_ = os.WriteFile(path, []byte("auth_token: fixture\n"+tc.extra), 0600)
		c, e := LoadControl(path)
		if e != nil || c.SyncCron != tc.want {
			t.Fatal(c.SyncCron, e)
		}
		if c.NoProgressMin != 10 {
			t.Fatalf("expected default no_progress_min=10, got %d", c.NoProgressMin)
		}
	}
}

// agents.yaml 只有一套配置模型：重复键、未知顶层键与语义错误都按条目给出明确诊断，不再有旧版结构回退。
func TestParseAgentsConfigRejectsBrokenFiles(t *testing.T) {
	// 重复 YAML 键视为语法错误。
	_, err := ParseAgentsConfig([]byte("roles:\n  a: {label: A}\nroles:\n  b: {label: B}\n"))
	if err == nil || !strings.Contains(err.Error(), "重复 YAML 键") {
		t.Fatalf("expected duplicate key error, got %v", err)
	}
	// 未知顶层键（含已移除的旧版结构）被严格解析拒绝，并提示仅支持的四类顶层键。
	for _, raw := range []string{"harnesses: {}\n", "executors: {}\n", "unknown_top: 1\n"} {
		_, err := ParseAgentsConfig([]byte(raw))
		if err == nil || !strings.Contains(err.Error(), "model_routing / presets / mcps / roles") {
			t.Fatalf("expected strict unknown-key error for %q, got %v", raw, err)
		}
	}
	home := t.TempDir()
	_ = os.WriteFile(filepath.Join(home, "agents.yaml"), []byte("executors:\n  w1:\n    host: h1\n"), 0600)
	if _, exists, err := LoadAgentsConfig(home); err == nil || !exists {
		t.Fatalf("expected load error for removed top-level keys, got exists=%v err=%v", exists, err)
	}

	// 语义校验：MCP 传输方式、角色隔离与白名单逐项报错。
	for name, raw := range map[string]string{
		"mcp stdio without cmd":    "mcps:\n  a:\n    transport: stdio\n",
		"mcp http without url":     "mcps:\n  a:\n    transport: streamable-http\n",
		"mcp unknown transport":    "mcps:\n  a:\n    transport: grpc\n    url: http://x\n",
		"zero_spoiler with mcp":    "roles:\n  r:\n    archetype: walkthrough\n    isolation: zero_spoiler\n    enable_mcps: [a]\n",
		"zero_spoiler with skills": "roles:\n  r:\n    archetype: walkthrough\n    isolation: zero_spoiler\n    inject_skills: [s]\n",
		"invalid isolation":        "roles:\n  r:\n    archetype: plan\n    isolation: clean\n",
		"invalid archetype":        "roles:\n  r:\n    archetype: coding\n",
		"invalid surface":          "roles:\n  r:\n    surface: terminal\n",
		"invalid preferred host":   "roles:\n  r:\n    preferred_host: \"bad host!\"\n",
		"absolute write path":      "roles:\n  r:\n    allowed_write_paths: [\"/etc/**\"]\n",
		"escaping write path":      "roles:\n  r:\n    allowed_write_paths: [\"../x/**\"]\n",
	} {
		user, err := ParseAgentsConfig([]byte(raw))
		if err != nil {
			t.Fatalf("%s: syntax must parse, semantic validation should report: %v", name, err)
		}
		if _, err := ValidateAgentsConfig(user); err == nil {
			t.Fatalf("%s: expected validation error", name)
		}
	}

	// streamable-http / sse 带请求头的合法 MCP 可加载，并保留 headers 供工作机透传。
	ok, err := ParseAgentsConfig([]byte("mcps:\n  remote:\n    transport: streamable-http\n    url: https://mcp.example/mcp\n    headers:\n      Authorization: Bearer secret\n"))
	if err != nil {
		t.Fatal(err)
	}
	merged, err := ValidateAgentsConfig(ok)
	if err != nil {
		t.Fatal(err)
	}
	if got := merged.MCPs["remote"]; got.Headers["Authorization"] != "Bearer secret" || got.Name != "remote" {
		t.Fatalf("unexpected mcp spec: %+v", got)
	}
}

func TestDefaultAgentTemplatesAndCanonicalHarnessName(t *testing.T) {
	templates := DefaultAgentTemplates()
	zcode, ok := templates["zcode-cli"]
	if !ok {
		t.Fatal("missing zcode-cli in DefaultAgentTemplates")
	}
	if !reflect.DeepEqual(zcode.Cmd, []string{"z-cli", "acp"}) {
		t.Fatalf("zcode-cli cmd must be [z-cli acp], got %v", zcode.Cmd)
	}
	if zcode.Cmd[0] == "zcode" {
		t.Fatal("zcode-cli must never invoke bare zcode GUI binary")
	}
	if zcode.Driver != "acp" || zcode.Surface != "cli" || zcode.Runtime != "acp" || zcode.Transport != "acp" {
		t.Fatalf("unexpected zcode-cli metadata: %+v", zcode)
	}

	agy, ok := templates["agy-cli"]
	if !ok || !reflect.DeepEqual(agy.Cmd, []string{"agy", "acp", "--sandbox"}) || agy.Driver != "acp" || agy.Surface != "cli" || agy.Runtime != "agy" {
		t.Fatalf("unexpected agy-cli template: %+v", agy)
	}
	if _, ok := templates["antigravity-cli"]; ok {
		t.Fatal("antigravity-cli alias must be removed from DefaultAgentTemplates")
	}
	if _, ok := templates["z-cli"]; ok {
		t.Fatal("z-cli alias must be removed from DefaultAgentTemplates")
	}
	codex, ok := templates["codex-cli"]
	if !ok || codex.Driver != "codex" || codex.Surface != "cli" || codex.Runtime != "codex" {
		t.Fatalf("unexpected codex-cli template: %+v", codex)
	}
	codebuddy, ok := templates["codebuddy"]
	if !ok || !reflect.DeepEqual(codebuddy.Cmd, []string{"codebuddy", "--acp"}) || codebuddy.Driver != "acp" || codebuddy.Surface != "cli" {
		t.Fatalf("unexpected codebuddy template: %+v", codebuddy)
	}
	dsh, ok := templates["dsh"]
	if !ok || !reflect.DeepEqual(dsh.Cmd, []string{"dsh", "--profile", "acp"}) || dsh.Driver != "acp" || dsh.Surface != "cli" || dsh.Runtime != "dsh" {
		t.Fatalf("unexpected dsh template: %+v", dsh)
	}

	for in, want := range map[string]string{
		"agy":       "agy-cli",
		"codex":     "codex-cli",
		"codebuddy": "codebuddy",
	} {
		if got := CanonicalHarnessName(in); got != want {
			t.Fatalf("CanonicalHarnessName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeArchetypeAndIsolation(t *testing.T) {
	cases := map[string]string{
		" Plan ":      "plan",
		"plan":        "plan",
		"interactive": "interactive",
		"execute":     "execute",
		"review":      "review",
		"walkthrough": "walkthrough",
	}
	for in, want := range cases {
		if got := NormalizeArchetype(in); got != want {
			t.Fatalf("NormalizeArchetype(%q) = %q, want %q", in, got, want)
		}
	}
	if got := NormalizeIsolation(" Independent_Ro "); got != "independent_ro" {
		t.Fatalf("NormalizeIsolation must trim and lowercase, got %q", got)
	}
}

func TestDefaultAgentsConfigAndLoadAgentsConfig(t *testing.T) {
	def := DefaultAgentsConfig()
	for _, fam := range []string{"gpt", "gemini", "glm", "deepseek"} {
		if _, ok := def.ModelRouting[fam]; !ok {
			t.Fatalf("missing default model_routing family %q", fam)
		}
	}
	if def.ModelRouting["glm"].CLI != "zcode-cli" || def.ModelRouting["glm"].Desktop != "zcode-desktop" {
		t.Fatalf("unexpected glm carrier: %+v", def.ModelRouting["glm"])
	}
	for _, preset := range []string{"balanced-mix", "gpt-prime", "gemini-all"} {
		if _, ok := def.Presets[preset]; !ok {
			t.Fatalf("missing default preset %q", preset)
		}
	}
	for _, role := range []string{"analyst", "designer", "ui_designer", "implementer", "reviewer", "walkthrough_verifier", "dispute_reviewer"} {
		if _, ok := def.Roles[role]; !ok {
			t.Fatalf("missing default role %q", role)
		}
	}
	// reviewer 必须保持只读独立：绝不破坏 candidate_tree_hash 防漂移校验。
	if def.Roles["reviewer"].Isolation != "independent_ro" || !def.Roles["reviewer"].ReadOnly {
		t.Fatalf("unexpected reviewer role: %+v", def.Roles["reviewer"])
	}
	if def.Roles["walkthrough_verifier"].Isolation != "zero_spoiler" || def.Roles["walkthrough_verifier"].Surface != "desktop" {
		t.Fatalf("unexpected walkthrough_verifier role: %+v", def.Roles["walkthrough_verifier"])
	}
	// 内置角色不再默认引用任何全局 Skill，避免本地未建同步包时出现幽灵引用。
	for id, role := range def.Roles {
		if role.InjectSkills != nil {
			t.Fatalf("builtin role %s must not inject skills by default: %+v", id, role.InjectSkills)
		}
	}

	// Missing or empty file returns defaults with exists=false.
	missingHome := t.TempDir()
	got, exists, err := LoadAgentsConfig(missingHome)
	if err != nil || exists || len(got.Roles) != len(def.Roles) {
		t.Fatalf("missing file: exists=%v err=%v", exists, err)
	}
	_ = os.WriteFile(filepath.Join(missingHome, "agents.yaml"), []byte("   \n"), 0600)
	got, exists, err = LoadAgentsConfig(missingHome)
	if err != nil || exists || len(got.Presets) != len(def.Presets) {
		t.Fatalf("empty file: exists=%v err=%v", exists, err)
	}

	// Partial merge and alias normalization.
	mergeHome := t.TempDir()
	mergeYAML := `
model_routing:
  glm:
    cli: zcode-cli
presets:
  custom-mix:
    label: "自定义混编"
    slots:
      plan: { model_family: gpt, reasoning: high }
      execute: { model_family: glm, reasoning: high }
mcps:
  db-inspector:
    transport: stdio
    cmd: ["mcp-db-inspector"]
roles:
  implementer:
    timeout_sec: 1800
    enable_mcps: ["db-inspector"]
    preferred_host: linux-main
`
	if err := os.WriteFile(filepath.Join(mergeHome, "agents.yaml"), []byte(mergeYAML), 0600); err != nil {
		t.Fatal(err)
	}
	merged, exists, err := LoadAgentsConfig(mergeHome)
	if err != nil || !exists {
		t.Fatalf("merge load failed: exists=%v err=%v", exists, err)
	}
	if merged.ModelRouting["glm"].CLI != "zcode-cli" || merged.ModelRouting["glm"].Desktop != "zcode-desktop" {
		t.Fatalf("expected glm routing merge with canonical cli and preserved desktop: %+v", merged.ModelRouting["glm"])
	}
	if _, ok := merged.Presets["balanced-mix"]; !ok {
		t.Fatal("expected default preset balanced-mix to remain after merge")
	}
	custom := merged.Presets["custom-mix"]
	if custom.Slots["plan"].ModelFamily != "gpt" || custom.Slots["execute"].ModelFamily != "glm" {
		t.Fatalf("expected archetype aliases normalized in preset slots: %+v", custom.Slots)
	}
	impl := merged.Roles["implementer"]
	if impl.TimeoutSec != 1800 || impl.Archetype != "execute" || impl.PreferredHost != "linux-main" || len(impl.EnableMCPs) != 1 {
		t.Fatalf("expected implementer partial merge: %+v", impl)
	}
	// designer 的受限写入白名单在局部覆盖（未写 archetype）时随内置默认继承；
	// 完整配置（含 archetype）清空 allowed_write_paths 后不再被内置默认值悄悄回填；显式改成只读后白名单自动失效。
	if d := merged.Roles["designer"]; d.ReadOnly || len(d.AllowedWritePaths) != 3 {
		t.Fatalf("designer must stay writable within docs/openspec/tmp by default: %+v", d)
	}
	partial, err := ValidateAgentsConfig(AgentsConfig{Roles: map[string]RoleConfig{"designer": {TimeoutSec: 2400}}})
	if err != nil {
		t.Fatal(err)
	}
	if d := partial.Roles["designer"]; d.ReadOnly || d.TimeoutSec != 2400 || len(d.AllowedWritePaths) != 3 {
		t.Fatalf("partial designer override must inherit default write whitelist: %+v", d)
	}
	cleared, err := ValidateAgentsConfig(AgentsConfig{Roles: map[string]RoleConfig{"designer": {Archetype: "plan", ReadOnly: false}}})
	if err != nil {
		t.Fatal(err)
	}
	if d := cleared.Roles["designer"]; d.ReadOnly || len(d.AllowedWritePaths) != 0 {
		t.Fatalf("full designer config clearing allowed_write_paths must stay empty: %+v", d)
	}
	ro, err := ValidateAgentsConfig(AgentsConfig{Roles: map[string]RoleConfig{"designer": {ReadOnly: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if d := ro.Roles["designer"]; !d.ReadOnly || len(d.AllowedWritePaths) != 0 {
		t.Fatalf("read-only designer must drop write whitelist: %+v", d)
	}
	// zero_spoiler forbids inject_skills or enable_mcps.
	badHome := t.TempDir()
	_ = os.WriteFile(filepath.Join(badHome, "agents.yaml"), []byte("roles:\n  bad_walk:\n    archetype: walkthrough\n    isolation: zero_spoiler\n    inject_skills: [clear-expression]\n"), 0600)
	if _, _, err := LoadAgentsConfig(badHome); err == nil {
		t.Fatal("expected zero_spoiler role with inject_skills to fail validation")
	}
}

func TestDefaultWorkflowTemplatesAndExamples(t *testing.T) {
	tpls := DefaultWorkflowTemplates()
	for _, id := range []string{"l1-quick", "l2-standard", "l3-full"} {
		if _, ok := tpls[id]; !ok {
			t.Fatalf("missing workflow template %q", id)
		}
		if err := ValidateWorkflowTemplate(id, tpls[id]); err != nil {
			t.Fatalf("builtin template %s invalid: %v", id, err)
		}
	}
	if len(tpls["l2-standard"].Stages) != 5 || len(tpls["l3-full"].Stages) != 8 {
		t.Fatalf("unexpected stage counts: l2=%d l3=%d", len(tpls["l2-standard"].Stages), len(tpls["l3-full"].Stages))
	}

	// Validate workflows.example.yaml parses cleanly into map[string]WorkflowTemplate.
	wfRaw, err := os.ReadFile(filepath.Join("..", "..", "configs", "workflows.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var wfDoc struct {
		Workflows map[string]WorkflowTemplate `yaml:"workflows"`
	}
	if _, err := ParseYAMLDocument(wfRaw, "workflows.example.yaml", &wfDoc); err != nil {
		t.Fatal(err)
	}
	if len(wfDoc.Workflows) != 3 {
		t.Fatalf("expected 3 workflows in workflows.example.yaml, got %d", len(wfDoc.Workflows))
	}
	for name, tpl := range wfDoc.Workflows {
		if err := ValidateWorkflowTemplate(name, tpl); err != nil {
			t.Fatalf("example workflow %s invalid: %v", name, err)
		}
	}
	// 已移除的旧版阶段字段（decision / freeze / mode）被严格解析拒绝。
	if _, err := ParseYAMLDocument([]byte("workflows:\n  x:\n    mode: automatic\n    stages:\n      - {id: s1, role: analyst, decision: auto}\n"), "workflows.yaml", &wfDoc); err == nil {
		t.Fatal("expected strict parser to reject removed workflow fields")
	}
	if err := ValidateWorkflowTemplate("bad", WorkflowTemplate{Stages: []WorkflowStageTemplate{{ID: "a"}, {ID: "a"}}}); err == nil {
		t.Fatal("expected duplicate stage id to fail validation")
	}
	if err := ValidateWorkflowTemplate("bad", WorkflowTemplate{Stages: []WorkflowStageTemplate{{ID: "a", TimeoutSec: -1}}}); err == nil {
		t.Fatal("expected negative stage timeout to fail validation")
	}
}

func TestCUAOperatorAndDesktopAppsConfig(t *testing.T) {
	ctl, err := LoadControl(filepath.Join("..", "..", "configs", "control.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if ctl.CUAOperator == nil || ctl.CUAOperator.Model != "vision-fast" || ctl.CUAOperator.Provider != "example-provider" || ctl.CUAOperator.MaxSteps != 12 {
		t.Fatalf("unexpected control.example.yaml cua_operator: %+v", ctl.CUAOperator)
	}

	badCtlPath := filepath.Join(t.TempDir(), "control.yaml")
	_ = os.WriteFile(badCtlPath, []byte("auth_token: tok\ncua_operator:\n  model: m\n  max_steps: -1\n"), 0600)
	if _, err := LoadControl(badCtlPath); err == nil {
		t.Fatal("expected negative cua_operator.max_steps to fail")
	}

	if _, err := LoadWorker(filepath.Join("..", "..", "configs", "worker.example.yaml")); err != nil {
		t.Fatal(err)
	}

	workerPath := filepath.Join(t.TempDir(), "worker.yaml")
	workerYAML := `
host_id: win-dev
control_ws_url: ws://192.168.1.10:7700/v1/ws
auth_token: tok
overrides:
  desktop_apps:
    zcode-desktop:
      display_name: "ZCode Desktop"
      models:
        - id: glm-5
          label: GLM-5
          reasoning_levels: [low, medium, high]
          default_reasoning: high
`
	if err := os.WriteFile(workerPath, []byte(workerYAML), 0600); err != nil {
		t.Fatal(err)
	}
	w, err := LoadWorker(workerPath)
	if err != nil {
		t.Fatal(err)
	}
	app, ok := w.Overrides.DesktopApps["zcode-desktop"]
	if !ok || app.DisplayName != "ZCode Desktop" || len(app.Models) != 1 || app.Models[0].ID != "glm-5" || app.Models[0].DefaultReasoning != "high" {
		t.Fatalf("unexpected desktop_apps parsed: %+v", w.Overrides.DesktopApps)
	}
}

func TestFamilyCarrierValidationAndSlotModel(t *testing.T) {
	// 载体只按模型族配置：别名归一，未改的一端沿用内置值，新家族至少要有 cli 或 desktop 之一。
	merged, err := ValidateAgentsConfig(AgentsConfig{ModelRouting: map[string]ModelCarrier{
		"glm":   {CLI: "zcode-cli"},
		"qwen":  {CLI: "codebuddy"},
		"other": {Desktop: "other-desktop"},
	}})
	if err != nil {
		t.Fatalf("family carriers rejected: %v", err)
	}
	if glm := merged.ModelRouting["glm"]; glm.CLI != "zcode-cli" || glm.Desktop != "zcode-desktop" {
		t.Fatalf("expected normalized cli with inherited desktop: %+v", glm)
	}
	if qwen := merged.ModelRouting["qwen"]; qwen.CLI != "codebuddy" || qwen.Desktop != "" {
		t.Fatalf("unexpected new family carrier: %+v", qwen)
	}
	if other := merged.ModelRouting["other"]; other.CLI != "" || other.Desktop != "other-desktop" {
		t.Fatalf("unexpected desktop-only carrier: %+v", other)
	}
	for name, routing := range map[string]map[string]ModelCarrier{
		"empty carrier":     {"glm": {}},
		"invalid cli":       {"glm": {CLI: "bad cli!"}},
		"invalid desktop":   {"glm": {Desktop: "bad desktop!"}},
		"invalid family":    {"bad family!": {CLI: "dsh"}},
		"unknown family id": {"qwen/x": {CLI: "codebuddy"}},
	} {
		if _, err := ValidateAgentsConfig(AgentsConfig{ModelRouting: routing}); err == nil {
			t.Fatalf("%s: expected validation error", name)
		}
	}
	// 岗位槽位写明具体模型（可为带账号前缀的任意合法 ID）并可用 harness 覆盖家族路由。
	presets, err := ValidateAgentsConfig(AgentsConfig{Presets: map[string]LineupPreset{
		"custom": {Label: "自定义", Slots: map[string]SlotTarget{
			"execute": {ModelFamily: "glm", Model: "account%3Abigmodel/GLM-5.4", Harness: "zcode-cli", Reasoning: "max"},
			"review":  {ModelFamily: "deepseek", Model: "deepseek-v4.1-flash", Reasoning: "max"},
		}},
	}})
	if err != nil {
		t.Fatalf("slot with exact model rejected: %v", err)
	}
	slots := presets.Presets["custom"].Slots
	if slots["execute"].Model != "account%3Abigmodel/GLM-5.4" || slots["execute"].Harness != "zcode-cli" || slots["execute"].Reasoning != "max" {
		t.Fatalf("unexpected execute slot: %+v", slots["execute"])
	}
	if slots["review"].Model != "deepseek-v4.1-flash" || slots["review"].Harness != "" {
		t.Fatalf("unexpected review slot: %+v", slots["review"])
	}
	// 内置预设的每个槽位都写明族内具体模型。
	for _, preset := range []LineupPreset{DefaultAgentsConfig().Presets["balanced-mix"], DefaultAgentsConfig().Presets["gpt-prime"], DefaultAgentsConfig().Presets["gemini-all"]} {
		targets := []SlotTarget{}
		if preset.Default != nil {
			targets = append(targets, *preset.Default)
		}
		for _, slot := range preset.Slots {
			targets = append(targets, slot)
		}
		for _, target := range targets {
			if target.ModelFamily == "" || target.Model == "" || target.Reasoning == "" {
				t.Fatalf("builtin preset %q must pin an exact model and reasoning: %+v", preset.Label, target)
			}
		}
	}
	// 按具体模型覆盖载体的一层已移除：agents.yaml 再写 model_routing.<家族>.models 会被严格解析拒绝。
	home := t.TempDir()
	raw := "model_routing:\n  glm:\n    cli: zcode-cli\n    models:\n      glm-5.3-flash: { cli: dsh }\n"
	if err := os.WriteFile(filepath.Join(home, "agents.yaml"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadAgentsConfig(home); err == nil || !strings.Contains(err.Error(), "models") {
		t.Fatalf("expected strict parser to reject model_routing.<family>.models, got %v", err)
	}

	if CanonicalModelKey("account%3Abigmodel-individual-coding-plan/GLM-5.4") != "glm-5.4" || CanonicalModelKey("DeepSeek-V4.1-Flash") != "deepseek-v4.1-flash" || CanonicalModelKey("  ") != "" {
		t.Fatalf("unexpected canonical model keys: %q %q", CanonicalModelKey("account%3Abigmodel-individual-coding-plan/GLM-5.4"), CanonicalModelKey("DeepSeek-V4.1-Flash"))
	}
	if NormalizeModelLabel("DeepSeek V4.1 Flash") != NormalizeModelLabel("DeepSeek-V4.1-Flash") || NormalizeModelLabel("BigModel Individual Coding Plan: GLM-5.4") != "glm5.4" {
		t.Fatalf("unexpected normalized labels: %q %q", NormalizeModelLabel("DeepSeek V4.1 Flash"), NormalizeModelLabel("BigModel Individual Coding Plan: GLM-5.4"))
	}
}
