package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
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
	Notice          string             `json:"notice,omitempty"`
}
type TaskView struct {
	Request           protocol.TaskDispatch `json:"request"`
	Event             protocol.TaskEvent    `json:"event"`
	State             protocol.TaskState    `json:"state"`
	OutOfScopeWarning bool                  `json:"out_of_scope_warning"`
	OutOfScopeFiles   []string              `json:"out_of_scope_files,omitempty"`
}
type peer struct {
	conn    *websocket.Conn
	pending map[string]chan protocol.CommandResult
}
type Control struct {
	Home, Version string
	Config        defaults.ControlConfig
	Local         *worker.Worker
	mu            sync.Mutex
	hosts         map[string]HostView
	tasks         map[string]TaskView
	projects      map[string]defaults.Project
	peers         map[string]*peer
	candidates    map[string]protocol.Candidate
	bundles       map[string]Bundle
	cua           map[string]*RemoteMCP
}

func New(home string, c defaults.ControlConfig, version string) (*Control, error) {
	projects, e := defaults.LoadProjects(home + "/projects.yaml")
	if e != nil {
		return nil, e
	}
	s := &Control{Home: home, Config: c, Version: version, hosts: map[string]HostView{}, tasks: map[string]TaskView{}, projects: map[string]defaults.Project{}, peers: map[string]*peer{}, candidates: map[string]protocol.Candidate{}, bundles: map[string]Bundle{}, cua: map[string]*RemoteMCP{}}
	for _, p := range projects {
		s.projects[p.ID] = p
	}
	for id, h := range c.Hosts {
		s.hosts[id] = HostView{HostHello: protocol.HostHello{HostID: id}, State: protocol.HostOffline, DisplayName: h.DisplayName, SyncBundle: h.SyncBundle}
	}
	return s, nil
}
func (s *Control) Project(id string) defaults.Project {
	s.mu.Lock()
	defer s.mu.Unlock()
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
func (s *Control) Call(ctx context.Context, host, kind string, payload any) (json.RawMessage, error) {
	if host == "control-local" && s.Local != nil {
		b, _ := json.Marshal(payload)
		data, e := s.Local.HandleCommand(ctx, kind, b)
		if e != nil {
			return nil, e
		}
		return json.Marshal(data)
	}
	s.mu.Lock()
	p := s.peers[host]
	if p == nil {
		s.mu.Unlock()
		return nil, errors.New("主机未连接")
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
			return nil, errors.New(result.Error)
		}
		return result.Data, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("等待工作机应答中断，须查询原任务再决定下一步: %w", ctx.Err())
	}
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
	old := s.peers[h.HostID]
	if p != nil {
		s.peers[h.HostID] = p
	}
	s.hosts[h.HostID] = HostView{HostHello: h, State: protocol.HostOnline, DisplayName: meta.DisplayName, SyncBundle: meta.SyncBundle, VersionMismatch: h.DaemonVersion != s.Version, LastSeen: time.Now()}
	for _, run := range h.ActiveRuns {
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
		s.recordLocked(h.HostID, q, ev)
	}
	for id, c := range h.Candidates {
		s.candidates[id] = c
	}
	s.recomputeHostLocked(h.HostID)
	s.mu.Unlock()
	if old != nil && old != p {
		_ = old.conn.Close(websocket.StatusNormalClosure, "主机已建立新连接")
	}
	go func() {
		for _, info := range h.Projects {
			project := s.Project(info.ID)
			if project.PrimaryHost != h.HostID {
				continue
			}
			if project.RelPath == project.ID && info.RelPath != "" {
				project.RelPath = info.RelPath
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, configErr := s.Call(ctx, h.HostID, "project.configure", project)
			cancel()
			if configErr != nil {
				s.notice(h.HostID, "项目配置失败: "+configErr.Error())
				continue
			}
			if e := s.Anchor(project, h.MCPBaseURL); e != nil {
				s.notice(h.HostID, "锚点生成失败: "+e.Error())
			}
		}
		if e := s.syncHost(context.Background(), h.HostID, false); e != nil {
			s.notice(h.HostID, "同步失败: "+e.Error())
		}
	}()
	for _, r := range h.ActiveRuns {
		if r.Result != nil && protocol.IsTerminal(r.Result.Event) {
			go s.ack(h.HostID, r.DispatchID)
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
	old, ok := s.tasks[e.DispatchID]
	if ok {
		if old.Request.TargetHost != "" && old.Request.TargetHost != host {
			return
		}
		if protocol.IsTerminal(old.Event.Event) && !protocol.IsTerminal(e.Event) {
			return
		}
		if q.TaskID == "" {
			q = old.Request
		}
	}
	q.TargetHost = host
	t := TaskView{Request: q, Event: e, State: protocol.DeriveTaskState(s.hosts[host].State, e.Facts, e.Event)}
	for _, file := range e.ChangedFiles {
		allowed := false
		for _, pattern := range q.VCSAndScope.AllowedWritePaths {
			if match, err := doublestar.Match(pattern, file); err == nil && match {
				allowed = true
				break
			}
		}
		if !allowed {
			t.OutOfScopeFiles = append(t.OutOfScopeFiles, file)
		}
	}
	t.OutOfScopeWarning = len(t.OutOfScopeFiles) > 0
	s.tasks[e.DispatchID] = t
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
func (s *Control) ack(host, id string) {
	s.mu.Lock()
	remote := s.cua[id]
	delete(s.cua, id)
	s.mu.Unlock()
	if remote != nil {
		defer remote.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, _ = s.Call(ctx, host, "task.ack_done", map[string]string{"dispatch_id": id})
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
			go s.ack(host, e.DispatchID)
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
			if ok && !protocol.IsTerminal(t.Event.Event) {
				t.Event.SessionID = e.SessionID
				t.Event.Facts.ProcessAlive = true
				t.State = protocol.StateRunning
				s.tasks[e.DispatchID] = t
				s.recomputeHostLocked(host)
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
			s.tasks[id] = t
		}
	}
	for _, ch := range p.pending {
		select {
		case ch <- protocol.CommandResult{Error: "工作机连接断开；请先查询原任务状态"}:
		default:
		}
	}
}
func (s *Control) Dispatch(ctx context.Context, q protocol.TaskDispatch) (json.RawMessage, error) {
	if !defaults.ValidID(q.ProjectID) {
		return nil, errors.New("需要合法 project_id")
	}
	p := s.Project(q.ProjectID)
	if q.TargetHost == "" {
		q.TargetHost = p.PrimaryHost
	}
	if q.TargetHost == "" {
		return nil, errors.New("未指定目标主机且没有默认主工作机")
	}
	if q.DispatchID == "" {
		q.DispatchID = "dsp-" + protocol.ID()
	}
	if q.TaskID == "" {
		q.TaskID = "tsk-" + protocol.ID()
	}
	if q.ProjectRelPath == "" {
		q.ProjectRelPath = p.RelPath
	}
	if q.Mode == "" {
		q.Mode = "background"
	}
	if q.SessionMode == "" {
		q.SessionMode = "new"
	}
	if q.TimeoutSec <= 0 {
		q.TimeoutSec = 3600
	}
	if q.Payload.CompletionMode == "" {
		if q.Mode == "desktop" {
			q.Payload.CompletionMode = "hook"
		} else {
			q.Payload.CompletionMode = "process_exit"
		}
	}
	s.mu.Lock()
	existing, found := s.tasks[q.DispatchID]
	if found {
		a, _ := json.Marshal(existing.Request)
		b, _ := json.Marshal(q)
		if string(a) != string(b) {
			s.mu.Unlock()
			return nil, errors.New("dispatch_id 已用于不同任务")
		}
	} else {
		s.tasks[q.DispatchID] = TaskView{Request: q, State: protocol.StateUnknown}
	}
	s.mu.Unlock()
	if _, e := s.Call(ctx, q.TargetHost, "project.configure", p); e != nil {
		return nil, e
	}
	return s.Call(ctx, q.TargetHost, "task.dispatch", q)
}
