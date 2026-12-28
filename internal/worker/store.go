package worker

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

// Run 是执行端的恢复事实；执行进程负责后台任务的最终落盘。
type Run struct {
	InvalidSentinel   bool                               `json:"invalid_sentinel,omitempty"`
	RuntimeEnv        []string                           `json:"runtime_env,omitempty"`
	RuntimeMCPServers []acpMCPServerSpec                 `json:"runtime_mcp_servers,omitempty"` // 按需挂载的会话级 MCP（仅本次任务有效）。
	ReadOnlySandbox   string                             `json:"read_only_sandbox,omitempty"`   // bwrap | whitelist-fallback | native
	BwrapPath         string                             `json:"bwrap_path,omitempty"`
	Request           protocol.TaskDispatch              `json:"request"`
	Prompt            string                             `json:"prompt,omitempty"`
	Template          defaults.AgentTemplate             `json:"template,omitempty"`
	ProjectDir        string                             `json:"project_dir"`
	PreTreeHash       string                             `json:"pre_tree_hash,omitempty"`    // 本派单启动瞬间的工作树快照或目录指纹，用于计算单次派单的增量改动。
	PreFileDigests    map[string]string                  `json:"pre_file_digests,omitempty"` // 非 Git 目录启动前各文件 SHA-256，用于计算本轮增量改动。
	PreHead           string                             `json:"pre_head,omitempty"`
	PreEmpty          bool                               `json:"pre_empty,omitempty"`
	CreatedAt         time.Time                          `json:"created_at"`
	UpdatedAt         time.Time                          `json:"updated_at"`
	StartedAt         time.Time                          `json:"started_at,omitempty"`
	DeadlineAt        time.Time                          `json:"deadline_at,omitempty"`
	DeadlineRevision  int                                `json:"deadline_revision,omitempty"`
	LastProgressAt    time.Time                          `json:"last_progress_at,omitempty"`
	TimeoutSource     string                             `json:"timeout_source,omitempty"`
	AppliedOps        map[string]protocol.ExtendResponse `json:"applied_ops,omitempty"`
	RunnerPID         int                                `json:"runner_pid,omitempty"`
	ProcessPID        int                                `json:"process_pid,omitempty"`
	Stage             string                             `json:"stage"`
	Event             protocol.TaskEvent                 `json:"event"`
}
type Store struct{ Home string }

func (s Store) Path(id string) string   { return filepath.Join(s.Home, "runs", id+".json") }
func (s Store) LogDir(id string) string { return filepath.Join(s.Home, "logs", id) }
func (s Store) Read(id string) (Run, error) {
	var r Run
	if !defaults.ValidID(id) {
		return r, errors.New("非法 dispatch_id")
	}
	b, e := os.ReadFile(s.Path(id))
	if errors.Is(e, os.ErrNotExist) {
		b, e = os.ReadFile(filepath.Join(s.Home, "runs", "archive", id+".json"))
	}
	if e == nil {
		e = json.Unmarshal(b, &r)
	}
	return r, e
}
func (s Store) Save(r *Run) error {
	r.UpdatedAt = time.Now().UTC()
	return WriteJSON(s.Path(r.Request.DispatchID), r)
}
func (s Store) Create(r *Run) error {
	r.CreatedAt = time.Now().UTC()
	r.UpdatedAt = r.CreatedAt
	b, e := json.MarshalIndent(r, "", "  ")
	if e != nil {
		return e
	}
	return writeAtomic(s.Path(r.Request.DispatchID), b, 0600, true)
}
func (s Store) Active() ([]Run, error) {
	dir := filepath.Join(s.Home, "runs")
	files, e := os.ReadDir(dir)
	if errors.Is(e, os.ErrNotExist) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	out := make([]Run, 0, len(files))
	for _, entry := range files {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		f := filepath.Join(dir, entry.Name())
		b, e := os.ReadFile(f)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return nil, e
		}
		var r Run
		if e = json.Unmarshal(b, &r); e != nil {
			quarantine := filepath.Join(dir, "quarantine")
			if err := os.MkdirAll(quarantine, 0700); err != nil {
				return nil, err
			}
			dst := filepath.Join(quarantine, fmt.Sprintf("%s.%d", entry.Name(), time.Now().UnixNano()))
			// 扫描期间执行器可能已原子替换文件，避免隔离刚写入的正常记录。
			current, err := os.ReadFile(f)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			r = Run{}
			if json.Unmarshal(current, &r) == nil {
				out = append(out, r)
				continue
			}
			if err = os.Rename(f, dst); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return nil, err
			}
			log.Printf("警告：损坏的任务文件 %s 已隔离至 %s：%v", f, dst, e)
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// RecentArchived 复用有界归档；损坏或删除中的文件不阻断主机上线。
func (s Store) RecentArchived(now time.Time) ([]Run, error) {
	files, err := filepath.Glob(filepath.Join(s.Home, "runs", "archive", "*.json"))
	if err != nil {
		return nil, err
	}
	runs := []Run{}
	for _, name := range files {
		info, err := os.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(name)
		var r Run
		if err != nil || json.Unmarshal(b, &r) != nil || !protocol.IsTerminal(r.Event.Event) || !defaults.ValidID(r.Request.DispatchID) {
			continue
		}
		if r.UpdatedAt.IsZero() {
			r.UpdatedAt = info.ModTime().UTC()
		}
		if now.Sub(r.UpdatedAt) > defaults.ArchiveMaxAge {
			continue
		}
		runs = append(runs, r)
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].UpdatedAt.Equal(runs[j].UpdatedAt) {
			return runs[i].Request.DispatchID < runs[j].Request.DispatchID
		}
		return runs[i].UpdatedAt.After(runs[j].UpdatedAt)
	})
	if len(runs) > defaults.ArchiveMaxCount {
		runs = runs[:defaults.ArchiveMaxCount]
	}
	return runs, nil
}
func (s Store) Ack(id string) error {
	r, e := s.Read(id)
	if e != nil {
		return e
	}
	if !protocol.IsTerminal(r.Event.Event) {
		return errors.New("非终态任务不能归档")
	}
	dir := filepath.Join(s.Home, "runs", "archive")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	if e = os.Rename(s.Path(id), filepath.Join(dir, id+".json")); e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	_ = os.RemoveAll(filepath.Join(s.Home, "runs", id+".claim"))
	_ = os.Remove(filepath.Join(s.Home, "runs", id+".cancel"))
	if !r.InvalidSentinel {
		_ = os.Remove(filepath.Join(s.Home, "runs", id+".done"))
	}
	return s.Cleanup(time.Now())
}
func (s Store) Cleanup(now time.Time) error {
	dir := filepath.Join(s.Home, "runs", "archive")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	var files []os.FileInfo
	for _, v := range entries {
		if v.IsDir() || filepath.Ext(v.Name()) != ".json" {
			continue
		}
		i, e := v.Info()
		if e != nil {
			return e
		}
		files = append(files, i)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().After(files[j].ModTime()) })
	for i, f := range files {
		if i < defaults.ArchiveMaxCount && now.Sub(f.ModTime()) <= defaults.ArchiveMaxAge {
			continue
		}
		if e = os.Remove(filepath.Join(dir, f.Name())); e != nil {
			return e
		}
		id := f.Name()[:len(f.Name())-5]
		if defaults.ValidID(id) {
			_ = os.RemoveAll(s.LogDir(id))
			_ = os.RemoveAll(filepath.Join(s.Home, "runtime", "runs", id))
		}
	}
	return nil
}
func WriteJSON(path string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	return AtomicWrite(path, b, 0600)
}
func AtomicWrite(path string, b []byte, mode os.FileMode) error {
	return writeAtomic(path, b, mode, false)
}
func writeAtomic(path string, b []byte, mode os.FileMode, exclusive bool) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".dist-agent-*.tmp")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(mode); e == nil {
		_, e = f.Write(b)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if exclusive {
		return os.Link(f.Name(), path)
	}
	return os.Rename(f.Name(), path)
}
