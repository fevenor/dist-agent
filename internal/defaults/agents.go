package defaults

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"dist-agent/internal/protocol"
	"gopkg.in/yaml.v3"
)

// AgentsDiagnostic 描述单条配置诊断（agents.yaml 或 workflows.yaml），按条目隔离错误。
type AgentsDiagnostic struct {
	Scope   string `json:"scope"` // file | model_routing | preset | role | mcp | workflow
	ID      string `json:"id,omitempty"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
	Fatal   bool   `json:"fatal,omitempty"`
}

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

// ACPMode 让主控快照和直接派单使用同一模式。DSH 由每次启动的权限补丁约束。
func ACPMode(harness, runtime string, readOnly bool) string {
	switch {
	case runtime == "dsh":
		return ""
	case readOnly:
		return "plan"
	case runtime == "agy":
		return "accept-edits"
	case strings.EqualFold(harness, "zcode-cli"):
		return "guarded"
	default:
		return ""
	}
}

// ---------- agents.yaml：模型家族路由 + 排班预设 + 按需 MCP + 岗位角色 ----------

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

// RoleConfig 描述岗位角色的通用类型、运行面、权限边界、偏好主机与装备包（不写死具体模型）。
// preferred_host 把执行主机归属到岗位层（在线且具备目标运行面能力时优先使用）；
// allowed_write_paths 是受限写入白名单：角色非只读时只能改动这些项目内相对路径 / glob（留空不限制）。
type RoleConfig struct {
	Label             string   `yaml:"label,omitempty" json:"label,omitempty"`
	Archetype         string   `yaml:"archetype,omitempty" json:"archetype,omitempty"`
	Surface           string   `yaml:"surface,omitempty" json:"surface,omitempty"`
	ReadOnly          bool     `yaml:"read_only,omitempty" json:"read_only,omitempty"`
	Isolation         string   `yaml:"isolation,omitempty" json:"isolation,omitempty"`
	TimeoutSec        int      `yaml:"timeout_sec,omitempty" json:"timeout_sec,omitempty"`
	Persona           string   `yaml:"persona,omitempty" json:"persona,omitempty"`
	Instructions      string   `yaml:"instructions,omitempty" json:"instructions,omitempty"`
	InjectSkills      []string `yaml:"inject_skills,omitempty" json:"inject_skills,omitempty"`
	EnableMCPs        []string `yaml:"enable_mcps,omitempty" json:"enable_mcps,omitempty"`
	BlockNative       []string `yaml:"block_native,omitempty" json:"block_native,omitempty"`
	PreferredHost     string   `yaml:"preferred_host,omitempty" json:"preferred_host,omitempty"`
	AllowedWritePaths []string `yaml:"allowed_write_paths,omitempty" json:"allowed_write_paths,omitempty"`
}

// AgentsConfig 描述 agents.yaml：模型家族首选载体配对、排班预设、按需挂载的 MCP 定义与岗位角色。
type AgentsConfig struct {
	ModelRouting map[string]ModelCarrier     `yaml:"model_routing,omitempty" json:"model_routing,omitempty"`
	Presets      map[string]LineupPreset     `yaml:"presets,omitempty" json:"presets,omitempty"`
	MCPs         map[string]protocol.MCPSpec `yaml:"mcps,omitempty" json:"mcps,omitempty"`
	Roles        map[string]RoleConfig       `yaml:"roles,omitempty" json:"roles,omitempty"`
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

// NormalizeArchetype 归一岗位类型名称（plan | interactive | execute | review | walkthrough）。
func NormalizeArchetype(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// NormalizeIsolation 归一隔离级别名称。
func NormalizeIsolation(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// DefaultAgentsConfig 返回开箱即用的内置默认配置（即使没有 agents.yaml 也可直接运行）。
func DefaultAgentsConfig() AgentsConfig {
	return AgentsConfig{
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
		MCPs: map[string]protocol.MCPSpec{},
		Roles: map[string]RoleConfig{
			"analyst": {
				Label:      "需求分析者",
				Archetype:  "plan",
				Surface:    "cli",
				ReadOnly:   true,
				Isolation:  "standard",
				TimeoutSec: 1200,
				Persona:    "analyst",
			},
			// designer 受限可写：允许撰写完整设计文档与提案（docs/**、openspec/**、tmp/**），禁止改动业务源码。
			"designer": {
				Label:             "方案设计者",
				Archetype:         "plan",
				Surface:           "cli",
				Isolation:         "standard",
				TimeoutSec:        1800,
				Persona:           "designer",
				AllowedWritePaths: []string{"docs/**", "openspec/**", "tmp/**"},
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
				Label:      "独立检查者",
				Archetype:  "review",
				Surface:    "cli",
				ReadOnly:   true,
				Isolation:  "independent_ro",
				TimeoutSec: 1800,
				Persona:    "reviewer",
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
				Label:      "争议仲裁复核者",
				Archetype:  "plan",
				Surface:    "cli",
				ReadOnly:   true,
				Isolation:  "independent_ro",
				TimeoutSec: 1800,
				Persona:    "dispute-reviewer",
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

// ValidateWorkflowTemplate 校验单个流程模板的名称、阶段数、阶段标识与提示词长度。
func ValidateWorkflowTemplate(name string, tpl WorkflowTemplate) error {
	if !ValidID(name) || len(tpl.Stages) == 0 || len(tpl.Stages) > 32 {
		return fmt.Errorf("流程模板 %q 名称或阶段数无效", name)
	}
	seen := map[string]bool{}
	for _, st := range tpl.Stages {
		if !ValidID(st.ID) || seen[st.ID] || len(st.Prompt) > 8192 || st.TimeoutSec < 0 {
			return fmt.Errorf("流程模板 %s 的阶段 %q 配置无效", name, st.ID)
		}
		seen[st.ID] = true
	}
	return nil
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

// ParseAgentsConfig 严格解析 agents.yaml 原文（不合并默认值、不做语义校验）。
func ParseAgentsConfig(raw []byte) (AgentsConfig, error) {
	var user AgentsConfig
	if _, err := ParseYAMLDocument(raw, "agents.yaml", &user); err != nil {
		return AgentsConfig{}, fmt.Errorf("%w（agents.yaml 仅支持 model_routing / presets / mcps / roles 四个顶层键）", err)
	}
	return user, nil
}

// ValidateAgentsConfig 校验 AgentsConfig 结构并与内置默认配置合并。
func ValidateAgentsConfig(user AgentsConfig) (AgentsConfig, error) {
	merged := DefaultAgentsConfig()
	for family, carrier := range user.ModelRouting {
		if !ValidID(family) {
			return AgentsConfig{}, fmt.Errorf("model_routing 非法家族名 %q", family)
		}
		validated, err := validateCarrier("model_routing."+family, carrier)
		if err != nil {
			return AgentsConfig{}, err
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

	for name, spec := range user.MCPs {
		if !ValidID(name) {
			return AgentsConfig{}, fmt.Errorf("mcps 非法名称 %q", name)
		}
		if spec.Name == "" {
			spec.Name = name
		}
		switch spec.Transport {
		case "stdio":
			if len(spec.Cmd) == 0 {
				return AgentsConfig{}, fmt.Errorf("mcps.%s (stdio) 缺少 cmd", name)
			}
		case "streamable-http", "sse":
			if strings.TrimSpace(spec.URL) == "" {
				return AgentsConfig{}, fmt.Errorf("mcps.%s (%s) 缺少 url", name, spec.Transport)
			}
		default:
			return AgentsConfig{}, fmt.Errorf("mcps.%s 不支持的传输方式 %q", name, spec.Transport)
		}
		merged.MCPs[name] = spec
	}

	for name, preset := range user.Presets {
		if !ValidID(name) {
			return AgentsConfig{}, fmt.Errorf("presets 非法名称 %q", name)
		}
		if preset.Default == nil && len(preset.Slots) == 0 {
			return AgentsConfig{}, fmt.Errorf("presets.%s 至少需配置 default 或 slots", name)
		}
		normalized := LineupPreset{
			Label: preset.Label,
			Slots: make(map[string]SlotTarget, len(preset.Slots)),
		}
		if preset.Default != nil {
			target, err := validateSlotTarget(name, "default", *preset.Default, merged.ModelRouting)
			if err != nil {
				return AgentsConfig{}, err
			}
			normalized.Default = &target
		}
		for rawSlot, target := range preset.Slots {
			slot := NormalizeArchetype(rawSlot)
			if !slices.Contains(validArchetypes, slot) {
				return AgentsConfig{}, fmt.Errorf("presets.%s 包含无效岗位类型槽位 %q", name, rawSlot)
			}
			validated, err := validateSlotTarget(name, rawSlot, target, merged.ModelRouting)
			if err != nil {
				return AgentsConfig{}, err
			}
			normalized.Slots[slot] = validated
		}
		merged.Presets[name] = normalized
	}

	for name, role := range user.Roles {
		if !ValidID(name) {
			return AgentsConfig{}, fmt.Errorf("roles 非法名称 %q", name)
		}
		if len(role.Label) > 64 {
			return AgentsConfig{}, fmt.Errorf("roles.%s label 过长（最多 64 字节）", name)
		}
		if len(role.Instructions) > 8192 {
			return AgentsConfig{}, fmt.Errorf("roles.%s instructions 过长（最多 8192 字节）", name)
		}
		if role.TimeoutSec < 0 {
			return AgentsConfig{}, fmt.Errorf("roles.%s timeout_sec 不可为负", name)
		}
		if !validNames(role.InjectSkills) || !validNames(role.EnableMCPs) || !validNames(role.BlockNative) {
			return AgentsConfig{}, fmt.Errorf("roles.%s 包含非法技能/MCP/屏蔽项标识", name)
		}
		if role.PreferredHost != "" && !ValidID(role.PreferredHost) {
			return AgentsConfig{}, fmt.Errorf("roles.%s preferred_host %q 非法", name, role.PreferredHost)
		}
		for _, pattern := range role.AllowedWritePaths {
			if e := ValidRelative(pattern); e != nil {
				return AgentsConfig{}, fmt.Errorf("roles.%s allowed_write_paths %q 非法（须为项目内相对路径或 glob）", name, pattern)
			}
		}
		role.Archetype = NormalizeArchetype(role.Archetype)
		role.Isolation = NormalizeIsolation(role.Isolation)

		if base, ok := merged.Roles[name]; ok {
			if role.Archetype == "" {
				role.Archetype = base.Archetype
				if !role.ReadOnly {
					role.ReadOnly = base.ReadOnly
				}
				if role.PreferredHost == "" {
					role.PreferredHost = base.PreferredHost
				}
				if role.AllowedWritePaths == nil {
					role.AllowedWritePaths = base.AllowedWritePaths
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
		// 只读角色的写入白名单没有意义：以只读为准，避免「只读却带写入范围」的自相矛盾配置。
		if role.ReadOnly {
			role.AllowedWritePaths = nil
		}

		// 自定义岗位约定优于配置：未写岗位类型按 execute 处理（排班预设按岗位类型选槽位），未写展示名用标识。
		if role.Archetype == "" {
			role.Archetype = "execute"
		}
		if role.Label == "" {
			role.Label = name
		}
		if !slices.Contains(validArchetypes, role.Archetype) {
			return AgentsConfig{}, fmt.Errorf("roles.%s archetype %q 无效（有效值：plan | interactive | execute | review | walkthrough）", name, role.Archetype)
		}
		if role.Surface == "" {
			role.Surface = "cli"
		}
		if role.Surface != "cli" && role.Surface != "desktop" {
			return AgentsConfig{}, fmt.Errorf("roles.%s surface %q 无效（仅支持 cli 或 desktop）", name, role.Surface)
		}
		if role.Isolation == "" {
			role.Isolation = "standard"
		}
		if !slices.Contains(validIsolations, role.Isolation) {
			return AgentsConfig{}, fmt.Errorf("roles.%s isolation %q 无效（有效值：standard | independent_ro | zero_spoiler）", name, role.Isolation)
		}
		if role.Isolation == "zero_spoiler" && (len(role.InjectSkills) > 0 || len(role.EnableMCPs) > 0) {
			return AgentsConfig{}, fmt.Errorf("roles.%s 为 zero_spoiler 零剧透角色，禁止注入内部技能或按需 MCP", name)
		}
		merged.Roles[name] = role
	}

	return merged, nil
}

// LoadAgentsConfig 读取 agents.yaml，并与内置默认配置合并；
// 若文件不存在或为空则返回内置默认配置（exists=false）。
func LoadAgentsConfig(home string) (AgentsConfig, bool, error) {
	path := filepath.Join(home, "agents.yaml")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultAgentsConfig(), false, nil
	}
	if err != nil {
		return AgentsConfig{}, false, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return DefaultAgentsConfig(), false, nil
	}
	user, err := ParseAgentsConfig(b)
	if err != nil {
		return AgentsConfig{}, true, err
	}
	merged, err := ValidateAgentsConfig(user)
	if err != nil {
		return AgentsConfig{}, true, err
	}
	return merged, true, nil
}
