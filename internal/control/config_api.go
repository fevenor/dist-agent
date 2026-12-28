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
		agents, agentsExist, err := defaults.LoadAgentsConfig(s.Home)
		if err != nil {
			return nil, err
		}
		// 内置预设与用户配置按 ID 合并，删除后会由内置默认补回；侧边栏据此禁用「删除」。
		builtinPresets := make([]string, 0, len(defaults.DefaultAgentsConfig().Presets))
		for name := range defaults.DefaultAgentsConfig().Presets {
			builtinPresets = append(builtinPresets, name)
		}
		sort.Strings(builtinPresets)
		return map[string]any{
			"kind":            kind,
			"exists":          exists || agentsExist,
			"revision":        rev,
			"raw_yaml":        string(raw),
			"data":            agents,
			"builtin_presets": builtinPresets,
			"sources":         map[string]string{"file": file},
		}, nil
	}
	flows, ferr := s.workflowTemplates()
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
		"diagnostics":  diags,
		"syntax_error": syntaxErr,
		"sources":      map[string]string{"file": file},
	}, nil
}

// buildDraftYAML 把请求里的 data / raw_yaml 规整为 YAML 字节，并做与落盘前一致的语法和语义校验。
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
		cfg, err := defaults.ParseAgentsConfig(next)
		if err != nil {
			return next, nil, []defaults.AgentsDiagnostic{{Scope: "file", Message: err.Error(), Fatal: true}}, err.Error(), nil
		}
		// 语义校验（预设引用的模型族、MCP 传输参数、岗位 preferred_host / 写入白名单等）同样阻止保存。
		if _, err := defaults.ValidateAgentsConfig(cfg); err != nil {
			return next, cfg, []defaults.AgentsDiagnostic{{Scope: "agents", Message: err.Error(), Fatal: true}}, "", nil
		}
		return next, cfg, nil, "", nil
	}

	var wf struct {
		Workflows map[string]defaults.WorkflowTemplate `yaml:"workflows"`
	}
	if _, err := defaults.ParseYAMLDocument(next, "workflows.yaml", &wf); err != nil {
		return next, nil, []defaults.AgentsDiagnostic{{Scope: "file", Message: err.Error(), Fatal: true}}, err.Error(), nil
	}
	var diags []defaults.AgentsDiagnostic
	for name, tpl := range wf.Workflows {
		if err := defaults.ValidateWorkflowTemplate(name, tpl); err != nil {
			diags = append(diags, defaults.AgentsDiagnostic{Scope: "workflow", ID: name, Message: err.Error()})
		}
	}
	// 模板引用的岗位必须已在 agents.yaml（含内置默认）定义，避免计划合成时才报错。
	agents, _, _ := defaults.LoadAgentsConfig(s.Home)
	for name, tpl := range wf.Workflows {
		for _, stage := range tpl.Stages {
			if stage.Role == "" {
				continue
			}
			if _, ok := lookupRole(agents, stage.Role); !ok {
				diags = append(diags, defaults.AgentsDiagnostic{Scope: "workflow", ID: name, Field: stage.ID, Message: fmt.Sprintf("阶段 %s 引用了未定义岗位角色 %q", stage.ID, stage.Role)})
			}
		}
	}
	sort.Slice(diags, func(i, j int) bool {
		if diags[i].ID != diags[j].ID {
			return diags[i].ID < diags[j].ID
		}
		return diags[i].Field < diags[j].Field
	})
	return next, wf, diags, "", nil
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
