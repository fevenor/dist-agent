package worker

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

// isGitRepo 仅检查当前项目根目录自身是否包含 .git，避免向上误命中父目录的 Git 仓库。
func isGitRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// DirSnapshot 扫描普通文件夹（自动排除 .git/、tmp/ 与符号链接），
// 按相对路径字典序计算每个文件的 SHA-256 及整体确定性清单指纹 sha256:<hex>。
func DirSnapshot(dir string) (string, map[string]string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return "", nil, err
	}
	if !info.IsDir() {
		return "", nil, fmt.Errorf("项目路径不是目录: %s", dir)
	}
	files := map[string]string{}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || slashRel == "tmp" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, copyErr := io.Copy(h, f)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		files[slashRel] = hex.EncodeToString(h.Sum(nil))
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	manifest := sha256.New()
	for _, k := range keys {
		_, _ = manifest.Write([]byte(k))
		_, _ = manifest.Write([]byte{0})
		_, _ = manifest.Write([]byte(files[k]))
		_, _ = manifest.Write([]byte{'\n'})
	}
	return "sha256:" + hex.EncodeToString(manifest.Sum(nil)), files, nil
}

// diffFileDigests 计算两次非 Git 目录快照之间新增、修改或删除的相对路径列表。
func diffFileDigests(before, after map[string]string) []string {
	seen := make(map[string]bool, len(before)+len(after))
	out := []string{}
	for k, v := range after {
		seen[k] = true
		if bv, ok := before[k]; !ok || bv != v {
			out = append(out, k)
		}
	}
	for k := range before {
		if !seen[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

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
	if !isGitRepo(dir) {
		fp, _, err := DirSnapshot(dir)
		return fp, err
	}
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
	if !isGitRepo(dir) {
		if q.BaselineCommit != "" {
			return c, errors.New("非 Git 目录不支持 baseline_commit")
		}
		fp, _, e := DirSnapshot(dir)
		if e != nil {
			return c, e
		}
		return protocol.Candidate{ProjectID: q.ProjectID, TaskID: q.TaskID, TreeHash: fp}, nil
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
	if !isGitRepo(dir) {
		if q.BaselineCommit != "" {
			return errors.New("非 Git 目录不支持 baseline_commit")
		}
		fp, _, e := DirSnapshot(dir)
		if e != nil {
			return e
		}
		if fp != q.CandidateTreeHash {
			return errors.New("待验内容编号已漂移")
		}
		return nil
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
	// 非 Git 普通文件夹直接拍摄清单指纹与文件哈希快照，不强迫初始化 Git。
	if !isGitRepo(r.ProjectDir) {
		fp, files, err := DirSnapshot(r.ProjectDir)
		if err == nil {
			r.PreTreeHash = fp
			r.PreFileDigests = files
			r.PreEmpty = len(files) == 0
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
	if !isGitRepo(r.ProjectDir) {
		if r.Request.VCSAndScope.BaselineCommit != "" {
			return errors.New("非 Git 目录不支持 baseline_commit 核对")
		}
		fp, curFiles, err := DirSnapshot(r.ProjectDir)
		if err != nil {
			return err
		}
		r.Event.NewTreeHash = fp
		r.Event.ContentFingerprint = fp
		if r.PreTreeHash == "" {
			return errors.New("缺少启动前的文件快照，无法核验本轮增量")
		}
		diff := diffFileDigests(r.PreFileDigests, curFiles)
		r.Event.TaskChangedFiles = diff
		r.Event.TaskChangedFilesKnown = true
		r.Event.ChangedFiles = diff
		return nil
	}
	tree, err := Tree(r.ProjectDir)
	if err != nil {
		return err
	}
	r.Event.NewTreeHash = tree
	if r.PreEmpty && (r.PreTreeHash == "" || strings.HasPrefix(r.PreTreeHash, "sha256:")) {
		// 使用当前仓库对象格式，兼容 SHA-1 和 SHA-256（含启动时为空目录随后 git init 的情况）。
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
