package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"github.com/coder/websocket"
)

func (w *Worker) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /local/reference/{dispatch}", w.referenceMCP)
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
		path := filepath.Join(w.Store.LogDir(id), name)
		var tail int64
		if raw := r.URL.Query().Get("tail_bytes"); raw != "" {
			var err error
			tail, err = strconv.ParseInt(raw, 10, 64)
			if err != nil {
				http.Error(rw, "tail_bytes 必须为整数", 400)
				return
			}
		}
		if tail <= 0 {
			http.ServeFile(rw, r, path)
			return
		}
		if tail > 1<<20 {
			tail = 1 << 20
		}
		f, err := os.Open(path)
		if err != nil {
			http.NotFound(rw, r)
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(rw, r)
			return
		}
		start := max(int64(0), info.Size()-tail)
		if _, err = f.Seek(start, io.SeekStart); err != nil {
			http.Error(rw, "读取日志尾部失败", 500)
			return
		}
		data, err := io.ReadAll(io.LimitReader(f, info.Size()-start))
		if err != nil {
			http.Error(rw, "读取日志尾部失败", 500)
			return
		}
		if start > 0 {
			// 从完整 UTF-8 字符开始；仅处理被尾部窗口切开的前导续字节。
			n := 0
			for n < len(data) && n < 3 && data[n]&0xc0 == 0x80 {
				n++
			}
			data = data[n:]
		}
		rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
		rw.Header().Set("X-Log-Total-Bytes", strconv.FormatInt(info.Size(), 10))
		rw.Header().Set("X-Log-Truncated", strconv.FormatBool(start > 0))
		_, _ = rw.Write(data)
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
	w.connect(ctx, events, protocol.HeartbeatTimeout, time.Second)
	return nil
}

func (w *Worker) connect(ctx context.Context, events <-chan protocol.Envelope, readTimeout, initialDelay time.Duration) {
	delay := initialDelay
	for ctx.Err() == nil {
		dial, cancel := context.WithTimeout(ctx, protocol.HeartbeatTimeout)
		conn, _, err := websocket.Dial(dial, w.Config.ControlWSURL, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer " + w.Config.AuthToken}}})
		cancel()
		if err != nil {
			log.Printf("控制面连接失败，将重连: %v", err)
		} else {
			start := time.Now()
			w.runSession(ctx, conn, events, readTimeout)
			if time.Since(start) >= time.Minute {
				delay = initialDelay
			}
		}
		if !waitContext(ctx, time.Duration(rand.Int64N(int64(delay)+1))) {
			return
		}
		delay = min(30*time.Second, 2*delay)
	}
}

func (w *Worker) runSession(ctx context.Context, conn *websocket.Conn, events <-chan protocol.Envelope, readTimeout time.Duration) {
	defer conn.CloseNow()
	conn.SetReadLimit(8 << 20)
	for len(events) > 0 {
		<-events
	}
	session, cancel := context.WithCancel(ctx)
	defer cancel()
	// coder/websocket 的 Read 不返回控制帧。用主动 Ping 的真实 Pong 和业务帧共同续期读上下文。
	deadline := time.AfterFunc(readTimeout, cancel)
	defer deadline.Stop()
	b, _ := json.Marshal(protocol.Message("host.hello", "", w.Hello()))
	if conn.Write(session, websocket.MessageText, b) != nil {
		return
	}
	w.setConnected(true)
	defer w.setConnected(false)
	w.StartCapabilityProbe(session)
	var writers sync.WaitGroup
	writers.Go(func() {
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
	})
	writers.Go(func() {
		ticker := time.NewTicker(protocol.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-session.Done():
				return
			case <-ticker.C:
				ping, stop := context.WithTimeout(session, protocol.HeartbeatPingTimeout)
				err := conn.Ping(ping)
				stop()
				if err == nil && session.Err() == nil {
					deadline.Reset(readTimeout)
				}
			}
		}
	})
	defer func() { cancel(); writers.Wait() }()
	for {
		_, b, err := conn.Read(session)
		if err != nil {
			return
		}
		deadline.Reset(readTimeout)
		var m protocol.Envelope
		if json.Unmarshal(b, &m) != nil || m.Type == "command.result" {
			continue
		}
		go func() {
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
		}()
	}
}
func (w *Worker) HandleCommand(ctx context.Context, kind string, raw json.RawMessage) (any, error) {
	switch kind {
	case "task.request":
		var q struct {
			ID string `json:"dispatch_id"`
		}
		if json.Unmarshal(raw, &q) != nil || !defaults.ValidID(q.ID) {
			return nil, errors.New("无效的派单编号")
		}
		run, err := w.Store.Read(q.ID)
		if err != nil {
			return nil, errors.New("任务已不在最近记录中")
		}
		return run.Request, nil
	case "fs.code", "fs.code_path":
		var q protocol.BrowseCode
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		if (kind == "fs.code_path") != (q.Root != "") {
			return nil, errors.New("查询目标与路径不一致")
		}
		return w.BrowseCode(ctx, q)
	case "fs.project_list":
		var q protocol.ProjectFileListRequest
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return w.ProjectFileList(q)
	case "fs.project_stat":
		var q protocol.ProjectFileStatRequest
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return w.ProjectFileStat(q)
	case "fs.project_read":
		var q protocol.ProjectFileReadRequest
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return w.ProjectFileRead(q)
	case "fs.project_read_bytes":
		var q protocol.ProjectFileReadBytesRequest
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return w.ProjectFileReadBytes(q)
	case "fs.project_search":
		var q protocol.ProjectFileSearchRequest
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return w.ProjectFileSearch(ctx, q)
	case "fs.browse":
		var q protocol.BrowseRequest
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return w.Browse(q)
	case "project.meta_pull":
		var q protocol.ProjectMetaPull
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return w.ProjectMeta(q)
	case "task.diff":
		var q protocol.DiffRequest
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return w.Diff(ctx, q)
	case "git.status":
		var q struct {
			ProjectID string `json:"project_id"`
		}
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		_, dir, e := w.project(q.ProjectID)
		if e != nil {
			return nil, e
		}
		return GitStatus(dir)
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
			return w.Cancel(q.DispatchID)
		}
		w.dispatchMu.Lock()
		defer w.dispatchMu.Unlock()
		return nil, w.Store.Ack(q.DispatchID)
	case "task.extend":
		var q protocol.ExtendRequest
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return w.Extend(ctx, q)
	case "entry.probe":
		var q protocol.EntryProbeRequest
		if e := json.Unmarshal(raw, &q); e != nil {
			return nil, e
		}
		return w.ProbeEntry(ctx, q)
	case "capabilities.probe":
		harnesses := w.ProbeAllHarnesses(ctx)
		return map[string]any{"harnesses": harnesses}, nil
	case "entries.reload":
		entries, agents, e := w.ReloadEntries()
		if e != nil {
			return nil, e
		}
		return map[string]any{"ok": true, "entries": entries, "agents": agents}, nil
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
