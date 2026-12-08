package control

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dist-agent/internal/worker"
)

type Bundle struct {
	Hash  string
	Data  []byte
	Files []string
}

func Hash(b []byte) string { h := sha256.Sum256(b); return "sha256:" + hex.EncodeToString(h[:]) }
func BuildBundle(root, bundle string) (Bundle, error) {
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	tw := tar.NewWriter(z)
	count := 0
	files := []string{}
	e := filepath.WalkDir(root, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return errors.New("同步源只允许普通文件")
		}
		rel, e := filepath.Rel(root, path)
		if e != nil {
			return e
		}
		rel = filepath.ToSlash(rel)
		if rel != "AGENTS.md" && rel != "global-mcp.yaml" && !strings.HasPrefix(rel, "skills/") {
			return errors.New("同步源存在非约定文件: " + rel)
		}
		if bundle == "walkthrough" && rel != "AGENTS.md" {
			return errors.New("走查同步源仅允许 AGENTS.md")
		}
		b, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		if len(b) > 8<<20 {
			return errors.New("同步文件过大")
		}
		if e = tw.WriteHeader(&tar.Header{Name: rel, Mode: 0600, Size: int64(len(b)), Typeflag: tar.TypeReg}); e != nil {
			return e
		}
		_, e = tw.Write(b)
		count++
		files = append(files, rel)
		return e
	})
	if e != nil {
		return Bundle{}, e
	}
	if count == 0 {
		return Bundle{}, os.ErrNotExist
	}
	if e = tw.Close(); e != nil {
		return Bundle{}, e
	}
	if e = z.Close(); e != nil {
		return Bundle{}, e
	}
	return Bundle{Hash: Hash(out.Bytes()), Data: out.Bytes(), Files: files}, nil
}
func (s *Control) BuildBundles() error {
	for _, name := range []string{"dev", "walkthrough"} {
		dir := "global-sync"
		if name == "walkthrough" {
			dir = "walkthrough-sync"
		}
		b, e := BuildBundle(filepath.Join(s.Home, dir), name)
		if errors.Is(e, os.ErrNotExist) {
			s.mu.Lock()
			delete(s.bundles, name)
			s.mu.Unlock()
			continue
		}
		if e != nil {
			return e
		}
		s.mu.Lock()
		s.bundles[name] = b
		s.mu.Unlock()
	}
	return nil
}
func (s *Control) syncHost(ctx context.Context, host string, force bool) error {
	s.mu.Lock()
	h, ok := s.hosts[host]
	bundle, exists := s.bundles[h.SyncBundle]
	s.mu.Unlock()
	if !ok || !exists || (!force && h.SyncHash == bundle.Hash) {
		return nil
	}
	if host == "control-local" {
		return nil
	}
	ctx, c := context.WithTimeout(ctx, 2*time.Minute)
	defer c()
	_, e := s.Call(ctx, host, "sync.trigger", worker.SyncRequest{Bundle: h.SyncBundle, SyncHash: bundle.Hash, BundleURL: s.downloadURLFor(host, "/v1/sync/"+h.SyncBundle+".tar.gz?hash="+url.QueryEscape(bundle.Hash))})
	return e
}
