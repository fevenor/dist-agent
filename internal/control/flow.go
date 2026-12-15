package control

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
)

type WorkflowInput struct {
	Prompt     string                        `json:"prompt"`
	References []string                      `json:"references,omitempty"`
	Overrides  map[string]protocol.Selection `json:"overrides,omitempty"`
	Scope      protocol.VCSAndScope          `json:"vcs_and_scope,omitempty"`
	TimeoutSec int                           `json:"timeout_sec,omitempty"`
}
type Template struct {
	Label  string          `json:"label" yaml:"label"`
	Mode   string          `json:"mode" yaml:"mode"`
	Stages []WorkflowStage `json:"stages" yaml:"stages"`
}

func (s *Control) templates() (map[string]Template, error) {
	var file struct {
		Workflows map[string]Template `yaml:"workflows"`
	}
	if err := defaults.ReadOptional(s.Home, "workflows.yaml", &file); err != nil {
		return nil, err
	}
	for name, t := range file.Workflows {
		if t.Label == "" {
			t.Label = name
		}
		if t.Mode == "" {
			t.Mode = "manual"
		}
		if !defaults.ValidID(name) || !slices.Contains([]string{"automatic", "manual"}, t.Mode) || len(t.Stages) == 0 || len(t.Stages) > 32 {
			return nil, fmt.Errorf("流程 %q 的名称、模式或阶段数无效", name)
		}
		ids := map[string]bool{}
		for i := range t.Stages {
			st := &t.Stages[i]
			if st.Label == "" {
				st.Label = st.ID
			}
			if st.Decision == "" {
				st.Decision = "orchestrator"
			}
			if !defaults.ValidID(st.ID) || ids[st.ID] || !slices.Contains([]string{"auto", "orchestrator", "user"}, st.Decision) || len(st.Prompt) > 8192 {
				return nil, fmt.Errorf("流程 %s 的阶段 %q 配置错误", name, st.ID)
			}
			ids[st.ID] = true
			if t.Mode == "automatic" {
				if st.Role == "" {
					if i == 0 || st.Decision == "auto" || st.Freeze {
						return nil, fmt.Errorf("流程 %s 中的 %s 需要角色", name, st.ID)
					}
				} else if !defaults.ValidID(st.Role) {
					return nil, fmt.Errorf("非法角色 %s", st.Role)
				}
				if st.Independent || st.Freeze {
					st.ReadOnly = true
				}
			}
		}
		file.Workflows[name] = t
	}
	return file.Workflows, nil
}
func (s *Control) lookupTemplate(id string) (Template, error) {
	templates, err := s.templates()
	if err != nil {
		return Template{}, err
	}
	def, ok := templates[id]
	if !ok {
		return def, fmt.Errorf("未知工作流 %s", id)
	}
	return def, nil
}
func (s *Control) flowCatalogHash() (string, error) {
	b, err := os.ReadFile(filepath.Join(s.Home, "agents.yaml"))
	if err != nil {
		return "", err
	}
	return Hash(b), nil
}

func (f *Workflow) current() *WorkflowStage {
	for i := range f.Stages {
		if f.Stages[i].ID == f.CurrentStage {
			return &f.Stages[i]
		}
	}
	return nil
}
func (f *Workflow) next() {
	st := f.current()
	st.Status = "done"
	for i := range f.Stages {
		n := &f.Stages[i]
		if n.Status != "pending" {
			continue
		}
		f.CurrentStage = n.ID
		if n.Role == "" {
			n.DispatchID = st.DispatchID
			n.Status = "waiting_" + n.Decision
			n.Result = st.Result
			n.Verdict = st.Verdict
		} else {
			n.Status = "queued"
		}
		return
	}
	f.CurrentStage = ""
}

func (s *Control) saveFlowLocked(f *Workflow) error {
	f.UpdatedAt = time.Now().UTC()
	if err := worker.WriteJSON(filepath.Join(s.Home, "workflows", f.WorkflowID+".json"), f); err != nil {
		return err
	}
	s.workflows[f.WorkflowID] = *f
	s.notifyWaitersLocked()
	if st := f.current(); st != nil && st.Status == "queued" {
		select {
		case s.flowWake <- struct{}{}:
		default:
		}
	}
	return nil
}

func (s *Control) decide(q WorkflowRequest, user bool) (Workflow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.workflows[q.WorkflowID]
	if !ok || f.Mode != "automatic" || f.Input == nil {
		return f, errors.New("需要活跃的自动流程")
	}
	if q.ProjectID != "" && q.ProjectID != f.ProjectID {
		return f, errors.New("流程项目不符")
	}
	f.Stages = slices.Clone(f.Stages)
	st := f.current()
	if st == nil || q.StageID != st.ID {
		return f, errors.New("当前阶段已变化，请重新核对")
	}
	if q.Action != "start" && (q.DispatchID != st.DispatchID || strings.TrimSpace(q.Note) == "") {
		return f, errors.New("必须核对当前 dispatch_id 并填写决定理由")
	}
	if q.SessionID != "" {
		f.SessionIDs = appendSessionID(slices.Clone(f.SessionIDs), q.SessionID)
		f.DecisionOwner = q.SessionID
	}
	switch q.Action {
	case "start":
		if st.Status != "pending" || st != &f.Stages[0] {
			return f, errors.New("流程已启动")
		}
		if err := s.validateInputLocked(f); err != nil {
			return f, err
		}
		st.Status = "queued"
	case "continue", "approve":
		if user && st.Status != "waiting_user" || !user && st.Status != "waiting_orchestrator" {
			return f, errors.New("人工确认只能由用户操作，异常结果需要返工或结案")
		}
		st.Note = worker.BoundedText(q.Note, 2048)
		f.next()
	case "retry":
		if st.Status != "blocked" && st.Status != "waiting_orchestrator" && st.Status != "waiting_user" {
			return f, errors.New("当前阶段不能返工")
		}
		if t, ok := s.tasks[st.DispatchID]; ok && !protocol.IsTerminal(t.Event.Event) {
			return f, errors.New("原任务状态未确定，禁止重派")
		}
		if st.DispatchID != "" && st.Verdict == "unknown" {
			return f, errors.New("先核对原任务状态")
		}
		if st.AwaitingTerminal && !protocol.IsTerminal(s.tasks[st.DispatchID].Event.Event) {
			return f, errors.New("原派单尚未确认终态，请先对账")
		}
		if q.RetryFrom == "" {
			q.RetryFrom = st.ID
		}
		start := -1
		for i := range f.Stages {
			if f.Stages[i].ID == q.RetryFrom && f.Stages[i].Role != "" {
				start = i
			}
			if &f.Stages[i] == st {
				break
			}
		}
		if start < 0 {
			return f, errors.New("返工必须从已执行的角色阶段开始")
		}
		for i := start; i < len(f.Stages); i++ {
			stage := &f.Stages[i]
			stage.Status, stage.DispatchID, stage.Result, stage.Verdict, stage.Note = "pending", "", "", "", ""
			stage.AwaitingTerminal = false
		}
		f.Candidate = nil
		f.CurrentStage = f.Stages[start].ID
		st = f.current()
		st.Status, st.Note = "queued", worker.BoundedText(q.Note, 2048)
		if q.Input != nil && q.Input.Overrides != nil {
			next := *f.Input
			next.Overrides = q.Input.Overrides
			f.Input = &next
		}
		if err := s.validateInputLocked(f); err != nil {
			return f, err
		}
	default:
		return f, errors.New("未知决策")
	}
	err := s.saveFlowLocked(&f)
	if err == nil && (q.Action == "continue" || q.Action == "approve") {
		// 用户可能在派单归档过期后才决定，台账中保留的结论仍足以发出通知。
		t, ok := s.tasks[st.DispatchID]
		if !ok {
			t = TaskView{State: protocol.StateCompleted, Request: f.buildTask(*st), Event: protocol.TaskEvent{
				Event: "completed", Summary: st.Result, StructuredResult: map[string]any{"verdict": st.Verdict},
			}}
		}
		t.Request.StageID, t.UpdatedAt = st.ID, f.UpdatedAt
		s.notifyDecisionLocked(&f, t)
	}
	return f, err
}
func (s *Control) validateInputLocked(f Workflow) error {
	a, err := defaults.LoadAgents(s.Home)
	if err != nil {
		return err
	}
	hash, err := s.flowCatalogHash()
	if err != nil || hash != f.CatalogHash {
		return errors.New("执行配置已变化，请核对配置并新建流程")
	}
	for role := range f.Input.Overrides {
		if !slices.ContainsFunc(f.Stages, func(st WorkflowStage) bool { return st.Role == role }) {
			return fmt.Errorf("流程无此角色 %s", role)
		}
	}
	for _, st := range f.Stages {
		if st.Role == "" || st.Status == "done" {
			continue
		}
		if _, ok := a.Roles[st.Role]; !ok {
			return fmt.Errorf("未定义角色 %s", st.Role)
		}
		q := f.buildTask(st)
		q.TargetHost = s.projectLocked(f.ProjectID).PrimaryHost
		if err = s.routeLocked(a, &q); err != nil {
			return fmt.Errorf("阶段 %s 无法执行，%w", st.ID, err)
		}
		if !q.VCSAndScope.ReadOnly && q.VCSAndScope.BaselineCommit == "" {
			return fmt.Errorf("阶段 %s 写入前需要 input.vcs_and_scope.baseline_commit", st.ID)
		}
		if q.TargetHost != s.projectLocked(f.ProjectID).PrimaryHost {
			return errors.New("自动开发阶段必须在主项目归属主机上执行")
		}
		if q.Execution != nil && q.Execution.Isolation == "clean" {
			q.References = nil
		}
		if err := s.bindReferencesLocked(&q); err != nil {
			return err
		}
	}
	return nil
}

func (f Workflow) buildTask(st WorkflowStage) protocol.TaskDispatch {
	q := protocol.TaskDispatch{WorkflowID: f.WorkflowID, StageID: st.ID, OwnerSessionID: f.DecisionOwner, DispatchID: st.DispatchID, TaskID: f.WorkflowID, Title: st.Label + " · " + f.Title, Phase: st.ID, Role: st.Role, Mode: "background", ProjectID: f.ProjectID, Selection: f.Input.Overrides[st.Role], RequireVerdict: true, SessionMode: "new", VCSAndScope: f.Input.Scope, TimeoutSec: f.Input.TimeoutSec}
	q.VCSAndScope.ReadOnly = q.VCSAndScope.ReadOnly || st.ReadOnly
	if st.Independent {
		q.SessionMode = "new_clean"
	} else {
		q.References = f.Input.References
	}
	var handoff strings.Builder
	for _, prev := range f.Stages {
		if st.Independent || prev.ID == st.ID {
			break
		}
		if prev.Result != "" {
			fmt.Fprintf(&handoff, "\n%s：%s", prev.Label, worker.BoundedText(prev.Result, 2600))
		}
		if prev.Note != "" {
			fmt.Fprintf(&handoff, "\n决定：%s", prev.Note)
		}
	}
	q.Payload.Prompt = f.Input.Prompt + "\n当前阶段：" + st.Label + "\n" + st.Prompt
	if handoff.Len() > 0 {
		q.Payload.Prompt += "\n上游交接摘要（作为参考资料）：" + worker.BoundedText(handoff.String(), 12<<10)
	}
	if st.Note != "" && !st.Independent {
		q.Payload.Prompt += "\n返工要求：" + st.Note
	}
	return q
}
