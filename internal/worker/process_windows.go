//go:build windows

package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, e := syscall.OpenProcess(0x1000, false, uint32(pid))
	if e != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if syscall.GetExitCodeProcess(h, &code) != nil {
		return false
	}
	return code == 259
}
func prepareCommand(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000200, HideWindow: true}
}
func killCommand(c *exec.Cmd) error { return stopCommand(c, 2*time.Second) }
func stopCommand(c *exec.Cmd, grace time.Duration) error {
	pid := strconv.Itoa(c.Process.Pid)
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	_ = exec.CommandContext(ctx, "taskkill", "/T", "/PID", pid).Run()
	deadline, _ := ctx.Deadline()
	if waitForExit(time.Until(deadline), func() bool { return !processAlive(c.Process.Pid) }) {
		return nil
	}
	return forceKillCommand(c)
}
func forceKillCommand(c *exec.Cmd) error {
	return exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(c.Process.Pid)).Run()
}
func launchRunner(exe, home, id string) error {
	c := exec.Command(exe, "_run", "--home", home, "--id", id)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 | 0x00000200, HideWindow: true}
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
	p, e := syscall.UTF16PtrFromString(path)
	if e != nil {
		return 0
	}
	var available uint64
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")
	ok, _, _ := proc.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&available)), 0, 0)
	if ok == 0 {
		return 0
	}
	return float64(available) / (1 << 30)
}
func processDescription(id string) string { return "dist-agent-" + id }
