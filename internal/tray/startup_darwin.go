//go:build darwin

package tray

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func hideStartupCommand(c *exec.Cmd) {}
func (s *Startup) label() string     { return "com.dist-agent." + s.Mode }
func (s *Startup) launchPath() string {
	return filepath.Join(s.home, "Library", "LaunchAgents", s.label()+".plist")
}
func (s *Startup) checkLaunchAgent() (exists, disabled bool, err error) {
	if _, e := os.Stat(s.launchPath()); errors.Is(e, os.ErrNotExist) {
		return false, false, nil
	} else if e != nil {
		return false, false, e
	}
	b, e := s.run("/usr/bin/plutil", "-convert", "json", "-o", "-", s.launchPath())
	if e != nil {
		return false, false, e
	}
	var agent struct {
		Label            string
		ProgramArguments []string
		Disabled         bool
	}
	if e = json.Unmarshal(b, &agent); e != nil {
		return false, false, e
	}
	args := agent.ProgramArguments
	if agent.Label != s.label() || len(args) < 2 || !sameStartupExecutable(args[0], s.Executable) || args[1] != s.Mode {
		return false, false, errors.New("同名 LaunchAgent 不属于当前 dist-agent，未修改")
	}
	return true, agent.Disabled, nil
}
func (s *Startup) Enabled() (bool, error) {
	exists, disabled, e := s.checkLaunchAgent()
	if e != nil || !exists {
		return false, e
	}
	out, e := s.run("/bin/launchctl", "print-disabled", "gui/"+strconv.Itoa(os.Getuid()))
	if e != nil {
		return false, e
	}
	for _, line := range strings.Split(string(out), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), " => ")
		if ok && key == strconv.Quote(s.label()) {
			switch strings.TrimSpace(value) {
			case "true", "disabled":
				return false, nil
			case "false", "enabled":
				return true, nil
			default:
				return false, errors.New("无法识别 launchctl 登录项状态")
			}
		}
	}
	return !disabled, nil
}
func (s *Startup) SetEnabled(enabled bool) error {
	exists, _, e := s.checkLaunchAgent()
	if e != nil {
		return e
	}
	if !exists && !enabled {
		return nil
	}
	if !exists {
		if e = writeStartupFile(s.launchPath(), s.launchAgent()); e != nil {
			return e
		}
	}
	action := "disable"
	if enabled {
		action = "enable"
	}
	_, e = s.run("/bin/launchctl", action, "gui/"+strconv.Itoa(os.Getuid())+"/"+s.label())
	if e != nil && !exists {
		_ = os.Remove(s.launchPath())
	}
	return e
}
func plistString(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return "<string>" + b.String() + "</string>"
}
func (s *Startup) launchAgent() []byte {
	args := append([]string{s.Executable}, s.Args...)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict>`)
	b.WriteString("<key>Label</key>" + plistString(s.label()) + "<key>ProgramArguments</key><array>")
	for _, a := range args {
		b.WriteString(plistString(a))
	}
	b.WriteString("</array><key>WorkingDirectory</key>" + plistString(s.Directory))
	b.WriteString("<key>RunAtLoad</key><true/><key>KeepAlive</key><true/><key>ProcessType</key><string>Interactive</string><key>EnvironmentVariables</key><dict><key>PATH</key>" + plistString(os.Getenv("PATH")) + "</dict></dict></plist>\n")
	return []byte(b.String())
}
