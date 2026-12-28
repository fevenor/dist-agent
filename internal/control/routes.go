package control

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dist-agent/internal/protocol"
)

func (s *Control) workspaceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /local/hosts", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			HostID      string `json:"host_id"`
			DisplayName string `json:"display_name"`
			SyncBundle  string `json:"sync_bundle"`
		}
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		h, e := s.RegisterHost(q.HostID, q.DisplayName, q.SyncBundle)
		respond(w, map[string]any{"host": h}, e)
	})
	mux.HandleFunc("GET /local/host-onboarding", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		out, e := s.hostOnboarding(r.URL.Query().Get("host_id"), r.URL.Query().Get("sync_bundle"), r.URL.Query().Get("include_token") == "true")
		respond(w, out, e)
	})
	mux.HandleFunc("GET /local/releases/{platform}", s.serveRelease)
	mux.HandleFunc("GET /local/assets", func(w http.ResponseWriter, r *http.Request) {
		out, e := s.assets(r.Context(), r.URL.Query().Get("project_id"))
		respond(w, out, e)
	})
	for route, command := range map[string]string{"list": "fs.project_list", "stat": "fs.project_stat", "read": "fs.project_read", "read-bytes": "fs.project_read_bytes", "search": "fs.project_search"} {
		mux.HandleFunc("POST /local/files/"+route, func(w http.ResponseWriter, r *http.Request) {
			var q map[string]json.RawMessage
			if e := protocol.Decode(w, r, &q); e != nil {
				localResult(w, nil, e)
				return
			}
			var id string
			_ = json.Unmarshal(q["project_id"], &id)
			p, e := s.crossHostProject(id)
			if e != nil {
				localResult(w, nil, e)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
			defer cancel()
			data, e := s.Call(ctx, p.PrimaryHost, command, q)
			localResult(w, data, e)
		})
	}
	mux.HandleFunc("POST /local/browse", func(w http.ResponseWriter, r *http.Request) {
		var q protocol.BrowseRequest
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		ctx, c := context.WithTimeout(r.Context(), 30*time.Second)
		defer c()
		data, e := s.browse(ctx, q)
		respond(w, data, e)
	})
	mux.HandleFunc("POST /local/workspace/attach", func(w http.ResponseWriter, r *http.Request) {
		var q AttachRequest
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		ctx, c := context.WithTimeout(r.Context(), time.Minute)
		defer c()
		p, e := s.Attach(ctx, q)
		respond(w, map[string]any{"ok": true, "project": p, "anchor_path": p.AnchorPath, "title": p.ID}, e)
	})
	mux.HandleFunc("POST /local/workspace/refresh", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ProjectID string `json:"project_id"`
		}
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		refreshed, failures := s.Refresh(r.Context(), q.ProjectID)
		result := map[string]any{"ok": len(failures) == 0, "refreshed": refreshed, "errors": failures}
		if len(failures) > 0 {
			ids := make([]string, 0, len(failures))
			for id := range failures {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			messages := make([]string, 0, len(ids))
			for _, id := range ids {
				messages = append(messages, id+": "+failures[id])
			}
			result["error"] = strings.Join(messages, "; ")
		}
		protocol.JSON(w, 200, result)
	})
	mux.HandleFunc("POST /local/workspace/clean-tmp", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ProjectID  string `json:"project_id"`
			WorkflowID string `json:"workflow_id"`
			Force      bool   `json:"force"`
		}
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		n, e := s.CleanAnchorTmp(s.Home, s.Project(q.ProjectID).RelPath, q.WorkflowID, q.Force)
		respond(w, map[string]any{"ok": true, "removed": n}, e)
	})
	mux.HandleFunc("POST /local/diff", func(w http.ResponseWriter, r *http.Request) {
		var q protocol.DiffRequest
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		// 只读审查差异同样只面向已登记的跨机项目。
		p, e := s.crossHostProject(q.ProjectID)
		if e != nil {
			localResult(w, nil, e)
			return
		}
		if q.HostID == "" {
			q.HostID = p.PrimaryHost
		}
		ctx, c := context.WithTimeout(r.Context(), time.Minute)
		defer c()
		data, e := s.Call(ctx, q.HostID, "task.diff", q)
		localResult(w, data, e)
	})
	mux.HandleFunc("POST /local/git-status", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ProjectID string `json:"project_id"`
			HostID    string `json:"host_id,omitempty"`
		}
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		p, e := s.crossHostProject(q.ProjectID)
		if e != nil {
			localResult(w, nil, e)
			return
		}
		host := q.HostID
		if host == "" {
			host = p.PrimaryHost
		}
		ctx, c := context.WithTimeout(r.Context(), 35*time.Second)
		defer c()
		data, e := s.Call(ctx, host, "git.status", q)
		localResult(w, data, e)
	})
	mux.HandleFunc("GET /local/catalog", func(w http.ResponseWriter, r *http.Request) {
		out, err := s.catalogSnapshot()
		if err != nil {
			localResult(w, nil, err)
			return
		}
		if tpls, terr := s.workflowTemplates(); terr == nil {
			out["workflows"] = tpls
		} else if _, has := out["workflows_error"]; !has {
			out["workflows_error"] = terr.Error()
		}
		protocol.JSON(w, 200, out)
	})
	mux.HandleFunc("POST /local/preset/active", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Preset string `json:"preset"`
		}
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		active, e := s.SetActivePreset(q.Preset)
		respond(w, map[string]any{"ok": true, "active_preset": active}, e)
	})
	mux.HandleFunc("POST /local/capabilities/refresh", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			HostID string `json:"host_id"`
		}
		if e := protocol.Decode(w, r, &q); e != nil && !errors.Is(e, io.EOF) {
			localResult(w, nil, e)
			return
		}
		out, e := s.refreshCapabilities(r.Context(), q.HostID)
		respond(w, out, e)
	})
	s.configRoutes(mux)
	mux.HandleFunc("POST /local/workflow/preview", func(w http.ResponseWriter, r *http.Request) {
		var q WorkflowPreviewRequest
		if e := protocol.Decode(w, r, &q); e != nil && !errors.Is(e, io.EOF) {
			localResult(w, nil, e)
			return
		}
		out, e := s.PreviewWorkflow(q)
		respond(w, out, e)
	})
	mux.HandleFunc("POST /local/workflow/plan", func(w http.ResponseWriter, r *http.Request) {
		var q WorkflowPlanRequest
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		f, e := s.PlanWorkflow(r.Context(), q)
		respond(w, map[string]any{"ok": true, "workflow": f}, e)
	})
	mux.HandleFunc("POST /local/workflow/update-node", func(w http.ResponseWriter, r *http.Request) {
		var q UpdateNodeRequest
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		f, e := s.UpdateWorkflowNode(q)
		respond(w, map[string]any{"ok": true, "workflow": f}, e)
	})
	mux.HandleFunc("POST /local/workflow/start", func(w http.ResponseWriter, r *http.Request) {
		var q WorkflowRequest
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		f, e := s.StartWorkflow(r.Context(), q)
		respond(w, map[string]any{"ok": true, "workflow": f}, e)
	})
	mux.HandleFunc("POST /local/workflow/triage", func(w http.ResponseWriter, r *http.Request) {
		var q TriageRequest
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		f, e := s.TriageWorkflow(r.Context(), q)
		respond(w, map[string]any{"ok": true, "workflow": f}, e)
	})
	mux.HandleFunc("POST /local/workflow/approve", func(w http.ResponseWriter, r *http.Request) {
		var q WorkflowRequest
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		f, e := s.ApproveWorkflow(r.Context(), q)
		respond(w, map[string]any{"ok": true, "workflow": f}, e)
	})
	mux.HandleFunc("POST /local/workflow/close", func(w http.ResponseWriter, r *http.Request) {
		var q WorkflowRequest
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		f, e := s.CloseWorkflow(r.Context(), q)
		respond(w, map[string]any{"ok": true, "workflow": f}, e)
	})
	// 阶段完整报告只读查询：本机免鉴权（环回校验在外层），workflow_id / stage_id 严格校验并核对真实路径仍在 workflows/ 下。
	mux.HandleFunc("GET /local/workflow/artifact", func(w http.ResponseWriter, r *http.Request) {
		workflowID, stageID := r.URL.Query().Get("workflow_id"), r.URL.Query().Get("stage_id")
		path, e := s.resolveArtifact(workflowID, stageID)
		if errors.Is(e, os.ErrNotExist) {
			protocol.JSON(w, http.StatusNotFound, map[string]string{"error": "阶段报告不存在或已随归档清理"})
			return
		}
		if e != nil {
			localResult(w, nil, e)
			return
		}
		content, e := os.ReadFile(path)
		if errors.Is(e, os.ErrNotExist) {
			protocol.JSON(w, http.StatusNotFound, map[string]string{"error": "阶段报告不存在或已随归档清理"})
			return
		}
		if e != nil {
			localResult(w, nil, e)
			return
		}
		protocol.JSON(w, http.StatusOK, map[string]any{
			"workflow_id": workflowID,
			"stage_id":    stageID,
			"path":        filepath.ToSlash(filepath.Join("artifacts", stageID+"-report.md")),
			"content":     string(content),
		})
	})
	mux.HandleFunc("POST /local/settings", func(w http.ResponseWriter, r *http.Request) {
		var q map[string]json.RawMessage
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		settings, e := s.updateSettings(q)
		respond(w, map[string]any{"ok": true, "settings": settings}, e)
	})
}
func respond(w http.ResponseWriter, data any, err error) {
	if err != nil {
		localResult(w, nil, err)
		return
	}
	protocol.JSON(w, 200, data)
}
