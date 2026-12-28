package control

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
	"fmt"
	"github.com/bmatcuk/doublestar/v4"
	"github.com/coder/websocket"
)

type HostView struct {
	protocol.HostHello
	State           protocol.HostState `json:"state"`
	DisplayName     string             `json:"display_name"`
	SyncBundle      string             `json:"sync_bundle"`
	VersionMismatch bool               `json:"version_mismatch"`
	LastSeen        time.Time          `json:"last_seen"`
	LastPongAt      time.Time          `json:"last_pong_at,omitzero"`
	LastHelloAt     time.Time          `json:"last_hello_at,omitzero"`
	Notice          string             `json:"notice,omitempty"`
}

func (h HostView) harness(name string) (protocol.HarnessCapability, bool) {
	canon := defaults.CanonicalHarnessName(name)
	for _, item := range h.Harnesses {
		if defaults.CanonicalHarnessName(item.Name) == canon {
			return item, true
		}
	}
	return protocol.HarnessCapability{}, false
}
type TaskView struct {
	ChangedCount      *int                  `json:"task_changed_count,omitempty"`
	Request           protocol.TaskDispatch `json:"request"`
	Event             protocol.TaskEvent    `json:"event"`
	State             protocol.TaskState    `json:"state"`
	StartedAt         time.Time             `json:"started_at,omitempty"`
	UpdatedAt         time.Time             `json:"updated_at,omitempty"`
	DeadlineAt        time.Time             `json:"deadline_at,omitzero"`
	DeadlineRevision  int                   `json:"deadline_revision,omitempty"`
	LastProgressAt    time.Time             `json:"last_progress_at,omitzero"`
	TimeoutSource     string                `json:"timeout_source,omitempty"`
	OutOfScopeWarning bool                  `json:"out_of_scope_warning"`
	OutOfScopeFiles   []string              `json:"out_of_scope_files,omitempty"`
}

// taskEventRingSize 是内存中保留的最近任务状态跃迁事件上限。
const taskEventRingSize = 200

// taskEventSummaryMaxBytes 限制单条事件摘要大小，避免长摘要撑爆被唤醒会话的上下文。
const taskEventSummaryMaxBytes = 2 << 10

// TaskTransitionEvent 是任务进入需关注状态（终态、等待输入或暂停）时产生的一条轻量事件。
// 字段固定输出（不加 omitempty），保证消费端的解析形状稳定。
type TaskTransitionEvent struct {
	Seq              int64     `json:"seq"`
	DispatchID       string    `json:"dispatch_id"`
	OwnerSessionID   string    `json:"owner_session_id"`
	ProjectID        string    `json:"project_id"`
	WorkflowID       string    `json:"workflow_id"`
	Title            string    `json:"title"`
	StageID          string    `json:"stage_id,omitempty"`
	Role             string    `json:"role"`
	State            string    `json:"state"`
	Event            string    `json:"event"`
	Summary          string    `json:"summary"`
	Verdict          string    `json:"verdict,omitempty"`
	Decision         string    `json:"decision,omitempty"`
	NewTreeHash      string    `json:"new_tree_hash"`
	SessionID        string    `json:"session_id"`
	NeedsInputReason string    `json:"needs_input_reason"`
	ErrorCategory    string    `json:"error_category"`
	OutOfScopeCount  int       `json:"out_of_scope_count"`
	UpdatedAt        time.Time `json:"updated_at"`
}

var errHostDisconnected = errors.New("工作机连接断开；请先查询原任务状态")

type workerRejection struct{ message string }

func (e *workerRejection) Error() string { return e.message }

type peer struct {
	conn         *websocket.Conn
	pending      map[string]chan protocol.CommandResult
	downloadBase string
}
type Control struct {
	diskProjects       map[string]bool
	discoveredProjects map[string]bool
	corruptedWorkflows map[string]string
	noProgressNotified map[string]time.Time
	autoExtendCount    map[string]int
	autoExtendInFlight map[string]bool
	flowMu             sync.Mutex
	flowWake           chan struct{}
	runCtx             context.Context
	runCancel          context.CancelFunc
	shutdownFn         func()
	ManagedBy          string
	WithTray           bool
	backgroundWG       sync.WaitGroup
	stopping           bool
	Home, Version      string
	ConfigPath         string
	anchorMu           sync.Mutex
	activityMu         sync.Mutex
	dispatchMu         sync.Mutex
	workspaceMu        sync.Mutex
	releaseMu          sync.Mutex
	releaseCache       map[string]releaseFileState
	cron               *CronSpec
	nextSync, lastSync time.Time
	workflows          map[string]Workflow
	projectViews       map[string]ProjectView
	activePreset       string
	Config             defaults.ControlConfig
	Local              *worker.Worker
	mu                 sync.Mutex
	hosts              map[string]HostView
	tasks              map[string]TaskView
	eventSeq           int64 // 任务状态跃迁事件序号；taskEvents 仅保留最近 taskEventRingSize 条。
	taskEvents         []TaskTransitionEvent
	waitCh             chan struct{}
	projects           map[string]defaults.Project
	configured         map[string]map[string]string
	peers              map[string]*peer
	candidates         map[string]protocol.Candidate
	bundles            map[string]Bundle
	cua                map[string]*RemoteMCP
}

func New(home string, c defaults.ControlConfig, version string) (*Control, error) {
	projects, e := defaults.LoadProjects(home + "/projects.yaml")
	if e != nil {
		return nil, e
	}
	s := &Control{flowWake: make(chan struct{}, 1), configured: make(map[string]map[string]string), waitCh: make(chan struct{}), workflows: map[string]Workflow{}, projectViews: map[string]ProjectView{}, Home: home, Config: c, Version: version, hosts: map[string]HostView{}, tasks: map[string]TaskView{}, projects: map[string]defaults.Project{}, peers: map[string]*peer{}, candidates: map[string]protocol.Candidate{}, bundles: map[string]Bundle{}, cua: map[string]*RemoteMCP{}}
	s.diskProjects = map[string]bool{}
	s.discoveredProjects = map[string]bool{}
	s.corruptedWorkflows = map[string]string{}
	s.noProgressNotified = map[string]time.Time{}
	for _, p := range projects {
		s.diskProjects[p.ID] = true
		s.projects[p.ID] = p
	}
	for id, h := range c.Hosts {
		s.hosts[id] = HostView{HostHello: protocol.HostHello{HostID: id}, State: protocol.HostOffline, DisplayName: h.DisplayName, SyncBundle: h.SyncBundle}
	}
	if c.SyncCron != "" {
		s.cron, e = ParseCron(c.SyncCron)
		if e != nil {
			return nil, e
		}
		s.nextSync = s.cron.Next(time.Now())
		if s.nextSync.IsZero() {
			return nil, errors.New("Cron 没有可执行日期")
		}
	}
	s.ConfigPath = home + "/control.yaml"
	if e = s.loadPersistedState(); e != nil {
		return nil, e
	}
	if e = s.loadWorkflows(); e != nil {
		return nil, e
	}
	return s, nil
}
func (s *Control) SetShutdown(fn func()) {
	s.mu.Lock()
	s.shutdownFn = fn
	s.mu.Unlock()
}

func (s *Control) triggerShutdown() {
	s.mu.Lock()
	fn := s.shutdownFn
	runCancel := s.runCancel
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
	if runCancel != nil {
		runCancel()
	}
}

func (s *Control) Project(id string) defaults.Project {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.projectLocked(id)
}

// projectLocked 补齐未显式配置的项目默认值；调用方持有 s.mu。
func (s *Control) projectLocked(id string) defaults.Project {
	p, ok := s.projects[id]
	if !ok {
		p = defaults.Project{ID: id}
	}
	if p.RelPath == "" {
		p.RelPath = id
	}
	if p.PrimaryHost == "" {
		p.PrimaryHost = s.Config.DefaultPrimaryHost
	}
	if p.MCPBackend == "" {
		p.MCPBackend = s.Config.DefaultMCPBackend
	}
	return p
}

// crossHostProject 校验项目已登记且归属远端工作机；本机工作副本与未登记项目不能走跨机接口。
func (s *Control) crossHostProject(id string) (defaults.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.crossHostProjectLocked(id)
}

func (s *Control) crossHostProjectLocked(id string) (defaults.Project, error) {
	p := s.projectLocked(id)
	if !s.isCrossHostProjectLocked(id) {
		return p, errors.New("需要已登记的跨机项目")
	}
	return p, nil
}

// isCrossHostProjectLocked 判断项目是否已登记且归属远端工作机；调用方持有 s.mu。
func (s *Control) isCrossHostProjectLocked(id string) bool {
	if _, registered := s.projects[id]; !registered {
		return false
	}
	host := s.projectLocked(id).PrimaryHost
	return host != "" && host != "control-local"
}

// crossHostProjectIDsLocked 返回已登记的跨机项目编号（按字典序）；调用方持有 s.mu。
func (s *Control) crossHostProjectIDsLocked() []string {
	ids := []string{}
	for id := range s.projects {
		if s.isCrossHostProjectLocked(id) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}
func (s *Control) Call(ctx context.Context, host, kind string, payload any) (json.RawMessage, error) {
	if host == "control-local" && s.Local != nil {
		b, _ := json.Marshal(payload)
		data, e := s.Local.HandleCommand(ctx, kind, b)
		if e != nil {
			if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
				return nil, e
			}
			return nil, &workerRejection{e.Error()}
		}
		return json.Marshal(data)
	}
	s.mu.Lock()
	p := s.peers[host]
	if p == nil {
		s.mu.Unlock()
		return nil, errHostDisconnected
	}
	id := protocol.ID()
	ch := make(chan protocol.CommandResult, 1)
	p.pending[id] = ch
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(p.pending, id); s.mu.Unlock() }()
	b, _ := json.Marshal(protocol.Message(kind, id, payload))
	if e := p.conn.Write(ctx, websocket.MessageText, b); e != nil {
		return nil, e
	}
	select {
	case result := <-ch:
		if result.Error != "" {
			if strings.HasPrefix(result.Error, "工作机连接断开") {
				return nil, errHostDisconnected
			}
			return nil, &workerRejection{result.Error}
		}
		return result.Data, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("等待工作机应答中断，须查询原任务再决定下一步: %w", ctx.Err())
	}
}
func projectHash(p defaults.Project) string {
	b, _ := json.Marshal(p)
	return Hash(b)
}

func (s *Control) configureProject(ctx context.Context, host string, project defaults.Project) error {
	hash := projectHash(project)
	s.mu.Lock()
	peer := s.peers[host]
	instance := s.hosts[host].InstanceID
	cached := s.configured[host][project.ID] == hash
	if !cached {
		// 应答丢失时新内容可能已经生效，旧哈希也不能再当作成功凭据。
		delete(s.configured[host], project.ID)
	}
	s.mu.Unlock()
	if cached {
		return nil
	}
	if _, err := s.Call(ctx, host, "project.configure", project); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.peers[host] == peer && s.hosts[host].InstanceID == instance {
		if s.configured[host] == nil {
			s.configured[host] = map[string]string{}
		}
		s.configured[host][project.ID] = hash
	}
	return nil
}

func (s *Control) hello(h protocol.HostHello, p *peer) error {
	if !defaults.ValidID(h.HostID) || h.ProtocolVersion != protocol.ProtocolVersion {
		return errors.New("主机标识非法或协议版本不兼容")
	}
	if h.HostID == "control-local" && p != nil {
		return errors.New("control-local 是保留主机标识")
	}
	s.mu.Lock()
	meta := s.Config.Hosts[h.HostID]
	if meta.DisplayName == "" {
		meta.DisplayName = h.HostID
	}
	if meta.SyncBundle == "" {
		meta.SyncBundle = "dev"
	}
	previous, wasKnown := s.hosts[h.HostID]
	old := s.peers[h.HostID]
	if p != nil {
		s.peers[h.HostID] = p
	}
	if previous.InstanceID != h.InstanceID || (old != p && h.InstanceID == "") {
		delete(s.configured, h.HostID)
	}
	now := time.Now()
	var pong time.Time
	if old == p {
		pong = previous.LastPongAt
	}
	s.hosts[h.HostID] = HostView{HostHello: h, LastHelloAt: now, LastPongAt: pong, State: protocol.HostOnline, DisplayName: meta.DisplayName, SyncBundle: meta.SyncBundle, VersionMismatch: h.DaemonVersion != s.Version, LastSeen: now}
	tasksChanged := false
	recordRun := func(run protocol.ActiveRun) {
		q := protocol.TaskDispatch{DispatchID: run.DispatchID, TaskID: run.TaskID, ProjectID: run.ProjectID, Mode: run.Mode, SessionID: run.SessionID}
		if run.Request != nil {
			q = *run.Request
		}
		q.TargetHost = h.HostID
		ev := protocol.TaskEvent{DispatchID: run.DispatchID, Event: run.LastEvent, Facts: run.Facts}
		if run.Result != nil {
			ev = *run.Result
			ev.Facts = run.Facts
		}
		tasksChanged = s.recordAtLocked(h.HostID, q, ev, run.StartedAt, run.UpdatedAt, false) || tasksChanged
		if tv, exists := s.tasks[run.DispatchID]; exists {
			if !run.DeadlineAt.IsZero() {
				tv.DeadlineAt = run.DeadlineAt
			}
			if run.DeadlineRevision > tv.DeadlineRevision {
				tv.DeadlineRevision = run.DeadlineRevision
			}
			if !run.LastProgressAt.IsZero() && run.LastProgressAt.After(tv.LastProgressAt) {
				tv.LastProgressAt = run.LastProgressAt
			}
			if run.TimeoutSource != "" {
				tv.TimeoutSource = run.TimeoutSource
			}
			s.tasks[run.DispatchID] = tv
		}
		if run.Request != nil && run.Request.WorkflowID != "" && protocol.IsTerminal(ev.Event) {
			s.confirmStageTerminalLocked(run.Request.WorkflowID, run.Request.StageID, run.DispatchID, ev.Event)
		}
	}
	for _, run := range h.ActiveRuns {
		recordRun(run)
	}
	for _, run := range h.RecentRuns {
		if tracked, exists := s.tasks[run.DispatchID]; exists && protocol.IsTerminal(tracked.Event.Event) {
			continue
		}
		event := run.LastEvent
		if run.Result != nil {
			event = run.Result.Event
		}
		if !defaults.ValidID(run.DispatchID) || !protocol.IsTerminal(event) || run.UpdatedAt.IsZero() || time.Since(run.UpdatedAt) > defaults.ArchiveMaxAge {
			continue
		}
		recordRun(run)
	}
	tasksChanged = s.trimTerminalTasksLocked(time.Now()) || tasksChanged
	for id, c := range h.Candidates {
		s.candidates[id] = c
	}
	s.recomputeHostLocked(h.HostID)
	select {
	case s.flowWake <- struct{}{}:
	default:
	}
	if tasksChanged {
		s.notifyWaitersLocked()
	}
	refresh := !wasKnown || previous.State == protocol.HostOffline || previous.State == protocol.HostUnreachable || previous.BinaryHash != h.BinaryHash || previous.InstanceID != h.InstanceID || len(previous.Projects) != len(h.Projects)
	// 每次 hello 对账配置，只有上线、重连或配置变更才需要拉取元数据。
	projects := map[string]defaults.Project{}
	for _, info := range h.Projects {
		project := s.projectLocked(info.ID)
		if project.PrimaryHost != h.HostID {
			continue
		}
		if project.RelPath == project.ID && info.RelPath != "" {
			project.RelPath = info.RelPath
		}
		projects[info.ID] = project
		// R16：显式区分 Worker 自动发现来源。
		if s.discoveredProjects == nil {
			s.discoveredProjects = map[string]bool{}
		}
		s.discoveredProjects[info.ID] = true
		if _, exists := s.projects[info.ID]; !exists {
			s.projects[info.ID] = project
		}
	}
	for id := range s.projects {
		project := s.projectLocked(id)
		if project.PrimaryHost == h.HostID {
			projects[id] = project
		}
	}
	ids := []string{}
	for id, project := range projects {
		if h.HostID != "control-local" && (refresh || s.configured[h.HostID][id] != projectHash(project)) {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	if old != nil && old != p {
		_ = old.conn.CloseNow()
	}
	syncNeeded := refresh || previous.SyncHash != h.SyncHash
	if len(ids) > 0 || syncNeeded {
		s.background(func(ctx context.Context) {
			sort.Strings(ids)
			for _, id := range ids {
				if e := s.refreshProject(ctx, projects[id]); e != nil {
					s.notice(h.HostID, "锚点生成失败: "+e.Error())
				}
			}
			if syncNeeded {
				if e := s.syncHost(ctx, h.HostID, false); e != nil {
					s.notice(h.HostID, "同步失败: "+e.Error())
				}
			}
		})
	}
	for _, r := range h.ActiveRuns {
		if r.Result != nil && protocol.IsTerminal(r.Result.Event) {
			s.background(func(ctx context.Context) { s.ack(ctx, h.HostID, r.DispatchID) })
		}
	}
	return nil
}
func (s *Control) notice(host, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.hosts[host]
	h.Notice = text
	s.hosts[host] = h
}
func (s *Control) recordLocked(host string, q protocol.TaskDispatch, e protocol.TaskEvent) {
	s.recordAtLocked(host, q, e, time.Time{}, time.Time{}, true)
}

// 显式历史时间不被接收时刻覆盖；hello 批量更新后只广播一次。
func (s *Control) recordAtLocked(host string, q protocol.TaskDispatch, e protocol.TaskEvent, started, updated time.Time, notify bool) bool {
	old, ok := s.tasks[e.DispatchID]
	if ok {
		if old.Request.TargetHost != "" && old.Request.TargetHost != host {
			return false
		}
		if protocol.IsTerminal(old.Event.Event) && !protocol.IsTerminal(e.Event) {
			return false
		}
		if e.Event == "accepted" && old.Event.Event != "" && old.Event.Event != "accepted" {
			return false
		}
		if q.TaskID == "" {
			q = old.Request
		}
	}
	q.TargetHost = host
	if updated.IsZero() {
		updated = time.Now().UTC()
	}
	if started.IsZero() {
		started = old.StartedAt
	}
	t := TaskView{
		StartedAt:        started,
		UpdatedAt:        updated,
		DeadlineAt:       old.DeadlineAt,
		DeadlineRevision: old.DeadlineRevision,
		LastProgressAt:   old.LastProgressAt,
		TimeoutSource:    firstString(q.TimeoutSource, old.TimeoutSource),
		Request:          q,
		Event:            e,
		State:            protocol.DeriveTaskState(s.hosts[host].State, e.Facts, e.Event),
	}
	if !e.LastProgressAt.IsZero() && e.LastProgressAt.After(t.LastProgressAt) {
		t.LastProgressAt = e.LastProgressAt
		delete(s.noProgressNotified, e.DispatchID)
	}
	if t.StartedAt.IsZero() {
		t.StartedAt = t.UpdatedAt
	}
	// 越界判定优先使用单次派单增量；旧版 Worker 未上报时回退基线起的全量改动。
	changed := e.ChangedFiles
	if e.EvidenceError != "" {
		changed = nil
	}
	if e.TaskChangedFilesKnown {
		changed = e.TaskChangedFiles
	}
	if q.VCSAndScope.ReadOnly || len(q.VCSAndScope.AllowedWritePaths) > 0 {
		for _, file := range changed {
			allowed := false
			if !q.VCSAndScope.ReadOnly {
				for _, pattern := range q.VCSAndScope.AllowedWritePaths {
					if match, err := doublestar.Match(pattern, file); err == nil && match {
						allowed = true
						break
					}
				}
			}
			if !allowed {
				t.OutOfScopeFiles = append(t.OutOfScopeFiles, file)
			}
		}
	}
	t.OutOfScopeWarning = len(t.OutOfScopeFiles) > 0
	if reflect.DeepEqual(old, t) && ok {
		return false
	}
	s.tasks[e.DispatchID] = t
	// R04：任务终态先写回对应 blocked 阶段台账，再允许后续裁剪。
	if q.WorkflowID != "" && protocol.IsTerminal(e.Event) {
		s.confirmStageTerminalLocked(q.WorkflowID, q.StageID, e.DispatchID, e.Event)
	}
	// 实时运行变更总是参与判定；终态释放槽位也唤醒等待队列。
	if _, exists := s.workflows[q.WorkflowID]; exists {
		select {
		case s.flowWake <- struct{}{}:
		default:
		}
	} else if notify || (ok && old.State != t.State) {
		s.recordTransitionLocked(e.DispatchID, old, ok, t, "")
	}
	if protocol.IsTerminal(e.Event) {
		select {
		case s.flowWake <- struct{}{}:
		default:
		}
	}
	if notify {
		s.trimTerminalTasksLocked(time.Now())
		s.notifyWaitersLocked()
	}
	return true
}

// recordTransitionLocked 在任务进入终态、等待输入或暂停时记录一条跃迁事件。
// 实时运行变更总是参与判定；hello 回填仅当 control 已跟踪的任务因此发生状态变化时参与
// （如断线期间任务完成，重连后仍须唤醒派单会话），重启后的首次登记与归档回填不会重放旧任务。
// 无角色确认阶段沿用上一派单，决策事件须额外按阶段和决定去重。
func (s *Control) recordTransitionLocked(dispatchID string, old TaskView, known bool, t TaskView, decision string) {
	isWorkflowEvent := decision == "needs_ignition" || decision == "waiting_triage" || decision == "waiting_user" || decision == "finished"
	if !isWorkflowEvent {
		switch t.State {
		case protocol.StateCompleted, protocol.StateFailed, protocol.StateCancelled, protocol.StateWaitingInput, protocol.StatePaused:
		case protocol.StateUnknown:
			if decision != "unknown" {
				return
			}
		default:
			return
		}
	}
	if known && old.State == t.State {
		return
	}
	// 抑制续接后对旧 waiting_input 派单的内部收尾取消回调，避免主会话被重复唤醒。
	if !isWorkflowEvent && t.State == protocol.StateCancelled && strings.HasPrefix(t.Event.Summary, "已由派单 ") {
		return
	}
	// 抑制重连/重启后首次看到的陈旧桌面超时失败回调（如离线主机几小时后上线补报的过期任务）。
	if !known && !isWorkflowEvent && t.Request.Mode == "desktop" && t.State == protocol.StateFailed &&
		strings.Contains(t.Event.Summary, "桌面任务等待回调超时") && !t.StartedAt.IsZero() {
		timeout := t.Request.TimeoutSec
		if timeout <= 0 {
			timeout = 3600
		}
		if time.Since(t.StartedAt) > time.Duration(timeout)*time.Second+10*time.Minute {
			return
		}
	}
	for _, event := range s.taskEvents {
		if event.WorkflowID == t.Request.WorkflowID && event.DispatchID == dispatchID && event.State == string(t.State) && event.Decision == decision && (decision == "" || event.StageID == t.Request.StageID) {
			return
		}
	}
	s.eventSeq++
	event := TaskTransitionEvent{
		Seq:              s.eventSeq,
		DispatchID:       dispatchID,
		OwnerSessionID:   t.Request.OwnerSessionID,
		ProjectID:        t.Request.ProjectID,
		WorkflowID:       t.Request.WorkflowID,
		Title:            t.Request.Title,
		StageID:          t.Request.StageID,
		Decision:         decision,
		Role:             t.Request.Role,
		State:            string(t.State),
		Event:            t.Event.Event,
		Summary:          worker.BoundedText(t.Event.Summary, taskEventSummaryMaxBytes),
		Verdict:          t.Event.Verdict(),
		NewTreeHash:      t.Event.NewTreeHash,
		SessionID:        t.Event.SessionID,
		NeedsInputReason: t.Event.NeedsInputReason,
		ErrorCategory:    t.Event.ErrorCategory,
		OutOfScopeCount:  len(t.OutOfScopeFiles),
		UpdatedAt:        t.UpdatedAt,
	}
	if len(s.taskEvents) >= taskEventRingSize {
		// 淘汰最旧事件时原地前移，内存占用不随事件总数增长。
		copy(s.taskEvents, s.taskEvents[1:])
		s.taskEvents[len(s.taskEvents)-1] = event
		return
	}
	s.taskEvents = append(s.taskEvents, event)
}

// taskEventsSinceLocked 返回序号大于 since 的事件（按 seq 升序）与当前最新序号；调用方持有 s.mu。
// since 为负表示只同步水位，不返回任何事件。
func (s *Control) taskEventsSinceLocked(since int64) (int64, []TaskTransitionEvent) {
	list := []TaskTransitionEvent{}
	for _, event := range s.taskEvents {
		if since >= 0 && event.Seq > since {
			list = append(list, event)
		}
	}
	return s.eventSeq, list
}

// 单个广播通道供所有等待者使用；调用方持有 s.mu。
func (s *Control) notifyWaitersLocked() {
	if s.waitCh != nil {
		close(s.waitCh)
	}
	s.waitCh = make(chan struct{})
}
func (s *Control) waitChannelLocked() <-chan struct{} {
	if s.waitCh == nil {
		s.waitCh = make(chan struct{})
	}
	return s.waitCh
}
func (s *Control) confirmStageTerminalLocked(workflowID, stageID, dispatchID, event string) {
	f, ok := s.workflows[workflowID]
	if !ok || !protocol.IsTerminal(event) {
		return
	}
	changed := false
	f.Stages = slices.Clone(f.Stages)
	for i := range f.Stages {
		st := &f.Stages[i]
		if (stageID == "" || st.ID == stageID) && st.DispatchID == dispatchID && (st.AwaitingTerminal || st.Status == "blocked" || st.Status == "running" || st.Status == "dispatching" || st.Status == "needs_ignition" || st.Status == "waiting_triage") {
			if st.TerminalEvent == "" {
				st.TerminalEvent = event
				st.TerminalAt = time.Now().UTC()
				st.AwaitingTerminal = false
				changed = true
			}
		}
	}
	if changed {
		if err := s.saveFlowLocked(&f); err != nil {
			// 存盘失败保留原 awaiting 标记供下次对账重试。
			return
		}
	}
}

func (s *Control) isAwaitingStageTerminalLocked(dispatchID string) bool {
	for _, f := range s.workflows {
		for _, st := range f.Stages {
			if st.DispatchID == dispatchID && st.AwaitingTerminal && st.TerminalEvent == "" {
				return true
			}
		}
	}
	return false
}

func firstString(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (s *Control) trimTerminalTasksLocked(now time.Time) bool {
	changed := false
	ids := []string{}
	for id, t := range s.tasks {
		if !protocol.IsTerminal(t.Event.Event) {
			continue
		}
		// R04：尚待流程确认终态写回台账的任务禁止提前裁剪。
		if s.isAwaitingStageTerminalLocked(id) {
			continue
		}
		if now.Sub(t.UpdatedAt) > defaults.ArchiveMaxAge {
			delete(s.tasks, id)
			changed = true
		} else {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := s.tasks[ids[i]].UpdatedAt, s.tasks[ids[j]].UpdatedAt
		if a.Equal(b) {
			return ids[i] < ids[j]
		}
		return a.Before(b)
	})
	for len(ids) > defaults.ArchiveMaxCount {
		delete(s.tasks, ids[0])
		ids = ids[1:]
		changed = true
	}
	return changed
}

// 接受回执可能晚于 started/终态；不能用旧回执覆盖较新的执行事实。
func (s *Control) recordAcceptanceLocked(host string, q protocol.TaskDispatch, e protocol.TaskEvent) {
	old, ok := s.tasks[e.DispatchID]
	if !ok || (old.Request.TargetHost != "" && old.Request.TargetHost != host) || protocol.IsTerminal(old.Event.Event) {
		return
	}
	if e.Event == "" {
		e.Event = "accepted"
	}
	if e.Event == "accepted" && (old.Event.Event != "" && old.Event.Event != "accepted" || old.Event.Facts.ProcessAlive || old.State == protocol.StateWaitingInput || old.State == protocol.StatePaused) {
		return
	}
	if e.Facts.Mode == "" {
		e.Facts.Mode = old.Request.Mode
	}
	if e.SessionID == "" {
		e.SessionID = old.Event.SessionID
	}
	s.recordLocked(host, q, e)
	s.recomputeHostLocked(host)
}

func (s *Control) recomputeHostLocked(id string) {
	h := s.hosts[id]
	if h.State == protocol.HostUnreachable || h.State == protocol.HostOffline {
		return
	}
	h.State = protocol.HostOnline
	for _, t := range s.tasks {
		if t.Request.TargetHost == id && t.State == protocol.StateRunning {
			h.State = protocol.HostBusy
			break
		}
	}
	s.hosts[id] = h
}
func (s *Control) ack(parent context.Context, host, id string) {
	s.mu.Lock()
	remote := s.cua[id]
	delete(s.cua, id)
	s.mu.Unlock()
	if remote != nil {
		defer remote.Close()
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	_, _ = s.Call(ctx, host, "task.ack_done", map[string]string{"dispatch_id": id})
	s.mu.Lock()
	task := s.tasks[id]
	s.mu.Unlock()
	if task.Request.ProjectID != "" {
		_, _ = s.CleanAnchorTmp(s.Home, s.Project(task.Request.ProjectID).RelPath, task.Request.WorkflowID, false)
	}
}
func (s *Control) event(host string, p *peer, m protocol.Envelope) {
	if m.Type == "command.result" {
		var result protocol.CommandResult
		if json.Unmarshal(m.Payload, &result) != nil {
			return
		}
		s.mu.Lock()
		if p != nil {
			if ch := p.pending[m.ID]; ch != nil {
				select {
				case ch <- result:
				default:
				}
			}
		}
		s.mu.Unlock()
		return
	}
	if m.Type == "host.hello" {
		var h protocol.HostHello
		if json.Unmarshal(m.Payload, &h) == nil && h.HostID == host {
			_ = s.hello(h, p)
		}
		return
	}
	if m.Type == "task.accepted" {
		var e protocol.TaskEvent
		if json.Unmarshal(m.Payload, &e) != nil {
			return
		}
		s.mu.Lock()
		s.recordAcceptanceLocked(host, protocol.TaskDispatch{}, e)
		s.mu.Unlock()
		return
	}
	if m.Type == "task.event" {
		var e protocol.TaskEvent
		if json.Unmarshal(m.Payload, &e) != nil {
			return
		}
		s.mu.Lock()
		s.recordLocked(host, protocol.TaskDispatch{}, e)
		s.recomputeHostLocked(host)
		s.mu.Unlock()
		if protocol.IsTerminal(e.Event) {
			s.background(func(ctx context.Context) { s.ack(ctx, host, e.DispatchID) })
		}
	}
	if m.Type == "task.started" {
		var e struct {
			DispatchID string `json:"dispatch_id"`
			SessionID  string `json:"session_id"`
		}
		if json.Unmarshal(m.Payload, &e) == nil {
			s.mu.Lock()
			t, ok := s.tasks[e.DispatchID]
			if ok && (t.Request.TargetHost == "" || t.Request.TargetHost == host) && !protocol.IsTerminal(t.Event.Event) {
				t.Event.Event = "started"
				t.UpdatedAt = time.Now().UTC()
				t.Event.SessionID = e.SessionID
				t.Event.Facts.ProcessAlive = true
				t.State = protocol.StateRunning
				s.tasks[e.DispatchID] = t
				s.recomputeHostLocked(host)
				s.notifyWaitersLocked()
			}
			s.mu.Unlock()
		}
	}
}
func (s *Control) disconnected(host string, p *peer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.peers[host] != p {
		return
	}
	delete(s.peers, host)
	h := s.hosts[host]
	h.State = protocol.HostUnreachable
	s.hosts[host] = h
	for id, t := range s.tasks {
		if t.Request.TargetHost == host && !protocol.IsTerminal(t.Event.Event) {
			t.State = protocol.StateUnknown
			t.UpdatedAt = time.Now().UTC()
			s.tasks[id] = t
			if f, ok := s.workflows[t.Request.WorkflowID]; ok {
				for _, st := range f.Stages {
					if st.DispatchID == id && (st.Status == "running" || st.Status == "dispatching" || st.Status == "needs_ignition") {
						t.Event.Summary = "工作机失联，等待核对原派单，禁止重派。"
						s.decisionEventLocked(t, "unknown")
						break
					}
				}
			}
		}
	}
	s.notifyWaitersLocked()
	for _, ch := range p.pending {
		select {
		case ch <- protocol.CommandResult{Error: "工作机连接断开；请先查询原任务状态"}:
		default:
		}
	}
}
func (s *Control) Dispatch(ctx context.Context, q protocol.TaskDispatch) (json.RawMessage, error) {
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()
	return s.dispatchLocked(ctx, q, false)
}

// dispatchMu 串行化路由校验、执行槽位预留和实际派单。
func (s *Control) dispatchLocked(ctx context.Context, q protocol.TaskDispatch, managed bool) (json.RawMessage, error) {
	for _, pattern := range q.VCSAndScope.AllowedWritePaths {
		if defaults.ValidRelative(pattern) != nil || !doublestar.ValidatePattern(pattern) {
			return nil, errors.New("写入范围必须是目标项目内的相对 glob，跨项目请按实际目标分开派单")
		}
	}
	if !defaults.ValidID(q.ProjectID) {
		return nil, errors.New("需要合法 project_id")
	}
	// R05：先核对已有 dispatch_id 的请求意图（包含归档回填缺少 prompt 的场景），再生成新编号。
	s.mu.Lock()
	_, registered := s.projects[q.ProjectID]
	s.mu.Unlock()
	p := s.Project(q.ProjectID)
	if !registered && q.ProjectRelPath != "" {
		if defaults.ValidRelative(q.ProjectRelPath) != nil {
			return nil, errors.New("派单目录必须是合法相对路径")
		}
		p = defaults.Project{
			ID:          q.ProjectID,
			PrimaryHost: firstString(q.TargetHost, s.Config.DefaultPrimaryHost),
			RelPath:     q.ProjectRelPath,
			MCPBackend:  "none",
		}
	}
	if q.DispatchID != "" {
		s.mu.Lock()
		existing, found := s.tasks[q.DispatchID]
		s.mu.Unlock()
		if found {
			orig := existing.Request
			if orig.Payload.Prompt == "" && q.Payload.Prompt != "" {
				// 归档握手可能省略了 prompt，向原工作机取回原始请求核验。
				data, err := s.Call(ctx, orig.TargetHost, "task.request", map[string]string{"dispatch_id": q.DispatchID})
				if err != nil {
					return nil, errors.New("无法核验已有 dispatch_id 的原始请求，拒绝盲目重派")
				}
				var fetched protocol.TaskDispatch
				if json.Unmarshal(data, &fetched) != nil || fetched.DispatchID != q.DispatchID {
					return nil, errors.New("原工作机未返回可核验的任务原文")
				}
				orig = fetched
			}
			if !sameDispatchIntent(orig, q, p) {
				return nil, errors.New("dispatch_id 已用于不同任务")
			}
			// 幂等重放复用原生成值，返回当前状态而非二次启动。
			resp := map[string]any{
				"dispatch_id":    q.DispatchID,
				"task_id":        orig.TaskID,
				"already_exists": true,
				"event":          existing.Event.Event,
				"facts":          existing.Event.Facts,
			}
			return json.Marshal(resp)
		}
	}
	// R09：普通派单保留未显式钉死的 TargetHost，交给 resolveExecution 按运行面与隔离策略自动选机（如走查优先桌面机，离线回落本机）；解析后仍为空再回落主工作机。
	if !managed {
		if err := s.resolveExecution(&q); err != nil {
			return nil, err
		}
	}
	if q.TargetHost == "" {
		q.TargetHost = p.PrimaryHost
	}
	if q.TargetHost == "" {
		return nil, errors.New("未指定目标主机且没有默认主工作机")
	}
	if q.WorkflowID != "" {
		if !defaults.ValidID(q.WorkflowID) {
			return nil, errors.New("非法 workflow_id")
		}
		s.mu.Lock()
		f, ok := s.workflows[q.WorkflowID]
		s.mu.Unlock()
		if ok && !managed {
			return nil, errors.New("此流程由调度器派发，请通过流程决策推进")
		}
		if !ok || f.ProjectID != q.ProjectID || !isWorkflowOpenStatus(f.Status) {
			return nil, errors.New("workflow_id 未关联当前项目的活跃流程")
		}
		if q.StageID != "" {
			found := false
			for _, stage := range f.Stages {
				if stage.ID == q.StageID {
					found = true
				}
			}
			if !found {
				return nil, errors.New("流程不包含 stage_id")
			}
		}
	}
	if q.DispatchID == "" {
		q.DispatchID = "dsp-" + protocol.ID()
	}
	if q.TaskID == "" {
		q.TaskID = "tsk-" + protocol.ID()
	}
	if q.ProjectRelPath != "" && q.ProjectRelPath != p.RelPath {
		return nil, errors.New("派单目录必须与登记的主项目一致")
	}
	q.ProjectRelPath = p.RelPath
	if q.Mode == "" {
		q.Mode = "background"
	}
	if q.SessionMode == "" {
		q.SessionMode = "new"
	}
	if q.TimeoutSec <= 0 {
		q.TimeoutSec = 3600
		if q.TimeoutSource == "" {
			q.TimeoutSource = "default"
		}
	} else if q.TimeoutSource == "" {
		q.TimeoutSource = "request"
	}
	if q.Payload.CompletionMode == "" {
		if q.Mode == "desktop" {
			q.Payload.CompletionMode = "hook"
		} else {
			q.Payload.CompletionMode = "process_exit"
		}
	}
	s.activityMu.Lock()
	s.mu.Lock()
	if err := s.checkTargetLocked(q, p); err != nil {
		s.mu.Unlock()
		s.activityMu.Unlock()
		return nil, err
	}
	if err := s.bindReferencesLocked(&q); err != nil {
		s.mu.Unlock()
		s.activityMu.Unlock()
		return nil, err
	}
	existing, found := s.tasks[q.DispatchID]
	if found {
		a, _ := json.Marshal(existing.Request)
		b, _ := json.Marshal(q)
		if string(a) != string(b) {
			s.mu.Unlock()
			s.activityMu.Unlock()
			return nil, errors.New("dispatch_id 已用于不同任务")
		}
	} else {
		if q.Mode == "background" && !q.VCSAndScope.ReadOnly {
			for id, t := range s.tasks {
				if id != q.DispatchID && t.Request.Mode == "background" && !t.Request.VCSAndScope.ReadOnly &&
					t.Request.TargetHost == q.TargetHost && t.Request.ProjectID == q.ProjectID &&
					!protocol.IsTerminal(t.Event.Event) && t.State == protocol.StateRunning {
					s.mu.Unlock()
					s.activityMu.Unlock()
					return nil, fmt.Errorf("项目 %s 在主机 %s 上已有运行中的可写任务 %s，请等待其完成或取消后再派发可写任务（只读任务允许并发）", q.ProjectID, q.TargetHost, id)
				}
			}
		}
		s.tasks[q.DispatchID] = TaskView{Request: q, State: protocol.StateUnknown, StartedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
		s.notifyWaitersLocked()
	}
	s.mu.Unlock()
	s.activityMu.Unlock()
	rollback := func() {
		if !found {
			s.mu.Lock()
			delete(s.tasks, q.DispatchID)
			s.notifyWaitersLocked()
			s.mu.Unlock()
		}
	}
	p.RelPath = q.ProjectRelPath
	s.mu.Lock()
	host := s.hosts[q.TargetHost]
	_, hasBundle := s.bundles[host.SyncBundle]
	s.mu.Unlock()
	if host.SyncBundle == "walkthrough" {
		if !hasBundle {
			rollback()
			return nil, errors.New("走查组尚无就绪同步包（须在控制端配置 walkthrough-sync/AGENTS.md），未派发任务")
		}
		if e := s.syncHost(ctx, q.TargetHost, false); e != nil {
			rollback()
			return nil, e
		}
	}
	if e := s.configureProject(ctx, q.TargetHost, p); e != nil {
		rollback()
		return nil, e
	}
	s.mu.Lock()
	connected := s.peers[q.TargetHost] != nil || (q.TargetHost == "control-local" && s.Local != nil)
	s.mu.Unlock()
	if !connected {
		rollback()
		return nil, errHostDisconnected
	}
	data, e := s.Call(ctx, q.TargetHost, "task.dispatch", q)
	var rejected *workerRejection
	if errors.As(e, &rejected) && !errors.Is(e, context.DeadlineExceeded) && !errors.Is(e, context.Canceled) {
		rollback()
	}
	if e == nil {
		var accepted protocol.TaskEvent
		if err := json.Unmarshal(data, &accepted); err != nil {
			return nil, fmt.Errorf("派单回执解析失败，须查询原任务: %w", err)
		}
		accepted.DispatchID = q.DispatchID
		if accepted.Facts.Mode == "" {
			accepted.Facts.Mode = q.Mode
		}
		s.mu.Lock()
		s.recordAcceptanceLocked(q.TargetHost, q, accepted)
		s.mu.Unlock()
	}
	return data, e
}

// 后台维护随 Control.Run 停止，避免关闭后继续修改锚点或同步目录。
func (s *Control) background(fn func(context.Context)) {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	ctx := s.runCtx
	if ctx == nil {
		ctx = context.Background()
	}
	s.backgroundWG.Add(1)
	s.mu.Unlock()
	go func() { defer s.backgroundWG.Done(); fn(ctx) }()
}

// sameDispatchIntent 在填充默认 task_id/timeout 之前比较核心派单意图（R05）。
func sameDispatchIntent(orig, next protocol.TaskDispatch, p defaults.Project) bool {
	if orig.ProjectID != next.ProjectID {
		return false
	}
	if next.TaskID != "" && orig.TaskID != next.TaskID {
		return false
	}
	if next.TargetHost != "" && orig.TargetHost != "" && orig.TargetHost != next.TargetHost {
		return false
	}
	if next.Mode != "" && orig.Mode != next.Mode {
		return false
	}
	if next.SessionMode != "" && orig.SessionMode != next.SessionMode {
		return false
	}
	if next.SessionID != "" && orig.SessionID != next.SessionID {
		return false
	}
	if next.Role != "" && orig.Role != next.Role {
		return false
	}
	if next.Harness != "" && defaults.CanonicalHarnessName(orig.ResolvedHarness()) != defaults.CanonicalHarnessName(next.Harness) {
		return false
	}
	if next.Payload.Prompt != "" && orig.Payload.Prompt != next.Payload.Prompt {
		return false
	}
	if next.TimeoutSec > 0 && orig.TimeoutSec != next.TimeoutSec {
		return false
	}
	if next.ProjectRelPath != "" && orig.ProjectRelPath != next.ProjectRelPath && next.ProjectRelPath != p.RelPath {
		return false
	}
	if orig.VCSAndScope.ReadOnly != next.VCSAndScope.ReadOnly {
		return false
	}
	if !slices.Equal(normalizeSet(orig.VCSAndScope.AllowedWritePaths), normalizeSet(next.VCSAndScope.AllowedWritePaths)) {
		return false
	}
	if !slices.Equal(normalizeSet(orig.References), normalizeSet(next.References)) {
		return false
	}
	if orig.VCSAndScope.BaselineCommit != "" && next.VCSAndScope.BaselineCommit != "" && orig.VCSAndScope.BaselineCommit != next.VCSAndScope.BaselineCommit {
		return false
	}
	return true
}

func (s *Control) downloadURLFor(host, path string) string {
	s.mu.Lock()
	h := s.hosts[host]
	p := s.peers[host]
	s.mu.Unlock()
	// 兼容尚未升级的 v1 worker（host.hello 不含 binary_hash），用其连接 WebSocket 时的 r.Host 补全绝对地址。
	if h.BinaryHash == "" && p != nil && p.downloadBase != "" {
		return p.downloadBase + path
	}
	return path
}
