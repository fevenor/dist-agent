package worker

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"dist-agent/internal/defaults"
)

func TestBuildBwrapReadOnlyCmdLayoutAndEnv(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(t.TempDir(), "demo-proj")
	if err := os.MkdirAll(proj, 0700); err != nil {
		t.Fatal(err)
	}
	// 如果项目目录恰好位于 /tmp 下，--ro-bind <proj> <proj> 仍必须放在 --bind /tmp /tmp 之后。
	args, extraEnv := buildBwrapReadOnlyCmd("/usr/bin/bwrap", []string{"codebuddy", "--acp"}, proj, home, "dsp-bwrap-1")
	idxTmp := -1
	idxProjRO := -1
	idxSep := -1
	for i := 0; i < len(args); i++ {
		if i+2 < len(args) && args[i] == "--bind" && args[i+1] == "/tmp" && args[i+2] == "/tmp" {
			idxTmp = i
		}
		if i+2 < len(args) && args[i] == "--ro-bind" && args[i+1] == filepath.Clean(proj) && args[i+2] == filepath.Clean(proj) {
			idxProjRO = i
		}
		if args[i] == "--" {
			idxSep = i
			break
		}
	}
	if idxTmp < 0 || idxProjRO < 0 || idxSep < 0 {
		t.Fatalf("missing expected bwrap args: %v", args)
	}
	if !(idxTmp < idxProjRO && idxProjRO < idxSep) {
		t.Fatalf("project --ro-bind must appear after /tmp --bind and before --, got args=%v", args)
	}
	if !slices.Equal(args[idxSep+1:], []string{"codebuddy", "--acp"}) {
		t.Fatalf("wrapped command mismatch: %v", args[idxSep+1:])
	}
	envJoined := strings.Join(extraEnv, "\n")
	for _, want := range []string{"PYTHONDONTWRITEBYTECODE=1", "RUFF_CACHE_DIR=", "XDG_CACHE_HOME=", "UV_CACHE_DIR="} {
		if !strings.Contains(envJoined, want) {
			t.Fatalf("expected extraEnv to include %q, got %v", want, extraEnv)
		}
	}
	// 若用户项目目录位于 $HOME/.cache 下，不应把 .cache 再作为可写祖先目录覆盖进去（且 proj 仍在最后只读绑定）。
	userHome, err := os.UserHomeDir()
	if err == nil && userHome != "" {
		if isSameOrAncestor(userHome, filepath.Join(userHome, "sub")) != true {
			t.Fatal("expected userHome to be ancestor of sub")
		}
		if isSameOrAncestor(filepath.Join(userHome, "a"), filepath.Join(userHome, "ab")) {
			t.Fatal("sibling prefix must not match as ancestor")
		}
	}
}

func TestNeedsExternalReadOnlySandbox(t *testing.T) {
	if !needsExternalReadOnlySandbox("codebuddy", defaults.AgentTemplate{Runtime: "acp", Transport: "acp"}) {
		t.Fatal("codebuddy must use external bwrap sandbox")
	}
	if !needsExternalReadOnlySandbox("zcode-cli", defaults.AgentTemplate{Runtime: "acp", Transport: "acp"}) {
		t.Fatal("zcode-cli must use external bwrap sandbox")
	}
	if needsExternalReadOnlySandbox("dsh", defaults.AgentTemplate{Runtime: "dsh", Transport: "acp"}) {
		t.Fatal("dsh has native read-only sandbox")
	}
	if needsExternalReadOnlySandbox("agy-cli", defaults.AgentTemplate{Runtime: "agy", Transport: "acp"}) {
		t.Fatal("agy-cli has native --sandbox")
	}
	if needsExternalReadOnlySandbox("codex-cli", defaults.AgentTemplate{Runtime: "codex"}) {
		t.Fatal("codex-cli has native --sandbox read-only")
	}
}

func TestACPPermissionBwrapModeAndFallback(t *testing.T) {
	// bwrap 模式：允许 for 循环 / python3 / uv 等复杂只读脚本，但仍拦截写工具与高危命令。
	bwrapState := &acpSessionState{
		sessionID:     "sess-bw",
		readOnly:      true,
		bwrapReadOnly: true,
		permissionCh:  make(chan struct{}, 1),
	}
	allowCases := []struct {
		name string
		req  string
	}{
		{"for loop", `{"sessionId":"sess-bw","toolCall":{"kind":"execute","rawInput":{"command":"for f in *.txt; do cat \"$f\"; done"}},"options":[{"optionId":"ok","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`},
		{"python3 script", `{"sessionId":"sess-bw","toolCall":{"kind":"execute","rawInput":{"command":"python3 -c 'print(1+1)'"}},"options":[{"optionId":"ok","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`},
		{"uv check", `{"sessionId":"sess-bw","toolCall":{"kind":"execute","rawInput":{"command":"uv --directory backend run pytest -q"}},"options":[{"optionId":"ok","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`},
		{"read-only openspec", `{"sessionId":"sess-bw","toolCall":{"kind":"other","rawInput":{"action":"validate"},"_meta":{"toolName":"dist_openspec"}},"options":[{"optionId":"ok","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`},
	}
	for _, tc := range allowCases {
		res := bwrapState.permission(json.RawMessage(tc.req))
		if got := res["outcome"].(map[string]string)["optionId"]; got != "ok" {
			t.Fatalf("bwrap mode %s expected allow_once, got %+v", tc.name, res)
		}
	}
	denyCases := []struct {
		name string
		req  string
	}{
		{"edit kind", `{"sessionId":"sess-bw","toolCall":{"kind":"edit","title":"edit file"},"options":[{"optionId":"ok","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`},
		{"write tool name", `{"sessionId":"sess-bw","toolCall":{"kind":"other","_meta":{"codebuddy.ai/toolName":"WriteFile"}},"options":[{"optionId":"ok","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`},
		{"openspec archive", `{"sessionId":"sess-bw","toolCall":{"kind":"other","rawInput":{"action":"archive"},"_meta":{"toolName":"dist_openspec"}},"options":[{"optionId":"ok","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`},
		{"git push", `{"sessionId":"sess-bw","toolCall":{"kind":"execute","rawInput":{"command":"git push origin main"}},"options":[{"optionId":"ok","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`},
		{"sudo", `{"sessionId":"sess-bw","toolCall":{"kind":"execute","rawInput":{"command":"sudo ls"}},"options":[{"optionId":"ok","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`},
	}
	for _, tc := range denyCases {
		s := &acpSessionState{sessionID: "sess-bw", readOnly: true, bwrapReadOnly: true, permissionCh: make(chan struct{}, 1)}
		res := s.permission(json.RawMessage(tc.req))
		if got := res["outcome"].(map[string]string)["optionId"]; got != "no" {
			t.Fatalf("bwrap mode %s expected reject_once, got %+v", tc.name, res)
		}
	}

	// 回退模式（bwrapReadOnly=false）：for 循环仍走静态白名单被拒。
	fbState := &acpSessionState{sessionID: "sess-fb", readOnly: true, bwrapReadOnly: false, permissionCh: make(chan struct{}, 1)}
	res := fbState.permission(json.RawMessage(`{"sessionId":"sess-fb","toolCall":{"kind":"execute","rawInput":{"command":"for f in *.txt; do cat \"$f\"; done"}},"options":[{"optionId":"ok","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`))
	if got := res["outcome"].(map[string]string)["optionId"]; got != "no" {
		t.Fatalf("fallback whitelist mode must reject for loop, got %+v", res)
	}
}

func TestBwrapKernelReadOnlyEnforcement(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	ok, bwrapPath := probeBwrapBinary(context.Background())
	if !ok {
		t.Skip("bwrap unavailable or unprivileged userns disabled")
	}
	home := t.TempDir()
	proj := t.TempDir()
	sentinel := filepath.Join(proj, "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("original\n"), 0644); err != nil {
		t.Fatal(err)
	}
	readCmd, env := buildBwrapReadOnlyCmd(bwrapPath, []string{"sh", "-c", `for f in sentinel.txt; do cat "$f"; done`}, proj, home, "dsp-k-ro")
	c := exec.Command(readCmd[0], readCmd[1:]...)
	c.Dir = proj
	c.Env = appendEnvIfAbsent(os.Environ(), env)
	out, err := c.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "original" {
		t.Fatalf("expected bwrap for-loop read to succeed, err=%v out=%q", err, string(out))
	}

	writeCmd, _ := buildBwrapReadOnlyCmd(bwrapPath, []string{"sh", "-c", "echo hack > sentinel.txt"}, proj, home, "dsp-k-ro")
	wc := exec.Command(writeCmd[0], writeCmd[1:]...)
	wc.Dir = proj
	wout, werr := wc.CombinedOutput()
	if werr == nil {
		t.Fatalf("expected bwrap write into projectDir to fail, out=%q", string(wout))
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "original\n" {
		t.Fatalf("sentinel file was modified: %q err=%v", string(got), err)
	}
}
