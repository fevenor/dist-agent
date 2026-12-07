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
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/worker"
	"github.com/coder/websocket"
	"gopkg.in/yaml.v3"
)

func (s *Control) LANHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ws", s.websocket)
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
	mux.HandleFunc("GET /v1/releases/{platform}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("platform")
		switch name {
		case "linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64":
		case "windows-amd64", "windows-arm64":
			name += ".exe"
		default:
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(s.Home, "releases", name))
	})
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
	p := &peer{conn: conn, pending: map[string]chan protocol.CommandResult{}}
	if e = s.hello(h, p); e != nil {
		_ = conn.Close(websocket.StatusPolicyViolation, e.Error())
		return
	}
	defer s.disconnected(h.HostID, p)
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				ping, c := context.WithTimeout(ctx, 30*time.Second)
				e := conn.Ping(ping)
				c()
				if e != nil {
					_ = conn.CloseNow()
					return
				}
				s.mu.Lock()
				v := s.hosts[h.HostID]
				v.LastSeen = time.Now()
				s.hosts[h.HostID] = v
				s.mu.Unlock()
			}
		}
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
func (s *Control) LocalHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /local/state", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		tasks := []TaskView{}
		for _, t := range s.tasks {
			if project := r.URL.Query().Get("project_id"); project != "" && project != t.Request.ProjectID {
				continue
			}
			if owner := r.URL.Query().Get("owner_session_id"); owner != "" && owner != t.Request.OwnerSessionID {
				continue
			}
			tasks = append(tasks, t)
		}
		protocol.JSON(w, 200, map[string]any{"version": s.Version, "hosts": s.hosts, "tasks": tasks, "candidates": s.candidates, "projects": s.projects})
	})
	mux.HandleFunc("GET /local/logs", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("dispatch_id")
		s.mu.Lock()
		t, ok := s.tasks[id]
		h := s.hosts[t.Request.TargetHost]
		s.mu.Unlock()
		if !ok {
			localResult(w, nil, errors.New("未知任务"))
			return
		}
		req, e := http.NewRequestWithContext(r.Context(), "GET", strings.TrimRight(h.MCPBaseURL, "/")+"/logs/"+url.PathEscape(id), nil)
		if e != nil {
			localResult(w, nil, e)
			return
		}
		req.Header.Set("Authorization", "Bearer "+s.Config.AuthToken)
		client := http.Client{Timeout: 15 * time.Second}
		resp, e := client.Do(req)
		if e != nil {
			localResult(w, nil, e)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			localResult(w, nil, fmt.Errorf("日志 HTTP %d", resp.StatusCode))
			return
		}
		b, e := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if e != nil {
			localResult(w, nil, e)
			return
		}
		protocol.JSON(w, 200, map[string]string{"text": string(b)})
	})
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
		if !defaults.ValidID(p.ID) {
			localResult(w, nil, errors.New("非法项目标识"))
			return
		}
		if p.RelPath == "" {
			p.RelPath = p.ID
		}
		if e := defaults.ValidRelative(p.RelPath); e != nil {
			localResult(w, nil, e)
			return
		}
		s.mu.Lock()
		s.projects[p.ID] = p
		list := []defaults.Project{}
		for _, v := range s.projects {
			list = append(list, v)
		}
		b, e := yaml.Marshal(map[string]any{"projects": list})
		if e == nil {
			e = worker.AtomicWrite(filepath.Join(s.Home, "projects.yaml"), b, 0600)
		}
		s.mu.Unlock()
		if e == nil {
			resolved := s.Project(p.ID)
			ctx, c := context.WithTimeout(r.Context(), 15*time.Second)
			defer c()
			_, e = s.Call(ctx, resolved.PrimaryHost, "project.configure", resolved)
			if e == nil {
				s.mu.Lock()
				h := s.hosts[resolved.PrimaryHost]
				s.mu.Unlock()
				e = s.Anchor(resolved, h.MCPBaseURL)
			}
		}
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
			if q.HostID == "" {
				q.HostID = s.Project(q.ProjectID).PrimaryHost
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
			HostID  string `json:"host_id"`
			Version string `json:"version"`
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
			localResult(w, nil, errors.New("请提供正式发布版本，或准备 releases/version"))
			return
		}
		result := map[string]string{}
		for _, host := range s.targets(q.HostID) {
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
				ctx, c := context.WithTimeout(r.Context(), 2*time.Minute)
				_, e = s.Call(ctx, host, "upgrade.trigger", worker.UpgradeRequest{Version: q.Version, DownloadURL: s.downloadBase(host) + "/v1/releases/" + platform, SHA256: Hash(b)})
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
func (s *Control) downloadBase(host string) string {
	addr := s.Config.ControlListen
	listen, port, _ := net.SplitHostPort(addr)
	if listen == "" || listen == "0.0.0.0" || listen == "::" {
		listen = "127.0.0.1"
		s.mu.Lock()
		h := s.hosts[host]
		s.mu.Unlock()
		if u, e := url.Parse(h.MCPBaseURL); e == nil && u.Host != "" {
			if c, e := net.DialTimeout("udp", u.Host, time.Second); e == nil {
				listen = c.LocalAddr().(*net.UDPAddr).IP.String()
				_ = c.Close()
			}
		}
	}
	return "http://" + net.JoinHostPort(listen, port)
}
func (s *Control) Run(ctx context.Context) error {
	lan, e := net.Listen("tcp", s.Config.ControlListen)
	if e != nil {
		return e
	}
	defer lan.Close()
	s.Config.ControlListen = lan.Addr().String()
	local, e := net.Listen("tcp", s.Config.LocalAPI)
	if e != nil {
		return e
	}
	defer local.Close()
	s.Config.LocalAPI = local.Addr().String()
	if e = s.BuildBundles(); e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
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
	for _, p := range s.peers {
		_ = p.conn.CloseNow()
	}
	s.mu.Unlock()
	for _, server := range servers {
		stop, c := context.WithTimeout(context.Background(), 3*time.Second)
		_ = server.Shutdown(stop)
		c()
	}
	return e
}
