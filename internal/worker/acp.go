package worker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

// ACP 取消与清理宽限时间；测试可临时缩短避免慢等待。
var (
	acpCancelGrace  = 30 * time.Second
	acpCleanupGrace = 3 * time.Second
)

const acpMaxFrameBytes = 4 << 20

var secretRedactRe = regexp.MustCompile(`(?i)(authorization\s*[:=]\s*(?:bearer\s+)?|api[_-]?key\s*[:=]\s*|token\s*[:=]\s*)([^\s"',}]+)`)

func redactSecrets(s string) string {
	return secretRedactRe.ReplaceAllString(s, `${1}<redacted>`)
}

// acpClient 负责单次任务生命周期内的逐行 UTF-8 JSON-RPC 2.0 通信。
type acpClient struct {
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	writeMu    sync.Mutex
	mu         sync.Mutex
	nextID     atomic.Int64
	pending    map[int64]chan acpResponse
	closed     bool
	readErr    error
	onNotify   func(method string, params json.RawMessage)
	onRequest  func(id json.RawMessage, method string, params json.RawMessage) (any, *acpRPCError)
	doneRead   chan struct{}
	doneStderr chan struct{}
	stderrTail bytes.Buffer
	stderrMu   sync.Mutex
	logOut     io.Writer
	termReq    atomic.Bool
}

type acpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type acpResponse struct {
	Result json.RawMessage
	Err    *acpRPCError
}

func startACPClient(cmd []string, dir string, env []string, logOut io.Writer) (*acpClient, error) {
	if len(cmd) == 0 {
		return nil, errors.New("ACP 命令为空")
	}
	c := exec.Command(cmd[0], cmd[1:]...)
	c.Dir = dir
	c.Env = env
	c.WaitDelay = 2 * time.Second
	prepareCommand(c)

	stdin, err := c.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := c.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderr, err := c.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := c.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	cl := &acpClient{
		cmd:        c,
		stdin:      stdin,
		pending:    map[int64]chan acpResponse{},
		doneRead:   make(chan struct{}),
		doneStderr: make(chan struct{}),
		logOut:     logOut,
	}
	// 先启动读循环和 stderr 排空，确保 initialize 发送前读端就绪。
	go cl.drainStderr(stderr)
	go cl.readLoop(stdout)
	return cl, nil
}

func (c *acpClient) drainStderr(r io.Reader) {
	defer close(c.doneStderr)
	br := bufio.NewReaderSize(r, 16<<10)
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			safe := redactSecrets(line)
			c.stderrMu.Lock()
			if c.stderrTail.Len() < 8<<10 {
				c.stderrTail.WriteString(safe)
			}
			c.stderrMu.Unlock()
			if c.logOut != nil {
				_, _ = io.WriteString(c.logOut, "[acp-stderr] "+safe)
				if !strings.HasSuffix(safe, "\n") {
					_, _ = io.WriteString(c.logOut, "\n")
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *acpClient) stderrSummary() string {
	c.stderrMu.Lock()
	defer c.stderrMu.Unlock()
	return strings.TrimSpace(c.stderrTail.String())
}

func (c *acpClient) failAll(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.readErr = err
	pending := c.pending
	c.pending = map[int64]chan acpResponse{}
	c.mu.Unlock()
	for _, ch := range pending {
		select {
		case ch <- acpResponse{Err: &acpRPCError{Code: -32000, Message: err.Error()}}:
		default:
		}
	}
}

func (c *acpClient) readLoop(r io.Reader) {
	defer close(c.doneRead)
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := readBoundedLine(br, acpMaxFrameBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				c.failAll(errors.New("ACP stdout EOF"))
			} else {
				c.failAll(fmt.Errorf("ACP 读取失败: %w", err))
			}
			return
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		var env struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
			Result  json.RawMessage `json:"result"`
			Error   *acpRPCError    `json:"error"`
		}
		if jerr := json.Unmarshal(trimmed, &env); jerr != nil {
			c.failAll(fmt.Errorf("ACP 收到非法 JSON 帧: %w", jerr))
			return
		}
		hasID := len(bytes.TrimSpace(env.ID)) > 0 && !bytes.Equal(bytes.TrimSpace(env.ID), []byte("null"))
		if env.Method != "" && hasID {
			// 服务端反向请求：按只读/最小能力策略拒绝或转交 handler。
			var res any
			rpcErr := &acpRPCError{Code: -32601, Message: "client capability not supported: " + env.Method}
			c.mu.Lock()
			handler := c.onRequest
			c.mu.Unlock()
			if handler != nil {
				res, rpcErr = handler(env.ID, env.Method, env.Params)
			}
			_ = c.writeResponse(env.ID, res, rpcErr)
			continue
		}
		if env.Method != "" {
			c.mu.Lock()
			notify := c.onNotify
			c.mu.Unlock()
			if notify != nil {
				notify(env.Method, env.Params)
			}
			continue
		}
		if hasID {
			var id int64
			if json.Unmarshal(env.ID, &id) != nil {
				continue
			}
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- acpResponse{Result: env.Result, Err: env.Error}
			}
		}
	}
}

func readBoundedLine(r *bufio.Reader, max int) ([]byte, error) {
	var buf bytes.Buffer
	for {
		chunk, err := r.ReadSlice('\n')
		if buf.Len()+len(chunk) > max {
			return nil, errors.New("ACP JSON 帧超过大小上限")
		}
		buf.Write(chunk)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) && buf.Len() > 0 {
				return buf.Bytes(), nil
			}
			return nil, err
		}
		return buf.Bytes(), nil
	}
}

func (c *acpClient) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.stdin.Write(b)
	return err
}

func (c *acpClient) writeResponse(id json.RawMessage, result any, rpcErr *acpRPCError) error {
	msg := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		msg["error"] = rpcErr
	} else {
		msg["result"] = result
	}
	return c.writeJSON(msg)
}

func (c *acpClient) notify(method string, params any) error {
	return c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func (c *acpClient) callAsync(method string, params any) (int64, <-chan acpResponse, error) {
	id := c.nextID.Add(1)
	ch := make(chan acpResponse, 1)
	c.mu.Lock()
	if c.closed {
		err := c.readErr
		c.mu.Unlock()
		if err == nil {
			err = errors.New("ACP 连接已关闭")
		}
		return 0, nil, err
	}
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return 0, nil, err
	}
	return id, ch, nil
}

func (c *acpClient) call(ctx context.Context, method string, params any, out any) error {
	id, ch, err := c.callAsync(method, params)
	if err != nil {
		return err
	}
	select {
	case resp := <-ch:
		if resp.Err != nil {
			return fmt.Errorf("ACP %s 失败 (%d): %s", method, resp.Err.Code, resp.Err.Message)
		}
		if out != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

func (c *acpClient) closeProcess(waitCh <-chan error, grace time.Duration) (string, bool) {
	_ = c.stdin.Close()
	if grace <= 0 {
		grace = acpCleanupGrace
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-waitCh:
		<-c.doneRead
		<-c.doneStderr
		return "", false
	case <-timer.C:
		c.termReq.Store(true)
		err := stopCommand(c.cmd, min(grace, 2*time.Second))
		select {
		case <-waitCh:
		case <-time.After(2 * time.Second):
			_ = forceKillCommand(c.cmd)
		}
		if err != nil && !errors.Is(err, os.ErrProcessDone) {
			return "ACP 进程未在 EOF 后退出，已尝试清理进程树: " + err.Error(), true
		}
		return "ACP 进程未在 EOF 后退出，已终止本派单进程树", true
	}
}

type acpInitializeResult struct {
	ProtocolVersion int `json:"protocolVersion"`
	AgentInfo       struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"agentInfo"`
	AgentCapabilities map[string]any `json:"agentCapabilities"`
}

func acpBoolCap(caps map[string]any, keys ...string) bool {
	if len(caps) == 0 {
		return false
	}
	cur := any(caps)
	for _, k := range keys {
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		v, exists := m[k]
		if !exists {
			return false
		}
		cur = v
	}
	switch x := cur.(type) {
	case bool:
		return x
	case map[string]any:
		return true
	}
	return false
}

func extractACPCapabilities(raw map[string]any) map[string]bool {
	caps := map[string]bool{
		"loadSession": acpBoolCap(raw, "loadSession"),
		"resume":      acpBoolCap(raw, "sessionCapabilities", "resume") || acpBoolCap(raw, "resume"),
		"close":       acpBoolCap(raw, "sessionCapabilities", "close") || acpBoolCap(raw, "close"),
		"mcp_http":    acpBoolCap(raw, "mcpCapabilities", "http"),
		"mcp_sse":     acpBoolCap(raw, "mcpCapabilities", "sse"),
	}
	return caps
}

func parseACPConfigOptions(raw json.RawMessage) []protocol.ACPConfigOption {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var items []struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Category     string `json:"category"`
		CurrentValue any    `json:"currentValue"`
		Options      []struct {
			Group       string `json:"group"`
			Value       any    `json:"value"`
			Name        string `json:"name"`
			Description string `json:"description"`
			// 支持分组选项（options[].options）
			Options []struct {
				Value       any    `json:"value"`
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"options"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	out := make([]protocol.ACPConfigOption, 0, len(items))
	for _, item := range items {
		opt := protocol.ACPConfigOption{
			ID:           item.ID,
			Name:         item.Name,
			Category:     item.Category,
			CurrentValue: fmt.Sprint(item.CurrentValue),
		}
		if item.CurrentValue == nil {
			opt.CurrentValue = ""
		}
		for _, v := range item.Options {
			if len(v.Options) > 0 {
				for _, sub := range v.Options {
					opt.Options = append(opt.Options, protocol.ACPConfigOptionValue{
						Value:       fmt.Sprint(sub.Value),
						Name:        sub.Name,
						Description: sub.Description,
						Group:       v.Group,
						GroupName:   v.Name,
					})
				}
				continue
			}
			opt.Options = append(opt.Options, protocol.ACPConfigOptionValue{
				Value:       fmt.Sprint(v.Value),
				Name:        v.Name,
				Description: v.Description,
			})
		}
		out = append(out, opt)
	}
	return out
}

func findOptionByCategory(opts []protocol.ACPConfigOption, category string) (protocol.ACPConfigOption, bool) {
	for _, opt := range opts {
		if opt.Category == category {
			return opt, true
		}
	}
	return protocol.ACPConfigOption{}, false
}

func optionSupportsValue(opt protocol.ACPConfigOption, value string) bool {
	for _, v := range opt.Options {
		if v.Value == value {
			return true
		}
	}
	return false
}

func optionValueList(opt protocol.ACPConfigOption) []string {
	out := make([]string, 0, len(opt.Options))
	for _, v := range opt.Options {
		out = append(out, v.Value)
	}
	return out
}

func mergeConfigOptions(dst []protocol.ACPConfigOption, updates []protocol.ACPConfigOption) []protocol.ACPConfigOption {
	if len(updates) == 0 {
		return dst
	}
	out := append([]protocol.ACPConfigOption(nil), dst...)
	for _, u := range updates {
		found := false
		for i := range out {
			if out[i].ID == u.ID {
				out[i] = u
				found = true
				break
			}
		}
		if !found {
			out = append(out, u)
		}
	}
	return out
}

type acpToolCallMeta struct {
	Kind     string
	Title    string
	ToolName string
	RawInput map[string]any
}

type acpSessionState struct {
	mu           sync.Mutex
	sessionID    string
	readOnly     bool
	projectDir   string
	options      []protocol.ACPConfigOption
	replaying    bool
	turnText     strings.Builder
	tools        map[string]string
	toolCalls    map[string]acpToolCallMeta
	rejectCount  int
	lastActivity string
	lastProgress time.Time
	dirty        bool
	permDenied   string
	permCancel   bool
	permissionCh chan struct{}
}

const acpMaxRejectBeforeAbort = 3

var acpShellMetaChars = []string{"|", ">", "<", ";", "&&", "||", "`", "$(", "\n", "\r"}

var acpSafeReadOnlyTools = map[string]bool{
	"read": true, "glob": true, "grep": true, "ls": true, "list": true,
	"search": true, "view": true, "read_file": true, "list_dir": true,
	"find_file": true, "list_directory": true, "search_for_pattern": true,
	"get_file_info": true, "read_multiple_files": true,
}

func isSafeReadOnlyTool(kind, toolName string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "read", "search", "fetch":
		return true
	}
	name := strings.ToLower(strings.TrimSpace(toolName))
	return name != "" && acpSafeReadOnlyTools[name]
}

func extractShellCommand(rawInput map[string]any) string {
	if len(rawInput) == 0 {
		return ""
	}
	for _, key := range []string{"command", "cmd"} {
		if v, ok := rawInput[key].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isSafeReadOnlyShellCommand(rawInput map[string]any) bool {
	cmd := extractShellCommand(rawInput)
	if cmd == "" {
		return false
	}
	for _, ch := range acpShellMetaChars {
		if strings.Contains(cmd, ch) {
			return false
		}
	}
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return false
	}
	base := strings.ToLower(filepath.Base(fields[0]))
	switch base {
	case "ls", "pwd", "cat", "head", "tail", "wc", "stat", "file", "rg", "grep", "tree":
		return true
	case "find":
		for _, arg := range fields[1:] {
			low := strings.ToLower(arg)
			if low == "-exec" || low == "-execdir" || low == "-ok" || low == "-okdir" || low == "-delete" || low == "-fprintf" || low == "-fprint" {
				return false
			}
		}
		return true
	case "git":
		if len(fields) < 2 {
			return false
		}
		sub := strings.ToLower(fields[1])
		switch sub {
		case "status", "diff", "log", "show", "rev-parse", "ls-files":
			return true
		case "branch":
			for _, arg := range fields[2:] {
				if arg == "-d" || arg == "-D" || arg == "-m" || arg == "-M" || arg == "-f" || arg == "--delete" || arg == "--force" || arg == "--move" || arg == "--copy" {
					return false
				}
			}
			return true
		}
		return false
	default:
		return false
	}
}

func isDangerousWriteCommand(rawInput map[string]any) bool {
	cmd := strings.ToLower(extractShellCommand(rawInput))
	if cmd == "" {
		return false
	}
	for _, pat := range []string{
		"sudo ", "rm -rf /", "rm -fr /", "git push", "git commit",
		"shutdown", "reboot", "mkfs", "dd if=", "chmod -r 777 /",
	} {
		if strings.Contains(cmd, pat) {
			return true
		}
	}
	fields := strings.Fields(cmd)
	if len(fields) > 0 && filepath.Base(fields[0]) == "sudo" {
		return true
	}
	return false
}

func pickACPOptionID(opts []struct {
	OptionID string `json:"optionId"`
	Kind     string `json:"kind"`
}, preferredKinds ...string) string {
	for _, want := range preferredKinds {
		for _, opt := range opts {
			if opt.Kind == want && strings.TrimSpace(opt.OptionID) != "" {
				return opt.OptionID
			}
		}
	}
	return ""
}

func describePermissionRequest(kind, toolName, title string, rawInput map[string]any, fallbackDesc string) string {
	label := first(toolName, first(title, kind))
	cmd := extractShellCommand(rawInput)
	var desc string
	switch {
	case label != "" && cmd != "":
		if len(cmd) > 120 {
			cmd = cmd[:120] + "…"
		}
		desc = label + ": " + cmd
	case label != "":
		desc = label
	case cmd != "":
		if len(cmd) > 120 {
			cmd = cmd[:120] + "…"
		}
		desc = cmd
	default:
		desc = "工具调用"
	}
	if fallbackDesc != "" && !strings.Contains(desc, fallbackDesc) {
		desc = strings.TrimSpace(desc + " (" + fallbackDesc + ")")
	}
	return first(redactSecrets(desc), "工具调用")
}

// resolveACPMode 根据工具声明的 mode 选项动态协商最合适的模式，避免硬编码单字符串失败。
func resolveACPMode(agentName, runtime string, readOnly bool, explicitMode string, opt protocol.ACPConfigOption) string {
	if runtime == "dsh" {
		return ""
	}
	if explicitMode != "" && optionSupportsValue(opt, explicitMode) {
		return explicitMode
	}
	var candidates []string
	if readOnly {
		candidates = []string{"plan", "read-only", "readonly", "dontAsk"}
	} else {
		switch {
		case runtime == "agy":
			candidates = []string{"accept-edits", "auto", "default"}
		case strings.EqualFold(agentName, "z-cli") || strings.EqualFold(agentName, "zcode-cli"):
			candidates = []string{"build", "edit", "guarded"}
		case strings.EqualFold(agentName, "codebuddy"):
			candidates = []string{"acceptEdits", "auto", "dontAsk"}
		default:
			candidates = []string{"auto", "accept-edits", "acceptEdits", "build", "edit", "default"}
		}
	}
	for _, c := range candidates {
		if optionSupportsValue(opt, c) {
			return c
		}
	}
	return ""
}

func (s *acpSessionState) permission(params json.RawMessage) map[string]any {
	var req struct {
		SessionID   string `json:"sessionId"`
		Title       string `json:"title"`
		Description string `json:"description"`
		ToolCall    struct {
			ToolCallID string         `json:"toolCallId"`
			Title      string         `json:"title"`
			Kind       string         `json:"kind"`
			RawInput   map[string]any `json:"rawInput"`
			Meta       map[string]any `json:"_meta"`
		} `json:"toolCall"`
		Options []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	decodeErr := json.Unmarshal(params, &req)
	s.mu.Lock()
	defer s.mu.Unlock()
	cancelled := map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}
	if s.permCancel || s.permDenied != "" || s.replaying || s.sessionID == "" {
		return cancelled
	}
	s.lastProgress = time.Now().UTC()
	s.dirty = true

	// 合并来自 session/update(tool_call) 的元数据，解决 CodeBuddy 等工具在授权请求中省略 kind/title 的问题。
	cached := s.toolCalls[req.ToolCall.ToolCallID]
	kind := first(strings.TrimSpace(req.ToolCall.Kind), cached.Kind)
	title := first(strings.TrimSpace(req.ToolCall.Title), first(strings.TrimSpace(req.Title), cached.Title))
	toolName := cached.ToolName
	if req.ToolCall.Meta != nil {
		if tn, ok := req.ToolCall.Meta["codebuddy.ai/toolName"].(string); ok && strings.TrimSpace(tn) != "" {
			toolName = strings.TrimSpace(tn)
		}
	}
	rawInput := req.ToolCall.RawInput
	if len(rawInput) == 0 {
		rawInput = cached.RawInput
	}
	desc := describePermissionRequest(kind, toolName, title, rawInput, req.Description)

	allow := false
	if decodeErr == nil && req.SessionID == s.sessionID {
		if s.readOnly {
			if isSafeReadOnlyTool(kind, toolName) || isSafeReadOnlyShellCommand(rawInput) {
				allow = true
			}
		} else {
			if !isDangerousWriteCommand(rawInput) {
				switch strings.ToLower(strings.TrimSpace(kind)) {
				case "read", "search", "fetch", "edit", "write", "think", "execute", "":
					allow = true
				}
			}
		}
	}
	if allow {
		// 只回 allow_once：allow_always 是会话级持久授权，工具后续同类调用不再询问，
		// 会绕过逐次白名单与高危命令核对（实测 CodeBuddy 提供放行选项时必带 allow_once）。
		if optID := pickACPOptionID(req.Options, "allow_once"); optID != "" {
			s.lastActivity = "permission_allowed:" + desc
			return map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": optID}}
		}
	}

	// 非交互场景优先回 reject_once 让模型自行改用合规方式（如改调 Read/Glob），仅累计超过上限或无 reject_once 时中止。
	if optID := pickACPOptionID(req.Options, "reject_once"); optID != "" && s.rejectCount < acpMaxRejectBeforeAbort {
		s.rejectCount++
		s.lastActivity = "permission_rejected:" + desc
		return map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": optID}}
	}

	s.permDenied = desc
	s.lastActivity = "permission_request:" + desc
	select {
	case s.permissionCh <- struct{}{}:
	default:
	}
	return cancelled
}

func (s *acpSessionState) setOptions(opts []protocol.ACPConfigOption) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.options = opts
}

func (s *acpSessionState) updateOptions(updates []protocol.ACPConfigOption) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.options = mergeConfigOptions(s.options, updates)
}

func (s *acpSessionState) getOptions() []protocol.ACPConfigOption {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]protocol.ACPConfigOption, len(s.options))
	copy(out, s.options)
	return out
}

func (s *acpSessionState) recordProgress(activity string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastActivity = activity
	s.lastProgress = time.Now().UTC()
	s.dirty = true
}

func (s *acpSessionState) toolSummary() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tools) == 0 {
		return nil
	}
	out := map[string]int{}
	for _, kind := range s.tools {
		if kind == "" {
			kind = "other"
		}
		out[kind]++
	}
	return out
}

func (s *acpSessionState) handleUpdate(params json.RawMessage) {
	var payload struct {
		Update struct {
			SessionUpdate string          `json:"sessionUpdate"`
			ConfigOptions json.RawMessage `json:"configOptions"`
			Content       struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			ToolCallID string         `json:"toolCallId"`
			Kind       string         `json:"kind"`
			Title      string         `json:"title"`
			Status     string         `json:"status"`
			RawInput   map[string]any `json:"rawInput"`
			Meta       map[string]any `json:"_meta"`
		} `json:"update"`
		ConfigOptions json.RawMessage `json:"configOptions"`
	}
	if json.Unmarshal(params, &payload) != nil {
		return
	}
	if raw := payload.Update.ConfigOptions; len(bytes.TrimSpace(raw)) > 0 {
		s.updateOptions(parseACPConfigOptions(raw))
		return
	}
	if raw := payload.ConfigOptions; len(bytes.TrimSpace(raw)) > 0 {
		s.updateOptions(parseACPConfigOptions(raw))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch payload.Update.SessionUpdate {
	case "config_option_update":
		return
	case "agent_thought_chunk":
		// 严禁落盘思维链内容。
		return
	case "agent_message_chunk":
		if s.replaying {
			return
		}
		if payload.Update.Content.Type == "text" || payload.Update.Content.Type == "" {
			s.turnText.WriteString(payload.Update.Content.Text)
			if strings.TrimSpace(payload.Update.Content.Text) != "" {
				s.lastActivity = "agent_message"
				s.lastProgress = time.Now().UTC()
				s.dirty = true
			}
		}
	case "tool_call", "tool_call_update":
		if s.replaying {
			return
		}
		if s.tools == nil {
			s.tools = map[string]string{}
		}
		if s.toolCalls == nil {
			s.toolCalls = map[string]acpToolCallMeta{}
		}
		id := payload.Update.ToolCallID
		kind := strings.TrimSpace(payload.Update.Kind)
		prev := s.tools[id]
		// 初始 other 不能覆盖已确定的 read/edit 等类别。
		if id != "" {
			if prev == "" || (kind != "" && kind != "other") {
				if kind == "" {
					kind = prev
				}
				if kind == "" {
					kind = "other"
				}
				s.tools[id] = kind
			}
			meta := s.toolCalls[id]
			if kind != "" && (meta.Kind == "" || kind != "other") {
				meta.Kind = kind
			}
			if t := strings.TrimSpace(payload.Update.Title); t != "" {
				meta.Title = t
			}
			if len(payload.Update.RawInput) > 0 {
				meta.RawInput = payload.Update.RawInput
			}
			if payload.Update.Meta != nil {
				if tn, ok := payload.Update.Meta["codebuddy.ai/toolName"].(string); ok && strings.TrimSpace(tn) != "" {
					meta.ToolName = strings.TrimSpace(tn)
				}
			}
			s.toolCalls[id] = meta
		}
		s.lastActivity = "tool:" + first(s.tools[id], "other")
		s.lastProgress = time.Now().UTC()
		s.dirty = true
	}
}

func (s *acpSessionState) waitForOption(ctx context.Context, cl *acpClient, optID, want string) error {
	// 通过发送 set_config_option 并核对返回与延迟更新通知来确认绑定。
	var resp struct {
		ConfigOptions json.RawMessage `json:"configOptions"`
	}
	if err := cl.call(ctx, "session/set_config_option", map[string]any{
		"sessionId": s.sessionID,
		"configId":  optID,
		"value":     want,
	}, &resp); err != nil {
		return err
	}
	if len(bytes.TrimSpace(resp.ConfigOptions)) > 0 {
		s.setOptions(parseACPConfigOptions(resp.ConfigOptions))
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		for _, opt := range s.getOptions() {
			if opt.ID == optID && opt.CurrentValue == want {
				return nil
			}
		}
		if time.Now().After(deadline) {
			break
		}
		if !waitContext(ctx, 25*time.Millisecond) {
			return ctx.Err()
		}
	}
	return fmt.Errorf("配置选项 %s 未确认生效为 %q", optID, want)
}

// resolveACPModelChoice 兼容直接值、dsh ["provider","model"] 与 agy 旧后缀模型名。
func resolveACPModelChoice(opt protocol.ACPConfigOption, provider, wantModel, wantReasoning string) (resolvedModel, resolvedReasoning string, ok bool) {
	if optionSupportsValue(opt, wantModel) {
		return wantModel, wantReasoning, true
	}
	if provider != "" {
		b, err := json.Marshal([]string{provider, wantModel})
		if err == nil && optionSupportsValue(opt, string(b)) {
			return string(b), wantReasoning, true
		}
	}
	for _, candidate := range opt.Options {
		if strings.HasPrefix(candidate.Value, "[") {
			var pair []string
			if json.Unmarshal([]byte(candidate.Value), &pair) == nil && len(pair) == 2 && pair[0] != "" && pair[1] != "" {
				if pair[1] == wantModel || pair[0]+"/"+pair[1] == wantModel {
					if provider == "" || strings.EqualFold(pair[0], provider) {
						return candidate.Value, wantReasoning, true
					}
				}
			}
		}
	}
	for _, suffix := range []string{"-xhigh", "-high", "-medium", "-low"} {
		if strings.HasSuffix(wantModel, suffix) {
			base := strings.TrimSuffix(wantModel, suffix)
			if optionSupportsValue(opt, base) {
				nextReasoning := wantReasoning
				if nextReasoning == "" {
					nextReasoning = strings.TrimPrefix(suffix, "-")
				}
				return base, nextReasoning, true
			}
		}
	}
	return "", wantReasoning, false
}

func parseACPModelOption(m protocol.ACPConfigOptionValue, currentValue string, reasoning []string) protocol.ACPModelOption {
	item := protocol.ACPModelOption{
		ID:        m.Value,
		Name:      m.Name,
		Provider:  m.Group,
		IsDefault: m.Value == currentValue,
		Reasoning: reasoning,
	}
	if strings.HasPrefix(m.Value, "[") {
		var pair []string
		if json.Unmarshal([]byte(m.Value), &pair) == nil && len(pair) == 2 && pair[0] != "" && pair[1] != "" {
			item.Provider = pair[0]
			item.ID = pair[1]
		}
	}
	return item
}

func acpStageFailure(ctx context.Context, stage string, err error) (summary, category, terminationReason string) {
	if err == nil {
		return "", "", ""
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return stage + "超过任务时限", "runtime_crash", "timeout"
	}
	return err.Error(), classifyFailure(err.Error()), ""
}

func executeACPRun(home, id string, s Store, r *Run, finish func(event, summary, category string, code *int) error) error {
	if err := os.MkdirAll(s.LogDir(id), 0700); err != nil {
		return err
	}
	if err := AtomicWrite(filepath.Join(s.LogDir(id), "prompt.txt"), []byte(first(r.Prompt, r.Request.Payload.Prompt)), 0600); err != nil {
		return err
	}
	logFile, err := openOutputLog(s.LogDir(id), outputLogLimit)
	if err != nil {
		return err
	}
	defer logFile.Close()

	if _, err := os.Stat(filepath.Join(home, "runs", id+".cancel")); err == nil {
		return finish("cancelled", "任务在启动前被取消", "", nil)
	}
	args := append([]string(nil), r.Template.Cmd...)
	if len(args) == 0 {
		return finish("failed", "ACP 空启动模板", "tool_error", nil)
	}
	now := time.Now().UTC()
	duration := time.Duration(r.Request.TimeoutSec) * time.Second
	if duration <= 0 {
		duration = time.Hour
	}
	r.StartedAt = now
	r.DeadlineAt = now.Add(duration)
	r.DeadlineRevision = 1
	r.LastProgressAt = now
	if r.TimeoutSource == "" {
		r.TimeoutSource = first(r.Request.TimeoutSource, "default")
	}

	env := append(append(os.Environ(), r.RuntimeEnv...), "DIST_DISPATCH_ID="+id, "DIST_RESULT_FILE="+filepath.Join(s.LogDir(id), "result.json"), "DIST_AGENT_HOME="+home)
	cl, err := startACPClient(args, r.ProjectDir, env, logFile)
	if err != nil {
		return finish("failed", err.Error(), "tool_error", nil)
	}
	waitCh := make(chan error, 1)
	go func() {
		werr := cl.cmd.Wait()
		cl.failAll(errors.New("ACP 进程已退出"))
		waitCh <- werr
	}()
	r.ProcessPID = cl.cmd.Process.Pid
	r.Stage = "running"
	r.Event.Event = "started"
	if err := s.Save(r); err != nil {
		_ = stopCommand(cl.cmd, 2*time.Second)
		return err
	}

	cleanupAndFinish := func(allowClose bool, sessID string, caps map[string]bool, event, summary, category string, code *int, confirmed bool) error {
		if confirmed && allowClose && caps["close"] && sessID != "" {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = cl.call(closeCtx, "session/close", map[string]any{"sessionId": sessID}, nil)
			cancel()
		}
		warn, termReq := cl.closeProcess(waitCh, acpCleanupGrace)
		if warn != "" {
			r.Event.CleanupWarning = warn
		}
		if termReq {
			r.Event.TerminateRequested = true
		}
		return finish(event, summary, category, code)
	}

	state := &acpSessionState{
		permissionCh: make(chan struct{}, 1),
		permCancel:   true,
		readOnly:     r.Request.VCSAndScope.ReadOnly,
		projectDir:   r.ProjectDir,
	}
	cl.mu.Lock()
	cl.onNotify = func(method string, params json.RawMessage) {
		if method == "session/update" {
			state.handleUpdate(params)
		}
	}
	cl.onRequest = func(_ json.RawMessage, method string, params json.RawMessage) (any, *acpRPCError) {
		if method == "session/request_permission" {
			return state.permission(params), nil
		}
		return nil, &acpRPCError{Code: -32601, Message: "client capability disabled: " + method}
	}

	cl.mu.Unlock()

	initCtx, cancelInit := context.WithDeadline(context.Background(), r.DeadlineAt)
	var initRes acpInitializeResult
	initErr := cl.call(initCtx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
		"clientInfo":         map[string]any{"name": "dist-agent", "version": "dev"},
	}, &initRes)
	initFailure, initCategory, initReason := acpStageFailure(initCtx, "ACP 初始化", initErr)
	cancelInit()
	if initErr != nil {
		code := 1
		detail := initFailure
		if se := cl.stderrSummary(); se != "" {
			detail += "; stderr: " + se
		}
		r.Event.TerminationReason = initReason
		return cleanupAndFinish(false, "", nil, "failed", detail, initCategory, &code, true)
	}
	caps := extractACPCapabilities(initRes.AgentCapabilities)
	meta := &protocol.ACPRunMeta{
		ProtocolVersion: initRes.ProtocolVersion,
		AgentName:       initRes.AgentInfo.Name,
		AgentVersion:    initRes.AgentInfo.Version,
		Capabilities:    caps,
	}
	if r.Request.Execution != nil {
		meta.IsolationSource = r.Request.Execution.IsolationSource
	}
	r.Event.ACPMeta = meta
	if initRes.ProtocolVersion != 1 {
		code := 1
		return cleanupAndFinish(false, "", caps, "failed", fmt.Sprintf("不支持的 ACP 协议版本 %d", initRes.ProtocolVersion), "tool_error", &code, true)
	}

	sessCtx, cancelSess := context.WithDeadline(context.Background(), r.DeadlineAt)
	var sessResp struct {
		SessionID     string          `json:"sessionId"`
		ConfigOptions json.RawMessage `json:"configOptions"`
	}
	var sessErr error
	mcpServers, mcpWarnings := buildACPMCPServers(r.RuntimeMCPServers, caps)
	if len(mcpWarnings) > 0 {
		r.Event.CleanupWarning = strings.Join(mcpWarnings, "; ")
	}
	switch r.Request.SessionMode {
	case "resume":
		if r.Request.SessionID == "" {
			sessErr = errors.New("resume 缺少 session_id")
		} else if caps["resume"] {
			state.mu.Lock()
			state.replaying = true
			state.mu.Unlock()
			sessErr = cl.call(sessCtx, "session/resume", map[string]any{
				"sessionId":  r.Request.SessionID,
				"cwd":        r.ProjectDir,
				"mcpServers": mcpServers,
			}, &sessResp)
			sessResp.SessionID = first(sessResp.SessionID, r.Request.SessionID)
		} else if caps["loadSession"] {
			state.mu.Lock()
			state.replaying = true
			state.mu.Unlock()
			sessErr = cl.call(sessCtx, "session/load", map[string]any{
				"sessionId":  r.Request.SessionID,
				"cwd":        r.ProjectDir,
				"mcpServers": mcpServers,
			}, &sessResp)
			sessResp.SessionID = first(sessResp.SessionID, r.Request.SessionID)
		} else {
			sessErr = errors.New("ACP 入口未声明支持 loadSession/resume")
		}
	default:
		sessErr = cl.call(sessCtx, "session/new", map[string]any{
			"cwd":        r.ProjectDir,
			"mcpServers": mcpServers,
		}, &sessResp)
	}
	cancelSess()
	state.mu.Lock()
	state.replaying = false
	state.sessionID = sessResp.SessionID
	state.mu.Unlock()
	if sessErr != nil || sessResp.SessionID == "" {
		code := 1
		msg := "ACP 建立会话失败"
		category := "tool_error"
		if sessErr != nil {
			msg, category, r.Event.TerminationReason = acpStageFailure(sessCtx, "ACP 建立会话", sessErr)
		}
		return cleanupAndFinish(false, "", caps, "failed", msg, category, &code, true)
	}
	r.Event.SessionID = sessResp.SessionID
	state.setOptions(parseACPConfigOptions(sessResp.ConfigOptions))
	_ = s.Save(r)

	// 严格按顺序绑定：先模型 -> 重读有效档位 -> 再档位 -> 再模式。
	cfgCtx, cancelCfg := context.WithDeadline(context.Background(), r.DeadlineAt)
	wantModel := ""
	wantReasoning := ""
	runtimeKind := agentRuntimeKind(r.Request.AgentName, r.Template)
	wantMode := defaults.ACPMode(r.Request.AgentName, runtimeKind, r.Request.VCSAndScope.ReadOnly)
	wantProvider := ""
	if r.Request.Execution != nil {
		wantModel = r.Request.Execution.ModelID
		wantProvider = r.Request.Execution.Provider
		wantReasoning = r.Request.Execution.Reasoning
		if runtimeKind != "dsh" && !r.Request.VCSAndScope.ReadOnly && r.Request.Execution.Mode != "" {
			wantMode = r.Request.Execution.Mode
		}
	}
	applyOpts := func() error {
		if wantModel != "" {
			opt, ok := findOptionByCategory(state.getOptions(), "model")
			if !ok {
				return errors.New("ACP 会话未返回 category=model 配置选项")
			}
			resolvedModel, resolvedReasoning, matched := resolveACPModelChoice(opt, wantProvider, wantModel, wantReasoning)
			if !matched {
				return fmt.Errorf("ACP 不支持模型 %q，实际支持值：%s", wantModel, strings.Join(optionValueList(opt), ", "))
			}
			if err := state.waitForOption(cfgCtx, cl, opt.ID, resolvedModel); err != nil {
				return err
			}
			meta.ModelID = resolvedModel
			wantReasoning = resolvedReasoning
		}
		if wantReasoning != "" {
			opt, ok := findOptionByCategory(state.getOptions(), "thought_level")
			if !ok {
				opt, ok = findOptionByCategory(state.getOptions(), "reasoning")
			}
			if !ok {
				return errors.New("ACP 会话未返回 category=thought_level 配置选项")
			}
			if !optionSupportsValue(opt, wantReasoning) {
				return fmt.Errorf("ACP 不支持推理档位 %q，实际支持值：%s", wantReasoning, strings.Join(optionValueList(opt), ", "))
			}
			if err := state.waitForOption(cfgCtx, cl, opt.ID, wantReasoning); err != nil {
				return err
			}
			meta.ReasoningID = opt.ID
			meta.Reasoning = wantReasoning
		}
		if runtimeKind != "dsh" {
			if opt, ok := findOptionByCategory(state.getOptions(), "mode"); ok {
				explicitMode := ""
				if r.Request.Execution != nil && !r.Request.VCSAndScope.ReadOnly {
					explicitMode = r.Request.Execution.Mode
				}
				resolvedMode := resolveACPMode(r.Request.AgentName, runtimeKind, r.Request.VCSAndScope.ReadOnly, explicitMode, opt)
				if resolvedMode != "" {
					if err := state.waitForOption(cfgCtx, cl, opt.ID, resolvedMode); err != nil {
						return err
					}
					meta.Mode = resolvedMode
				}
			} else if wantMode != "" {
				return fmt.Errorf("ACP 会话未返回 category=mode 配置选项，无法确认模式 %q", wantMode)
			}
		}
		return nil
	}
	cfgErr := applyOpts()
	cfgFailure, cfgCategory, cfgReason := acpStageFailure(cfgCtx, "ACP 配置模型、推理强度或模式", cfgErr)
	cancelCfg()
	if cfgErr != nil {
		code := 1
		r.Event.TerminationReason = cfgReason
		return cleanupAndFinish(true, state.sessionID, caps, "failed", cfgFailure, cfgCategory, &code, true)
	}

	if _, err := os.Stat(filepath.Join(home, "runs", id+".cancel")); err == nil {
		return cleanupAndFinish(true, state.sessionID, caps, "cancelled", "任务在发送 prompt 前被取消", "", nil, true)
	}

	state.mu.Lock()
	state.permCancel = false
	state.mu.Unlock()
	promptText := first(r.Prompt, r.Request.Payload.Prompt)
	_, promptCh, err := cl.callAsync("session/prompt", map[string]any{
		"sessionId": state.sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": promptText}},
	})
	if err != nil {
		code := 1
		return cleanupAndFinish(true, state.sessionID, caps, "failed", err.Error(), "tool_error", &code, true)
	}

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(max(time.Millisecond, time.Until(r.DeadlineAt)))
	defer timer.Stop()

	cancelled, timedOut, cancelSent := false, false, false
	var graceCh <-chan time.Time
	var graceTimer *time.Timer
	var lastSavedProgress time.Time
	sendCancelOnce := func() {
		if cancelSent {
			return
		}
		cancelSent = true
		state.mu.Lock()
		state.permCancel = true
		state.mu.Unlock()
		_ = cl.notify("session/cancel", map[string]any{"sessionId": state.sessionID})
		graceTimer = time.NewTimer(acpCancelGrace)
		graceCh = graceTimer.C
	}
	defer func() {
		if graceTimer != nil {
			graceTimer.Stop()
		}
	}()

	var promptResp acpResponse
	confirmed := false
loop:
	for {
		select {
		case promptResp = <-promptCh:
			confirmed = true
			break loop
		case <-timer.C:
			if !cancelSent {
				timedOut = true
				sendCancelOnce()
			}
		case <-state.permissionCh:
			// ACP 请求无法交互批准时，立即取消当前 prompt，避免在服务端拒绝操作后长时间空等。
			if !cancelSent {
				sendCancelOnce()
			}
		case <-graceCh:
			// 宽限期满仍未收到原 prompt 回执：保留 unknown 与 termination_pending。
			if timedOut {
				r.Event.TerminationReason = "timeout"
			}
			r.Event.Facts.TerminationPending = true
			r.Event.LastActivity = "cancel_timeout_pending"
			r.Event.ACPMeta = meta
			r.Event.ToolSummary = state.toolSummary()
			return cleanupAndFinish(false, state.sessionID, caps, "unknown", "已发送 session/cancel，但未在宽限期内收到终态回执；保留未知状态待核对", "", nil, false)
		case <-ticker.C:
			if processExtendRequests(home, id, s, r, timer, cancelled || timedOut) {
				// 延时已落盘并重置 timer。
			}
			if !cancelSent {
				if _, e := os.Stat(filepath.Join(home, "runs", id+".cancel")); e == nil {
					cancelled = true
					sendCancelOnce()
				}
			}
			state.mu.Lock()
			dirty := state.dirty
			lp := state.lastProgress
			act := state.lastActivity
			state.dirty = false
			state.mu.Unlock()
			if dirty && (lastSavedProgress.IsZero() || time.Since(lastSavedProgress) >= 2*time.Second) {
				lastSavedProgress = time.Now()
				r.LastProgressAt = lp
				r.Event.LastProgressAt = lp
				r.Event.LastActivity = act
				r.Event.ToolSummary = state.toolSummary()
				r.Event.ACPMeta = meta
				_ = s.Save(r)
			}
		}
	}

	state.mu.Lock()
	state.permCancel = true
	answer := state.turnText.String()
	permDenied := state.permDenied
	lp := state.lastProgress
	act := state.lastActivity
	state.mu.Unlock()
	r.LastProgressAt = lp
	r.Event.LastProgressAt = lp
	r.Event.LastActivity = act
	r.Event.ToolSummary = state.toolSummary()
	r.Event.ACPMeta = meta
	if answer != "" {
		_, _ = io.WriteString(logFile, answer+"\n")
	}
	_ = logFile.file.Sync()
	r.Event.EvidencePaths = []string{"output.log"}

	if promptResp.Err != nil {
		code := 1
		if permDenied != "" {
			r.Event.NeedsInputReason = permDenied
			return cleanupAndFinish(true, state.sessionID, caps, "needs_input", "工具请求人工授权: "+permDenied, "", ptrInt(protocol.ExitCodeNeedsInput), confirmed)
		}
		if cancelled {
			return cleanupAndFinish(true, state.sessionID, caps, "cancelled", "用户取消任务: "+promptResp.Err.Message, "", &code, confirmed)
		}
		if timedOut {
			r.Event.TerminationReason = "timeout"
			return cleanupAndFinish(true, state.sessionID, caps, "failed", "任务超过 timeout_sec: "+promptResp.Err.Message, "runtime_crash", &code, confirmed)
		}
		return cleanupAndFinish(true, state.sessionID, caps, "failed", fmt.Sprintf("ACP prompt 失败 (%d): %s", promptResp.Err.Code, promptResp.Err.Message), classifyFailure(promptResp.Err.Message), &code, confirmed)
	}

	var stopRes struct {
		StopReason string `json:"stopReason"`
	}
	_ = json.Unmarshal(promptResp.Result, &stopRes)
	meta.StopReason = stopRes.StopReason

	if permDenied != "" {
		r.Event.NeedsInputReason = permDenied
		return cleanupAndFinish(true, state.sessionID, caps, "needs_input", "工具请求人工授权（非交互已拒绝）: "+permDenied, "", ptrInt(protocol.ExitCodeNeedsInput), confirmed)
	}
	if stopRes.StopReason == "cancelled" {
		if timedOut {
			r.Event.TerminationReason = "timeout"
			return cleanupAndFinish(true, state.sessionID, caps, "failed", "任务超过 timeout_sec", "runtime_crash", ptrInt(1), confirmed)
		}
		return cleanupAndFinish(true, state.sessionID, caps, "cancelled", "用户取消任务", "", ptrInt(0), confirmed)
	}
	if stopRes.StopReason != "end_turn" {
		reason := first(strings.TrimSpace(stopRes.StopReason), "缺少 stopReason")
		return cleanupAndFinish(true, state.sessionID, caps, "failed", "ACP 回合异常结束: "+reason, "tool_error", ptrInt(1), confirmed)
	}
	if cancelled || timedOut {
		// 取消/超时竞争：服务端先返回 end_turn，保留真实完成结论并记录竞争标记。
		meta.CancelRace = true
	}

	event := "completed"
	category := ""
	summary := strings.TrimSpace(answer)
	code := 0
	if h, ok := finalRecord(answer); ok {
		applyAgentResult(&r.Event, h)
		event = r.Event.Event
		category = r.Event.ErrorCategory
		summary = first(r.Event.Summary, summary)
	}
	if b, e := os.ReadFile(filepath.Join(s.LogDir(id), "result.json")); e == nil {
		if result, ok := unmarshalHook(b); ok {
			applyAgentResult(&r.Event, result)
			event = r.Event.Event
			category = r.Event.ErrorCategory
			summary = first(r.Event.Summary, summary)
		}
	}
	if summary == "" {
		summary = "ACP 回合已结束但未返回摘要"
	}
	if event == "failed" && category == "" {
		category = classifyFailure(summary)
	}
	return cleanupAndFinish(true, state.sessionID, caps, event, summary, category, &code, confirmed)
}

func ptrInt(v int) *int { return &v }

// probeCodexModels 启动短生命周期 codex app-server 并读取 model/list。
func probeCodexModels(ctx context.Context, args []string, dir string, res *protocol.EntryProbeResult) error {
	cl, err := startACPClient(args, dir, os.Environ(), nil)
	if err != nil {
		return err
	}
	waitCh := make(chan error, 1)
	go func() {
		werr := cl.cmd.Wait()
		cl.failAll(errors.New("codex app-server 已退出"))
		waitCh <- werr
	}()
	defer cl.closeProcess(waitCh, 2*time.Second)

	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var initRes struct {
		UserAgent string `json:"userAgent"`
	}
	if err := cl.call(probeCtx, "initialize", map[string]any{
		"clientInfo": map[string]any{"name": "dist-agent-probe", "version": "dev"},
	}, &initRes); err != nil {
		return err
	}
	if err := cl.writeJSON(map[string]any{"jsonrpc": "2.0", "method": "initialized"}); err != nil {
		return err
	}
	var listRes struct {
		Data []struct {
			ID                        string `json:"id"`
			Model                     string `json:"model"`
			DisplayName               string `json:"displayName"`
			Name                      string `json:"name"`
			IsDefault                 bool   `json:"isDefault"`
			SupportedReasoningEfforts []any  `json:"supportedReasoningEfforts"`
		} `json:"data"`
	}
	if err := cl.call(probeCtx, "model/list", map[string]any{}, &listRes); err != nil {
		return err
	}
	res.AgentName = "codex-app-server"
	res.AgentVersion = initRes.UserAgent
	res.Methods = []string{"initialize", "initialized", "model/list"}
	for _, m := range listRes.Data {
		id := first(m.ID, m.Model)
		if id == "" {
			continue
		}
		var efforts []string
		for _, raw := range m.SupportedReasoningEfforts {
			switch v := raw.(type) {
			case string:
				if v != "" {
					efforts = append(efforts, v)
				}
			case map[string]any:
				if e, ok := v["reasoningEffort"].(string); ok && e != "" {
					efforts = append(efforts, e)
				}
			}
		}
		res.Models = append(res.Models, protocol.ACPModelOption{
			ID:        id,
			Name:      first(m.DisplayName, m.Name),
			IsDefault: m.IsDefault,
			Reasoning: efforts,
		})
	}
	return nil
}

// ProbeEntry 按需探测 Worker 已登记执行入口（默认仅 handshake，显式 level=session 可发现实时模型与配置选项）。
func (w *Worker) ProbeEntry(ctx context.Context, req protocol.EntryProbeRequest) (protocol.EntryProbeResult, error) {
	start := time.Now()
	res := protocol.EntryProbeResult{
		HostID:   w.Config.HostID,
		Agent:    req.Agent,
		Level:    first(req.Level, "handshake"),
		ProbedAt: start.UTC(),
	}
	if !defaults.ValidID(req.Agent) {
		res.Status = "unavailable"
		res.RestrictedReason = "非法入口名称"
		return res, nil
	}
	w.mu.Lock()
	tpl, ok := w.agents[req.Agent]
	w.mu.Unlock()
	if !ok || len(tpl.Cmd) == 0 {
		res.Status = "unavailable"
		res.RestrictedReason = "未登记模板或已禁用"
		return res, nil
	}
	info := entryInfo(req.Agent, tpl)
	res.Runtime = info.Runtime
	res.TemplateHash = info.TemplateHash
	bin, err := exec.LookPath(tpl.Cmd[0])
	if err != nil {
		res.Status = "unavailable"
		res.RestrictedReason = "本机未找到可执行文件: " + tpl.Cmd[0]
		return res, nil
	}
	res.Installed = true
	dir := w.Config.ProjectsRoot
	if req.ProjectID != "" {
		if _, pdir, perr := w.project(req.ProjectID); perr == nil {
			dir = pdir
		}
	}
	_ = os.MkdirAll(dir, 0700)
	if !isACPTransport(req.Agent, tpl) {
		res.Capabilities = map[string]bool{"resume": info.Resume}
		if info.Runtime == "codex" && res.Level == "session" {
			if err := probeCodexModels(ctx, []string{bin, "app-server"}, dir, &res); err != nil {
				res.Status = "restricted"
				res.RestrictedReason = redactSecrets(err.Error())
				res.DurationMs = time.Since(start).Milliseconds()
				return res, nil
			}
		}
		res.Status = "available"
		res.DurationMs = time.Since(start).Milliseconds()
		return res, nil
	}
	cmd := append([]string{bin}, tpl.Cmd[1:]...)
	cl, err := startACPClient(cmd, dir, os.Environ(), nil)
	if err != nil {
		res.Status = "unavailable"
		res.RestrictedReason = err.Error()
		res.DurationMs = time.Since(start).Milliseconds()
		return res, nil
	}
	waitCh := make(chan error, 1)
	go func() {
		werr := cl.cmd.Wait()
		cl.failAll(errors.New("ACP 探测进程退出"))
		waitCh <- werr
	}()
	defer cl.closeProcess(waitCh, 2*time.Second)

	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var initRes acpInitializeResult
	if err := cl.call(probeCtx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
		"clientInfo":         map[string]any{"name": "dist-agent-probe", "version": "dev"},
	}, &initRes); err != nil {
		res.Status = "restricted"
		res.RestrictedReason = redactSecrets(err.Error())
		if se := cl.stderrSummary(); se != "" {
			res.RestrictedReason += "; " + se
		}
		res.DurationMs = time.Since(start).Milliseconds()
		return res, nil
	}
	caps := extractACPCapabilities(initRes.AgentCapabilities)
	res.ProtocolVersion = initRes.ProtocolVersion
	res.AgentName = initRes.AgentInfo.Name
	res.AgentVersion = initRes.AgentInfo.Version
	res.Capabilities = caps
	res.Methods = []string{"initialize", "session/new", "session/prompt", "session/cancel"}
	if caps["loadSession"] {
		res.Methods = append(res.Methods, "session/load")
	}
	if caps["resume"] {
		res.Methods = append(res.Methods, "session/resume")
	}
	if caps["close"] {
		res.Methods = append(res.Methods, "session/close")
	}
	if res.Level == "session" {
		var sessResp struct {
			SessionID     string          `json:"sessionId"`
			ConfigOptions json.RawMessage `json:"configOptions"`
		}
		if err := cl.call(probeCtx, "session/new", map[string]any{"cwd": dir, "mcpServers": []map[string]any{}}, &sessResp); err != nil {
			res.Status = "restricted"
			res.RestrictedReason = "创建探测会话失败: " + redactSecrets(err.Error())
			res.DurationMs = time.Since(start).Milliseconds()
			return res, nil
		}
		opts := parseACPConfigOptions(sessResp.ConfigOptions)
		res.ConfigOptions = opts
		if modelOpt, ok := findOptionByCategory(opts, "model"); ok {
			var reasoning []string
			if rOpt, rok := findOptionByCategory(opts, "thought_level"); rok {
				reasoning = optionValueList(rOpt)
			} else if rOpt, rok := findOptionByCategory(opts, "reasoning"); rok {
				reasoning = optionValueList(rOpt)
			}
			for _, m := range modelOpt.Options {
				res.Models = append(res.Models, parseACPModelOption(m, modelOpt.CurrentValue, reasoning))
			}
		}
		if caps["close"] && sessResp.SessionID != "" {
			closeCtx, cc := context.WithTimeout(context.Background(), 3*time.Second)
			_ = cl.call(closeCtx, "session/close", map[string]any{"sessionId": sessResp.SessionID}, nil)
			cc()
		}
	}
	res.Status = "available"
	res.DurationMs = time.Since(start).Milliseconds()
	return res, nil
}

// buildACPMCPServers 将派单选中的重型 MCP 按 ACP 能力声明转换为 session/new/resume/load 的 mcpServers 参数。
func buildACPMCPServers(specs []acpMCPServerSpec, caps map[string]bool) ([]map[string]any, []string) {
	servers := []map[string]any{}
	var warnings []string
	for _, spec := range specs {
		transport := strings.ToLower(strings.TrimSpace(spec.Transport))
		if transport == "" {
			if len(spec.Cmd) > 0 {
				transport = "stdio"
			} else if spec.URL != "" {
				transport = "http"
			}
		}
		switch transport {
		case "stdio":
			if len(spec.Cmd) == 0 {
				warnings = append(warnings, fmt.Sprintf("MCP %s 缺少启动命令，已跳过", spec.Name))
				continue
			}
			args := append([]string{}, spec.Cmd[1:]...)
			servers = append(servers, map[string]any{
				"name":    spec.Name,
				"command": spec.Cmd[0],
				"args":    args,
				"env":     mapToNameValueList(spec.Env),
			})
		case "http", "streamable-http":
			if !caps["mcp_http"] {
				warnings = append(warnings, fmt.Sprintf("ACP 入口未声明 mcp_http 能力，已跳过 %s", spec.Name))
				continue
			}
			servers = append(servers, map[string]any{
				"type":    "http",
				"name":    spec.Name,
				"url":     spec.URL,
				"headers": mapToNameValueList(spec.Headers),
			})
		case "sse":
			if !caps["mcp_sse"] {
				warnings = append(warnings, fmt.Sprintf("ACP 入口未声明 mcp_sse 能力，已跳过 %s", spec.Name))
				continue
			}
			servers = append(servers, map[string]any{
				"type":    "sse",
				"name":    spec.Name,
				"url":     spec.URL,
				"headers": mapToNameValueList(spec.Headers),
			})
		default:
			warnings = append(warnings, fmt.Sprintf("ACP 不支持的 MCP 传输类型 %q (%s)，已跳过", transport, spec.Name))
		}
	}
	return servers, warnings
}

func mapToNameValueList(m map[string]string) []map[string]string {
	out := []map[string]string{}
	if len(m) == 0 {
		return out
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, map[string]string{"name": k, "value": m[k]})
	}
	return out
}
