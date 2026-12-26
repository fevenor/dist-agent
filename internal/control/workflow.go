package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
)

// appendSessionID 把会话追加进流程的参与列表并去重；已有会话顺序保持不变。
func appendSessionID(ids []string, id string) []string {
	if id == "" {
		return ids
	}
	for _, existing := range ids {
		if existing == id {
			return ids
		}
	}
	return append(ids, id)
}

// StageCandidate 描述计划阶段缺失或需切换时给出的可选工具/模型候选建议。
type StageCandidate struct {
	HostID           string   `json:"host_id,omitempty"`
	Harness          string   `json:"harness"`
	Driver           string   `json:"driver,omitempty"`
	Surface          string   `json:"surface,omitempty"`
	ModelID          string   `json:"model_id,omitempty"`
	Label            string   `json:"label,omitempty"`
	ReasoningLevels  []string `json:"reasoning_levels,omitempty"`
	DefaultReasoning string   `json:"default_reasoning,omitempty"`
}

type WorkflowStage struct {
	AwaitingTerminal bool                 `json:"awaiting_terminal,omitempty" yaml:"-"`
	TerminalEvent    string               `json:"terminal_event,omitempty" yaml:"-"`
	TerminalAt       time.Time            `json:"terminal_at,omitzero" yaml:"-"`
	WaitReason       string               `json:"wait_reason,omitempty" yaml:"-"`
	WaitingSince     time.Time            `json:"waiting_since,omitzero" yaml:"-"`
	WaitTarget       string               `json:"wait_target,omitempty" yaml:"-"`
	TimeoutSec       int                  `json:"timeout_sec,omitempty" yaml:"timeout_sec,omitempty"`
	Role             string               `json:"role,omitempty" yaml:"role"`
	Archetype        string               `json:"archetype,omitempty" yaml:"archetype,omitempty"`
	Surface          string               `json:"surface,omitempty" yaml:"surface,omitempty"`
	HostID           string               `json:"host_id,omitempty" yaml:"host_id,omitempty"`
	Harness          string               `json:"harness,omitempty" yaml:"harness,omitempty"`
	Driver           string               `json:"driver,omitempty" yaml:"driver,omitempty"`
	ModelFamily      string               `json:"model_family,omitempty" yaml:"model_family,omitempty"`
	ModelID          string               `json:"model_id,omitempty" yaml:"model_id,omitempty"`
	ModelLabel       string               `json:"model_label,omitempty" yaml:"-"`
	Provider         string               `json:"provider,omitempty" yaml:"provider,omitempty"`
	Reasoning        string               `json:"reasoning,omitempty" yaml:"reasoning,omitempty"`
	ReasoningNote    string               `json:"reasoning_note,omitempty" yaml:"-"`
	Warning          string               `json:"warning,omitempty" yaml:"-"`
	WarningLevel     string               `json:"warning_level,omitempty" yaml:"-"`
	Candidates       []StageCandidate     `json:"candidates,omitempty" yaml:"-"`
	ParallelGroup    string               `json:"parallel_group,omitempty" yaml:"parallel_group,omitempty"`
	SmokeCheck       bool                 `json:"smoke_check,omitempty" yaml:"smoke_check,omitempty"`
	FreezeTree       bool                 `json:"freeze_tree,omitempty" yaml:"freeze_tree,omitempty"`
	HumanGate        string               `json:"human_gate,omitempty" yaml:"human_gate,omitempty"`
	OptionalWhen     string               `json:"optional_when,omitempty" yaml:"optional_when,omitempty"`
	PreTreeHash      string               `json:"pre_tree_hash,omitempty" yaml:"-"`
	FixRounds        int                  `json:"fix_rounds,omitempty" yaml:"-"`
	SmokeRetried     bool                 `json:"smoke_retried,omitempty" yaml:"-"`
	NodeOverrides    *defaults.SlotTarget `json:"node_overrides,omitempty" yaml:"-"`
	DispatchStatus   string               `json:"dispatch_status,omitempty" yaml:"-"`
	IgnitionPrompt   string               `json:"ignition_prompt,omitempty" yaml:"-"`
	DesktopTarget    map[string]any       `json:"desktop_target,omitempty" yaml:"-"`
	ChangedFiles     []string             `json:"changed_files,omitempty" yaml:"-"`
	ReturnToTriage   bool                 `json:"return_to_triage,omitempty" yaml:"-"`
	Decision         string               `json:"decision,omitempty" yaml:"decision"`
	Independent      bool                 `json:"independent,omitempty" yaml:"independent"`
	ReadOnly         bool                 `json:"read_only,omitempty" yaml:"read_only"`
	Freeze           bool                 `json:"freeze,omitempty" yaml:"freeze"`
	Prompt           string               `json:"prompt,omitempty" yaml:"prompt"`
	DispatchID       string               `json:"dispatch_id,omitempty" yaml:"-"`
	Verdict          string               `json:"verdict,omitempty" yaml:"-"`
	Result           string               `json:"result,omitempty" yaml:"-"`
	Attempts         int                  `json:"attempts,omitempty" yaml:"-"`
	ID               string               `json:"id" yaml:"id"`
	Label            string               `json:"label"`
	Status           string               `json:"status" yaml:"-"`
	Note             string               `json:"note,omitempty" yaml:"-"`
}

// RolePlan 保存流程建账时解析的角色有效执行配置（不含命令与凭据）。
type RolePlan struct {
	Selection     protocol.Selection `json:"selection"`
	Prefer        []string           `json:"prefer,omitempty"`
	Instructions  string             `json:"instructions,omitempty"`
	ReadOnly      bool               `json:"read_only,omitempty"`
	Isolation     string             `json:"isolation,omitempty"`
	TimeoutSec    int                `json:"timeout_sec,omitempty"`
	Skills        []string           `json:"skills,omitempty"`
	MCP           []string           `json:"mcp,omitempty"`
	ProjectSkills *bool              `json:"project_skills,omitempty"`
}

// StagePlan 记录阶段快照引用。
type StagePlan struct {
	RoleKey     string `json:"role_key,omitempty"`
	TimeoutSec  int    `json:"timeout_sec,omitempty"`
	ReadOnly    bool   `json:"read_only,omitempty"`
	Freeze      bool   `json:"freeze,omitempty"`
	Independent bool   `json:"independent,omitempty"`
}

// WorkflowPlan 是写入流程 JSON 的版本化执行计划快照（R01）。
type WorkflowPlan struct {
	Version        int                  `json:"version"`
	ConfigRevision string               `json:"config_revision,omitempty"`
	EffectiveHash  string               `json:"effective_hash,omitempty"`
	Roles          map[string]RolePlan  `json:"roles,omitempty"`
	Stages         map[string]StagePlan `json:"stages,omitempty"`
}

type LevelChange struct {
	From   string    `json:"from"`
	To     string    `json:"to"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}
type Workflow struct {
	PlanVersion   int                 `json:"plan_version,omitempty"`
	Revision      int                 `json:"revision,omitempty"`
	Plan          *WorkflowPlan       `json:"plan,omitempty"`
	Template      string              `json:"template,omitempty"`
	Mode          string              `json:"mode,omitempty"`
	ActivePreset  string              `json:"active_preset,omitempty"`
	MaxFixRounds  int                 `json:"max_fix_rounds,omitempty"`
	FixRounds     int                 `json:"fix_rounds,omitempty"`
	EscalatedTo   string              `json:"escalated_to,omitempty"`
	EscalatedFrom string              `json:"escalated_from,omitempty"`
	CircuitBroken bool                `json:"circuit_broken,omitempty"`
	PriorSummary  string              `json:"prior_summary,omitempty"`
	Input         *WorkflowInput      `json:"input,omitempty"`
	Candidate     *protocol.Candidate `json:"candidate,omitempty"`
	DecisionOwner string              `json:"decision_owner,omitempty"`
	CatalogHash   string              `json:"catalog_hash,omitempty"`
	WorkflowID    string              `json:"workflow_id"`
	ProjectID     string              `json:"project_id"`
	SessionID     string              `json:"session_id"`
	SessionIDs    []string            `json:"session_ids,omitempty"` // 参与过流程的全部会话（含首建会话）；跨会话接力时追加。
	Title         string              `json:"title"`
	Level         string              `json:"level"`
	LevelReason   string              `json:"level_reason"`
	LevelHistory  []LevelChange       `json:"level_history"`
	CurrentStage  string              `json:"current_stage"`
	Status        string              `json:"status"`
	Stages        []WorkflowStage     `json:"stages"`
	CreatedAt     time.Time           `json:"created_at"`
	UpdatedAt     time.Time           `json:"updated_at"`
}
type WorkflowRequest struct {
	Template    string         `json:"template,omitempty"`
	Input       *WorkflowInput `json:"input,omitempty"`
	DispatchID  string         `json:"dispatch_id,omitempty"`
	RetryFrom   string         `json:"retry_from,omitempty"`
	Decision    string         `json:"decision,omitempty"`
	Action      string         `json:"action"`
	WorkflowID  string         `json:"workflow_id"`
	ProjectID   string         `json:"project_id"`
	SessionID   string         `json:"session_id"`
	Title       string         `json:"title"`
	Level       string         `json:"level"`
	Reason      string         `json:"reason"`
	StageID     string         `json:"stage_id"`
	StageStatus string         `json:"stage_status"`
	Note        string         `json:"note"`
}

func stageTemplate(level string) ([]WorkflowStage, error) {
	ids := []string{"intake", "implement", "deliver"}
	switch level {
	case "L1":
	case "L2":
		ids = []string{"intake", "detail_design", "implement", "freeze_smoke", "verify", "deliver"}
	case "L3":
		ids = []string{"intake", "outline", "ui_design", "detail_design", "implement", "freeze_smoke", "verify", "deliver"}
	default:
		return nil, errors.New("level 必须为 L1/L2/L3")
	}
	labels := map[string]string{"intake": "明确需求", "outline": "概要评估", "ui_design": "界面设计", "detail_design": "确认方案", "implement": "开发实现", "freeze_smoke": "锁定自检", "verify": "独立审查", "deliver": "交付验收"}
	if level == "L3" {
		labels["detail_design"] = "详细设计与提案"
		labels["implement"] = "分段实施"
		labels["verify"] = "独立审查与走查"
		labels["deliver"] = "验收交付"
	}
	out := []WorkflowStage{}
	for _, id := range ids {
		out = append(out, WorkflowStage{ID: id, Label: labels[id], Status: "pending"})
	}
	return out, nil
}
func (s *Control) loadWorkflows() error {
	files, err := filepath.Glob(filepath.Join(s.Home, "workflows", "*.json"))
	if err != nil {
		return err
	}
	if s.corruptedWorkflows == nil {
		s.corruptedWorkflows = map[string]string{}
	}
	for _, name := range files {
		base := strings.TrimSuffix(filepath.Base(name), ".json")
		b, err := os.ReadFile(name)
		if err != nil {
			// 真实 I/O 故障单独向上返回。
			return err
		}
		var f Workflow
		if err = json.Unmarshal(b, &f); err != nil {
			// R08：单条坏 JSON 隔离并显式告警，保留编号防止同名重建，不阻断 Control 启动。
			s.corruptedWorkflows[base] = fmt.Sprintf("损坏的流程 JSON (%s): %v", filepath.Base(name), err)
			continue
		}
		if !defaults.ValidID(f.WorkflowID) || filepath.Base(name) != f.WorkflowID+".json" {
			s.corruptedWorkflows[base] = fmt.Sprintf("损坏的流程编号 (%s)", filepath.Base(name))
			continue
		}
		if f.Mode == "automatic" && (f.Status == "active" || f.Status == "running") && f.CurrentStage == "" && len(f.Stages) > 0 {
			allDone := true
			for _, stage := range f.Stages {
				if stage.Status != "done" && stage.Status != "skipped" {
					allDone = false
					break
				}
			}
			if allDone {
				f.Status = "completed"
				f.UpdatedAt = time.Now().UTC()
				if err := worker.WriteJSON(name, f); err != nil {
					return fmt.Errorf("写回已完成流程 %s 失败: %w", f.WorkflowID, err)
				}
			}
		}
		switch f.Status {
		case "active", "plan_draft", "running", "waiting_user", "waiting_triage", "blocked", "paused":
		default:
			continue
		}
		// 旧版台账没有 session_ids：加载时把首建会话补到参与列表首位，保持去重与原有顺序。
		ids := appendSessionID(nil, f.SessionID)
		for _, id := range f.SessionIDs {
			ids = appendSessionID(ids, id)
		}
		f.SessionIDs = ids
		s.workflows[f.WorkflowID] = f
	}
	return s.cleanupWorkflowArchive(time.Now())
}
func (s *Control) Workflow(q WorkflowRequest) (Workflow, error) {
	if q.Action == "start" || q.Action == "continue" || q.Action == "retry" {
		return s.decide(q, false)
	}
	// R03：close 与调度器同锁（flowMu），防止与派单产生竞争。
	if q.Action == "close" {
		s.flowMu.Lock()
		defer s.flowMu.Unlock()
	}
	s.activityMu.Lock()
	s.mu.Lock()
	f, err := s.workflowLocked(q)
	s.mu.Unlock()
	s.activityMu.Unlock()
	if err == nil && q.Action == "close" {
		err = s.cleanupWorkflowArchive(time.Now())
		if err == nil {
			s.mu.Lock()
			_, mapped := s.projects[f.ProjectID]
			primaryHost := s.projectLocked(f.ProjectID).PrimaryHost
			s.mu.Unlock()
			if mapped && primaryHost != "control-local" {
				_, err = s.CleanAnchorTmp(s.Home, s.Project(f.ProjectID).RelPath, f.WorkflowID, false)
			}
		}
	}
	return f, err
}
func (s *Control) workflowLocked(q WorkflowRequest) (Workflow, error) {
	var f Workflow
	if q.WorkflowID == "" && q.Action == "init" {
		q.WorkflowID = "wf-" + protocol.ID()
	}
	if !defaults.ValidID(q.WorkflowID) {
		return f, errors.New("需要合法 workflow_id")
	}
	now := time.Now().UTC()
	if q.Action == "init" {
		if _, ok := s.workflows[q.WorkflowID]; ok {
			return f, errors.New("workflow_id 已存在")
		}
		if _, bad := s.corruptedWorkflows[q.WorkflowID]; bad {
			return f, errors.New("workflow_id 对应损坏的磁盘台账，禁止覆盖重建")
		}
		if _, err := os.Stat(filepath.Join(s.Home, "workflows", "archive", q.WorkflowID+".json")); err == nil {
			return f, errors.New("workflow_id 已归档")
		}
		if !defaults.ValidID(q.ProjectID) || q.Title == "" || q.Reason == "" {
			return f, errors.New("init 需要 project_id、title 与 reason")
		}
		// 流程台账只服务已登记的跨机项目，避免纯本地工作区误入跨机协作流程。
		if !s.isCrossHostProjectLocked(q.ProjectID) {
			if ids := s.crossHostProjectIDsLocked(); len(ids) > 0 {
				return f, fmt.Errorf("dist_workflow 仅允许已登记的跨机项目；可用项目：%s", strings.Join(ids, "、"))
			}
			return f, errors.New("dist_workflow 仅允许已登记的跨机项目；当前没有已登记的跨机项目，请先在面板挂载跨机工作区")
		}
		var stages []WorkflowStage
		var def Template
		var err error
		if q.Template == "" && q.Level == "" {
			q.Template = s.projects[q.ProjectID].Workflow
		}
		if q.Template != "" {
			if def, err = s.lookupTemplate(q.Template); err != nil {
				return f, err
			}
			stages = append(stages, def.Stages...)
			if q.Level == "" {
				q.Level = def.Label
			}
			for i := range stages {
				stages[i].Status = "pending"
			}
		} else {
			stages, err = stageTemplate(q.Level)
			if err != nil {
				return f, err
			}
		}
		f = Workflow{WorkflowID: q.WorkflowID, ProjectID: q.ProjectID, SessionID: q.SessionID, SessionIDs: appendSessionID(nil, q.SessionID), Title: q.Title, Level: q.Level, LevelReason: q.Reason, LevelHistory: []LevelChange{}, CurrentStage: "intake", Status: "active", Stages: stages, CreatedAt: now}
		f.Template, f.Mode = q.Template, def.Mode
		if def.Mode == "automatic" {
			if q.Input == nil || strings.TrimSpace(q.Input.Prompt) == "" || len(q.Input.Prompt) > 32<<10 {
				return f, errors.New("自动流程需要 input.prompt，最多 32 KiB")
			}
			f.Input = q.Input
			f.DecisionOwner = q.SessionID
			f.CatalogHash, err = s.flowCatalogHash()
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return f, err
			}
			if plan, perr := s.buildWorkflowPlan(f); perr == nil {
				f.Plan = plan
			}
			f.Revision = 1
		} else {
			f.Stages[0].Status = "in_progress"
		}
	} else {
		old, ok := s.workflows[q.WorkflowID]
		if !ok {
			return f, errors.New("未知或已关闭流程")
		}
		if old.Mode == "automatic" {
			if q.Action != "close" {
				return old, errors.New("自动流程使用 start、continue、retry，不能手工跳过阶段")
			}
			// R03：未分配派单且无在途时允许撤销 queued；已发出须走取消与对账。
			for _, st := range old.Stages {
				if st.Status == "running" || st.Status == "dispatching" || st.Status == "needs_ignition" || (st.Status == "queued" && st.DispatchID != "") {
					return old, errors.New("请先处理在途派单")
				}
			}
			for _, task := range s.tasks {
				if task.Request.WorkflowID == old.WorkflowID && !protocol.IsTerminal(task.Event.Event) {
					return old, errors.New("请先处理在途及等待输入的派单")
				}
			}
			for _, st := range old.Stages {
				if st.AwaitingTerminal && st.TerminalEvent == "" {
					if t, exists := s.tasks[st.DispatchID]; !exists || !protocol.IsTerminal(t.Event.Event) {
						return old, errors.New("原派单尚未确认终态，请先对账")
					}
				}
			}
			if old.CurrentStage != "" && old.Status != "plan_draft" && old.Status != "completed" && old.Status != "escalated" && strings.TrimSpace(q.Note) == "" {
				return old, errors.New("提前关闭须填写原因，关闭不表示通过验收")
			}
		}
		if old.Template != "" && q.Action == "reclassify" {
			return old, errors.New("自定义模板不使用固定分级，请新建流程")
		}
		f = old
		f.Stages = append([]WorkflowStage{}, old.Stages...)
		f.LevelHistory = append([]LevelChange{}, old.LevelHistory...)
		f.SessionIDs = append([]string{}, old.SessionIDs...)
		switch q.Action {
		case "advance":
			switch q.StageStatus {
			case "pending", "in_progress", "waiting_user", "done", "skipped":
			default:
				return f, errors.New("非法 stage_status")
			}
			if q.StageStatus == "skipped" && q.Note == "" {
				return f, errors.New("跳过阶段必须填写 note")
			}
			found := false
			for i := range f.Stages {
				if f.Stages[i].ID == q.StageID {
					f.Stages[i].Status = q.StageStatus
					f.Stages[i].Note = q.Note
					found = true
				}
			}
			if !found {
				return f, errors.New("未知 stage_id")
			}
			// 跨会话接力推进时登记参与会话；首建会话保持首位不变。
			f.SessionIDs = appendSessionID(f.SessionIDs, q.SessionID)
		case "reclassify":
			if q.Reason == "" {
				return f, errors.New("调级需要 reason")
			}
			stages, err := stageTemplate(q.Level)
			if err != nil {
				return f, err
			}
			seen := map[string]bool{}
			for i := range stages {
				seen[stages[i].ID] = true
				for _, old := range f.Stages {
					if old.ID == stages[i].ID {
						stages[i].Status, stages[i].Note = old.Status, old.Note
					}
				}
			}
			// 降级时仍保留已执行或待用户确认阶段的证据，按原阶段顺序插入。
			all, _ := stageTemplate("L3")
			merged := []WorkflowStage{}
			for _, slot := range all {
				for _, stage := range stages {
					if stage.ID == slot.ID {
						merged = append(merged, stage)
					}
				}
				if !seen[slot.ID] {
					for _, old := range f.Stages {
						if old.ID == slot.ID && old.Status != "pending" {
							merged = append(merged, old)
						}
					}
				}
			}
			if f.Level != q.Level {
				f.LevelHistory = append(f.LevelHistory, LevelChange{From: f.Level, To: q.Level, Reason: q.Reason, At: now})
			}
			f.Level, f.LevelReason, f.Stages = q.Level, q.Reason, merged
			// 老流程延续新阶段需求时可更新目标名称；接力会话同样登记。
			if q.Title != "" {
				f.Title = q.Title
			}
			f.SessionIDs = appendSessionID(f.SessionIDs, q.SessionID)
		case "close":
			if f.Mode == "automatic" {
				if f.current() != nil && strings.TrimSpace(q.Note) != "" {
					f.current().Note = worker.BoundedText(q.Note, 2048)
				}
				for i := range f.Stages {
					if f.Stages[i].Status == "queued" && f.Stages[i].DispatchID == "" {
						f.Stages[i].Status = "cancelled"
						f.Stages[i].WaitReason = ""
					}
				}
			}
			f.Status = "closed"
		default:
			return f, errors.New("action 必须为 init/advance/reclassify/close")
		}
	}
	if q.Action != "close" {
		f.CurrentStage = ""
		if q.Action == "advance" && (q.StageStatus == "in_progress" || q.StageStatus == "waiting_user") {
			// 刚推进到的活跃阶段优先，避免更早的 waiting_user 阶段掩盖当前进度。
			f.CurrentStage = q.StageID
		} else {
			// 兜底依次选取进行中、待用户确认、待开始的阶段。
			for _, status := range []string{"in_progress", "waiting_user", "pending"} {
				for _, stage := range f.Stages {
					if stage.Status == status {
						f.CurrentStage = stage.ID
						break
					}
				}
				if f.CurrentStage != "" {
					break
				}
			}
		}
	}
	f.UpdatedAt = now
	path := filepath.Join(s.Home, "workflows", f.WorkflowID+".json")
	if q.Action == "close" {
		if err := worker.WriteJSON(filepath.Join(s.Home, "workflows", "archive", f.WorkflowID+".json"), f); err != nil {
			return f, err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return f, err
		}
		delete(s.workflows, f.WorkflowID)
	} else {
		if err := worker.WriteJSON(path, f); err != nil {
			return f, err
		}
		s.workflows[f.WorkflowID] = f
	}
	return f, nil
}

// compactArchivedFlow 在 compactFlow 的基础上进一步裁剪已归档流程：去掉计划快照、候选列表与内容定格信息，
// 只保留侧边栏「最近工作流」需要展示的字段（每个阶段的结论摘要仍截断保留）。
func compactArchivedFlow(f Workflow) Workflow {
	f = compactFlow(f)
	f.Plan = nil
	f.Candidate = nil
	f.CatalogHash = ""
	f.LevelHistory = nil
	for i := range f.Stages {
		f.Stages[i].Candidates = nil
		f.Stages[i].NodeOverrides = nil
		f.Stages[i].DesktopTarget = nil
		f.Stages[i].IgnitionPrompt = ""
		f.Stages[i].PreTreeHash = ""
	}
	return f
}

// loadRecentWorkflows 只读加载已归档流程（workflows/archive/*.json）供侧边栏展示：
// 解析失败的文件直接跳过，按更新时间倒序，并遵守归档保留上限（最多 ArchiveMaxCount 条且不超过 ArchiveMaxAge）。
func (s *Control) loadRecentWorkflows(now time.Time) []Workflow {
	out := []Workflow{}
	entries, err := os.ReadDir(filepath.Join(s.Home, "workflows", "archive"))
	if err != nil {
		return out
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.Home, "workflows", "archive", entry.Name()))
		if err != nil {
			continue
		}
		var f Workflow
		if json.Unmarshal(b, &f) != nil || f.WorkflowID == "" {
			continue
		}
		updated := f.UpdatedAt
		if updated.IsZero() {
			if info, infoErr := entry.Info(); infoErr == nil {
				updated = info.ModTime()
			}
		}
		if !updated.IsZero() && now.Sub(updated) > defaults.ArchiveMaxAge {
			continue
		}
		out = append(out, compactArchivedFlow(f))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	if len(out) > defaults.ArchiveMaxCount {
		out = out[:defaults.ArchiveMaxCount]
	}
	return out
}

func (s *Control) cleanupWorkflowArchive(now time.Time) error {
	dir := filepath.Join(s.Home, "workflows", "archive")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var files []os.FileInfo
	for _, entry := range entries {
		if !entry.IsDir() && filepath.Ext(entry.Name()) == ".json" {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			files = append(files, info)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().After(files[j].ModTime()) })
	for i, f := range files {
		if i >= defaults.ArchiveMaxCount || now.Sub(f.ModTime()) > defaults.ArchiveMaxAge {
			if err = os.Remove(filepath.Join(dir, f.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}
