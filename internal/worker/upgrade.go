package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type UpgradeRequest struct {
	Version     string `json:"version"`
	DownloadURL string `json:"download_url"`
	SHA256      string `json:"sha256"`
}

func (w *Worker) Upgrade(ctx context.Context, q UpgradeRequest) error {
	if q.Version == "" || q.SHA256 == "" {
		return errors.New("升级缺少 version 或 sha256")
	}
	w.mu.Lock()
	if w.draining {
		w.mu.Unlock()
		return errors.New("已有升级进行中")
	}
	w.draining = true
	w.mu.Unlock()
	success := false
	defer func() {
		if !success {
			w.mu.Lock()
			w.draining = false
			w.mu.Unlock()
		}
	}()
	b, e := w.download(ctx, q.DownloadURL, 256<<20)
	if e != nil {
		return e
	}
	if strings.TrimPrefix(digest(b), "sha256:") != strings.TrimPrefix(q.SHA256, "sha256:") {
		return errors.New("升级包 SHA-256 不匹配")
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	exe, e = filepath.EvalSymlinks(exe)
	if e != nil {
		return e
	}
	if e = AtomicWrite(exe+".new", b, 0755); e != nil {
		return e
	}
	defer os.Remove(exe + ".new")
	check, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, e := exec.CommandContext(check, exe+".new", "version").Output()
	if e != nil {
		return fmt.Errorf("新版二进制启动检查失败: %w", e)
	}
	if !strings.Contains(string(out), "version="+q.Version+" ") || !strings.Contains(string(out), "protocol_version=1") {
		return errors.New("升级包版本或协议不符")
	}
	resigned, e := replaceExecutable(ctx, exe, runtime.GOOS)
	if e != nil {
		return e
	}
	w.recordInstalledHashes(exe, q.SHA256, resigned)
	success = true
	go func() {
		time.Sleep(time.Second)
		if w.Restart != nil {
			if e := w.Restart(); e != nil {
				fmt.Fprintln(os.Stderr, e)
			}
		}
	}()
	return nil
}

func (w *Worker) recordInstalledHashes(exe, releaseSHA string, resigned bool) {
	releaseHash := shortHash8(releaseSHA)
	var signedHash string
	if resigned && releaseHash != "" {
		if signedBytes, err := os.ReadFile(exe); err == nil {
			signedHash = shortHash8(digest(signedBytes))
		}
	}
	w.mu.Lock()
	if resigned && signedHash != "" && releaseHash != "" {
		w.policy.InstalledReleaseHash = releaseHash
		w.policy.InstalledSignedHash = signedHash
	} else {
		w.policy.InstalledReleaseHash = ""
		w.policy.InstalledSignedHash = ""
	}
	_ = w.savePolicy()
	w.mu.Unlock()
}

func shortHash8(h string) string {
	h = strings.TrimPrefix(h, "sha256:")
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

var signDarwinBundle = resignDarwinBundle

func replaceExecutable(ctx context.Context, exe, goos string) (bool, error) {
	if goos == "windows" {
		_ = os.Remove(exe + ".old")
		if _, e := os.Stat(exe + ".old"); e == nil {
			return false, errors.New("上次升级 .old 尚未清理")
		}
		if e := os.Rename(exe, exe+".old"); e != nil {
			return false, e
		}
		if e := os.Rename(exe+".new", exe); e != nil {
			_ = os.Rename(exe+".old", exe)
			return false, e
		}
		return false, nil
	}
	if goos == "darwin" {
		if app := darwinAppBundle(exe); app != "" {
			prev, readErr := os.ReadFile(exe)
			if e := os.Rename(exe+".new", exe); e != nil {
				return false, e
			}
			if e := signDarwinBundle(ctx, app); e != nil {
				if readErr == nil {
					_ = AtomicWrite(exe, prev, 0755)
					_ = signDarwinBundle(ctx, app)
				}
				return false, e
			}
			return true, nil
		}
	}
	return false, os.Rename(exe+".new", exe)
}

func darwinAppBundle(exe string) string {
	macosDir := filepath.Dir(exe)
	contentsDir := filepath.Dir(macosDir)
	appDir := filepath.Dir(contentsDir)
	if filepath.Base(macosDir) != "MacOS" || filepath.Base(contentsDir) != "Contents" {
		return ""
	}
	base := filepath.Base(appDir)
	if !strings.HasSuffix(base, ".app") || base == ".app" {
		return ""
	}
	return appDir
}

func resignDarwinBundle(ctx context.Context, app string) error {
	codesign, err := exec.LookPath("codesign")
	if err != nil {
		codesign = "/usr/bin/codesign"
	}
	signCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(signCtx, codesign, "--force", "--deep", "--sign", "-", app).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			return fmt.Errorf("macOS 应用重签失败: %w", err)
		}
		return fmt.Errorf("macOS 应用重签失败: %w (%s)", err, msg)
	}
	return nil
}
