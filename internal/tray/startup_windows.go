//go:build windows

package tray

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

func hideStartupCommand(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

// 使用系统 WScript.Shell 维护 Startup .lnk；不写 Run 注册表，不安装任务或服务。
const shortcutScript = `$ErrorActionPreference='Stop'
$ProgressPreference='SilentlyContinue'
$spec=ConvertFrom-Json $env:DIST_AGENT_STARTUP_SPEC
$folder=[Environment]::GetFolderPath('Startup')
if ([string]::IsNullOrEmpty($folder)) {throw 'Current-user Startup folder unavailable'}
$path=Join-Path $folder ('dist-agent-'+$spec.mode+'.lnk')
$shell=New-Object -ComObject WScript.Shell
$exists=Test-Path -LiteralPath $path
if($exists){
 $link=$shell.CreateShortcut($path)
 if($link.Description -ne 'dist-agent managed login startup' -and ($link.TargetPath -ne $spec.executable -or $link.Arguments -ne $spec.arguments)){throw 'Startup shortcut is managed by another installation; left unchanged'}
}
if($spec.action -eq 'status'){
 $enabled=$exists -and $link.TargetPath -eq $spec.executable -and $link.Arguments -eq $spec.arguments
 Write-Output (@{enabled=[bool]$enabled}|ConvertTo-Json -Compress)
 exit
}
if($spec.action -eq 'disable'){
 if($exists){Remove-Item -LiteralPath $path}
 Write-Output '{"enabled":false}'
 exit
}
New-Item -ItemType Directory -Force -Path $folder|Out-Null
$temp=Join-Path $folder ('.dist-agent-'+[Guid]::NewGuid().ToString()+'.lnk')
try{
 $link=$shell.CreateShortcut($temp)
 $link.TargetPath=$spec.executable
 $link.Arguments=$spec.arguments
 $link.WorkingDirectory=$spec.directory
 $link.Description='dist-agent managed login startup'
 $link.IconLocation=$spec.executable+',0'
 $link.Save()
 Move-Item -LiteralPath $temp -Destination $path -Force
 $verify=$shell.CreateShortcut($path)
 if($verify.TargetPath -ne $spec.executable -or $verify.Arguments -ne $spec.arguments){throw 'Startup shortcut readback mismatch'}
 Write-Output '{"enabled":true}'
}finally{if(Test-Path -LiteralPath $temp){Remove-Item -LiteralPath $temp}}
`

func (s *Startup) shortcut(action string) (bool, error) {
	args := make([]string, len(s.Args))
	for i, a := range s.Args {
		args[i] = syscall.EscapeArg(a)
	}
	spec, e := json.Marshal(map[string]string{"action": action, "mode": s.Mode, "executable": s.Executable, "arguments": strings.Join(args, " "), "directory": s.Directory})
	if e != nil {
		return false, e
	}
	words := utf16.Encode([]rune(shortcutScript))
	raw := make([]byte, len(words)*2)
	for i, v := range words {
		binary.LittleEndian.PutUint16(raw[i*2:], v)
	}
	system := os.Getenv("SystemRoot")
	if system == "" {
		return false, fmt.Errorf("SystemRoot 不可用")
	}
	shell := filepath.Join(system, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(raw))
	hideStartupCommand(cmd)
	cmd.Env = append(os.Environ(), "DIST_AGENT_STARTUP_SPEC="+string(spec))
	out, e := cmd.Output()
	if e != nil {
		var exit *exec.ExitError
		var detail string
		if errors.As(e, &exit) {
			detail = strings.TrimSpace(string(exit.Stderr))
		}
		return false, fmt.Errorf("维护 Startup 快捷方式失败: %w: %s", e, detail)
	}
	var result struct {
		Enabled bool `json:"enabled"`
	}
	if e = json.Unmarshal(bytesWithoutBOM(out), &result); e != nil {
		return false, e
	}
	return result.Enabled, nil
}
func bytesWithoutBOM(b []byte) []byte {
	return []byte(strings.TrimPrefix(strings.TrimSpace(string(b)), "\ufeff"))
}
func (s *Startup) Enabled() (bool, error) { return s.shortcut("status") }
func (s *Startup) SetEnabled(enabled bool) error {
	action := "disable"
	if enabled {
		action = "enable"
	}
	_, e := s.shortcut(action)
	return e
}
