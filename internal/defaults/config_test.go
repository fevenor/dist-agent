package defaults

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerThreeRequiredLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.yaml")
	_ = os.WriteFile(path, []byte("host_id: worker-a\ncontrol_ws_url: ws://127.0.0.1:7700/v1/ws\nauth_token: fixture\n"), 0600)
	c, e := LoadWorker(path)
	if e != nil {
		t.Fatal(e)
	}
	if c.HTTPListen != "0.0.0.0:7710" || c.ProjectsRoot == "" {
		t.Fatal(c)
	}
	projects, e := LoadProjects(filepath.Join(t.TempDir(), "missing.yaml"))
	if e != nil || len(projects) != 0 {
		t.Fatal(projects, e)
	}
}
func TestProjectBoundary(t *testing.T) {
	root := t.TempDir()
	_ = os.Mkdir(filepath.Join(root, "demo"), 0700)
	if _, e := ProjectDir(root, "demo"); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{"../other", "/absolute", `..\other`, "demo/../../other", "C:/other", ""} {
		if _, e := ProjectDir(root, p); e == nil {
			t.Fatal("accepted", p)
		}
	}
	outside := t.TempDir()
	if e := os.Symlink(outside, filepath.Join(root, "linked")); e == nil {
		if _, e := ProjectDir(root, "linked"); e == nil {
			t.Fatal("accepted escaping symlink")
		}
	}
}

func TestControlCronDefaultAndExplicitDisable(t *testing.T) {
	for _, tc := range []struct{ extra, want string }{{"", "0 9,21 * * *"}, {"sync_cron: \"\"\n", ""}, {"sync_cron: '*/5 * * * *'\n", "*/5 * * * *"}} {
		path := filepath.Join(t.TempDir(), "control.yaml")
		_ = os.WriteFile(path, []byte("auth_token: fixture\n"+tc.extra), 0600)
		c, e := LoadControl(path)
		if e != nil || c.SyncCron != tc.want {
			t.Fatal(c.SyncCron, e)
		}
	}
}
