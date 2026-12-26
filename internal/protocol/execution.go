package protocol

// HeavyMCPSpec 描述按需临时挂载的重型 MCP 服务规格。
type HeavyMCPSpec struct {
	Name      string            `json:"name,omitempty" yaml:"name,omitempty"`
	Transport string            `json:"transport" yaml:"transport"` // stdio | streamable-http | sse
	Cmd       []string          `json:"cmd,omitempty" yaml:"cmd,omitempty"`
	URL       string            `json:"url,omitempty" yaml:"url,omitempty"`
	Env       map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
}

// Loadout 描述单次派单的岗位装备包（人设、附加要求、注入技能、重型 MCP、原生能力屏蔽与隔离级别）。
type Loadout struct {
	Persona         string                  `json:"persona,omitempty"`
	Instructions    string                  `json:"instructions,omitempty"`
	InjectSkills    []string                `json:"inject_skills,omitempty"`
	EnableHeavyMCPs []string                `json:"enable_heavy_mcps,omitempty"`
	HeavyMCPSpecs   map[string]HeavyMCPSpec `json:"heavy_mcp_specs,omitempty"`
	BlockNative     []string                `json:"block_native,omitempty"`
	Isolation       string                  `json:"isolation,omitempty"` // standard | independent_ro | zero_spoiler
}

// Execution 是已解析的派单快照，命令与密钥均保留在 Worker。
type Execution struct {
	Executor           string   `json:"executor,omitempty"`
	Harness            string   `json:"harness,omitempty"`
	Driver             string   `json:"driver,omitempty"`
	Surface            string   `json:"surface,omitempty"`
	Runtime            string   `json:"runtime,omitempty"`
	Transport          string   `json:"transport,omitempty"`
	TemplateHash       string   `json:"template_hash,omitempty"`
	Preset             string   `json:"preset,omitempty"`
	Model              string   `json:"model,omitempty"`
	Provider           string   `json:"provider,omitempty"`
	ModelID            string   `json:"model_id,omitempty"`
	Reasoning          string   `json:"reasoning,omitempty"`
	Mode               string   `json:"mode,omitempty"`
	Isolation          string   `json:"isolation,omitempty"`
	IsolationSource    string   `json:"isolation_source,omitempty"`
	ACPProtocolVersion int      `json:"acp_protocol_version,omitempty"`
	Assets             *Assets  `json:"assets,omitempty"`
	Loadout            *Loadout `json:"loadout,omitempty"`
	Instructions       string   `json:"instructions,omitempty"`
}

type Assets struct {
	Skills        []string          `json:"skills" yaml:"skills"`
	MCP           []string          `json:"mcp" yaml:"mcp"`
	ProjectSkills bool              `json:"project_skills,omitempty" yaml:"project_skills,omitempty"`
	SyncHash      string            `json:"sync_hash,omitempty" yaml:"-"`
	ItemDigests   map[string]string `json:"item_digests,omitempty" yaml:"-"`
}

type Entry struct {
	Runtime      string   `json:"runtime"`
	Kind         string   `json:"kind,omitempty"` // harness | alias（内置通用入口 vs worker.yaml 模型/自定义别名）
	Resume       bool     `json:"resume"`
	TemplateHash string   `json:"template_hash"`
	Capabilities []string `json:"capabilities,omitempty"`
	Version      string   `json:"version,omitempty"`
}

type Selection struct {
	Executor  string `json:"executor,omitempty" yaml:"executor,omitempty"`
	Preset    string `json:"preset,omitempty" yaml:"preset,omitempty"`
	Model     string `json:"model,omitempty" yaml:"model,omitempty"`
	Reasoning string `json:"reasoning,omitempty" yaml:"reasoning,omitempty"`
}

// Verdict 与进程状态分开，未知值不能自动通过。
func (e TaskEvent) Verdict() string {
	v, _ := e.StructuredResult["verdict"].(string)
	switch v {
	case "pass", "fail", "changes_required", "needs_input", "blocked", "inconclusive":
		return v
	}
	return ""
}
