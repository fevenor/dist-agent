package worker

import (
	"bytes"
	"errors"
	"fmt"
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
