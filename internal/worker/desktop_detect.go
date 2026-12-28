package worker

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

// 内置桌面应用（surface=desktop，由 cua-driver 驱动）及其同家族 CLI：
// 桌面应用自身不提供模型枚举接口，未显式配置模型清单时复用同家族 CLI 探测到的模型与思考档位。
type builtinDesktopApp struct {
	Name    string
	CLI     string
	Display string
}

var builtinDesktopApps = []builtinDesktopApp{
	{Name: "antigravity-app", CLI: "agy-cli", Display: "Antigravity"},
	{Name: "chatgpt-desktop", CLI: "codex-cli", Display: "ChatGPT"},
	{Name: "zcode-desktop", CLI: "zcode-cli", Display: "ZCode"},
}

// desktopCLIFamily 返回桌面应用对应的同家族 CLI 工具名（未内置的桌面应用返回空串）。
func desktopCLIFamily(desktopApp string) string {
	canon := defaults.CanonicalHarnessName(desktopApp)
	for _, app := range builtinDesktopApps {
		if app.Name == canon {
			return app.CLI
		}
	}
	return ""
}

// desktopAppLocator 描述单个桌面应用在各平台的安装特征：
// PATH 中的可执行名、Linux 的 .desktop 启动器、macOS 的 .bundle 名称，以及 Windows 的安装目录 / MSIX 包族前缀。
type desktopAppLocator struct {
	exe          string
	linuxDesktop string
	bundle       string
	winDirs      []string
	winPackages  string
}

var desktopAppLocators = map[string]desktopAppLocator{
	"antigravity-app": {exe: "antigravity", linuxDesktop: "antigravity.desktop", bundle: "Antigravity.app", winDirs: []string{"Antigravity"}},
	"chatgpt-desktop": {exe: "chatgpt", linuxDesktop: "chatgpt.desktop", bundle: "ChatGPT.app", winDirs: []string{"ChatGPT"}, winPackages: "OpenAI.ChatGPT-Desktop_"},
	"zcode-desktop":   {exe: "zcode", linuxDesktop: "zcode.desktop", bundle: "ZCode.app", winDirs: []string{"ZCode"}},
}

// appDetectionEnv 是桌面应用探测所依赖的环境快照；单测通过替换 goos / 目录 / 探测函数模拟未安装或其他平台。
type appDetectionEnv struct {
	goos         string
	home         string
	localAppData string
	programFiles string
	lookPath     func(string) (string, error)
	fileExists   func(string) bool
}

func currentAppDetectionEnv() appDetectionEnv {
	home, _ := os.UserHomeDir()
	return appDetectionEnv{
		goos:         runtime.GOOS,
		home:         home,
		localAppData: os.Getenv("LOCALAPPDATA"),
		programFiles: os.Getenv("ProgramFiles"),
		lookPath:     exec.LookPath,
		fileExists: func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		},
	}
}

// installed 判定桌面应用在本机是否已安装：PATH 里有可执行程序，或存在各平台约定的安装特征。
func (e appDetectionEnv) installed(loc desktopAppLocator) bool {
	if loc.exe != "" && e.lookPath != nil {
		if _, err := e.lookPath(loc.exe); err == nil {
			return true
		}
	}
	exists := func(paths ...string) bool {
		for _, p := range paths {
			if p != "" && e.fileExists(p) {
				return true
			}
		}
		return false
	}
	switch e.goos {
	case "linux":
		return exists(filepath.Join(e.home, ".local", "share", "applications", loc.linuxDesktop), filepath.Join("/usr", "share", "applications", loc.linuxDesktop))
	case "darwin":
		if exists(filepath.Join("/Applications", loc.bundle)) {
			return true
		}
		return e.home != "" && exists(filepath.Join(e.home, "Applications", loc.bundle))
	case "windows":
		for _, dir := range loc.winDirs {
			if exists(filepath.Join(e.localAppData, "Programs", dir), filepath.Join(e.programFiles, dir)) {
				return true
			}
		}
		if loc.winPackages != "" && e.localAppData != "" {
			if entries, err := os.ReadDir(filepath.Join(e.localAppData, "Packages")); err == nil {
				for _, entry := range entries {
					if strings.HasPrefix(entry.Name(), loc.winPackages) {
						return true
					}
				}
			}
		}
	}
	return false
}

// detectDesktopApp 探测内置桌面应用是否已安装；非内置名称返回 false（这类应用只认 overrides.desktop_apps 显式配置）。
func detectDesktopApp(app string, env appDetectionEnv) bool {
	loc, ok := desktopAppLocators[defaults.CanonicalHarnessName(app)]
	return ok && env.installed(loc)
}

// detectedDesktopApps 返回本机已安装且未被 disabled_harnesses 屏蔽、也未在 overrides.desktop_apps 显式配置的内置桌面应用。
// 返回的能力条目不带模型清单：worker 侧随后复用同家族 CLI 探测结果，主控侧再做跨机借用。
func (w *Worker) detectedDesktopApps(overrides map[string]defaults.DesktopAppSpec, env appDetectionEnv) []protocol.HarnessCapability {
	out := []protocol.HarnessCapability{}
	for _, app := range builtinDesktopApps {
		if _, explicit := overrides[app.Name]; explicit {
			continue
		}
		if w.isDisabledHarness(app.Name) {
			continue
		}
		if !detectDesktopApp(app.Name, env) {
			continue
		}
		out = append(out, protocol.HarnessCapability{Name: app.Name, Driver: "cua-desktop", Surface: "desktop", Available: true, Status: "available"})
	}
	return out
}

func cloneModels(in []protocol.ModelCapability) []protocol.ModelCapability {
	out := make([]protocol.ModelCapability, len(in))
	for i, m := range in {
		out[i] = m
		out[i].ReasoningLevels = append([]string(nil), m.ReasoningLevels...)
	}
	return out
}

// borrowDesktopModels 把同家族 CLI 已探测到的模型清单克隆到模型为空的桌面应用上；
// 桌面应用自身已上报或显式配置了 models 的条目绝不覆盖。
func borrowDesktopModels(list []protocol.HarnessCapability) {
	cloned := map[string][]protocol.ModelCapability{}
	for i := range list {
		if list[i].Surface == "desktop" || !list[i].Available || len(list[i].Models) == 0 {
			continue
		}
		if _, done := cloned[list[i].Name]; done {
			continue
		}
		cloned[list[i].Name] = cloneModels(list[i].Models)
	}
	for i := range list {
		if list[i].Surface != "desktop" || !list[i].Available || len(list[i].Models) > 0 {
			continue
		}
		cli := desktopCLIFamily(list[i].Name)
		if cli == "" || len(cloned[cli]) == 0 {
			continue
		}
		list[i].Models = cloneModels(cloned[cli])
	}
}
