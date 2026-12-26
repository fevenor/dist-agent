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
	cfg, exists, err := LoadAgentsV2(home)
	if err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatal("expected exists=true for agents.example.yaml")
	}
	if _, ok := cfg.HeavyMCPs["playwright-heavy"]; !ok {
		t.Fatal("expected playwright-heavy in example heavy_mcps")
	}
	if _, ok := cfg.Presets["balanced-mix"]; !ok {
		t.Fatal("expected balanced-mix preset")
	}
	if _, ok := cfg.Roles["dispute_reviewer"]; !ok {
		t.Fatal("expected dispute_reviewer role")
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

func TestLoadAgentsReportIsolatesBrokenEntries(t *testing.T) {
	home := t.TempDir()
	raw := `
harnesses:
  acp: {runtime: acp}
  dsh: {runtime: dsh}
executors:
  worker-acp:
    host: worker
    harness: acp
    agent: z-cli
    models:
      glm: {id: "provider/glm-5.4", reasoning: [max]}
      placeholder: {id: "<pick-model>", reasoning: [max]}
  worker-dsh:
    host: worker
    harness: dsh
    models:
      ok: {id: deepseek-v4.1-flash, provider: axonhub, reasoning: [max]}
presets:
  good: {executor: worker-acp, model: glm, reasoning: max}
  bad: {executor: worker-acp, model: placeholder, reasoning: max}
roles:
  impl: {preset: good, timeout_sec: 3600, instructions: "do work"}
  broken: {preset: bad, timeout_sec: 1800}
`
	if err := os.WriteFile(filepath.Join(home, "agents.yaml"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	report, err := LoadAgentsReport(home)
	if err != nil {
		t.Fatal(err)
	}
	if report.SyntaxError != "" {
		t.Fatalf("unexpected syntax error: %s", report.SyntaxError)
	}
	if _, ok := report.ValidAgents.Roles["impl"]; !ok {
		t.Fatalf("expected valid role impl to remain usable, diagnostics=%+v", report.Diagnostics)
	}
	if _, broken := report.BrokenRoles["broken"]; !broken {
		t.Fatalf("expected role broken to be isolated in BrokenRoles")
	}
	if _, err := LoadAgents(home); err == nil {
		t.Fatal("strict LoadAgents must fail when diagnostics exist")
	}
	// Duplicate key must be rejected as syntax error.
	dup := "harnesses:\n  a: {runtime: dsh}\n  a: {runtime: codex}\n"
	if err := os.WriteFile(filepath.Join(home, "agents.yaml"), []byte(dup), 0600); err != nil {
		t.Fatal(err)
	}
	dupReport, err := LoadAgentsReport(home)
	if err != nil || dupReport.SyntaxError == "" {
		t.Fatalf("expected duplicate key syntax error, got report=%+v err=%v", dupReport, err)
	}
	// Effective hash ignores label and comments, tracks instructions and timeout_sec.
	a1 := Agents{Roles: map[string]Role{"r": {Label: "A", Instructions: "x", TimeoutSec: 60}}}
	a2 := Agents{Roles: map[string]Role{"r": {Label: "B", Instructions: "x", TimeoutSec: 60}}}
	a3 := Agents{Roles: map[string]Role{"r": {Label: "A", Instructions: "y", TimeoutSec: 60}}}
	a4 := Agents{Roles: map[string]Role{"r": {Label: "A", Instructions: "x", TimeoutSec: 120}}}
	if ComputeAgentsEffectiveHash(a1) != ComputeAgentsEffectiveHash(a2) {
		t.Fatal("label change should not alter effective hash")
	}
	if ComputeAgentsEffectiveHash(a1) == ComputeAgentsEffectiveHash(a3) {
		t.Fatal("instructions change must alter effective hash")
	}
	if ComputeAgentsEffectiveHash(a1) == ComputeAgentsEffectiveHash(a4) {
		t.Fatal("timeout_sec change must alter effective hash")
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
	if _, ok := templates["antigravity-cli"]; !ok {
		t.Fatal("expected antigravity-cli alias in DefaultAgentTemplates")
	}
	if _, ok := templates["z-cli"]; !ok {
		t.Fatal("expected z-cli alias in DefaultAgentTemplates")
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
		"antigravity-cli": "agy-cli",
		"agy":             "agy-cli",
		"z-cli":           "zcode-cli",
		"codex":           "codex-cli",
		"codebuddy":       "codebuddy",
	} {
		if got := CanonicalHarnessName(in); got != want {
			t.Fatalf("CanonicalHarnessName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeArchetypeAndIsolation(t *testing.T) {
	cases := map[string]string{
		"design":         "plan",
		"plan":           "plan",
		"ui_interactive": "interactive",
		"interactive":    "interactive",
		"implement":      "execute",
		"execute":        "execute",
		"review":         "review",
		"walkthrough":    "walkthrough",
	}
	for in, want := range cases {
		if got := NormalizeArchetype(in); got != want {
			t.Fatalf("NormalizeArchetype(%q) = %q, want %q", in, got, want)
		}
	}
	if got := NormalizeIsolation("clean"); got != "zero_spoiler" {
		t.Fatalf("NormalizeIsolation(clean) = %q, want zero_spoiler", got)
	}
	if got := NormalizeIsolation("independent_ro"); got != "independent_ro" {
		t.Fatalf("NormalizeIsolation(independent_ro) = %q, want independent_ro", got)
	}
}

func TestDefaultAgentsV2AndLoadAgentsV2(t *testing.T) {
	def := DefaultAgentsV2()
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
	if def.Roles["reviewer"].Isolation != "independent_ro" || !def.Roles["reviewer"].ReadOnly {
		t.Fatalf("unexpected reviewer role: %+v", def.Roles["reviewer"])
	}
	if def.Roles["walkthrough_verifier"].Isolation != "zero_spoiler" || def.Roles["walkthrough_verifier"].Surface != "desktop" {
		t.Fatalf("unexpected walkthrough_verifier role: %+v", def.Roles["walkthrough_verifier"])
	}

	// Missing or empty file returns defaults with exists=false.
	missingHome := t.TempDir()
	got, exists, err := LoadAgentsV2(missingHome)
	if err != nil || exists || len(got.Roles) != len(def.Roles) {
		t.Fatalf("missing file: exists=%v err=%v", exists, err)
	}
	_ = os.WriteFile(filepath.Join(missingHome, "agents.yaml"), []byte("   \n"), 0600)
	got, exists, err = LoadAgentsV2(missingHome)
	if err != nil || exists || len(got.Presets) != len(def.Presets) {
		t.Fatalf("empty file: exists=%v err=%v", exists, err)
	}

	// Partial merge and alias normalization.
	mergeHome := t.TempDir()
	mergeYAML := `
model_routing:
  glm:
    cli: z-cli
presets:
  custom-mix:
    label: "自定义混编"
    slots:
      design: { model_family: gpt, reasoning: high }
      implement: { model_family: glm, reasoning: high }
heavy_mcps:
  db-inspector:
    transport: stdio
    cmd: ["mcp-db-inspector"]
roles:
  implementer:
    timeout_sec: 1800
    enable_heavy_mcps: ["db-inspector"]
`
	if err := os.WriteFile(filepath.Join(mergeHome, "agents.yaml"), []byte(mergeYAML), 0600); err != nil {
		t.Fatal(err)
	}
	merged, exists, err := LoadAgentsV2(mergeHome)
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
	if merged.Roles["implementer"].TimeoutSec != 1800 || merged.Roles["implementer"].Archetype != "execute" {
		t.Fatalf("expected implementer partial merge: %+v", merged.Roles["implementer"])
	}

	// Legacy executors file gives clear error.
	legacyHome := t.TempDir()
	_ = os.WriteFile(filepath.Join(legacyHome, "agents.yaml"), []byte("executors:\n  w1:\n    host: h1\n"), 0600)
	if _, _, err := LoadAgentsV2(legacyHome); err == nil || !strings.Contains(err.Error(), "旧版") {
		t.Fatalf("expected migration guidance error for legacy executors, got %v", err)
	}

	// zero_spoiler forbids inject_skills or enable_heavy_mcps.
	badHome := t.TempDir()
	_ = os.WriteFile(filepath.Join(badHome, "agents.yaml"), []byte("roles:\n  bad_walk:\n    archetype: walkthrough\n    isolation: clean\n    inject_skills: [clear-expression]\n"), 0600)
	if _, _, err := LoadAgentsV2(badHome); err == nil {
		t.Fatal("expected zero_spoiler role with inject_skills to fail validation")
	}
}

func TestDefaultWorkflowTemplatesAndExamples(t *testing.T) {
	tpls := DefaultWorkflowTemplates()
	for _, id := range []string{"l1-quick", "l2-standard", "l3-full"} {
		if _, ok := tpls[id]; !ok {
			t.Fatalf("missing workflow template %q", id)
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
	merged, err := ValidateAgentsV2(AgentsV2{ModelRouting: map[string]ModelCarrier{
		"glm":   {CLI: "z-cli"},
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
		if _, err := ValidateAgentsV2(AgentsV2{ModelRouting: routing}); err == nil {
			t.Fatalf("%s: expected validation error", name)
		}
	}
	// 岗位槽位写明具体模型（可为带账号前缀的任意合法 ID）并可用 harness 覆盖家族路由。
	presets, err := ValidateAgentsV2(AgentsV2{Presets: map[string]LineupPreset{
		"custom": {Label: "自定义", Slots: map[string]SlotTarget{
			"execute": {ModelFamily: "glm", Model: "account%3Abigmodel/GLM-5.4", Harness: "z-cli", Reasoning: "max"},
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
	for _, preset := range []LineupPreset{DefaultAgentsV2().Presets["balanced-mix"], DefaultAgentsV2().Presets["gpt-prime"], DefaultAgentsV2().Presets["gemini-all"]} {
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
	if _, _, err := LoadAgentsV2(home); err == nil || !strings.Contains(err.Error(), "models") {
		t.Fatalf("expected strict parser to reject model_routing.<family>.models, got %v", err)
	}

	if CanonicalModelKey("account%3Abigmodel-individual-coding-plan/GLM-5.4") != "glm-5.4" || CanonicalModelKey("DeepSeek-V4.1-Flash") != "deepseek-v4.1-flash" || CanonicalModelKey("  ") != "" {
		t.Fatalf("unexpected canonical model keys: %q %q", CanonicalModelKey("account%3Abigmodel-individual-coding-plan/GLM-5.4"), CanonicalModelKey("DeepSeek-V4.1-Flash"))
	}
	if NormalizeModelLabel("DeepSeek V4.1 Flash") != NormalizeModelLabel("DeepSeek-V4.1-Flash") || NormalizeModelLabel("BigModel Individual Coding Plan: GLM-5.4") != "glm5.4" {
		t.Fatalf("unexpected normalized labels: %q %q", NormalizeModelLabel("DeepSeek V4.1 Flash"), NormalizeModelLabel("BigModel Individual Coding Plan: GLM-5.4"))
	}
}
