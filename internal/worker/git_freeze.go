package worker

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func git(dir string, env []string, args ...string) (string, error) {
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	b, e := c.Output()
	if e != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), e, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(b)), nil
}
func Head(dir string) (string, error) { return git(dir, nil, "rev-parse", "--verify", "HEAD^{commit}") }
func checkBaseline(dir, baseline string) (string, error) {
	head, e := Head(dir)
	if e != nil {
		return "", e
	}
	if baseline != "" {
		expected, e := git(dir, nil, "rev-parse", "--verify", baseline+"^{commit}")
		if e != nil {
			return "", e
		}
		if head != expected {
			return "", errors.New("HEAD 与 baseline_commit 不一致")
		}
	}
	return head, nil
}
func Tree(dir string) (string, error) {
	index, e := git(dir, nil, "rev-parse", "--git-path", "index")
	if e != nil {
		return "", e
	}
	if !filepath.IsAbs(index) {
		index = filepath.Join(dir, index)
	}
	f, e := os.CreateTemp(filepath.Dir(index), "dist-agent-index-*")
	if e != nil {
		return "", e
	}
	tmp := f.Name()
	_ = f.Close()
	defer os.Remove(tmp)
	defer os.Remove(tmp + ".lock")
	if b, e := os.ReadFile(index); e == nil {
		if e = os.WriteFile(tmp, b, 0600); e != nil {
			return "", e
		}
	} else if errors.Is(e, os.ErrNotExist) {
		_ = os.Remove(tmp)
		if _, e = git(dir, []string{"GIT_INDEX_FILE=" + tmp}, "read-tree", "--empty"); e != nil {
			return "", e
		}
	} else {
		return "", e
	}
	env := []string{"GIT_INDEX_FILE=" + tmp}
	if _, e = git(dir, env, "add", "-A", "--", "."); e != nil {
		return "", e
	}
	return git(dir, env, "write-tree")
}
func Freeze(dir string, q protocol.GitRequest) (protocol.Candidate, error) {
	var c protocol.Candidate
	if !defaults.ValidID(q.TaskID) {
		return c, errors.New("冻结需要合法 task_id")
	}
	base, e := checkBaseline(dir, q.BaselineCommit)
	if e != nil {
		return c, e
	}
	tree, e := Tree(dir)
	if e != nil {
		return c, e
	}
	if _, e = git(dir, nil, "update-ref", "refs/dist-agent/candidates/"+q.TaskID, tree); e != nil {
		return c, e
	}
	branch, e := git(dir, nil, "symbolic-ref", "-q", "HEAD")
	if e != nil {
		return c, errors.New("冻结待验代码要求当前处于分支")
	}
	return protocol.Candidate{ProjectID: q.ProjectID, TaskID: q.TaskID, TreeHash: tree, BaselineCommit: base, Branch: branch}, nil
}
func Verify(dir string, q protocol.GitRequest) error {
	if q.CandidateTreeHash == "" {
		return errors.New("缺少 candidate_tree_hash")
	}
	if _, e := checkBaseline(dir, q.BaselineCommit); e != nil {
		return e
	}
	tree, e := Tree(dir)
	if e != nil {
		return e
	}
	if tree != q.CandidateTreeHash {
		return errors.New("待验内容编号已漂移")
	}
	return nil
}
func Commit(dir string, q protocol.GitRequest) (string, error) {
	if !defaults.ValidID(q.TaskID) || q.Message == "" || q.BaselineCommit == "" {
		return "", errors.New("提交需要 task_id、baseline_commit 和 message")
	}
	if e := Verify(dir, q); e != nil {
		return "", e
	}
	ref := "refs/dist-agent/candidates/" + q.TaskID
	pinned, e := git(dir, nil, "rev-parse", "--verify", ref)
	if e != nil || pinned != q.CandidateTreeHash {
		return "", errors.New("待验私有引用与内容编号不符")
	}
	base, e := checkBaseline(dir, q.BaselineCommit)
	if e != nil {
		return "", e
	}
	branch, e := git(dir, nil, "symbolic-ref", "-q", "HEAD")
	if e != nil {
		return "", errors.New("验收提交要求当前处于正式分支")
	}
	commit, e := git(dir, nil, "commit-tree", pinned, "-p", base, "-m", q.Message)
	if e != nil {
		return "", e
	}
	// 使用旧值检查，期间出现的新提交不会被覆盖。
	if _, e = git(dir, nil, "update-ref", branch, commit, base); e != nil {
		return "", e
	}
	if _, e = git(dir, nil, "reset", "--mixed", commit); e != nil {
		return commit, e
	}
	_, e = git(dir, nil, "update-ref", "-d", ref, pinned)
	return commit, e
}
func ChangedFiles(dir, baseline, tree string) ([]string, error) {
	if baseline == "" {
		var e error
		baseline, e = Head(dir)
		if e != nil {
			return nil, e
		}
	}
	c := exec.Command("git", "diff", "--no-renames", "--name-only", "-z", baseline, tree, "--")
	c.Dir = dir
	b, e := c.Output()
	if e != nil {
		return nil, e
	}
	out := []string{}
	for _, s := range strings.Split(string(b), "\x00") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

// incrementalChanges 计算单次派单相对启动快照（preTree）的增量改动。
// 没有快照时 known 为假（主控回退基线全量改动）；有快照时空切片表示本轮零改动。
func incrementalChanges(dir, preTree, tree string) (files []string, known bool, err error) {
	if preTree == "" {
		return nil, false, nil
	}
	files, err = ChangedFiles(dir, preTree, tree)
	return files, err == nil, err
}

func (r *Run) requiresGit() bool {
	return r.Request.Reporting.RequireTreeHash || r.Request.Reporting.RequireChangedFiles
}

func (r *Run) collectGit() bool {
	return r.requiresGit() || r.Request.Mode == "background" && !r.Request.VCSAndScope.ReadOnly
}

func (r *Run) snapshotBefore() {
	if !r.collectGit() || r.PreTreeHash != "" {
		return
	}
	// 默认取证不向上寻找其他项目的仓库。空目录在任务中初始化 Git 时可用空树核验。
	if _, err := os.Stat(filepath.Join(r.ProjectDir, ".git")); os.IsNotExist(err) && !r.requiresGit() {
		if dir, err := os.Open(r.ProjectDir); err == nil {
			_, err = dir.Readdirnames(1)
			r.PreEmpty = err == io.EOF
			dir.Close()
		}
		return
	}
	if r.Request.VCSAndScope.BaselineCommit == "" {
		r.PreHead, _ = Head(r.ProjectDir)
	}
	r.PreTreeHash, _ = Tree(r.ProjectDir)
}

func (r *Run) collectEvidence() error {
	if !r.collectGit() {
		return nil
	}
	if _, err := os.Stat(filepath.Join(r.ProjectDir, ".git")); os.IsNotExist(err) && !r.requiresGit() {
		return errors.New("项目目录未初始化 Git，无法核验变更")
	}
	tree, err := Tree(r.ProjectDir)
	if err != nil {
		return err
	}
	r.Event.NewTreeHash = tree
	if r.PreEmpty && r.PreTreeHash == "" {
		// 使用当前仓库对象格式，兼容 SHA-1 和 SHA-256。
		r.PreTreeHash, err = git(r.ProjectDir, nil, "mktree")
		if err != nil {
			return err
		}
	}
	// 未产生首次提交时仍能独立核对本轮增量，缺失基准须如实标记。
	r.Event.TaskChangedFiles, r.Event.TaskChangedFilesKnown, err = incrementalChanges(r.ProjectDir, r.PreTreeHash, tree)
	if err != nil {
		return err
	}
	base := first(r.Request.VCSAndScope.BaselineCommit, r.PreHead)
	if base == "" {
		if base, err = Head(r.ProjectDir); err != nil {
			return errors.New("无法读取 Git HEAD，缺少基准提交")
		}
	}
	if r.Event.ChangedFiles, err = ChangedFiles(r.ProjectDir, base, tree); err != nil {
		return err
	}
	if !r.Event.TaskChangedFilesKnown {
		return errors.New("缺少启动前的 Git 快照，无法核验本轮增量")
	}
	return nil
}

// GitStatus 只读汇总仓库状态。路径相对仓库根目录；分离 HEAD 时 branch 为空串，
// 仓库尚无提交时 head 与 last_commit 为空串，不属于任何 Git 仓库时返回明确错误。
func GitStatus(dir string) (protocol.GitStatus, error) {
	out := protocol.GitStatus{ChangedFiles: []string{}, UntrackedFiles: []string{}}
	// 先探测 HEAD 所在仓库：-q 下退出码 1 表示分离 HEAD，其余失败说明不是 Git 仓库或 HEAD 不可读。
	branch, e := git(dir, nil, "symbolic-ref", "--short", "-q", "HEAD")
	var exit *exec.ExitError
	if e == nil {
		out.Branch = branch
	} else if !errors.As(e, &exit) || exit.ExitCode() != 1 {
		return out, fmt.Errorf("项目目录不是 Git 仓库或 HEAD 不可读: %w", e)
	}
	if head, e := Head(dir); e == nil {
		out.Head = head
		last, e := git(dir, nil, "log", "-1", "--format=%H%n%s")
		if e != nil {
			return out, e
		}
		hash, subject, _ := strings.Cut(last, "\n")
		out.LastCommit = strings.TrimSpace(hash + " " + subject)
	} else if out.Branch == "" {
		// 分离 HEAD 必然指向已有提交；读不到说明仓库损坏，不能当作「尚无提交」。
		return out, e
	}
	// -z 路径原样输出；条目形如「XY 路径」，状态码含前导空格，不能经会裁剪空白的文本输出转手。
	c := exec.Command("git", "status", "--porcelain", "-z", "-unormal")
	c.Dir = dir
	// 只读查询不刷新索引，避免与工作机上正在执行的任务争抢 index.lock。
	c.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	var stderr bytes.Buffer
	c.Stderr = &stderr
	b, e := c.Output()
	if e != nil {
		return out, fmt.Errorf("git status --porcelain -z: %w: %s", e, strings.TrimSpace(stderr.String()))
	}
	entries := bytes.Split(bytes.TrimSuffix(b, []byte{0}), []byte{0})
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) == 0 {
			continue
		}
		if len(entry) < 3 || entry[2] != ' ' {
			return out, fmt.Errorf("无法解析 git status 条目: %q", entry)
		}
		path := string(entry[3:])
		if string(entry[:2]) == "??" {
			out.UntrackedFiles = append(out.UntrackedFiles, path)
			continue
		}
		out.ChangedFiles = append(out.ChangedFiles, path)
		if entry[0] == 'R' || entry[0] == 'C' {
			// 重命名/复制为「新路径\0旧路径\0」两段式；旧路径紧随其后，不重复计入。
			i++
		}
	}
	out.Dirty = len(out.ChangedFiles)+len(out.UntrackedFiles) > 0
	return out, nil
}
