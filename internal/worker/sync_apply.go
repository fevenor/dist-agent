package worker

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"gopkg.in/yaml.v3"
)

type SyncRequest struct {
	Bundle    string `json:"bundle"`
	SyncHash  string `json:"sync_hash"`
	BundleURL string `json:"bundle_url"`
}
type managedFile struct {
	Hash    string `json:"hash"`
	Before  []byte `json:"before,omitempty"`
	Existed bool   `json:"existed"`
}
type syncManifest struct {
	Files map[string]managedFile `json:"files"`
}

func digest(b []byte) string { h := sha256.Sum256(b); return "sha256:" + hex.EncodeToString(h[:]) }
func (w *Worker) download(ctx context.Context, raw string, limit int64) ([]byte, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("非法下载 URL")
	}
	control, e := url.Parse(w.Config.ControlWSURL)
	if e == nil && control.Host != "" && u.Host != control.Host {
		return nil, errors.New("下载地址必须属于已配置 control")
	}
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Authorization", "Bearer "+w.Config.AuthToken)
	client := http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error { return errors.New("下载不允许重定向") }}
	resp, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("下载失败: HTTP %d", resp.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(b)) > limit {
		return nil, errors.New("下载超过大小限制")
	}
	return b, e
}
func unpackSync(b []byte, bundle string) (map[string][]byte, error) {
	z, e := gzip.NewReader(bytes.NewReader(b))
	if e != nil {
		return nil, e
	}
	defer z.Close()
	tr := tar.NewReader(io.LimitReader(z, 64<<20))
	files := map[string][]byte{}
	var total int64
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		name := path.Clean(h.Name)
		if name == "." && h.Typeflag == tar.TypeDir {
			continue
		}
		if name != h.Name || strings.Contains(name, `\`) || strings.Contains(name, ":") || strings.HasPrefix(name, "/") || name == ".." || strings.HasPrefix(name, "../") {
			return nil, errors.New("同步包路径非法")
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		if h.Typeflag != tar.TypeReg {
			return nil, errors.New("同步包仅允许普通文件")
		}
		if name != "AGENTS.md" && name != "global-mcp.yaml" && !strings.HasPrefix(name, "skills/") {
			return nil, fmt.Errorf("未允许的同步文件 %s", name)
		}
		if bundle == "walkthrough" && name != "AGENTS.md" {
			return nil, errors.New("走查同步包只允许 AGENTS.md")
		}
		total += h.Size
		if h.Size < 0 || h.Size > 8<<20 || total > 32<<20 {
			return nil, errors.New("同步包超过大小限制")
		}
		if _, exists := files[name]; exists {
			return nil, errors.New("重复同步文件")
		}
		data, e := io.ReadAll(tr)
		if e != nil {
			return nil, e
		}
		files[name] = data
	}
	return files, nil
}

// ApplySync 只写本功能拥有的文件或配置段，备份原内容并在冲突时明确拒绝覆盖。
func (w *Worker) ApplySync(ctx context.Context, q SyncRequest) error {
	w.syncMu.Lock()
	defer w.syncMu.Unlock()
	if q.Bundle != "dev" && q.Bundle != "walkthrough" {
		return errors.New("非法同步组")
	}
	b, e := w.download(ctx, q.BundleURL, 32<<20)
	if e != nil {
		return e
	}
	if digest(b) != q.SyncHash {
		return errors.New("同步包 SHA-256 不一致")
	}
	files, e := unpackSync(b, q.Bundle)
	if e != nil {
		return e
	}
	if e == nil {
		if _, ok := files["AGENTS.md"]; !ok {
			return errors.New("同步包缺少 AGENTS.md")
		}
	}
	userHome, e := os.UserHomeDir()
	if e != nil {
		return e
	}
	if root := os.Getenv("DIST_AGENT_SYNC_HOME"); root != "" {
		userHome = root
	}
	manifestPath := filepath.Join(w.Home, "synced", "manifest.json")
	m := syncManifest{Files: map[string]managedFile{}}
	if old, e := os.ReadFile(manifestPath); e == nil {
		if e = json.Unmarshal(old, &m); e != nil {
			return e
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	desired := map[string][]byte{}
	if rules, ok := files["AGENTS.md"]; ok {
		root := filepath.Join(userHome, ".agents", "AGENTS.md")
		if p, e := filepath.EvalSymlinks(root); e == nil {
			root = p
		}
		prior := []byte{}
		if old, ok := m.Files[root]; ok {
			prior = old.Before
		} else if old, e := os.ReadFile(root); e == nil {
			prior = old
		}
		if q.Bundle == "walkthrough" && len(bytes.TrimSpace(prior)) > 0 {
			return errors.New("走查账户已有非本工具管理的全局规则；请使用干净账户或人工核对后同步")
		}
		desired[root] = append(append(append([]byte{}, prior...), []byte("\n<!-- dist-agent:start -->\n")...), append(rules, []byte("\n<!-- dist-agent:end -->\n")...)...)
		for _, name := range []string{".codex/AGENTS.md", ".gemini/GEMINI.md", ".dsh/AGENTS.md"} {
			target := filepath.Join(userHome, filepath.FromSlash(name))
			if real, e := filepath.EvalSymlinks(target); e == nil && real == root {
				continue
			}
			old, e := os.ReadFile(target)
			if e != nil && !errors.Is(e, os.ErrNotExist) {
				return e
			}
			if managed, ok := m.Files[target]; ok {
				old = managed.Before
			}
			if q.Bundle == "walkthrough" && len(bytes.TrimSpace(old)) > 0 {
				return fmt.Errorf("走查账户存在已有规则: %s", target)
			}
			desired[target] = append(append(append([]byte{}, old...), []byte("\n<!-- dist-agent:start -->\n")...), append(rules, []byte("\n<!-- dist-agent:end -->\n")...)...)
		}
	}
	for name, data := range files {
		if strings.HasPrefix(name, "skills/") {
			for _, base := range []string{".agents", ".codex", ".gemini", ".dsh"} {
				target := filepath.Join(userHome, base, filepath.FromSlash(name))
				if old, e := os.ReadFile(target); e == nil {
					if _, owned := m.Files[target]; !owned && !bytes.Equal(old, data) {
						return fmt.Errorf("已有 Skill 冲突，未覆盖: %s", target)
					}
				}
				desired[target] = data
			}
		}
	}
	if raw, ok := files["global-mcp.yaml"]; ok {
		var doc struct {
			Servers map[string]map[string]any `yaml:"mcpServers"`
		}
		if e = yaml.Unmarshal(raw, &doc); e != nil {
			return e
		}
		if len(doc.Servers) == 0 {
			return errors.New("global-mcp.yaml 需要 mcpServers 映射")
		}
		target := filepath.Join(userHome, ".gemini", "config", "mcp_config.json")
		var base []byte
		if owned, ok := m.Files[target]; ok {
			base = owned.Before
		} else {
			base, _ = os.ReadFile(target)
		}
		var root map[string]any
		if len(base) > 0 {
			if e = json.Unmarshal(base, &root); e != nil {
				return e
			}
		}
		if root == nil {
			root = map[string]any{}
		}
		servers, _ := root["mcpServers"].(map[string]any)
		if servers == nil {
			servers = map[string]any{}
		}
		for name, value := range doc.Servers {
			if !defaults.ValidID(name) || len(name) > 32 {
				return errors.New("MCP 名称需要为不超过 32 字符的字母数字短横线标识")
			}
			servers[name] = value
		}
		root["mcpServers"] = servers
		desired[target], _ = json.MarshalIndent(root, "", "  ")
		target = filepath.Join(userHome, ".codex", "config.toml")
		if owned, ok := m.Files[target]; ok {
			base = owned.Before
		} else {
			base, _ = os.ReadFile(target)
		}
		var add strings.Builder
		for _, name := range sortedKeys(doc.Servers) {
			base = []byte(removeTOMLServer(string(base), name))
			add.WriteString("\n[mcp_servers." + strconv.Quote(name) + "]\n")
			server := doc.Servers[name]
			for _, key := range []string{"command", "args", "url", "bearer_token_env_var", "env", "env_http_headers", "headers"} {
				if value, ok := server[key]; ok {
					if key == "headers" {
						key = "http_headers"
					}
					encoded, e := tomlValue(value)
					if e != nil {
						return e
					}
					add.WriteString(key + " = " + encoded + "\n")
				}
			}
		}
		desired[target] = append(append([]byte{}, base...), []byte(add.String())...)
		// 在已有 Cordis patch 后追加本功能的条目，保留原配置。
		target = filepath.Join(userHome, ".dsh", "cordis.patch.yml")
		if owned, ok := m.Files[target]; ok {
			base = owned.Before
		} else {
			base, _ = os.ReadFile(target)
		}
		patch := []any{}
		for _, name := range sortedKeys(doc.Servers) {
			cfg := map[string]any{"serverName": name}
			for k, v := range doc.Servers[name] {
				cfg[k] = v
			}
			if _, ok := cfg["url"]; ok {
				cfg["transport"] = "streamable-http"
			} else {
				cfg["transport"] = "stdio"
			}
			patch = append(patch, map[string]any{"insert": []any{map[string]any{"id": "dist-global-" + name, "name": "@deepseek-ai/dsh-mcp-client", "config": cfg}}})
		}
		addition, e := yaml.Marshal(patch)
		if e != nil {
			return e
		}
		desired[target] = append(append(append([]byte{}, base...), '\n'), addition...)
	}
	for name, data := range files {
		desired[filepath.Join(w.Home, "synced", q.Bundle, filepath.FromSlash(name))] = data
	}
	// 已有入口软链接继续使用；写入其真实目标，避免原子替换把链接变为副本。
	normalized := map[string][]byte{}
	for target, data := range desired {
		resolved, err := resolveWriteTarget(target)
		if err != nil {
			return err
		}
		if previous, ok := normalized[resolved]; ok && !bytes.Equal(previous, data) {
			return fmt.Errorf("多个配置入口指向同一文件但内容冲突: %s", resolved)
		}
		normalized[resolved] = data
	}
	desired = normalized
	// 先验证全部文件，再执行写入；任何中途错误恢复本轮原内容。
	released := map[string]bool{}
	before := map[string]managedFile{}
	next := syncManifest{Files: map[string]managedFile{}}
	for target, old := range m.Files {
		current, e := os.ReadFile(target)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
		if e != nil || digest(current) != old.Hash {
			return fmt.Errorf("同步文件已被本机修改，未覆盖: %s", target)
		}
		before[target] = managedFile{Before: current, Existed: true}
		if _, keep := desired[target]; !keep && old.Existed {
			desired[target] = old.Before
			released[target] = true
		}
	}
	for target, data := range desired {
		current, e := os.ReadFile(target)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
		before[target] = managedFile{Before: current, Existed: e == nil}
		old, owned := m.Files[target]
		if !owned {
			old = managedFile{Before: current, Existed: e == nil}
		}
		old.Hash = digest(data)
		if !released[target] {
			next.Files[target] = old
		}
	}
	backup := filepath.Join(w.Home, "sync-backups", time.Now().UTC().Format("20060102T150405.000000000"))
	if e = WriteJSON(filepath.Join(backup, "before.json"), before); e != nil {
		return e
	}
	rollback := func() {
		for target, old := range before {
			if old.Existed {
				_ = AtomicWrite(target, old.Before, 0600)
			} else {
				_ = os.Remove(target)
			}
		}
	}
	for target, data := range desired {
		if e = AtomicWrite(target, data, 0600); e != nil {
			rollback()
			return e
		}
	}
	for target, old := range m.Files {
		if _, ok := desired[target]; !ok && !old.Existed {
			if e = os.Remove(target); e != nil && !errors.Is(e, os.ErrNotExist) {
				rollback()
				return e
			}
		}
	}
	if e = WriteJSON(manifestPath, next); e != nil {
		rollback()
		return e
	}
	w.mu.Lock()
	w.policy.SyncHash = q.SyncHash
	e = w.savePolicy()
	w.mu.Unlock()
	w.send("host.hello", w.Hello())
	return e
}
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
func tomlValue(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return strconv.Quote(x), nil
	case bool:
		if x {
			return "true", nil
		}
		return "false", nil
	case []any:
		out := []string{}
		for _, v := range x {
			s, e := tomlValue(v)
			if e != nil {
				return "", e
			}
			out = append(out, s)
		}
		return "[" + strings.Join(out, ", ") + "]", nil
	case map[string]any:
		out := []string{}
		for _, k := range sortedKeys(x) {
			s, e := tomlValue(x[k])
			if e != nil {
				return "", e
			}
			out = append(out, strconv.Quote(k)+" = "+s)
		}
		return "{ " + strings.Join(out, ", ") + " }", nil
	default:
		return "", fmt.Errorf("不支持的 MCP 配置值 %T", v)
	}
}

func removeTOMLServer(text, name string) string {
	out := []string{}
	skip := false
	for _, line := range strings.Split(text, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "[") {
			section := strings.Trim(trim, "[]")
			plain := "mcp_servers." + name
			quoted := "mcp_servers." + strconv.Quote(name)
			skip = section == plain || section == quoted || strings.HasPrefix(section, plain+".") || strings.HasPrefix(section, quoted+".")
		}
		if !skip {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n")) + "\n"
}

func resolveWriteTarget(target string) (string, error) {
	current := target
	tail := []string{}
	for {
		info, e := os.Lstat(current)
		if e == nil {
			real, e := filepath.EvalSymlinks(current)
			if e != nil {
				return "", e
			}
			if len(tail) > 0 && !info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
				return "", errors.New("同步目标父路径不是目录")
			}
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return real, nil
		}
		if !errors.Is(e, os.ErrNotExist) {
			return "", e
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", e
		}
		tail = append(tail, filepath.Base(current))
		current = parent
	}
}
