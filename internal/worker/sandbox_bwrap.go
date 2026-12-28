package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"dist-agent/internal/defaults"
)

var acpWriteToolNames = map[string]bool{
	"edit": true, "write": true, "multiedit": true, "notebookedit": true,
	"writefile": true, "writetofile": true, "createfile": true, "createtextfile": true,
	"deletefile": true, "removefile": true, "movefile": true, "renamefile": true,
	"editfile": true, "editblock": true, "replacecontent": true, "replacelines": true,
	"replacefilecontent": true, "multireplacefilecontent": true, "deletelines": true,
	"insertatline": true, "insertaftersymbol": true, "insertbeforesymbol": true,
	"replacesymbolbody": true, "renamesymbol": true, "applypatch": true,
	"strreplaceeditor": true, "createdirectory": true,
}

// probeBwrapBinary 在 Linux 上验证 bwrap 是否存在且当前环境允许非特权只读挂载。
func probeBwrapBinary(ctx context.Context) (bool, string) {
	if runtime.GOOS != "linux" {
		return false, ""
	}
	bwrapPath, err := exec.LookPath("bwrap")
	if err != nil || bwrapPath == "" {
		return false, ""
	}
	trueBin, err := exec.LookPath("true")
	if err != nil || trueBin == "" {
		trueBin = "/bin/true"
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, bwrapPath, "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--", trueBin)
	if err := cmd.Run(); err != nil {
		return false, ""
	}
	return true, bwrapPath
}

// needsExternalReadOnlySandbox 判断该 ACP 工具是否自身缺少 OS 级只读沙箱，需要外层 bwrap 保护。
func needsExternalReadOnlySandbox(harness string, template defaults.AgentTemplate) bool {
	if !isACPTransport(harness, template) {
		return false
	}
	switch agentRuntimeKind(harness, template) {
	case "dsh", "agy", "codex":
		return false
	default:
		return true
	}
}

// isSameOrAncestor 判断 candidate 是否等于 target 或为 target 的祖先目录。
func isSameOrAncestor(candidate, target string) bool {
	if candidate == "" || target == "" {
		return false
	}
	cleanCand := filepath.Clean(candidate)
	cleanTarget := filepath.Clean(target)
	rel, err := filepath.Rel(cleanCand, cleanTarget)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// buildBwrapReadOnlyCmd 生成「根只读 + 最小可写白名单 + 项目目录强制只读绑定」的 bwrap 启动参数与隔离缓存环境变量。
func buildBwrapReadOnlyCmd(bwrapPath string, args []string, projectDir, workerHome, dispatchID string) ([]string, []string) {
	runDir := filepath.Join(workerHome, "runtime", "runs", dispatchID)
	cacheDir := filepath.Join(runDir, "ro-cache")
	ruffCache := filepath.Join(cacheDir, "ruff")
	xdgCache := filepath.Join(cacheDir, "xdg")
	uvCache := filepath.Join(cacheDir, "uv")
	for _, d := range []string{runDir, ruffCache, xdgCache, uvCache} {
		_ = os.MkdirAll(d, 0700)
	}

	cleanProj := filepath.Clean(projectDir)
	realProj := ""
	if rp, err := filepath.EvalSymlinks(cleanProj); err == nil {
		realProj = filepath.Clean(rp)
	}

	wrapped := []string{
		bwrapPath,
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--die-with-parent",
		"--bind", "/tmp", "/tmp",
	}
	if info, err := os.Stat("/var/tmp"); err == nil && info.IsDir() {
		wrapped = append(wrapped, "--bind", "/var/tmp", "/var/tmp")
	}
	wrapped = append(wrapped, "--bind", runDir, runDir)

	// 仅挂回目标工具自身必需的用户态状态/缓存目录，且跳过等于项目目录或其祖先的路径。
	if userHome, err := os.UserHomeDir(); err == nil && userHome != "" {
		candidates := []string{
			".codebuddy", ".codebuddy.json",
			".zcode", ".z-cli",
			".config/codebuddy", ".config/zcode", ".config/z-cli",
			".local/state",
			".local/share/codebuddy", ".local/share/zcode", ".local/share/z-cli",
			".cache",
		}
		for _, rel := range candidates {
			p := filepath.Join(userHome, filepath.FromSlash(rel))
			if _, err := os.Stat(p); err != nil {
				continue
			}
			if isSameOrAncestor(p, cleanProj) || (realProj != "" && isSameOrAncestor(p, realProj)) {
				continue
			}
			wrapped = append(wrapped, "--bind", p, p)
		}
	}

	// 最后强制追加项目目录只读绑定，确保即使项目位于 /tmp 或其它可写目录下也在内核层绝对只读。
	wrapped = append(wrapped, "--ro-bind", cleanProj, cleanProj)
	if realProj != "" && realProj != cleanProj {
		wrapped = append(wrapped, "--ro-bind", realProj, realProj)
	}
	wrapped = append(wrapped, "--")
	wrapped = append(wrapped, args...)

	extraEnv := []string{
		"PYTHONDONTWRITEBYTECODE=1",
		"RUFF_CACHE_DIR=" + ruffCache,
		"XDG_CACHE_HOME=" + xdgCache,
		"UV_CACHE_DIR=" + uvCache,
	}
	return wrapped, extraEnv
}

// isWriteToolName 判断工具名是否属于显式写/改/删/移文件类工具（用于 bwrap 只读模式下的工具层双保险）。
func isWriteToolName(toolName string, rawInput map[string]any) bool {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if name == "" {
		return false
	}
	if strings.HasPrefix(name, "mcp__") {
		if idx := strings.LastIndex(name, "__"); idx >= 0 && idx+2 < len(name) {
			name = name[idx+2:]
		}
	}
	compact := strings.ReplaceAll(strings.ReplaceAll(name, "_", ""), "-", "")
	if acpWriteToolNames[compact] {
		return true
	}
	if name == "dist_openspec" {
		if action, ok := rawInput["action"].(string); ok {
			switch strings.ToLower(strings.TrimSpace(action)) {
			case "validate", "list", "show", "status":
				return false
			default:
				return true
			}
		}
		return true
	}
	return false
}

// appendEnvIfAbsent 仅当 env 中尚不存在同名键时追加，避免覆盖调用方显式配置。
func appendEnvIfAbsent(env []string, extras []string) []string {
	existing := make(map[string]bool, len(env))
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok {
			existing[k] = true
		}
	}
	for _, kv := range extras {
		if k, _, ok := strings.Cut(kv, "="); ok && !existing[k] {
			env = append(env, kv)
			existing[k] = true
		}
	}
	return env
}
