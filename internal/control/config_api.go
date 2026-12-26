package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
	"gopkg.in/yaml.v3"
)

var configFileMu sync.Mutex

func (s *Control) configRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /local/config/{kind}", func(w http.ResponseWriter, r *http.Request) {
		out, err := s.getConfig(r.PathValue("kind"))
		respond(w, out, err)
	})
	mux.HandleFunc("POST /local/config/preview", func(w http.ResponseWriter, r *http.Request) {
		var q ConfigEditRequest
		if err := protocol.Decode(w, r, &q); err != nil {
			localResult(w, nil, err)
			return
		}
		out, err := s.previewConfig(q)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /local/config/save", func(w http.ResponseWriter, r *http.Request) {
		var q ConfigEditRequest
		if err := protocol.Decode(w, r, &q); err != nil {
			localResult(w, nil, err)
			return
		}
		out, status, err := s.saveConfig(q)
		if err != nil {
			if status == 0 {
				status = http.StatusBadRequest
			}
			body := map[string]any{"error": err.Error()}
			for k, v := range out {
				body[k] = v
			}
			protocol.JSON(w, status, body)
			return
		}
		protocol.JSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST /local/entries/probe", func(w http.ResponseWriter, r *http.Request) {
		var q protocol.EntryProbeRequest
		if err := protocol.Decode(w, r, &q); err != nil {
			localResult(w, nil, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		out, err := s.probeEntry(ctx, q)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /local/entries/reload", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			HostID string `json:"host_id"`
		}
		if err := protocol.Decode(w, r, &q); err != nil {
			localResult(w, nil, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		out, err := s.reloadEntries(ctx, q.HostID)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /local/workflow/rebind", func(w http.ResponseWriter, r *http.Request) {
		var q RebindRequest
		if err := protocol.Decode(w, r, &q); err != nil {
			localResult(w, nil, err)
			return
		}
		out, err := s.rebindWorkflow(q)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /local/extend", func(w http.ResponseWriter, r *http.Request) {
		var q protocol.ExtendRequest
		if err := protocol.Decode(w, r, &q); err != nil {
			localResult(w, nil, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		out, err := s.extendTask(ctx, q)
		respond(w, out, err)
	})
}

type ConfigEditRequest struct {
	Kind         string          `json:"kind"` // agents | workflows
	BaseRevision string          `json:"base_revision"`
	Data         json.RawMessage `json:"data"`
	RawYAML      string          `json:"raw_yaml,omitempty"`
	DiffDigest   string          `json:"diff_digest,omitempty"`
}

type editableWorkflowConfig struct {
	Workflows map[string]Template `yaml:"workflows" json:"workflows"`
}

type RebindRequest struct {
	WorkflowID     string   `json:"workflow_id"`
	Revision       int      `json:"revision"`
	ConfigRevision string   `json:"config_revision"`
	StageIDs       []string `json:"stage_ids,omitempty"`
	Preview        bool     `json:"preview"`
	Note           string   `json:"note,omitempty"`
}

func configFilename(kind string) (string, error) {
	switch kind {
	case "agents":
		return "agents.yaml", nil
	case "workflows":
		return "workflows.yaml", nil
	default:
		return "", errors.New("仅支持 agents 或 workflows 配置")
	}
}

func (s *Control) getConfig(kind string) (map[string]any, error) {
	file, err := configFilename(kind)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(s.Home, file))
	exists := true
	if errors.Is(err, os.ErrNotExist) {
		exists = false
		raw = nil
		err = nil
	}
	if err != nil {
		return nil, err
	}
	rev := defaults.FileRevision(raw)
	if kind == "agents" {
		if agentsV2, v2Exists, v2Err := defaults.LoadAgentsV2(s.Home); v2Err == nil {
			// 内置预设与用户配置按 ID 合并，删除后会由内置默认补回；侧边栏据此禁用「删除」。
			builtinPresets := make([]string, 0, len(defaults.DefaultAgentsV2().Presets))
			for name := range defaults.DefaultAgentsV2().Presets {
				builtinPresets = append(builtinPresets, name)
			}
			sort.Strings(builtinPresets)
			// features 告知侧边栏当前主控支持的配置能力（协议号不变）；旧侧边栏忽略，新侧边栏据此显隐依赖后端的控件。
			return map[string]any{
				"kind":            kind,
				"exists":          exists || v2Exists,
				"revision":        rev,
				"raw_yaml":        string(raw),
				"data":            agentsV2,
				"builtin_presets": builtinPresets,
				"sources":         map[string]string{"file": file},
			}, nil
		}
		report, err := defaults.LoadAgentsReport(s.Home)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"kind":           kind,
			"exists":         exists,
			"revision":       rev,
			"effective_hash": report.EffectiveHash,
			"raw_yaml":       string(raw),
			"data":           report.Agents,
			"effective":      report.ValidAgents,
			"broken_roles":   report.BrokenRoles,
			"diagnostics":    report.Diagnostics,
			"syntax_error":   report.SyntaxError,
			"sources":        map[string]string{"file": file},
		}, nil
	}
	flows, ferr := s.templates()
	diags := []defaults.AgentsDiagnostic{}
	syntaxErr := ""
	if ferr != nil {
		syntaxErr = ferr.Error()
		diags = append(diags, defaults.AgentsDiagnostic{Scope: "file", Message: syntaxErr, Fatal: true})
	}
	return map[string]any{
		"kind":         kind,
		"exists":       exists,
		"revision":     rev,
		"raw_yaml":     string(raw),
		"data":         map[string]any{"workflows": flows},
		"effective":    flows,
		"diagnostics":  diags,
		"syntax_error": syntaxErr,
		"sources":      map[string]string{"file": file},
	}, nil
}

func (s *Control) buildDraftYAML(kind string, req ConfigEditRequest) ([]byte, any, []defaults.AgentsDiagnostic, string, error) {
	var next []byte
	if strings.TrimSpace(req.RawYAML) != "" {
		next = []byte(req.RawYAML)
	} else if len(bytes.TrimSpace(req.Data)) > 0 {
		var obj any
		if err := json.Unmarshal(req.Data, &obj); err != nil {
			return nil, nil, nil, "", err
		}
		b, err := yaml.Marshal(obj)
		if err != nil {
			return nil, nil, nil, "", err
		}
		next = b
	} else {
		return nil, nil, nil, "", errors.New("需要 data 或 raw_yaml")
	}

	if kind == "agents" {
		doc, err := defaults.ParseYAMLDocument(next, "agents.yaml", nil)
		if err != nil {
			return next, nil, []defaults.AgentsDiagnostic{{Scope: "file", Message: err.Error(), Fatal: true}}, err.Error(), nil
		}
		if defaults.HasLegacyAgentsKeys(doc) {
			var a defaults.Agents
			if _, err := defaults.ParseYAMLDocument(next, "agents.yaml", &a); err != nil {
				return next, nil, []defaults.AgentsDiagnostic{{Scope: "file", Message: err.Error(), Fatal: true}}, err.Error(), nil
			}
			rep := defaults.ValidateAgentsReport(a)
			return next, a, rep.Diagnostics, "", nil
		}
		var v2 defaults.AgentsV2
		if _, err := defaults.ParseYAMLDocument(next, "agents.yaml", &v2); err != nil {
			return next, nil, []defaults.AgentsDiagnostic{{Scope: "file", Message: err.Error(), Fatal: true}}, err.Error(), nil
		}
		if _, err := defaults.ValidateAgentsV2(v2); err != nil {
			return next, nil, []defaults.AgentsDiagnostic{{Scope: "file", Message: err.Error(), Fatal: true}}, err.Error(), nil
		}
		return next, v2, nil, "", nil
	}

	var wf editableWorkflowConfig
	if _, err := defaults.ParseYAMLDocument(next, "workflows.yaml", &wf); err != nil {
		return next, nil, []defaults.AgentsDiagnostic{{Scope: "file", Message: err.Error(), Fatal: true}}, err.Error(), nil
	}
	return next, wf, validateTemplates(wf.Workflows), "", nil
}

func validateTemplates(flows map[string]Template) []defaults.AgentsDiagnostic {
	var diags []defaults.AgentsDiagnostic
	for name, t := range flows {
		mode := t.Mode
		if mode == "" {
			mode = "manual"
		}
		if !defaults.ValidID(name) || !slices.Contains([]string{"automatic", "manual"}, mode) || len(t.Stages) == 0 || len(t.Stages) > 32 {
			diags = append(diags, defaults.AgentsDiagnostic{Scope: "workflow", ID: name, Message: fmt.Sprintf("流程 %q 的名称、模式或阶段数无效", name)})
			continue
		}
		ids := map[string]bool{}
		for i, st := range t.Stages {
			decision := st.Decision
			if decision == "" {
				decision = "orchestrator"
			}
			if !defaults.ValidID(st.ID) || ids[st.ID] || !slices.Contains([]string{"auto", "orchestrator", "user"}, decision) || len(st.Prompt) > 8192 || st.TimeoutSec < 0 {
				diags = append(diags, defaults.AgentsDiagnostic{Scope: "workflow", ID: name + "/" + st.ID, Message: fmt.Sprintf("流程 %s 的阶段 %q 配置错误", name, st.ID)})
				continue
			}
			ids[st.ID] = true
			if mode == "automatic" && st.Role == "" && (i == 0 || decision == "auto" || st.Freeze) {
				diags = append(diags, defaults.AgentsDiagnostic{Scope: "workflow", ID: name + "/" + st.ID, Message: fmt.Sprintf("流程 %s 中的 %s 需要角色", name, st.ID)})
			}
		}
	}
	return diags
}

func diffChangedFields(oldRaw, nextRaw []byte) []string {
	var oldMap, nextMap map[string]any
	_ = yaml.Unmarshal(oldRaw, &oldMap)
	_ = yaml.Unmarshal(nextRaw, &nextMap)
	changed := []string{}
	keys := map[string]bool{}
	for k := range oldMap {
		keys[k] = true
	}
	for k := range nextMap {
		keys[k] = true
	}
	for k := range keys {
		ob, _ := json.Marshal(oldMap[k])
		nb, _ := json.Marshal(nextMap[k])
		if string(ob) != string(nb) {
			changed = append(changed, k)
		}
	}
	sort.Strings(changed)
	return changed
}

func (s *Control) previewConfig(req ConfigEditRequest) (map[string]any, error) {
	file, err := configFilename(req.Kind)
	if err != nil {
		return nil, err
	}
	currentRaw, err := os.ReadFile(filepath.Join(s.Home, file))
	if errors.Is(err, os.ErrNotExist) {
		currentRaw = nil
		err = nil
	}
	if err != nil {
		return nil, err
	}
	baseRev := defaults.FileRevision(currentRaw)
	nextRaw, _, diags, syntaxErr, err := s.buildDraftYAML(req.Kind, req)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"kind":          req.Kind,
		"base_revision": baseRev,
		"next_revision": defaults.FileRevision(nextRaw),
		"diff_digest":   Hash(append([]byte(baseRev+":"), nextRaw...)),
		"diffs":         diffChangedFields(currentRaw, nextRaw),
		"valid":         syntaxErr == "" && len(diags) == 0,
		"can_save":      syntaxErr == "" && len(diags) == 0,
		"syntax_error":  syntaxErr,
		"diagnostics":   diags,
	}, nil
}

func (s *Control) saveConfig(req ConfigEditRequest) (map[string]any, int, error) {
	file, err := configFilename(req.Kind)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	configFileMu.Lock()
	defer configFileMu.Unlock()
	path := filepath.Join(s.Home, file)
	currentRaw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		currentRaw = nil
		err = nil
	}
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	curRev := defaults.FileRevision(currentRaw)
	if req.BaseRevision != "" && req.BaseRevision != curRev {
		nextRaw, _, _, _, _ := s.buildDraftYAML(req.Kind, req)
		return map[string]any{
			"current_revision": curRev,
			"changed_fields":   diffChangedFields(currentRaw, nextRaw),
		}, http.StatusConflict, errors.New("配置文件已被外部修改，请重新加载后再保存")
	}
	nextRaw, _, diags, syntaxErr, err := s.buildDraftYAML(req.Kind, req)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	if syntaxErr != "" {
		return map[string]any{"diagnostics": diags}, http.StatusUnprocessableEntity, errors.New(syntaxErr)
	}
	if len(diags) > 0 {
		return map[string]any{"diagnostics": diags}, http.StatusUnprocessableEntity, errors.New(diags[0].Message)
	}
	if err := worker.AtomicWrite(path, nextRaw, 0600); err != nil {
		return nil, http.StatusInternalServerError, err
	}
	verifyRaw, verr := os.ReadFile(path)
	if verr != nil {
		return nil, http.StatusInternalServerError, verr
	}
	select {
	case s.flowWake <- struct{}{}:
	default:
	}
	return map[string]any{
		"ok":          true,
		"kind":        req.Kind,
		"revision":    defaults.FileRevision(verifyRaw),
		"diffs":       diffChangedFields(currentRaw, verifyRaw),
		"diagnostics": diags,
	}, http.StatusOK, nil
}

func (s *Control) probeEntry(ctx context.Context, req protocol.EntryProbeRequest) (protocol.EntryProbeResult, error) {
	if !defaults.ValidID(req.HostID) || !defaults.ValidID(req.Agent) {
		return protocol.EntryProbeResult{}, errors.New("需要合法 host_id 和 agent")
	}
	if req.Level == "" {
		req.Level = "handshake"
	}
	if req.Level != "handshake" && req.Level != "session" {
		return protocol.EntryProbeResult{}, errors.New("level 仅支持 handshake 或 session")
	}
	raw, err := s.Call(ctx, req.HostID, "entry.probe", req)
	if err != nil {
		return protocol.EntryProbeResult{}, err
	}
	var res protocol.EntryProbeResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return res, err
	}
	key := req.HostID + ":" + req.Agent
	if req.ProjectID != "" {
		key += ":" + req.ProjectID
	}
	s.mu.Lock()
	if s.entryProbes == nil {
		s.entryProbes = map[string]protocol.EntryProbeResult{}
	}
	s.entryProbes[key] = res
	s.mu.Unlock()
	return res, nil
}

func (s *Control) reloadEntries(ctx context.Context, hostID string) (map[string]any, error) {
	if !defaults.ValidID(hostID) {
		return nil, errors.New("需要合法 host_id")
	}
	s.mu.Lock()
	h := s.hosts[hostID]
	s.mu.Unlock()
	if len(h.Capabilities) > 0 && !slices.Contains(h.Capabilities, "entries_reload") {
		return nil, errors.New("目标工作机版本不支持 entries_reload")
	}
	raw, err := s.Call(ctx, hostID, "entries.reload", map[string]any{})
	if err != nil {
		return nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

func (s *Control) rebindWorkflow(req RebindRequest) (map[string]any, error) {
	if !defaults.ValidID(req.WorkflowID) {
		return nil, errors.New("需要合法 workflow_id")
	}
	s.flowMu.Lock()
	defer s.flowMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.workflows[req.WorkflowID]
	if !ok || f.Mode != "automatic" || f.Input == nil {
		return nil, errors.New("需要活跃的自动流程")
	}
	if req.Revision > 0 && f.Revision != req.Revision {
		return nil, fmt.Errorf("流程修订已变化（当前 %d，请求 %d）", f.Revision, req.Revision)
	}
	nextPlan, err := s.buildWorkflowPlan(f)
	if err != nil {
		return nil, err
	}
	if req.ConfigRevision != "" && nextPlan.ConfigRevision != req.ConfigRevision {
		return nil, errors.New("目标配置修订号已过期，请刷新后重新预览")
	}
	stageFilter := map[string]bool{}
	for _, id := range req.StageIDs {
		stageFilter[id] = true
	}
	diffs := []map[string]any{}
	eligible := []string{}
	for _, st := range f.Stages {
		if st.Role == "" {
			continue
		}
		if len(stageFilter) > 0 && !stageFilter[st.ID] {
			continue
		}
		canRebind := st.Status == "pending" ||
			(st.Status == "queued" && st.DispatchID == "") ||
			(st.Status == "blocked" && (!st.AwaitingTerminal || st.TerminalEvent != ""))
		if !canRebind {
			if len(stageFilter) > 0 {
				return nil, fmt.Errorf("阶段 %s 状态为 %s，不允许重新绑定", st.ID, st.Status)
			}
			continue
		}
		var oldRP RolePlan
		if f.Plan != nil {
			oldRP = f.Plan.Roles[st.Role]
		}
		newRP := nextPlan.Roles[st.Role]
		if oldRP.ReadOnly && !newRP.ReadOnly {
			return nil, fmt.Errorf("阶段 %s 不允许通过重新绑定放宽只读约束", st.ID)
		}
		if oldRP.Isolation == "clean" && newRP.Isolation != "clean" {
			return nil, fmt.Errorf("阶段 %s 不允许通过重新绑定降低隔离强度", st.ID)
		}
		eligible = append(eligible, st.ID)
		diffs = append(diffs, map[string]any{
			"stage_id": st.ID,
			"role":     st.Role,
			"before":   oldRP.Selection,
			"after":    newRP.Selection,
		})
	}
	if req.Preview {
		return map[string]any{
			"ok":              true,
			"preview":         true,
			"workflow_id":     f.WorkflowID,
			"revision":        f.Revision,
			"config_revision": nextPlan.ConfigRevision,
			"stage_ids":       eligible,
			"diffs":           diffs,
		}, nil
	}
	if f.Plan == nil {
		f.Plan = nextPlan
	} else {
		merged := *f.Plan
		merged.ConfigRevision = nextPlan.ConfigRevision
		merged.EffectiveHash = nextPlan.EffectiveHash
		if merged.Roles == nil {
			merged.Roles = map[string]RolePlan{}
		}
		if merged.Stages == nil {
			merged.Stages = map[string]StagePlan{}
		}
		for _, id := range eligible {
			if sp, ok := nextPlan.Stages[id]; ok {
				merged.Stages[id] = sp
				if rp, rok := nextPlan.Roles[sp.RoleKey]; rok {
					merged.Roles[sp.RoleKey] = rp
				}
			}
		}
		f.Plan = &merged
	}
	f.Revision++
	if err := s.saveFlowLocked(&f); err != nil {
		return nil, err
	}
	return map[string]any{
		"ok":              true,
		"workflow_id":     f.WorkflowID,
		"revision":        f.Revision,
		"config_revision": f.Plan.ConfigRevision,
		"stage_ids":       eligible,
		"diffs":           diffs,
	}, nil
}

func (s *Control) extendTask(ctx context.Context, req protocol.ExtendRequest) (protocol.ExtendResponse, error) {
	if !defaults.ValidID(req.DispatchID) {
		return protocol.ExtendResponse{}, errors.New("需要合法 dispatch_id")
	}
	if req.OperationID == "" {
		req.OperationID = "ext-" + protocol.ID()
	}
	if req.AddSec <= 0 {
		return protocol.ExtendResponse{}, errors.New("add_sec 必须为正整数")
	}
	s.mu.Lock()
	task, ok := s.tasks[req.DispatchID]
	host := s.hosts[task.Request.TargetHost]
	s.mu.Unlock()
	if !ok {
		return protocol.ExtendResponse{}, errors.New("未知任务")
	}
	if len(host.Capabilities) > 0 && !slices.Contains(host.Capabilities, "task_extend") {
		return protocol.ExtendResponse{}, errors.New("目标工作机版本不支持 task_extend")
	}
	raw, err := s.Call(ctx, task.Request.TargetHost, "task.extend", req)
	if err != nil {
		return protocol.ExtendResponse{}, err
	}
	var res protocol.ExtendResponse
	if err := json.Unmarshal(raw, &res); err != nil {
		return res, err
	}
	if res.OK {
		s.mu.Lock()
		if cur, exists := s.tasks[req.DispatchID]; exists {
			cur.DeadlineAt = res.DeadlineAt
			cur.DeadlineRevision = res.DeadlineRevision
			s.tasks[req.DispatchID] = cur
			s.notifyWaitersLocked()
		}
		s.mu.Unlock()
	}
	return res, nil
}
