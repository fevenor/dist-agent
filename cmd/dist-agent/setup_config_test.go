package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dist-agent/internal/defaults"
)

func TestSetupConfigurationAndExistingFileProtection(t *testing.T) {
	for address, want := range map[string]string{
		"192.168.1.10":                "ws://192.168.1.10:7700/v1/ws",
		"192.168.1.10:7700":           "ws://192.168.1.10:7700/v1/ws",
		"http://control:7700":         "ws://control:7700/v1/ws",
		"wss://control.example/v1/ws": "wss://control.example/v1/ws",
		"[::1]:7700":                  "ws://[::1]:7700/v1/ws",
	} {
		t.Run(address, func(t *testing.T) {
			data, err := setupConfig("win-pc", address, "test: token # yaml")
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "worker.yaml")
			if err = saveSetupConfig(path, data); err != nil {
				t.Fatal(err)
			}
			cfg, err := defaults.LoadWorker(path)
			if err != nil || cfg.ControlWSURL != want || cfg.AuthToken != "test: token # yaml" {
				t.Fatal(cfg.ControlWSURL, err)
			}
			if err = saveSetupConfig(path, []byte("replacement")); err == nil {
				t.Fatal("replaced existing config")
			}
			after, _ := os.ReadFile(path)
			if string(after) != string(data) {
				t.Fatal("config changed")
			}
		})
	}
	for _, address := range []string{"", "ftp://control", "http://user:pass@control", "http://control/?token=secret", "http://control:bad", "http://control/dsh"} {
		if _, err := setupConfig("win-pc", address, "test"); err == nil {
			t.Errorf("accepted %q", address)
		}
	}
	if _, err := setupConfig("bad/id", "control", "test"); err == nil {
		t.Fatal("invalid id")
	}
	if _, err := setupConfig("win-pc", "control", " "); err == nil {
		t.Fatal("empty token")
	}
	for _, hostname := range []string{"DEV-DESKTOP", "Test Desktop", "电脑", strings.Repeat("a", 200)} {
		id := defaultHostID(hostname)
		if !defaults.ValidID(id) {
			t.Fatal(id)
		}
	}
}
