package worker

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"github.com/coder/websocket"
)

func (w *Worker) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /internal/hook", func(rw http.ResponseWriter, r *http.Request) {
		var h protocol.Hook
		if e := protocol.Decode(rw, r, &h); e != nil {
			protocol.JSON(rw, 400, map[string]string{"error": e.Error()})
			return
		}
		reply(rw, w.Hook(h))
	})
	mux.HandleFunc("POST /local/desktop/pause", func(rw http.ResponseWriter, r *http.Request) { reply(rw, w.Pause(true)) })
	mux.HandleFunc("POST /local/desktop/resume", func(rw http.ResponseWriter, r *http.Request) { reply(rw, w.Pause(false)) })
	mux.HandleFunc("GET /health", func(rw http.ResponseWriter, r *http.Request) {
		protocol.JSON(rw, 200, map[string]any{"host_id": w.Config.HostID, "version": w.Version, "desktop_paused": w.Paused()})
	})
	for _, pattern := range []string{"/mcp/code/{project_id}", "/mcp/global/{name}", "/mcp/cua"} {
		mux.HandleFunc(pattern, func(rw http.ResponseWriter, r *http.Request) {
			key := strings.TrimPrefix(r.URL.Path, "/mcp/")
			w.proxy.Handler(key, rw, r)
		})
	}
	mux.HandleFunc("GET /logs/{dispatch_id}", func(rw http.ResponseWriter, r *http.Request) {
		id := r.PathValue("dispatch_id")
		if !defaults.ValidID(id) {
			http.Error(rw, "invalid dispatch_id", 400)
			return
		}
		name := r.URL.Query().Get("file")
		if name == "" {
			name = "output.log"
		}
		if name != "output.log" && name != "runner.log" && name != "result.json" {
			http.Error(rw, "unknown evidence file", 404)
			return
		}
		http.ServeFile(rw, r, filepath.Join(w.Store.LogDir(id), name))
	})
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" {
			u, e := url.Parse(origin)
			if e != nil || u.Host != r.Host {
				http.Error(rw, "origin rejected", 403)
				return
			}
		}
		local := r.URL.Path == "/internal/hook" || strings.HasPrefix(r.URL.Path, "/local/")
		if local && !protocol.Loopback(r) {
			http.Error(rw, "loopback only", 403)
			return
		}
		if !local && !protocol.Loopback(r) && !protocol.Authorized(r, w.Config.AuthToken) {
			http.Error(rw, "unauthorized", 401)
			return
		}
		mux.ServeHTTP(rw, r)
	})
}
func reply(w http.ResponseWriter, e error) {
	if e != nil {
		protocol.JSON(w, 400, map[string]string{"error": e.Error()})
	} else {
		protocol.JSON(w, 200, map[string]bool{"ok": true})
	}
}
func (w *Worker) Run(ctx context.Context) error {
	ln, e := net.Listen("tcp", w.Config.HTTPListen)
	if e != nil {
		return e
	}
	w.Config.HTTPListen = ln.Addr().String()
	server := &http.Server{Handler: w.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errc := make(chan error, 3)
	go func() { errc <- server.Serve(ln) }()
	go func() { errc <- w.Watch(ctx) }()
	if w.Config.ControlWSURL != "" {
		go func() { errc <- w.Connect(ctx) }()
	}
	select {
	case <-ctx.Done():
		e = nil
	case e = <-errc:
		if errors.Is(e, http.ErrServerClosed) {
			e = nil
		}
	}
	cancel()
	stop, c := context.WithTimeout(context.Background(), 5*time.Second)
	defer c()
	_ = server.Shutdown(stop)
	w.proxy.Close()
	return e
}
func (w *Worker) Connect(ctx context.Context) error {
	events := make(chan protocol.Envelope, 256)
	w.SetEmitter(func(m protocol.Envelope) {
		select {
		case events <- m:
		default:
		}
	})
	defer w.SetEmitter(nil)
	delay := time.Second
	for ctx.Err() == nil {
		conn, _, e := websocket.Dial(ctx, w.Config.ControlWSURL, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer " + w.Config.AuthToken}}})
		if e != nil {
			log.Printf("控制面连接失败，将重连: %v", e)
			if !waitContext(ctx, delay) {
				return nil
			}
			if delay < 30*time.Second {
				delay *= 2
			}
			continue
		}
		delay = time.Second
		w.setConnected(true)
		conn.SetReadLimit(8 << 20)
		for len(events) > 0 {
			<-events
		}
		session, cancel := context.WithCancel(ctx)
		hello := protocol.Message("host.hello", "", w.Hello())
		b, _ := json.Marshal(hello)
		if e = conn.Write(session, websocket.MessageText, b); e != nil {
			cancel()
			_ = conn.CloseNow()
			continue
		}
		go func() {
			defer cancel()
			for {
				select {
				case <-session.Done():
					return
				case m := <-events:
					b, _ := json.Marshal(m)
					if conn.Write(session, websocket.MessageText, b) != nil {
						return
					}
				}
			}
		}()
		for {
			_, b, e := conn.Read(session)
			if e != nil {
				break
			}
			var m protocol.Envelope
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			if m.Type == "command.result" {
				continue
			}
			go func(m protocol.Envelope) {
				data, e := w.HandleCommand(session, m.Type, m.Payload)
				result := protocol.CommandResult{}
				if e != nil {
					result.Error = e.Error()
				} else {
					result.Data, _ = json.Marshal(data)
				}
				response := protocol.Message("command.result", m.ID, result)
				b, _ := json.Marshal(response)
				_ = conn.Write(session, websocket.MessageText, b)
			}(m)
		}
		cancel()
		w.setConnected(false)
		_ = conn.CloseNow()
		if !waitContext(ctx, time.Second) {
			return nil
		}
	}
	return nil
}
func (w *Worker) HandleCommand(ctx context.Context, kind string, raw json.RawMessage) (any, error) {
	switch kind {
	case "task.desktop_event":
		var h protocol.Hook
		if e := json.Unmarshal(raw, &h); e != nil {
			return nil, e
		}
		return nil, w.Hook(h)
	case "task.dispatch":
		var q protocol.TaskDispatch
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return w.Dispatch(q)
	case "task.cancel", "task.ack_done":
		var q struct {
			DispatchID string `json:"dispatch_id"`
		}
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		if kind == "task.cancel" {
			return nil, w.Cancel(q.DispatchID)
		}
		w.dispatchMu.Lock()
		defer w.dispatchMu.Unlock()
		return nil, w.Store.Ack(q.DispatchID)
	case "mcp.set_readonly":
		var q struct {
			ProjectID string `json:"project_id"`
			ReadOnly  bool   `json:"read_only"`
		}
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return nil, w.SetReadonly(q.ProjectID, q.ReadOnly)
	case "project.configure":
		var p defaults.Project
		if e := json.Unmarshal(raw, &p); e != nil {
			return nil, e
		}
		return nil, w.ConfigureProject(p)
	case "task.freeze", "task.verify", "task.commit":
		var q protocol.GitRequest
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return w.Git(kind, q)
	case "sync.trigger":
		var q SyncRequest
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return nil, w.ApplySync(ctx, q)
	case "upgrade.trigger":
		var q UpgradeRequest
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return nil, w.Upgrade(ctx, q)
	default:
		return nil, errors.New("未知控制命令: " + kind)
	}
}
