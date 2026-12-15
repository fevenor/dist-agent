package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

// 临时授权只驻留内存，在途任务亦须逐次校验。
type grantKey struct{ Source, Owner, Project string }
type writeGrant struct {
	Host, Root, Turn string
	Until            time.Time
}

func (g writeGrant) valid(p defaults.Project) bool {
	return g.Host == p.PrimaryHost && g.Root == p.RelPath && g.Until.After(time.Now())
}

type Grant struct {
	Turn    string `json:"turn_id,omitempty"`
	Host    string `json:"host_id,omitempty"`
	Root    string `json:"project_rel_path,omitempty"`
	Source  string `json:"source"`
	Owner   string `json:"owner_session_id"`
	Project string `json:"project_id"`
	Action  string `json:"action"`
	Scope   string `json:"scope,omitempty"`
}

// 目录关联仅验证真实目录。只读查询本身不写配置，也不创建本地锚点。
func (s *Control) associate(ctx context.Context, q Grant) error {
	if q.Action != "write" && q.Action != "add" {
		return s.grant(q)
	}
	if !defaults.ValidID(q.Owner) || !remoteProjectID.MatchString(q.Project) || q.Project == q.Source {
		return errors.New("需要不同的项目和会话编号")
	}
	s.mu.Lock()
	p, err := s.resolveDirectoryLocked(q.Source, q.Project, q.Host, q.Root)
	_, known := s.projects[q.Project]
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if !known {
		if q.Root == "" {
			return errors.New("未登记目录请指定 project_rel_path")
		}
		if _, err = s.browse(ctx, protocol.BrowseRequest{HostID: p.PrimaryHost, RelPath: p.RelPath}); err != nil {
			return err
		}
		s.mu.Lock()
		if _, exists := s.projects[p.ID]; exists {
			old := s.projectLocked(p.ID)
			if old.PrimaryHost != p.PrimaryHost || old.RelPath != p.RelPath {
				s.mu.Unlock()
				return errors.New("项目映射已变化")
			}
		} else {
			s.projects[p.ID] = p
		}
		s.mu.Unlock()
	}
	return s.grant(q)
}
func (s *Control) grant(q Grant) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !defaults.ValidID(q.Owner) || q.Project == q.Source || !s.isCrossHostProjectLocked(q.Source) || !s.isCrossHostProjectLocked(q.Project) {
		return errors.New("需要两个不同的远端项目和会话编号")
	}
	k := grantKey{q.Source, q.Owner, q.Project}
	if q.Action == "remove" {
		delete(s.grants, k)
		return nil
	}
	if q.Action == "revoke" {
		if q.Turn == "" || s.writes[k].Turn == q.Turn {
			delete(s.writes, k)
		}
		return nil
	}
	p, err := s.resolveDirectoryLocked(q.Source, q.Project, q.Host, q.Root)
	if err != nil {
		return err
	}
	now := time.Now()
	for key, g := range s.writes {
		if !g.Until.After(now) {
			delete(s.writes, key)
		}
	}
	for key, end := range s.grants {
		if !end.After(now) {
			delete(s.grants, key)
		}
	}
	if len(s.grants)+len(s.writes) >= 1024 {
		return errors.New("会话关联数量已达上限")
	}
	switch q.Action {
	case "write":
		if q.Scope != "turn" {
			return errors.New("写授权仅限本次对话任务")
		}
		if slices.ContainsFunc(s.projects[q.Source].References, func(r protocol.Reference) bool { return r.Project == q.Project }) {
			return errors.New("该项目已配置长期只读策略")
		}
		if s.writes == nil {
			s.writes = map[grantKey]writeGrant{}
		}
		s.writes[k] = writeGrant{p.PrimaryHost, p.RelPath, q.Turn, now.Add(time.Hour)}
	case "add":
		if q.Scope != "session" && q.Scope != "turn" {
			return errors.New("参考范围必须为 turn 或 session")
		}
		if s.grants == nil {
			s.grants = map[grantKey]time.Time{}
		}
		s.grants[k] = now.Add(24 * time.Hour)
	default:
		return errors.New("未知关联操作")
	}
	return nil
}
func (s *Control) devHostLocked(host string) bool {
	return defaults.ValidID(host) && host != "control-local" && s.Config.Hosts[host].SyncBundle != "walkthrough" && s.hosts[host].SyncBundle != "walkthrough"
}
func (s *Control) resolveDirectoryLocked(source, id, host, root string) (defaults.Project, error) {
	var empty defaults.Project
	if !s.isCrossHostProjectLocked(source) || !s.devHostLocked(s.projectLocked(source).PrimaryHost) {
		return empty, errors.New("仅普通开发工作区可跨项目查询")
	}
	if p, ok := s.projects[id]; ok {
		p = s.projectLocked(id)
		if host != "" && host != p.PrimaryHost || root != "" && root != p.RelPath {
			return empty, errors.New("目标主机或目录与项目登记不符")
		}
		host, root = p.PrimaryHost, p.RelPath
	} else if host == "" {
		host = s.projectLocked(source).PrimaryHost
	}
	if !s.devHostLocked(host) || defaults.ValidRelative(root) != nil || !(protocol.Reference{}).Allows(root, true) {
		return empty, errors.New("需要开发工作机和 projects_root 下的项目相对目录")
	}
	for other := range s.projects {
		p := s.projectLocked(other)
		if p.PrimaryHost != host {
			continue
		}
		if root == p.RelPath {
			if id != "" && id != other {
				return empty, fmt.Errorf("目录已登记为 %s", other)
			}
			return p, nil
		}
		if strings.HasPrefix(root, p.RelPath+"/") || strings.HasPrefix(p.RelPath, root+"/") {
			return empty, fmt.Errorf("请使用项目 %s 及项目内 path，避免目录重叠", other)
		}
	}
	if id == "" {
		id = path.Base(root)
	}
	if _, exists := s.projects[id]; exists {
		return empty, errors.New("目录名与已登记项目冲突，请指定独立项目 ID")
	}
	return defaults.Project{ID: id, PrimaryHost: host, RelPath: root, MCPBackend: "none"}, nil
}
func (s *Control) checkTargetLocked(q protocol.TaskDispatch, p defaults.Project) error {
	if q.SourceProject == "" || q.SourceProject == p.ID {
		return nil
	}
	if _, err := s.resolveDirectoryLocked(q.SourceProject, p.ID, q.TargetHost, p.RelPath); err != nil {
		return err
	}
	if !s.isCrossHostProjectLocked(p.ID) || q.Mode != "background" || q.SessionMode == "new_clean" || q.Execution != nil && q.Execution.Isolation == "clean" {
		return errors.New("跨项目派单仅支持普通后台入口和已关联目录")
	}
	if slices.ContainsFunc(s.projects[q.SourceProject].References, func(r protocol.Reference) bool { return r.Project == p.ID }) {
		return errors.New("该项目已配置长期只读策略")
	}
	if !s.writes[grantKey{q.SourceProject, q.OwnerSessionID, p.ID}].valid(p) {
		return errors.New("请用户在对话中明确授权修改目标项目，或重新授权已过期的任务")
	}
	return nil
}

func (s *Control) referenceLocked(source, owner, target, role string) (protocol.Reference, error) {
	if source == target || !s.isCrossHostProjectLocked(source) || !s.isCrossHostProjectLocked(target) {
		return protocol.Reference{}, errors.New("需要两个不同的已登记跨机项目")
	}
	if !s.devHostLocked(s.projectLocked(source).PrimaryHost) || !s.devHostLocked(s.projectLocked(target).PrimaryHost) {
		return protocol.Reference{}, errors.New("走查机不参与跨项目参考")
	}
	for _, r := range s.projects[source].References {
		if r.Project == target {
			if len(r.Roles) > 0 && !slices.Contains(r.Roles, role) {
				return r, fmt.Errorf("参考项目 %s 未开放给角色 %s", target, role)
			}
			return r, r.Validate()
		}
	}
	return protocol.Reference{Project: target, Access: "read"}, nil
}

func (s *Control) referenceFingerprintLocked(r protocol.Reference) string {
	target := s.projectLocked(r.Project)
	b, _ := json.Marshal([]any{target.PrimaryHost, target.RelPath, r})
	return Hash(b)
}

func (s *Control) bindReferencesLocked(q *protocol.TaskDispatch) error {
	q.ReferencePolicies = nil
	if len(q.References) == 0 {
		return nil
	}
	h := s.hosts[q.TargetHost]
	if q.Mode != "background" || q.SessionMode == "new_clean" || q.Execution != nil && q.Execution.Isolation == "clean" || h.SyncBundle == "walkthrough" {
		return errors.New("独立会话、桌面或走查任务不可自动加载参考项目")
	}
	if runtime := h.Entries[q.AgentName].Runtime; runtime != "dsh" && runtime != "codex" {
		return errors.New("执行入口不支持只读参考 MCP")
	}
	q.ReferencePolicies = make(map[string]string)
	for _, id := range q.References {
		r, err := s.referenceLocked(q.ProjectID, q.OwnerSessionID, id, q.Role)
		if err != nil {
			return err
		}
		if _, exists := q.ReferencePolicies[id]; exists {
			return errors.New("参考项目不能重复")
		}
		q.ReferencePolicies[id] = s.referenceFingerprintLocked(r)
	}
	return nil
}

func (s *Control) browseCode(ctx context.Context, q protocol.BrowseCode, dispatch bool) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if !dispatch && q.Action == "browse" {
		s.mu.Lock()
		if q.Host == "" {
			q.Host = s.projectLocked(q.Source).PrimaryHost
		}
		ok := s.isCrossHostProjectLocked(q.Source) && s.devHostLocked(s.projectLocked(q.Source).PrimaryHost) && s.devHostLocked(q.Host)
		s.mu.Unlock()
		if !ok || q.Root != "" && !(protocol.Reference{}).Allows(q.Root, true) {
			return nil, errors.New("仅允许浏览开发工作机的项目目录")
		}
		out, e := s.browse(ctx, protocol.BrowseRequest{HostID: q.Host, RelPath: q.Root})
		if e != nil {
			return nil, e
		}
		return json.Marshal(out)
	}
	s.mu.Lock()
	role := "orchestrator"
	var policy string
	q.Reference = nil
	if dispatch {
		t, ok := s.tasks[q.DispatchID]
		if !ok || t.State != protocol.StateRunning || !slices.Contains(t.Request.References, q.Project) {
			s.mu.Unlock()
			return nil, errors.New("任务未运行或未绑定此参考项目")
		}
		policy = t.Request.ReferencePolicies[q.Project]
		q.Source, q.Owner, role = t.Request.ProjectID, t.Request.OwnerSessionID, t.Request.Role
	}
	if !dispatch && q.Root != "" {
		p, e := s.resolveDirectoryLocked(q.Source, q.Project, q.Host, q.Root)
		if e != nil {
			s.mu.Unlock()
			return nil, e
		}
		q.Project, q.Host = p.ID, p.PrimaryHost
		_, registered := s.projects[p.ID]
		if !registered {
			q.Reference = &protocol.Reference{Project: q.Project, Access: "read"}
			s.mu.Unlock()
			return s.Call(ctx, p.PrimaryHost, "fs.code_path", q)
		}
	} else {
		q.Root = ""
	}
	target, err := s.crossHostProjectLocked(q.Project)
	if !dispatch && err == nil && q.Host != "" && target.PrimaryHost != q.Host {
		err = errors.New("请使用项目归属主机")
	}
	if !dispatch && err == nil && (q.Action == "git_status" || q.Action == "diff") {
		q.Root = target.RelPath
	}
	if err == nil && (q.Source != q.Project || dispatch) {
		var ref protocol.Reference
		ref, err = s.referenceLocked(q.Source, q.Owner, q.Project, role)
		if err == nil && dispatch && s.referenceFingerprintLocked(ref) != policy {
			err = errors.New("参考项目或授权范围已变化，需重新派单")
		}
		q.Reference = &ref
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if !dispatch && (q.Action == "git_status" || q.Action == "diff") {
		if q.Reference != nil && len(q.Reference.Paths) > 0 {
			return nil, errors.New("受路径限制的项目不提供全仓 Git 信息")
		}
		if q.Reference == nil {
			q.Reference = &protocol.Reference{Project: q.Project, Access: "read"}
		}
		return s.Call(ctx, target.PrimaryHost, "fs.code_path", q)
	}
	if q.Action != "read" && q.Action != "list" && q.Action != "search" {
		return nil, errors.New("只读工具不支持该操作")
	}
	if q.Path == "" {
		q.Path = "."
	}
	if q.Reference != nil && !q.Reference.Allows(q.Path, q.Action != "read") {
		return nil, errors.New("路径不在授权范围内")
	}
	if q.Root != "" && q.Reference != nil {
		return s.Call(ctx, target.PrimaryHost, "fs.code_path", q)
	}
	q.Root = ""
	if err = s.configureProject(ctx, target.PrimaryHost, target); err != nil {
		return nil, err
	}
	return s.Call(ctx, target.PrimaryHost, "fs.code", q)
}

func (s *Control) codeHandler(dispatch bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var q protocol.BrowseCode
		if err := protocol.Decode(w, r, &q); err != nil {
			localResult(w, nil, err)
			return
		}
		data, err := s.browseCode(r.Context(), q, dispatch)
		localResult(w, data, err)
	}
}
