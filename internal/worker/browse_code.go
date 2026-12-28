package worker

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

// BrowseCode 始终按实际项目根打开。参考范围内不跟随符号链接，也不暴露隐藏目录。
func (w *Worker) BrowseCode(ctx context.Context, q protocol.BrowseCode) (any, error) {
	if q.Path == "" {
		q.Path = "."
	}
	name, err := projectRel(q.Path)
	if err != nil {
		return nil, err
	}
	if q.Limit < 0 || q.Limit > 500 || q.Offset < 0 {
		return nil, errors.New("limit 须为 1–500，offset 从第 1 行开始")
	}
	var root *os.Root
	if q.Root == "" {
		root, err = w.projectFileRoot(q.Project)
	} else {
		if q.Reference == nil || !(protocol.Reference{}).Allows(q.Root, true) {
			return nil, errors.New("临时目录必须是可读参考目录")
		}
		dir, e := defaults.ProjectDir(w.Config.ProjectsRoot, q.Root)
		if e != nil {
			return nil, e
		}
		if q.Action == "git_status" {
			return GitStatus(dir)
		}
		if q.Action == "diff" {
			return diffDir(ctx, dir, protocol.DiffRequest{BaselineCommit: q.Baseline, CandidateTreeHash: q.Candidate})
		}
		root, err = os.OpenRoot(dir)
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	allow := func(name string, dir bool) bool { return q.Reference == nil || q.Reference.Allows(name, dir) }
	if q.Reference != nil {
		if q.Reference.Project != q.Project || q.Reference.Validate() != nil || !allow(name, q.Action != "read") {
			return nil, errors.New("不在只读参考范围内")
		}
		for p := name; p != "."; p = path.Dir(p) {
			info, err := root.Lstat(p)
			if err != nil || info.Mode()&os.ModeSymlink != 0 {
				return nil, errors.New("参考路径不存在或包含符号链接")
			}
		}
	}
	switch q.Action {
	case "read":
		if q.Limit == 0 {
			q.Limit = 160
		}
		r, err := readProjectText(root, protocol.ProjectFileReadRequest{ProjectID: q.Project, RelPath: name, Offset: q.Offset, Limit: q.Limit})
		if len(r.Text) > 32<<10 {
			return nil, errors.New("文本超过 32 KiB，请缩小 limit")
		}
		return r, err
	case "list":
		if q.Limit == 0 {
			q.Limit = 200
		}
		return listProjectDir(root, name, q.Offset, q.Limit, q.Reference)
	case "search":
		if q.Limit == 0 {
			q.Limit = 40
		}
		if strings.TrimSpace(q.Query) == "" || len(q.Query) > 512 {
			return nil, errors.New("请提供不超过 512 字节的搜索文本")
		}
		info, err := root.Lstat(name)
		if err != nil {
			return nil, fileIOError(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fileError("outside-workspace", "路径不可访问或超出项目")
		}
		if info.Mode().IsRegular() {
			return searchSingleFile(ctx, root, name, q.Query, min(q.Limit, 100), allow)
		}
		dir, err := root.OpenRoot(name)
		if err != nil {
			return nil, fileIOError(err)
		}
		defer dir.Close()
		return searchText(ctx, dir, name, q.Query, min(q.Limit, 100), allow)
	}
	return nil, errors.New("只支持 list、read、search")
}

type codeMatch struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

func searchText(ctx context.Context, dir *os.Root, prefix, query string, limit int, allow func(string, bool) bool) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	matches := []codeMatch{}
	scanned, bytesLeft := 0, int64(64<<20)
	truncated, incomplete := false, false
	err := fs.WalkDir(dir.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			incomplete = true
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if name == "." {
			return nil
		}
		if d.IsDir() {
			if !allow(path.Join(prefix, name), true) {
				return fs.SkipDir
			}
			switch d.Name() {
			case ".git", "node_modules", ".venv", "__pycache__":
				return fs.SkipDir
			}
			return nil
		}
		scanned++
		if scanned > 40000 || bytesLeft <= 0 {
			truncated = true
			return fs.SkipAll
		}
		rel := path.Join(prefix, name)
		if !d.Type().IsRegular() || !allow(rel, false) {
			return nil
		}
		f, info, e := openProjectFile(dir, name)
		if e != nil {
			incomplete = true
			return nil
		}
		defer f.Close()
		if info.Size() > projectTextLimit {
			incomplete = true
			return nil
		}
		bytesLeft -= info.Size()
		scanner := bufio.NewScanner(io.LimitReader(f, projectTextLimit))
		scanner.Buffer(make([]byte, 4096), 256<<10)
		for n := 1; scanner.Scan(); n++ {
			line := scanner.Text()
			if strings.IndexByte(line, 0) >= 0 || !utf8.ValidString(line) {
				break
			}
			if strings.Contains(line, query) {
				matches = append(matches, codeMatch{rel, n, BoundedText(strings.TrimSpace(line), 480)})
				if len(matches) >= limit {
					truncated = true
					return fs.SkipAll
				}
			}
		}
		if scanner.Err() != nil {
			incomplete = true
		}
		return nil
	})
	return map[string]any{"matches": matches, "truncated": truncated, "incomplete": incomplete}, err
}

func searchSingleFile(ctx context.Context, root *os.Root, rel, query string, limit int, allow func(string, bool) bool) (any, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	matches := []codeMatch{}
	if !allow(rel, false) {
		return map[string]any{"matches": matches, "truncated": false, "incomplete": false}, nil
	}
	f, info, err := openProjectFile(root, rel)
	if err != nil {
		return nil, fileIOError(err)
	}
	defer f.Close()
	if info.Size() > projectTextLimit {
		return map[string]any{"matches": matches, "truncated": false, "incomplete": true}, nil
	}
	truncated, incomplete := false, false
	scanner := bufio.NewScanner(io.LimitReader(f, projectTextLimit))
	scanner.Buffer(make([]byte, 4096), 256<<10)
	for n := 1; scanner.Scan(); n++ {
		line := scanner.Text()
		if strings.IndexByte(line, 0) >= 0 || !utf8.ValidString(line) {
			break
		}
		if strings.Contains(line, query) {
			matches = append(matches, codeMatch{rel, n, BoundedText(strings.TrimSpace(line), 480)})
			if len(matches) >= limit {
				truncated = true
				break
			}
		}
	}
	if scanner.Err() != nil {
		incomplete = true
	}
	return map[string]any{"matches": matches, "truncated": truncated, "incomplete": incomplete}, nil
}
