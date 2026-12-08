package worker

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
)

type SyncRequest struct {
	Bundle    string `json:"bundle"`
	SyncHash  string `json:"sync_hash"`
	BundleURL string `json:"bundle_url"`
}

func digest(b []byte) string { h := sha256.Sum256(b); return "sha256:" + hex.EncodeToString(h[:]) }
func (w *Worker) download(ctx context.Context, raw string, limit int64) ([]byte, error) {
	u, e := w.downloadURL(raw)
	if e != nil {
		return nil, e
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

// ApplySync 只在 dist-agent 自己的目录中原子替换完整同步包。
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
	if _, ok := files["AGENTS.md"]; !ok {
		return errors.New("同步包缺少 AGENTS.md")
	}
	root := filepath.Join(w.Home, "synced")
	if e = os.MkdirAll(root, 0700); e != nil {
		return e
	}
	tmp, e := os.MkdirTemp(root, ".sync-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	for name, data := range files {
		if e = AtomicWrite(filepath.Join(tmp, filepath.FromSlash(name)), data, 0600); e != nil {
			return e
		}
	}
	target, backup := filepath.Join(root, q.Bundle), filepath.Join(root, "."+q.Bundle+".old")
	if e = os.RemoveAll(backup); e != nil {
		return e
	}
	hadOld := false
	if _, e = os.Lstat(target); e == nil {
		if e = os.Rename(target, backup); e != nil {
			return e
		}
		hadOld = true
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if e = os.Rename(tmp, target); e != nil {
		if hadOld {
			_ = os.Rename(backup, target)
		}
		return e
	}
	w.mu.Lock()
	oldHash, oldBundle := w.policy.SyncHash, w.policy.SyncBundle
	w.policy.SyncHash, w.policy.SyncBundle = q.SyncHash, q.Bundle
	e = w.savePolicy()
	if e != nil {
		w.policy.SyncHash, w.policy.SyncBundle = oldHash, oldBundle
	}
	w.mu.Unlock()
	if e != nil {
		_ = os.RemoveAll(target)
		if hadOld {
			_ = os.Rename(backup, target)
		}
		return e
	}
	_ = os.RemoveAll(backup)
	w.send("host.hello", w.Hello())
	return nil
}

// 旧版绝对 URL 仅用于提取路径；实际请求永远发往配置的 control。
func (w *Worker) downloadURL(raw string) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil || u.User != nil || u.Fragment != "" || (u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("非法下载 URL")
	}
	if path.Clean(u.Path) != u.Path || strings.Contains(u.Path, `\`) || (!strings.HasPrefix(u.Path, "/v1/sync/") && !strings.HasPrefix(u.Path, "/v1/releases/")) {
		return nil, errors.New("下载路径不允许")
	}
	control, e := url.Parse(w.Config.ControlWSURL)
	if e != nil || control.Host == "" || control.User != nil {
		return nil, errors.New("缺少合法 control_ws_url")
	}
	switch control.Scheme {
	case "ws":
		control.Scheme = "http"
	case "wss":
		control.Scheme = "https"
	default:
		return nil, errors.New("control_ws_url 协议非法")
	}
	control.Path, control.RawPath, control.RawQuery, control.Fragment = u.Path, u.RawPath, u.RawQuery, ""
	return control, nil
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
