//go:build linux

package tray

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureStartup(t *testing.T) *Startup {
	t.Helper()
	home := t.TempDir()
	return &Startup{Mode: "worker", Executable: filepath.Join(home, "Portable tools", "dist-agent"), Args: []string{"worker", "--tray", "--config", filepath.Join(home, "配置 目录", "worker.yaml")}, Directory: filepath.Join(home, "Portable tools"), home: home, configHome: filepath.Join(home, ".config"), run: func(string, ...string) ([]byte, error) {
		t.Fatal("XDG path must not call service commands")
		return nil, nil
	}}
}
func TestDesktopStartupRoundtrip(t *testing.T) {
	s := fixtureStartup(t)
	enabled, e := s.Enabled()
	if e != nil || enabled {
		t.Fatal(enabled, e)
	}
	if e = s.SetEnabled(true); e != nil {
		t.Fatal(e)
	}
	enabled, e = s.Enabled()
	if e != nil || !enabled {
		t.Fatal(enabled, e)
	}
	raw, e := os.ReadFile(s.desktopPath())
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(raw), `Exec="`+s.Executable+`" "worker" "--tray"`) || !strings.Contains(string(raw), "配置 目录") {
		t.Fatal(string(raw))
	}
	first := string(raw)
	if e = s.SetEnabled(true); e != nil {
		t.Fatal(e)
	}
	raw, _ = os.ReadFile(s.desktopPath())
	if string(raw) != first {
		t.Fatal("重复启用改变条目")
	}
	if e = s.SetEnabled(false); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(s.desktopPath()); !errors.Is(e, os.ErrNotExist) {
		t.Fatal(e)
	}
	if e = s.SetEnabled(false); e != nil {
		t.Fatal(e)
	}
}
func TestDesktopDoesNotReplaceForeignEntry(t *testing.T) {
	s := fixtureStartup(t)
	_ = os.MkdirAll(filepath.Dir(s.desktopPath()), 0700)
	original := []byte("[Desktop Entry]\nType=Application\nExec=other-app\n")
	_ = os.WriteFile(s.desktopPath(), original, 0600)
	if e := s.SetEnabled(true); e == nil {
		t.Fatal("overwrote foreign entry")
	}
	if e := s.SetEnabled(false); e == nil {
		t.Fatal("removed foreign entry")
	}
	b, _ := os.ReadFile(s.desktopPath())
	if string(b) != string(original) {
		t.Fatal("foreign entry changed")
	}
}
func TestExistingSystemdToggleDoesNotStopOrCreateDesktopEntry(t *testing.T) {
	s := fixtureStartup(t)
	path := filepath.Join(s.configHome, "systemd/user/dist-agent.service")
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	before := []byte("[Service]\nExecStart=\"" + s.Executable + "\" worker --tray --config /preserve.yaml\n[Install]\nWantedBy=default.target\n")
	_ = os.WriteFile(path, before, 0600)
	enabled := true
	calls := []string{}
	s.run = func(name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if name != "systemctl" || len(args) != 3 || args[0] != "--user" || args[2] != "dist-agent.service" {
			t.Fatal(name, args)
		}
		switch args[1] {
		case "is-enabled":
			if enabled {
				return []byte("enabled\n"), nil
			}
			return []byte("disabled\n"), errors.New("exit 1")
		case "enable":
			enabled = true
		case "disable":
			enabled = false
		default:
			t.Fatalf("unexpected live-process command: %v", args)
		}
		return nil, nil
	}
	got, e := s.Enabled()
	if e != nil || !got {
		t.Fatal(got, e)
	}
	if e = s.SetEnabled(false); e != nil {
		t.Fatal(e)
	}
	got, e = s.Enabled()
	if e != nil || got {
		t.Fatal(got, e)
	}
	if e = s.SetEnabled(true); e != nil {
		t.Fatal(e)
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != string(before) {
		t.Fatal("service config changed")
	}
	if _, e = os.Stat(s.desktopPath()); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("extra XDG startup entry")
	}
	for _, c := range calls {
		if strings.Contains(c, "--now") || strings.Contains(c, "stop") || strings.Contains(c, "restart") {
			t.Fatal(c)
		}
	}
}
func TestStartupArgumentsRemainAbsolute(t *testing.T) {
	s, e := NewStartup("worker", "runtime", "worker.yaml")
	if e != nil {
		t.Fatal(e)
	}
	if !filepath.IsAbs(s.Args[3]) || !filepath.IsAbs(s.Args[5]) {
		t.Fatal(s.Args)
	}
	if _, e = NewStartup("upgrade", "runtime", "worker.yaml"); e == nil {
		t.Fatal("accepted non daemon mode")
	}
}
func TestDesktopExecEscapesFieldCodesAndShellCharacters(t *testing.T) {
	encoded := desktopArg(`/tmp/50% "$\name`)
	if !strings.Contains(encoded, "50%%") {
		t.Fatal(encoded)
	}
	if strings.Contains(encoded, `%f`) {
		t.Fatal("untrusted desktop field code")
	}
}
