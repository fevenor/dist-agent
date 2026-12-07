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
	if runtime.GOOS == "windows" {
		if _, e = os.Stat(exe + ".old"); e == nil {
			return errors.New("上次升级 .old 尚未清理")
		}
		if e = os.Rename(exe, exe+".old"); e != nil {
			return e
		}
		if e = os.Rename(exe+".new", exe); e != nil {
			_ = os.Rename(exe+".old", exe)
			return e
		}
	} else {
		if e = os.Rename(exe+".new", exe); e != nil {
			return e
		}
	}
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
