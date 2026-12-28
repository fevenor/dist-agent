package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func sortedFiles(files []string) []string {
	out := append([]string{}, files...)
	slices.Sort(out)
	return out
}

func TestGitStatusReadOnlySnapshot(t *testing.T) {
	dir := tempProject(t)
	// 内容足够长的已跟踪文件，保证重命名检测按相似度命中。
	_ = os.WriteFile(filepath.Join(dir, "b.txt"), []byte(strings.Repeat("keep line\n", 50)), 0600)
	_, _ = git(dir, nil, "add", "b.txt")
	_, _ = git(dir, nil, "commit", "-qm", "add b")
	base, _ := Head(dir)
	branch, _ := git(dir, nil, "symbolic-ref", "--short", "-q", "HEAD")
	status, e := GitStatus(dir)
	want := protocol.GitStatus{Head: base, Branch: branch, ChangedFiles: []string{}, UntrackedFiles: []string{}, LastCommit: base + " add b"}
	if e != nil || !reflect.DeepEqual(status, want) {
		t.Fatalf("干净仓库状态错误: got %+v want %+v (%v)", status, want, e)
	}
	// 只读查询不改写索引：仅文件时间戳变化时 .git/index 字节保持不变。
	index := filepath.Join(dir, ".git", "index")
	before, _ := os.ReadFile(index)
	future := time.Now().Add(2 * time.Hour)
	_ = os.Chtimes(filepath.Join(dir, "a.txt"), future, future)
	if status, e = GitStatus(dir); e != nil || status.Dirty {
		t.Fatal("仅时间戳变化被判定为脏", status, e)
	}
	if after, _ := os.ReadFile(index); !bytes.Equal(before, after) {
		t.Fatal("只读查询改写了 Git 索引")
	}
	// 已跟踪文件修改、暂存新增、未跟踪文件与目录。
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("modified"), 0600)
	_ = os.WriteFile(filepath.Join(dir, "staged.txt"), []byte("staged"), 0600)
	_, _ = git(dir, nil, "add", "staged.txt")
	_ = os.MkdirAll(filepath.Join(dir, "untracked-dir"), 0700)
	_ = os.WriteFile(filepath.Join(dir, "untracked-dir", "new.txt"), []byte("new"), 0600)
	status, e = GitStatus(dir)
	if e != nil || !status.Dirty || status.Head != base || status.Branch != branch || !reflect.DeepEqual(status.ChangedFiles, []string{"a.txt", "staged.txt"}) || !reflect.DeepEqual(status.UntrackedFiles, []string{"untracked-dir/"}) {
		t.Fatalf("脏文件状态错误: %+v (%v)", status, e)
	}
	// 重命名是「新路径\0旧路径\0」两段式条目：只计入新路径，旧路径不重复。
	_, _ = git(dir, nil, "add", "-A")
	_, _ = git(dir, nil, "mv", "b.txt", "renamed.txt")
	status, e = GitStatus(dir)
	if e != nil || !status.Dirty || !reflect.DeepEqual(status.ChangedFiles, []string{"a.txt", "renamed.txt", "staged.txt", "untracked-dir/new.txt"}) || len(status.UntrackedFiles) != 0 {
		t.Fatalf("重命名解析错误: %+v (%v)", status, e)
	}
	// 分离 HEAD：branch 为空串且不报错。
	_, _ = git(dir, nil, "checkout", "-q", "--detach", "HEAD")
	status, e = GitStatus(dir)
	if e != nil || status.Branch != "" || status.Head != base {
		t.Fatalf("分离 HEAD 状态错误: %+v (%v)", status, e)
	}
	// 提交后 head 与 last_commit 同步更新，工作区恢复干净。
	_, _ = git(dir, nil, "commit", "-qm", "second subject")
	second, _ := Head(dir)
	status, e = GitStatus(dir)
	if e != nil || status.Dirty || status.Head != second || status.LastCommit != second+" second subject" {
		t.Fatalf("提交后状态错误: %+v (%v)", status, e)
	}
	raw, _ := json.Marshal(status)
	for _, key := range []string{`"head":"` + second + `"`, `"branch":""`, `"dirty":false`, `"changed_files":[]`, `"untracked_files":[]`} {
		if !strings.Contains(string(raw), key) {
			t.Fatal("GitStatus JSON 形状不符", key, string(raw))
		}
	}
}

func TestGitStatusEmptyAndMissingRepositories(t *testing.T) {
	empty := t.TempDir()
	// 阻止 git 向上搜寻父目录仓库，保证夹具目录本身就是仓库边界。
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(empty))
	if _, e := git(empty, nil, "init", "-q"); e != nil {
		t.Fatal(e)
	}
	status, e := GitStatus(empty)
	if e != nil || status.Head != "" || status.LastCommit != "" || status.Branch == "" || status.Dirty || status.ChangedFiles == nil || status.UntrackedFiles == nil {
		t.Fatalf("尚无提交的仓库应返回空 head/last_commit: %+v (%v)", status, e)
	}
	nonGit := t.TempDir() // 与 empty 同级，向上搜索时才会命中上面设置的边界。
	if _, e = GitStatus(nonGit); e == nil || !strings.Contains(e.Error(), "不是 Git 仓库") {
		t.Fatalf("非 Git 仓库应返回明确错误: %v", e)
	}
}

func TestWorkerGitStatusCommand(t *testing.T) {
	w := newTestWorker(t)
	dir := tempProject(t)
	w.Config.ProjectsRoot = filepath.Dir(dir)
	base, _ := Head(dir)
	_ = w.ConfigureProject(defaults.Project{ID: "demo", RelPath: filepath.Base(dir), MCPBackend: "none"})
	out, e := w.HandleCommand(context.Background(), "git.status", json.RawMessage(`{"project_id":"demo"}`))
	status, ok := out.(protocol.GitStatus)
	if e != nil || !ok || status.Head != base || status.Dirty {
		t.Fatalf("git.status 返回错误: %+v (%v)", out, e)
	}
	// 项目目录不存在：返回派单方可读的错误并保留 os.ErrNotExist。
	_, e = w.HandleCommand(context.Background(), "git.status", json.RawMessage(`{"project_id":"absent"}`))
	if e == nil || !strings.HasPrefix(e.Error(), "主机 test 不存在项目目录 ~/projects/absent (") || !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("目录缺失错误不可读: %v", e)
	}
	if _, e = w.HandleCommand(context.Background(), "git.status", json.RawMessage(`{"project_id":"../escape"}`)); e == nil || e.Error() != "非法 project_id" {
		t.Fatal("非法 project_id 被接受", e)
	}
	if _, e = w.HandleCommand(context.Background(), "git.status", json.RawMessage(`{bad`)); e == nil {
		t.Fatal("非法请求体被接受")
	}
}

func TestMissingProjectDirectoryErrorIsReadable(t *testing.T) {
	w := newTestWorker(t)
	_, _, e := w.project("absent")
	if e == nil || !strings.HasPrefix(e.Error(), "主机 test 不存在项目目录 ~/projects/absent (") || !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("目录缺失错误不可读: %v", e)
	}
	// 软链接越界不属于「目录不存在」，不套用该文案。
	outside := t.TempDir()
	if e = os.Symlink(outside, filepath.Join(w.Config.ProjectsRoot, "escape")); e == nil {
		if _, _, e = w.project("escape"); e == nil || strings.Contains(e.Error(), "不存在项目目录") {
			t.Fatal("越界错误被误标为目录缺失", e)
		}
	}
	if _, _, e = w.project("../escape"); e == nil || e.Error() != "非法 project_id" {
		t.Fatal("非法 project_id 被接受", e)
	}
	// Dispatch 在创建任务前拒绝，并返回同样的可读错误。
	_, e = w.Dispatch(protocol.TaskDispatch{DispatchID: "d-absent", TaskID: "t-absent", ProjectID: "absent", ProjectRelPath: "absent", Mode: "background", Selection: protocol.Selection{Harness: "fixture"}, Payload: protocol.DispatchPayload{Prompt: "fixture"}})
	if e == nil || !strings.HasPrefix(e.Error(), "主机 test 不存在项目目录 ~/projects/absent (") || !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("派单目录缺失错误不可读: %v", e)
	}
	if _, e = w.Store.Read("d-absent"); !os.IsNotExist(e) {
		t.Fatal("目录缺失仍创建了任务", e)
	}
}

// prepareIncrementalFixture 模拟开工现场：未跟踪的提案文件与上一轮已改未提交的文件。
func prepareIncrementalFixture(t *testing.T, dir string) string {
	t.Helper()
	_ = os.MkdirAll(filepath.Join(dir, "openspec"), 0700)
	if e := os.WriteFile(filepath.Join(dir, "openspec", "proposal.md"), []byte("proposal"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("previous round"), 0600); e != nil {
		t.Fatal(e)
	}
	preTree, e := Tree(dir)
	if e != nil {
		t.Fatal(e)
	}
	return preTree
}

func applyAuthorizedChange(t *testing.T, dir string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Join(dir, "backend"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "backend", "handler.go"), []byte("package backend\n"), 0600); e != nil {
		t.Fatal(e)
	}
}

func assertIncrementalResult(t *testing.T, event protocol.TaskEvent, dir, preTree string) {
	t.Helper()
	tree, e := Tree(dir)
	if e != nil {
		t.Fatal(e)
	}
	if preTree == tree {
		t.Fatal("夹具无效：开工前快照应与结果树不同")
	}
	// ChangedFiles 仍是基线起的全量改动；TaskChangedFiles 只含本轮授权路径。
	if event.NewTreeHash != tree || !reflect.DeepEqual(sortedFiles(event.ChangedFiles), []string{"a.txt", "backend/handler.go", "openspec/proposal.md"}) {
		t.Fatalf("全量改动不符: %+v", event)
	}
	if !event.TaskChangedFilesKnown || !reflect.DeepEqual(event.TaskChangedFiles, []string{"backend/handler.go"}) {
		t.Fatalf("单次派单增量不符: known=%t files=%v", event.TaskChangedFilesKnown, event.TaskChangedFiles)
	}
	raw, _ := json.Marshal(event)
	if !strings.Contains(string(raw), `"task_changed_files_known":true`) || !strings.Contains(string(raw), `"task_changed_files":["backend/handler.go"]`) {
		t.Fatal("事件 JSON 未携带增量字段", string(raw))
	}
}

func TestDispatchRecordsPreTreeHashAndHookReportsIncrementalChanges(t *testing.T) {
	w := newTestWorker(t)
	dir := tempProject(t)
	w.Config.ProjectsRoot = filepath.Dir(dir)
	_ = w.ConfigureProject(defaults.Project{ID: "demo", RelPath: filepath.Base(dir), MCPBackend: "none"})
	base, _ := Head(dir)
	preTree := prepareIncrementalFixture(t, dir)
	w.Desktop = true
	// 不要求汇报的派单不拍快照。
	plain := protocol.TaskDispatch{DispatchID: "d-plain", TaskID: "t-plain", ProjectID: "demo", ProjectRelPath: filepath.Base(dir), Mode: "desktop", Payload: protocol.DispatchPayload{Prompt: "fixture"}}
	if _, e := w.Dispatch(plain); e != nil {
		t.Fatal(e)
	}
	if r, e := w.Store.Read(plain.DispatchID); e != nil || r.PreTreeHash != "" {
		t.Fatal("未要求汇报仍计算了快照", r.PreTreeHash, e)
	}
	if e := w.Hook(protocol.Hook{DispatchID: plain.DispatchID, Event: "completed", Summary: "无需 Git 核对"}); e != nil {
		t.Fatal(e)
	}
	q := protocol.TaskDispatch{DispatchID: "d-increment", TaskID: "t-increment", ProjectID: "demo", ProjectRelPath: filepath.Base(dir), Mode: "desktop", Title: "增量核对", OwnerSessionID: "owner", VCSAndScope: protocol.VCSAndScope{BaselineCommit: base, AllowedWritePaths: []string{"backend/**"}}, Payload: protocol.DispatchPayload{Prompt: "fixture"}, Reporting: protocol.ReportingSpec{RequireTreeHash: true, RequireChangedFiles: true}}
	if _, e := w.Dispatch(q); e != nil {
		t.Fatal(e)
	}
	r, e := w.Store.Read(q.DispatchID)
	if e != nil || r.PreTreeHash != preTree || r.Request.Title != "增量核对" {
		t.Fatalf("派单未记录启动瞬间快照或标题: pre=%q title=%q (%v)", r.PreTreeHash, r.Request.Title, e)
	}
	// 本轮桌面会话只改授权路径。
	applyAuthorizedChange(t, dir)
	if e = w.Hook(protocol.Hook{DispatchID: q.DispatchID, Event: "completed", SessionID: "desktop-session", Summary: "完成"}); e != nil {
		t.Fatal(e)
	}
	if r, e = w.Store.Read(q.DispatchID); e != nil || r.Event.Event != "completed" {
		t.Fatal(r.Event.Event, e)
	}
	assertIncrementalResult(t, r.Event, dir, preTree)
	// 本轮零改动：增量是空切片且仍标记已知，开工前的改动不产生越界输入。
	zero := q
	zero.DispatchID, zero.TaskID = "d-zero", "t-zero"
	if _, e = w.Dispatch(zero); e != nil {
		t.Fatal(e)
	}
	if e = w.Hook(protocol.Hook{DispatchID: zero.DispatchID, Event: "completed", Summary: "未改动"}); e != nil {
		t.Fatal(e)
	}
	if r, e = w.Store.Read(zero.DispatchID); e != nil || !r.Event.TaskChangedFilesKnown || len(r.Event.TaskChangedFiles) != 0 || len(r.Event.ChangedFiles) != 3 {
		t.Fatalf("零改动轮次的增量应为空且 known=true: %+v (%v)", r.Event, e)
	}
}

func TestExecuteRunReportsPerDispatchIncrementalChanges(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip(err)
	}
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy-run-file=%t", legacy), func(t *testing.T) {
			home := t.TempDir()
			store := Store{Home: home}
			dir := tempProject(t)
			base, _ := Head(dir)
			preTree := prepareIncrementalFixture(t, dir)
			script := filepath.Join(home, "agent.py")
			// 代理只改授权路径，并通过结果文件上报终态。
			if err = os.WriteFile(script, []byte("import json,os,pathlib\npathlib.Path('backend').mkdir(exist_ok=True)\npathlib.Path('backend/handler.go').write_text('package backend\\n')\npathlib.Path(os.environ['DIST_RESULT_FILE']).write_text(json.dumps({'event':'completed','summary':'done'}))\n"), 0600); err != nil {
				t.Fatal(err)
			}
			r := Run{Request: protocol.TaskDispatch{DispatchID: "d-run", TaskID: "t-run", ProjectID: "demo", Mode: "background", TimeoutSec: 30, VCSAndScope: protocol.VCSAndScope{BaselineCommit: base, AllowedWritePaths: []string{"backend/**"}}, Reporting: protocol.ReportingSpec{RequireTreeHash: true, RequireChangedFiles: true}}, ProjectDir: dir, Template: defaults.AgentTemplate{Cmd: []string{python, script}, Runtime: "custom"}}
			if !legacy {
				// 新版 daemon 在派单时已落盘快照。
				r.PreTreeHash = preTree
			}
			if err = store.Create(&r); err != nil {
				t.Fatal(err)
			}
			if err = ExecuteRun(home, r.Request.DispatchID); err != nil {
				t.Fatal(err)
			}
			r, err = store.Read(r.Request.DispatchID)
			if err != nil || r.Event.Event != "completed" {
				t.Fatal(r.Event.Event, r.Event.Summary, err)
			}
			if r.PreTreeHash != preTree {
				t.Fatalf("执行进程未在启动前补拍快照: %q", r.PreTreeHash)
			}
			assertIncrementalResult(t, r.Event, dir, preTree)
		})
	}
	// 本轮零改动：空切片且 known 仍为真；全量改动照常包含开工前文件。
	home := t.TempDir()
	store := Store{Home: home}
	dir := tempProject(t)
	base, _ := Head(dir)
	preTree := prepareIncrementalFixture(t, dir)
	script := filepath.Join(home, "agent.py")
	if err = os.WriteFile(script, []byte("import json,os,pathlib\npathlib.Path(os.environ['DIST_RESULT_FILE']).write_text(json.dumps({'event':'completed','summary':'nothing changed'}))\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r := Run{PreTreeHash: preTree, Request: protocol.TaskDispatch{DispatchID: "d-zero", TaskID: "t-zero", ProjectID: "demo", Mode: "background", TimeoutSec: 30, VCSAndScope: protocol.VCSAndScope{BaselineCommit: base}, Reporting: protocol.ReportingSpec{RequireChangedFiles: true}}, ProjectDir: dir, Template: defaults.AgentTemplate{Cmd: []string{python, script}, Runtime: "custom"}}
	if err = store.Create(&r); err != nil {
		t.Fatal(err)
	}
	if err = ExecuteRun(home, r.Request.DispatchID); err != nil {
		t.Fatal(err)
	}
	if r, err = store.Read(r.Request.DispatchID); err != nil || r.Event.Event != "completed" || !r.Event.TaskChangedFilesKnown || len(r.Event.TaskChangedFiles) != 0 || len(r.Event.ChangedFiles) != 2 {
		t.Fatalf("零改动轮次结果错误: %+v (%v)", r.Event, err)
	}
	// 落盘前的内存值是空切片（JSON 省略后为 nil，两者都表示本轮零改动）。
	if files, known, e := incrementalChanges(dir, preTree, preTree); e != nil || !known || files == nil || len(files) != 0 {
		t.Fatalf("零改动应返回空切片且 known=true: %v %t %v", files, known, e)
	}
	if _, known, e := incrementalChanges(dir, "", preTree); e != nil || known {
		t.Fatalf("没有快照时不应标记 known: %t %v", known, e)
	}
}
