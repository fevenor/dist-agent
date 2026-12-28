package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return e.Message }

type RPC struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

func rpcError(id json.RawMessage, code int, message string) RPC {
	return RPC{JSONRPC: "2.0", ID: id, Error: &RPCError{Code: code, Message: message}}
}
func rpcResult(id json.RawMessage, v any) RPC {
	b, _ := json.Marshal(v)
	return RPC{JSONRPC: "2.0", ID: id, Result: b}
}

type upstream struct {
	cmd         *exec.Cmd
	input       io.WriteCloser
	mu          sync.Mutex
	writeMu     sync.Mutex
	initMu      sync.Mutex
	pending     map[string]chan RPC
	counter     atomic.Uint64
	dead        bool
	last        time.Time
	calls       int
	initialized bool
	leases      int // 进程正在初始化或已有调用者取得引用时不可驱逐。
	initialize  json.RawMessage
	notify      func(RPC)
}

func startUpstream(cmdline []string, dir, logPath string, notify func(RPC)) (*upstream, error) {
	if len(cmdline) == 0 {
		return nil, errors.New("MCP 上游启动命令为空")
	}
	cmd := exec.Command(cmdline[0], cmdline[1:]...)
	cmd.Dir = dir
	prepareCommand(cmd)
	stdin, e := cmd.StdinPipe()
	if e != nil {
		return nil, e
	}
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		return nil, e
	}
	if e = os.MkdirAll(filepath.Dir(logPath), 0700); e != nil {
		return nil, e
	}
	log, e := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return nil, e
	}
	cmd.Stderr = log
	if e = cmd.Start(); e != nil {
		_ = log.Close()
		return nil, e
	}
	u := &upstream{cmd: cmd, input: stdin, pending: map[string]chan RPC{}, last: time.Now(), notify: notify}
	go func() {
		defer log.Close()
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 65536), 8<<20)
		for scanner.Scan() {
			var m RPC
			if e = json.Unmarshal(scanner.Bytes(), &m); e != nil {
				break
			}
			if len(m.ID) > 0 && m.Method == "" {
				u.mu.Lock()
				ch := u.pending[string(m.ID)]
				u.mu.Unlock()
				if ch != nil {
					select {
					case ch <- m:
					default:
					}
				}
			} else if m.Method != "" && len(m.ID) > 0 {
				_ = u.send(rpcError(m.ID, -32601, "client capability not advertised"))
			} else if m.Method != "" {
				notify(m)
			}
		}
		u.stop()
		_ = cmd.Wait()
	}()
	return u, nil
}
func (u *upstream) send(m RPC) error {
	u.writeMu.Lock()
	defer u.writeMu.Unlock()
	return json.NewEncoder(u.input).Encode(m)
}
func (u *upstream) call(ctx context.Context, method string, params json.RawMessage) (RPC, error) {
	id := strconv.FormatUint(u.counter.Add(1), 10)
	ch := make(chan RPC, 1)
	u.mu.Lock()
	if u.dead {
		u.mu.Unlock()
		return RPC{}, errors.New("MCP 上游已停止；请重新初始化会话")
	}
	u.pending[id] = ch
	u.calls++
	u.last = time.Now()
	u.mu.Unlock()
	defer func() { u.mu.Lock(); delete(u.pending, id); u.calls--; u.last = time.Now(); u.mu.Unlock() }()
	if e := u.send(RPC{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: params}); e != nil {
		return RPC{}, e
	}
	select {
	case m := <-ch:
		return m, nil
	case <-ctx.Done():
		p, _ := json.Marshal(map[string]any{"requestId": json.RawMessage(id), "reason": "HTTP request cancelled"})
		_ = u.send(RPC{JSONRPC: "2.0", Method: "notifications/cancelled", Params: p})
		return RPC{}, ctx.Err()
	}
}
func (u *upstream) init(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	u.initMu.Lock()
	defer u.initMu.Unlock()
	u.mu.Lock()
	dead := u.dead
	u.mu.Unlock()
	if dead {
		return nil, errors.New("MCP 上游已停止")
	}
	// 初始化失败即停止该代进程，其他等待初始化的请求不能复用半成品。
	defer func() {
		if !u.initialized {
			u.stop()
		}
	}()
	if u.initialized {
		return u.initialize, nil
	}
	var request map[string]any
	if e := json.Unmarshal(params, &request); e != nil {
		return nil, e
	}
	if request == nil {
		return nil, errors.New("MCP initialize 参数必须为对象")
	}
	request["capabilities"] = map[string]any{}
	b, _ := json.Marshal(request)
	m, e := u.call(ctx, "initialize", b)
	if e != nil {
		return nil, e
	}
	if m.Error != nil {
		return nil, m.Error
	}
	var result map[string]any
	if e = json.Unmarshal(m.Result, &result); e != nil {
		return nil, e
	}
	if result == nil {
		return nil, errors.New("MCP initialize 响应必须为对象")
	}
	result["capabilities"] = map[string]any{"tools": map[string]any{"listChanged": true}}
	u.initialize, _ = json.Marshal(result)
	if e = u.send(RPC{JSONRPC: "2.0", Method: "notifications/initialized"}); e != nil {
		return nil, e
	}
	u.initialized = true
	return u.initialize, nil
}
func (u *upstream) stop() {
	u.mu.Lock()
	if u.dead {
		u.mu.Unlock()
		return
	}
	u.dead = true
	for id, ch := range u.pending {
		select {
		case ch <- rpcError(json.RawMessage(id), -32000, "MCP upstream closed"):
		default:
		}
	}
	u.mu.Unlock()
	_ = u.input.Close()
	_ = forceKillCommand(u.cmd)
}

type mcpSession struct {
	id, key, dispatch, version string
	proc                       *upstream
	ready                      bool
	last                       time.Time
	events                     chan RPC
	initParams                 json.RawMessage
	done                       chan struct{}
	closeOnce                  sync.Once
}

func (s *mcpSession) close() { s.closeOnce.Do(func() { close(s.done) }) }

const mcpInitTimeout = 90 * time.Second

type Proxy struct {
	w         *Worker
	mu        sync.Mutex
	processes map[string]*upstream
	sessions  map[string]*mcpSession
	stop      chan struct{}
	once      sync.Once
}

func NewProxy(w *Worker) *Proxy {
	p := &Proxy{w: w, processes: map[string]*upstream{}, sessions: map[string]*mcpSession{}, stop: make(chan struct{})}
	go p.reap()
	return p
}
func (p *Proxy) Close() {
	p.once.Do(func() {
		close(p.stop)
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, u := range p.processes {
			u.stop()
		}
		for _, s := range p.sessions {
			s.close()
		}
		p.sessions = map[string]*mcpSession{}
		p.processes = map[string]*upstream{}
	})
}
func (p *Proxy) Notify(key string) {
	p.broadcast(key, RPC{JSONRPC: "2.0", Method: "notifications/tools/list_changed"})
}
func (p *Proxy) broadcast(key string, m RPC) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.sessions {
		if s.key == key {
			select {
			case s.events <- m:
			default:
			}
		}
	}
}
func (p *Proxy) reap() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-p.stop:
			return
		case now := <-t.C:
			p.reapIdle(now)
		}
	}
}

func (p *Proxy) releaseLocked(key string, u *upstream) {
	u.stop()
	delete(p.processes, key)
	for _, s := range p.sessions {
		if s.proc == u {
			s.proc = nil
		}
	}
}

// 仅限制代码服务，避免桌面点火与全局服务挤占代码槽位。
func (p *Proxy) codeCount() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for id := range p.processes {
		if strings.HasPrefix(id, "code/") {
			n++
		}
	}
	return n
}

func (p *Proxy) reserveCodeLocked() error {
	limit := p.w.Config.MaxCodeProcesses
	if limit <= 0 {
		limit = 2
	}
	count := 0
	var oldest time.Time
	var victim string
	for key, u := range p.processes {
		if !strings.HasPrefix(key, "code/") {
			continue
		}
		count++
		u.mu.Lock()
		if u.leases == 0 && u.calls == 0 && (victim == "" || u.last.Before(oldest)) {
			oldest, victim = u.last, key
		}
		u.mu.Unlock()
	}
	if count < limit {
		return nil
	}
	if victim == "" {
		return errors.New("代码 MCP 并发已达上限，请稍后再试")
	}
	p.releaseLocked(victim, p.processes[victim])
	return nil
}

func (p *Proxy) reapIdle(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, u := range p.processes {
		u.mu.Lock()
		idle, calls, dead := now.Sub(u.last), u.calls+u.leases, u.dead
		u.mu.Unlock()
		_, _, cfg, err := p.resolve(key)
		limit := time.Duration(cfg.IdleTimeoutMin) * time.Minute
		if limit <= 0 {
			limit = 30 * time.Minute
		}
		if dead || (err == nil && calls == 0 && idle > limit) {
			p.releaseLocked(key, u)
		}
	}
	for id, s := range p.sessions {
		if now.Sub(s.last) > 24*time.Hour {
			delete(p.sessions, id)
			s.close()
		}
	}
}

func (p *Proxy) touchSession(s *mcpSession) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sessions[s.id] == s {
		s.last = time.Now()
	}
}

func (u *upstream) release() {
	u.mu.Lock()
	u.leases--
	u.last = time.Now()
	u.mu.Unlock()
}

// 仅在发送当前 RPC 前恢复上游，已发送而失败的调用绝不自动重放。
func (p *Proxy) sessionProcess(ctx context.Context, s *mcpSession) (*upstream, error) {
	p.mu.Lock()
	if p.sessions[s.id] != s {
		p.mu.Unlock()
		return nil, errors.New("MCP 会话已关闭")
	}
	u := s.proc
	if u != nil {
		u.mu.Lock()
		dead := u.dead
		if !dead {
			u.leases++
		}
		u.last = time.Now()
		u.mu.Unlock()
		if dead {
			u = nil
		}
	}
	p.mu.Unlock()
	if u != nil {
		return u, nil
	}
	initCtx, cancel := context.WithTimeout(ctx, mcpInitTimeout)
	defer cancel()
	u, _, err := p.acquire(initCtx, s.key, s.initParams)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sessions[s.id] != s {
		u.release()
		return nil, errors.New("MCP 会话已关闭")
	}
	s.proc = u
	return u, nil
}
func (p *Proxy) resolve(key string) (string, string, defaults.MCPUpstream, error) {
	kind, id, _ := strings.Cut(key, "/")
	switch kind {
	case "code":
		project, dir, e := p.w.project(id)
		if e != nil {
			return "", "", defaults.MCPUpstream{}, e
		}
		if project.MCPBackend == "none" {
			return "", "", defaults.MCPUpstream{}, errors.New("此项目未配置代码 MCP")
		}
		cfg, ok := p.w.upstreams[project.MCPBackend]
		if !ok {
			return "", "", cfg, errors.New("未知 MCP backend")
		}
		return dir, id, cfg, nil
	case "cua":
		if !p.w.Desktop {
			return "", "", defaults.MCPUpstream{}, errors.New("桌面能力未启用")
		}
		return p.w.Home, "cua", p.w.upstreams["cua"], nil
	case "global":
		if !defaults.ValidID(id) || id == "cua" || id == "serena" || id == "desktop-commander" {
			return "", "", defaults.MCPUpstream{}, errors.New("非法全局 MCP")
		}
		cfg, ok := p.w.upstreams[id]
		if !ok {
			return "", "", cfg, errors.New("全局 MCP 不存在")
		}
		return p.w.Home, id, cfg, nil
	}
	return "", "", defaults.MCPUpstream{}, errors.New("未知 MCP 端点")
}
func (p *Proxy) process(ctx context.Context, key string, params json.RawMessage) (*upstream, json.RawMessage, error) {
	u, init, e := p.acquire(ctx, key, params)
	if e == nil {
		u.release()
	}
	return u, init, e
}

func (p *Proxy) acquire(ctx context.Context, key string, params json.RawMessage) (*upstream, json.RawMessage, error) {
	dir, id, cfg, e := p.resolve(key)
	if e != nil {
		return nil, nil, e
	}
	p.mu.Lock()
	select {
	case <-p.stop:
		p.mu.Unlock()
		return nil, nil, errors.New("MCP 网关已关闭")
	default:
	}
	u := p.processes[key]
	if u != nil {
		u.mu.Lock()
		dead := u.dead
		u.last = time.Now()
		u.mu.Unlock()
		if dead {
			u = nil
		}
	}
	if u == nil {
		if strings.HasPrefix(key, "code/") {
			if err := p.reserveCodeLocked(); err != nil {
				p.mu.Unlock()
				return nil, nil, err
			}
		}
		args := append([]string{}, cfg.Cmd...)
		for i := range args {
			args[i] = strings.ReplaceAll(args[i], "{{project_dir}}", dir)
		}
		u, e = startUpstream(args, dir, filepath.Join(p.w.Home, "logs", "mcp-"+id+".log"), func(m RPC) { p.broadcast(key, m) })
		if e == nil {
			p.processes[key] = u
		}
	}
	if e == nil {
		u.mu.Lock()
		u.leases++
		u.mu.Unlock()
	}
	p.mu.Unlock()
	if e != nil {
		return nil, nil, e
	}
	init, e := u.init(ctx, params)
	if e != nil {
		u.release()
		u.stop()
		p.mu.Lock()
		if p.processes[key] == u {
			delete(p.processes, key)
		}
		for _, s := range p.sessions {
			if s.proc == u {
				s.proc = nil
			}
		}
		p.mu.Unlock()
		return nil, nil, e
	}
	return u, init, nil
}
func (p *Proxy) Handler(key string, w http.ResponseWriter, r *http.Request) {
	id := r.Header.Get("Mcp-Session-Id")
	p.mu.Lock()
	s := p.sessions[id]
	if s != nil {
		s.last = time.Now()
	}
	p.mu.Unlock()
	if s != nil && s.key != key {
		http.Error(w, "MCP session endpoint mismatch", 404)
		return
	}
	if r.Method == "DELETE" {
		if s == nil {
			http.Error(w, "unknown MCP session", 404)
			return
		}
		p.mu.Lock()
		delete(p.sessions, id)
		s.close()
		p.mu.Unlock()
		w.WriteHeader(204)
		return
	}
	if r.Method == "GET" {
		if s == nil {
			http.Error(w, "unknown MCP session", 404)
			return
		}
		if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			http.Error(w, "Accept text/event-stream required", 406)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "stream unavailable", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, ": connected\n\n")
		flusher.Flush()
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-p.stop:
				return
			case <-s.done:
				return
			case m := <-s.events:
				p.touchSession(s)
				b, _ := json.Marshal(m)
				if _, err := fmt.Fprintf(w, "event: message\ndata: %s\n\n", b); err != nil {
					return
				}
				flusher.Flush()
			case <-tick.C:
				p.touchSession(s)
				if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	}
	if r.Method != "POST" {
		w.Header().Set("Allow", "GET, POST, DELETE")
		http.Error(w, "method not allowed", 405)
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "Content-Type application/json required", 415)
		return
	}
	var m RPC
	if e := protocol.Decode(w, r, &m); e != nil || m.JSONRPC != "2.0" || m.Method == "" {
		protocol.JSON(w, 400, rpcError(nil, -32600, "invalid JSON-RPC request"))
		return
	}
	if m.Method == "initialize" {
		if key == "cua" {
			if err := p.desktopAllowed(r.URL.Query().Get("dispatch_id")); err != nil {
				protocol.JSON(w, 200, rpcError(m.ID, -32002, err.Error()))
				return
			}
		}
		if len(m.ID) == 0 {
			http.Error(w, "initialize needs id", 400)
			return
		}
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(m.Params, &params) != nil {
			protocol.JSON(w, 400, rpcError(m.ID, -32602, "invalid initialize params"))
			return
		}
		switch params.ProtocolVersion {
		case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
		default:
			params.ProtocolVersion = "2025-11-25"
		}
		ctx, cancel := context.WithTimeout(r.Context(), mcpInitTimeout)
		defer cancel()
		var u *upstream
		var result json.RawMessage
		var e error
		if strings.HasPrefix(key, "code/") {
			// 代码端点独立完成握手。客户端的注册、探活、OpenSpec 与被拒请求均不启动语言服务。
			_, _, _, e = p.resolve(key)
			result, _ = json.Marshal(map[string]any{"protocolVersion": params.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]bool{"listChanged": true}}, "serverInfo": map[string]string{"name": "dist-agent", "version": p.w.Version}})
		} else {
			u, result, e = p.process(ctx, key, m.Params)
		}
		if e != nil {
			var upstreamErr *RPCError
			if errors.As(e, &upstreamErr) {
				protocol.JSON(w, 200, RPC{JSONRPC: "2.0", ID: m.ID, Error: upstreamErr})
			} else {
				protocol.JSON(w, 200, rpcError(m.ID, -32000, e.Error()))
			}
			return
		}
		var negotiated struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(result, &negotiated) == nil && negotiated.ProtocolVersion != "" {
			params.ProtocolVersion = negotiated.ProtocolVersion
		}
		sid := protocol.ID()
		s = &mcpSession{id: sid, key: key, dispatch: r.URL.Query().Get("dispatch_id"), proc: u, version: params.ProtocolVersion, last: time.Now(), events: make(chan RPC, 64), initParams: append(json.RawMessage(nil), m.Params...), done: make(chan struct{})}
		p.mu.Lock()
		select {
		case <-p.stop:
			p.mu.Unlock()
			s.close()
			http.Error(w, "MCP 网关已关闭", 503)
			return
		default:
		}
		if len(p.sessions) >= 1024 {
			p.mu.Unlock()
			http.Error(w, "too many sessions", 503)
			return
		}
		p.sessions[sid] = s
		p.mu.Unlock()
		w.Header().Set("Mcp-Session-Id", sid)
		protocol.JSON(w, 200, RPC{JSONRPC: "2.0", ID: m.ID, Result: result})
		return
	}
	if s == nil {
		http.Error(w, "unknown MCP session; initialize again", 404)
		return
	}
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && v != s.version {
		http.Error(w, "MCP protocol version mismatch", 400)
		return
	}
	if len(m.ID) == 0 {
		if m.Method == "notifications/initialized" {
			p.mu.Lock()
			s.ready = true
			p.mu.Unlock()
		}
		w.WriteHeader(202)
		return
	}
	p.mu.Lock()
	ready := s.ready
	p.mu.Unlock()
	if !ready {
		protocol.JSON(w, 200, rpcError(m.ID, -32000, "session not initialized"))
		return
	}
	switch m.Method {
	case "ping", "tools/list", "tools/call":
	default:
		protocol.JSON(w, 200, rpcError(m.ID, -32601, "method not supported by dist-agent gateway"))
		return
	}
	dir, project, cfg, e := p.resolve(key)
	if e != nil {
		protocol.JSON(w, 200, rpcError(m.ID, -32000, e.Error()))
		return
	}
	if m.Method == "ping" {
		protocol.JSON(w, 200, rpcResult(m.ID, map[string]any{}))
		return
	}
	if m.Method == "tools/call" {
		var args struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if json.Unmarshal(m.Params, &args) != nil {
			protocol.JSON(w, 200, rpcError(m.ID, -32602, "invalid tools/call"))
			return
		}
		if key == "cua" {
			if e = p.desktopAllowed(s.dispatch); e != nil {
				code := -32001
				if e.Error() == "PAUSED_BY_HUMAN" {
					code = -32002
				}
				protocol.JSON(w, 200, rpcError(m.ID, code, e.Error()))
				return
			}
			if args.Name == "dist_set_clipboard" || args.Name == "dist_get_clipboard" {
				protocol.JSON(w, 200, p.cuaClipboard(r.Context(), s, m.ID, args.Name, args.Arguments))
				return
			}
		}
		if strings.HasPrefix(key, "code/") && args.Name == "dist_openspec" {
			protocol.JSON(w, 200, p.openSpec(r.Context(), m.ID, project, dir, cfg, args.Arguments))
			return
		}
		if !p.allowed(key, project, cfg, args.Name) {
			protocol.JSON(w, 200, rpcError(m.ID, -32001, "tool blocked by dist-agent gateway policy"))
			return
		}
		if strings.HasPrefix(key, "code/") {
			if e = checkToolPaths(dir, args.Arguments); e != nil {
				protocol.JSON(w, 200, rpcError(m.ID, -32001, e.Error()))
				return
			}
		}
	}
	u, e := p.sessionProcess(r.Context(), s)
	if e != nil {
		var upstreamErr *RPCError
		if errors.As(e, &upstreamErr) {
			protocol.JSON(w, 200, RPC{JSONRPC: "2.0", ID: m.ID, Error: upstreamErr})
		} else {
			protocol.JSON(w, 200, rpcError(m.ID, -32000, e.Error()))
		}
		return
	}
	defer u.release()
	result, e := u.call(r.Context(), m.Method, m.Params)
	if e != nil {
		protocol.JSON(w, 200, rpcError(m.ID, -32000, e.Error()))
		return
	}
	result.ID = m.ID
	if m.Method == "tools/list" && result.Error == nil {
		var list map[string]json.RawMessage
		if json.Unmarshal(result.Result, &list) == nil {
			var tools []map[string]any
			if json.Unmarshal(list["tools"], &tools) == nil {
				filtered := []map[string]any{}
				for _, tool := range tools {
					name, _ := tool["name"].(string)
					if name != "dist_openspec" && p.allowed(key, project, cfg, name) {
						filtered = append(filtered, tool)
					}
				}
				if strings.HasPrefix(key, "code/") && isDir(filepath.Join(dir, "openspec")) && p.allowed(key, project, cfg, "dist_openspec") {
					filtered = append(filtered, openSpecTool())
				}
				if key == "cua" {
					filtered = append(filtered, clipboardTools()...)
				}
				list["tools"], _ = json.Marshal(filtered)
				result.Result, _ = json.Marshal(list)
			}
		}
	}
	protocol.JSON(w, 200, result)
}
func contains(a []string, v string) bool {
	for _, s := range a {
		if s == v {
			return true
		}
	}
	return false
}
func (p *Proxy) allowed(key, project string, cfg defaults.MCPUpstream, name string) bool {
	if strings.HasPrefix(key, "code/") && contains([]string{"execute_shell_command", "execute_command", "start_process", "interact_with_process"}, name) {
		return false
	}
	if contains(cfg.DenyTools, name) {
		return false
	}
	if !strings.HasPrefix(key, "code/") {
		return true
	}
	p.w.mu.Lock()
	ro := p.w.policy.ReadOnly[project]
	p.w.mu.Unlock()
	if ro {
		return contains(cfg.ReadTools, name)
	}
	return contains(cfg.ReadTools, name) || contains(cfg.WriteTools, name)
}
func (p *Proxy) desktopAllowed(id string) error {
	if p.w.Paused() {
		return errors.New("PAUSED_BY_HUMAN")
	}
	if id == "" {
		return errors.New("CUA 需要 dispatch_id 关联当前桌面任务")
	}
	r, e := p.w.Store.Read(id)
	if e != nil {
		return e
	}
	if r.Request.Mode != "desktop" || protocol.IsTerminal(r.Event.Event) {
		return errors.New("桌面任务不在运行中")
	}
	return nil
}
func (p *Proxy) cuaClipboard(ctx context.Context, s *mcpSession, id json.RawMessage, name string, args map[string]any) RPC {
	upstreamName := "clipboard_read"
	upstreamArgs := map[string]any{}
	if name == "dist_set_clipboard" {
		text, ok := args["text"].(string)
		if !ok {
			return rpcError(id, -32602, "text must be a string")
		}
		upstreamName = "clipboard_write"
		upstreamArgs = map[string]any{"text": text}
	}
	if u, err := p.sessionProcess(ctx, s); err == nil {
		params, _ := json.Marshal(map[string]any{"name": upstreamName, "arguments": upstreamArgs})
		res, callErr := u.call(ctx, "tools/call", params)
		u.release()
		if callErr == nil && res.Error == nil && !mcpResultIsError(res.Result) {
			res.ID = id
			return res
		}
	}
	return p.clipboard(id, name, args)
}
func mcpResultIsError(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var payload struct {
		IsError bool `json:"isError"`
	}
	return json.Unmarshal(raw, &payload) == nil && payload.IsError
}
func (p *Proxy) clipboard(id json.RawMessage, name string, args map[string]any) RPC {
	var text string
	var e error
	if name == "dist_set_clipboard" {
		var ok bool
		text, ok = args["text"].(string)
		if !ok {
			return rpcError(id, -32602, "text must be a string")
		}
		if p.w.ClipboardWrite == nil {
			return rpcError(id, -32000, "clipboard requires desktop event loop")
		}
		e = p.w.ClipboardWrite(text)
		text = "剪贴板已写入"
	} else {
		if p.w.ClipboardRead == nil {
			return rpcError(id, -32000, "clipboard requires desktop event loop")
		}
		text, e = p.w.ClipboardRead()
	}
	if e != nil {
		return rpcError(id, -32000, e.Error())
	}
	return rpcResult(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}})
}
func clipboardTools() []map[string]any {
	return []map[string]any{{"name": "dist_set_clipboard", "description": "写入目标机剪贴板", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]string{"type": "string"}}, "required": []string{"text"}}}, {"name": "dist_get_clipboard", "description": "读取目标机剪贴板", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}}}
}
func checkToolPaths(root string, args map[string]any) error {
	for key, v := range args {
		switch key {
		case "path", "file_path", "relative_path", "source", "destination", "source_path", "destination_path":
			if s, ok := v.(string); ok {
				if e := withinPath(root, s); e != nil {
					return e
				}
			}
		case "paths":
			if a, ok := v.([]any); ok {
				for _, v := range a {
					if s, ok := v.(string); ok {
						if e := withinPath(root, s); e != nil {
							return e
						}
					}
				}
			}
		}
	}
	return nil
}
func withinPath(root, path string) error {
	if path == "" {
		return nil
	}
	p := path
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	check := p
	for {
		real, e := filepath.EvalSymlinks(check)
		if e == nil {
			rel, e := filepath.Rel(root, real)
			if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return errors.New("tool path outside project")
			}
			break
		}
		parent := filepath.Dir(check)
		if parent == check {
			return e
		}
		check = parent
	}
	rel, e := filepath.Rel(root, p)
	if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("tool path outside project")
	}
	return nil
}
