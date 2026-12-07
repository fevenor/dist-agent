//go:build darwin

package tray

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLaunchAgentTogglePreservesCurrentProcessAndArguments(t *testing.T) {
	home := t.TempDir()
	s := &Startup{Mode: "worker", Executable: "/Users/test/应用 & Tools/DistAgent.app/Contents/MacOS/dist-agent", Args: []string{"worker", "--tray", "--config", home + "/配置 & 测试.yaml"}, Directory: home, home: home}
	disabled := false
	var calls []string
	s.run = func(name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if name == "/usr/bin/plutil" {
			return exec.Command(name, args...).CombinedOutput()
		}
		switch args[0] {
		case "print-disabled":
			return []byte("disabled services = {\n\"com.dist-agent.worker\" => " + map[bool]string{true: "disabled", false: "enabled"}[disabled] + "\n}"), nil
		case "enable":
			disabled = false
		case "disable":
			disabled = true
		default:
			t.Fatal("unexpected process operation", args)
		}
		return nil, nil
	}
	if got, e := s.Enabled(); e != nil || got {
		t.Fatal(got, e)
	}
	if e := s.SetEnabled(true); e != nil {
		t.Fatal(e)
	}
	if _, e := exec.Command("/usr/bin/plutil", "-lint", s.launchPath()).CombinedOutput(); e != nil {
		t.Fatal(e)
	}
	before, _ := os.ReadFile(s.launchPath())
	if got, e := s.Enabled(); e != nil || !got {
		t.Fatal(got, e)
	}
	if e := s.SetEnabled(false); e != nil {
		t.Fatal(e)
	}
	if got, e := s.Enabled(); e != nil || got {
		t.Fatal(got, e)
	}
	after, _ := os.ReadFile(s.launchPath())
	if string(before) != string(after) {
		t.Fatal("disable rewrote launch config")
	}
	for _, c := range calls {
		if strings.Contains(c, "bootout") || strings.Contains(c, "bootstrap") || strings.Contains(c, "kickstart") {
			t.Fatal(c)
		}
	}
}
func TestForeignLaunchAgentIsPreserved(t *testing.T) {
	home := t.TempDir()
	s := &Startup{Mode: "worker", Executable: "/tmp/dist-agent", home: home, run: runStartupCommand}
	_ = os.MkdirAll(filepath.Dir(s.launchPath()), 0700)
	_ = os.WriteFile(s.launchPath(), []byte(`<?xml version="1.0"?><plist version="1.0"><dict><key>ProgramArguments</key><array><string>/tmp/other</string><string>worker</string></array></dict></plist>`), 0600)
	if e := s.SetEnabled(false); e == nil {
		t.Fatal("accepted another app")
	}
	if _, e := os.Stat(s.launchPath()); errors.Is(e, os.ErrNotExist) {
		t.Fatal("removed another app")
	}
}

func TestLaunchAgentStateOverrides(t *testing.T) {
	home := t.TempDir()
	s := &Startup{Mode: "worker", Executable: "/tmp/dist-agent", Args: []string{"worker", "--tray"}, Directory: home, home: home}
	if err := writeStartupFile(s.launchPath(), []byte(strings.Replace(string(s.launchAgent()), "</dict></plist>", "<key>Disabled</key><true/></dict></plist>", 1))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		state            string
		enabled, wantErr bool
	}{
		{"", false, false}, {"true", false, false}, {"disabled", false, false}, {"false", true, false}, {"enabled", true, false}, {"unexpected", false, true},
	} {
		t.Run(tc.state, func(t *testing.T) {
			s.run = func(name string, args ...string) ([]byte, error) {
				if name == "/usr/bin/plutil" {
					return exec.Command(name, args...).CombinedOutput()
				}
				if tc.state == "" {
					return []byte("disabled services = {}"), nil
				}
				return []byte("disabled services = {\n\"com.dist-agent.worker\" => " + tc.state + "\n}"), nil
			}
			got, err := s.Enabled()
			if got != tc.enabled || (err != nil) != tc.wantErr {
				t.Fatal(got, err)
			}
		})
	}
}
