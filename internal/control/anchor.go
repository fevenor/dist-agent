package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dist-agent/internal/defaults"
	"dist-agent/internal/worker"
)

func (s *Control) Anchor(p defaults.Project, baseURL string) error {
	if p.PrimaryHost == "control-local" || baseURL == "" || p.MCPBackend == "none" {
		return nil
	}
	if e := defaults.ValidRelative(p.RelPath); e != nil {
		return e
	}
	root := defaults.Expand(s.Config.ProjectsRoot)
	dir := filepath.Join(root, filepath.FromSlash(p.RelPath))
	// 创建前逐层检查已有父目录，保留业务工作副本和用户规则。
	existing := dir
	for {
		if _, e := os.Stat(existing); e == nil {
			real, e := filepath.EvalSymlinks(existing)
			if e != nil {
				return e
			}
			abs, _ := filepath.Abs(root)
			if canonical, e := filepath.EvalSymlinks(abs); e == nil {
				abs = canonical
			}
			rel, e := filepath.Rel(abs, real)
			if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return errors.New("锚点路径越出 projects_root")
			}
			break
		}
		next := filepath.Dir(existing)
		if next == existing {
			break
		}
		if existing == root {
			break
		}
		existing = next
	}
	if _, e := os.Stat(filepath.Join(dir, ".git")); e == nil {
		return errors.New("目标目录包含 Git 工作副本，未写入锚点")
	}
	instructions := []byte("# 远端项目锚点提示\n本目录由 dist-agent 管理，不包含业务源码。\n所有读取代码、搜索符号、查看 Git 状态及写入少量设计文档的操作，请调用 remote-project MCP；不要在本地空目录查找业务代码。\nCodex 使用前需在启动环境设置 DIST_AGENT_TOKEN（与 control.yaml 的 auth_token 相同）。\n")
	agents := filepath.Join(dir, "AGENTS.md")
	if old, e := os.ReadFile(agents); e == nil && !bytes.HasPrefix(old, []byte("# 远端项目锚点提示")) {
		return errors.New("已有 AGENTS.md 不是本工具生成的锚点，未覆盖")
	}
	endpoint := strings.TrimRight(baseURL, "/") + "/mcp/code/" + p.ID
	jsonPath := filepath.Join(dir, ".agents", "mcp_config.json")
	doc := map[string]any{}
	if old, e := os.ReadFile(jsonPath); e == nil {
		if e = json.Unmarshal(old, &doc); e != nil {
			return e
		}
	}
	servers, _ := doc["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers["remote-project"] = map[string]any{"url": endpoint, "headers": map[string]string{"Authorization": "Bearer " + s.Config.AuthToken}}
	doc["mcpServers"] = servers
	b, e := json.MarshalIndent(doc, "", "  ")
	if e != nil {
		return e
	}
	tomlPath := filepath.Join(dir, ".codex", "config.toml")
	old, _ := os.ReadFile(tomlPath)
	section := fmt.Sprintf("[mcp_servers.remote_project]\nurl = %q\nbearer_token_env_var = \"DIST_AGENT_TOKEN\"\n", endpoint)
	updated := replaceTOMLSection(string(old), "mcp_servers.remote_project", section)
	for target, data := range map[string][]byte{agents: instructions, jsonPath: b, tomlPath: []byte(updated)} {
		if existing, e := os.ReadFile(target); e == nil && bytes.Equal(existing, data) {
			continue
		}
		if e = worker.AtomicWrite(target, data, 0600); e != nil {
			return e
		}
	}
	return nil
}
func replaceTOMLSection(text, name, replacement string) string {
	lines := strings.Split(text, "\n")
	var out []string
	skip := false
	inserted := false
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			section := strings.Trim(t, "[]")
			skip = section == name || strings.HasPrefix(section, name+".")
			if skip && !inserted {
				out = append(out, strings.TrimSpace(replacement))
				inserted = true
			}
		}
		if !skip {
			out = append(out, line)
		}
	}
	if !inserted {
		out = append(out, strings.TrimSpace(replacement))
	}
	return strings.TrimSpace(strings.Join(out, "\n")) + "\n"
}
