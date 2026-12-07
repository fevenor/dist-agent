package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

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
			args = append(args, t.ResumeArgs...)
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
	if e = s.Save(&r); e != nil {
		return e
	}
	finish := func(event, summary, category string, code *int) error {
		r.Stage = "finished"
		r.Event.Event = event
		r.Event.Summary = summary
		r.Event.ErrorCategory = category
		r.Event.Facts.ProcessAlive = false
		r.Event.Facts.ExitCode = code
		r.Event.Facts.ResultReady = true
		return s.Save(&r)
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
	logFile, e := os.OpenFile(filepath.Join(s.LogDir(id), "output.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer logFile.Close()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = r.ProjectDir
	cmd.Env = append(os.Environ(), "DIST_DISPATCH_ID="+id, "DIST_RESULT_FILE="+filepath.Join(s.LogDir(id), "result.json"), "DIST_AGENT_HOME="+home)
	if r.Template.Stdin {
		cmd.Stdin = strings.NewReader(first(r.Prompt, r.Request.Payload.Prompt))
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	prepareCommand(cmd)
	if _, e = os.Stat(filepath.Join(home, "runs", id+".cancel")); e == nil {
		return finish("cancelled", "任务在启动前被取消", "", nil)
	}
	if e = cmd.Start(); e != nil {
		return finish("failed", e.Error(), "tool_error", nil)
	}
	r.ProcessPID = cmd.Process.Pid
	r.Stage = "running"
	r.Event.Event = "started"
	if e = s.Save(&r); e != nil {
		_ = killCommand(cmd)
		_ = cmd.Wait()
		return e
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	duration := time.Duration(r.Request.TimeoutSec) * time.Second
	if duration <= 0 {
		duration = time.Hour
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	cancelled, timedout := false, false
	var waitErr error
loop:
	for {
		select {
		case waitErr = <-done:
			break loop
		case <-timer.C:
			timedout = true
			_ = killCommand(cmd)
		case <-ticker.C:
			if _, e = os.Stat(filepath.Join(home, "runs", id+".cancel")); e == nil && !cancelled {
				cancelled = true
				_ = killCommand(cmd)
			}
			before := r.Event.SessionID
			previousEvent := r.Event.Event
			readAgentLog(filepath.Join(s.LogDir(id), "output.log"), &r.Event)
			r.Event.Event = previousEvent
			if r.Event.SessionID != before {
				_ = s.Save(&r)
			}
		}
	}
	_ = logFile.Sync()
	readAgentLog(filepath.Join(s.LogDir(id), "output.log"), &r.Event)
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
	var result protocol.Hook
	if b, e := os.ReadFile(filepath.Join(s.LogDir(id), "result.json")); e == nil && json.Unmarshal(b, &result) == nil {
		applyAgentResult(&r.Event, result)
	}
	if r.Event.Event == "needs_input" || code == protocol.ExitCodeNeedsInput {
		event = "needs_input"
		category = ""
		code = protocol.ExitCodeNeedsInput
	}
	if r.Event.Event == "failed" {
		event = "failed"
		category = r.Event.ErrorCategory
		if category == "" {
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
		summary = "任务超过 timeout_sec"
	}
	if event == "failed" && category == "business_or_test_failed" {
		category = classifyFailure(summary)
	}
	if r.Request.Reporting.RequireTreeHash || r.Request.Reporting.RequireChangedFiles {
		tree, err := Tree(r.ProjectDir)
		if err == nil {
			r.Event.NewTreeHash = tree
			r.Event.ChangedFiles, err = ChangedFiles(r.ProjectDir, r.Request.VCSAndScope.BaselineCommit, tree)
		}
		if err != nil {
			event = "failed"
			category = "tool_error"
			summary += "; Git 结果核对失败: " + err.Error()
		}
	}
	r.Event.EvidencePaths = []string{"output.log"}
	r.Event.SessionID = first(r.Event.SessionID, r.Request.SessionID)
	if summary == "" {
		summary = "进程已结束；详细输出见日志"
	}
	return finish(event, summary, category, &code)
}
func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
func classifyFailure(s string) string {
	s = strings.ToLower(s)
	switch {
	case strings.Contains(s, "quota") || strings.Contains(s, "rate limit"):
		return "quota_exceeded"
	case strings.Contains(s, "connection") || strings.Contains(s, "network"):
		return "network_error"
	case strings.Contains(s, "permission") || strings.Contains(s, "tool error"):
		return "tool_error"
	default:
		return "business_or_test_failed"
	}
}
func readAgentLog(path string, event *protocol.TaskEvent) {
	f, e := os.Open(path)
	if e != nil {
		return
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return
	}
	if info.Size() > 8<<20 {
		_, _ = f.Seek(info.Size()-(8<<20), io.SeekStart)
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 65536), 2<<20)
	for scanner.Scan() {
		var v map[string]any
		if json.Unmarshal(scanner.Bytes(), &v) == nil {
			parseAgentEvent(v, event)
		}
	}
}
func parseAgentEvent(v map[string]any, e *protocol.TaskEvent) {
	for _, key := range []string{"thread_id", "session_id", "sessionId"} {
		if s, ok := v[key].(string); ok && s != "" {
			e.SessionID = s
		}
	}
	typ, _ := v["type"].(string)
	if typ == "needs_input" || typ == "permission_required" {
		e.Event = "needs_input"
		e.NeedsInputReason = "工具请求人工输入或权限"
	}
	for _, key := range []string{"item", "session", "result", "data"} {
		if nested, ok := v[key].(map[string]any); ok {
			if key == "session" {
				if id, ok := nested["id"].(string); ok {
					e.SessionID = id
				}
			}
			parseAgentEvent(nested, e)
		}
	}
	if typ == "error" || typ == "turn.failed" {
		e.Event = "failed"
		if msg, ok := v["message"].(string); ok {
			e.Summary = msg
		}
		e.ErrorCategory = classifyFailure(e.Summary)
	}
	for _, key := range []string{"text", "result", "answer"} {
		if text, ok := v[key].(string); ok && text != "" && (typ == "agent_message" || typ == "result" || typ == "final" || typ == "run.completed") {
			e.Summary = text
			var h protocol.Hook
			text = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(text), "```json"), "```"))
			if json.Unmarshal([]byte(text), &h) == nil {
				applyAgentResult(e, h)
			}
		}
	}
}
func applyAgentResult(e *protocol.TaskEvent, h protocol.Hook) {
	switch h.Event {
	case "completed", "failed", "needs_input":
		e.Event = h.Event
	default:
		return
	}
	if h.Summary != "" {
		e.Summary = h.Summary
	}
	e.SessionID = first(h.SessionID, e.SessionID)
	e.ErrorCategory = h.ErrorCategory
	if h.Event != "failed" {
		e.ErrorCategory = ""
	} else if !validErrorCategory(e.ErrorCategory) {
		e.ErrorCategory = "business_or_test_failed"
	}
	e.NeedsInputReason = h.NeedsInputReason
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
