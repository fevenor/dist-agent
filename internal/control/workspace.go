package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
	"gopkg.in/yaml.v3"
)

type ProjectView struct {
	Source          string               `json:"source,omitempty"` // disk | discovered | session
	RemoteSkillMeta []protocol.SkillMeta `json:"-"`
	HasAgentsMD     bool                 `json:"has_agents_md"`
	RemotePath      string               `json:"remote_path,omitempty"`
	AssetCounts     map[string]int       `json:"asset_counts,omitempty"`
	defaults.Project
	AnchorPath      string    `json:"anchor_path,omitempty"`
	RemoteSkills    []string  `json:"remote_skills"`
	LocalSkills     []string  `json:"local_skills"`
	HasOpenSpec     bool      `json:"has_openspec"`
	TmpCount        int       `json:"tmp_count"`
	TmpBytes        int64     `json:"tmp_bytes"`
	LastRefreshedAt time.Time `json:"last_refreshed_at,omitempty"`
}

var remoteProjectID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,24}$`)

type AttachRequest struct {
	HostID     string `json:"host_id"`
	RelPath    string `json:"rel_path"`
	ProjectID  string `json:"project_id"`
	MCPBackend string `json:"mcp_backend"`
}

func (s *Control) saveProjectsLocked() error {
	list := []defaults.Project{}
	for _, p := range s.projects {
		if !s.diskProjects[p.ID] {
			continue
		}
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	b, err := yaml.Marshal(map[string]any{"projects": list})
	if err != nil {
		return err
	}
	return worker.AtomicWrite(filepath.Join(s.Home, "projects.yaml"), b, 0600)
}
func (s *Control) Attach(ctx context.Context, q AttachRequest) (ProjectView, error) {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if !remoteProjectID.MatchString(q.ProjectID) {
		return ProjectView{}, errors.New("远端 project_id 必须以字母或数字开头，仅含字母、数字、下划线和短横线，最多 25 字符（为 remote- 前缀预留 MCP 名称的 32 字符上限）")
	}
	if !defaults.ValidID(q.HostID) {
		return ProjectView{}, errors.New("需要合法 host_id")
	}
	if err := defaults.ValidRelative(q.RelPath); err != nil {
		return ProjectView{}, err
	}
	if q.MCPBackend == "" {
		s.mu.Lock()
		q.MCPBackend = s.Config.DefaultMCPBackend
		s.mu.Unlock()
	}
	if q.MCPBackend != "serena" && q.MCPBackend != "desktop-commander" && q.MCPBackend != "none" {
		return ProjectView{}, errors.New("非法 mcp_backend")
	}
	p := defaults.Project{ID: q.ProjectID, RelPath: q.RelPath, PrimaryHost: q.HostID, MCPBackend: q.MCPBackend}
	s.mu.Lock()
	old, had := s.projects[p.ID]
	p.References, p.Workflow = old.References, old.Workflow
	for id, other := range s.projects {
		if id != p.ID && other.RelPath == p.RelPath {
			s.mu.Unlock()
			return ProjectView{}, errors.New("锚点路径已经关联另一项目")
		}
	}
	if had && (old.RelPath != p.RelPath || old.PrimaryHost != p.PrimaryHost) {
		s.mu.Unlock()
		return ProjectView{}, errors.New("project_id 已关联其他工作区")
	}
	s.projects[p.ID] = p
	persisted := s.diskProjects[p.ID]
	s.diskProjects[p.ID] = true
	err := s.saveProjectsLocked()
	if err != nil {
		s.diskProjects[p.ID] = persisted
		if had {
			s.projects[p.ID] = old
		} else {
			delete(s.projects, p.ID)
		}
	}
	s.mu.Unlock()
	if err != nil {
		return ProjectView{}, err
	}
	err = s.refreshProject(ctx, p)
	if err != nil {
		s.mu.Lock()
		s.diskProjects[p.ID] = persisted
		if had {
			s.projects[p.ID] = old
		} else {
			delete(s.projects, p.ID)
		}
		rollback := s.saveProjectsLocked()
		s.mu.Unlock()
		if rollback != nil {
			return ProjectView{}, errors.Join(err, rollback)
		}
		return ProjectView{}, err
	}
	s.mu.Lock()
	view := s.projectViews[p.ID]
	s.mu.Unlock()
	return view, nil
}
func (s *Control) refreshProject(ctx context.Context, p defaults.Project) error {
	if p.PrimaryHost == "control-local" {
		return errors.New("主控本机工作副本不创建远端锚点")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := s.configureProject(ctx, p.PrimaryHost, p); err != nil {
		return err
	}
	data, err := s.Call(ctx, p.PrimaryHost, "project.meta_pull", protocol.ProjectMetaPull{ProjectID: p.ID})
	if err != nil {
		return err
	}
	var meta ProjectMeta
	if err = json.Unmarshal(data, &meta); err != nil {
		return err
	}
	if err = s.Anchor(p, &meta); err != nil {
		return err
	}
	dir, err := s.anchorDir(p)
	if err != nil {
		return err
	}
	view := ProjectView{RemoteSkillMeta: meta.Skills, HasAgentsMD: meta.HasAgentsMD || meta.AgentsMD != "", RemotePath: meta.ProjectPath, Project: p, AnchorPath: dir, RemoteSkills: []string{}, LocalSkills: []string{}, HasOpenSpec: meta.HasOpenSpec, LastRefreshedAt: time.Now().UTC()}
	for _, skill := range meta.Skills {
		view.RemoteSkills = append(view.RemoteSkills, skill.Name)
	}
	s.mu.Lock()
	s.projects[p.ID] = p
	s.projectViews[p.ID] = view
	s.mu.Unlock()
	return nil
}

// 仅替换磁盘维护的条目，保留 Worker 自动发现的项目。解析失败时不动现有映射。
func (s *Control) reloadProjects() error {
	list, err := defaults.LoadProjects(filepath.Join(s.Home, "projects.yaml"))
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	paths := map[string]bool{}
	for _, p := range list {
		if ids[p.ID] || paths[p.RelPath] {
			return errors.New("项目编号或锚点路径重复")
		}
		ids[p.ID], paths[p.RelPath] = true, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, managed := range s.diskProjects {
		if managed && !ids[id] {
			delete(s.projectViews, id)
			// R16：移除磁盘覆盖后，若该项仍处于发现态或会话态，则回退保留其来源而不误删。
			if s.discoveredProjects[id] || s.sessionProjects[id] {
				if p, ok := s.projects[id]; ok {
					p.References = nil
					p.Workflow = ""
					s.projects[id] = p
				}
			} else {
				delete(s.projects, id)
			}
		}
	}
	for _, p := range list {
		if old := s.projectLocked(p.ID); old.RelPath != p.RelPath || old.PrimaryHost != p.PrimaryHost {
			delete(s.projectViews, p.ID)
		}
		s.projects[p.ID] = p
	}
	s.diskProjects = ids
	return nil
}
func (s *Control) Refresh(ctx context.Context, id string) ([]string, map[string]string) {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	refreshed := []string{}
	failures := map[string]string{}
	if err := s.reloadProjects(); err != nil {
		failures["projects.yaml"] = err.Error()
		return refreshed, failures
	}
	if err := EnsureSharedAnchorAssets(s.Home); err != nil {
		failures["shared"] = err.Error()
		return refreshed, failures
	}
	s.mu.Lock()
	ids := []string{}
	if id != "" {
		if _, ok := s.projects[id]; !ok {
			failures[id] = "未知项目"
		} else {
			ids = append(ids, id)
		}
	} else {
		for id := range s.projects {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	sort.Strings(ids)
	for _, id := range ids {
		if err := s.refreshProject(ctx, s.Project(id)); err != nil {
			failures[id] = err.Error()
		} else {
			refreshed = append(refreshed, id)
		}
	}
	return refreshed, failures
}
func (s *Control) browse(ctx context.Context, q protocol.BrowseRequest) (protocol.BrowseResponse, error) {
	var out protocol.BrowseResponse
	if !defaults.ValidID(q.HostID) {
		return out, errors.New("需要合法 host_id")
	}
	data, err := s.Call(ctx, q.HostID, "fs.browse", q)
	if err != nil {
		return out, err
	}
	if err = json.Unmarshal(data, &out); err != nil {
		return out, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range out.Entries {
		for id, p := range s.projects {
			if p.PrimaryHost == q.HostID && p.RelPath == out.Entries[i].RelPath {
				out.Entries[i].AlreadyMapped = true
				out.Entries[i].ProjectID = id
			}
		}
	}
	return out, nil
}
func (s *Control) projectStats(p defaults.Project, view ProjectView) ProjectView {
	view.Project = p
	if view.RemoteSkills == nil {
		view.RemoteSkills = []string{}
	}
	view.LocalSkills = []string{}
	dir, err := s.anchorDir(p)
	if err != nil {
		return view
	}
	if _, err = os.Stat(filepath.Join(dir, "AGENTS.md")); err != nil {
		return view
	}
	view.AnchorPath = dir
	entries, _ := os.ReadDir(filepath.Join(dir, ".agents", "skills"))
	for _, e := range entries {
		view.LocalSkills = append(view.LocalSkills, e.Name())
	}
	view.TmpCount, view.TmpBytes = 0, 0
	_ = filepath.WalkDir(filepath.Join(dir, "tmp"), func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			view.TmpCount++
			if info, e := d.Info(); e == nil {
				view.TmpBytes += info.Size()
			}
		}
		return nil
	})
	return view
}
