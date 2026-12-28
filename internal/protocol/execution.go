package protocol

import "strings"

// MCPSpec 描述按需临时挂载的 MCP 服务规格（stdio 本地进程，或 streamable-http / sse 远程服务）。
type MCPSpec struct {
	Name      string            `json:"name,omitempty" yaml:"name,omitempty"`
	Transport string            `json:"transport" yaml:"transport"` // stdio | streamable-http | sse
	Cmd       []string          `json:"cmd,omitempty" yaml:"cmd,omitempty"`
	URL       string            `json:"url,omitempty" yaml:"url,omitempty"`
	Env       map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
	Headers   map[string]string `json:"headers,omitempty" yaml:"headers,omitempty"`
}

// Loadout 描述单次派单的岗位装备包（人设、附加要求、注入技能、按需 MCP、原生能力屏蔽与隔离级别）。
type Loadout struct {
	Persona      string             `json:"persona,omitempty"`
	Instructions string             `json:"instructions,omitempty"`
	InjectSkills []string           `json:"inject_skills,omitempty"`
	EnableMCPs   []string           `json:"enable_mcps,omitempty"`
	MCPSpecs     map[string]MCPSpec `json:"mcp_specs,omitempty"`
	BlockNative  []string           `json:"block_native,omitempty"`
	Isolation    string             `json:"isolation,omitempty"` // standard | independent_ro | zero_spoiler
}

// Execution 是已解析的派单快照，命令与密钥均保留在 Worker。
type Execution struct {
	Harness            string   `json:"harness,omitempty"`
	Driver             string   `json:"driver,omitempty"`
	Surface            string   `json:"surface,omitempty"`
	Runtime            string   `json:"runtime,omitempty"`
	Transport          string   `json:"transport,omitempty"`
	Preset             string   `json:"preset,omitempty"`
	Model              string   `json:"model,omitempty"`
	Provider           string   `json:"provider,omitempty"`
	ModelID            string   `json:"model_id,omitempty"`
	Reasoning          string   `json:"reasoning,omitempty"`
	Mode               string   `json:"mode,omitempty"`
	Isolation          string   `json:"isolation,omitempty"`
	ACPProtocolVersion int      `json:"acp_protocol_version,omitempty"`
	Loadout            *Loadout `json:"loadout,omitempty"`
	Instructions       string   `json:"instructions,omitempty"`
}

// Selection 是直接派单时的显式选模参数：预设、或具体模型 / 思考档位 / 工具载体的组合。
type Selection struct {
	Harness   string `json:"harness,omitempty" yaml:"harness,omitempty"`
	Preset    string `json:"preset,omitempty" yaml:"preset,omitempty"`
	Model     string `json:"model,omitempty" yaml:"model,omitempty"`
	Reasoning string `json:"reasoning,omitempty" yaml:"reasoning,omitempty"`
}

// Verdict 与进程状态分开，未知值不能自动通过。
func (e TaskEvent) Verdict() string {
	v, _ := e.StructuredResult["verdict"].(string)
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "pass", "fail", "changes_required", "needs_input", "blocked", "inconclusive":
		return strings.ToLower(strings.TrimSpace(v))
	}
	return ""
}
