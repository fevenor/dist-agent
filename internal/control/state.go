package control

import (
	"context"
	"dist-agent/internal/worker"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func (s *Control) state(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.trimTerminalTasksLocked(time.Now()) {
		s.notifyWaitersLocked()
	}
	tasks := []TaskView{}
	for _, t := range s.tasks {
		if id := r.URL.Query().Get("dispatch_id"); id != "" && id != t.Request.DispatchID {
			continue
		}
		if project := r.URL.Query().Get("project_id"); project != "" && project != t.Request.ProjectID {
			continue
		}
		if owner := r.URL.Query().Get("owner_session_id"); owner != "" && owner != t.Request.OwnerSessionID {
			continue
		}
		tasks = append(tasks, t)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].StartedAt.Before(tasks[j].StartedAt) })
	hosts := map[string]HostView{}
	for id, h := range s.hosts {
		hosts[id] = h
	}
	candidates := map[string]protocol.Candidate{}
	for id, c := range s.candidates {
		candidates[id] = c
	}
	projects := map[string]defaults.Project{}
	views := map[string]ProjectView{}
	for id, p := range s.projects {
		if p.RelPath == "" {
			p.RelPath = id
		}
		if p.PrimaryHost == "" {
			p.PrimaryHost = s.Config.DefaultPrimaryHost
		}
		if p.MCPBackend == "" {
			p.MCPBackend = s.Config.DefaultMCPBackend
		}
		projects[id] = p
		views[id] = s.projectViews[id]
	}
	workflows := []Workflow{}
	for _, f := range s.workflows {
		workflows = append(workflows, f)
	}
	sort.Slice(workflows, func(i, j int) bool { return workflows[i].CreatedAt.Before(workflows[j].CreatedAt) })
	bundles := map[string]any{}
	for id, b := range s.bundles {
		bundles[id] = map[string]any{"hash": b.Hash, "files": b.Files}
	}
	syncState := map[string]any{"cron": s.Config.SyncCron, "next_run_at": s.nextSync, "last_run_at": s.lastSync, "bundles": bundles}
	settings := s.settingsLocked()
	s.mu.Unlock()
	for id, p := range projects {
		view := s.projectStats(p, views[id])
		inventory := s.assetInventory(&p, view, hosts[p.PrimaryHost], false)
		view.AssetCounts = map[string]int{"skills": len(inventory.Skills), "mcp": len(inventory.MCP), "agents_docs": len(inventory.AgentsDocs)}
		views[id] = view
	}
	shared := filepath.Join(s.Home, "anchor-shared")
	b, _ := os.ReadFile(filepath.Join(shared, "AGENTS.md"))
	hash, _ := protocol.BinaryInfo()
	globalAssets := s.assetInventory(nil, ProjectView{}, HostView{}, false)
	protocol.JSON(w, 200, map[string]any{"version": s.Version, "control_binary_hash": hash, "hosts": hosts, "tasks": tasks, "candidates": candidates, "projects": views, "workflows": workflows, "release": s.releaseState(), "sync": syncState, "settings": settings, "assets": map[string]any{"anchor_shared_dir": shared, "shared_agents_md_hash": Hash(b), "managed_skills": []string{"dist-orchestrator", "dist-workflow"}, "skills_count": len(globalAssets.Skills), "anchor_shared_skills_count": len(globalAssets.Skills), "agents_docs_count": len(globalAssets.AgentsDocs)}})
}

type AssetDocument struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Group           string `json:"group"`
	Path            string `json:"path"`
	Content         string `json:"content,omitempty"`
	OfflineDegraded bool   `json:"offline_degraded,omitempty"`
}
type AssetInventory struct {
	ProjectID       string           `json:"project_id"`
	Skills          []AssetDocument  `json:"skills"`
	MCP             []map[string]any `json:"mcp"`
	AgentsDocs      []AssetDocument  `json:"agents_docs"`
	OfflineDegraded bool             `json:"offline_degraded,omitempty"`
}

func homePath(name string) string {
	home, err := os.UserHomeDir()
	if err == nil {
		rel, e := filepath.Rel(home, name)
		if e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "~/" + filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(name)
}
func assetFile(name string, content bool) (string, bool) {
	f, err := os.Open(name)
	if err != nil {
		return "", false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	if !content {
		return "", true
	}
	b, err := io.ReadAll(io.LimitReader(f, (64<<10)+1))
	if err != nil {
		return "", false
	}
	return worker.BoundedText(string(b), 64<<10), true
}
func (s *Control) assetInventory(p *defaults.Project, view ProjectView, host HostView, content bool) AssetInventory {
	out := AssetInventory{Skills: []AssetDocument{}, MCP: []map[string]any{}, AgentsDocs: []AssetDocument{}}
	addDoc := func(id, group, name string) {
		text, ok := assetFile(name, content)
		if ok {
			out.AgentsDocs = append(out.AgentsDocs, AssetDocument{ID: id, Name: filepath.Base(name), Group: group, Path: homePath(name), Content: text})
		}
	}
	shared := filepath.Join(s.Home, "anchor-shared", "skills")
	addSkills := func(dir, group string, skipShared bool) {
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			name := filepath.Join(dir, entry.Name(), "SKILL.md")
			if skipShared {
				real, e := filepath.EvalSymlinks(name)
				sharedReal, se := filepath.EvalSymlinks(shared)
				if e == nil && se == nil {
					rel, re := filepath.Rel(sharedReal, real)
					if re == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
						continue
					}
				}
			}
			text, ok := assetFile(name, content)
			if ok {
				out.Skills = append(out.Skills, AssetDocument{ID: group + ":" + entry.Name(), Name: entry.Name(), Group: group, Path: homePath(name), Content: text})
			}
		}
	}
	addSkills(shared, "anchor-shared", false)
	addSkills(filepath.Join(s.Home, "global-sync", "skills"), "global-sync", false)
	if p != nil {
		out.ProjectID = p.ID
		dir, _ := s.anchorDir(*p)
		addSkills(filepath.Join(dir, ".agents", "skills"), "project-local", true)
		remotePath := view.RemotePath
		if remotePath == "" {
			remotePath = "~/projects/" + p.RelPath
		}
		meta := view.RemoteSkillMeta
		if len(meta) == 0 {
			for _, name := range view.RemoteSkills {
				meta = append(meta, protocol.SkillMeta{Name: name})
			}
		}
		for _, skill := range meta {
			out.Skills = append(out.Skills, AssetDocument{ID: "remote:" + skill.Name, Name: skill.Name, Group: "remote-project", Path: p.PrimaryHost + ":" + remotePath + "/" + skill.RelPath, Content: skill.Content})
		}
		if view.HasAgentsMD {
			out.AgentsDocs = append(out.AgentsDocs, AssetDocument{ID: "project-remote", Name: "AGENTS.md", Group: "remote-project", Path: p.PrimaryHost + ":" + remotePath + "/AGENTS.md"})
		}
		addDoc("project-anchor", "project-local", filepath.Join(dir, "AGENTS.local.md"))
		if cfg, ok := defaults.DefaultMCPUpstreams()[p.MCPBackend]; ok && p.MCPBackend != "none" {
			out.MCP = append(out.MCP, map[string]any{"id": "remote-" + p.ID, "backend": p.MCPBackend, "host_id": p.PrimaryHost, "read_only": host.ReadOnly[p.ID], "read_tools": cfg.ReadTools, "write_tools": cfg.WriteTools, "deny_tools": cfg.DenyTools, "policy_source": "defaults", "host_state": host.State, "endpoints": host.MCPEndpoints.Code})
		}
	}
	for _, doc := range [][3]string{{"orchestrator-local", "control-local", "orchestrator.local.md"}, {"anchor-shared", "anchor-shared", "anchor-shared/AGENTS.md"}, {"global-sync", "global-sync", "global-sync/AGENTS.md"}, {"walkthrough-sync", "walkthrough-sync", "walkthrough-sync/AGENTS.md"}} {
		addDoc(doc[0], doc[1], filepath.Join(s.Home, doc[2]))
	}
	return out
}
func (s *Control) assets(ctx context.Context, id string) (AssetInventory, error) {
	s.mu.Lock()
	_, exists := s.projects[id]
	view := s.projectViews[id]
	s.mu.Unlock()
	if id != "" && !exists {
		return AssetInventory{}, errors.New("未知项目")
	}
	var p *defaults.Project
	var host HostView
	var remote protocol.ProjectMeta
	degraded := false
	if id != "" {
		project := s.Project(id)
		p = &project
		s.mu.Lock()
		host = s.hosts[p.PrimaryHost]
		s.mu.Unlock()
		if host.State == protocol.HostOnline || host.State == protocol.HostBusy {
			bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
			data, err := s.Call(bounded, p.PrimaryHost, "project.meta_pull", protocol.ProjectMetaPull{ProjectID: id, IncludeContent: true})
			cancel()
			if err == nil {
				err = json.Unmarshal(data, &remote)
			}
			if err == nil {
				view.RemoteSkillMeta = remote.Skills
				view.HasAgentsMD = remote.HasAgentsMD || remote.AgentsMD != ""
				view.RemotePath = remote.ProjectPath
				view.RemoteSkills = []string{}
				for _, skill := range remote.Skills {
					view.RemoteSkills = append(view.RemoteSkills, skill.Name)
				}
				cached := view
				cached.RemoteSkillMeta = append([]protocol.SkillMeta(nil), remote.Skills...)
				for i := range cached.RemoteSkillMeta {
					cached.RemoteSkillMeta[i].Content = ""
				}
				s.mu.Lock()
				s.projectViews[id] = cached
				s.mu.Unlock()
			} else {
				degraded = true
			}
		} else {
			degraded = true
		}
	}
	out := s.assetInventory(p, view, host, true)
	out.OfflineDegraded = degraded
	for i := range out.Skills {
		if out.Skills[i].Group == "remote-project" {
			out.Skills[i].OfflineDegraded = degraded
		}
	}
	for i := range out.AgentsDocs {
		if out.AgentsDocs[i].ID != "project-remote" {
			continue
		}
		out.AgentsDocs[i].Content = remote.AgentsMD
		if degraded {
			dir, _ := s.anchorDir(*p)
			out.AgentsDocs[i].Content, _ = assetFile(filepath.Join(dir, "AGENTS.local.md"), true)
			out.AgentsDocs[i].OfflineDegraded = true
		}
	}
	// UI 原文预览只来自明确规则/技能文件；额外防止配置 Token 被误写进文档后泄露。
	s.mu.Lock()
	token := s.Config.AuthToken
	s.mu.Unlock()
	for _, docs := range [][]AssetDocument{out.Skills, out.AgentsDocs} {
		for i := range docs {
			if token != "" {
				docs[i].Content = strings.ReplaceAll(docs[i].Content, token, "<auth_token>")
			}
			docs[i].Content = worker.BoundedText(docs[i].Content, 64<<10)
		}
	}
	return out, nil
}
