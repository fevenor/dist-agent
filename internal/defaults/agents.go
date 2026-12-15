package defaults

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"dist-agent/internal/protocol"
	"gopkg.in/yaml.v3"
)

// 控制端只存模型映射和资源名。启动命令由 Worker 本地模板提供。
type Agents struct {
	Harnesses map[string]Harness            `yaml:"harnesses" json:"harnesses"`
	Executors map[string]Executor           `yaml:"executors" json:"executors"`
	Presets   map[string]protocol.Selection `yaml:"presets" json:"presets"`
	Roles     map[string]Role               `yaml:"roles" json:"roles"`
}

type Harness struct {
	Runtime       string   `yaml:"runtime" json:"runtime"`
	Agent         string   `yaml:"agent" json:"agent,omitempty"`
	Skills        []string `yaml:"skills" json:"skills,omitempty"`
	MCP           []string `yaml:"mcp" json:"mcp,omitempty"`
	ProjectSkills bool     `yaml:"project_skills" json:"project_skills,omitempty"`
}
type Executor struct {
	Host    string           `yaml:"host" json:"host"`
	Harness string           `yaml:"harness" json:"harness"`
	Agent   string           `yaml:"agent" json:"agent,omitempty"`
	Models  map[string]Model `yaml:"models" json:"models"`
	Limit   int              `yaml:"concurrency" json:"concurrency,omitempty"`
}
type Model struct {
	ID        string   `yaml:"id" json:"id"`
	Provider  string   `yaml:"provider" json:"provider,omitempty"`
	Agent     string   `yaml:"agent" json:"agent,omitempty"`
	Reasoning []string `yaml:"reasoning" json:"reasoning,omitempty"`
}
type Role struct {
	protocol.Selection `yaml:",inline"`
	Label              string   `yaml:"label" json:"label,omitempty"`
	Instructions       string   `yaml:"instructions" json:"-"`
	Prefer             []string `yaml:"prefer" json:"prefer,omitempty"`
	ReadOnly           bool     `yaml:"read_only" json:"read_only,omitempty"`
	Isolation          string   `yaml:"isolation" json:"isolation,omitempty"`
	Skills             []string `yaml:"skills" json:"skills,omitempty"`
	MCP                []string `yaml:"mcp" json:"mcp,omitempty"`
	ProjectSkills      *bool    `yaml:"project_skills" json:"project_skills,omitempty"`
}

// 可选声明文件按需重读，未知字段或多文档 YAML 不应悄悄改变运行策略。
func ReadOptional(home, file string, target any) error {
	b, err := os.ReadFile(filepath.Join(home, file))
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(bytes.TrimSpace(b)) == 0) {
		return nil
	}
	if err != nil {
		return err
	}
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if err = d.Decode(target); err != nil && err != io.EOF {
		return fmt.Errorf("%s: %w", file, err)
	}
	if err = d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("%s 只允许一个 YAML 文档", file)
	}
	return nil
}

func (a Agents) Harness(id string) Harness {
	h := a.Harnesses[id]
	if h.Runtime == "" {
		h.Runtime = id
	}
	if h.Agent == "" {
		h.Agent = map[string]string{"codex": "codex-cli", "dsh": "dsh", "agy": "antigravity-cli"}[h.Runtime]
	}
	return h
}

func validNames(names []string) bool {
	for _, id := range names {
		if !ValidID(id) {
			return false
		}
	}
	return true
}

func LoadAgents(home string) (Agents, error) {
	var a Agents
	if err := ReadOptional(home, "agents.yaml", &a); err != nil {
		return a, err
	}
	for name := range a.Harnesses {
		h := a.Harness(name)
		if !ValidID(name) || !slices.Contains([]string{"codex", "dsh", "agy", "custom"}, h.Runtime) || !validNames(h.Skills) || !validNames(h.MCP) || (h.Agent != "" && !ValidID(h.Agent)) {
			return a, fmt.Errorf("非法 harness 配置 %q", name)
		}
	}
	for name, x := range a.Executors {
		h := a.Harness(x.Harness)
		if !ValidID(name) || !ValidID(x.Host) || !ValidID(x.Harness) || x.Limit < 0 || len(x.Models) == 0 || !slices.Contains([]string{"codex", "dsh", "agy", "custom"}, h.Runtime) {
			return a, fmt.Errorf("非法 executor 配置 %q", name)
		}
		for alias, m := range x.Models {
			entry := m.Agent
			if entry == "" {
				entry = x.Agent
			}
			if entry == "" {
				entry = h.Agent
			}
			if !ValidID(alias) || !ValidID(entry) || m.ID == "" || len(m.ID) > 192 || strings.ContainsAny(m.ID, "\n\r\t{}\x00") || strings.HasPrefix(m.ID, "-") || !validNames(m.Reasoning) || (m.Provider != "" && !ValidID(m.Provider)) {
				return a, fmt.Errorf("非法模型绑定 %s/%s", name, alias)
			}
			if h.Runtime == "dsh" && m.Provider == "" && m.Agent == "" {
				return a, fmt.Errorf("DSH 模型 %s/%s 须配置 provider 或绑定固定 agent", name, alias)
			}
			if (h.Runtime == "custom" || h.Runtime == "dsh" && m.Provider == "") && len(m.Reasoning) > 1 {
				return a, fmt.Errorf("固定入口 %s/%s 只能声明一种推理档位", name, alias)
			}
		}
	}
	for name, p := range a.Presets {
		if !ValidID(name) || p.Preset != "" || !a.Supports(p) {
			return a, fmt.Errorf("执行预设 %q 无兼容入口", name)
		}
	}
	for name, r := range a.Roles {
		if !ValidID(name) || !validNames(r.Skills) || !validNames(r.MCP) || len(r.Instructions) > 8192 || (r.Isolation != "" && r.Isolation != "clean") {
			return a, fmt.Errorf("非法角色配置 %q", name)
		}
		if r.Isolation == "clean" && (len(r.Skills)+len(r.MCP) > 0 || r.ProjectSkills != nil && *r.ProjectSkills) {
			return a, fmt.Errorf("独立角色 %q 禁止加载开发资源", name)
		}
		for _, id := range r.Prefer {
			if _, ok := a.Executors[id]; !ok {
				return a, fmt.Errorf("角色 %q 引用了未知入口 %s", name, id)
			}
		}
		if _, err := a.Choose(r.Selection); err != nil {
			return a, fmt.Errorf("角色 %q: %w", name, err)
		}
	}
	return a, nil
}

func (a Agents) Supports(p protocol.Selection) bool {
	for name, x := range a.Executors {
		if p.Executor != "" && p.Executor != name {
			continue
		}
		m, ok := x.Models[p.Model]
		if ok && ((p.Reasoning == "" && len(m.Reasoning) <= 1) || slices.Contains(m.Reasoning, p.Reasoning)) {
			return true
		}
	}
	return false
}

func (a Agents) Choose(sel protocol.Selection) (protocol.Selection, error) {
	if sel.Preset != "" {
		p, ok := a.Presets[sel.Preset]
		if !ok {
			return sel, fmt.Errorf("未知预设 %q", sel.Preset)
		}
		if sel.Model != "" || sel.Reasoning != "" || (p.Executor != "" && sel.Executor != "" && sel.Executor != p.Executor) {
			return sel, errors.New("预设与显式执行参数冲突")
		}
		if sel.Executor == "" {
			sel.Executor = p.Executor
		}
		sel.Model, sel.Reasoning = p.Model, p.Reasoning
	}
	if !a.Supports(sel) {
		return sel, fmt.Errorf("无兼容入口，检查 executor=%s、model=%s 和 reasoning=%s", sel.Executor, sel.Model, sel.Reasoning)
	}
	return sel, nil
}
