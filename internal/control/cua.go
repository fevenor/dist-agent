package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
)

var errMCPSessionExpired = errors.New("远程 MCP 会话已过期")

type RemoteMCP struct {
	URL, Token       string
	mu               sync.Mutex
	session, version string
	next             uint64
	client           http.Client
}

func (m *RemoteMCP) post(ctx context.Context, request worker.RPC) (worker.RPC, error) {
	b, _ := json.Marshal(request)
	req, e := http.NewRequestWithContext(ctx, "POST", m.URL, bytes.NewReader(b))
	if e != nil {
		return worker.RPC{}, e
	}
	req.Header.Set("Authorization", "Bearer "+m.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if m.session != "" {
		req.Header.Set("Mcp-Session-Id", m.session)
		req.Header.Set("MCP-Protocol-Version", m.version)
	}
	resp, e := m.client.Do(req)
	if e != nil {
		return worker.RPC{}, e
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		if resp.StatusCode == 404 {
			m.session = ""
			return worker.RPC{}, fmt.Errorf("远程 MCP HTTP 404: %w", errMCPSessionExpired)
		}
		return worker.RPC{}, fmt.Errorf("远程 MCP HTTP %d", resp.StatusCode)
	}
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		m.session = sid
	}
	if resp.StatusCode == 202 || resp.StatusCode == 204 {
		return worker.RPC{}, nil
	}
	var out worker.RPC
	if e = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&out); e != nil {
		return out, e
	}
	return out, nil
}
func (m *RemoteMCP) initialize(ctx context.Context) (worker.RPC, error) {
	p, _ := json.Marshal(map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "dist-agent-control", "version": "dev"}})
	reply, err := m.post(ctx, worker.RPC{JSONRPC: "2.0", ID: json.RawMessage(`"init"`), Method: "initialize", Params: p})
	if err != nil || reply.Error != nil {
		m.session = ""
		return reply, err
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err = json.Unmarshal(reply.Result, &init); err != nil {
		m.session = ""
		return reply, err
	}
	m.version = init.ProtocolVersion
	if m.version == "" {
		m.version = "2025-11-25"
	}
	if _, err = m.post(ctx, worker.RPC{JSONRPC: "2.0", Method: "notifications/initialized"}); err != nil {
		m.session = ""
		return worker.RPC{}, err
	}
	return worker.RPC{}, nil
}
func (m *RemoteMCP) Call(ctx context.Context, method string, params any) (worker.RPC, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.client.Timeout = 2 * time.Minute
	hadSession := m.session != ""
	if !hadSession {
		if reply, err := m.initialize(ctx); err != nil || reply.Error != nil {
			return reply, err
		}
	}
	m.next++
	id, _ := json.Marshal(m.next)
	p, _ := json.Marshal(params)
	request := worker.RPC{JSONRPC: "2.0", ID: id, Method: method, Params: p}
	reply, err := m.post(ctx, request)
	// 404 表示网关没有接收该会话请求；仅允许重建一次，不重放其他失败。
	if hadSession && errors.Is(err, errMCPSessionExpired) {
		if init, err := m.initialize(ctx); err != nil || init.Error != nil {
			return init, err
		}
		return m.post(ctx, request)
	}
	return reply, err
}
func (s *Control) cuaClient(dispatch string) (*RemoteMCP, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[dispatch]
	if !ok || t.Request.Mode != "desktop" || protocol.IsTerminal(t.Event.Event) {
		return nil, errors.New("当前没有对应的桌面任务")
	}
	h := s.hosts[t.Request.TargetHost]
	if h.DesktopPaused {
		return nil, errors.New("PAUSED_BY_HUMAN")
	}
	if c := s.cua[dispatch]; c != nil {
		return c, nil
	}
	c := &RemoteMCP{URL: strings.TrimRight(h.MCPBaseURL, "/") + "/mcp/cua?dispatch_id=" + url.QueryEscape(dispatch), Token: s.Config.AuthToken}
	s.cua[dispatch] = c
	return c, nil
}
func (s *Control) cuaTools(w http.ResponseWriter, r *http.Request) {
	var q struct {
		DispatchID string `json:"dispatch_id"`
	}
	if e := protocol.Decode(w, r, &q); e != nil {
		localResult(w, nil, e)
		return
	}
	c, e := s.cuaClient(q.DispatchID)
	if e != nil {
		localResult(w, nil, e)
		return
	}
	reply, e := c.Call(r.Context(), "tools/list", map[string]any{})
	if e != nil {
		localResult(w, nil, e)
		return
	}
	var taskTarget map[string]any
	s.mu.Lock()
	if t, ok := s.tasks[q.DispatchID]; ok {
		var harness, model, reasoning, isolation string
		if t.Request.Execution != nil {
			harness = t.Request.Execution.Harness
			model = firstString(t.Request.Execution.ModelID, t.Request.Execution.Model)
			reasoning = t.Request.Execution.Reasoning
			isolation = t.Request.Execution.Isolation
		}
		if harness == "" {
			harness = t.Request.ResolvedHarness()
		}
		zeroSpoiler := s.hosts[t.Request.TargetHost].SyncBundle == "walkthrough"
		if !zeroSpoiler {
			if t.Request.Execution != nil && t.Request.Execution.Loadout != nil && t.Request.Execution.Loadout.Isolation != "" {
				zeroSpoiler = t.Request.Execution.Loadout.Isolation == "zero_spoiler"
			} else if isolation != "" {
				zeroSpoiler = isolation == "zero_spoiler"
			} else {
				zeroSpoiler = t.Request.SessionMode == "new_clean"
			}
		}
		workspaceMode := "project"
		if zeroSpoiler || t.Request.ProjectRelPath == "" {
			workspaceMode = "app_default"
		}
		taskTarget = map[string]any{
			"dispatch_id":      q.DispatchID,
			"host_id":          t.Request.TargetHost,
			"project_id":       t.Request.ProjectID,
			"project_rel_path": t.Request.ProjectRelPath,
			"harness":          harness,
			"model":            model,
			"reasoning":        reasoning,
			"zero_spoiler":     zeroSpoiler,
			"permission_mode":  "autonomous",
			"workspace_mode":   workspaceMode,
		}
	}
	s.mu.Unlock()
	resp := map[string]any{
		"jsonrpc": reply.JSONRPC,
		"id":      reply.ID,
		"result":  compactCUAToolsResult(reply.Result),
		"error":   reply.Error,
	}
	if taskTarget != nil {
		resp["task_target"] = taskTarget
	}
	protocol.JSON(w, 200, resp)
}

func compactCUAToolsResult(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var doc struct {
		Tools []map[string]any `json:"tools"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Tools == nil {
		return raw
	}
	compacted := make([]map[string]any, 0, len(doc.Tools))
	for _, tool := range doc.Tools {
		entry := map[string]any{}
		if name, ok := tool["name"]; ok {
			entry["name"] = name
		}
		if desc, ok := tool["description"].(string); ok && desc != "" {
			entry["description"] = worker.BoundedText(desc, 160)
		}
		if schema, ok := tool["inputSchema"].(map[string]any); ok {
			entry["inputSchema"] = compactCUASchema(schema)
		}
		compacted = append(compacted, entry)
	}
	b, err := json.Marshal(map[string]any{"tools": compacted})
	if err != nil {
		return raw
	}
	return b
}

func compactCUASchema(schema map[string]any) map[string]any {
	out := map[string]any{}
	if typ, ok := schema["type"]; ok {
		out["type"] = typ
	}
	if req, ok := schema["required"]; ok {
		out["required"] = req
	}
	if props, ok := schema["properties"].(map[string]any); ok && len(props) > 0 {
		cp := make(map[string]any, len(props))
		for k, v := range props {
			pm, ok := v.(map[string]any)
			if !ok {
				continue
			}
			pe := map[string]any{}
			if typ, ok := pm["type"]; ok {
				pe["type"] = typ
			}
			if en, ok := pm["enum"]; ok {
				pe["enum"] = en
			}
			if items, ok := pm["items"].(map[string]any); ok {
				if itype, ok := items["type"]; ok {
					pe["items"] = map[string]any{"type": itype}
				}
			}
			if desc, ok := pm["description"].(string); ok && desc != "" {
				pe["description"] = worker.BoundedText(desc, 64)
			}
			cp[k] = pe
		}
		out["properties"] = cp
	}
	return out
}
func (s *Control) cuaCall(w http.ResponseWriter, r *http.Request) {
	var q struct {
		DispatchID string         `json:"dispatch_id"`
		Name       string         `json:"name"`
		Arguments  map[string]any `json:"arguments"`
	}
	if e := protocol.Decode(w, r, &q); e != nil {
		localResult(w, nil, e)
		return
	}
	c, e := s.cuaClient(q.DispatchID)
	if e != nil {
		localResult(w, nil, e)
		return
	}
	reply, e := c.Call(r.Context(), "tools/call", map[string]any{"name": q.Name, "arguments": q.Arguments})
	if e != nil {
		localResult(w, nil, e)
		return
	}
	protocol.JSON(w, 200, reply)
}

func (m *RemoteMCP) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "DELETE", m.URL, nil)
	if e == nil {
		req.Header.Set("Authorization", "Bearer "+m.Token)
		req.Header.Set("Mcp-Session-Id", m.session)
		if response, e := m.client.Do(req); e == nil {
			_ = response.Body.Close()
		}
	}
	m.session = ""
}
