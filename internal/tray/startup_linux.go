//go:build linux

package tray

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func hideStartupCommand(c *exec.Cmd) {}
func (s *Startup) unit() (string, bool, error) {
	name := "dist-agent.service"
	if s.Mode == "control" {
		name = "dist-agent-control.service"
	}
	path := filepath.Join(s.configHome, "systemd", "user", name)
	b, e := os.ReadFile(path)
	if errors.Is(e, os.ErrNotExist) {
		return name, false, nil
	}
	if e != nil {
		return name, false, e
	}
	// 仅接管 dist-agent 现有用户单元的启用状态，保留所有用户配置。
	expected := []string{s.Executable}
	if real, e := filepath.EvalSymlinks(s.Executable); e == nil {
		expected = append(expected, real)
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "ExecStart=") {
			continue
		}
		value := strings.TrimPrefix(line, "ExecStart=")
		value = strings.ReplaceAll(value, "%h", s.home)
		for _, exe := range expected {
			for _, prefix := range []string{exe + " ", `"` + exe + `" `} {
				if strings.HasPrefix(value, prefix) && strings.HasPrefix(strings.TrimPrefix(value, prefix), s.Mode+" ") {
					return name, true, nil
				}
			}
		}
	}
	return name, false, errors.New("同名 systemd 单元不属于当前 dist-agent，未修改")
}
func (s *Startup) desktopPath() string {
	return filepath.Join(s.configHome, "autostart", "dist-agent-"+s.Mode+".desktop")
}
func (s *Startup) Enabled() (bool, error) {
	name, unit, e := s.unit()
	if e != nil {
		return false, e
	}
	if unit {
		out, e := s.run("systemctl", "--user", "is-enabled", name)
		status := strings.TrimSpace(string(out))
		if status == "enabled" || status == "enabled-runtime" {
			return true, nil
		}
		if status == "disabled" || status == "static" || status == "indirect" {
			return false, nil
		}
		return false, e
	}
	b, e := os.ReadFile(s.desktopPath())
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if !strings.Contains(string(b), "X-Dist-Agent-Managed=true\n") {
		return false, errors.New("同名桌面启动项由用户或其他程序维护，未修改")
	}
	return !strings.Contains(string(b), "Hidden=true") && !strings.Contains(string(b), "X-GNOME-Autostart-enabled=false"), nil
}
func (s *Startup) SetEnabled(enabled bool) error {
	name, unit, e := s.unit()
	if e != nil {
		return e
	}
	if unit {
		if b, e := os.ReadFile(s.desktopPath()); e == nil {
			if !strings.Contains(string(b), "X-Dist-Agent-Managed=true\n") {
				return errors.New("存在同名自启条目，先核对以避免重复启动")
			}
			if e = os.Remove(s.desktopPath()); e != nil {
				return e
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		action := "disable"
		if enabled {
			action = "enable"
		}
		_, e = s.run("systemctl", "--user", action, name)
		return e
	}
	if _, e = s.Enabled(); e != nil {
		return e
	}
	if !enabled {
		e = os.Remove(s.desktopPath())
		if errors.Is(e, os.ErrNotExist) {
			return nil
		}
		return e
	}
	return writeStartupFile(s.desktopPath(), s.desktopEntry())
}
func desktopArg(s string) string {
	// Desktop Entry 的字符串转义与 Exec 参数转义为两层，% 使用 %% 表示字面量。
	s = strings.ReplaceAll(s, "%", "%%")
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", "$", `\$`).Replace(s)
	s = strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(s)
	return `"` + s + `"`
}
func desktopValue(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(s)
}
func (s *Startup) desktopEntry() []byte {
	args := append([]string{s.Executable}, s.Args...)
	for i := range args {
		args[i] = desktopArg(args[i])
	}
	return []byte("[Desktop Entry]\nType=Application\nName=dist-agent\nExec=" + strings.Join(args, " ") + "\nPath=" + desktopValue(s.Directory) + "\nTerminal=false\nX-GNOME-Autostart-enabled=true\nX-Dist-Agent-Managed=true\n")
}
