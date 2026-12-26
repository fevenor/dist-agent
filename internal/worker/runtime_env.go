package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"gopkg.in/yaml.v3"
)

type acpMCPServerSpec struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"` // stdio | http | streamable-http | sse
	Cmd       []string          `json:"cmd,omitempty"`
	URL       string            `json:"url,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

type AgentRuntime struct {
	Args         []string           `json:"args,omitempty"`
	Env          []string           `json:"env,omitempty"`
	PromptPrefix string             `json:"prompt_prefix,omitempty"`
	MCPServers   []acpMCPServerSpec `json:"mcp_servers,omitempty"`
}

// agentRuntimeKind 使自定义入口沿用引擎门控；显式 custom 可保留完全自定义行为。
func agentRuntimeKind(agentName string, template defaults.AgentTemplate) string {
	normalize := func(value string) string {
		return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".exe")
	}
	if value := strings.TrimSpace(template.Runtime); value != "" {
		switch kind := normalize(value); kind {
		case "codex", "dsh", "agy", "acp":
			return kind
		default:
			return "custom"
		}
	}
	switch normalize(agentName) {
	case "codex-cli":
		return "codex"
	case "dsh":
		return "dsh"
	case "antigravity-cli":
		return "agy"
	case "z-cli", "codebuddy":
		return "acp"
	}
	if len(template.Cmd) > 0 {
		base := filepath.Base(strings.ReplaceAll(template.Cmd[0], `\`, "/"))
		switch kind := normalize(base); kind {
		case "codex", "dsh", "agy":
			return kind
		case "z-cli", "codebuddy":
			return "acp"
		}
	}
	return ""
}

// isACPTransport 判断该模板是否通过 ACP stdio 传输运行（与运行时家族正交）。
func isACPTransport(agentName string, template defaults.AgentTemplate) bool {
	if strings.EqualFold(strings.TrimSpace(template.Transport), "acp") {
		return true
	}
	// 向后兼容显式 runtime: acp 的旧自定义模板。
	return agentRuntimeKind(agentName, template) == "acp"
}

func readOnlyAgentTemplate(agentName string, template defaults.AgentTemplate) defaults.AgentTemplate {
	if isACPTransport(agentName, template) {
		return template
	}
	switch agentRuntimeKind(agentName, template) {
	case "codex":
		template.Cmd = commandOption(template.Cmd, "--sandbox", "read-only")
		template.ResumeCmd = commandOptions(template.ResumeCmd, []string{"-c", `sandbox_mode="read-only"`})
	case "dsh":
		template.Cmd = commandOption(template.Cmd, "--permission-mode", "read-only")
		template.ResumeCmd = commandOption(template.ResumeCmd, "--permission-mode", "read-only")
	case "agy":
		template.Cmd = commandOption(template.Cmd, "--mode", "plan")
	}
	return template
}

// PrepareAgentRuntime 仅写 daemon 的 runtime，绝不重写用户或项目的配置。
func PrepareAgentRuntime(wHome, hostBundle, agentName, sessionMode, projectDir string, extraVars map[string]string) (AgentRuntime, error) {
	return prepareRuntime(wHome, hostBundle, agentName, sessionMode, projectDir, extraVars, nil)
}

func prepareRuntime(wHome, hostBundle, agentName, sessionMode, projectDir string, extraVars map[string]string, plan *protocol.Execution) (AgentRuntime, error) {
	var out AgentRuntime
	var assets *protocol.Assets
	var loadout *protocol.Loadout
	if plan != nil {
		assets = plan.Assets
		loadout = plan.Loadout
	}
	zeroSpoiler := hostBundle == "walkthrough"
	if !zeroSpoiler {
		if loadout != nil && loadout.Isolation != "" {
			zeroSpoiler = loadout.Isolation == "zero_spoiler" || loadout.Isolation == "clean"
		} else if plan != nil && plan.Isolation != "" {
			zeroSpoiler = plan.Isolation == "zero_spoiler" || plan.Isolation == "clean"
		} else {
			zeroSpoiler = sessionMode == "new_clean"
		}
	}
	template := defaults.AgentTemplate{Runtime: extraVars["runtime"], Transport: extraVars["transport"], Cmd: []string{extraVars["executable"]}}
	kind := agentRuntimeKind(agentName, template)
	isACP := isACPTransport(agentName, template)
	if kind == "custom" && !isACP && zeroSpoiler {
		return out, errors.New("当前自定义入口未验证 clean 独立隔离，拒绝运行")
	}
	if kind == "agy" && !isACP && zeroSpoiler {
		return out, errors.New("当前非 ACP Antigravity 入口无法保证 clean/zero_spoiler 隔离，请使用 ACP 入口")
	}

	blockNative := map[string]bool{}
	var blockNativeList []string
	if loadout != nil {
		for _, item := range loadout.BlockNative {
			key := strings.ToLower(strings.TrimSpace(item))
			if key != "" && !blockNative[key] {
				blockNative[key] = true
				blockNativeList = append(blockNativeList, key)
			}
		}
		sort.Strings(blockNativeList)
	}

	bundle := hostBundle
	if bundle == "" {
		bundle = "dev"
	}
	if zeroSpoiler {
		bundle = "walkthrough"
	}
	if bundle != "dev" && bundle != "walkthrough" {
		return out, errors.New("非法运行时同步组")
	}
	id := extraVars["dispatch_id"]
	if !defaults.ValidID(id) {
		return out, errors.New("运行时需要合法 dispatch_id")
	}
	root := filepath.Join(wHome, "runtime", "runs", id)
	source := filepath.Join(wHome, "synced", bundle)
	rules, err := os.ReadFile(filepath.Join(source, "AGENTS.md"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return out, err
	}

	mcpDefs, err := loadHeavyMCPDefs(wHome, bundle, extraVars, loadout, zeroSpoiler)
	if err != nil {
		return out, err
	}
	allowLegacyAll := plan == nil && (kind == "codex" || kind == "dsh")
	selectedMCPs, mcpSpecs, err := selectRuntimeMCPs(mcpDefs, plan, extraVars, zeroSpoiler, allowLegacyAll)
	if err != nil {
		return out, err
	}

	skillRoot, injectedSkillsText, err := prepareSkillRuntime(wHome, bundle, source, root, assets, loadout, zeroSpoiler)
	if err != nil {
		return out, err
	}
	personaText := readLoadoutPersona(wHome, bundle, loadout)
	promptPrefix := buildRuntimePromptPrefix(string(rules), personaText, loadout, injectedSkillsText, zeroSpoiler, isACP, kind, blockNativeList)

	userHome, err := os.UserHomeDir()
	if h := extraVars["user_home"]; h != "" {
		userHome = h
	}
	if err != nil {
		return out, err
	}
	switch kind {
	case "codex":
		// 每张派单独享配置，避免并发任务覆盖不同工作区的 MCP 和信任范围。
		home := filepath.Join(root, "codex")
		if err = os.MkdirAll(home, 0700); err != nil {
			return out, err
		}
		native := filepath.Join(userHome, ".codex")
		for _, name := range []string{"auth.json", "sessions"} {
			if err = runtimeLink(filepath.Join(native, name), filepath.Join(home, name)); err != nil {
				return out, err
			}
		}
		base, err := os.ReadFile(filepath.Join(native, "config.toml"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return out, err
		}
		top, tables := splitTOMLTables(codexModelConfig(string(base), userHome))
		text := top + "\napproval_policy = \"never\"\n"
		blockRepo := zeroSpoiler || blockNative["repo-context"]
		blockMem := zeroSpoiler || blockNative["memory"] || blockNative["memories"]
		blockHooks := zeroSpoiler || blockNative["hooks"]
		blockSkills := zeroSpoiler || blockNative["skills"]
		if blockRepo {
			text = "project_doc_max_bytes = 0\n" + text
			out.Args = append(out.Args, "-c", "project_doc_max_bytes=0")
		}
		trust := "trusted"
		if blockRepo || (assets != nil && !assets.ProjectSkills) {
			trust = "untrusted"
		}
		text += "\n[projects." + strconv.Quote(projectDir) + "]\ntrust_level = " + strconv.Quote(trust) + "\n" + tables
		if blockMem || blockHooks {
			text += "\n[features]\n"
			if blockMem {
				text += "memories = false\n"
				out.Args = append(out.Args, "-c", "features.memories=false")
			}
			if blockHooks {
				text += "hooks = false\nplugin_hooks = false\n"
				out.Args = append(out.Args, "-c", "features.hooks=false", "-c", "features.plugin_hooks=false")
			}
		}
		if blockSkills {
			text += "\n[skills]\ninclude_instructions = false\n"
			out.Args = append(out.Args, "-c", "skills.include_instructions=false")
		}
		for _, name := range sortedKeys(selectedMCPs) {
			text += "\n[mcp_servers." + strconv.Quote(name) + "]\n"
			for _, key := range []string{"command", "args", "url", "bearer_token_env_var", "env", "env_http_headers", "headers"} {
				if v, ok := selectedMCPs[name][key]; ok {
					if key == "headers" {
						key = "http_headers"
					}
					value, e := tomlValue(v)
					if e != nil {
						return out, e
					}
					text += key + " = " + value + "\n"
				}
			}
		}
		if err = AtomicWrite(filepath.Join(home, "config.toml"), []byte(text), 0600); err != nil {
			return out, err
		}
		codexRules := mergeCodexAgentsMD(rules, personaText, loadout, zeroSpoiler)
		if err = AtomicWrite(filepath.Join(home, "AGENTS.md"), codexRules, 0600); err != nil {
			return out, err
		}
		if err = runtimeLink(skillRoot, filepath.Join(home, "skills")); err != nil {
			return out, err
		}
		out.Env = []string{"CODEX_HOME=" + home}
		if zeroSpoiler {
			out.PromptPrefix = string(rules)
		} else if personaText != "" || (loadout != nil && loadout.Instructions != "") {
			out.PromptPrefix = promptPrefix
		}
	case "dsh":
		out.PromptPrefix = promptPrefix
		patch := []map[string]any{}
		skillDirs := []string{skillRoot}
		if !zeroSpoiler && !blockNative["repo-context"] && (assets == nil || assets.ProjectSkills) {
			skillDirs = append(skillDirs, filepath.Join(projectDir, ".agents", "skills"), filepath.Join(projectDir, ".dsh", "skills"))
		}
		if plan != nil && plan.Provider != "" {
			config := map[string]any{"provider": plan.Provider, "model": plan.ModelID}
			if plan.Reasoning != "" {
				config["reasoningEffort"] = plan.Reasoning
			}
			patch = append(patch, map[string]any{"id": "agent-default-model", "name": "@deepseek-ai/dsh-agent-default-model", "config": config})
		}
		if isACP {
			preset := "workspace-write"
			if extraVars["read_only"] == "true" {
				preset = "read-only"
			}
			// Loader 配置按行整体替换，必须一并恢复 ACP profile 的预设表。
			// 不使用 danger-full-access，避免失去工作区沙箱边界。
			patch = append(patch, map[string]any{"id": "permission", "config": map[string]any{
				"defaultPreset": preset,
				"presets": map[string]any{
					"read-only":          map[string]any{"sandbox": "read-only", "approval": "never"},
					"workspace-write":    map[string]any{"sandbox": "workspace-write", "approval": "never"},
					"danger-full-access": map[string]any{"sandbox": "danger-full-access", "approval": "never"},
				},
			}})
			// ACP 后台没有交互审批 UI。sandbox 限定文件访问，工具授权请求由 ACP 运行器转 needs_input。
			patch = append(patch,
				map[string]any{"id": "sandbox-policy", "config": map[string]any{"mode": preset}},
				map[string]any{"id": "approval", "config": map[string]any{"policy": "never"}},
			)
		}
		needInspect := zeroSpoiler || assets != nil || blockNative["mcp"] || blockNative["hooks"] || blockNative["memory"] || blockNative["memories"]
		if needInspect {
			profile := "headless"
			if isACP {
				profile = "acp"
			}
			disabled, e := dshResourcePatch(extraVars["executable"], zeroSpoiler || blockNative["hooks"] || blockNative["memory"] || blockNative["memories"], profile)
			if e != nil {
				return out, e
			}
			patch = append(patch, disabled...)
		}
		disableUpstreamSkills := zeroSpoiler || blockNative["skills"] || blockNative["upstream-skills"]
		if disableUpstreamSkills {
			patch = append(patch, map[string]any{"id": "upstream-skills", "disabled": true})
		}
		if zeroSpoiler || blockNative["repo-context"] {
			patch = append(patch, map[string]any{"id": "agent-instructions", "disabled": true})
		}
		if zeroSpoiler {
			skillDirs = []string{}
		}
		includeDefaultRoots := !zeroSpoiler && !blockNative["skills"] && !blockNative["upstream-skills"] && !blockNative["default-roots"]
		patch = append(patch, map[string]any{"id": "skill-filesystem", "config": map[string]any{"includeDefaultRoots": includeDefaultRoots, "customSkillDirs": skillDirs}})
		insert := []map[string]any{}
		for _, name := range sortedKeys(selectedMCPs) {
			cfg := map[string]any{"serverName": name}
			for k, v := range selectedMCPs[name] {
				cfg[k] = v
			}
			delete(cfg, "type")
			if _, ok := cfg["url"]; ok {
				cfg["transport"] = "streamable-http"
			} else {
				cfg["transport"] = "stdio"
			}
			insert = append(insert, map[string]any{"id": "dist-runtime-mcp-" + name, "name": "@deepseek-ai/dsh-mcp-client", "config": cfg})
		}
		if len(insert) > 0 {
			patch = append(patch, map[string]any{"insert": insert})
		}
		b, err := yaml.Marshal(patch)
		if err != nil {
			return out, err
		}
		file := filepath.Join(root, "dsh-patch.yml")
		if err = AtomicWrite(file, b, 0600); err != nil {
			return out, err
		}
		out.Args = []string{"--patch", file}
		out.Env = []string{"DSH_AGENTS_HOME=" + source}
	case "agy":
		if isACP {
			if zeroSpoiler || blockNative["customizations"] {
				out.Args = []string{"--include-default-customizations=false"}
			} else {
				out.Args = []string{"--include-default-customizations=true"}
			}
			out.PromptPrefix = promptPrefix
			out.MCPServers = mcpSpecs
			return out, nil
		}
		if len(selectedMCPs) > 0 {
			return out, errors.New("当前非 ACP Antigravity 入口不支持会话级 MCP 注入")
		}
		file := filepath.Join(root, "runtime-settings.json")
		settings := map[string]any{"agentMode": "accept-edits"}
		if extraVars["read_only"] == "true" {
			settings["agentMode"] = "plan"
			settings["permissions"] = map[string]any{"deny": []string{"command(*)", "write_file(*)"}}
		}
		b, _ := json.MarshalIndent(settings, "", "  ")
		if err = AtomicWrite(file, b, 0600); err != nil {
			return out, err
		}
		out.Args = []string{"--settings", file}
		out.PromptPrefix = promptPrefix
	default:
		if isACP {
			out.PromptPrefix = promptPrefix
			out.MCPServers = mcpSpecs
			return out, nil
		}
		// 显式 overrides 的自定义非 ACP CLI 保留其原有环境和参数。
	}
	return out, nil
}

func loadHeavyMCPDefs(wHome, bundle string, extraVars map[string]string, loadout *protocol.Loadout, zeroSpoiler bool) (map[string]map[string]any, error) {
	defs := map[string]map[string]any{}
	if zeroSpoiler {
		return defs, nil
	}
	globalPath := filepath.Join(wHome, "synced", bundle, "global-mcp.yaml")
	if b, err := os.ReadFile(globalPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	} else if len(b) > 0 {
		var mcp struct {
			Servers map[string]map[string]any `yaml:"mcpServers"`
		}
		if err = yaml.Unmarshal(b, &mcp); err != nil {
			return nil, err
		}
		for name, srv := range mcp.Servers {
			if !defaults.ValidID(name) {
				return nil, errors.New("非法同步 MCP 标识")
			}
			defs[name] = normalizeMCPMap(srv)
		}
	}
	mergeHeavySpecMap := func(heavy map[string]protocol.HeavyMCPSpec) error {
		for name, spec := range heavy {
			if !defaults.ValidID(name) {
				return errors.New("非法重型 MCP 标识")
			}
			m := map[string]any{}
			if spec.Transport != "" {
				m["transport"] = spec.Transport
			}
			if len(spec.Cmd) > 0 {
				m["command"] = spec.Cmd[0]
				if len(spec.Cmd) > 1 {
					m["args"] = spec.Cmd[1:]
				}
			}
			if spec.URL != "" {
				m["url"] = spec.URL
			}
			if len(spec.Env) > 0 {
				m["env"] = spec.Env
			}
			defs[name] = m
		}
		return nil
	}
	if raw := strings.TrimSpace(extraVars["heavy_mcps_json"]); raw != "" {
		var heavy map[string]protocol.HeavyMCPSpec
		if err := json.Unmarshal([]byte(raw), &heavy); err != nil {
			return nil, fmt.Errorf("解析 heavy_mcps_json 失败: %w", err)
		}
		if err := mergeHeavySpecMap(heavy); err != nil {
			return nil, err
		}
	}
	if loadout != nil && len(loadout.HeavyMCPSpecs) > 0 {
		if err := mergeHeavySpecMap(loadout.HeavyMCPSpecs); err != nil {
			return nil, err
		}
	}
	return defs, nil
}

func normalizeMCPMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	// 兼容 HeavyMCPSpec 风格的 cmd 数组，转为 command + args 供 Codex / ACP / DSH 统一消费。
	if _, hasCmd := out["command"]; !hasCmd {
		if cmdSlice := toStringSlice(out["cmd"]); len(cmdSlice) > 0 {
			out["command"] = cmdSlice[0]
			if len(cmdSlice) > 1 {
				out["args"] = cmdSlice[1:]
			}
		}
	}
	return out
}

func selectRuntimeMCPs(defs map[string]map[string]any, plan *protocol.Execution, extraVars map[string]string, zeroSpoiler, allowLegacyAll bool) (map[string]map[string]any, []acpMCPServerSpec, error) {
	selected := map[string]map[string]any{}
	if zeroSpoiler {
		return selected, nil, nil
	}
	explicitMode := plan != nil && (plan.Loadout != nil || plan.Assets != nil)
	if explicitMode {
		wanted := []string{}
		seen := map[string]bool{}
		addName := func(name string) {
			if name != "" && !seen[name] {
				seen[name] = true
				wanted = append(wanted, name)
			}
		}
		if plan.Loadout != nil {
			for _, name := range plan.Loadout.EnableHeavyMCPs {
				addName(name)
			}
		}
		if plan.Assets != nil {
			for _, name := range plan.Assets.MCP {
				addName(name)
			}
		}
		for _, name := range wanted {
			if !defaults.ValidID(name) || defs[name] == nil {
				return nil, nil, fmt.Errorf("同步包或重型 MCP 配置缺少 %q", name)
			}
			selected[name] = defs[name]
		}
	} else if allowLegacyAll {
		for k, v := range defs {
			selected[k] = v
		}
	}
	if extraVars["reference_url"] != "" {
		selected["dist-reference"] = map[string]any{
			"url":       extraVars["reference_url"],
			"transport": "streamable-http",
		}
	}
	var specs []acpMCPServerSpec
	for _, name := range sortedKeys(selected) {
		specs = append(specs, toACPMCPSpec(name, selected[name]))
	}
	return selected, specs, nil
}

func toACPMCPSpec(name string, m map[string]any) acpMCPServerSpec {
	spec := acpMCPServerSpec{Name: name}
	if t, _ := m["transport"].(string); t != "" {
		spec.Transport = strings.ToLower(strings.TrimSpace(t))
	} else if t, _ := m["type"].(string); t != "" {
		spec.Transport = strings.ToLower(strings.TrimSpace(t))
	}
	if u, _ := m["url"].(string); u != "" {
		spec.URL = u
		if spec.Transport == "" {
			spec.Transport = "http"
		}
	}
	if cmd, _ := m["command"].(string); cmd != "" {
		spec.Cmd = append([]string{cmd}, toStringSlice(m["args"])...)
		if spec.Transport == "" {
			spec.Transport = "stdio"
		}
	} else if cmdSlice := toStringSlice(m["cmd"]); len(cmdSlice) > 0 {
		spec.Cmd = cmdSlice
		if spec.Transport == "" {
			spec.Transport = "stdio"
		}
	}
	spec.Env = toStringMap(m["env"])
	spec.Headers = toStringMap(m["headers"])
	return spec
}

func toStringSlice(v any) []string {
	switch x := v.(type) {
	case []string:
		return append([]string(nil), x...)
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func toStringMap(v any) map[string]string {
	switch x := v.(type) {
	case map[string]string:
		if len(x) == 0 {
			return nil
		}
		out := make(map[string]string, len(x))
		for k, val := range x {
			out[k] = val
		}
		return out
	case map[string]any:
		if len(x) == 0 {
			return nil
		}
		out := make(map[string]string, len(x))
		for k, val := range x {
			if s, ok := val.(string); ok {
				out[k] = s
			}
		}
		return out
	}
	return nil
}

type injectedSkill struct {
	Name    string
	Content string
}

func prepareSkillRuntime(wHome, bundle, source, root string, assets *protocol.Assets, loadout *protocol.Loadout, zeroSpoiler bool) (string, []injectedSkill, error) {
	skillRoot := filepath.Join(source, "skills")
	if zeroSpoiler {
		return skillRoot, nil, nil
	}
	var injected []injectedSkill
	seen := map[string]bool{}
	hasExplicit := (assets != nil) || (loadout != nil && len(loadout.InjectSkills) > 0)
	if !hasExplicit {
		return skillRoot, nil, nil
	}
	skillRoot = filepath.Join(root, "skills")
	if assets != nil {
		for _, name := range assets.Skills {
			if !defaults.ValidID(name) {
				return "", nil, errors.New("非法 skill 名称")
			}
			dir := filepath.Join(source, "skills", name)
			skillMD := filepath.Join(dir, "SKILL.md")
			b, err := os.ReadFile(skillMD)
			if err != nil {
				return "", nil, fmt.Errorf("同步包缺少 Skill %q", name)
			}
			if err = runtimeLink(dir, filepath.Join(skillRoot, name)); err != nil {
				return "", nil, err
			}
			if !seen[name] {
				seen[name] = true
				injected = append(injected, injectedSkill{Name: name, Content: string(b)})
			}
		}
	}
	if loadout != nil {
		devSkillsRoot := filepath.Join(wHome, "synced", "dev", "skills")
		for _, name := range loadout.InjectSkills {
			if seen[name] {
				continue
			}
			if !defaults.ValidID(name) {
				log.Printf("警告：忽略非法 Skill 名称 %q", name)
				continue
			}
			dir := filepath.Join(devSkillsRoot, name)
			skillMD := filepath.Join(dir, "SKILL.md")
			b, err := os.ReadFile(skillMD)
			if err != nil {
				log.Printf("警告：未找到全局 Skill %q（%s），已跳过注入: %v", name, skillMD, err)
				continue
			}
			if err = runtimeLink(dir, filepath.Join(skillRoot, name)); err != nil {
				return "", nil, err
			}
			seen[name] = true
			injected = append(injected, injectedSkill{Name: name, Content: string(b)})
		}
	}
	return skillRoot, injected, nil
}

func readLoadoutPersona(wHome, bundle string, loadout *protocol.Loadout) string {
	if loadout == nil || strings.TrimSpace(loadout.Persona) == "" {
		return ""
	}
	if defaults.ValidID(loadout.Persona) {
		p := filepath.Join(wHome, "synced", bundle, "personas", loadout.Persona+".md")
		if b, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(b)) != "" {
			return strings.TrimSpace(string(b))
		}
	}
	return "角色人设：" + strings.TrimSpace(loadout.Persona)
}

func mergeCodexAgentsMD(rules []byte, persona string, loadout *protocol.Loadout, zeroSpoiler bool) []byte {
	var parts []string
	if len(rules) > 0 {
		parts = append(parts, string(rules))
	}
	if !zeroSpoiler {
		if persona != "" {
			parts = append(parts, persona)
		}
		if loadout != nil && strings.TrimSpace(loadout.Instructions) != "" {
			parts = append(parts, "岗位补充要求：\n"+strings.TrimSpace(loadout.Instructions))
		}
	}
	return []byte(strings.Join(parts, "\n\n"))
}

func buildRuntimePromptPrefix(rules, persona string, loadout *protocol.Loadout, skills []injectedSkill, zeroSpoiler, isACP bool, kind string, blockNative []string) string {
	hasLoadout := persona != "" || (loadout != nil && strings.TrimSpace(loadout.Instructions) != "") || len(skills) > 0
	if !hasLoadout && len(blockNative) == 0 && !(zeroSpoiler && (isACP || kind == "agy") && kind != "dsh" && kind != "codex") {
		return rules
	}
	var parts []string
	if rules != "" {
		parts = append(parts, rules)
	}
	if zeroSpoiler && kind != "dsh" && kind != "codex" {
		parts = append(parts, "零剧透隔离模式：严禁读取项目未提供的内部设计文档、历史会话、外部记忆或自带默认资产。")
	}
	if persona != "" {
		parts = append(parts, persona)
	}
	if loadout != nil && strings.TrimSpace(loadout.Instructions) != "" {
		parts = append(parts, "岗位补充要求：\n"+strings.TrimSpace(loadout.Instructions))
	}
	if len(skills) > 0 && (isACP || kind == "agy") && kind != "dsh" && kind != "codex" {
		var sb strings.Builder
		sb.WriteString("已挂载全局个人技能（请按以下技能指引执行）：")
		for _, sk := range skills {
			sb.WriteString("\n\n## 全局技能：")
			sb.WriteString(sk.Name)
			sb.WriteString("\n")
			sb.WriteString(strings.TrimSpace(sk.Content))
		}
		parts = append(parts, sb.String())
	}
	if len(blockNative) > 0 {
		parts = append(parts, "原生能力屏蔽约束：本回合禁止调用或参考以下原生能力："+strings.Join(blockNative, ", "))
	}
	return strings.Join(parts, "\n\n")
}

func runtimeLink(source, target string) error {
	if _, err := os.Stat(source); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if link, err := os.Readlink(target); err == nil {
		if link == source {
			return nil
		}
		return errors.New("隔离运行时链接目标冲突")
	}
	if _, err := os.Lstat(target); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	if err := os.Symlink(source, target); err != nil {
		info, e := os.Stat(source)
		if e != nil {
			return e
		}
		if info.IsDir() {
			return fmt.Errorf("运行时目录链接失败（续接需要原会话目录）: %w", err)
		}
		b, e := os.ReadFile(source)
		if e != nil {
			return e
		}
		return AtomicWrite(target, b, 0600)
	}
	return nil
}
func splitTOMLTables(text string) (string, string) {
	if strings.HasPrefix(text, "[") {
		return "", text
	}
	if i := strings.Index(text, "\n["); i >= 0 {
		return text[:i] + "\n", text[i:]
	}
	return text, ""
}

// 只继承登录方式与模型路由；MCP、Hook、规则和功能开关不随原生配置进入运行时。
func codexModelConfig(text, userHome string) string {
	var top, tables strings.Builder
	section := ""
	keys := map[string]bool{"model": true, "model_provider": true, "model_reasoning_effort": true, "preferred_auth_method": true, "cli_auth_credentials_store": true, "openai_base_url": true, "model_catalog_json": true}
	for _, line := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "[") {
			section = strings.Trim(trim, "[]")
		}
		if strings.HasPrefix(section, "model_providers.") {
			tables.WriteString(line + "\n")
			continue
		}
		if section == "" {
			key, value, _ := strings.Cut(trim, "=")
			key = strings.TrimSpace(key)
			if keys[key] {
				if key == "model_catalog_json" {
					value = strings.TrimSpace(value)
					// 路径为单行 TOML 字符串；保留其余字段原文，避免牵连个人配置。
					var catalog string
					if strings.HasPrefix(value, "'") {
						if end := strings.Index(value[1:], "'"); end >= 0 {
							catalog = value[1 : 1+end]
						}
					} else if strings.HasPrefix(value, `"`) {
						for i := 1; i < len(value); i++ {
							if value[i] == '\\' {
								i++
								continue
							}
							if value[i] == '"' {
								catalog, _ = strconv.Unquote(value[:i+1])
								break
							}
						}
					}
					if strings.HasPrefix(catalog, "~/") {
						line = key + " = " + strconv.Quote(filepath.Join(userHome, filepath.FromSlash(catalog[2:])))
					}
				}
				top.WriteString(line + "\n")
			}
		}
	}
	return top.String() + tables.String()
}

// 使用真实配置树的 id 禁用外部插件，无特定记忆产品耦合。
func dshResourcePatch(executable string, clean bool, profile string) ([]map[string]any, error) {
	if executable == "" {
		executable = "dsh"
	}
	if profile == "" {
		profile = "headless"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, executable, "--profile", profile, "--dump-config").Output()
	if err != nil {
		return nil, fmt.Errorf("读取 DSH 配置以建立隔离失败: %w", err)
	}
	var rows []struct {
		ID     string    `yaml:"id"`
		Name   string    `yaml:"name"`
		Group  bool      `yaml:"group"`
		Config yaml.Node `yaml:"config"`
	}
	if err = yaml.Unmarshal(b, &rows); err != nil {
		return nil, err
	}
	patch := []map[string]any{}
	for len(rows) > 0 {
		row := rows[0]
		rows = rows[1:]
		if row.Group {
			var children []struct {
				ID     string    `yaml:"id"`
				Name   string    `yaml:"name"`
				Group  bool      `yaml:"group"`
				Config yaml.Node `yaml:"config"`
			}
			if e := row.Config.Decode(&children); e != nil {
				return nil, e
			}
			rows = append(rows, children...)
		}
		if row.ID == "" {
			continue
		}
		name := row.Name
		external := (!strings.HasPrefix(name, "@deepseek-ai/") && name != "cordis:group") || strings.Contains(name, "hook")
		if clean && external || name == "@deepseek-ai/dsh-mcp-client" || name == "@deepseek-ai/dsh-mcp-manager" {
			patch = append(patch, map[string]any{"id": row.ID, "disabled": true})
		}
	}
	return patch, nil
}
