//go:build windows && !headless

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type setupForm struct {
	hostID, address, token, message string
	config                          string
	saved                           bool
	start                           func() error
	close                           func()
}

func (s *setupForm) submit() {
	if !s.saved {
		data, err := setupConfig(s.hostID, s.address, s.token)
		if err == nil {
			err = saveSetupConfig(s.config, data)
		}
		if err != nil {
			s.message = err.Error()
			return
		}
		s.saved = true
	}
	if err := s.start(); err != nil {
		s.message = "配置已保存，但启动失败：" + err.Error()
		return
	}
	s.close()
}

func (s *setupForm) view(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Fill().Padding(24).Gap(14).Children(func() {
		ui.Text(c, "连接主控").FontSize(24).Bold()
		ui.Text(c, "填写连接信息，在此电脑启动工作机。").TextColor(t.TextMuted)
		ui.Form(c, func() {
			ui.Field(c, "主控地址", func() {
				ui.TextInput(c.Key("address"), &s.address).Label("主控地址").Placeholder("192.168.1.10:7700").Disabled(s.saved)
			})
			ui.Field(c, "局域网 Token", func() {
				ui.TextInput(c.Key("token"), &s.token).Label("局域网 Token").Password().Placeholder("由主控提供").Disabled(s.saved)
			})
			ui.Field(c, "主机标识", func() {
				ui.TextInput(c.Key("host"), &s.hostID).Label("主机标识").Disabled(s.saved)
			}).Description("用于在主控中区分这台电脑，可按需修改。")
		})
		ui.Text(c, "配置将保存在程序同目录的 worker.yaml。").FontSize(12).TextColor(t.TextMuted)
		if s.message != "" {
			ui.Text(c, s.message).TextColor(t.Danger)
		}
		ui.Spacer(c)
		ui.Row(c).Gap(10).Children(func() {
			ui.Spacer(c)
			if ui.Button(c, "取消").Clicked() {
				s.close()
			}
			label := "保存并启动"
			if s.saved {
				label = "启动"
			}
			if ui.PrimaryButton(c, label).Clicked() {
				s.submit()
			}
		})
	})
}

func runPortableSetup(executable string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hostname, _ := os.Hostname()
	s := &setupForm{hostID: defaultHostID(hostname), config: filepath.Join(filepath.Dir(executable), "worker.yaml"), close: mygo.App.Quit}
	// 配置窗只在首次启动存在。保存后交给同一 EXE，托盘仍沿用原来的生命周期。
	s.start = func() error {
		cmd := exec.Command(executable)
		cmd.Dir = filepath.Dir(executable)
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	}
	mygo.App.OnReady(func() {
		mygo.NewWindow(mygo.WindowOptions{Title: "dist-agent · 首次配置", Width: 560, Height: 470, DisableResize: true, Content: ui.View(s.view)})
	})
	return mygo.App.Run()
}
