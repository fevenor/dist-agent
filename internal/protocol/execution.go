package protocol

// Execution 是已解析的派单快照，命令与密钥均保留在 Worker。
type Execution struct {
	Executor     string  `json:"executor,omitempty"`
	Harness      string  `json:"harness,omitempty"`
	Runtime      string  `json:"runtime,omitempty"`
	TemplateHash string  `json:"template_hash,omitempty"`
	Preset       string  `json:"preset,omitempty"`
	Model        string  `json:"model,omitempty"`
	Provider     string  `json:"provider,omitempty"`
	ModelID      string  `json:"model_id,omitempty"`
	Reasoning    string  `json:"reasoning,omitempty"`
	Isolation    string  `json:"isolation,omitempty"`
	Assets       *Assets `json:"assets,omitempty"`
	Instructions string  `json:"instructions,omitempty"`
}

type Assets struct {
	Skills        []string `json:"skills" yaml:"skills"`
	MCP           []string `json:"mcp" yaml:"mcp"`
	ProjectSkills bool     `json:"project_skills,omitempty" yaml:"project_skills,omitempty"`
	SyncHash      string   `json:"sync_hash,omitempty" yaml:"-"`
}

type Entry struct {
	Runtime      string `json:"runtime"`
	Resume       bool   `json:"resume"`
	TemplateHash string `json:"template_hash"`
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
