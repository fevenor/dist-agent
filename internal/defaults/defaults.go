package defaults

import (
	"strings"
	"time"
)

// Archive retention caps for ~/.dist-agent/runs/archive/.
const (
	ArchiveMaxCount = 30
	ArchiveMaxAge   = 7 * 24 * time.Hour
)

// AgentTemplate 定义后台模式 CLI/ACP 智能体的启动模板。
type AgentTemplate struct {
	Cmd        []string `yaml:"cmd"`
	Stdin      bool     `yaml:"stdin"`
	ResumeArgs []string `yaml:"resume_args,omitempty"`
	ResumeCmd  []string `yaml:"resume_cmd,omitempty"`
	Driver     string   `yaml:"driver,omitempty"`    // acp | codex | cua-desktop | custom
	Surface    string   `yaml:"surface,omitempty"`   // cli | desktop
	Runtime    string   `yaml:"runtime,omitempty"`   // codex | dsh | agy | acp | custom；省略按入口推导。
	Transport  string   `yaml:"transport,omitempty"` // stdio ACP transport；与 runtime family 正交。
}

// MCPUpstream 定义工作机 MCP 网关上游配置。
type MCPUpstream struct {
	Cmd            []string `yaml:"cmd"`
	IdleTimeoutMin int      `yaml:"idle_timeout_min"`
	DenyTools      []string `yaml:"deny_tools,omitempty"`
	WriteTools     []string `yaml:"write_tools,omitempty"`
	ReadTools      []string `yaml:"read_tools,omitempty"`
}

// CanonicalHarnessName 将历史别名或简写工具标识归一化为标准工具名。
func CanonicalHarnessName(name string) string {
	trimmed := strings.TrimSpace(name)
	switch strings.ToLower(trimmed) {
	case "antigravity-cli", "agy":
		return "agy-cli"
	case "z-cli":
		return "zcode-cli"
	case "codex":
		return "codex-cli"
	default:
		return trimmed
	}
}

// DefaultAgentTemplates 返回随程序内置的默认后台智能体启动模板。
func DefaultAgentTemplates() map[string]AgentTemplate {
	agyTemplate := AgentTemplate{
		Cmd:       []string{"agy", "acp", "--sandbox"},
		Driver:    "acp",
		Surface:   "cli",
		Runtime:   "agy",
		Transport: "acp",
	}
	zcodeTemplate := AgentTemplate{
		// 实测 Linux /usr/bin/zcode 为桌面 GUI，CLI ACP 必须调用 z-cli acp。
		Cmd:       []string{"z-cli", "acp"},
		Driver:    "acp",
		Surface:   "cli",
		Runtime:   "acp",
		Transport: "acp",
	}
	return map[string]AgentTemplate{
		"codex-cli": {
			Cmd:       []string{"codex", "exec", "--json", "--cd", "{{project_dir}}", "--sandbox", "workspace-write", "-"},
			Stdin:     true,
			ResumeCmd: []string{"codex", "exec", "resume", "--json", "{{session_id}}", "-"},
			Driver:    "codex",
			Surface:   "cli",
			Runtime:   "codex",
		},
		"agy-cli":         agyTemplate,
		"antigravity-cli": agyTemplate,
		"zcode-cli":       zcodeTemplate,
		"z-cli":           zcodeTemplate,
		"codebuddy": {
			Cmd:       []string{"codebuddy", "--acp"},
			Driver:    "acp",
			Surface:   "cli",
			Runtime:   "acp",
			Transport: "acp",
		},
		"dsh": {
			Cmd:       []string{"dsh", "--profile", "acp"},
			Driver:    "acp",
			Surface:   "cli",
			Runtime:   "dsh",
			Transport: "acp",
		},
	}
}

// DefaultMCPUpstreams 返回随程序内置的默认 MCP 上游与安全裁剪策略。
func DefaultMCPUpstreams() map[string]MCPUpstream {
	return map[string]MCPUpstream{
		"serena": {
			Cmd:            []string{"serena", "start-mcp-server", "--project", "{{project_dir}}", "--agent-interface", "tools", "--open-web-dashboard", "false"},
			IdleTimeoutMin: 3,
			DenyTools:      []string{"execute_shell_command", "write_memory", "read_memory", "delete_memory", "edit_memory", "rename_memory", "onboarding", "switch_modes", "activate_project"},
			WriteTools:     []string{"dist_openspec", "replace_symbol_body", "insert_after_symbol", "insert_before_symbol", "replace_content", "create_text_file", "rename_symbol", "delete_lines", "replace_lines", "insert_at_line"},
			ReadTools:      []string{"dist_openspec", "read_file", "find_file", "list_dir", "search_for_pattern", "get_symbols_overview", "find_symbol", "find_referencing_symbols", "get_current_config", "check_onboarding_performed", "initial_instructions"},
		},
		"desktop-commander": {
			Cmd:            []string{"npx", "-y", "@wonderwhy-er/desktop-commander"},
			IdleTimeoutMin: 3,
			DenyTools:      []string{"start_process", "interact_with_process", "kill_process", "list_processes", "execute_command"},
			WriteTools:     []string{"dist_openspec", "write_file", "edit_block", "create_directory", "move_file"},
			ReadTools:      []string{"dist_openspec", "read_file", "read_multiple_files", "list_directory", "get_file_info", "start_search", "get_more_search_results", "stop_search"},
		},
		"cua": {
			Cmd:            []string{"cua-driver", "mcp"},
			IdleTimeoutMin: 30,
		},
	}
}
