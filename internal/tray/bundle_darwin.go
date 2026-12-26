//go:build darwin

package tray

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dist-agent/assets"
)

const darwinIconFile = "AppIcon.icns"

func darwinBundleDir(exe string) string {
	macosDir := filepath.Dir(exe)
	contentsDir := filepath.Dir(macosDir)
	appDir := filepath.Dir(contentsDir)
	if filepath.Base(macosDir) != "MacOS" || filepath.Base(contentsDir) != "Contents" {
		return ""
	}
	base := filepath.Base(appDir)
	if !strings.HasSuffix(base, ".app") || base == ".app" {
		return ""
	}
	return appDir
}

// EnsureDarwinAppIcon 确保 macOS .app 包内的 AppIcon.icns 与 Info.plist 图标键就绪。
// 若写入或更新了图标/plist，会刷新 .app 目录时间戳提示 Finder/LaunchServices 刷新缓存并返回 changed=true。
func EnsureDarwinAppIcon(exe string) (bool, error) {
	appDir := darwinBundleDir(exe)
	if appDir == "" {
		return false, nil
	}
	icns, err := RenderICNS(assets.LogoPNG)
	if err != nil {
		return false, err
	}
	resDir := filepath.Join(appDir, "Contents", "Resources")
	if err := os.MkdirAll(resDir, 0755); err != nil {
		return false, err
	}
	iconPath := filepath.Join(resDir, darwinIconFile)
	changed := false
	if existing, rerr := os.ReadFile(iconPath); rerr != nil || !bytes.Equal(existing, icns) {
		if err := os.WriteFile(iconPath, icns, 0644); err != nil {
			return false, err
		}
		changed = true
	}
	plistPath := filepath.Join(appDir, "Contents", "Info.plist")
	if raw, rerr := os.ReadFile(plistPath); rerr == nil {
		if updated, patched := patchInfoPlistIcon(raw, darwinIconFile); patched {
			if err := os.WriteFile(plistPath, updated, 0644); err != nil {
				return changed, err
			}
			changed = true
		}
	}
	if changed {
		now := time.Now()
		_ = os.Chtimes(appDir, now, now)
	}
	return changed, nil
}
