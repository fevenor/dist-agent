package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"dist-agent/internal/control"
	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"dist-agent/internal/tray"
	"dist-agent/internal/worker"
)

// Version 固定为 dev；仅人工正式发布时通过 -ldflags 注入。
var Version = "dev"

func main() {
	args, handled, e := prepareLaunch(os.Args[1:])
	if e == nil && !handled {
		e = run(args)
	}
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		reportLaunchError(e)
		os.Exit(1)
	}
}
func run(args []string) error {
	if len(args) == 0 {
		return errors.New("Usage: dist-agent <control|worker|upgrade|sync|version> [flags]")
	}
	if args[0] == "version" {
		fmt.Printf("dist-agent version=%s protocol_version=%d\n", Version, protocol.ProtocolVersion)
		return nil
	}
	if args[0] == "_run" {
		f := flag.NewFlagSet("_run", flag.ContinueOnError)
		home := f.String("home", defaults.Home(), "运行目录")
		id := f.String("id", "", "任务标识")
		if e := f.Parse(args[1:]); e != nil {
			return e
		}
		return worker.ExecuteRun(*home, *id)
	}
	if args[0] == "sync" || args[0] == "upgrade" {
		return localAction(args)
	}
	if args[0] != "control" && args[0] != "worker" {
		return errors.New("未知命令: " + args[0])
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	home := f.String("home", defaults.Home(), "dist-agent 运行目录")
	config := f.String("config", "", "配置文件")
	withTray := f.Bool("tray", false, "启用桌面托盘与剪贴板")
	headless := f.Bool("headless", false, "无头运行")
	managedBy := f.String("managed-by", "", "进程托管来源（如 systemd、plugin-fallback）")
	if e := f.Parse(args[1:]); e != nil {
		return e
	}
	if args[0] == "control" && *managedBy == "" && os.Getenv("INVOCATION_ID") != "" && os.Getenv("SYSTEMD_EXEC_PID") == strconv.Itoa(os.Getpid()) {
		*managedBy = "systemd"
	}
	if *withTray && *headless {
		return errors.New("--tray 和 --headless 不能同时使用")
	}
	if *withTray && !tray.Available() {
		return errors.New("此二进制为 headless 构建")
	}
	*home = defaults.Expand(*home)
	if *config == "" {
		*config = filepath.Join(*home, args[0]+".yaml")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var w *worker.Worker
	var start func(context.Context) error
	if args[0] == "worker" {
		cfg, e := defaults.LoadWorker(*config)
		if e != nil {
			return e
		}
		w, e = worker.New(*home, cfg, Version, *withTray)
		if e != nil {
			return e
		}
		w.ConfigPath = *config
		start = w.Run
	} else {
		cfg, e := defaults.LoadControl(*config)
		if e != nil {
			return e
		}
		c, e := control.New(*home, cfg, Version)
		if c != nil {
			c.ConfigPath = *config
			c.ManagedBy = *managedBy
			c.WithTray = *withTray
			c.SetShutdown(cancel)
		}
		if e != nil {
			return e
		}
		// 主控本机工作机与远端 worker 走同一套桌面应用探测与模型复用逻辑；可选的 control-local/worker.yaml 只提供
		// cua_enabled / disabled_harnesses / overrides / max_code_processes，身份、鉴权、监听地址与项目根目录由主控强制指定。
		local, e := defaults.LoadControlLocalWorker(filepath.Join(*home, "control-local", "worker.yaml"))
		if e != nil {
			return e
		}
		local.HostID, local.AuthToken, local.HTTPListen, local.ProjectsRoot = "control-local", cfg.AuthToken, "127.0.0.1:7710", cfg.ProjectsRoot
		w, e = worker.New(filepath.Join(*home, "control-local"), local, Version, *withTray)
		if e != nil {
			return e
		}
		c.Local = w
		start = c.Run
	}
	var restart atomic.Bool
	w.Restart = func() error { restart.Store(true); cancel(); return nil }
	finish := func(err error) error {
		if err != nil || !restart.Load() {
			return err
		}
		// 服务管理器负责 Unix 重启；Windows 在旧监听器关闭后再启动新版。
		if runtime.GOOS == "windows" {
			exe, e := os.Executable()
			if e != nil {
				return e
			}
			cmd := exec.Command(exe, os.Args[1:]...)
			cmd.Env = os.Environ()
			if e = cmd.Start(); e != nil {
				return e
			}
			return cmd.Process.Release()
		}
		return nil
	}

	if runtime.GOOS == "windows" {
		if exe, e := os.Executable(); e == nil {
			_ = os.Remove(exe + ".old")
		}
	}
	if runtime.GOOS == "darwin" {
		if exe, e := os.Executable(); e == nil {
			if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
				exe = resolved
			}
			if changed, ierr := tray.EnsureDarwinAppIcon(exe); ierr != nil {
				fmt.Fprintf(os.Stderr, "补齐 macOS 应用图标失败（不影响运行）: %v\n", ierr)
			} else if changed {
				appDir := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
				if filepath.Base(filepath.Dir(exe)) == "MacOS" && filepath.Base(filepath.Dir(filepath.Dir(exe))) == "Contents" && strings.HasSuffix(appDir, ".app") {
					if out, serr := exec.Command("codesign", "--force", "--deep", "--sign", "-", appDir).CombinedOutput(); serr != nil {
						fmt.Fprintf(os.Stderr, "补齐图标后重签 macOS 应用失败（不影响运行）: %v %s\n", serr, strings.TrimSpace(string(out)))
					}
				}
			}
		}
	}
	if !*withTray {
		return finish(start(ctx))
	}
	startup, e := tray.NewStartup(args[0], *home, *config)
	if e != nil {
		return e
	}
	errs := make(chan error, 1)
	e = tray.Run(ctx, tray.Options{Startup: startup, LogDir: filepath.Join(w.Home, "logs"), Quit: cancel, Pause: w.Pause, Status: func() (string, string, bool) {
		h := w.Hello()
		state := "online"
		label := "空闲在线"
		if !w.Connected() {
			return "与主控断联", "unreachable", w.Paused()
		}
		for _, r := range h.ActiveRuns {
			if protocol.DeriveTaskState(protocol.HostOnline, r.Facts, r.LastEvent) == protocol.StateRunning {
				state = "busy"
				label = "运行中 (" + r.ProjectID + ")"
				break
			}
		}
		return label, state, w.Paused()
	}}, func(clip tray.Clipboard) {
		w.ClipboardRead = clip.Read
		w.ClipboardWrite = clip.Write
		go func() { e := start(ctx); errs <- e; cancel() }()
	})
	cancel()
	if e != nil {
		return e
	}
	select {
	case e := <-errs:
		return finish(e)
	case <-time.After(5 * time.Second):
		return nil
	}
}
func localAction(args []string) error {
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	host := f.String("host", "", "目标主机")
	_ = f.Bool("all", false, "所有在线主机")
	version := f.String("version", "", "升级版本")
	api := f.String("api", "http://127.0.0.1:7701", "主控本机 API")
	if e := f.Parse(args[1:]); e != nil {
		return e
	}
	b, _ := json.Marshal(map[string]string{"host_id": *host, "version": *version})
	client := http.Client{Timeout: 5 * time.Minute}
	if args[0] == "upgrade" {
		client.Timeout = 0
	} // 服务端逐机限制下载、排水和替换时间。
	resp, e := client.Post(strings.TrimRight(*api, "/")+"/local/"+args[0], "application/json", bytes.NewReader(b))
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	out, e := io.ReadAll(resp.Body)
	if e != nil {
		return e
	}
	fmt.Println(string(out))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
