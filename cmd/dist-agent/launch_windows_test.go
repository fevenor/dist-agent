//go:build windows && !headless

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPortableWorkerUsesExecutableDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "便携工具 with spaces")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "worker.yaml")
	exe := filepath.Join(dir, "dist-agent.exe")
	if _, err := portableWorkerArgs(exe); err == nil {
		t.Fatal("missing config accepted")
	}
	if err := os.WriteFile(config, []byte("host_id: win-pc\n"), 0600); err != nil {
		t.Fatal(err)
	}
	args, err := portableWorkerArgs(exe)
	want := []string{"worker", "--tray", "--home", filepath.Join(dir, "runtime"), "--config", config}
	if err != nil || !reflect.DeepEqual(args, want) {
		t.Fatal(args, err)
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := portableWorkerArgs(exe); err == nil {
		t.Fatal("config directory accepted")
	}
}

func TestExplicitLaunchArgumentsUnchanged(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"worker", "--headless", "--home", "custom"}, {"control", "--tray"}} {
		got, handled, err := prepareLaunch(args)
		if err != nil || handled || !reflect.DeepEqual(got, args) {
			t.Fatal(got, err)
		}
	}
}
