package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
)

// relaySession 登记参与流程的会话（去重、保持顺序）并切换决策所有者；流程尚无首建会话时由首个接力会话补位。
func relaySession(f *Workflow, sessionID string) {
	if sessionID == "" {
		return
	}
	f.SessionIDs = appendSessionID(slices.Clone(f.SessionIDs), sessionID)
	if f.SessionID == "" {
		f.SessionID = sessionID
	}
	f.DecisionOwner = sessionID
}

// isWorkflowOpenStatus 判定已启动且尚未结案的流程：这类流程仍持有工作区写入权与 tmp/ 目录所有权。
func isWorkflowOpenStatus(status string) bool {
	return status == "running" || status == "waiting_user" || status == "waiting_triage" || status == "paused"
}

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

// WorkflowStage 是流程台账里的单个阶段：计划绑定（岗位、主机、工具、模型）、派单事实与结论。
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
	FixRounds        int                  `json:"fix_rounds,omitempty" yaml:"-"`
	SmokeRetried     bool                 `json:"smoke_retried,omitempty" yaml:"-"`
	TimeoutResumes   int                  `json:"timeout_resumes,omitempty" yaml:"-"`
	ResumeSameStage  bool                 `json:"resume_same_stage,omitempty" yaml:"-"`
	NodeOverrides    *defaults.SlotTarget `json:"node_overrides,omitempty" yaml:"-"`
	DispatchStatus   string               `json:"dispatch_status,omitempty" yaml:"-"`
	IgnitionPrompt   string               `json:"ignition_prompt,omitempty" yaml:"-"`
	DesktopTarget    map[string]any       `json:"desktop_target,omitempty" yaml:"-"`
	ChangedFiles     []string             `json:"changed_files,omitempty" yaml:"-"`
	ReturnToTriage   bool                 `json:"return_to_triage,omitempty" yaml:"-"`
	Independent      bool                 `json:"independent,omitempty" yaml:"independent"`
	ReadOnly         bool                 `json:"read_only,omitempty" yaml:"read_only"`
	Prompt           string               `json:"prompt,omitempty" yaml:"prompt"`
	DispatchID       string               `json:"dispatch_id,omitempty" yaml:"-"`
	SessionID        string               `json:"session_id,omitempty" yaml:"-"`
	LastSessionID    string               `json:"last_session_id,omitempty" yaml:"-"`
	LastSessionKey   string               `json:"last_session_key,omitempty" yaml:"-"`
	ArtifactPath     string               `json:"artifact_path,omitempty" yaml:"-"`
	Verdict          string               `json:"verdict,omitempty" yaml:"-"`
	Result           string               `json:"result,omitempty" yaml:"-"`
	Attempts         int                  `json:"attempts,omitempty" yaml:"-"`
	ID               string               `json:"id" yaml:"id"`
	Label            string               `json:"label"`
	Status           string               `json:"status" yaml:"-"`
	Note             string               `json:"note,omitempty" yaml:"-"`
}

type EscalationRecord struct {
	From   string    `json:"from"`
	To     string    `json:"to"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}
type Workflow struct {
	Revision      int                 `json:"revision,omitempty"`
	Template      string              `json:"template,omitempty"`
	TemplateLabel string              `json:"template_label,omitempty"`
	ActivePreset  string              `json:"active_preset,omitempty"`
	MaxFixRounds  int                 `json:"max_fix_rounds,omitempty"`
	FixRounds     int                 `json:"fix_rounds,omitempty"`
	EscalatedTo   string              `json:"escalated_to,omitempty"`
	EscalatedFrom string              `json:"escalated_from,omitempty"`
	CircuitBroken bool                `json:"circuit_broken,omitempty"`
	PriorSummary  string              `json:"prior_summary,omitempty"`
	Reason        string              `json:"reason,omitempty"`
	Escalations   []EscalationRecord  `json:"escalations,omitempty"`
	Input         *WorkflowInput      `json:"input,omitempty"`
	Candidate     *protocol.Candidate `json:"candidate,omitempty"`
	DecisionOwner string              `json:"decision_owner,omitempty"`
	WorkflowID    string              `json:"workflow_id"`
	ProjectID     string              `json:"project_id"`
	SessionID     string              `json:"session_id"`
	SessionIDs    []string            `json:"session_ids,omitempty"` // 参与过流程的全部会话（含首建会话）；跨会话接力时追加。
	Title         string              `json:"title"`
	CurrentStage  string              `json:"current_stage"`
	Status        string              `json:"status"`
	Stages        []WorkflowStage     `json:"stages"`
	CreatedAt     time.Time           `json:"created_at"`
	UpdatedAt     time.Time           `json:"updated_at"`
}

// WorkflowRequest 是流程启动、人工拍板与关闭接口的共用入参。
type WorkflowRequest struct {
	WorkflowID string `json:"workflow_id"`
	SessionID  string `json:"session_id"`
	StageID    string `json:"stage_id"`
	Decision   string `json:"decision,omitempty"` // approve | reject | skip | pause
	RetryFrom  string `json:"retry_from,omitempty"`
	Note       string `json:"note"`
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
		if isWorkflowOpenStatus(f.Status) && f.CurrentStage == "" && len(f.Stages) > 0 {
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
					return fmt.Errorf("写回已完成流程 %w", err)
				}
			}
		}
		switch f.Status {
		case "plan_draft", "running", "waiting_user", "waiting_triage", "paused":
		default:
			continue
		}
		// 台账没有 session_ids 时：加载时把首建会话补到参与列表首位，保持去重与原有顺序。
		ids := appendSessionID(nil, f.SessionID)
		for _, id := range f.SessionIDs {
			ids = appendSessionID(ids, id)
		}
		f.SessionIDs = ids
		s.workflows[f.WorkflowID] = f
	}
	return s.cleanupWorkflowArchive(time.Now())
}

// CloseWorkflow 关闭并归档流程：在途派单必须先处理，提前关闭须写明原因；结案后触发 tmp/ 清理与归档裁剪。
func (s *Control) CloseWorkflow(ctx context.Context, q WorkflowRequest) (Workflow, error) {
	// R03：close 与调度器同锁（flowMu），防止与派单产生竞争。
	s.flowMu.Lock()
	defer s.flowMu.Unlock()
	s.activityMu.Lock()
	s.mu.Lock()
	f, err := s.closeWorkflowLocked(q)
	s.mu.Unlock()
	s.activityMu.Unlock()
	if err != nil {
		return f, err
	}
	err = s.cleanupWorkflowArchive(time.Now())
	if err != nil {
		return f, err
	}
	s.mu.Lock()
	_, mapped := s.projects[f.ProjectID]
	primaryHost := s.projectLocked(f.ProjectID).PrimaryHost
	s.mu.Unlock()
	if mapped && primaryHost != "control-local" {
		_, err = s.CleanAnchorTmp(s.Home, s.Project(f.ProjectID).RelPath, f.WorkflowID, false)
	}
	return f, err
}

func (s *Control) closeWorkflowLocked(q WorkflowRequest) (Workflow, error) {
	var f Workflow
	if !defaults.ValidID(q.WorkflowID) {
		return f, errors.New("需要合法 workflow_id")
	}
	old, ok := s.workflows[q.WorkflowID]
	if !ok {
		return f, errors.New("未知或已关闭流程")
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
	if old.CurrentStage != "" && isWorkflowOpenStatus(old.Status) && strings.TrimSpace(q.Note) == "" {
		return old, errors.New("提前关闭须填写原因，关闭不表示通过验收")
	}
	f = old
	f.Stages = append([]WorkflowStage{}, old.Stages...)
	f.Escalations = append([]EscalationRecord{}, old.Escalations...)
	f.SessionIDs = append([]string{}, old.SessionIDs...)
	if f.current() != nil && strings.TrimSpace(q.Note) != "" {
		f.current().Note = worker.BoundedText(q.Note, 2048)
	}
	for i := range f.Stages {
		if f.Stages[i].Status == "queued" && f.Stages[i].DispatchID == "" {
			f.Stages[i].Status = "cancelled"
			f.Stages[i].WaitReason = ""
		}
	}
	f.Status = "closed"
	f.UpdatedAt = time.Now().UTC()
	path := filepath.Join(s.Home, "workflows", f.WorkflowID+".json")
	if err := worker.WriteJSON(filepath.Join(s.Home, "workflows", "archive", f.WorkflowID+".json"), f); err != nil {
		return f, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return f, err
	}
	// 阶段完整报告随流程一起归档，之后由同一套 30 条 / 7 天规则清理。
	if err := moveArtifactDir(s.Home, f.WorkflowID); err != nil {
		return f, err
	}
	delete(s.workflows, f.WorkflowID)
	return f, nil
}

// compactArchivedFlow 在 compactFlow 的基础上进一步裁剪已归档流程：去掉候选列表与内容定格信息，
// 只保留侧边栏「最近工作流」需要展示的字段（每个阶段的结论摘要仍截断保留）。
func compactArchivedFlow(f Workflow) Workflow {
	f = compactFlow(f)
	f.Escalations = nil
	for i := range f.Stages {
		f.Stages[i].Candidates = nil
		f.Stages[i].NodeOverrides = nil
		f.Stages[i].DesktopTarget = nil
		f.Stages[i].IgnitionPrompt = ""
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

// cleanupWorkflowArchive 按最多 ArchiveMaxCount 条且不超过 ArchiveMaxAge 裁剪 workflows/archive/，
// 被裁剪流程对应的阶段报告目录（archive/<workflow_id>/）一并删除，不留孤儿目录。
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
	kept := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		files = append(files, info)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().After(files[j].ModTime()) })
	for i, f := range files {
		if i >= defaults.ArchiveMaxCount || now.Sub(f.ModTime()) > defaults.ArchiveMaxAge {
			if err = os.Remove(filepath.Join(dir, f.Name())); err != nil {
				return err
			}
			continue
		}
		kept[strings.TrimSuffix(f.Name(), ".json")] = true
	}
	for _, entry := range entries {
		if !entry.IsDir() || !defaults.ValidID(entry.Name()) || kept[entry.Name()] {
			continue
		}
		// 归档流程已裁剪：连同其阶段报告目录一起删除，严禁堆积。
		if err = os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}
