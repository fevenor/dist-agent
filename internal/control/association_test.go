package control

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"dist-agent/internal/defaults"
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
	if err := s.checkTargetLocked(q, p); err != nil {
		t.Fatalf("跨项目派单不应依赖临时写授权: %v", err)
	}
	demo := s.projects["demo"]
	demo.References = []protocol.Reference{{Project: "other", Access: "read"}}
	s.projects["demo"] = demo
	if err := s.checkTargetLocked(q, p); err == nil || !strings.Contains(err.Error(), "长期只读策略") {
		t.Fatalf("显式只读参考项目应拦截跨项目写派单, got %v", err)
	}
	badProj := defaults.Project{ID: p.ID, PrimaryHost: p.PrimaryHost, RelPath: "../other"}
	if err := s.checkTargetLocked(q, badProj); err == nil {
		t.Fatal("非法相对路径应被拦截")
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

func TestUnregisteredOpsDirectoryDispatchAndBrowseCode(t *testing.T) {
	s := testControl(t)
	var configuredRelPath, dispatchedRelPath, codePathRoot string
	scriptedPeer(t, s, "worker", func(m protocol.Envelope) (any, string, bool) {
		switch m.Type {
		case "project.configure":
			var p struct {
				RelPath string `json:"rel_path"`
			}
			_ = json.Unmarshal(m.Payload, &p)
			configuredRelPath = p.RelPath
			return map[string]any{"ok": true}, "", false
		case "task.dispatch":
			var q protocol.TaskDispatch
			_ = json.Unmarshal(m.Payload, &q)
			dispatchedRelPath = q.ProjectRelPath
			return protocol.TaskEvent{DispatchID: q.DispatchID, Event: "accepted"}, "", false
		case "fs.code_path":
			var c protocol.BrowseCode
			_ = json.Unmarshal(m.Payload, &c)
			codePathRoot = c.Root
			return map[string]any{"ok": true, "root": c.Root}, "", false
		}
		return nil, "", false
	})

	// 未在 projects.yaml 登记的运维目录可直接 Dispatch 成功，无需临时写授权。
	res, err := s.Dispatch(context.Background(), protocol.TaskDispatch{
		ProjectID:      "ops-deploy",
		ProjectRelPath: "ops/deploy",
		TargetHost:     "worker",
		SourceProject:  "demo",
		Selection:      protocol.Selection{Harness: "fixture"},
		Payload:        protocol.DispatchPayload{Prompt: "检查部署脚本"},
	})
	if err != nil {
		t.Fatalf("unregistered ops dir dispatch failed: %v %s", err, string(res))
	}
	if configuredRelPath != "ops/deploy" || dispatchedRelPath != "ops/deploy" {
		t.Fatalf("unexpected rel paths: configured=%q dispatched=%q", configuredRelPath, dispatchedRelPath)
	}

	// 非法相对路径仍应拒绝。
	if _, err := s.Dispatch(context.Background(), protocol.TaskDispatch{
		ProjectID:      "ops-bad",
		ProjectRelPath: "../etc",
		TargetHost:     "worker",
	}); err == nil {
		t.Fatal("expected invalid project_rel_path rejected")
	}

	// 只读 browseCode 直接支持未登记目录，不依赖内存 grants。
	for _, action := range []string{"list", "read", "git_status"} {
		codePathRoot = ""
		out, err := s.browseCode(context.Background(), protocol.BrowseCode{
			Host:    "worker",
			Root:    "ops/deploy",
			Project: "ops-deploy",
			Action:  action,
			Path:    "deploy.sh",
		}, false)
		if err != nil || codePathRoot != "ops/deploy" || !strings.Contains(string(out), `"ops/deploy"`) {
			t.Fatalf("browseCode(%s) on unregistered ops dir failed: err=%v root=%q out=%s", action, err, codePathRoot, string(out))
		}
	}
}
