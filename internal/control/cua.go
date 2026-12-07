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
func (m *RemoteMCP) Call(ctx context.Context, method string, params any) (worker.RPC, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.client.Timeout = 2 * time.Minute
	if m.session == "" {
		p, _ := json.Marshal(map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "dist-agent-control", "version": "dev"}})
		reply, e := m.post(ctx, worker.RPC{JSONRPC: "2.0", ID: json.RawMessage(`"init"`), Method: "initialize", Params: p})
		if e != nil {
			return reply, e
		}
		if reply.Error != nil {
			return reply, nil
		}
		var init struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if e = json.Unmarshal(reply.Result, &init); e != nil {
			return reply, e
		}
		m.version = init.ProtocolVersion
		if m.version == "" {
			m.version = "2025-11-25"
		}
		if _, e = m.post(ctx, worker.RPC{JSONRPC: "2.0", Method: "notifications/initialized"}); e != nil {
			return worker.RPC{}, e
		}
	}
	m.next++
	id, _ := json.Marshal(m.next)
	p, _ := json.Marshal(params)
	return m.post(ctx, worker.RPC{JSONRPC: "2.0", ID: id, Method: method, Params: p})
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
	protocol.JSON(w, 200, reply)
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
