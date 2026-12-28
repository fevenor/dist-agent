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
	"strings"
	"time"
	"unicode/utf8"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func expandCommand(t defaults.AgentTemplate, r Run, home string) ([]string, error) {
	args := append([]string{}, t.Cmd...)
	if r.Request.SessionMode == "resume" {
		if r.Request.SessionID == "" {
			return nil, errors.New("resume 缺少 session_id")
		}
		if len(t.ResumeCmd) > 0 {
			args = append([]string{}, t.ResumeCmd...)
		} else if len(t.ResumeArgs) > 0 {
			args = commandOptions(args, t.ResumeArgs)
		} else {
			return nil, errors.New("该工具未配置续接入口")
		}
	}
	promptFile := filepath.Join(home, "logs", r.Request.DispatchID, "prompt.txt")
	repl := strings.NewReplacer("{{project_dir}}", r.ProjectDir, "{{prompt_file}}", promptFile, "{{prompt}}", first(r.Prompt, r.Request.Payload.Prompt), "{{session_id}}", r.Request.SessionID)
	for i := range args {
		args[i] = repl.Replace(args[i])
		if strings.Contains(args[i], "{{") {
			return nil, fmt.Errorf("未知命令模板占位符: %s", args[i])
		}
	}
	if len(args) == 0 {
		return nil, errors.New("空启动模板")
	}
	return args, nil
}

// ExecuteRun 在独立进程中运行；守护进程断开或升级不会中断结果写入。
func ExecuteRun(home, id string) error {
	s := Store{home}
	r, e := s.Read(id)
	if e != nil {
		return e
	}
	claim := filepath.Join(home, "runs", id+".claim")
	if e = os.Mkdir(claim, 0700); errors.Is(e, os.ErrExist) {
		return nil
	} else if e != nil {
		return e
	}
	r.RunnerPID = os.Getpid()
	r.Stage = "starting"
	r.Event.Facts.ProcessAlive = true
	r.snapshotBefore() // 旧版派单或派单时快照缺失，启动代理前补拍。
	if e = s.Save(&r); e != nil {
		return e
	}
	finish := func(event, summary, category string, code *int) error {
		if !r.Event.Facts.TerminationPending {
			if err := r.collectEvidence(); err != nil {
				r.Event.EvidenceError = BoundedText(err.Error(), 1024)
				if r.requiresGit() {
					event, category = "failed", "tool_error"
					summary += "; Git 结果核对失败: " + r.Event.EvidenceError
				}
			}
		}
		r.Stage = "finished"
		r.Event.Event = event
		r.Event.Summary = boundedSummary(summary)
		r.Event.ErrorCategory = category
		r.Event.Facts.ProcessAlive = false
		r.Event.Facts.ExitCode = code
		r.Event.Facts.ResultReady = !r.Event.Facts.TerminationPending
		return s.Save(&r)
	}
	if isACPTransport(r.Request.ResolvedHarness(), r.Template) {
		return executeACPRun(home, id, s, &r, finish)
	}
	args, e := expandCommand(r.Template, r, home)
	if e != nil {
		return finish("failed", e.Error(), "tool_error", nil)
	}
	if e = os.MkdirAll(s.LogDir(id), 0700); e != nil {
		return e
	}
	if e = AtomicWrite(filepath.Join(s.LogDir(id), "prompt.txt"), []byte(first(r.Prompt, r.Request.Payload.Prompt)), 0600); e != nil {
		return e
	}
	logFile, e := openOutputLog(s.LogDir(id), outputLogLimit)
	if e != nil {
		return e
	}
	defer logFile.Close()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = r.ProjectDir
	cmd.Env = append(append(os.Environ(), r.RuntimeEnv...), "DIST_DISPATCH_ID="+id, "DIST_RESULT_FILE="+filepath.Join(s.LogDir(id), "result.json"), "DIST_AGENT_HOME="+home)
	if r.Template.Stdin {
		prompt := first(r.Prompt, r.Request.Payload.Prompt)
		if agentRuntimeKind(r.Request.ResolvedHarness(), r.Template) == "agy" && contains(args, "stream-json") && contains(args, "--input-format") {
			b, _ := json.Marshal(map[string]any{"event": "user", "message": map[string]string{"content": prompt}})
			prompt = string(b) + "\n"
		}
		cmd.Stdin = strings.NewReader(prompt)
	}
	// 轮转写入使用管道，避免子进程退出后其后代持有描述符使 Wait 永久阻塞。
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	prepareCommand(cmd)
	if _, e = os.Stat(filepath.Join(home, "runs", id+".cancel")); e == nil {
		return finish("cancelled", "任务在启动前被取消", "", nil)
	}
	if e = cmd.Start(); e != nil {
		return finish("failed", e.Error(), "tool_error", nil)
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
	r.ProcessPID = cmd.Process.Pid
	r.Stage = "running"
	r.Event.Event = "started"
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	if e = s.Save(&r); e != nil {
		_ = killCommand(cmd)
		<-done
		return e
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(max(time.Millisecond, time.Until(r.DeadlineAt)))
	defer timer.Stop()
	logState := agentLogReader{}
	parsed := protocol.TaskEvent{}
	cancelled, timedout := false, false
	var lastSavedProgress time.Time
	var lastLogSize int64
	var waitErr error
loop:
	for {
		select {
		case waitErr = <-done:
			break loop
		case <-timer.C:
			if !cancelled {
				timedout = true
				_ = killCommand(cmd)
			}
		case <-ticker.C:
			processExtendRequests(home, id, s, &r, timer, cancelled || timedout)
			if _, e = os.Stat(filepath.Join(home, "runs", id+".cancel")); e == nil && !cancelled && !timedout {
				cancelled = true
				_ = killCommand(cmd)
			}
			before := r.Event.SessionID
			logPath := filepath.Join(s.LogDir(id), "output.log")
			logState.read(logPath, &parsed, false)
			r.Event.SessionID = first(parsed.SessionID, r.Event.SessionID)
			dirty := r.Event.SessionID != before
			if info, se := os.Stat(logPath); se == nil && info.Size() != lastLogSize {
				lastLogSize = info.Size()
				r.LastProgressAt = time.Now().UTC()
				r.Event.LastProgressAt = r.LastProgressAt
				r.Event.LastActivity = "cli_output"
				if lastSavedProgress.IsZero() || time.Since(lastSavedProgress) >= 2*time.Second {
					lastSavedProgress = time.Now()
					dirty = true
				}
			}
			if dirty {
				_ = s.Save(&r)
			}
		}
	}
	_ = logFile.Sync()
	logState.read(filepath.Join(s.LogDir(id), "output.log"), &parsed, true)
	r.Event.SessionID = first(parsed.SessionID, r.Event.SessionID)
	r.Event.Event, r.Event.Summary, r.Event.ErrorCategory, r.Event.NeedsInputReason = parsed.Event, parsed.Summary, parsed.ErrorCategory, parsed.NeedsInputReason
	r.Event.StructuredResult = parsed.StructuredResult
	event := "completed"
	category := ""
	summary := r.Event.Summary
	code := 0
	if waitErr != nil {
		code = 1
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			code = ee.ExitCode()
		}
		event = "failed"
		category = "business_or_test_failed"
		if summary == "" {
			summary = waitErr.Error()
		}
	}
	if b, e := os.ReadFile(filepath.Join(s.LogDir(id), "result.json")); e == nil {
		if result, ok := unmarshalHook(b); ok {
			applyAgentResult(&r.Event, result)
		}
	}
	if r.Event.Event == "needs_input" || code == protocol.ExitCodeNeedsInput {
		event = "needs_input"
		category = ""
		code = protocol.ExitCodeNeedsInput
	}
	explicitCategory := false
	if r.Event.Event == "failed" {
		event = "failed"
		if validErrorCategory(r.Event.ErrorCategory) {
			category = r.Event.ErrorCategory
			explicitCategory = true
		} else {
			category = "business_or_test_failed"
		}
	}
	if r.Event.Summary != "" {
		summary = r.Event.Summary
	}
	if cancelled {
		event = "cancelled"
		category = ""
		summary = "用户取消任务"
	} else if timedout {
		event = "failed"
		category = "runtime_crash"
		r.Event.TerminationReason = "timeout"
		summary = "任务超过 timeout_sec"
	}
	if event == "failed" && !explicitCategory && category == "business_or_test_failed" {
		category = classifyFailure(summary)
	}
	r.Event.EvidencePaths = []string{"output.log"}
	r.Event.SessionID = first(r.Event.SessionID, r.Request.SessionID)
	if summary == "" {
		summary = "进程已结束；详细输出见日志"
	}
	return finish(event, summary, category, &code)
}

const summaryMaxBytes = 16 << 10
const summaryTruncatedMarker = "\n[摘要已截断，完整输出见 output.log]"

func boundedSummary(summary string) string {
	if len(summary) <= summaryMaxBytes {
		return summary
	}
	end := summaryMaxBytes - len(summaryTruncatedMarker)
	for end > 0 && !utf8.RuneStart(summary[end]) {
		end--
	}
	return summary[:end] + summaryTruncatedMarker
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// 状态码与 HTTP/网关语义共现，行号或断言中的独立数字不算网关错误。
var gatewayFailure = regexp.MustCompile(`\b(?:http(?:/[0-9.]+)?|status(?: code)?|gateway|upstream|server|cloudflare|error)[ :=-]+(?:502|503|504|522)\b|\b(?:502|503|504|522)[ \t]+(?:bad gateway|service unavailable|gateway|cloudflare|upstream|server error|api_error|\{[^\n]*"api_error")`)
var quota429Failure = regexp.MustCompile(`\b(?:http(?:/[0-9.]+)?|status(?: code)?|error|response)[ :=-]+429\b|\b429[ \t]+(?:too many requests|rate limit(?:ed)?|quota)\b`)
var networkWordFailure = regexp.MustCompile(`\b(?:econnreset|econnrefused|etimedout|enetunreach|ehostunreach|network error|connection (?:reset|refused|closed|aborted|lost|error|failed|timed out)|timed out|timeout|context deadline exceeded|dial tcp|i/o timeout)\b`)

// R12：仅匹配局部 HTTP 语义与独立词，避免 "generate case #429" 或 "TestTimeout failed" 误判。
func classifyFailure(s string) string {
	s = strings.ToLower(s)
	switch {
	case strings.Contains(s, "quota") || strings.Contains(s, "rate limit") || strings.Contains(s, "too many requests") || strings.Contains(s, "使用上限") ||
		quota429Failure.MatchString(s):
		return "quota_exceeded"
	case strings.Contains(s, "dsh: server:") || networkWordFailure.MatchString(s) || gatewayFailure.MatchString(s):
		return "network_error"
	case strings.Contains(s, "permission denied") || strings.Contains(s, "tool error"):
		return "tool_error"
	default:
		return "business_or_test_failed"
	}
}

type agentLogReader struct {
	info    os.FileInfo
	offset  int64
	pending []byte
	discard bool
}

func (l *agentLogReader) read(path string, event *protocol.TaskEvent, final bool) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return
	}
	if l.info == nil || !os.SameFile(l.info, info) {
		// 读完上一份日志的尾部，跨轮转拼接尚未结束的 JSON 行。
		if prev, err := os.Open(path + ".1"); err == nil {
			if prior, err := prev.Stat(); err == nil {
				if l.info == nil || !os.SameFile(l.info, prior) {
					*l = agentLogReader{}
				}
				l.readFile(prev, event, false)
			}
			prev.Close()
		} else {
			*l = agentLogReader{}
		}
		l.offset = 0
	} else if info.Size() < l.offset {
		*l = agentLogReader{}
	}
	l.info = info
	l.readFile(f, event, final)
}
func (l *agentLogReader) readFile(f *os.File, event *protocol.TaskEvent, final bool) {
	if _, err := f.Seek(l.offset, io.SeekStart); err != nil {
		return
	}
	reader := bufio.NewReaderSize(f, 64<<10)
	for {
		part, err := reader.ReadSlice('\n')
		l.offset += int64(len(part))
		if !l.discard {
			if len(l.pending)+len(part) > 2<<20 {
				l.pending = nil
				l.discard = true
			} else {
				l.pending = append(l.pending, part...)
			}
		}
		if len(part) > 0 && part[len(part)-1] == '\n' {
			l.parse(event)
			l.pending = nil
			l.discard = false
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			break
		}
	}
	if final && len(l.pending) > 0 {
		l.parse(event)
		l.pending = nil
		l.discard = false
	}
}
func (l *agentLogReader) parse(event *protocol.TaskEvent) {
	if l.discard {
		return
	}
	var v map[string]any
	if json.Unmarshal(l.pending, &v) == nil {
		parseAgentEvent(v, event)
	}
}

// 选项始终在 stdin 标记或 resume 会话位置参数之前。
func commandOptions(args, options []string) []string {
	if len(args) == 0 || len(options) == 0 {
		return args
	}
	i := len(args)
	for n, arg := range args {
		if arg == "-" || arg == "{{session_id}}" {
			i = n
			// --json 是无值开关；DSH 的 --session-id 与其值必须保持相邻。
			if arg == "{{session_id}}" && n > 0 && strings.HasPrefix(args[n-1], "-") && args[n-1] != "--json" {
				i = n - 1
			}
			break
		}
	}
	out := append([]string{}, args[:i]...)
	out = append(out, options...)
	return append(out, args[i:]...)
}

// dshLauncherOptions 将 DSH 启动器选项（如 --patch）插在首个应用参数之前，
// 避免启动器开始透传后内层 dsh-headless 拒绝启动器参数。
func dshLauncherOptions(args, options []string) []string {
	if len(args) == 0 || len(options) == 0 {
		return args
	}
	i := 1
	if i < len(args) && args[i] != "" && !strings.HasPrefix(args[i], "-") {
		i++
	}
	for i < len(args) {
		arg := args[i]
		switch {
		case arg == "--profile" || arg == "--from-default-profile" || arg == "--patch":
			if i+1 < len(args) {
				i += 2
			} else {
				i++
			}
		case strings.HasPrefix(arg, "--profile=") || strings.HasPrefix(arg, "--from-default-profile=") || strings.HasPrefix(arg, "--patch="):
			i++
		default:
			goto insert
		}
	}
insert:
	out := make([]string, 0, len(args)+len(options))
	out = append(out, args[:i]...)
	out = append(out, options...)
	return append(out, args[i:]...)
}
func commandOption(args []string, key, value string) []string {
	args = append([]string{}, args...)
	for i := 0; i+1 < len(args); i++ {
		if args[i] == key {
			args[i+1] = value
			return args
		}
	}
	return commandOptions(args, []string{key, value})
}
func parseAgentEvent(v map[string]any, e *protocol.TaskEvent) {
	// 仅接受顶层 CLI 结果，不把工具输出误当作结论。
	if v["type"] == nil && v["event"] != nil && (v["summary"] != nil || v["verdict"] != nil) {
		b, _ := json.Marshal(v)
		if h, ok := unmarshalHook(b); ok {
			applyAgentResult(e, h)
			return
		}
	}
	parseAgentEnvelope(v, e)
}
func parseAgentEnvelope(v map[string]any, e *protocol.TaskEvent) {
	for _, key := range []string{"thread_id", "session_id", "sessionId", "conversation_id"} {
		if s, ok := v[key].(string); ok && s != "" {
			e.SessionID = s
		}
	}
	typ, _ := v["type"].(string)
	if typ == "tool_result" || typ == "tool_call" || strings.HasPrefix(typ, "tool/") || typ == "mcp_tool_call" || typ == "command_execution" {
		return
	}
	if message, ok := v["message"].(string); ok && e.Event == "failed" {
		e.Summary = message
		e.ErrorCategory = classifyFailure(message)
	}
	if typ == "" {
		typ, _ = v["event"].(string)
	}
	if typ == "needs_input" || typ == "permission_required" {
		e.Event = "needs_input"
		e.NeedsInputReason = "工具请求人工输入或权限"
	}
	for _, key := range []string{"item", "session", "result", "data", "step_update", "reason", "error"} {
		if nested, ok := v[key].(map[string]any); ok {
			// Codex 的 item.completed/error 也承载非致命配置提示；终态由 turn.failed 或退出码决定。
			if key == "item" && typ == "item.completed" && nested["type"] == "error" {
				continue
			}
			if key == "session" {
				if id, ok := nested["id"].(string); ok {
					e.SessionID = id
				}
			}
			parseAgentEnvelope(nested, e)
		}
	}
	if typ == "error" || typ == "turn.failed" || v["kind"] == "error" || v["status"] == "ERROR" {
		e.Event = "failed"
		if msg, ok := v["message"].(string); ok {
			e.Summary = msg
		} else if detail, ok := v["error"].(map[string]any); ok {
			if msg, ok := detail["message"].(string); ok {
				e.Summary = msg
			}
		}
		e.NeedsInputReason = ""
		e.ErrorCategory = classifyFailure(e.Summary)
	}
	for _, key := range []string{"text", "result", "answer", "response"} {
		if text, ok := v[key].(string); ok && text != "" && (typ == "agent_message" || typ == "result" || typ == "final" || typ == "run.completed" || v["status"] == "SUCCESS") {
			e.Summary = text
			e.StructuredResult = nil
			if h, ok := finalRecord(text); ok {
				applyAgentResult(e, h)
			}
		}
	}
	if message, ok := v["error"].(string); ok && message != "" {
		e.Event = "failed"
		e.Summary = message
		e.ErrorCategory = classifyFailure(message)
	}
	if actions, ok := v["denied_actions"].([]any); ok && len(actions) > 0 {
		e.Event = "needs_input"
		e.ErrorCategory = ""
		e.NeedsInputReason = "工具请求被非交互权限策略拒绝，须人工处理"
	}

}

// 识别完整对象或最终回答末行，忽略正文中的示例。
func finalRecord(text string) (protocol.Hook, bool) {
	text = strings.TrimSpace(text)
	if strings.HasSuffix(text, "```") {
		text = strings.TrimSpace(strings.TrimSuffix(text, "```"))
		if i := strings.LastIndex(text, "```"); i >= 0 {
			text = strings.TrimSpace(strings.TrimPrefix(text[i+3:], "json"))
		}
	}
	if h, ok := unmarshalHook([]byte(text)); ok {
		return h, true
	}
	if i := strings.LastIndexByte(text, '\n'); i >= 0 {
		return unmarshalHook([]byte(strings.TrimSpace(text[i+1:])))
	}
	return protocol.Hook{}, false
}

// unmarshalHook 允许对象或数组摘要，保留有界业务字段。
func unmarshalHook(data []byte) (protocol.Hook, bool) {
	var decoded struct {
		protocol.Hook
		Summary json.RawMessage `json:"summary"`
	}
	if json.Unmarshal(data, &decoded) != nil {
		return protocol.Hook{}, false
	}
	var fields map[string]any
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return protocol.Hook{}, false
	}
	for _, k := range []string{"event", "session_id", "dispatch_id", "summary", "result_file", "needs_input_reason", "error_category", "structured_result", "verdict"} {
		delete(fields, k)
	}
	for k, v := range decoded.StructuredResult {
		fields[k] = v
	}
	decoded.StructuredResult = fields
	summary := bytes.TrimSpace(decoded.Summary)
	if len(summary) == 0 || bytes.Equal(summary, []byte("null")) {
		return decoded.Hook, true
	}
	switch summary[0] {
	case '"':
		if json.Unmarshal(summary, &decoded.Hook.Summary) != nil {
			return protocol.Hook{}, false
		}
	case '{', '[':
		var compact bytes.Buffer
		if json.Compact(&compact, summary) != nil {
			return protocol.Hook{}, false
		}
		decoded.Hook.Summary = compact.String()
	default:
		return protocol.Hook{}, false
	}
	return decoded.Hook, true
}

func businessResult(h protocol.Hook) map[string]any {
	if strings.TrimSpace(h.Summary) == "" {
		return nil
	}
	fields := h.StructuredResult
	if h.Verdict != "" {
		if fields == nil {
			fields = make(map[string]any)
		}
		if val, ok := fields["verdict"]; ok && val != h.Verdict {
			return nil
		}
		fields["verdict"] = h.Verdict
	}
	if len(fields) == 0 {
		return nil
	}
	b, err := json.Marshal(fields)
	if err != nil || len(b) > 16<<10 {
		return nil
	}
	return fields
}

func applyAgentResult(e *protocol.TaskEvent, h protocol.Hook) {
	switch h.Event {
	case "completed", "failed", "needs_input":
		e.Event = h.Event
	default:
		return
	}
	e.StructuredResult = businessResult(h)
	if h.Summary != "" {
		e.Summary = h.Summary
	}
	e.SessionID = first(e.SessionID, h.SessionID)
	e.ErrorCategory = h.ErrorCategory
	if h.Event != "failed" {
		e.ErrorCategory = ""
	} else if !validErrorCategory(e.ErrorCategory) {
		e.ErrorCategory = "business_or_test_failed"
	}
	e.NeedsInputReason = h.NeedsInputReason
}

// processExtendRequests 由独立执行进程串行消费延时请求文件，避免与 Worker 守护进程并发写同一任务 JSON。
func processExtendRequests(home, id string, s Store, r *Run, timer *time.Timer, stopping bool) bool {
	pattern := filepath.Join(home, "runs", id+".ctrl.*.json")
	files, err := filepath.Glob(pattern)
	if err != nil || len(files) == 0 {
		return false
	}
	extended := false
	for _, f := range files {
		if strings.HasSuffix(f, ".ack.json") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var req protocol.ExtendRequest
		if json.Unmarshal(b, &req) != nil || req.OperationID == "" {
			_ = os.Remove(f)
			continue
		}
		ackPath := strings.TrimSuffix(f, ".json") + ".ack.json"
		if r.AppliedOps == nil {
			r.AppliedOps = map[string]protocol.ExtendResponse{}
		}
		if prev, ok := r.AppliedOps[req.OperationID]; ok {
			_ = WriteJSON(ackPath, prev)
			_ = os.Remove(f)
			continue
		}
		var ack protocol.ExtendResponse
		ack.DispatchID = id
		ack.OperationID = req.OperationID
		now := time.Now().UTC()
		switch {
		case stopping || protocol.IsTerminal(r.Event.Event):
			ack.Error = "任务正在取消或已结束，无法延长"
		case req.AddSec <= 0:
			ack.Error = "add_sec 必须为正整数"
		case r.DeadlineAt.IsZero() || !r.DeadlineAt.After(now):
			ack.Error = "任务已到期，无法延长"
		case req.ExpectedRevision > 0 && req.ExpectedRevision != r.DeadlineRevision:
			ack.Error = fmt.Sprintf("截止修订已变化（当前 %d，请求 %d）", r.DeadlineRevision, req.ExpectedRevision)
		default:
			r.DeadlineAt = r.DeadlineAt.Add(time.Duration(req.AddSec) * time.Second)
			r.DeadlineRevision++
			ack.OK = true
			ack.DeadlineAt = r.DeadlineAt
			ack.DeadlineRevision = r.DeadlineRevision
			if timer != nil {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(max(time.Millisecond, time.Until(r.DeadlineAt)))
			}
			extended = true
		}
		r.AppliedOps[req.OperationID] = ack
		_ = s.Save(r)
		_ = WriteJSON(ackPath, ack)
		_ = os.Remove(f)
	}
	return extended
}
func startRunner(home, id string) error {
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	return launchRunner(exe, home, id)
}
func RecoverRunner(s Store, r Run) error {
	if r.Request.Mode != "background" || protocol.IsTerminal(r.Event.Event) || r.Event.Event == "needs_input" {
		return nil
	}
	if processAlive(r.RunnerPID) {
		return nil
	}
	if _, e := os.Stat(filepath.Join(s.Home, "runs", r.Request.DispatchID+".claim")); errors.Is(e, os.ErrNotExist) {
		return startRunner(s.Home, r.Request.DispatchID)
	}
	r.Event.Event = "unknown"
	r.Event.Facts.ProcessAlive = false
	r.Event.Summary = "执行进程已不在运行，缺少终态事实；保留现场供核对，未重派"
	return s.Save(&r)
}
func waitContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func waitForExit(grace time.Duration, exited func() bool) bool {
	deadline := time.Now().Add(grace)
	for !exited() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		time.Sleep(min(remaining, 20*time.Millisecond))
	}
	return true
}
