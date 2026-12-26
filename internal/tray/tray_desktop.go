//go:build !headless

package tray

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"

	"dist-agent/assets"
)

func Available() bool { return true }
func icon(state string) []byte {
	if data, err := RenderTrayPNG(assets.LogoPNG, state); err == nil {
		return data
	}
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	blue := color.RGBA{37, 99, 235, 255}
	dot := func(cx, cy, r int, c color.RGBA) {
		for y := cy - r; y <= cy+r; y++ {
			for x := cx - r; x <= cx+r; x++ {
				if (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r {
					img.SetRGBA(x, y, c)
				}
			}
		}
	}
	for i := 0; i < 20; i++ {
		dot(16-i/2, 6+i, 1, blue)
		dot(16+i/2, 6+i, 1, blue)
		dot(6+i, 25, 1, blue)
	}
	dot(16, 6, 3, blue)
	dot(6, 25, 3, blue)
	dot(26, 25, 3, blue)
	dot(16, 16, 3, color.RGBA{56, 189, 248, 255})
	badge := color.RGBA{34, 197, 94, 255}
	switch state {
	case "busy":
		badge = color.RGBA{37, 99, 235, 255}
	case "paused":
		badge = color.RGBA{234, 179, 8, 255}
	case "unreachable":
		badge = color.RGBA{239, 68, 68, 255}
	}
	dot(27, 6, 4, badge)
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}
func Run(ctx context.Context, o Options, ready func(Clipboard)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	var startup error
	mygo.App.OnReady(func() {
		status := &mygo.MenuItem{Label: "状态：正在连接", Disabled: true}
		pause := &mygo.MenuItem{Label: "暂停 CUA / 人工接管", Type: mygo.MenuItemCheckbox, Click: func(item *mygo.MenuItem, _ *mygo.Window) {
			if e := o.Pause(item.IsChecked()); e != nil {
				log.Print(e)
				item.SetChecked(!item.IsChecked())
			}
		}}
		startupItem := &mygo.MenuItem{Label: "登录时自动启动", Type: mygo.MenuItemCheckbox, Disabled: true, ToolTip: "仅影响后续登录；不停止当前任务"}
		var startupBusy atomic.Bool
		refreshStartup := func() {
			if o.Startup == nil {
				startupItem.SetLabel("登录时自动启动（不可用）")
				return
			}
			if !startupBusy.CompareAndSwap(false, true) {
				return
			}
			startupItem.SetEnabled(false)
			go func() {
				enabled, err := o.Startup.Enabled()
				if err != nil {
					log.Print(err)
				}
				mygo.RunOnMain(func() {
					startupItem.SetChecked(enabled)
					if err != nil {
						startupItem.SetLabel("登录时自动启动（状态读取失败）")
					} else {
						startupItem.SetLabel("登录时自动启动")
					}
					startupBusy.Store(false)
					startupItem.SetEnabled(true)
				})
			}()
		}
		startupItem.Click = func(item *mygo.MenuItem, _ *mygo.Window) {
			requested := item.IsChecked()
			if o.Startup == nil || !startupBusy.CompareAndSwap(false, true) {
				return
			}
			item.SetEnabled(false)
			go func() {
				err := o.Startup.SetEnabled(requested)
				actual, statusErr := o.Startup.Enabled()
				if err == nil {
					err = statusErr
				}
				if err == nil && actual != requested {
					err = fmt.Errorf("系统自启状态未按请求更新，请检查系统登录项设置")
				}
				mygo.RunOnMain(func() {
					item.SetChecked(actual)
					startupBusy.Store(false)
					item.SetEnabled(true)
					if err != nil {
						item.SetLabel("登录时自动启动（设置失败）")
					} else {
						item.SetLabel("登录时自动启动")
					}
				})
				if err != nil {
					log.Print(err)
					_, _ = mygo.Dialog.Message(mygo.MessageOptions{Title: "dist-agent", Message: "自动启动设置未成功", Detail: err.Error()})
				}
			}()
		}
		refreshStartup()
		menu := mygo.NewMenu([]*mygo.MenuItem{status, pause, startupItem, {Label: "打开日志目录", Click: func(_ *mygo.MenuItem, _ *mygo.Window) { _ = mygo.Shell.OpenPath(o.LogDir) }}, {Label: "退出 dist-agent", Click: func(_ *mygo.MenuItem, _ *mygo.Window) { o.Quit(); mygo.App.Quit() }}})
		tray, e := mygo.NewTray(mygo.TrayOptions{ID: "dist-agent", Icon: icon("online"), ToolTip: "dist-agent", Menu: menu})
		if e != nil {
			startup = e
			mygo.App.Quit()
			return
		}
		ready(Clipboard{Read: func() (string, error) { b, e := mygo.Clipboard.ReadFormat(transfer.Text); return string(b), e }, Write: func(text string) error { return mygo.Clipboard.Write(transfer.TextData(text)) }})
		go func() {
			t := time.NewTicker(2 * time.Second)
			defer t.Stop()
			last := ""
			startupCheck := time.Now()
			for {
				select {
				case <-ctx.Done():
					mygo.App.Quit()
					return
				case <-t.C:
					if time.Since(startupCheck) >= 30*time.Second {
						refreshStartup()
						startupCheck = time.Now()
					}
					label, state, paused := o.Status()
					if paused {
						state = "paused"
					}
					mygo.RunOnMain(func() {
						status.SetLabel("状态：" + label)
						pause.SetChecked(paused)
						tray.SetToolTip(label)
						if state != last {
							_ = tray.SetIcon(icon(state), false)
							last = state
						}
					})
				}
			}
		}()
	})
	e := mygo.App.Run()
	if startup != nil {
		return startup
	}
	return e
}
