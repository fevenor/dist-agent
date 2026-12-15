package protocol

import (
	"errors"
	"path"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// Reference 仅授权指定项目的有界只读操作，不携带可执行的项目指令。
type Reference struct {
	Project string   `json:"project" yaml:"project"`
	Access  string   `json:"access,omitempty" yaml:"access,omitempty"`
	Paths   []string `json:"paths,omitempty" yaml:"paths,omitempty"`
	Roles   []string `json:"roles,omitempty" yaml:"roles,omitempty"`
}

type BrowseCode struct {
	Host       string     `json:"host_id,omitempty"`
	Root       string     `json:"project_rel_path,omitempty"`
	Baseline   string     `json:"baseline_commit,omitempty"`
	Candidate  string     `json:"candidate_tree_hash,omitempty"`
	Source     string     `json:"source,omitempty"`
	Owner      string     `json:"owner_session_id,omitempty"`
	DispatchID string     `json:"dispatch_id,omitempty"`
	Project    string     `json:"project_id"`
	Action     string     `json:"action"`
	Path       string     `json:"path,omitempty"`
	Query      string     `json:"query,omitempty"`
	Offset     int        `json:"offset,omitempty"`
	Limit      int        `json:"limit,omitempty"`
	Reference  *Reference `json:"reference,omitempty"`
}

func (r Reference) Validate() error {
	if r.Project == "" || r.Access != "" && r.Access != "read" {
		return errors.New("参考项目仅支持 read")
	}
	for _, g := range r.Paths {
		if g == "" || strings.ContainsAny(g, "\\:\x00") || path.IsAbs(g) || path.Clean(g) != g || strings.HasPrefix(g, "..") || !doublestar.ValidatePattern(g) {
			return errors.New("参考项目需要合法的相对路径 glob")
		}
	}
	return nil
}

func (r Reference) Allows(name string, dir bool) bool {
	if path.IsAbs(name) || path.Clean(name) != name || strings.ContainsAny(name, "\\:\x00") || name == ".." || strings.HasPrefix(name, "../") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part != "." && strings.HasPrefix(part, ".") {
			return false
		}
	}
	if len(r.Paths) == 0 || name == "." && dir {
		return true
	}
	for _, g := range r.Paths {
		if ok, _ := doublestar.Match(g, name); ok {
			return true
		}
		if dir && globParent(g, name) {
			return true
		}
	}
	return false
}

// 父目录只能显示可能匹配的分支。最终文件始终需要通过完整 glob 匹配。
func globParent(pattern, name string) bool {
	for _, part := range strings.Split(name, "/") {
		token, rest, hasRest := strings.Cut(pattern, "/")
		if token == "**" {
			return true
		}
		ok, err := doublestar.Match(token, part)
		if !hasRest || err != nil || !ok {
			return false
		}
		pattern = rest
	}
	return true
}
