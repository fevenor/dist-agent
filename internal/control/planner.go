package control

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
)

// VerbalOverrides 描述从对话口头要求提取的选模/档位覆盖规则（优先级低于单步微调，高于预设）。
type VerbalOverrides struct {
	All         *defaults.SlotTarget           `json:"all,omitempty"`
	ByArchetype map[string]defaults.SlotTarget `json:"by_archetype,omitempty"`
	ByStage     map[string]defaults.SlotTarget `json:"by_stage,omitempty"`
}

// WorkflowPlanRequest 是 POST /local/workflow/plan 的入参。
type WorkflowPlanRequest struct {
	WorkflowID        string                         `json:"workflow_id,omitempty"`
	ProjectID         string                         `json:"project_id"`
	HostID            string                         `json:"host_id,omitempty"`
	Template          string                         `json:"template"`
	Title             string                         `json:"title"`
	Prompt            string                         `json:"prompt"`
	Reason            string                         `json:"reason,omitempty"`
	BaselineCommit    string                         `json:"baseline_commit,omitempty"`
	AllowedWritePaths []string                       `json:"allowed_write_paths,omitempty"`
	VCSAndScope       *protocol.VCSAndScope          `json:"vcs_and_scope,omitempty"`
	VerbalOverrides   *VerbalOverrides               `json:"verbal_overrides,omitempty"`
	NodeOverrides     map[string]defaults.SlotTarget `json:"node_overrides,omitempty"`
	EscalateFrom      string                         `json:"escalate_from,omitempty"`
	SessionID         string                         `json:"session_id,omitempty"`
	References        []string                       `json:"references,omitempty"`
	OptionalFlags     map[string]bool                `json:"optional_flags,omitempty"`
	UIChanged         bool                           `json:"ui_changed,omitempty"`
	TimeoutSec        int                            `json:"timeout_sec,omitempty"`
	AutoStart         bool                           `json:"auto_start,omitempty"`
}

// UpdateNodeRequest 是 POST /local/workflow/update-node 的入参。
type UpdateNodeRequest struct {
	WorkflowID     string `json:"workflow_id"`
	StageID        string `json:"stage_id"`
	Model          string `json:"model,omitempty"`
	ModelFamily    string `json:"model_family,omitempty"`
	Reasoning      string `json:"reasoning,omitempty"`
	ReasoningLevel string `json:"reasoning_level,omitempty"`
	Harness        string `json:"harness,omitempty"`
	HostID         string `json:"host_id,omitempty"`
}

// workflowTemplates 合并内置 DefaultWorkflowTemplates 与用户 workflows.yaml（若存在），并交叉校验阶段引用的岗位已定义。
func (s *Control) workflowTemplates() (map[string]defaults.WorkflowTemplate, error) {
	merged := defaults.DefaultWorkflowTemplates()
	var file struct {
		Workflows map[string]defaults.WorkflowTemplate `yaml:"workflows"`
	}
	if err := defaults.ReadOptional(s.Home, "workflows.yaml", &file); err != nil {
		return merged, err
	}
	agents, _, _ := defaults.LoadAgentsConfig(s.Home)
	for name, tpl := range file.Workflows {
		if err := defaults.ValidateWorkflowTemplate(name, tpl); err != nil {
			return merged, err
		}
		for _, stage := range tpl.Stages {
			if stage.Role != "" {
				if _, ok := lookupRole(agents, stage.Role); !ok {
					return merged, fmt.Errorf("workflows.%s 阶段 %s 引用了未定义岗位角色 %q", name, stage.ID, stage.Role)
				}
			}
		}
		if tpl.Label == "" {
			tpl.Label = name
		}
		for i := range tpl.Stages {
			if tpl.Stages[i].Label == "" {
				tpl.Stages[i].Label = tpl.Stages[i].ID
			}
		}
		merged[name] = tpl
	}
	return merged, nil
}

func reasoningRank(level string) int {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "none", "off", "minimal":
		return 0
	case "low":
		return 1
	case "medium", "mid", "med":
		return 2
	case "high":
		return 3
	case "xhigh", "very_high", "max":
		return 4
	default:
		return -1
	}
}

// alignReasoning 按「精确匹配优先 → xhigh/max 最高档互转 → 距离最近优先高档」自动对齐思考档位。
func alignReasoning(requested string, supported []string, defaultLevel string) (string, string) {
	req := strings.TrimSpace(requested)
	if len(supported) == 0 {
		if req != "" {
			return req, ""
		}
		return strings.TrimSpace(defaultLevel), ""
	}
	if req == "" {
		if defaultLevel != "" {
			for _, s := range supported {
				if strings.EqualFold(s, defaultLevel) {
					return s, ""
				}
			}
		}
		return supported[0], ""
	}
	for _, s := range supported {
		if strings.EqualFold(s, req) {
			return s, ""
		}
	}
	reqRank := reasoningRank(req)
	if reqRank < 0 {
		fallback := supported[0]
		if defaultLevel != "" {
			for _, s := range supported {
				if strings.EqualFold(s, defaultLevel) {
					fallback = s
					break
				}
			}
		}
		return fallback, fmt.Sprintf("思考档位 %s 已自动对齐为 %s（模型支持：%s）", req, fallback, strings.Join(supported, "/"))
	}
	best := supported[0]
	bestDist := 1 << 30
	bestRank := -1
	for _, s := range supported {
		r := reasoningRank(s)
		if r < 0 {
			continue
		}
		dist := reqRank - r
		if dist < 0 {
			dist = -dist
		}
		if dist < bestDist || (dist == bestDist && r > bestRank) {
			best = s
			bestDist = dist
			bestRank = r
		}
	}
	return best, fmt.Sprintf("思考档位 %s 已自动对齐为 %s（模型支持：%s）", req, best, strings.Join(supported, "/"))
}

func mergeSlotTargetWithRouting(base, ov defaults.SlotTarget, routing map[string]defaults.ModelCarrier) defaults.SlotTarget {
	// 仅覆盖具体模型而未指定模型族时，按模型名重推家族，防止沿用旧槽位的家族路由把模型派错工具。
	if ov.Model != "" && ov.ModelFamily == "" {
		if inferred := inferModelFamily(routing, "", ov.Model, ""); inferred != "" {
			ov.ModelFamily = inferred
		}
	}
	return mergeSlotTarget(base, ov)
}

func mergeSlotTarget(base, ov defaults.SlotTarget) defaults.SlotTarget {
	if ov.ModelFamily != "" {
		if base.ModelFamily != "" && !strings.EqualFold(ov.ModelFamily, base.ModelFamily) {
			if ov.Model == "" {
				base.Model = ""
			}
			if ov.Harness == "" {
				base.Harness = ""
			}
		}
		base.ModelFamily = ov.ModelFamily
	}
	if ov.Model != "" {
		base.Model = ov.Model
	}
	if ov.Reasoning != "" {
		base.Reasoning = ov.Reasoning
	}
	if ov.Harness != "" {
		base.Harness = defaults.CanonicalHarnessName(ov.Harness)
	}
	return base
}

func lookupRole(agents defaults.AgentsConfig, roleName string) (defaults.RoleConfig, bool) {
	if r, ok := agents.Roles[roleName]; ok {
		return r, true
	}
	return defaults.RoleConfig{}, false
}

func deriveDriverFromHarness(harness, surface string) string {
	canon := defaults.CanonicalHarnessName(harness)
	if surface == "desktop" || strings.HasSuffix(canon, "-desktop") || strings.HasSuffix(canon, "-app") {
		return "cua-desktop"
	}
	if canon == "codex-cli" {
		return "codex"
	}
	return "acp"
}

// inferModelFamily 推断模型所属家族。开源模型可换工具运行（同一工具常同时提供多个家族的模型），
// 因此 provider 与模型 ID 里的家族名优先，最后才回退到「该工具是哪个家族的默认载体」。
func inferModelFamily(routing map[string]defaults.ModelCarrier, harness, modelID, provider string) string {
	if provider != "" {
		if _, ok := routing[strings.ToLower(provider)]; ok {
			return strings.ToLower(provider)
		}
	}
	low := strings.ToLower(modelID)
	for fam := range routing {
		if strings.Contains(low, strings.ToLower(fam)) {
			return fam
		}
	}
	canon := defaults.CanonicalHarnessName(harness)
	for fam, carrier := range routing {
		if (carrier.CLI != "" && defaults.CanonicalHarnessName(carrier.CLI) == canon) || (carrier.Desktop != "" && carrier.Desktop == harness) {
			return fam
		}
	}
	return ""
}

func collectDesktopCandidates(routing map[string]defaults.ModelCarrier, harnesses map[string][]protocol.HarnessCapability, preferredHost string) []StageCandidate {
	out := []StageCandidate{}
	seen := map[string]bool{}
	hostOrder := []string{}
	if preferredHost != "" {
		hostOrder = append(hostOrder, preferredHost)
	}
	otherHosts := make([]string, 0, len(harnesses))
	for hid := range harnesses {
		if hid != preferredHost {
			otherHosts = append(otherHosts, hid)
		}
	}
	sort.Strings(otherHosts)
	hostOrder = append(hostOrder, otherHosts...)
	for _, hid := range hostOrder {
		for _, h := range harnesses[hid] {
			if !h.Available || h.Surface != "desktop" {
				continue
			}
			if len(h.Models) == 0 {
				key := hid + ":" + h.Name
				if !seen[key] {
					seen[key] = true
					out = append(out, StageCandidate{HostID: hid, Harness: h.Name, Driver: h.Driver, Surface: h.Surface})
				}
				continue
			}
			for _, m := range h.Models {
				key := hid + ":" + h.Name + ":" + m.ID
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, StageCandidate{
					HostID:           hid,
					Harness:          h.Name,
					Driver:           h.Driver,
					Surface:          h.Surface,
					ModelID:          m.ID,
					Label:            m.Label,
					ReasoningLevels:  slices.Clone(m.ReasoningLevels),
					DefaultReasoning: m.DefaultReasoning,
				})
			}
		}
	}
	if len(out) == 0 {
		families := make([]string, 0, len(routing))
		for fam := range routing {
			families = append(families, fam)
		}
		sort.Strings(families)
		for _, fam := range families {
			if d := routing[fam].Desktop; d != "" {
				out = append(out, StageCandidate{Harness: d, Driver: "cua-desktop", Surface: "desktop", Label: fam})
			}
		}
	}
	return out
}

func findHarnessInPool(pool []protocol.HarnessCapability, harnessName string) (protocol.HarnessCapability, bool) {
	canon := defaults.CanonicalHarnessName(harnessName)
	for _, h := range pool {
		if defaults.CanonicalHarnessName(h.Name) == canon || strings.EqualFold(h.Name, harnessName) {
			return h, true
		}
	}
	return protocol.HarnessCapability{}, false
}

func matchModelInHarness(h protocol.HarnessCapability, requestedModel, modelFamily string) (protocol.ModelCapability, bool) {
	if len(h.Models) == 0 {
		return protocol.ModelCapability{}, false
	}
	if requestedModel != "" {
		for _, m := range h.Models {
			if m.ID == requestedModel || strings.EqualFold(m.ID, requestedModel) || (m.Label != "" && strings.EqualFold(m.Label, requestedModel)) {
				return m, true
			}
		}
		// 同一模型在不同工具下 ID 可能带账号前缀或仅大小写不同：按归一化 ID / 展示名兜底比对。
		wantKey := defaults.CanonicalModelKey(requestedModel)
		wantLabel := defaults.NormalizeModelLabel(requestedModel)
		for _, m := range h.Models {
			if (wantKey != "" && defaults.CanonicalModelKey(m.ID) == wantKey) || (wantLabel != "" && defaults.NormalizeModelLabel(m.Label) == wantLabel) {
				return m, true
			}
		}
		return protocol.ModelCapability{}, false
	}
	fam := strings.ToLower(strings.TrimSpace(modelFamily))
	if fam != "" {
		for _, m := range h.Models {
			if m.IsDefault && (strings.Contains(strings.ToLower(m.ID), fam) || strings.EqualFold(m.Provider, fam)) {
				return m, true
			}
		}
		for _, m := range h.Models {
			if strings.Contains(strings.ToLower(m.ID), fam) || strings.EqualFold(m.Provider, fam) {
				return m, true
			}
		}
	}
	for _, m := range h.Models {
		if m.IsDefault {
			return m, true
		}
	}
	return h.Models[0], true
}

// carrierForSurface 取载体在指定运行面下的工具名；CLI 名归一，桌面名原样返回。
func carrierForSurface(carrier defaults.ModelCarrier, surface string) string {
	if surface == "desktop" {
		return carrier.Desktop
	}
	return defaults.CanonicalHarnessName(carrier.CLI)
}

// harnessWithModel 在能力池里找除 skip 之外、运行面一致且确实提供该模型的可用工具。
func harnessWithModel(pool []protocol.HarnessCapability, skip, model, surface string) (protocol.HarnessCapability, protocol.ModelCapability, bool) {
	skipCanon := defaults.CanonicalHarnessName(skip)
	for _, h := range pool {
		if !h.Available || (h.Surface != "" && h.Surface != surface) || defaults.CanonicalHarnessName(h.Name) == skipCanon {
			continue
		}
		if m, ok := matchModelInHarness(h, model, ""); ok {
			return h, m, true
		}
	}
	return protocol.HarnessCapability{}, protocol.ModelCapability{}, false
}

// cleanModelDisplayLabel 清洗模型展示名：去掉 URL 转义、account.../ 前缀与「套餐: 」前缀。
func cleanModelDisplayLabel(modelID, label string) string {
	clean := func(raw string) string {
		s := strings.TrimSpace(raw)
		if s == "" {
			return ""
		}
		if unescaped, err := url.PathUnescape(s); err == nil {
			s = unescaped
		}
		if i := strings.LastIndex(s, ": "); i >= 0 {
			s = strings.TrimSpace(s[i+2:])
		}
		if i := strings.LastIndex(s, "/"); i >= 0 && i < len(s)-1 {
			s = strings.TrimSpace(s[i+1:])
		}
		return strings.TrimSpace(s)
	}
	if out := clean(label); out != "" {
		return out
	}
	return clean(modelID)
}

func hasModelInFamily(hc protocol.HarnessCapability, family string) bool {
	fam := strings.ToLower(strings.TrimSpace(family))
	if fam == "" {
		return len(hc.Models) > 0
	}
	for _, m := range hc.Models {
		if strings.EqualFold(m.Provider, fam) || strings.Contains(strings.ToLower(m.ID), fam) {
			return true
		}
	}
	return false
}

// orderedOnlineHostsLocked 返回在线主机 ID（稳定排序；若 defaultHost 在线则排在首位）。
func (s *Control) orderedOnlineHostsLocked(defaultHost string) []string {
	ids := make([]string, 0, len(s.hosts))
	hasDefault := false
	for id, h := range s.hosts {
		if h.State != protocol.HostOnline && h.State != protocol.HostBusy {
			continue
		}
		if id == defaultHost && defaultHost != "" {
			hasDefault = true
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if hasDefault {
		return append([]string{defaultHost}, ids...)
	}
	return ids
}

func findDesktopHost(onlineHosts []string, harnessesByHost map[string][]protocol.HarnessCapability, target defaults.SlotTarget, harnessPinned bool) (string, string) {
	isDesktop := func(hc protocol.HarnessCapability) bool {
		return hc.Available && (hc.Surface == "" || hc.Surface == "desktop")
	}
	// 1. 优先匹配指定桌面工具（及具体模型）或按模型/模型族匹配桌面工具。
	for _, hid := range onlineHosts {
		pool := harnessesByHost[hid]
		if target.Harness != "" {
			if hc, ok := findHarnessInPool(pool, target.Harness); ok && isDesktop(hc) {
				if target.Model == "" || len(hc.Models) == 0 {
					return hid, hc.Name
				}
				if _, mOk := matchModelInHarness(hc, target.Model, ""); mOk {
					return hid, hc.Name
				}
			}
		} else if target.Model != "" {
			for _, hc := range pool {
				if !isDesktop(hc) {
					continue
				}
				if _, mOk := matchModelInHarness(hc, target.Model, ""); mOk {
					return hid, hc.Name
				}
			}
		} else if target.ModelFamily != "" {
			for _, hc := range pool {
				if isDesktop(hc) && hasModelInFamily(hc, target.ModelFamily) {
					return hid, hc.Name
				}
			}
		}
	}
	// 2. 未锁死工具时，跨工具查找具备目标模型的桌面工具。
	if !harnessPinned && target.Model != "" {
		for _, hid := range onlineHosts {
			for _, hc := range harnessesByHost[hid] {
				if !isDesktop(hc) {
					continue
				}
				if _, mOk := matchModelInHarness(hc, target.Model, ""); mOk {
					return hid, hc.Name
				}
			}
		}
	}
	// 3. 退回仅具备目标桌面工具（即使模型未匹配，以便定位到该桌面主机并给出模型候选）。
	if target.Harness != "" {
		for _, hid := range onlineHosts {
			if hc, ok := findHarnessInPool(harnessesByHost[hid], target.Harness); ok && isDesktop(hc) {
				return hid, hc.Name
			}
		}
	}
	return "", ""
}

func findCLIHost(onlineHosts []string, harnessesByHost map[string][]protocol.HarnessCapability, defaultHost string, target defaults.SlotTarget, harnessPinned bool) (string, string) {
	isCLI := func(hc protocol.HarnessCapability) bool {
		return hc.Available && (hc.Surface == "" || hc.Surface == "cli")
	}
	// 1. 优先检查 defaultHost，其次按稳定顺序检查其余在线主机是否具备目标工具与模型。
	for _, hid := range onlineHosts {
		pool := harnessesByHost[hid]
		if target.Harness != "" {
			if hc, ok := findHarnessInPool(pool, target.Harness); ok && isCLI(hc) {
				if target.Model == "" || len(hc.Models) == 0 {
					return hid, hc.Name
				}
				if _, mOk := matchModelInHarness(hc, target.Model, ""); mOk {
					return hid, hc.Name
				}
			}
			// 若未锁死工具且指定了具体模型，在 defaultHost 上先找同主机其它提供该模型的 CLI 工具。
			if hid == defaultHost && !harnessPinned && target.Model != "" {
				if alt, _, ok := harnessWithModel(pool, target.Harness, target.Model, "cli"); ok {
					return hid, alt.Name
				}
			}
		} else if target.Model != "" {
			for _, hc := range pool {
				if !isCLI(hc) {
					continue
				}
				if _, mOk := matchModelInHarness(hc, target.Model, ""); mOk {
					return hid, hc.Name
				}
			}
		} else if target.ModelFamily != "" {
			for _, hc := range pool {
				if isCLI(hc) && hasModelInFamily(hc, target.ModelFamily) {
					return hid, hc.Name
				}
			}
		}
	}
	// 2. 未锁死工具时，跨在线主机找提供目标模型的替代 CLI 工具。
	if !harnessPinned && target.Model != "" {
		for _, hid := range onlineHosts {
			if alt, _, ok := harnessWithModel(harnessesByHost[hid], target.Harness, target.Model, "cli"); ok {
				return hid, alt.Name
			}
		}
	}
	// 3. 退回仅具备目标 CLI 工具的在线主机（保留原模型告警提示）。
	if target.Harness != "" {
		for _, hid := range onlineHosts {
			if hc, ok := findHarnessInPool(harnessesByHost[hid], target.Harness); ok && isCLI(hc) {
				return hid, hc.Name
			}
		}
	}
	return "", ""
}

// hostSatisfiesTarget 判定主机能力池是否具备阶段所需的运行面与工具/模型：模型清单为空视为未知（交由探测后补齐）。
// 未锁死工具且指定了具体模型时，同运行面其他可用工具提供该模型也视为满足。
func hostSatisfiesTarget(pool []protocol.HarnessCapability, surface string, target defaults.SlotTarget, harnessPinned bool) bool {
	for _, hc := range pool {
		if !hc.Available || (hc.Surface != "" && hc.Surface != surface) {
			continue
		}
		if target.Harness != "" && defaults.CanonicalHarnessName(hc.Name) != defaults.CanonicalHarnessName(target.Harness) {
			continue
		}
		if target.Model != "" && len(hc.Models) > 0 {
			if _, ok := matchModelInHarness(hc, target.Model, target.ModelFamily); !ok {
				continue
			}
		}
		return true
	}
	if !harnessPinned && target.Model != "" {
		if _, _, ok := harnessWithModel(pool, target.Harness, target.Model, surface); ok {
			return true
		}
	}
	return false
}

func describeSlotTarget(target defaults.SlotTarget) string {
	switch {
	case target.Harness != "" && target.Model != "":
		return target.Harness + " / " + target.Model
	case target.Harness != "":
		return target.Harness
	case target.Model != "":
		return firstString(target.ModelFamily, "任意工具") + " / " + target.Model
	case target.ModelFamily != "":
		return target.ModelFamily + " 家族"
	}
	return "任意可用工具"
}

// desktopHostOrderLocked 按桌面阶段的隔离纪律排列在线桌面主机的尝试顺序：
//   - zero_spoiler：walkthrough 同步包的盲测机（如 macos）优先，其次其余在线桌面主机；
//   - 其他桌面阶段：主控本机 control-local 优先，其次非 walkthrough 的桌面主机，最后才回退到盲测机。
func (s *Control) desktopHostOrderLocked(onlineHosts []string, isolation string) []string {
	walkthrough := func(id string) bool { return s.hosts[id].SyncBundle == "walkthrough" }
	first, second, last := []string{}, []string{}, []string{}
	for _, id := range onlineHosts {
		switch {
		case isolation == "zero_spoiler" && walkthrough(id):
			first = append(first, id)
		case isolation != "zero_spoiler" && id == "control-local":
			first = append(first, id)
		case walkthrough(id):
			last = append(last, id)
		default:
			second = append(second, id)
		}
	}
	return append(append(first, second...), last...)
}

// resolveStageBindingLocked 按 preset < verbal_overrides < node_overrides 解析单阶段执行选型、跨主机路由与思考档位对齐。
// 阶段主机按「单步显式覆写 > 岗位 preferred_host > 自动策略」解析：偏好主机在线且具备目标运行面的工具/模型时直接使用，
// 否则保留告警与可用候选并回退自动选机，绝不静默吞掉原因。
func (s *Control) resolveStageBindingLocked(agents defaults.AgentsConfig, activePreset string, verbal *VerbalOverrides, st *WorkflowStage, role defaults.RoleConfig, defaultHost string, hostPinned bool, strictModelCheck bool) (retErr error) {
	if st.Role == "" {
		return nil
	}
	var preferredWarning string
	var preferredCandidates []StageCandidate
	// 偏好主机回退的原因始终可见（含各类早退分支）；更具体的工具/模型告警并列展示，没有更具体候选时列出满足目标的可用主机。
	defer func() {
		if retErr != nil || preferredWarning == "" {
			return
		}
		if st.Warning == "" || st.WarningLevel != "warn" {
			st.Warning, st.WarningLevel = preferredWarning, "warn"
		} else {
			st.Warning = preferredWarning + "；" + st.Warning
		}
		if len(st.Candidates) == 0 {
			st.Candidates = preferredCandidates
		}
	}()
	archetype := defaults.NormalizeArchetype(role.Archetype)
	if archetype == "" {
		archetype = st.Archetype
	}
	if archetype == "" {
		archetype = "execute"
	}
	surface := role.Surface
	if surface == "" {
		surface = st.Surface
	}
	if surface == "" {
		surface = "cli"
	}
	isolation := defaults.NormalizeIsolation(role.Isolation)
	hostID := firstString(st.HostID, defaultHost)

	var target defaults.SlotTarget
	if preset, ok := agents.Presets[activePreset]; ok {
		if slot, ok := preset.Slots[archetype]; ok {
			target = mergeSlotTarget(target, slot)
		} else if preset.Default != nil {
			target = mergeSlotTarget(target, *preset.Default)
		}
	}
	if verbal != nil {
		if verbal.All != nil {
			target = mergeSlotTargetWithRouting(target, *verbal.All, agents.ModelRouting)
		}
		if len(verbal.ByArchetype) > 0 {
			for k, ov := range verbal.ByArchetype {
				if defaults.NormalizeArchetype(k) == archetype {
					target = mergeSlotTargetWithRouting(target, ov, agents.ModelRouting)
				}
			}
		}
		if ov, ok := verbal.ByStage[st.ID]; ok {
			target = mergeSlotTargetWithRouting(target, ov, agents.ModelRouting)
		}
	}
	if st.NodeOverrides != nil {
		target = mergeSlotTargetWithRouting(target, *st.NodeOverrides, agents.ModelRouting)
	}

	// 若未显式指定 harness：先通过模型族路由定位默认工具载体。
	harnessPinned := target.Harness != ""
	if !harnessPinned && target.ModelFamily != "" {
		if carrier, ok := agents.ModelRouting[target.ModelFamily]; ok {
			target.Harness = carrierForSurface(carrier, surface)
		}
	}

	// 收集在线主机能力池并按运行面进行跨主机选机。
	harnessesByHost := s.harnessesMapLocked()
	onlineHosts := s.orderedOnlineHostsLocked(defaultHost)
	anyOnlinePool := false
	for _, hid := range onlineHosts {
		if len(harnessesByHost[hid]) > 0 {
			anyOnlinePool = true
			break
		}
	}

	// 岗位 preferred_host：仅在阶段没有单步显式主机时生效。
	preferredPinned := false
	if !hostPinned && st.HostID == "" && role.PreferredHost != "" {
		pref := role.PreferredHost
		h, known := s.hosts[pref]
		switch {
		case !known || (h.State != protocol.HostOnline && h.State != protocol.HostBusy):
			preferredWarning = fmt.Sprintf("岗位偏好主机 %s 当前离线，已回退自动选机", pref)
		case !hostSatisfiesTarget(harnessesByHost[pref], surface, target, harnessPinned):
			preferredWarning = fmt.Sprintf("岗位偏好主机 %s 缺少 %s 运行面所需的 %s，已回退自动选机", pref, surface, describeSlotTarget(target))
		default:
			hostID, preferredPinned = pref, true
		}
		if preferredWarning != "" {
			for _, hid := range onlineHosts {
				if hostSatisfiesTarget(harnessesByHost[hid], surface, target, harnessPinned) {
					preferredCandidates = append(preferredCandidates, StageCandidate{HostID: hid, Harness: target.Harness, Surface: surface, ModelID: target.Model})
				}
			}
		}
	}

	var hostPool []protocol.HarnessCapability
	var lookupPool []protocol.HarnessCapability
	poolFromTarget := false

	if hostPinned || preferredPinned || !anyOnlinePool {
		hostPool = harnessesByHost[hostID]
		lookupPool = hostPool
		poolFromTarget = len(hostPool) > 0
	} else if surface == "desktop" {
		if matchedHost, matchedHarness := findDesktopHost(s.desktopHostOrderLocked(onlineHosts, isolation), harnessesByHost, target, harnessPinned); matchedHost != "" {
			hostID = matchedHost
			if target.Harness == "" || !harnessPinned {
				target.Harness = matchedHarness
			}
			hostPool = harnessesByHost[matchedHost]
			lookupPool = hostPool
			poolFromTarget = len(hostPool) > 0
		} else {
			hostID = firstString(defaultHost, hostID)
			hostPool = harnessesByHost[hostID]
			lookupPool = hostPool
			poolFromTarget = len(hostPool) > 0
			if !poolFromTarget {
				for _, hid := range onlineHosts {
					lookupPool = append(lookupPool, harnessesByHost[hid]...)
				}
			}
		}
	} else {
		if matchedHost, matchedHarness := findCLIHost(onlineHosts, harnessesByHost, defaultHost, target, harnessPinned); matchedHost != "" {
			hostID = matchedHost
			if target.Harness == "" || !harnessPinned {
				target.Harness = matchedHarness
			}
			hostPool = harnessesByHost[matchedHost]
			lookupPool = hostPool
			poolFromTarget = len(hostPool) > 0
		} else {
			hostID = firstString(defaultHost, hostID)
			hostPool = harnessesByHost[hostID]
			lookupPool = hostPool
			poolFromTarget = len(hostPool) > 0
			if !poolFromTarget {
				for _, hid := range onlineHosts {
					lookupPool = append(lookupPool, harnessesByHost[hid]...)
				}
			}
		}
	}

	// 若仍未确定 harness 且指定了具体模型，在当前能力池反推可用工具。
	if target.Harness == "" && target.Model != "" {
		for _, h := range lookupPool {
			if !h.Available || (h.Surface != "" && h.Surface != surface) {
				continue
			}
			if _, ok := matchModelInHarness(h, target.Model, ""); ok {
				target.Harness = defaults.CanonicalHarnessName(h.Name)
				if target.ModelFamily == "" {
					target.ModelFamily = inferModelFamily(agents.ModelRouting, h.Name, target.Model, "")
				}
				break
			}
		}
	}

	st.Archetype = archetype
	st.Surface = surface
	st.HostID = hostID
	st.ModelFamily = target.ModelFamily
	st.ModelID = target.Model
	st.ModelLabel = cleanModelDisplayLabel(target.Model, "")
	st.Provider = ""
	st.Reasoning = target.Reasoning
	st.ReasoningNote = ""
	st.Warning = ""
	st.WarningLevel = ""
	st.Candidates = nil

	// 桌面阶段无对应桌面工具载体时，不报错阻断，写入 warning 与候选列表供确认切换。
	if surface == "desktop" && target.Harness == "" {
		st.Harness = ""
		st.Driver = "cua-desktop"
		if strictModelCheck {
			return fmt.Errorf("模型族 %q 在桌面端没有可用工具载体", target.ModelFamily)
		}
		if target.ModelFamily != "" {
			st.Warning = fmt.Sprintf("模型族 %q 没有可用的桌面工具载体，请确认前切换模型或工具", target.ModelFamily)
		} else {
			st.Warning = "当前阶段缺少可用的桌面工具，请确认前点选候选工具"
		}
		st.WarningLevel = "warn"
		st.Candidates = collectDesktopCandidates(agents.ModelRouting, harnessesByHost, hostID)
		return nil
	}

	st.Harness = defaults.CanonicalHarnessName(target.Harness)
	st.Driver = deriveDriverFromHarness(st.Harness, surface)

	if len(lookupPool) > 0 && st.Harness != "" {
		hc, found := findHarnessInPool(lookupPool, st.Harness)
		var m protocol.ModelCapability
		matched := false
		if len(hc.Models) > 0 {
			m, matched = matchModelInHarness(hc, target.Model, target.ModelFamily)
		}
		// 指定了具体模型而载体来自路由：工具不可用或没有该模型时，改用能力池里确实提供该模型的其它工具（显式指定的工具不替换）。
		if target.Model != "" && !harnessPinned && (!found || !hc.Available || (len(hc.Models) > 0 && !matched)) {
			if alt, altModel, ok := harnessWithModel(lookupPool, st.Harness, target.Model, surface); ok {
				hc, found, m, matched = alt, true, altModel, true
				st.Harness = defaults.CanonicalHarnessName(hc.Name)
				st.Driver = deriveDriverFromHarness(st.Harness, surface)
			}
		}
		if !found || !hc.Available {
			msg := fmt.Sprintf("工具 %s 在主机 %s 上不可用", st.Harness, firstString(hostID, "默认"))
			if found && hc.Reason != "" {
				msg += "：" + hc.Reason
			}
			if strictModelCheck && poolFromTarget {
				return errors.New(msg)
			}
			if surface == "desktop" {
				st.Warning = msg + "，请确认前切换模型或工具"
				st.WarningLevel = "warn"
				st.Candidates = collectDesktopCandidates(agents.ModelRouting, harnessesByHost, hostID)
				return nil
			}
			st.Warning = msg
			st.WarningLevel = "warn"
		} else {
			if hc.Driver != "" {
				st.Driver = hc.Driver
			}
			if len(hc.Models) > 0 && !matched && target.Model != "" {
				if strictModelCheck {
					return fmt.Errorf("工具 %s 不支持模型 %q", hc.Name, target.Model)
				}
				st.Warning = fmt.Sprintf("工具 %s 未探测到模型 %q，请确认前切换", hc.Name, target.Model)
				st.WarningLevel = "warn"
				for _, cand := range hc.Models {
					st.Candidates = append(st.Candidates, StageCandidate{
						HostID: hostID, Harness: hc.Name, Driver: hc.Driver, Surface: hc.Surface,
						ModelID: cand.ID, Label: cand.Label, ReasoningLevels: slices.Clone(cand.ReasoningLevels), DefaultReasoning: cand.DefaultReasoning,
					})
				}
				return nil
			}
			if matched {
				st.ModelID = m.ID
				st.ModelLabel = cleanModelDisplayLabel(m.ID, m.Label)
				st.Provider = m.Provider
				if st.ModelFamily == "" {
					st.ModelFamily = inferModelFamily(agents.ModelRouting, hc.Name, m.ID, m.Provider)
				}
				if len(m.ReasoningLevels) == 0 {
					st.Reasoning = ""
					if strings.TrimSpace(target.Reasoning) != "" {
						st.ReasoningNote = "该模型使用内置固定推理策略，无需指定思考档位"
					}
				} else {
					aligned, note := alignReasoning(target.Reasoning, m.ReasoningLevels, m.DefaultReasoning)
					st.Reasoning = aligned
					st.ReasoningNote = note
				}
			}
		}
	}
	if st.Warning == "" {
		if st.Harness == "" {
			st.Warning = "未解析到可用执行工具"
			st.WarningLevel = "warn"
		} else if len(lookupPool) == 0 {
			st.Warning = "主机尚未探测到可用工具能力池，实际执行时按配置兜底"
			st.WarningLevel = "info"
		} else if st.ModelID == "" {
			st.Warning = "未指定具体模型，将使用工具默认模型"
			st.WarningLevel = "info"
		}
	}
	return nil
}

// knownHostLocked 判定主机标识是否已登记（连过一次或写在 control.yaml 的 hosts 里）；主控本机 control-local 恒为已知。
func (s *Control) knownHostLocked(hostID string) bool {
	if hostID == "" {
		return false
	}
	if hostID == "control-local" {
		return true
	}
	if _, ok := s.hosts[hostID]; ok {
		return true
	}
	_, ok := s.Config.Hosts[hostID]
	return ok
}

func (s *Control) defaultPlanHostLocked(projectID, explicitHost string) string {
	if explicitHost != "" {
		return explicitHost
	}
	p := s.projectLocked(projectID)
	if p.PrimaryHost != "" {
		return p.PrimaryHost
	}
	if _, ok := s.hosts["control-local"]; ok || s.Local != nil {
		return "control-local"
	}
	online := []string{}
	for id, h := range s.hosts {
		if h.State == protocol.HostOnline || h.State == protocol.HostBusy {
			online = append(online, id)
		}
	}
	sort.Strings(online)
	if len(online) > 0 {
		return online[0]
	}
	return ""
}

func buildEscalationPriorSummary(s *Control, old Workflow) string {
	var b strings.Builder
	fmt.Fprintf(&b, "由流程 %s（%s）升级。", old.WorkflowID, old.Template)
	if old.PriorSummary != "" {
		b.WriteString("\n" + old.PriorSummary)
	}
	for _, st := range old.Stages {
		if st.Result != "" {
			fmt.Fprintf(&b, "\n- [%s] (%s): %s", st.Label, firstString(st.Verdict, st.Status), worker.BoundedText(st.Result, 1024))
		}
	}
	changedSet := map[string]bool{}
	for _, t := range s.tasks {
		if t.Request.WorkflowID != old.WorkflowID {
			continue
		}
		files := t.Event.ChangedFiles
		if t.Event.TaskChangedFilesKnown {
			files = t.Event.TaskChangedFiles
		}
		for _, f := range files {
			changedSet[f] = true
		}
	}
	if len(changedSet) > 0 {
		files := make([]string, 0, len(changedSet))
		for f := range changedSet {
			files = append(files, f)
		}
		sort.Strings(files)
		fmt.Fprintf(&b, "\n前置已改动文件：%s", strings.Join(files, ", "))
	}
	return worker.BoundedText(b.String(), 8192)
}

// PlanWorkflow 合成执行计划草案（支持远端跨机项目与主控本机 control-local，兼容非 Git 目录与 L1→L2/L3 升级）。
func (s *Control) PlanWorkflow(ctx context.Context, req WorkflowPlanRequest) (Workflow, error) {
	if req.WorkflowID == "" {
		req.WorkflowID = "wf-" + protocol.ID()
	}
	if req.VCSAndScope != nil {
		if req.BaselineCommit == "" {
			req.BaselineCommit = req.VCSAndScope.BaselineCommit
		}
		if len(req.AllowedWritePaths) == 0 && len(req.VCSAndScope.AllowedWritePaths) > 0 {
			req.AllowedWritePaths = slices.Clone(req.VCSAndScope.AllowedWritePaths)
		}
	}
	if !defaults.ValidID(req.WorkflowID) {
		return Workflow{}, errors.New("需要合法 workflow_id")
	}
	if req.HostID != "" && !defaults.ValidID(req.HostID) {
		return Workflow{}, errors.New("非法 host_id")
	}
	for _, pattern := range req.AllowedWritePaths {
		if defaults.ValidRelative(pattern) != nil {
			return Workflow{}, errors.New("allowed_write_paths 必须是项目内相对路径或 glob")
		}
	}

	agents, err := s.loadAgentsConfigOrDefault()
	if err != nil {
		return Workflow{}, err
	}
	tpls, err := s.workflowTemplates()
	if err != nil {
		return Workflow{}, err
	}

	s.mu.Lock()
	if _, exists := s.workflows[req.WorkflowID]; exists {
		s.mu.Unlock()
		return Workflow{}, errors.New("workflow_id 已存在")
	}
	if _, bad := s.corruptedWorkflows[req.WorkflowID]; bad {
		s.mu.Unlock()
		return Workflow{}, errors.New("workflow_id 对应损坏的磁盘台账，禁止覆盖重建")
	}

	var escalatedOld *Workflow
	var escalations []EscalationRecord
	priorSummary := ""
	now := time.Now().UTC()

	if req.EscalateFrom != "" {
		old, ok := s.workflows[req.EscalateFrom]
		if !ok {
			s.mu.Unlock()
			return Workflow{}, fmt.Errorf("未找到待升级的原流程 %q", req.EscalateFrom)
		}
		if old.Status == "escalated" || old.Status == "closed" {
			s.mu.Unlock()
			return Workflow{}, fmt.Errorf("原流程 %q 状态为 %s，不可再次升级", req.EscalateFrom, old.Status)
		}
		if req.ProjectID == "" {
			req.ProjectID = old.ProjectID
		} else if req.ProjectID != old.ProjectID {
			s.mu.Unlock()
			return Workflow{}, errors.New("升级流程必须保持相同的 project_id")
		}
		if req.Title == "" {
			req.Title = old.Title
		}
		if old.Input != nil {
			if req.Prompt == "" {
				req.Prompt = old.Input.Prompt
			}
			if req.BaselineCommit == "" {
				req.BaselineCommit = old.Input.Scope.BaselineCommit
			}
			if len(req.AllowedWritePaths) == 0 {
				req.AllowedWritePaths = slices.Clone(old.Input.Scope.AllowedWritePaths)
			}
			if len(req.References) == 0 {
				req.References = slices.Clone(old.Input.References)
			}
			if req.TimeoutSec <= 0 {
				req.TimeoutSec = old.Input.TimeoutSec
			}
		}
		if req.Reason == "" {
			req.Reason = fmt.Sprintf("由 %s 升级至 %s", old.WorkflowID, req.Template)
		}
		priorSummary = buildEscalationPriorSummary(s, old)
		escalations = append(slices.Clone(old.Escalations), EscalationRecord{
			From:   old.Template,
			To:     req.Template,
			Reason: req.Reason,
			At:     now,
		})
		cp := old
		escalatedOld = &cp
	}

	if !defaults.ValidID(req.ProjectID) {
		s.mu.Unlock()
		return Workflow{}, errors.New("需要合法 project_id")
	}
	// 只为已登记（面板挂载或工作机自动发现）的项目合成计划，避免把派单发到未解析的主机与目录。
	if _, registered := s.projects[req.ProjectID]; !registered {
		s.mu.Unlock()
		return Workflow{}, fmt.Errorf("项目 %q 尚未登记，请先在面板挂载工作区", req.ProjectID)
	}
	if strings.TrimSpace(req.Title) == "" || strings.TrimSpace(req.Prompt) == "" {
		s.mu.Unlock()
		return Workflow{}, errors.New("计划合成需要 title 和 prompt")
	}
	if len(req.Prompt) > 32<<10 {
		s.mu.Unlock()
		return Workflow{}, errors.New("prompt 最多 32 KiB")
	}

	tplName := req.Template
	if tplName == "" {
		tplName = firstString(s.projects[req.ProjectID].Workflow, "l2-standard")
	}
	tpl, ok := tpls[tplName]
	if !ok {
		s.mu.Unlock()
		return Workflow{}, fmt.Errorf("未知流程模板 %q", tplName)
	}

	activePreset := s.effectiveActivePresetLocked(agents)
	defaultHost := s.defaultPlanHostLocked(req.ProjectID, req.HostID)

	var sessionIDs []string
	if escalatedOld != nil {
		for _, id := range escalatedOld.SessionIDs {
			sessionIDs = appendSessionID(sessionIDs, id)
		}
	}
	sessionIDs = appendSessionID(sessionIDs, req.SessionID)

	maxFix := tpl.MaxFixRounds
	if maxFix <= 0 {
		maxFix = 2
	}

	promptText := req.Prompt
	if priorSummary != "" {
		promptText = promptText + "\n\n【前置升级摘要】\n" + priorSummary
	}

	stages := make([]WorkflowStage, 0, len(tpl.Stages))
	firstStage := ""
	for _, stTpl := range tpl.Stages {
		role, hasRole := lookupRole(agents, stTpl.Role)
		if stTpl.Role != "" && !hasRole {
			s.mu.Unlock()
			return Workflow{}, fmt.Errorf("未定义岗位角色 %q", stTpl.Role)
		}
		isolation := defaults.NormalizeIsolation(role.Isolation)
		st := WorkflowStage{
			ID:            stTpl.ID,
			Label:         firstString(stTpl.Label, stTpl.ID),
			Role:          stTpl.Role,
			Archetype:     defaults.NormalizeArchetype(role.Archetype),
			Surface:       firstString(role.Surface, "cli"),
			ReadOnly:      role.ReadOnly,
			Independent:   isolation == "independent_ro" || isolation == "zero_spoiler",
			FreezeTree:    stTpl.FreezeTree,
			SmokeCheck:    stTpl.SmokeCheck,
			ParallelGroup: stTpl.ParallelGroup,
			HumanGate:     stTpl.HumanGate,
			OptionalWhen:  stTpl.OptionalWhen,
			TimeoutSec:    stTpl.TimeoutSec,
			Prompt:        stTpl.Prompt,
			Status:        "pending",
		}
		if stTpl.OptionalWhen != "" {
			triggered := req.OptionalFlags[stTpl.OptionalWhen] || (stTpl.OptionalWhen == "ui_changed" && req.UIChanged)
			if !triggered {
				if _, hasNode := req.NodeOverrides[stTpl.ID]; hasNode {
					triggered = true
				} else if req.VerbalOverrides != nil {
					if _, hasStage := req.VerbalOverrides.ByStage[stTpl.ID]; hasStage {
						triggered = true
					}
				}
			}
			if !triggered {
				st.Status = "skipped"
				st.Note = "未触发条件 " + stTpl.OptionalWhen
			}
		}
		if ov, hasNode := req.NodeOverrides[stTpl.ID]; hasNode {
			cp := ov
			st.NodeOverrides = &cp
		}
		if st.Status != "skipped" && st.Role != "" {
			if req.HostID != "" {
				st.HostID = req.HostID
			}
			if err := s.resolveStageBindingLocked(agents, activePreset, req.VerbalOverrides, &st, role, defaultHost, req.HostID != "", false); err != nil {
				s.mu.Unlock()
				return Workflow{}, err
			}
		}
		if firstStage == "" && st.Status != "skipped" {
			firstStage = st.ID
		}
		stages = append(stages, st)
	}

	wf := Workflow{
		Revision:      1,
		Template:      tplName,
		TemplateLabel: firstString(tpl.Label, tplName),
		ActivePreset:  activePreset,
		MaxFixRounds:  maxFix,
		EscalatedFrom: req.EscalateFrom,
		PriorSummary:  priorSummary,
		Reason:        req.Reason,
		Escalations:   escalations,
		WorkflowID:    req.WorkflowID,
		ProjectID:     req.ProjectID,
		SessionID: firstString(req.SessionID, func() string {
			if len(sessionIDs) > 0 {
				return sessionIDs[0]
			}
			return ""
		}()),
		SessionIDs:    sessionIDs,
		DecisionOwner: req.SessionID,
		Title:         req.Title,
		CurrentStage:  firstStage,
		Status:        "plan_draft",
		Stages:        stages,
		Input: &WorkflowInput{
			Prompt:     promptText,
			References: slices.Clone(req.References),
			Scope: protocol.VCSAndScope{
				BaselineCommit:    req.BaselineCommit,
				AllowedWritePaths: slices.Clone(req.AllowedWritePaths),
			},
			TimeoutSec: req.TimeoutSec,
		},
		CreatedAt: now,
		UpdatedAt: now,
	}

	if escalatedOld != nil {
		escalatedOld.Status = "escalated"
		escalatedOld.EscalatedTo = wf.WorkflowID
		escalatedOld.UpdatedAt = now
		if err := worker.WriteJSON(filepath.Join(s.Home, "workflows", escalatedOld.WorkflowID+".json"), *escalatedOld); err != nil {
			s.mu.Unlock()
			return Workflow{}, err
		}
		s.workflows[escalatedOld.WorkflowID] = *escalatedOld
	}

	if err := worker.WriteJSON(filepath.Join(s.Home, "workflows", wf.WorkflowID+".json"), wf); err != nil {
		s.mu.Unlock()
		return Workflow{}, err
	}
	s.workflows[wf.WorkflowID] = wf
	s.notifyWaitersLocked()
	s.mu.Unlock()

	if req.AutoStart {
		return s.StartWorkflow(ctx, WorkflowRequest{WorkflowID: wf.WorkflowID, SessionID: req.SessionID})
	}
	return wf, nil
}

// UpdateWorkflowNode 在计划草案、等待拍板/决策或阻塞状态下，单点改写某个阶段的选模、思考档位、工具与主机。
func (s *Control) UpdateWorkflowNode(req UpdateNodeRequest) (Workflow, error) {
	if !defaults.ValidID(req.WorkflowID) || !defaults.ValidID(req.StageID) {
		return Workflow{}, errors.New("需要合法 workflow_id 和 stage_id")
	}
	if req.HostID != "" && !defaults.ValidID(req.HostID) {
		return Workflow{}, errors.New("非法 host_id")
	}
	agents, err := s.loadAgentsConfigOrDefault()
	if err != nil {
		return Workflow{}, err
	}

	s.flowMu.Lock()
	defer s.flowMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()

	f, ok := s.workflows[req.WorkflowID]
	if !ok {
		return Workflow{}, errors.New("未知流程")
	}
	f.Stages = slices.Clone(f.Stages)
	idx := -1
	for i := range f.Stages {
		if f.Stages[i].ID == req.StageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Workflow{}, fmt.Errorf("未找到阶段 %q", req.StageID)
	}
	st := &f.Stages[idx]
	allowedFlowStatus := f.Status == "plan_draft" || f.Status == "waiting_user" || f.Status == "waiting_triage" || f.Status == "blocked"
	allowedStageStatus := st.Status == "pending" || st.Status == "blocked" || st.Status == "waiting_user" || st.Status == "waiting_triage" || st.Status == "needs_ignition"
	if !allowedFlowStatus && !allowedStageStatus {
		return Workflow{}, fmt.Errorf("当前流程状态 %s / 阶段状态 %s 不允许修改节点", f.Status, st.Status)
	}
	if st.Status == "running" || st.Status == "dispatching" {
		return Workflow{}, fmt.Errorf("阶段 %s 正在运行中，请先停止后再修改", st.ID)
	}
	if st.Role == "" {
		return Workflow{}, fmt.Errorf("阶段 %s 为纯人工关口，无需配置执行模型", st.ID)
	}

	if req.HostID != "" {
		if !s.knownHostLocked(req.HostID) {
			return Workflow{}, fmt.Errorf("未知主机 %q", req.HostID)
		}
		st.HostID = req.HostID
	}

	if req.Reasoning == "" && req.ReasoningLevel != "" {
		req.Reasoning = req.ReasoningLevel
	}
	ov := defaults.SlotTarget{}
	if st.NodeOverrides != nil {
		ov = *st.NodeOverrides
	}
	ov = mergeSlotTarget(ov, defaults.SlotTarget{
		ModelFamily: req.ModelFamily,
		Model:       req.Model,
		Reasoning:   req.Reasoning,
		Harness:     req.Harness,
	})
	st.NodeOverrides = &ov

	role, _ := lookupRole(agents, st.Role)
	activePreset := firstString(f.ActivePreset, s.effectiveActivePresetLocked(agents))
	defaultHost := s.defaultPlanHostLocked(f.ProjectID, st.HostID)
	if err := s.resolveStageBindingLocked(agents, activePreset, nil, st, role, defaultHost, req.HostID != "", true); err != nil {
		return Workflow{}, err
	}

	f.Revision++
	f.UpdatedAt = time.Now().UTC()
	if err := worker.WriteJSON(filepath.Join(s.Home, "workflows", f.WorkflowID+".json"), f); err != nil {
		return Workflow{}, err
	}
	s.workflows[f.WorkflowID] = f
	s.notifyWaitersLocked()
	return f, nil
}

// WorkflowPreviewRequest 是 POST /local/workflow/preview 的入参（支持设置草稿实时无副作用预览）。
type WorkflowPreviewRequest struct {
	Template       string                           `json:"template,omitempty"`
	Preset         string                           `json:"preset,omitempty"`
	PresetOverride *defaults.LineupPreset           `json:"preset_override,omitempty"`
	ModelRouting   map[string]defaults.ModelCarrier `json:"model_routing,omitempty"`
	Roles          map[string]defaults.RoleConfig   `json:"roles,omitempty"`
	ProjectID      string                           `json:"project_id,omitempty"`
	HostID         string                           `json:"host_id,omitempty"`
}

// WorkflowPreviewStage 描述单阶段预演结果。
type WorkflowPreviewStage struct {
	ID            string           `json:"id"`
	Label         string           `json:"label"`
	Role          string           `json:"role"`
	Archetype     string           `json:"archetype"`
	Surface       string           `json:"surface"`
	HostID        string           `json:"host_id"`
	HostName      string           `json:"host_name"`
	Harness       string           `json:"harness"`
	Driver        string           `json:"driver"`
	ModelFamily   string           `json:"model_family"`
	ModelID       string           `json:"model_id"`
	ModelLabel    string           `json:"model_label"`
	Reasoning     string           `json:"reasoning"`
	ReasoningNote string           `json:"reasoning_note"`
	Warning       string           `json:"warning"`
	WarningLevel  string           `json:"warning_level"`
	Candidates    []StageCandidate `json:"candidates,omitempty"`
	GateOnly      bool             `json:"gate_only"`
	HumanGate     string           `json:"human_gate"`
	FreezeTree    bool             `json:"freeze_tree"`
	SmokeCheck    bool             `json:"smoke_check"`
	ParallelGroup string           `json:"parallel_group"`
	OptionalWhen  string           `json:"optional_when"`
}

// WorkflowPreviewTemplate 描述单个流程模板的完整阶段预演。
type WorkflowPreviewTemplate struct {
	ID           string                 `json:"id"`
	Label        string                 `json:"label"`
	MaxFixRounds int                    `json:"max_fix_rounds"`
	Stages       []WorkflowPreviewStage `json:"stages"`
}

// WorkflowPreviewResponse 是 POST /local/workflow/preview 的响应体。
type WorkflowPreviewResponse struct {
	ActivePreset string                             `json:"active_preset"`
	Templates    map[string]WorkflowPreviewTemplate `json:"templates"`
}

func cloneAgentsForPreview(src defaults.AgentsConfig) defaults.AgentsConfig {
	out := defaults.AgentsConfig{
		ModelRouting: make(map[string]defaults.ModelCarrier, len(src.ModelRouting)),
		Presets:      make(map[string]defaults.LineupPreset, len(src.Presets)),
		MCPs:         src.MCPs,
		Roles:        make(map[string]defaults.RoleConfig, len(src.Roles)),
	}
	for k, v := range src.ModelRouting {
		out.ModelRouting[k] = v
	}
	for k, v := range src.Presets {
		cp := defaults.LineupPreset{
			Label: v.Label,
			Slots: make(map[string]defaults.SlotTarget, len(v.Slots)),
		}
		if v.Default != nil {
			d := *v.Default
			cp.Default = &d
		}
		for sk, sv := range v.Slots {
			cp.Slots[sk] = sv
		}
		out.Presets[k] = cp
	}
	for k, v := range src.Roles {
		out.Roles[k] = v
	}
	return out
}

// PreviewWorkflow 只读预演流程模板在当前或草稿配置下的各阶段路由、模型与告警，绝不写磁盘也不改动内存流程。
func (s *Control) PreviewWorkflow(req WorkflowPreviewRequest) (WorkflowPreviewResponse, error) {
	if req.Template != "" && !defaults.ValidID(req.Template) {
		return WorkflowPreviewResponse{}, errors.New("需要合法 template")
	}
	if req.ProjectID != "" && !defaults.ValidID(req.ProjectID) {
		return WorkflowPreviewResponse{}, errors.New("需要合法 project_id")
	}
	if req.HostID != "" && !defaults.ValidID(req.HostID) {
		return WorkflowPreviewResponse{}, errors.New("非法 host_id")
	}

	loadedAgents, err := s.loadAgentsConfigOrDefault()
	if err != nil {
		return WorkflowPreviewResponse{}, err
	}
	tpls, err := s.workflowTemplates()
	if err != nil {
		return WorkflowPreviewResponse{}, err
	}

	agents := cloneAgentsForPreview(loadedAgents)
	for fam, carrier := range req.ModelRouting {
		if !defaults.ValidID(fam) {
			return WorkflowPreviewResponse{}, fmt.Errorf("model_routing 非法家族名 %q", fam)
		}
		existing := agents.ModelRouting[fam]
		if carrier.CLI != "" {
			existing.CLI = defaults.CanonicalHarnessName(carrier.CLI)
		}
		if carrier.Desktop != "" {
			existing.Desktop = strings.TrimSpace(carrier.Desktop)
		}
		agents.ModelRouting[fam] = existing
	}
	for name, role := range req.Roles {
		if !defaults.ValidID(name) {
			return WorkflowPreviewResponse{}, fmt.Errorf("roles 非法名称 %q", name)
		}
		role.Archetype = defaults.NormalizeArchetype(role.Archetype)
		role.Isolation = defaults.NormalizeIsolation(role.Isolation)
		if base, ok := agents.Roles[name]; ok {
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
		agents.Roles[name] = role
	}

	var targetTpls map[string]defaults.WorkflowTemplate
	if req.Template != "" {
		tpl, ok := tpls[req.Template]
		if !ok {
			return WorkflowPreviewResponse{}, fmt.Errorf("未知流程模板 %q", req.Template)
		}
		targetTpls = map[string]defaults.WorkflowTemplate{req.Template: tpl}
	} else {
		targetTpls = tpls
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	activePreset := firstString(strings.TrimSpace(req.Preset), s.effectiveActivePresetLocked(agents))
	if req.PresetOverride != nil {
		if activePreset == "" {
			activePreset = defaultActivePreset
		}
		ov := defaults.LineupPreset{
			Label: req.PresetOverride.Label,
			Slots: make(map[string]defaults.SlotTarget, len(req.PresetOverride.Slots)),
		}
		if req.PresetOverride.Default != nil {
			d := *req.PresetOverride.Default
			ov.Default = &d
		}
		for rawSlot, target := range req.PresetOverride.Slots {
			ov.Slots[defaults.NormalizeArchetype(rawSlot)] = target
		}
		agents.Presets[activePreset] = ov
	} else if req.Preset != "" {
		if _, ok := agents.Presets[activePreset]; !ok {
			return WorkflowPreviewResponse{}, fmt.Errorf("未知模型预设 %q", activePreset)
		}
	}

	defaultHost := s.defaultPlanHostLocked(req.ProjectID, req.HostID)
	hostPinned := req.HostID != ""
	previews := make(map[string]WorkflowPreviewTemplate, len(targetTpls))

	for tplID, tpl := range targetTpls {
		maxFix := tpl.MaxFixRounds
		if maxFix <= 0 {
			maxFix = 2
		}
		stages := make([]WorkflowPreviewStage, 0, len(tpl.Stages))
		for _, stTpl := range tpl.Stages {
			if stTpl.Role == "" {
				stages = append(stages, WorkflowPreviewStage{
					ID:            stTpl.ID,
					Label:         firstString(stTpl.Label, stTpl.ID),
					GateOnly:      true,
					HumanGate:     stTpl.HumanGate,
					FreezeTree:    stTpl.FreezeTree,
					SmokeCheck:    stTpl.SmokeCheck,
					ParallelGroup: stTpl.ParallelGroup,
					OptionalWhen:  stTpl.OptionalWhen,
				})
				continue
			}
			role, hasRole := lookupRole(agents, stTpl.Role)
			if !hasRole {
				stages = append(stages, WorkflowPreviewStage{
					ID:            stTpl.ID,
					Label:         firstString(stTpl.Label, stTpl.ID),
					Role:          stTpl.Role,
					Warning:       fmt.Sprintf("未定义岗位角色 %q", stTpl.Role),
					WarningLevel:  "warn",
					HumanGate:     stTpl.HumanGate,
					FreezeTree:    stTpl.FreezeTree,
					SmokeCheck:    stTpl.SmokeCheck,
					ParallelGroup: stTpl.ParallelGroup,
					OptionalWhen:  stTpl.OptionalWhen,
				})
				continue
			}
			st := WorkflowStage{
				ID:            stTpl.ID,
				Label:         firstString(stTpl.Label, stTpl.ID),
				Role:          stTpl.Role,
				Archetype:     defaults.NormalizeArchetype(role.Archetype),
				Surface:       firstString(role.Surface, "cli"),
				HostID:        req.HostID,
				FreezeTree:    stTpl.FreezeTree,
				SmokeCheck:    stTpl.SmokeCheck,
				ParallelGroup: stTpl.ParallelGroup,
				HumanGate:     stTpl.HumanGate,
				OptionalWhen:  stTpl.OptionalWhen,
			}
			_ = s.resolveStageBindingLocked(agents, activePreset, nil, &st, role, defaultHost, hostPinned, false)
			hostName := firstString(s.hosts[st.HostID].DisplayName, firstString(s.Config.Hosts[st.HostID].DisplayName, st.HostID))
			stages = append(stages, WorkflowPreviewStage{
				ID:            st.ID,
				Label:         st.Label,
				Role:          st.Role,
				Archetype:     st.Archetype,
				Surface:       st.Surface,
				HostID:        st.HostID,
				HostName:      hostName,
				Harness:       st.Harness,
				Driver:        st.Driver,
				ModelFamily:   st.ModelFamily,
				ModelID:       st.ModelID,
				ModelLabel:    st.ModelLabel,
				Reasoning:     st.Reasoning,
				ReasoningNote: st.ReasoningNote,
				Warning:       st.Warning,
				WarningLevel:  st.WarningLevel,
				Candidates:    st.Candidates,
				GateOnly:      false,
				HumanGate:     st.HumanGate,
				FreezeTree:    st.FreezeTree,
				SmokeCheck:    st.SmokeCheck,
				ParallelGroup: st.ParallelGroup,
				OptionalWhen:  st.OptionalWhen,
			})
		}
		previews[tplID] = WorkflowPreviewTemplate{
			ID:           tplID,
			Label:        firstString(tpl.Label, tplID),
			MaxFixRounds: maxFix,
			Stages:       stages,
		}
	}

	return WorkflowPreviewResponse{
		ActivePreset: activePreset,
		Templates:    previews,
	}, nil
}
