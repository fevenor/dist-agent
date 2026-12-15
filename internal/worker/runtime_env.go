package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"gopkg.in/yaml.v3"
)

type AgentRuntime struct {
	Args         []string `json:"args,omitempty"`
	Env          []string `json:"env,omitempty"`
	PromptPrefix string   `json:"prompt_prefix,omitempty"`
}

// agentRuntimeKind 使自定义入口沿用引擎门控；显式 custom 可保留完全自定义行为。
func agentRuntimeKind(agentName string, template defaults.AgentTemplate) string {
	normalize := func(value string) string {
		return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".exe")
	}
	if value := strings.TrimSpace(template.Runtime); value != "" {
		switch kind := normalize(value); kind {
		case "codex", "dsh", "agy":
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
	}
	if len(template.Cmd) > 0 {
		base := filepath.Base(strings.ReplaceAll(template.Cmd[0], `\`, "/"))
		switch kind := normalize(base); kind {
		case "codex", "dsh", "agy":
			return kind
		}
	}
	return ""
}

func readOnlyAgentTemplate(agentName string, template defaults.AgentTemplate) defaults.AgentTemplate {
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
	if plan != nil {
		assets = plan.Assets
	}
	clean := sessionMode == "new_clean" || hostBundle == "walkthrough" || plan != nil && plan.Isolation == "clean"
	bundle := hostBundle
	if bundle == "" {
		bundle = "dev"
	}
	if clean {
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
	var mcp struct {
		Servers map[string]map[string]any `yaml:"mcpServers"`
	}
	if !clean {
		b, err := os.ReadFile(filepath.Join(source, "global-mcp.yaml"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return out, err
		}
		if len(b) > 0 {
			if err = yaml.Unmarshal(b, &mcp); err != nil {
				return out, err
			}
		}
		for name := range mcp.Servers {
			if !defaults.ValidID(name) {
				return out, errors.New("非法同步 MCP 标识")
			}
		}
	}
	skillRoot := filepath.Join(source, "skills")
	if assets != nil && !clean {
		selected := make(map[string]map[string]any)
		for _, name := range assets.MCP {
			if !defaults.ValidID(name) || mcp.Servers[name] == nil {
				return out, fmt.Errorf("同步包缺少 MCP %q", name)
			}
			selected[name] = mcp.Servers[name]
		}
		mcp.Servers = selected
		skillRoot = filepath.Join(root, "skills")
		for _, name := range assets.Skills {
			if !defaults.ValidID(name) {
				return out, errors.New("非法 skill 名称")
			}
			dir := filepath.Join(source, "skills", name)
			if info, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil || !info.Mode().IsRegular() {
				return out, fmt.Errorf("同步包缺少 Skill %q", name)
			}
			if err = runtimeLink(dir, filepath.Join(skillRoot, name)); err != nil {
				return out, err
			}
		}
	}
	if !clean && extraVars["reference_url"] != "" {
		if mcp.Servers == nil {
			mcp.Servers = map[string]map[string]any{}
		}
		mcp.Servers["dist-reference"] = map[string]any{"url": extraVars["reference_url"]}
	}
	userHome, err := os.UserHomeDir()
	if h := extraVars["user_home"]; h != "" {
		userHome = h
	}
	if err != nil {
		return out, err
	}
	kind := agentRuntimeKind(agentName, defaults.AgentTemplate{Runtime: extraVars["runtime"], Cmd: []string{extraVars["executable"]}})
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
		if clean {
			text = "project_doc_max_bytes = 0\n" + text
		}
		trust := "trusted"
		if clean || assets != nil && !assets.ProjectSkills {
			trust = "untrusted"
		}
		text += "\n[projects." + strconv.Quote(projectDir) + "]\ntrust_level = " + strconv.Quote(trust) + "\n" + tables
		if clean {
			text += "\n[features]\nmemories = false\nhooks = false\nplugin_hooks = false\n[skills]\ninclude_instructions = false\n"
			out.Args = []string{"-c", "project_doc_max_bytes=0", "-c", "features.memories=false", "-c", "features.hooks=false", "-c", "features.plugin_hooks=false", "-c", "skills.include_instructions=false"}
		}
		for _, name := range sortedKeys(mcp.Servers) {
			text += "\n[mcp_servers." + strconv.Quote(name) + "]\n"
			for _, key := range []string{"command", "args", "url", "bearer_token_env_var", "env", "env_http_headers", "headers"} {
				if v, ok := mcp.Servers[name][key]; ok {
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
		if err = AtomicWrite(filepath.Join(home, "AGENTS.md"), rules, 0600); err != nil {
			return out, err
		}
		if err = runtimeLink(skillRoot, filepath.Join(home, "skills")); err != nil {
			return out, err
		}
		out.Env = []string{"CODEX_HOME=" + home}
		if clean {
			out.PromptPrefix = string(rules)
		}
	case "dsh":
		out.PromptPrefix = string(rules)
		patch := []map[string]any{}
		skillDirs := []string{skillRoot}
		if assets == nil || assets.ProjectSkills {
			skillDirs = append(skillDirs, filepath.Join(projectDir, ".agents", "skills"), filepath.Join(projectDir, ".dsh", "skills"))
		}
		if plan != nil && plan.Provider != "" {
			config := map[string]any{"provider": plan.Provider, "model": plan.ModelID}
			if plan.Reasoning != "" {
				config["reasoningEffort"] = plan.Reasoning
			}
			patch = append(patch, map[string]any{"id": "agent-default-model", "name": "@deepseek-ai/dsh-agent-default-model", "config": config})
		}
		if clean || assets != nil {
			disabled, e := dshResourcePatch(extraVars["executable"], clean)
			if e != nil {
				return out, e
			}
			patch = append(patch, disabled...)
			patch = append(patch, map[string]any{"id": "upstream-skills", "disabled": true})
			if clean {
				skillDirs = []string{}
				patch = append(patch, map[string]any{"id": "agent-instructions", "disabled": true})
			}
		}
		patch = append(patch, map[string]any{"id": "skill-filesystem", "config": map[string]any{"includeDefaultRoots": false, "customSkillDirs": skillDirs}})
		insert := []map[string]any{}
		for _, name := range sortedKeys(mcp.Servers) {
			cfg := map[string]any{"serverName": name}
			for k, v := range mcp.Servers[name] {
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
		// 本机实测 --settings 只接受 CLI settings.json 键，hooks/MCP/自定义根均拒绝。
		// 不以无效配置冒充隔离：独立走查须使用支持隔离的 CLI 或桌面 new_clean。
		if clean {
			return out, errors.New("当前 agy --settings 不支持禁用全局 Hook/自定义配置，无法保证 new_clean/walkthrough 隔离；请选用支持隔离的执行入口")
		}
		if len(mcp.Servers) > 0 {
			return out, errors.New("当前 agy --settings 不支持会话级 MCP 注入，未加载同步 MCP；请选用 codex-cli/dsh")
		}
		if entries, e := os.ReadDir(skillRoot); e == nil && len(entries) > 0 {
			return out, errors.New("当前 agy --settings 不支持独立 Skill 目录注入，未加载同步 Skills；请选用 codex-cli/dsh")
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
		out.PromptPrefix = string(rules)
	default: // 显式 overrides 的自定义 CLI 保留其原有环境和参数。
	}
	return out, nil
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
func dshResourcePatch(executable string, clean bool) ([]map[string]any, error) {
	if executable == "" {
		executable = "dsh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, executable, "--profile", "headless", "--dump-config").Output()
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
