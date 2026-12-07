//go:build windows && !headless

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// Windows 便携版无参数启动时，以 EXE 所在目录定位配置和运行数据。
func prepareLaunch(args []string) ([]string, bool, error) {
	if len(args) != 0 {
		return args, false, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, false, err
	}
	if err = os.Chdir(filepath.Dir(exe)); err != nil {
		return nil, false, err
	}
	args, err = portableWorkerArgs(exe)
	if errors.Is(err, os.ErrNotExist) {
		return nil, true, runPortableSetup(exe)
	}
	return args, false, err
}

func portableWorkerArgs(exe string) ([]string, error) {
	dir := filepath.Dir(exe)
	config := filepath.Join(dir, "worker.yaml")
	info, err := os.Stat(config)
	if err != nil {
		return nil, fmt.Errorf("请将 worker.yaml 放在 dist-agent.exe 同一目录：%s：%w", config, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("配置路径不是普通文件：%s", config)
	}
	return []string{"worker", "--tray", "--home", filepath.Join(dir, "runtime"), "--config", config}, nil
}

func reportLaunchError(err error) {
	// 双击没有终端，启动失败必须可见；有参数的 CLI 保留标准错误输出。
	if len(os.Args) != 1 {
		return
	}
	title, _ := syscall.UTF16PtrFromString("dist-agent")
	message, _ := syscall.UTF16PtrFromString("启动失败\n\n" + err.Error())
	syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(message)), uintptr(unsafe.Pointer(title)), 0x10)
}
