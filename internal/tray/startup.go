package tray

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Startup 只维护当前用户的登录启动项，不启动或停止当前进程。
type Startup struct {
	Mode       string
	Executable string
	Args       []string
	Directory  string
	home       string
	configHome string
	run        func(string, ...string) ([]byte, error)
}

func NewStartup(mode, home, config string) (*Startup, error) {
	if mode != "control" && mode != "worker" {
		return nil, errors.New("自启仅支持 control / worker")
	}
	exe, e := os.Executable()
	if e != nil {
		return nil, e
	}
	directory, e := os.Getwd()
	if e != nil {
		return nil, e
	}
	userHome, e := os.UserHomeDir()
	if e != nil {
		return nil, e
	}
	home, e = filepath.Abs(home)
	if e != nil {
		return nil, e
	}
	config, e = filepath.Abs(config)
	if e != nil {
		return nil, e
	}
	configHome := os.Getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		configHome = filepath.Join(userHome, ".config")
	}
	return &Startup{Mode: mode, Executable: exe, Args: []string{mode, "--tray", "--home", home, "--config", config}, Directory: directory, home: userHome, configHome: configHome, run: runStartupCommand}, nil
}
func runStartupCommand(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	hideStartupCommand(cmd)
	out, e := cmd.CombinedOutput()
	if e != nil {
		return out, fmt.Errorf("%s: %w: %s", name, e, strings.TrimSpace(string(out)))
	}
	return out, nil
}
func sameStartupExecutable(a, b string) bool {
	if real, e := filepath.EvalSymlinks(a); e == nil {
		a = real
	}
	if real, e := filepath.EvalSymlinks(b); e == nil {
		b = real
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
func writeStartupFile(path string, data []byte) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".dist-agent-startup-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(data)
	}
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
