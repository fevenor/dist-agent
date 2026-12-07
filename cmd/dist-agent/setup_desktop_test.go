//go:build windows && !headless

package main

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSetupFormValidationSaveAndCancel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.yaml")
	started, closed := false, false
	s := &setupForm{config: path, hostID: "win-pc", start: func() error { started = true; return nil }, close: func() { closed = true }}
	tt := ui.NewTester(s.view, 560, 440)
	if path := os.Getenv("DIST_AGENT_SETUP_PREVIEW"); path != "" {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		err = png.Encode(f, tt.Image())
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := tt.Click("保存并启动"); err != nil {
		t.Fatal(err)
	}
	if s.message == "" || started || closed {
		t.Fatal("empty form accepted")
	}
	for _, field := range []struct{ name, value string }{{"主控地址", "192.168.1.10:7700"}, {"局域网 Token", "test-token"}} {
		if err := tt.Click(field.name); err != nil {
			t.Fatal(err)
		}
		tt.Type(field.value)
	}
	if a, ok := tt.AccessByRole(ui.RoleTextField, "局域网 Token"); !ok || !a.Password {
		t.Fatal("token is not masked")
	}
	if err := tt.Click("保存并启动"); err != nil {
		t.Fatal(err)
	}
	if !started || !closed {
		t.Fatal("did not launch", s.message)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}

	path = filepath.Join(t.TempDir(), "worker.yaml")
	closed = false
	s = &setupForm{config: path, close: func() { closed = true }}
	tt = ui.NewTester(s.view, 560, 470)
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if !closed {
		t.Fatal("cancel ignored")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("cancel wrote config")
	}
}
