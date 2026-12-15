package control

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"dist-agent/internal/protocol"
)

func TestColdRegistryAndReload(t *testing.T) {
	s := routeControl(t)
	put(t, filepath.Join(s.Config.ProjectsRoot, "demo", "AGENTS.md"), "anchor")
	var state struct{ Projects map[string]ProjectView }
	if err := json.Unmarshal(apiTest(t, s, "GET", "/local/state?view=registry", nil).Body.Bytes(), &state); err != nil || state.Projects["demo"].AnchorPath == "" {
		t.Fatal("启动时缺少已有锚点", err)
	}
	if _, err := s.CleanAnchorTmp(s.Home, "demo", "", false); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(s.Home, "projects.yaml")
	put(t, file, "projects: [{id: added, primary_host: remote, rel_path: org/added}]")
	if err := s.reloadProjects(); err != nil || s.Project("added").RelPath != "org/added" {
		t.Fatal(err)
	}
	put(t, file, "projects: [")
	if s.reloadProjects() == nil || s.Project("added").RelPath != "org/added" {
		t.Fatal("不应丢失有效映射")
	}
	put(t, file, "projects: []")
	if err := s.reloadProjects(); err != nil || s.isCrossHostProjectLocked("added") || !s.isCrossHostProjectLocked("demo") {
		t.Fatal(err)
	}
}
func TestProjectGrantAndSummary(t *testing.T) {
	s := routeControl(t)
	q := protocol.TaskDispatch{ProjectID: "other", SourceProject: "demo", TargetHost: "another", OwnerSessionID: "main", Mode: "background"}
	p := s.Project("other")
	if s.checkTargetLocked(q, p) == nil {
		t.Fatal("不可无授权跨项目派单")
	}
	g := Grant{Source: "demo", Owner: "main", Project: "other", Turn: "abc", Action: "write", Scope: "turn"}
	if err := s.grant(g); err != nil || s.checkTargetLocked(q, p) != nil {
		t.Fatal(err)
	}
	g.Turn, g.Action = "previous", "revoke"
	if err := s.grant(g); err != nil || s.checkTargetLocked(q, p) != nil {
		t.Fatal("上一轮的撤销误伤本轮")
	}
	g.Turn = "abc"
	if err := s.grant(g); err != nil || s.checkTargetLocked(q, p) == nil {
		t.Fatal("撤销后仍能派单")
	}
	q.VCSAndScope.AllowedWritePaths = []string{"../other/**"}
	if _, err := s.Dispatch(context.Background(), q); err == nil || !strings.Contains(err.Error(), "相对 glob") {
		t.Fatal(err)
	}
	view := compactTask(TaskView{Event: protocol.TaskEvent{TaskChangedFilesKnown: true, TaskChangedFiles: []string{"test"}}})
	if view.Event.TaskChangedFilesKnown || view.ChangedCount == nil || *view.ChangedCount != 1 {
		t.Fatal(view)
	}
}
