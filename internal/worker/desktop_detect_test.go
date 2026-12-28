package worker

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

// desktopEnvFixture 在临时目录里布置各平台的安装特征，并按指定 goos / PATH 可执行程序生成探测环境。
type desktopEnvFixture struct {
	home         string
	localAppData string
	programFiles string
}

func newDesktopEnvFixture(t *testing.T) desktopEnvFixture {
	t.Helper()
	f := desktopEnvFixture{home: t.TempDir()}
	f.localAppData = filepath.Join(f.home, "AppData", "Local")
	f.programFiles = filepath.Join(f.home, "Program Files")
	mkdir := func(parts ...string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(parts...), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// Linux：用户目录有 chatgpt.desktop，系统目录放 zcode.desktop（通过替换系统路径模拟）。
	mkdir(f.home, ".local", "share", "applications")
	if err := os.WriteFile(filepath.Join(f.home, ".local", "share", "applications", "chatgpt.desktop"), []byte("[Desktop Entry]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// macOS：用户应用目录有 ChatGPT.app；系统 /Applications 无法在测试里写入，用 PATH 里的 zcode 覆盖该场景。
	mkdir(f.home, "Applications", "ChatGPT.app")
	// Windows：ZCode 装在 %LOCALAPPDATA%\Programs，ChatGPT 是 MSIX 包。
	mkdir(f.localAppData, "Programs", "ZCode")
	mkdir(f.localAppData, "Packages", "OpenAI.ChatGPT-Desktop_1.2025.1.0_x64__abcdef")
	return f
}

func (f desktopEnvFixture) env(goos string, executables ...string) appDetectionEnv {
	set := map[string]bool{}
	for _, e := range executables {
		set[e] = true
	}
	return appDetectionEnv{
		goos:         goos,
		home:         f.home,
		localAppData: f.localAppData,
		programFiles: f.programFiles,
		lookPath: func(name string) (string, error) {
			if set[name] {
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
		fileExists: func(path string) bool {
			// 系统 /Applications 与 /usr/share/applications 在测试环境不可写，按同名特征映射到临时目录。
			switch path {
			case filepath.Join("/Applications", "Antigravity.app"):
				path = filepath.Join(f.programFiles, "Antigravity")
			case filepath.Join("/usr", "share", "applications", "zcode.desktop"):
				path = filepath.Join(f.localAppData, "Programs", "ZCode")
			}
			_, err := os.Stat(path)
			return err == nil
		},
	}
}

func TestDesktopAppDetectionPerPlatform(t *testing.T) {
	f := newDesktopEnvFixture(t)
	check := func(app string, e appDetectionEnv, want bool) {
		t.Helper()
		if got := detectDesktopApp(app, e); got != want {
			t.Fatalf("%s on %s: installed=%v want %v", app, e.goos, got, want)
		}
	}
	// Linux：PATH 可执行程序、用户目录 .desktop、系统目录 .desktop（通过映射）均可识别；未安装的识别不到。
	check("antigravity-app", f.env("linux", "antigravity"), true)
	check("chatgpt-desktop", f.env("linux"), true)
	check("zcode-desktop", f.env("linux"), true)
	check("antigravity-app", f.env("linux"), false)
	// macOS：用户应用目录 .app 与 PATH 里的可执行程序；未安装的识别不到。
	check("chatgpt-desktop", f.env("darwin"), true)
	check("zcode-desktop", f.env("darwin", "zcode"), true)
	check("antigravity-app", f.env("darwin"), false)
	// Windows：%LOCALAPPDATA%\Programs 目录、MSIX 包族前缀；未安装的识别不到。
	check("zcode-desktop", f.env("windows"), true)
	check("chatgpt-desktop", f.env("windows"), true)
	check("antigravity-app", f.env("windows"), false)
	// %ProgramFiles% 安装目录同样识别。
	if err := os.MkdirAll(filepath.Join(f.programFiles, "Antigravity"), 0700); err != nil {
		t.Fatal(err)
	}
	check("antigravity-app", f.env("windows"), true)
	// 非内置桌面应用不走自动探测，只认 overrides.desktop_apps 显式配置。
	check("some-other-app", f.env("linux", "antigravity"), false)
}

func TestDetectedDesktopAppsRespectOverridesAndDisabledList(t *testing.T) {
	env := newDesktopEnvFixture(t).env("linux", "antigravity")
	w := &Worker{Config: defaults.WorkerConfig{DisabledHarnesses: []string{"zcode-desktop"}}}
	// zcode-desktop 被 disabled_harnesses 屏蔽；antigravity-app 由显式覆盖提供，不重复列出；只剩本机已安装的 chatgpt-desktop。
	list := w.detectedDesktopApps(map[string]defaults.DesktopAppSpec{
		"antigravity-app": {DisplayName: "AG", Models: []protocol.ModelCapability{{ID: "gemini-x"}}},
	}, env)
	if len(list) != 1 || list[0].Name != "chatgpt-desktop" {
		t.Fatalf("unexpected detected apps: %+v", list)
	}
	// 未屏蔽、未显式覆盖时三款内置应用（本机均已布置安装特征）全部上报，且不带模型清单。
	all := (&Worker{}).detectedDesktopApps(nil, env)
	if len(all) != 3 {
		t.Fatalf("expected all installed builtin apps, got %+v", all)
	}
	for _, h := range all {
		if h.Driver != "cua-desktop" || h.Surface != "desktop" || !h.Available || h.Status != "available" || len(h.Models) != 0 || h.Reason != "" {
			t.Fatalf("auto-detected desktop app must be an available cua-desktop entry without models: %+v", h)
		}
	}
}

func TestBuildInitialHarnessesListsDesktopAppsOnlyWhenEnabled(t *testing.T) {
	cfg := defaults.WorkerConfig{Overrides: defaults.Overrides{DesktopApps: map[string]defaults.DesktopAppSpec{"zcode-desktop": {}}}}
	w, err := New(t.TempDir(), cfg, "dev", false)
	if err != nil {
		t.Fatal(err)
	}
	// 桌面能力未启用：显式配置的桌面应用保留为不可用条目供排查，自动探测的应用一个都不上报。
	w.Config.Overrides.DesktopApps = nil
	w.agents = map[string]defaults.AgentTemplate{}
	for _, h := range w.buildInitialHarnesses() {
		if h.Surface == "desktop" {
			t.Fatalf("desktop-disabled worker must not advertise auto-detected apps: %+v", h)
		}
	}
	enabled, err := New(t.TempDir(), cfg, "dev", false)
	if err != nil {
		t.Fatal(err)
	}
	enabled.agents = map[string]defaults.AgentTemplate{}
	enabled.Desktop = true
	explicit := 0
	for _, h := range enabled.buildInitialHarnesses() {
		if h.Name == "zcode-desktop" {
			explicit++
			if !h.Available || h.Status != "available" || h.Reason != "" {
				t.Fatalf("explicit desktop app must be available once desktop is enabled: %+v", h)
			}
		}
		if h.Surface == "desktop" && h.Name != "zcode-desktop" && (h.Driver != "cua-desktop" || !h.Available || h.Status != "available" || len(h.Models) != 0) {
			t.Fatalf("auto-detected desktop app must be an available cua-desktop entry without models: %+v", h)
		}
	}
	if explicit != 1 {
		t.Fatalf("explicit desktop app must be listed exactly once, got %d", explicit)
	}
}

func TestBorrowDesktopModelsFromSameFamilyCLI(t *testing.T) {
	gemini := []protocol.ModelCapability{{ID: "gemini-3-pro", Label: "Gemini 3 Pro", ReasoningLevels: []string{"low", "high"}}}
	list := []protocol.HarnessCapability{
		{Name: "agy-cli", Surface: "cli", Available: true, Models: gemini},
		{Name: "codex-cli", Surface: "cli", Available: false, Models: []protocol.ModelCapability{{ID: "gpt-5"}}},
		{Name: "antigravity-app", Surface: "desktop", Available: true},
		{Name: "chatgpt-desktop", Surface: "desktop", Available: true},
		{Name: "zcode-desktop", Surface: "desktop", Available: true, Models: []protocol.ModelCapability{{ID: "explicit"}}},
	}
	borrowDesktopModels(list)
	byName := map[string]protocol.HarnessCapability{}
	for _, h := range list {
		byName[h.Name] = h
	}
	if len(byName["antigravity-app"].Models) != 1 || byName["antigravity-app"].Models[0].ID != "gemini-3-pro" {
		t.Fatalf("desktop app must borrow same-family CLI models: %+v", byName["antigravity-app"])
	}
	if len(byName["chatgpt-desktop"].Models) != 0 {
		t.Fatalf("unavailable CLI must not lend models: %+v", byName["chatgpt-desktop"])
	}
	if byName["zcode-desktop"].Models[0].ID != "explicit" {
		t.Fatalf("explicit models must never be overridden: %+v", byName["zcode-desktop"])
	}
	// 借用的是副本：修改桌面条目不影响 CLI 的探测结果。
	byName["antigravity-app"].Models[0].ReasoningLevels[0] = "changed"
	if gemini[0].ReasoningLevels[0] != "low" {
		t.Fatal("borrowed models alias the CLI slice")
	}
}
