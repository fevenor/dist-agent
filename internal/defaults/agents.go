package defaults

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"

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
	TimeoutSec         int      `yaml:"timeout_sec,omitempty" json:"timeout_sec,omitempty"`
	Skills             []string `yaml:"skills" json:"skills,omitempty"`
	MCP                []string `yaml:"mcp" json:"mcp,omitempty"`
	ProjectSkills      *bool    `yaml:"project_skills" json:"project_skills,omitempty"`
}

// AgentsDiagnostic 描述单条配置或语法诊断，按条目隔离错误。
type AgentsDiagnostic struct {
	Scope   string `json:"scope"` // file | harness | executor | model | preset | role
	ID      string `json:"id,omitempty"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
	Fatal   bool   `json:"fatal,omitempty"`
}

// AgentsReport 保留原始视图、有效子集、坏角色映射与修订摘要，避免坏条目拖累全局。
type AgentsReport struct {
	Exists        bool               `json:"exists"`
	Revision      string             `json:"revision"`
	EffectiveHash string             `json:"effective_hash"`
	SyntaxError   string             `json:"syntax_error,omitempty"`
	Agents        Agents             `json:"agents"`
	ValidAgents   Agents             `json:"valid_agents"`
	BrokenRoles   map[string]string  `json:"broken_roles,omitempty"`
	Diagnostics   []AgentsDiagnostic `json:"diagnostics,omitempty"`
}

var validRuntimes = []string{"codex", "dsh", "agy", "acp", "custom"}

// FileRevision 返回原始字节的 SHA-256 修订号（空文件返回空串 SHA-256）。
func FileRevision(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func checkDuplicateYAMLKeys(node *yaml.Node, path string) error {
	if node == nil {
		return nil
	}
	switch node.Kind {
	case yaml.DocumentNode:
		for _, child := range node.Content {
			if err := checkDuplicateYAMLKeys(child, path); err != nil {
				return err
			}
		}
	case yaml.MappingNode:
		seen := make(map[string]int, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			k := node.Content[i]
			v := node.Content[i+1]
			if k.Kind == yaml.ScalarNode {
				if line, exists := seen[k.Value]; exists {
					loc := k.Value
					if path != "" {
						loc = path + "." + k.Value
					}
					return fmt.Errorf("重复 YAML 键 %q（第 %d 行与第 %d 行）", loc, line, k.Line)
				}
				seen[k.Value] = k.Line
			}
			next := k.Value
			if path != "" {
				next = path + "." + k.Value
			}
			if err := checkDuplicateYAMLKeys(v, next); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for i, child := range node.Content {
			if err := checkDuplicateYAMLKeys(child, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

// ParseYAMLDocument 单次解析字节为 yaml.Node，校验单文档、无重复键并以 KnownFields 强类型解码。
func ParseYAMLDocument(data []byte, file string, target any) (*yaml.Node, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return &yaml.Node{Kind: yaml.DocumentNode}, nil
	}
	if len(data) > 1<<20 {
		return nil, fmt.Errorf("%s: 配置文件超出 1 MiB 限制", file)
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := d.Decode(&doc); err != nil && err != io.EOF {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if err := d.Decode(new(yaml.Node)); err != io.EOF {
		return nil, fmt.Errorf("%s 只允许一个 YAML 文档", file)
	}
	if err := checkDuplicateYAMLKeys(&doc, ""); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if target != nil && len(doc.Content) > 0 {
		// 对节点再编码后用 KnownFields 解码，避免二次解析不同字节且保留严格字段校验。
		var buf bytes.Buffer
		enc := yaml.NewEncoder(&buf)
		if err := enc.Encode(&doc); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		_ = enc.Close()
		td := yaml.NewDecoder(&buf)
		td.KnownFields(true)
		if err := td.Decode(target); err != nil && err != io.EOF {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
	}
	return &doc, nil
}

// 可选声明文件按需重读，未知字段、重复键或多文档 YAML 不应悄悄改变运行策略。
func ReadOptional(home, file string, target any) error {
	b, err := os.ReadFile(filepath.Join(home, file))
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(bytes.TrimSpace(b)) == 0) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = ParseYAMLDocument(b, file, target)
	return err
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

func isPlaceholderModelID(id string) bool {
	trimmed := strings.TrimSpace(id)
	return strings.HasPrefix(trimmed, "<") && strings.HasSuffix(trimmed, ">")
}

func sortedUnique(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// ComputeAgentsEffectiveHash 仅对实际执行字段计算摘要，包含 instructions、显式空列表与 timeout_sec，排除注释与 label。
func ComputeAgentsEffectiveHash(a Agents) string {
	type normRole struct {
		Selection     protocol.Selection `json:"selection"`
		Instructions  string             `json:"instructions,omitempty"`
		Prefer        []string           `json:"prefer,omitempty"`
		ReadOnly      bool               `json:"read_only,omitempty"`
		Isolation     string             `json:"isolation,omitempty"`
		TimeoutSec    int                `json:"timeout_sec,omitempty"`
		Skills        []string           `json:"skills"`
		MCP           []string           `json:"mcp"`
		ProjectSkills *bool              `json:"project_skills,omitempty"`
	}
	type normHarness struct {
		Runtime       string   `json:"runtime"`
		Agent         string   `json:"agent,omitempty"`
		Skills        []string `json:"skills"`
		MCP           []string `json:"mcp"`
		ProjectSkills bool     `json:"project_skills,omitempty"`
	}
	type normModel struct {
		ID        string   `json:"id"`
		Provider  string   `json:"provider,omitempty"`
		Agent     string   `json:"agent,omitempty"`
		Reasoning []string `json:"reasoning,omitempty"`
	}
	type normExecutor struct {
		Host    string               `json:"host"`
		Harness string               `json:"harness"`
		Agent   string               `json:"agent,omitempty"`
		Models  map[string]normModel `json:"models"`
		Limit   int                  `json:"concurrency,omitempty"`
	}
	nh := make(map[string]normHarness, len(a.Harnesses))
	for k, v := range a.Harnesses {
		nh[k] = normHarness{
			Runtime:       a.Harness(k).Runtime,
			Agent:         a.Harness(k).Agent,
			Skills:        sortedUnique(v.Skills),
			MCP:           sortedUnique(v.MCP),
			ProjectSkills: v.ProjectSkills,
		}
	}
	nx := make(map[string]normExecutor, len(a.Executors))
	for k, v := range a.Executors {
		nm := make(map[string]normModel, len(v.Models))
		for mk, mv := range v.Models {
			nm[mk] = normModel{
				ID:        mv.ID,
				Provider:  mv.Provider,
				Agent:     mv.Agent,
				Reasoning: sortedUnique(mv.Reasoning),
			}
		}
		nx[k] = normExecutor{
			Host:    v.Host,
			Harness: v.Harness,
			Agent:   v.Agent,
			Models:  nm,
			Limit:   v.Limit,
		}
	}
	nr := make(map[string]normRole, len(a.Roles))
	for k, v := range a.Roles {
		nr[k] = normRole{
			Selection:     v.Selection,
			Instructions:  v.Instructions,
			Prefer:        slices.Clone(v.Prefer), // 保留 prefer 顺序。
			ReadOnly:      v.ReadOnly,
			Isolation:     v.Isolation,
			TimeoutSec:    v.TimeoutSec,
			Skills:        sortedUnique(v.Skills),
			MCP:           sortedUnique(v.MCP),
			ProjectSkills: v.ProjectSkills,
		}
	}
	canon := map[string]any{
		"harnesses": nh,
		"executors": nx,
		"presets":   a.Presets,
		"roles":     nr,
	}
	b, _ := json.Marshal(canon)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ValidateAgentsReport 对已解析的 Agents 执行条目级语义校验，隔离坏条目而不影响独立条目。
func ValidateAgentsReport(a Agents) AgentsReport {
	report := AgentsReport{
		Agents: a,
		ValidAgents: Agents{
			Harnesses: map[string]Harness{},
			Executors: map[string]Executor{},
			Presets:   map[string]protocol.Selection{},
			Roles:     map[string]Role{},
		},
		BrokenRoles: map[string]string{},
	}
	badHarnesses := map[string]string{}
	badExecutors := map[string]string{}
	badPresets := map[string]string{}

	addDiag := func(scope, id, field, msg string) {
		report.Diagnostics = append(report.Diagnostics, AgentsDiagnostic{
			Scope: scope, ID: id, Field: field, Message: msg,
		})
	}

	for name, raw := range a.Harnesses {
		h := a.Harness(name)
		if !ValidID(name) || !slices.Contains(validRuntimes, h.Runtime) || !validNames(h.Skills) || !validNames(h.MCP) || (h.Agent != "" && !ValidID(h.Agent)) {
			msg := fmt.Sprintf("非法 harness 配置 %q", name)
			badHarnesses[name] = msg
			addDiag("harness", name, "", msg)
			continue
		}
		report.ValidAgents.Harnesses[name] = raw
	}

	for name, x := range a.Executors {
		if reason, bad := badHarnesses[x.Harness]; bad {
			msg := fmt.Sprintf("executor %q 依赖的 harness %q 无效: %s", name, x.Harness, reason)
			badExecutors[name] = msg
			addDiag("executor", name, "harness", msg)
			continue
		}
		h := a.Harness(x.Harness)
		if !ValidID(name) || !ValidID(x.Host) || !ValidID(x.Harness) || x.Limit < 0 || len(x.Models) == 0 || !slices.Contains(validRuntimes, h.Runtime) {
			msg := fmt.Sprintf("非法 executor 配置 %q", name)
			badExecutors[name] = msg
			addDiag("executor", name, "", msg)
			continue
		}
		validModels := map[string]Model{}
		modelErr := ""
		for alias, m := range x.Models {
			entry := m.Agent
			if entry == "" {
				entry = x.Agent
			}
			if entry == "" {
				entry = h.Agent
			}
			if h.Runtime == "acp" && entry == "" {
				msg := fmt.Sprintf("ACP 模型 %s/%s 须绑定本机模板 agent", name, alias)
				modelErr = msg
				addDiag("model", name+"/"+alias, "agent", msg)
				continue
			}
			if !ValidID(alias) || (entry != "" && !ValidID(entry)) || entry == "" || m.ID == "" || len(m.ID) > 192 || strings.ContainsAny(m.ID, "\n\r\t{}\x00") || strings.HasPrefix(m.ID, "-") || isPlaceholderModelID(m.ID) || !validNames(m.Reasoning) || (m.Provider != "" && !ValidID(m.Provider)) {
				msg := fmt.Sprintf("非法模型绑定 %s/%s", name, alias)
				modelErr = msg
				addDiag("model", name+"/"+alias, "", msg)
				continue
			}
			if h.Runtime == "dsh" && m.Provider == "" && m.Agent == "" {
				msg := fmt.Sprintf("DSH 模型 %s/%s 须配置 provider 或绑定固定 agent", name, alias)
				modelErr = msg
				addDiag("model", name+"/"+alias, "provider", msg)
				continue
			}
			if (h.Runtime == "custom" || h.Runtime == "dsh" && m.Provider == "") && len(m.Reasoning) > 1 {
				msg := fmt.Sprintf("固定入口 %s/%s 只能声明一种推理档位", name, alias)
				modelErr = msg
				addDiag("model", name+"/"+alias, "reasoning", msg)
				continue
			}
			validModels[alias] = m
		}
		if modelErr != "" && len(validModels) == 0 {
			badExecutors[name] = modelErr
			continue
		}
		if modelErr != "" {
			// 保留有效模型但标记该入口存在部分损坏模型，供严格 LoadAgents 与 UI 诊断使用。
			copied := x
			copied.Models = validModels
			report.ValidAgents.Executors[name] = copied
			continue
		}
		report.ValidAgents.Executors[name] = x
	}

	for name, p := range a.Presets {
		if !ValidID(name) || p.Preset != "" {
			msg := fmt.Sprintf("执行预设 %q 无效", name)
			badPresets[name] = msg
			addDiag("preset", name, "", msg)
			continue
		}
		if p.Executor != "" {
			if reason, bad := badExecutors[p.Executor]; bad {
				msg := fmt.Sprintf("执行预设 %q 依赖的入口 %q 无效: %s", name, p.Executor, reason)
				badPresets[name] = msg
				addDiag("preset", name, "executor", msg)
				continue
			}
		}
		if !report.ValidAgents.Supports(p) {
			msg := fmt.Sprintf("执行预设 %q 无兼容入口", name)
			badPresets[name] = msg
			addDiag("preset", name, "", msg)
			continue
		}
		report.ValidAgents.Presets[name] = p
	}

	for name, r := range a.Roles {
		if len(r.Label) > 64 {
			msg := fmt.Sprintf("角色 %q 的显示名称过长（最多 64 字节）", name)
			report.BrokenRoles[name] = msg
			addDiag("role", name, "label", msg)
			continue
		}
		if !ValidID(name) || !validNames(r.Skills) || !validNames(r.MCP) || len(r.Instructions) > 8192 || (r.Isolation != "" && r.Isolation != "clean") || r.TimeoutSec < 0 {
			msg := fmt.Sprintf("非法角色配置 %q", name)
			report.BrokenRoles[name] = msg
			addDiag("role", name, "", msg)
			continue
		}
		if r.Isolation == "clean" && (len(r.Skills)+len(r.MCP) > 0 || r.ProjectSkills != nil && *r.ProjectSkills) {
			msg := fmt.Sprintf("独立角色 %q 禁止加载开发资源", name)
			report.BrokenRoles[name] = msg
			addDiag("role", name, "isolation", msg)
			continue
		}
		if r.Preset != "" {
			if reason, bad := badPresets[r.Preset]; bad {
				msg := fmt.Sprintf("角色 %q: %s", name, reason)
				report.BrokenRoles[name] = msg
				addDiag("role", name, "preset", msg)
				continue
			}
		}
		badPrefer := ""
		for _, id := range r.Prefer {
			if reason, bad := badExecutors[id]; bad {
				badPrefer = fmt.Sprintf("角色 %q 偏好的入口 %s 无效: %s", name, id, reason)
				break
			}
			if _, ok := report.ValidAgents.Executors[id]; !ok {
				badPrefer = fmt.Sprintf("角色 %q 引用了未知入口 %s", name, id)
				break
			}
		}
		if badPrefer != "" {
			report.BrokenRoles[name] = badPrefer
			addDiag("role", name, "prefer", badPrefer)
			continue
		}
		if _, err := report.ValidAgents.Choose(r.Selection); err != nil {
			msg := fmt.Sprintf("角色 %q: %v", name, err)
			report.BrokenRoles[name] = msg
			addDiag("role", name, "selection", msg)
			continue
		}
		report.ValidAgents.Roles[name] = r
	}

	sort.Slice(report.Diagnostics, func(i, j int) bool {
		a, b := report.Diagnostics[i], report.Diagnostics[j]
		if a.Scope != b.Scope {
			return a.Scope < b.Scope
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Message < b.Message
	})
	report.EffectiveHash = ComputeAgentsEffectiveHash(a)
	return report
}

// LoadAgentsReport 读取并按条目隔离验证 agents.yaml；语法错误返回 SyntaxError，真实 I/O 错误返回 err。
func LoadAgentsReport(home string) (AgentsReport, error) {
	path := filepath.Join(home, "agents.yaml")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		r := ValidateAgentsReport(Agents{})
		r.Revision = FileRevision(nil)
		return r, nil
	}
	if err != nil {
		return AgentsReport{}, err
	}
	rev := FileRevision(b)
	if len(bytes.TrimSpace(b)) == 0 {
		r := ValidateAgentsReport(Agents{})
		r.Exists = true
		r.Revision = rev
		return r, nil
	}
	var a Agents
	if _, err = ParseYAMLDocument(b, "agents.yaml", &a); err != nil {
		return AgentsReport{
			Exists:      true,
			Revision:    rev,
			SyntaxError: err.Error(),
			Diagnostics: []AgentsDiagnostic{{Scope: "file", Message: err.Error(), Fatal: true}},
		}, nil
	}
	report := ValidateAgentsReport(a)
	report.Exists = true
	report.Revision = rev
	return report, nil
}

func LoadAgents(home string) (Agents, error) {
	report, err := LoadAgentsReport(home)
	if err != nil {
		return Agents{}, err
	}
	if report.SyntaxError != "" {
		return Agents{}, errors.New(report.SyntaxError)
	}
	if len(report.Diagnostics) > 0 {
		return report.Agents, errors.New(report.Diagnostics[0].Message)
	}
	return report.Agents, nil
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

// ACPMode 让主控快照和直接派单使用同一模式。DSH 由每次启动的权限补丁约束。
func ACPMode(agentName, runtime string, readOnly bool) string {
	switch {
	case runtime == "dsh":
		return ""
	case readOnly:
		return "plan"
	case runtime == "agy":
		return "accept-edits"
	case strings.EqualFold(agentName, "z-cli") || strings.EqualFold(agentName, "zcode-cli"):
		return "guarded"
	default:
		return ""
	}
}

// ---------- 新版正交简洁 agents.yaml（ModelRouting + LineupPreset + HeavyMCP + RoleV2） ----------

// ModelCarrier 描述模型家族在 CLI 与桌面两个运行面下的默认工具载体（只按模型族配置，不按具体模型细分；
// 个别岗位需要换工具时，在该岗位的排班槽位里用 SlotTarget.Harness 覆盖）。
type ModelCarrier struct {
	CLI     string `yaml:"cli,omitempty" json:"cli,omitempty"`
	Desktop string `yaml:"desktop,omitempty" json:"desktop,omitempty"`
}

// CanonicalModelKey 归一模型 ID 供跨工具比对：URL 解码、去掉「账号/套餐/」前缀并转小写。
// 同一模型在不同工具下的 ID 可能不同（如 zcode-cli 的 account%3A…/GLM-5.4 与 dsh 的 glm-5.4）。
func CanonicalModelKey(id string) string {
	s := strings.TrimSpace(id)
	if unescaped, err := url.PathUnescape(s); err == nil {
		s = unescaped
	}
	if i := strings.LastIndex(s, "/"); i >= 0 && i < len(s)-1 {
		s = s[i+1:]
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// NormalizeModelLabel 归一模型展示名：去掉「套餐: 」前缀，忽略大小写、空白与连接符；
// 仅用于 ID 对不上时的兜底比对（如 DeepSeek V4.1 Flash 与 DeepSeek-V4.1-Flash）。
func NormalizeModelLabel(label string) string {
	s := strings.TrimSpace(label)
	if i := strings.LastIndex(s, ": "); i >= 0 {
		s = s[i+2:]
	}
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// SlotTarget 描述排班预设中单个岗位槽位的选模与思考档位目标。
type SlotTarget struct {
	ModelFamily string `yaml:"model_family,omitempty" json:"model_family,omitempty"`
	Model       string `yaml:"model,omitempty" json:"model,omitempty"`
	Reasoning   string `yaml:"reasoning,omitempty" json:"reasoning,omitempty"`
	Harness     string `yaml:"harness,omitempty" json:"harness,omitempty"`
}

// LineupPreset 描述一套模型排班预设（支持通用兜底 default 与按岗位类型 slots 覆盖）。
type LineupPreset struct {
	Label   string                `yaml:"label,omitempty" json:"label,omitempty"`
	Default *SlotTarget           `yaml:"default,omitempty" json:"default,omitempty"`
	Slots   map[string]SlotTarget `yaml:"slots,omitempty" json:"slots,omitempty"`
}

// RoleV2 描述岗位角色的通用类型、运行面、权限边界与装备包（不写死具体模型或主机）。
type RoleV2 struct {
	Label           string   `yaml:"label,omitempty" json:"label,omitempty"`
	Archetype       string   `yaml:"archetype,omitempty" json:"archetype,omitempty"`
	Surface         string   `yaml:"surface,omitempty" json:"surface,omitempty"`
	ReadOnly        bool     `yaml:"read_only,omitempty" json:"read_only,omitempty"`
	Isolation       string   `yaml:"isolation,omitempty" json:"isolation,omitempty"`
	TimeoutSec      int      `yaml:"timeout_sec,omitempty" json:"timeout_sec,omitempty"`
	Persona         string   `yaml:"persona,omitempty" json:"persona,omitempty"`
	Instructions    string   `yaml:"instructions,omitempty" json:"instructions,omitempty"`
	InjectSkills    []string `yaml:"inject_skills,omitempty" json:"inject_skills,omitempty"`
	EnableHeavyMCPs []string `yaml:"enable_heavy_mcps,omitempty" json:"enable_heavy_mcps,omitempty"`
	BlockNative     []string `yaml:"block_native,omitempty" json:"block_native,omitempty"`
}

// AgentsV2 描述新版正交简洁版 agents.yaml。
type AgentsV2 struct {
	ModelRouting map[string]ModelCarrier          `yaml:"model_routing,omitempty" json:"model_routing,omitempty"`
	Presets      map[string]LineupPreset          `yaml:"presets,omitempty" json:"presets,omitempty"`
	HeavyMCPs    map[string]protocol.HeavyMCPSpec `yaml:"heavy_mcps,omitempty" json:"heavy_mcps,omitempty"`
	Roles        map[string]RoleV2                `yaml:"roles,omitempty" json:"roles,omitempty"`
}

// WorkflowStageTemplate 描述流程模板中的单个阶段定义（不绑定具体模型或主机）。
type WorkflowStageTemplate struct {
	ID            string `yaml:"id" json:"id"`
	Label         string `yaml:"label,omitempty" json:"label,omitempty"`
	Role          string `yaml:"role,omitempty" json:"role,omitempty"`
	HumanGate     string `yaml:"human_gate,omitempty" json:"human_gate,omitempty"`
	OptionalWhen  string `yaml:"optional_when,omitempty" json:"optional_when,omitempty"`
	ParallelGroup string `yaml:"parallel_group,omitempty" json:"parallel_group,omitempty"`
	FreezeTree    bool   `yaml:"freeze_tree,omitempty" json:"freeze_tree,omitempty"`
	SmokeCheck    bool   `yaml:"smoke_check,omitempty" json:"smoke_check,omitempty"`
	TimeoutSec    int    `yaml:"timeout_sec,omitempty" json:"timeout_sec,omitempty"`
	Prompt        string `yaml:"prompt,omitempty" json:"prompt,omitempty"`
}

// WorkflowTemplate 描述通用流程模板（如 l1-quick / l2-standard / l3-full）。
type WorkflowTemplate struct {
	Label        string                  `yaml:"label,omitempty" json:"label,omitempty"`
	MaxFixRounds int                     `yaml:"max_fix_rounds,omitempty" json:"max_fix_rounds,omitempty"`
	Stages       []WorkflowStageTemplate `yaml:"stages" json:"stages"`
}

var validArchetypes = []string{"plan", "interactive", "execute", "review", "walkthrough"}
var validIsolations = []string{"standard", "independent_ro", "zero_spoiler"}

// NormalizeArchetype 将历史或别名岗位类型归一化为标准 5 类岗位类型（plan | interactive | execute | review | walkthrough）。
func NormalizeArchetype(s string) string {
	norm := strings.ToLower(strings.TrimSpace(s))
	switch norm {
	case "design":
		return "plan"
	case "ui_interactive":
		return "interactive"
	case "implement":
		return "execute"
	default:
		return norm
	}
}

// NormalizeIsolation 将旧隔离等级名称（如 clean）归一化为标准隔离级别。
func NormalizeIsolation(s string) string {
	norm := strings.ToLower(strings.TrimSpace(s))
	if norm == "clean" {
		return "zero_spoiler"
	}
	return norm
}

// DefaultAgentsV2 返回开箱即用的内置默认配置（即使没有 agents.yaml 也可直接运行）。
func DefaultAgentsV2() AgentsV2 {
	return AgentsV2{
		ModelRouting: map[string]ModelCarrier{
			"gpt":      {CLI: "codex-cli", Desktop: "chatgpt-desktop"},
			"gemini":   {CLI: "agy-cli", Desktop: "antigravity-app"},
			"glm":      {CLI: "zcode-cli", Desktop: "zcode-desktop"},
			"deepseek": {CLI: "codebuddy"},
		},
		// 每个槽位写明族内具体 model：同一模型族内顶配档与快速档差别很大，只写家族无法确定实际用哪个型号。
		Presets: map[string]LineupPreset{
			"balanced-mix": {
				Label: "日常混编（Gemini 出方案 + GLM 动手做 + DeepSeek 审查）",
				Slots: map[string]SlotTarget{
					"plan":        {ModelFamily: "gemini", Model: "gemini-helium", Reasoning: "high"},
					"interactive": {ModelFamily: "gemini", Model: "gemini-helium", Reasoning: "high"},
					"execute":     {ModelFamily: "glm", Model: "glm-5.4", Reasoning: "high"},
					"review":      {ModelFamily: "deepseek", Model: "deepseek-v4.1-flash", Reasoning: "max"},
					"walkthrough": {ModelFamily: "gpt", Model: "gpt-6.3-astra", Reasoning: "medium"},
				},
			},
			"gpt-prime": {
				Label:   "GPT 满血期（全岗位主力）",
				Default: &SlotTarget{ModelFamily: "gpt", Model: "gpt-6.3-astra", Reasoning: "xhigh"},
			},
			"gemini-all": {
				Label:   "全 Gemini（额度充裕）",
				Default: &SlotTarget{ModelFamily: "gemini", Model: "gemini-helium", Reasoning: "high"},
			},
		},
		HeavyMCPs: map[string]protocol.HeavyMCPSpec{},
		Roles: map[string]RoleV2{
			"analyst": {
				Label:        "需求分析者",
				Archetype:    "plan",
				Surface:      "cli",
				ReadOnly:     true,
				Isolation:    "standard",
				TimeoutSec:   1200,
				Persona:      "analyst",
				InjectSkills: []string{"clear-expression"},
			},
			"designer": {
				Label:        "方案设计者",
				Archetype:    "plan",
				Surface:      "cli",
				ReadOnly:     true,
				Isolation:    "standard",
				TimeoutSec:   1800,
				Persona:      "designer",
				InjectSkills: []string{"clear-expression"},
			},
			"ui_designer": {
				Label:      "界面与交互者",
				Archetype:  "interactive",
				Surface:    "desktop",
				ReadOnly:   false,
				Isolation:  "standard",
				TimeoutSec: 2400,
				Persona:    "ui-designer",
			},
			"implementer": {
				Label:      "执行者",
				Archetype:  "execute",
				Surface:    "cli",
				ReadOnly:   false,
				Isolation:  "standard",
				TimeoutSec: 3600,
				Persona:    "implementer",
			},
			"reviewer": {
				Label:        "独立检查者",
				Archetype:    "review",
				Surface:      "cli",
				ReadOnly:     true,
				Isolation:    "independent_ro",
				TimeoutSec:   1800,
				Persona:      "reviewer",
				InjectSkills: []string{"clear-expression"},
			},
			"walkthrough_verifier": {
				Label:       "独立试用 / 读者盲测者",
				Archetype:   "walkthrough",
				Surface:     "desktop",
				ReadOnly:    true,
				Isolation:   "zero_spoiler",
				BlockNative: []string{"repo-context", "memory"},
				TimeoutSec:  1800,
				Persona:     "walkthrough",
			},
			"dispute_reviewer": {
				Label:        "争议仲裁复核者",
				Archetype:    "plan",
				Surface:      "cli",
				ReadOnly:     true,
				Isolation:    "independent_ro",
				TimeoutSec:   1800,
				Persona:      "dispute-reviewer",
				InjectSkills: []string{"clear-expression"},
			},
		},
	}
}

// DefaultWorkflowTemplates 返回内置通用 L1 / L2 / L3 流程模板（不绑死模型和主机）。
func DefaultWorkflowTemplates() map[string]WorkflowTemplate {
	return map[string]WorkflowTemplate{
		"l1-quick": {
			Label:        "L1 轻量直通",
			MaxFixRounds: 1,
			Stages: []WorkflowStageTemplate{
				{ID: "execute", Label: "执行与局部核对", Role: "implementer"},
			},
		},
		"l2-standard": {
			Label:        "L2 标准协作",
			MaxFixRounds: 2,
			Stages: []WorkflowStageTemplate{
				{ID: "analyze", Label: "拆解要求", Role: "analyst"},
				{ID: "design", Label: "出方案", Role: "designer"},
				{ID: "execute", Label: "动手执行与自查", Role: "implementer", FreezeTree: true, SmokeCheck: true},
				{ID: "review", Label: "独立检查", Role: "reviewer"},
				{ID: "accept", Label: "最终验收", HumanGate: "accept"},
			},
		},
		"l3-full": {
			Label:        "L3 深度复杂协作",
			MaxFixRounds: 2,
			Stages: []WorkflowStageTemplate{
				{ID: "analyze", Label: "需求与边界", Role: "analyst"},
				{ID: "outline", Label: "概要方向", Role: "designer", HumanGate: "direction"},
				{ID: "ui_design", Label: "界面或版式原型", Role: "ui_designer", OptionalWhen: "ui_changed", HumanGate: "ui_confirm"},
				{ID: "detail_design", Label: "详细方案", Role: "designer", HumanGate: "freeze_approve"},
				{ID: "execute", Label: "核心样板与分段执行", Role: "implementer", FreezeTree: true, SmokeCheck: true},
				{ID: "review", Label: "独立检查", Role: "reviewer", ParallelGroup: "verify"},
				{ID: "walkthrough", Label: "独立试用 / 读者盲测", Role: "walkthrough_verifier", ParallelGroup: "verify"},
				{ID: "accept", Label: "最终验收", HumanGate: "accept"},
			},
		},
	}
}

func hasLegacyTopLevelKeys(doc *yaml.Node) bool {
	if doc == nil || len(doc.Content) == 0 {
		return false
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Kind == yaml.ScalarNode {
			switch root.Content[i].Value {
			case "harnesses", "executors":
				return true
			}
		}
	}
	return false
}

// validateCarrier 校验并归一单个载体：CLI 名归一、桌面名合法，且至少配置其一。
func validateCarrier(label string, carrier ModelCarrier) (ModelCarrier, error) {
	if carrier.CLI != "" {
		carrier.CLI = CanonicalHarnessName(carrier.CLI)
		if !ValidID(carrier.CLI) {
			return carrier, fmt.Errorf("%s.cli %q 非法", label, carrier.CLI)
		}
	}
	if carrier.Desktop != "" && !ValidID(carrier.Desktop) {
		return carrier, fmt.Errorf("%s.desktop %q 非法", label, carrier.Desktop)
	}
	if carrier.CLI == "" && carrier.Desktop == "" {
		return carrier, fmt.Errorf("%s 至少需配置 cli 或 desktop 之一", label)
	}
	return carrier, nil
}

func validateSlotTarget(presetName, slotLabel string, t SlotTarget, routing map[string]ModelCarrier) (SlotTarget, error) {
	if t.Harness != "" {
		t.Harness = CanonicalHarnessName(t.Harness)
		if !ValidID(t.Harness) {
			return t, fmt.Errorf("预设 %q 的槽位 %s harness %q 非法", presetName, slotLabel, t.Harness)
		}
	}
	if t.ModelFamily != "" {
		if !ValidID(t.ModelFamily) {
			return t, fmt.Errorf("预设 %q 的槽位 %s model_family %q 非法", presetName, slotLabel, t.ModelFamily)
		}
		if t.Harness == "" {
			if _, ok := routing[t.ModelFamily]; !ok {
				return t, fmt.Errorf("预设 %q 的槽位 %s 引用了未定义的 model_family %q", presetName, slotLabel, t.ModelFamily)
			}
		}
	}
	if t.Model != "" && (len(t.Model) > 192 || strings.ContainsAny(t.Model, "\n\r\t{}\x00") || isPlaceholderModelID(t.Model)) {
		return t, fmt.Errorf("预设 %q 的槽位 %s model %q 非法", presetName, slotLabel, t.Model)
	}
	if t.Reasoning != "" && !ValidID(t.Reasoning) {
		return t, fmt.Errorf("预设 %q 的槽位 %s reasoning %q 非法", presetName, slotLabel, t.Reasoning)
	}
	if t.ModelFamily == "" && t.Model == "" && t.Harness == "" {
		return t, fmt.Errorf("预设 %q 的槽位 %s 至少需指定 model_family、model 或 harness 之一", presetName, slotLabel)
	}
	return t, nil
}

// HasLegacyAgentsKeys 判断 YAML 文档是否包含旧版 harnesses / executors 顶层键。
func HasLegacyAgentsKeys(doc *yaml.Node) bool {
	return hasLegacyTopLevelKeys(doc)
}

// ValidateAgentsV2 校验新版正交简洁版 AgentsV2 结构并与内置默认配置合并。
func ValidateAgentsV2(user AgentsV2) (AgentsV2, error) {
	merged := DefaultAgentsV2()
	for family, carrier := range user.ModelRouting {
		if !ValidID(family) {
			return AgentsV2{}, fmt.Errorf("model_routing 非法家族名 %q", family)
		}
		validated, err := validateCarrier("model_routing."+family, carrier)
		if err != nil {
			return AgentsV2{}, err
		}
		if existing, ok := merged.ModelRouting[family]; ok {
			if validated.CLI != "" {
				existing.CLI = validated.CLI
			}
			if validated.Desktop != "" {
				existing.Desktop = validated.Desktop
			}
			merged.ModelRouting[family] = existing
		} else {
			merged.ModelRouting[family] = validated
		}
	}

	for name, spec := range user.HeavyMCPs {
		if !ValidID(name) {
			return AgentsV2{}, fmt.Errorf("heavy_mcps 非法名称 %q", name)
		}
		if spec.Name == "" {
			spec.Name = name
		}
		switch spec.Transport {
		case "stdio":
			if len(spec.Cmd) == 0 {
				return AgentsV2{}, fmt.Errorf("heavy_mcps.%s (stdio) 缺少 cmd", name)
			}
		case "streamable-http", "sse":
			if strings.TrimSpace(spec.URL) == "" {
				return AgentsV2{}, fmt.Errorf("heavy_mcps.%s (%s) 缺少 url", name, spec.Transport)
			}
		default:
			return AgentsV2{}, fmt.Errorf("heavy_mcps.%s 不支持的传输方式 %q", name, spec.Transport)
		}
		merged.HeavyMCPs[name] = spec
	}

	for name, preset := range user.Presets {
		if !ValidID(name) {
			return AgentsV2{}, fmt.Errorf("presets 非法名称 %q", name)
		}
		if preset.Default == nil && len(preset.Slots) == 0 {
			return AgentsV2{}, fmt.Errorf("presets.%s 至少需配置 default 或 slots", name)
		}
		normalized := LineupPreset{
			Label: preset.Label,
			Slots: make(map[string]SlotTarget, len(preset.Slots)),
		}
		if preset.Default != nil {
			target, err := validateSlotTarget(name, "default", *preset.Default, merged.ModelRouting)
			if err != nil {
				return AgentsV2{}, err
			}
			normalized.Default = &target
		}
		for rawSlot, target := range preset.Slots {
			slot := NormalizeArchetype(rawSlot)
			if !slices.Contains(validArchetypes, slot) {
				return AgentsV2{}, fmt.Errorf("presets.%s 包含无效岗位类型槽位 %q", name, rawSlot)
			}
			validated, err := validateSlotTarget(name, rawSlot, target, merged.ModelRouting)
			if err != nil {
				return AgentsV2{}, err
			}
			normalized.Slots[slot] = validated
		}
		merged.Presets[name] = normalized
	}

	for name, role := range user.Roles {
		if !ValidID(name) {
			return AgentsV2{}, fmt.Errorf("roles 非法名称 %q", name)
		}
		if len(role.Label) > 64 {
			return AgentsV2{}, fmt.Errorf("roles.%s label 过长（最多 64 字节）", name)
		}
		if len(role.Instructions) > 8192 {
			return AgentsV2{}, fmt.Errorf("roles.%s instructions 过长（最多 8192 字节）", name)
		}
		if role.TimeoutSec < 0 {
			return AgentsV2{}, fmt.Errorf("roles.%s timeout_sec 不可为负", name)
		}
		if !validNames(role.InjectSkills) || !validNames(role.EnableHeavyMCPs) || !validNames(role.BlockNative) {
			return AgentsV2{}, fmt.Errorf("roles.%s 包含非法技能/MCP/屏蔽项标识", name)
		}
		role.Archetype = NormalizeArchetype(role.Archetype)
		role.Isolation = NormalizeIsolation(role.Isolation)

		if base, ok := merged.Roles[name]; ok {
			if role.Archetype == "" {
				role.Archetype = base.Archetype
				if !role.ReadOnly {
					role.ReadOnly = base.ReadOnly
				}
			}
			if role.Label == "" {
				role.Label = base.Label
			}
			if role.Surface == "" {
				role.Surface = base.Surface
			}
			if role.Isolation == "" {
				role.Isolation = base.Isolation
			}
			if role.Persona == "" {
				role.Persona = base.Persona
			}
			if role.TimeoutSec == 0 {
				role.TimeoutSec = base.TimeoutSec
			}
		}

		if !slices.Contains(validArchetypes, role.Archetype) {
			return AgentsV2{}, fmt.Errorf("roles.%s archetype %q 无效（有效值：plan | interactive | execute | review | walkthrough）", name, role.Archetype)
		}
		if role.Surface == "" {
			role.Surface = "cli"
		}
		if role.Surface != "cli" && role.Surface != "desktop" {
			return AgentsV2{}, fmt.Errorf("roles.%s surface %q 无效（仅支持 cli 或 desktop）", name, role.Surface)
		}
		if role.Isolation == "" {
			role.Isolation = "standard"
		}
		if !slices.Contains(validIsolations, role.Isolation) {
			return AgentsV2{}, fmt.Errorf("roles.%s isolation %q 无效（有效值：standard | independent_ro | zero_spoiler）", name, role.Isolation)
		}
		if role.Isolation == "zero_spoiler" && (len(role.InjectSkills) > 0 || len(role.EnableHeavyMCPs) > 0) {
			return AgentsV2{}, fmt.Errorf("roles.%s 为 zero_spoiler 零剧透角色，禁止注入内部技能或重型 MCP", name)
		}
		merged.Roles[name] = role
	}

	return merged, nil
}

// LoadAgentsV2 读取新版正交简洁版 agents.yaml，并与内置默认配置合并；
// 若文件不存在或为空则返回内置默认配置（exists=false）。
func LoadAgentsV2(home string) (AgentsV2, bool, error) {
	path := filepath.Join(home, "agents.yaml")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultAgentsV2(), false, nil
	}
	if err != nil {
		return AgentsV2{}, false, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return DefaultAgentsV2(), false, nil
	}

	doc, err := ParseYAMLDocument(b, "agents.yaml", nil)
	if err != nil {
		return AgentsV2{}, true, err
	}
	if hasLegacyTopLevelKeys(doc) {
		return AgentsV2{}, true, errors.New("agents.yaml 使用了旧版 harnesses/executors 结构，请迁移为新版 model_routing / presets / heavy_mcps / roles（或删除旧文件以使用内置默认配置）")
	}

	var user AgentsV2
	if _, err := ParseYAMLDocument(b, "agents.yaml", &user); err != nil {
		return AgentsV2{}, true, err
	}
	merged, err := ValidateAgentsV2(user)
	if err != nil {
		return AgentsV2{}, true, err
	}
	return merged, true, nil
}
