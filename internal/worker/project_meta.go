package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"gopkg.in/yaml.v3"
)

func isDir(path string) bool  { info, err := os.Stat(path); return err == nil && info.IsDir() }
func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func (w *Worker) Browse(q protocol.BrowseRequest) (protocol.BrowseResponse, error) {
	root, err := filepath.Abs(defaults.Expand(w.Config.ProjectsRoot))
	if err == nil {
		root, err = filepath.EvalSymlinks(root)
	}
	out := protocol.BrowseResponse{HostID: w.Config.HostID, ProjectsRoot: root, RelPath: q.RelPath, Entries: []protocol.BrowseEntry{}, Crumbs: []protocol.BrowseCrumb{{Name: filepath.Base(root), RelPath: ""}}}
	if err != nil {
		return out, err
	}
	dir := root
	if q.RelPath != "" {
		dir, err = defaults.ProjectDir(root, q.RelPath)
		if err != nil {
			return out, err
		}
		parts := strings.Split(q.RelPath, "/")
		for i, name := range parts {
			out.Crumbs = append(out.Crumbs, protocol.BrowseCrumb{Name: name, RelPath: strings.Join(parts[:i+1], "/")})
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out, err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		rel := filepath.ToSlash(filepath.Join(q.RelPath, entry.Name()))
		child, err := defaults.ProjectDir(root, rel)
		if err != nil || !isDir(child) {
			continue
		}
		skills, err := projectSkills(child)
		if err != nil {
			return out, err
		}
		out.Entries = append(out.Entries, protocol.BrowseEntry{Name: entry.Name(), RelPath: rel, IsDir: true, IsGit: exists(filepath.Join(child, ".git")), HasAgentsMD: exists(filepath.Join(child, "AGENTS.md")), HasOpenSpec: isDir(filepath.Join(child, "openspec")), SkillCount: len(skills), RecommendedBackend: "serena"})
	}
	return out, nil
}

func readMetaFile(root, name string, limit int64) ([]byte, error) {
	if err := withinPath(root, name); err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(root, name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("元数据文件类型或大小非法: %s", name)
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("元数据文件超过上限: %s", name)
	}
	return b, err
}

func projectSkills(dir string) ([]protocol.SkillMeta, error) {
	out := []protocol.SkillMeta{}
	seen := map[string]bool{}
	total := 0
	for _, base := range []string{".agents/skills", ".dsh/skills", ".claude/skills"} {
		if err := withinPath(dir, base); err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(base)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if !defaults.ValidID(name) || seen[name] {
				continue
			}
			b, err := readMetaFile(dir, filepath.Join(base, name, "SKILL.md"), 512<<10)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			total += len(b)
			if total > 4<<20 {
				return nil, errors.New("Skills 元数据总量超过 4 MB")
			}
			meta := protocol.SkillMeta{Name: name, RelPath: filepath.ToSlash(filepath.Join(base, name, "SKILL.md"))}
			text := strings.ReplaceAll(string(b), "\r\n", "\n")
			if strings.HasPrefix(text, "---\n") {
				if end := strings.Index(text[4:], "\n---"); end >= 0 {
					var header struct {
						Description string `yaml:"description"`
					}
					if yaml.Unmarshal([]byte(text[4:4+end]), &header) == nil {
						meta.Description = header.Description
					}
				}
			}
			if len(meta.Description) > 4096 {
				meta.Description = BoundedText(meta.Description, 4096)
			}
			out = append(out, meta)
			seen[name] = true
		}
	}
	return out, nil
}

func (w *Worker) ProjectMeta(q protocol.ProjectMetaPull) (protocol.ProjectMeta, error) {
	_, dir, err := w.project(q.ProjectID)
	var out protocol.ProjectMeta
	if err != nil {
		return out, err
	}
	b, err := readMetaFile(dir, "AGENTS.md", 128<<10)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return out, err
	}
	out.HasAgentsMD = err == nil
	out.ProjectPath = dir
	if home, e := os.UserHomeDir(); e == nil {
		if rel, e := filepath.Rel(home, dir); e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			out.ProjectPath = "~/" + filepath.ToSlash(rel)
		}
	}
	out.AgentsMD = string(b)
	if q.IncludeContent {
		out.AgentsMD = BoundedText(out.AgentsMD, 64<<10)
	}
	out.HasOpenSpec = isDir(filepath.Join(dir, "openspec"))
	out.Skills, err = projectSkills(dir)
	if err == nil && q.IncludeContent {
		for i := range out.Skills {
			content, e := readMetaFile(dir, out.Skills[i].RelPath, 512<<10)
			if e != nil {
				return out, e
			}
			out.Skills[i].Content = BoundedText(string(content), 64<<10)
		}
	}
	return out, err
}

var objectID = regexp.MustCompile(`^[a-fA-F0-9]{4,64}$`)

// Diff 只接受内容编号；禁用外部 diff 和 textconv，限制响应大小。
func (w *Worker) Diff(ctx context.Context, q protocol.DiffRequest) (protocol.DiffResponse, error) {
	_, dir, err := w.project(q.ProjectID)
	if err != nil {
		return protocol.DiffResponse{}, err
	}
	return diffDir(ctx, dir, q)
}
func diffDir(ctx context.Context, dir string, q protocol.DiffRequest) (protocol.DiffResponse, error) {
	var out protocol.DiffResponse
	if !objectID.MatchString(q.BaselineCommit) || !objectID.MatchString(q.CandidateTreeHash) {
		return out, errors.New("diff 需要合法基准与候选内容编号")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "diff", "--no-ext-diff", "--no-textconv", q.BaselineCommit, q.CandidateTreeHash, "--")
	cmd.Dir = dir
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return out, err
	}
	if err = cmd.Start(); err != nil {
		return out, err
	}
	b, readErr := io.ReadAll(io.LimitReader(pipe, (512<<10)+1))
	out.Truncated = len(b) > 512<<10
	if out.Truncated {
		b = b[:512<<10]
		cancel()
	}
	err = cmd.Wait()
	if readErr != nil {
		return out, readErr
	}
	if err != nil && !out.Truncated {
		return out, fmt.Errorf("git diff 失败: %w", err)
	}
	out.Diff, out.Bytes = string(b), len(b)
	return out, nil
}

// BoundedText 包含截断提示在内不超过字节预算，并保持有效 UTF-8。
func BoundedText(text string, limit int) string {
	text = strings.ToValidUTF8(text, "�")
	if len(text) <= limit {
		return text
	}
	const suffix = "\n[内容超过上限，已截断]"
	end := limit - len(suffix)
	if end < 0 {
		return ""
	}
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + suffix
}
