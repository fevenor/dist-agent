//go:build !windows

package worker

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if runtime.GOOS == "linux" {
		if b, e := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); e == nil {
			_, rest, ok := strings.Cut(string(b), ") ")
			if ok && (strings.HasPrefix(rest, "Z ") || strings.HasPrefix(rest, "X ")) {
				return false
			}
		}
	}
	e := syscall.Kill(pid, 0)
	return e == nil || errors.Is(e, syscall.EPERM)
}
func prepareCommand(c *exec.Cmd)    { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func killCommand(c *exec.Cmd) error { return stopCommand(c, 5*time.Second) }
func stopCommand(c *exec.Cmd, grace time.Duration) error {
	group := -c.Process.Pid
	if err := syscall.Kill(group, syscall.SIGTERM); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	if waitForExit(grace, func() bool { return errors.Is(syscall.Kill(group, 0), syscall.ESRCH) }) {
		return nil
	}
	return forceKillCommand(c)
}
func forceKillCommand(c *exec.Cmd) error {
	return syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
}
func launchRunner(exe, home, id string) error {
	args := []string{"_run", "--home", home, "--id", id}
	if os.Getenv("DIST_AGENT_DIRECT_RUNNER") != "1" {
		if runtime.GOOS == "linux" {
			if _, e := exec.LookPath("systemd-run"); e == nil && exec.Command("systemctl", "--user", "show-environment").Run() == nil {
				a := []string{"--user", "--quiet", "--collect", "--unit=dist-agent-" + id, "--property=KillMode=control-group"}
				for _, entry := range os.Environ() {
					name, _, _ := strings.Cut(entry, "=")
					switch name {
					case "INVOCATION_ID", "NOTIFY_SOCKET", "JOURNAL_STREAM", "LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES", "SYSTEMD_EXEC_PID":
						continue
					}
					a = append(a, "--setenv="+name)
				}
				a = append(a, "--", exe)
				a = append(a, args...)
				out, e := exec.Command("systemd-run", a...).CombinedOutput()
				if e != nil {
					return fmt.Errorf("systemd-run: %w: %s", e, out)
				}
				return nil
			}
		}
		if runtime.GOOS == "darwin" {
			a := append([]string{"submit", "-l", "com.dist-agent." + id, "--", exe}, args...)
			out, e := exec.Command("launchctl", a...).CombinedOutput()
			if e != nil {
				return fmt.Errorf("launchctl submit: %w: %s", e, out)
			}
			return nil
		}
	}
	c := exec.Command(exe, args...)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Env = os.Environ()
	if e := os.MkdirAll(filepath.Join(home, "logs", id), 0700); e != nil {
		return e
	}
	f, e := os.OpenFile(filepath.Join(home, "logs", id, "runner.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	c.Stdout = f
	c.Stderr = f
	if e = c.Start(); e != nil {
		return e
	}
	return c.Process.Release()
}
func diskFreeGB(path string) float64 {
	var s syscall.Statfs_t
	if syscall.Statfs(path, &s) != nil {
		return 0
	}
	return float64(s.Bavail) * float64(s.Bsize) / (1 << 30)
}
func processDescription(id string) string {
	if runtime.GOOS == "darwin" {
		return "com.dist-agent." + id
	}
	return "dist-agent-" + id + ".service"
}
