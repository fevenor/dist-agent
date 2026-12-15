package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
	"github.com/coder/websocket"
)

func (s *Control) LANHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ws", s.websocket)
	mux.HandleFunc("POST /v1/reference", s.codeHandler(true))
	mux.HandleFunc("GET /v1/sync/{file}", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSuffix(r.PathValue("file"), ".tar.gz")
		if name != "dev" && name != "walkthrough" {
			http.NotFound(w, r)
			return
		}
		s.mu.Lock()
		b, ok := s.bundles[name]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		if expected := r.URL.Query().Get("hash"); expected != "" && expected != b.Hash {
			http.Error(w, "sync bundle changed; request current state", 409)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(b.Data)
	})
	mux.HandleFunc("GET /v1/releases/{platform}", s.serveRelease)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !protocol.Authorized(r, s.Config.AuthToken) {
			http.Error(w, "unauthorized", 401)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
func (s *Control) websocket(w http.ResponseWriter, r *http.Request) {
	conn, e := websocket.Accept(w, r, &websocket.AcceptOptions{})
	if e != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(8 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	helloCtx, c := context.WithTimeout(ctx, 10*time.Second)
	_, b, e := conn.Read(helloCtx)
	c()
	if e != nil {
		return
	}
	var m protocol.Envelope
	if json.Unmarshal(b, &m) != nil || m.Type != "host.hello" {
		_ = conn.Close(websocket.StatusPolicyViolation, "首条消息必须是 host.hello")
		return
	}
	var h protocol.HostHello
	if json.Unmarshal(m.Payload, &h) != nil {
		return
	}
	base := ""
	if r.Host != "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	p := &peer{conn: conn, pending: map[string]chan protocol.CommandResult{}, downloadBase: base}
	if e = s.hello(h, p); e != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, e.Error())
		return
	}
	defer s.disconnected(h.HostID, p)
	go func() {
		monitorPongs(ctx, conn.Ping, func(at time.Time) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.peers[h.HostID] != p {
				return
			}
			v := s.hosts[h.HostID]
			v.LastSeen, v.LastPongAt = at, at
			s.hosts[h.HostID] = v
		})
		_ = conn.CloseNow()
	}()
	for {
		_, b, e := conn.Read(ctx)
		if e != nil {
			return
		}
		if json.Unmarshal(b, &m) == nil {
			s.event(h.HostID, p, m)
		}
	}
}

// hello 不延长 Pong 截止时间。单次探测也不能越过整条连接的硬期限。
func monitorPongs(ctx context.Context, ping func(context.Context) error, record func(time.Time)) {
	deadline := time.Now().Add(protocol.HeartbeatTimeout)
	ticker := time.NewTicker(protocol.HeartbeatInterval)
	defer ticker.Stop()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	misses := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		case <-ticker.C:
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return
			}
			probe, cancel := context.WithTimeout(ctx, min(remaining, protocol.HeartbeatPingTimeout))
			err := ping(probe)
			cancel()
			if err != nil {
				misses++
				if misses >= protocol.HeartbeatMaxMisses {
					return
				}
				continue
			}
			now := time.Now()
			if !now.Before(deadline) {
				return
			}
			record(now)
			misses = 0
			deadline = now.Add(protocol.HeartbeatTimeout)
			timer.Reset(time.Until(deadline))
		}
	}
}

func (s *Control) LocalHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /local/health", func(w http.ResponseWriter, r *http.Request) { protocol.JSON(w, 200, map[string]bool{"ok": true}) })
	mux.HandleFunc("GET /local/state", s.state)
	mux.HandleFunc("POST /local/code", s.codeHandler(false))
	mux.HandleFunc("POST /local/references", func(w http.ResponseWriter, r *http.Request) {
		var q Grant
		if err := protocol.Decode(w, r, &q); err != nil {
			localResult(w, nil, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		respond(w, map[string]bool{"ok": true}, s.associate(ctx, q))
	})
	mux.HandleFunc("/local/mcp/code/{project_id}", s.proxyCodeMCP)
	s.workspaceRoutes(mux)
	mux.HandleFunc("GET /local/logs", func(w http.ResponseWriter, r *http.Request) {
		tail := int64(1 << 20)
		if raw := r.URL.Query().Get("tail_bytes"); raw != "" {
			value, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				localResult(w, nil, errors.New("tail_bytes 必须为整数"))
				return
			}
			if value > 0 {
				tail = min(value, 1<<20)
			}
		}
		text, total, truncated, _, err := s.fetchTaskLog(r.Context(), r.URL.Query().Get("dispatch_id"), r.URL.Query().Get("file"), tail)
		if err != nil {
			localResult(w, nil, err)
			return
		}
		protocol.JSON(w, 200, map[string]any{"text": text, "truncated": truncated, "total_bytes": total})
	})
	mux.HandleFunc("GET /local/wait", s.waitTask)
	mux.HandleFunc("GET /local/events", s.events)
	mux.HandleFunc("POST /local/dispatch", func(w http.ResponseWriter, r *http.Request) {
		var q protocol.TaskDispatch
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		ctx, c := context.WithTimeout(r.Context(), 30*time.Second)
		defer c()
		data, e := s.Dispatch(ctx, q)
		localResult(w, data, e)
	})
	mux.HandleFunc("POST /local/projects", func(w http.ResponseWriter, r *http.Request) {
		var p defaults.Project
		if e := protocol.Decode(w, r, &p); e != nil {
			localResult(w, nil, e)
			return
		}
		if p.RelPath == "" {
			p.RelPath = p.ID
		}
		if p.PrimaryHost == "" {
			p.PrimaryHost = s.Project(p.ID).PrimaryHost
		}
		_, e := s.Attach(r.Context(), AttachRequest{HostID: p.PrimaryHost, RelPath: p.RelPath, ProjectID: p.ID, MCPBackend: p.MCPBackend})
		localResult(w, nil, e)
	})
	mux.HandleFunc("POST /local/desktop/event", func(w http.ResponseWriter, r *http.Request) {
		var h protocol.Hook
		if e := protocol.Decode(w, r, &h); e != nil {
			localResult(w, nil, e)
			return
		}
		s.mu.Lock()
		task, ok := s.tasks[h.DispatchID]
		s.mu.Unlock()
		if !ok || task.Request.Mode != "desktop" {
			localResult(w, nil, errors.New("未知桌面任务"))
			return
		}
		ctx, c := context.WithTimeout(r.Context(), 15*time.Second)
		defer c()
		data, e := s.Call(ctx, task.Request.TargetHost, "task.desktop_event", h)
		localResult(w, data, e)
	})
	mux.HandleFunc("POST /local/cancel", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			DispatchID string `json:"dispatch_id"`
		}
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		s.mu.Lock()
		task, ok := s.tasks[q.DispatchID]
		s.mu.Unlock()
		if !ok {
			localResult(w, nil, errors.New("未知任务"))
			return
		}
		ctx, c := context.WithTimeout(r.Context(), 15*time.Second)
		defer c()
		data, e := s.Call(ctx, task.Request.TargetHost, "task.cancel", q)
		localResult(w, data, e)
	})
	mux.HandleFunc("POST /local/mcp/readonly", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ProjectID string `json:"project_id"`
			HostID    string `json:"host_id"`
			ReadOnly  bool   `json:"read_only"`
		}
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		if q.HostID == "" {
			q.HostID = s.Project(q.ProjectID).PrimaryHost
		}
		ctx, c := context.WithTimeout(r.Context(), 15*time.Second)
		defer c()
		data, e := s.Call(ctx, q.HostID, "mcp.set_readonly", q)
		localResult(w, data, e)
	})
	for _, action := range []string{"freeze", "verify", "commit"} {
		mux.HandleFunc("POST /local/"+action, func(w http.ResponseWriter, r *http.Request) {
			var q struct {
				protocol.GitRequest
				HostID string `json:"host_id"`
			}
			if e := protocol.Decode(w, r, &q); e != nil {
				localResult(w, nil, e)
				return
			}
			// 定格、复验与提交只面向已登记的跨机项目，主控本机工作副本不参与。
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
			data, e := s.Call(ctx, q.HostID, "task."+action, q.GitRequest)
			if e == nil {
				s.mu.Lock()
				if action == "freeze" {
					var candidate protocol.Candidate
					if json.Unmarshal(data, &candidate) == nil {
						s.candidates[q.ProjectID] = candidate
					}
				} else if action == "commit" {
					delete(s.candidates, q.ProjectID)
				}
				s.mu.Unlock()
			}
			localResult(w, data, e)
		})
	}
	mux.HandleFunc("POST /local/sync", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			HostID string `json:"host_id"`
		}
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		if e := s.BuildBundles(); e != nil {
			localResult(w, nil, e)
			return
		}
		result := map[string]string{}
		for _, host := range s.targets(q.HostID) {
			e := s.syncHost(r.Context(), host, true)
			if e != nil {
				result[host] = e.Error()
			} else {
				result[host] = "ok"
			}
		}
		protocol.JSON(w, 200, result)
	})
	mux.HandleFunc("POST /local/upgrade", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			HostID  string   `json:"host_id"`
			HostIDs []string `json:"host_ids,omitempty"`
			Version string   `json:"version"`
		}
		if e := protocol.Decode(w, r, &q); e != nil {
			localResult(w, nil, e)
			return
		}
		if q.Version == "" {
			b, _ := os.ReadFile(filepath.Join(s.Home, "releases", "version"))
			q.Version = strings.TrimSpace(string(b))
		}
		if q.Version == "" {
			q.Version = s.Version
		}
		result := map[string]string{}
		hosts := q.HostIDs
		if len(hosts) == 0 {
			hosts = s.targets(q.HostID)
		}
		automaticTargets := len(q.HostIDs) == 0 && q.HostID == ""
		seen := map[string]bool{}
		for _, host := range hosts {
			if host == "control-local" {
				if !automaticTargets {
					result[host] = "control-local 随主控进程升级，不支持单独触发远程升级"
				}
				continue
			}
			if seen[host] {
				continue
			}
			seen[host] = true
			s.mu.Lock()
			h := s.hosts[host]
			s.mu.Unlock()
			platform := h.OS + "-" + h.Arch
			name := platform
			if h.OS == "windows" {
				name += ".exe"
			}
			b, e := os.ReadFile(filepath.Join(s.Home, "releases", name))
			if e == nil {
				ctx, c := context.WithTimeout(r.Context(), 14*time.Minute)
				_, e = s.Call(ctx, host, "upgrade.trigger", worker.UpgradeRequest{Version: q.Version, DownloadURL: s.downloadURLFor(host, "/v1/releases/"+platform), SHA256: Hash(b)})
				c()
			}
			if e != nil {
				result[host] = e.Error()
			} else {
				result[host] = "accepted"
			}
		}
		protocol.JSON(w, 200, result)
	})
	mux.HandleFunc("POST /local/cua/tools", s.cuaTools)
	mux.HandleFunc("POST /local/cua/call", s.cuaCall)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !protocol.Loopback(r) {
			http.Error(w, "loopback only", 403)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, e := url.Parse(origin)
			if e != nil || u.Host != r.Host {
				http.Error(w, "origin rejected", 403)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

var logClient = func() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 8
	return &http.Client{Transport: transport, Timeout: 15 * time.Second}
}()

// fetchTaskLog 保持 UI 日志返回兼容，同时供阻塞等待超时获取小段尾部。
func (s *Control) fetchTaskLog(ctx context.Context, dispatchID, file string, tailBytes int64) (text string, total int64, truncated bool, statusCode int, err error) {
	s.mu.Lock()
	task, ok := s.tasks[dispatchID]
	host := s.hosts[task.Request.TargetHost]
	token := s.Config.AuthToken
	s.mu.Unlock()
	if !ok {
		return "", 0, false, 400, errors.New("未知任务")
	}
	if file == "" {
		file = "output.log"
	}
	if tailBytes <= 0 || tailBytes > 1<<20 {
		tailBytes = 1 << 20
	}
	query := url.Values{"file": {file}, "tail_bytes": {strconv.FormatInt(tailBytes, 10)}}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(host.MCPBaseURL, "/")+"/logs/"+url.PathEscape(dispatchID)+"?"+query.Encode(), nil)
	if err != nil {
		return "", 0, false, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := logClient.Do(req)
	if err != nil {
		return "", 0, false, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		message := fmt.Sprintf("日志 HTTP %d", resp.StatusCode)
		if resp.StatusCode == http.StatusNotFound {
			switch file {
			case "runner.log":
				message = "runner.log 尚未生成（使用 systemd/launchctl 托管或未触发启动器日志）"
			case "result.json":
				message = "result.json 不存在（该任务未写入独立结果文件，请查看 output.log 或 task event.summary）"
			}
		}
		return "", 0, false, resp.StatusCode, errors.New(message)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, tailBytes))
	if err != nil {
		return "", 0, false, resp.StatusCode, err
	}
	total, parseErr := strconv.ParseInt(resp.Header.Get("X-Log-Total-Bytes"), 10, 64)
	if parseErr != nil || total < int64(len(b)) {
		total = max(resp.ContentLength, int64(len(b)))
	}
	truncated = resp.Header.Get("X-Log-Truncated") == "true" || total > int64(len(b))
	return string(b), total, truncated, resp.StatusCode, nil
}

func (s *Control) waitTask(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("dispatch_id")
	seconds := int64(120)
	if raw := r.URL.Query().Get("timeout_sec"); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			localResult(w, nil, errors.New("timeout_sec 必须为整数"))
			return
		}
		if value > 0 {
			seconds = min(value, 150)
		}
	}
	timer := time.NewTimer(time.Duration(seconds) * time.Second)
	defer timer.Stop()
	timedOut := false
	for {
		if r.Context().Err() != nil {
			return
		}
		s.mu.Lock()
		task, ok := s.tasks[id]
		ch := s.waitChannelLocked()
		s.mu.Unlock()
		if !ok {
			localResult(w, nil, errors.New("未知任务"))
			return
		}
		if task.State != protocol.StateRunning || timedOut {
			result := map[string]any{"dispatch_id": id, "state": task.State, "timed_out": timedOut && task.State == protocol.StateRunning, "task": task}
			if timedOut && task.State == protocol.StateRunning {
				ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
				text, total, truncated, _, err := s.fetchTaskLog(ctx, id, "output.log", 4096)
				cancel()
				if err == nil {
					result["log_tail"], result["log_total_bytes"], result["log_truncated"] = text, total, truncated
				}
			}
			if r.Context().Err() == nil {
				protocol.JSON(w, 200, result)
			}
			return
		}
		select {
		case <-ch:
		case <-timer.C:
			timedOut = true
		case <-r.Context().Done():
			return
		}
	}
}

func localResult(w http.ResponseWriter, data json.RawMessage, e error) {
	if e != nil {
		protocol.JSON(w, 400, map[string]string{"error": e.Error()})
		return
	}
	if len(data) == 0 {
		data = json.RawMessage(`{"ok":true}`)
	}
	protocol.JSON(w, 200, data)
}
func (s *Control) targets(host string) []string {
	if host != "" {
		return []string{host}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for id, h := range s.hosts {
		if h.State == protocol.HostOnline || h.State == protocol.HostBusy {
			out = append(out, id)
		}
	}
	return out
}
func (s *Control) Run(ctx context.Context) error {
	lan, e := net.Listen("tcp", s.Config.ControlListen)
	if e != nil {
		return e
	}
	defer lan.Close()
	s.mu.Lock()
	s.Config.ControlListen = lan.Addr().String()
	s.mu.Unlock()
	local, e := net.Listen("tcp", s.Config.LocalAPI)
	if e != nil {
		return e
	}
	defer local.Close()
	s.mu.Lock()
	s.Config.LocalAPI = local.Addr().String()
	s.mu.Unlock()
	if e = s.BuildBundles(); e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if e = EnsureSharedAnchorAssets(s.Home); e != nil {
		return e
	}
	if e = s.cleanOrphanTmp(time.Now()); e != nil {
		return e
	}
	s.mu.Lock()
	s.runCtx = ctx
	s.mu.Unlock()
	s.background(s.runCron)
	s.background(s.runFlows)
	s.background(func(ctx context.Context) { s.Refresh(ctx, "") })
	errs := make(chan error, 3)
	servers := []*http.Server{{Handler: s.LANHandler(), ReadHeaderTimeout: 10 * time.Second}, {Handler: s.LocalHandler(), ReadHeaderTimeout: 10 * time.Second}}
	if s.Local != nil {
		s.Local.SetEmitter(func(m protocol.Envelope) { s.event("control-local", nil, m) })
		_ = s.hello(s.Local.Hello(), nil)
		go func() { errs <- s.Local.Run(ctx) }()
	}
	go func() { errs <- servers[0].Serve(lan) }()
	go func() { errs <- servers[1].Serve(local) }()
	select {
	case <-ctx.Done():
		e = nil
	case e = <-errs:
		if errors.Is(e, http.ErrServerClosed) {
			e = nil
		}
	}
	cancel()
	s.mu.Lock()
	s.stopping = true
	for _, p := range s.peers {
		_ = p.conn.CloseNow()
	}
	s.mu.Unlock()
	for _, server := range servers {
		stop, c := context.WithTimeout(context.Background(), 3*time.Second)
		_ = server.Shutdown(stop)
		c()
	}
	s.backgroundWG.Wait()
	return e
}

func (s *Control) serveRelease(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("platform")
	switch name {
	case "linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64":
	case "windows-amd64", "windows-arm64":
		name += ".exe"
	default:
		http.NotFound(w, r)
		return
	}
	file := filepath.Join(s.Home, "releases", name)
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="dist-agent-`+name+`"`)
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, file)
}
