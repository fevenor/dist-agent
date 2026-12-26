package worker

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func runEvidenceTask(t *testing.T, dir, script string, strict bool) Run {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip(err)
	}
	s := Store{Home: t.TempDir()}
	r := Run{ProjectDir: dir, Request: protocol.TaskDispatch{
		DispatchID: "check", Mode: "background", TimeoutSec: 1,
		Reporting: protocol.ReportingSpec{RequireTreeHash: strict},
	}, Template: defaults.AgentTemplate{Runtime: "custom", Cmd: []string{python, "-c", script}}}
	if err := s.Create(&r); err != nil {
		t.Fatal(err)
	}
	if err := ExecuteRun(s.Home, r.Request.DispatchID); err != nil {
		t.Fatal(err)
	}
	got, err := s.Read(r.Request.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestDefaultWriteEvidence(t *testing.T) {
	for _, tt := range []struct{ name, script, state, category string }{
		{"success", "", "completed", ""},
		{"error", "raise SystemExit(3)", "failed", "business_or_test_failed"},
		{"timeout", "import time;time.sleep(20)", "failed", "runtime_crash"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := tempProject(t)
			if err := os.WriteFile(filepath.Join(dir, "previous"), []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			r := runEvidenceTask(t, dir, "open('current','w').write('new')\n"+tt.script, false)
			e := r.Event
			if e.Event != tt.state || e.ErrorCategory != tt.category || e.EvidenceError != "" || e.NewTreeHash == "" ||
				!e.TaskChangedFilesKnown || !slices.Equal(e.TaskChangedFiles, []string{"current"}) || !slices.Equal(e.ChangedFiles, []string{"current", "previous"}) {
				t.Fatal(e)
			}
		})
	}
}

func TestDefaultWriteMissingEvidence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	// 非 Git 普通目录使用 DirSnapshot 算出确定性内容指纹，不因缺少 .git 失败。
	for _, strict := range []bool{false, true} {
		r := runEvidenceTask(t, dir, "pass", strict)
		if r.Event.EvidenceError != "" || !r.Event.TaskChangedFilesKnown || r.Event.Event != "completed" || !strings.HasPrefix(r.Event.NewTreeHash, "sha256:") || r.Event.ContentFingerprint != r.Event.NewTreeHash {
			t.Fatal(r.Event)
		}
	}
	r := runEvidenceTask(t, dir, "import subprocess;subprocess.run(['git','init','-q'],check=True);open('first','w').write('1')", false)
	if r.Event.Event != "completed" || r.Event.EvidenceError == "" || !r.Event.TaskChangedFilesKnown || !slices.Equal(r.Event.TaskChangedFiles, []string{"first"}) {
		t.Fatal(r.Event)
	}
	r = runEvidenceTask(t, dir, "open('second','w').write('2')", false)
	if r.Event.Event != "completed" || r.Event.EvidenceError == "" || !r.Event.TaskChangedFilesKnown || !slices.Equal(r.Event.TaskChangedFiles, []string{"second"}) {
		t.Fatal(r.Event)
	}
}
