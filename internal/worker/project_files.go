package worker

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"dist-agent/internal/protocol"
)

const projectTextLimit = 2 << 20

// Base64 后仍严格小于 4 MiB，给 JSON 元数据留出余量。
const projectBytesLimit = (4<<20 - 4096) * 3 / 4

func fileError(code, message string) error {
	return fmt.Errorf("[workspace-file/%s] %s", code, message)
}
func projectRel(value string) (string, error) {
	value = strings.ReplaceAll(value, "\\", "/")
	if strings.HasPrefix(value, "/") || strings.ContainsAny(value, ":\x00") {
		return "", fileError("outside-workspace", "需要项目相对路径")
	}
	value = path.Clean(value)
	if value == ".." || strings.HasPrefix(value, "../") {
		return "", fileError("outside-workspace", "路径超出项目")
	}
	return value, nil
}
func fileIOError(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return fileError("not-found", "文件不存在")
	}
	return fileError("outside-workspace", "路径不可访问或超出项目")
}

// os.Root 将所有实际打开操作约束在已校验项目内，避免路径检查后的链接替换逃逸。
func (w *Worker) projectFileRoot(id string) (*os.Root, error) {
	_, dir, err := w.project(id)
	if err != nil {
		return nil, fileError("outside-workspace", "项目路径不可访问")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fileIOError(err)
	}
	return root, nil
}
func openProjectFile(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, nil, fileIOError(err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fileError("not-regular-file", "仅可读取普通文件，禁止符号链接")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, fileIOError(err)
	}
	current, err := f.Stat()
	after, afterErr := root.Lstat(name)
	if err != nil || afterErr != nil || !current.Mode().IsRegular() || !after.Mode().IsRegular() || !os.SameFile(info, current) || !os.SameFile(current, after) {
		f.Close()
		return nil, nil, fileError("not-regular-file", "读取期间文件目标发生变化")
	}
	return f, current, nil
}
func projectStat(name string, info os.FileInfo) protocol.ProjectFileStatResponse {
	return protocol.ProjectFileStatResponse{RelPath: filepath.ToSlash(name), Version: fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), info.Size()), Bytes: info.Size()}
}
func (w *Worker) ProjectFileList(q protocol.ProjectFileListRequest) (protocol.ProjectFileListResponse, error) {
	out := protocol.ProjectFileListResponse{Entries: []protocol.ProjectDirEntry{}}
	name, err := projectRel(q.Path)
	if err != nil {
		return out, err
	}
	root, err := w.projectFileRoot(q.ProjectID)
	if err != nil {
		return out, err
	}
	defer root.Close()
	return listProjectDir(root, name, 1, 2000, nil)
}

func listProjectDir(root *os.Root, name string, offset, limit int, ref *protocol.Reference) (protocol.ProjectFileListResponse, error) {
	out := protocol.ProjectFileListResponse{Entries: []protocol.ProjectDirEntry{}}
	f, err := root.Open(name)
	if err != nil {
		return out, fileIOError(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return out, fileIOError(err)
	}
	if !info.IsDir() {
		return out, fileError("not-directory", "目标不是目录")
	}
	entries, err := f.ReadDir(-1)
	if err != nil {
		return out, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	if name != "." {
		out.Path = filepath.ToSlash(name)
	}
	for _, entry := range entries {
		rel := path.Join(name, entry.Name())
		if ref != nil && (entry.Type()&os.ModeSymlink != 0 || !ref.Allows(rel, entry.IsDir())) {
			continue
		}
		if offset > 1 {
			offset--
			continue
		}
		if len(out.Entries) == limit {
			out.Truncated = true
			break
		}
		item := protocol.ProjectDirEntry{Name: entry.Name(), Type: "other"}
		info, err := root.Stat(filepath.Join(name, entry.Name()))
		if err == nil {
			if info.IsDir() {
				item.Type = "directory"
			} else if info.Mode().IsRegular() {
				item.Type = "file"
				item.Size = info.Size()
			}
		}
		out.Entries = append(out.Entries, item)
	}
	return out, nil
}
func (w *Worker) ProjectFileStat(q protocol.ProjectFileStatRequest) (protocol.ProjectFileStatResponse, error) {
	var out protocol.ProjectFileStatResponse
	name, err := projectRel(q.RelPath)
	if err != nil {
		return out, err
	}
	root, err := w.projectFileRoot(q.ProjectID)
	if err != nil {
		return out, err
	}
	defer root.Close()
	f, info, err := openProjectFile(root, name)
	if err != nil {
		return out, err
	}
	defer f.Close()
	return projectStat(name, info), nil
}
func (w *Worker) ProjectFileRead(q protocol.ProjectFileReadRequest) (protocol.ProjectFileReadResponse, error) {
	root, err := w.projectFileRoot(q.ProjectID)
	if err != nil {
		return protocol.ProjectFileReadResponse{}, err
	}
	defer root.Close()
	return readProjectText(root, q)
}

func readProjectText(root *os.Root, q protocol.ProjectFileReadRequest) (protocol.ProjectFileReadResponse, error) {
	var out protocol.ProjectFileReadResponse
	if q.Offset == 0 {
		q.Offset = 1
	}
	if q.Limit == 0 {
		q.Limit = 5000
	}
	if q.Offset < 1 || q.Limit < 1 || q.Limit > 5000 {
		return out, fileError("too-large", "行范围须从 1 开始，单页最多 5000 行")
	}
	name, err := projectRel(q.RelPath)
	if err != nil {
		return out, err
	}
	f, info, err := openProjectFile(root, name)
	if err != nil {
		return out, err
	}
	defer f.Close()
	out.ProjectFileStatResponse = projectStat(name, info)
	out.Offset = q.Offset
	reader := bufio.NewReader(f)
	line := 1
	size := 0
	parts := []string{}
	for {
		if line >= q.Offset && out.Lines == q.Limit {
			_, e := reader.Peek(1)
			out.EOF = e == io.EOF
			break
		}
		var current []byte
		for {
			piece, e := reader.ReadSlice('\n')
			if line >= q.Offset {
				if len(current)+len(piece)+size > projectTextLimit+1 {
					return out, fileError("too-large", "文本页超过 2 MiB")
				}
				current = append(current, piece...)
			}
			if e == bufio.ErrBufferFull {
				continue
			}
			if e != nil && e != io.EOF {
				return out, e
			}
			if line >= q.Offset && len(current) > 0 {
				text := strings.TrimSuffix(string(current), "\n")
				if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
					return out, fileError("not-text", "不是有效 UTF-8 文本")
				}
				if len(parts) > 0 {
					size++
				}
				size += len(text)
				if size > projectTextLimit {
					return out, fileError("too-large", "文本页超过 2 MiB")
				}
				parts = append(parts, text)
				out.Lines++
			}
			if e == io.EOF {
				out.EOF = true
			}
			break
		}
		if out.EOF {
			break
		}
		line++
	}
	out.Text = strings.Join(parts, "\n")
	return out, nil
}
func (w *Worker) ProjectFileReadBytes(q protocol.ProjectFileReadBytesRequest) (protocol.ProjectFileReadBytesResponse, error) {
	var out protocol.ProjectFileReadBytesResponse
	name, err := projectRel(q.RelPath)
	if err != nil {
		return out, err
	}
	root, err := w.projectFileRoot(q.ProjectID)
	if err != nil {
		return out, err
	}
	defer root.Close()
	if q.BaseFile != "" {
		base, e := projectRel(q.BaseFile)
		if e != nil {
			return out, e
		}
		f, _, e := openProjectFile(root, base)
		if e != nil {
			return out, e
		}
		f.Close()
		name, e = projectRel(path.Join(path.Dir(base), q.RelPath))
		if e != nil {
			return out, e
		}
	}
	f, info, err := openProjectFile(root, name)
	if err != nil {
		return out, err
	}
	defer f.Close()
	out.ProjectFileStatResponse = projectStat(name, info)
	if !q.HasRange {
		q.Offset = 0
		q.Length = info.Size()
	} else if q.Length == 0 {
		q.Length = projectTextLimit
	}
	if q.Offset < 0 || q.Length < 0 || q.Length > projectBytesLimit {
		return out, fileError("too-large", "二进制响应必须小于 4 MiB，请分段读取")
	}
	if _, err = f.Seek(q.Offset, io.SeekStart); err != nil {
		return out, err
	}
	b, err := io.ReadAll(io.LimitReader(f, q.Length))
	if err != nil {
		return out, err
	}
	out.Offset = q.Offset
	out.DataBase64 = base64.StdEncoding.EncodeToString(b)
	out.EOF = q.Offset >= info.Size() || int64(len(b)) >= info.Size()-q.Offset
	return out, nil
}
func (w *Worker) ProjectFileSearch(ctx context.Context, q protocol.ProjectFileSearchRequest) (protocol.ProjectFileSearchResponse, error) {
	out := protocol.ProjectFileSearchResponse{Matches: []protocol.ProjectFileSearchMatch{}}
	query := strings.ToLower(strings.TrimSpace(q.Query))
	if query == "" {
		return out, fileError("search-failed", "搜索词不能为空")
	}
	root, err := w.projectFileRoot(q.ProjectID)
	if err != nil {
		return out, err
	}
	defer root.Close()
	prefix, err := projectRel(q.Path)
	if err != nil {
		return out, err
	}
	searchRoot, err := root.OpenRoot(prefix)
	if err != nil {
		return out, fileIOError(err)
	}
	defer searchRoot.Close()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	excluded := func(name string) bool {
		parts := strings.Split(name, "/")
		for _, part := range parts {
			if part == ".git" || (!q.IncludeHidden && strings.HasPrefix(part, ".")) {
				return true
			}
		}
		for _, ex := range q.ExcludedPaths {
			ex = strings.Trim(strings.ReplaceAll(ex, "\\", "/"), "/")
			if ex == "" {
				continue
			}
			if strings.Contains(ex, "/") {
				if name == ex || strings.HasPrefix(name, ex+"/") {
					return true
				}
			} else {
				for _, p := range parts {
					if p == ex {
						return true
					}
				}
			}
		}
		return false
	}
	matches := map[string]string{}
	scanned := 0
	admit := func(name string) {
		if excluded(name) {
			return
		}
		for kind := "file"; name != "." && name != ""; kind = "directory" {
			value := name
			if !strings.Contains(query, "/") {
				value = path.Base(name)
			}
			if strings.Contains(strings.ToLower(value), query) {
				matches[name] = kind
			}
			name = path.Dir(name)
		}
	}
	visit := func(name string) bool {
		scanned++
		if scanned > 100000 {
			out.Incomplete = true
			return false
		}
		info, e := searchRoot.Lstat(name)
		if e != nil {
			out.Incomplete = true
			return true
		}
		if info.Mode().IsRegular() {
			admit(filepath.ToSlash(name))
		}
		return true
	}
	_, gitErr := root.Stat(".git")
	if q.RespectGitignore && gitErr == nil {
		cmd := exec.CommandContext(ctx, "git", "-C", searchRoot.Name(), "ls-files", "--cached", "--others", "--exclude-standard", "-z")
		pipe, e := cmd.StdoutPipe()
		if e != nil {
			return out, e
		}
		if e = cmd.Start(); e != nil {
			return out, fileError("search-failed", "无法运行 git ls-files")
		}
		scan := bufio.NewScanner(pipe)
		scan.Buffer(make([]byte, 4096), 64<<10)
		scan.Split(func(data []byte, atEOF bool) (int, []byte, error) {
			if i := strings.IndexByte(string(data), 0); i >= 0 {
				return i + 1, data[:i], nil
			}
			if atEOF && len(data) > 0 {
				return len(data), data, nil
			}
			return 0, nil, nil
		})
		for scan.Scan() {
			if ctx.Err() != nil || !visit(scan.Text()) {
				cancel()
				break
			}
		}
		scanErr := scan.Err()
		runErr := cmd.Wait()
		if scanErr != nil || runErr != nil {
			if !out.Incomplete {
				return out, fileError("search-failed", "git 文件枚举失败")
			}
		}
	} else {
		err = fs.WalkDir(searchRoot.FS(), ".", func(name string, d fs.DirEntry, e error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if e != nil {
				out.Incomplete = true
				return nil
			}
			if name == "." {
				return nil
			}
			if excluded(name) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if !d.IsDir() && !visit(name) {
				return fs.SkipAll
			}
			return nil
		})
		if err != nil {
			return out, fileError("search-failed", "文件搜索中断")
		}
	}
	for name, kind := range matches {
		out.Matches = append(out.Matches, protocol.ProjectFileSearchMatch{Path: name, Type: kind})
	}
	sort.Slice(out.Matches, func(i, j int) bool {
		a, b := out.Matches[i].Path, out.Matches[j].Path
		if strings.Count(a, "/") != strings.Count(b, "/") {
			return strings.Count(a, "/") < strings.Count(b, "/")
		}
		return a < b
	})
	if len(out.Matches) > 512 {
		out.Truncated = true
		out.Matches = out.Matches[:512]
	}
	return out, nil
}
