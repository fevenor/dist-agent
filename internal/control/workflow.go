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

type WorkflowStage struct {
	AwaitingTerminal bool   `json:"awaiting_terminal,omitempty" yaml:"-"`
	Role             string `json:"role,omitempty" yaml:"role"`
	Decision         string `json:"decision,omitempty" yaml:"decision"`
	Independent      bool   `json:"independent,omitempty" yaml:"independent"`
	ReadOnly         bool   `json:"read_only,omitempty" yaml:"read_only"`
	Freeze           bool   `json:"freeze,omitempty" yaml:"freeze"`
	Prompt           string `json:"prompt,omitempty" yaml:"prompt"`
	DispatchID       string `json:"dispatch_id,omitempty" yaml:"-"`
	Verdict          string `json:"verdict,omitempty" yaml:"-"`
	Result           string `json:"result,omitempty" yaml:"-"`
	Attempts         int    `json:"attempts,omitempty" yaml:"-"`
	ID               string `json:"id" yaml:"id"`
	Label            string `json:"label"`
	Status           string `json:"status" yaml:"-"`
	Note             string `json:"note,omitempty" yaml:"-"`
}
type LevelChange struct {
	From   string    `json:"from"`
	To     string    `json:"to"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}
type Workflow struct {
	Template      string              `json:"template,omitempty"`
	Mode          string              `json:"mode,omitempty"`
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
	for _, name := range files {
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		var f Workflow
		if err = json.Unmarshal(b, &f); err != nil {
			return err
		}
		if !defaults.ValidID(f.WorkflowID) || filepath.Base(name) != f.WorkflowID+".json" {
			return errors.New("损坏的流程编号")
		}
		if f.Status != "active" {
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
			s.mu.Unlock()
			if mapped {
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
			if err != nil {
				return f, err
			}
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
			if st := old.current(); st != nil && (st.Status == "running" || st.Status == "queued" || st.Status == "dispatching") {
				return old, errors.New("请先处理在途派单")
			}
			for _, task := range s.tasks {
				if task.Request.WorkflowID == old.WorkflowID && !protocol.IsTerminal(task.Event.Event) {
					return old, errors.New("请先处理在途及等待输入的派单")
				}
			}
			if st := old.current(); st != nil && st.AwaitingTerminal && !protocol.IsTerminal(s.tasks[st.DispatchID].Event.Event) {
				return old, errors.New("原派单尚未确认终态，请先对账")
			}
			if old.CurrentStage != "" && strings.TrimSpace(q.Note) == "" {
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
			if f.Mode == "automatic" && f.current() != nil {
				f.current().Note = worker.BoundedText(q.Note, 2048)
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
