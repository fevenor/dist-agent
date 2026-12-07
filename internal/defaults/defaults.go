package defaults

import "time"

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
}

// MCPUpstream 定义工作机 MCP 网关上游配置。
type MCPUpstream struct {
	Cmd            []string `yaml:"cmd"`
	IdleTimeoutMin int      `yaml:"idle_timeout_min"`
	DenyTools      []string `yaml:"deny_tools,omitempty"`
	WriteTools     []string `yaml:"write_tools,omitempty"`
	ReadTools      []string `yaml:"read_tools,omitempty"`
}

// DefaultAgentTemplates 返回随程序内置的默认后台智能体启动模板。
func DefaultAgentTemplates() map[string]AgentTemplate {
	return map[string]AgentTemplate{
		"codex-cli": {
			Cmd:       []string{"codex", "exec", "--json", "--cd", "{{project_dir}}", "-"},
			Stdin:     true,
			ResumeCmd: []string{"codex", "exec", "resume", "--json", "{{session_id}}", "-"},
		},
		"antigravity-cli": {
			Cmd:        []string{"agy", "--print", "{{prompt}}", "--output-format", "stream-json"},
			ResumeArgs: []string{"--conversation", "{{session_id}}"},
		},
		"dsh": {
			Cmd:        []string{"dsh", "headless", "--json", "-"},
			Stdin:      true,
			ResumeArgs: []string{"--session-id", "{{session_id}}"},
		},
	}
}

// DefaultMCPUpstreams 返回随程序内置的默认 MCP 上游与安全裁剪策略。
func DefaultMCPUpstreams() map[string]MCPUpstream {
	return map[string]MCPUpstream{
		"serena": {
			Cmd:            []string{"serena", "start-mcp-server", "--project", "{{project_dir}}", "--agent-interface", "tools", "--open-web-dashboard", "false"},
			IdleTimeoutMin: 30,
			DenyTools:      []string{"execute_shell_command", "write_memory", "read_memory", "delete_memory", "edit_memory", "rename_memory", "onboarding", "switch_modes", "activate_project"},
			WriteTools:     []string{"replace_symbol_body", "insert_after_symbol", "insert_before_symbol", "replace_content", "create_text_file", "rename_symbol", "delete_lines", "replace_lines", "insert_at_line"},
			ReadTools:      []string{"read_file", "find_file", "list_dir", "search_for_pattern", "get_symbols_overview", "find_symbol", "find_referencing_symbols", "get_current_config", "check_onboarding_performed", "initial_instructions"},
		},
		"desktop-commander": {
			Cmd:            []string{"npx", "-y", "@wonderwhy-er/desktop-commander"},
			IdleTimeoutMin: 30,
			DenyTools:      []string{"start_process", "interact_with_process", "kill_process", "list_processes", "execute_command"},
			WriteTools:     []string{"write_file", "edit_block", "create_directory", "move_file"},
			ReadTools:      []string{"read_file", "read_multiple_files", "list_directory", "get_file_info", "start_search", "get_more_search_results", "stop_search"},
		},
		"cua": {
			Cmd:            []string{"cua-driver", "mcp"},
			IdleTimeoutMin: 30,
		},
	}
}
