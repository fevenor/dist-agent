package defaults

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"dist-agent/internal/protocol"
	"gopkg.in/yaml.v3"
)

type Host struct {
	DisplayName string `yaml:"display_name" json:"display_name"`
	SyncBundle  string `yaml:"sync_bundle" json:"sync_bundle"`
}
type Project struct {
	References  []protocol.Reference `yaml:"references,omitempty" json:"references,omitempty"`
	Workflow    string               `yaml:"workflow,omitempty" json:"workflow,omitempty"`
	ID          string               `yaml:"id" json:"id"`
	RelPath     string               `yaml:"rel_path" json:"rel_path"`
	PrimaryHost string               `yaml:"primary_host" json:"primary_host"`
	MCPBackend  string               `yaml:"mcp_backend" json:"mcp_backend"`
}

// CUAOperatorConfig 定义外层 CUA 点火助手使用的固定视觉模型与最大步数。
type CUAOperatorConfig struct {
	Model    string `yaml:"model,omitempty" json:"model,omitempty"`
	Provider string `yaml:"provider,omitempty" json:"provider,omitempty"`
	MaxSteps int    `yaml:"max_steps,omitempty" json:"max_steps,omitempty"`
}

// DesktopAppSpec 描述受控桌面应用（surface=desktop）的展示名与可选静态模型清单。
type DesktopAppSpec struct {
	DisplayName string                     `yaml:"display_name,omitempty" json:"display_name,omitempty"`
	Models      []protocol.ModelCapability `yaml:"models,omitempty" json:"models,omitempty"`
}

type ControlConfig struct {
	NoProgressMin int `yaml:"no_progress_min,omitempty" json:"no_progress_min,omitempty"`
	// 空串表示关闭，序列化时不得省略为默认值。
	SyncCron           string             `yaml:"sync_cron"`
	ProjectsRoot       string             `yaml:"projects_root"`
	ControlListen      string             `yaml:"control_listen"`
	LocalAPI           string             `yaml:"local_api"`
	AuthToken          string             `yaml:"auth_token"`
	DefaultPrimaryHost string             `yaml:"default_primary_host"`
	DefaultMCPBackend  string             `yaml:"default_mcp_backend"`
	CUAOperator        *CUAOperatorConfig `yaml:"cua_operator,omitempty" json:"cua_operator,omitempty"`
	Hosts              map[string]Host    `yaml:"hosts"`
}
type Overrides struct {
	AgentTemplates map[string]AgentTemplate  `yaml:"agent_templates"`
	MCPUpstreams   map[string]MCPUpstream    `yaml:"mcp_upstreams"`
	DesktopApps    map[string]DesktopAppSpec `yaml:"desktop_apps,omitempty"`
}
type WorkerConfig struct {
	MaxCodeProcesses  int       `yaml:"max_code_processes"`
	HostID            string    `yaml:"host_id"`
	ControlWSURL      string    `yaml:"control_ws_url"`
	AuthToken         string    `yaml:"auth_token"`
	HTTPListen        string    `yaml:"http_listen"`
	MCPBaseURL        string    `yaml:"mcp_base_url"`
	ProjectsRoot      string    `yaml:"projects_root"`
	CUAEnabled        *bool     `yaml:"cua_enabled"`
	DisabledHarnesses []string  `yaml:"disabled_harnesses,omitempty" json:"disabled_harnesses,omitempty"`
	Overrides         Overrides `yaml:"overrides"`
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

func ValidID(s string) bool { return identifier.MatchString(s) && s != "." && s != ".." }
func Home() string {
	if s := os.Getenv("DIST_AGENT_HOME"); s != "" {
		return Expand(s)
	}
	return Expand("~/.dist-agent")
}
func Expand(s string) string {
	if s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		h, _ := os.UserHomeDir()
		return filepath.Join(h, strings.TrimPrefix(strings.TrimPrefix(s, "~"), "/"))
	}
	return filepath.Clean(s)
}
func LoadControl(path string) (ControlConfig, error) {
	c := ControlConfig{NoProgressMin: 10, SyncCron: "0 9,21 * * *", ProjectsRoot: Expand("~/projects"), ControlListen: "0.0.0.0:7700", LocalAPI: "127.0.0.1:7701", DefaultMCPBackend: "serena", Hosts: map[string]Host{}}
	if err := readYAML(path, &c); err != nil {
		return c, err
	}
	if c.NoProgressMin < 0 {
		return c, errors.New("no_progress_min 不可为负")
	}
	if c.CUAOperator != nil && c.CUAOperator.MaxSteps < 0 {
		return c, errors.New("cua_operator.max_steps 不可为负")
	}
	c.ProjectsRoot = Expand(c.ProjectsRoot)
	if c.AuthToken == "" {
		return c, errors.New("control.yaml 缺少 auth_token")
	}
	host, _, err := net.SplitHostPort(c.LocalAPI)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return c, errors.New("local_api 必须为环回 IP 地址和端口")
	}
	for id, h := range c.Hosts {
		if !ValidID(id) {
			return c, fmt.Errorf("非法主机标识 %q", id)
		}
		if h.SyncBundle == "" {
			h.SyncBundle = "dev"
		}
		if h.SyncBundle != "dev" && h.SyncBundle != "walkthrough" {
			return c, fmt.Errorf("非法同步组 %q", h.SyncBundle)
		}
		c.Hosts[id] = h
	}
	return c, nil
}
func LoadWorker(path string) (WorkerConfig, error) {
	c := WorkerConfig{HTTPListen: "0.0.0.0:7710", ProjectsRoot: Expand("~/projects")}
	if err := readYAML(path, &c); err != nil {
		return c, err
	}
	c.ProjectsRoot = Expand(c.ProjectsRoot)
	if c.MaxCodeProcesses < 0 {
		return c, errors.New("max_code_processes 不可为负")
	}
	if !ValidID(c.HostID) || c.AuthToken == "" {
		return c, errors.New("worker.yaml 需要合法 host_id 和 auth_token")
	}
	u, err := url.Parse(c.ControlWSURL)
	if err != nil || u.Host == "" || (u.Scheme != "ws" && u.Scheme != "wss") {
		return c, errors.New("control_ws_url 必须是 ws/wss URL")
	}
	return c, nil
}

// LoadControlLocalWorker 读取主控本机可选的 ~/.dist-agent/control-local/worker.yaml：只取桌面探测与运行相关的
// 可选字段（cua_enabled / disabled_harnesses / overrides / max_code_processes），host_id、鉴权、监听地址与项目根目录
// 一律由主控强制指定。文件不存在时返回零值配置。
func LoadControlLocalWorker(path string) (WorkerConfig, error) {
	var c WorkerConfig
	if err := readYAML(path, &c); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return WorkerConfig{}, nil
		}
		return c, err
	}
	if c.MaxCodeProcesses < 0 {
		return c, errors.New("max_code_processes 不可为负")
	}
	for name := range c.Overrides.DesktopApps {
		if !ValidID(name) {
			return c, fmt.Errorf("overrides.desktop_apps %q 非法", name)
		}
	}
	for _, name := range c.DisabledHarnesses {
		if strings.TrimSpace(name) == "" {
			return c, errors.New("disabled_harnesses 含空标识")
		}
	}
	return WorkerConfig{MaxCodeProcesses: c.MaxCodeProcesses, CUAEnabled: c.CUAEnabled, DisabledHarnesses: c.DisabledHarnesses, Overrides: c.Overrides}, nil
}
func LoadProjects(path string) ([]Project, error) {
	var v struct {
		Projects []Project `yaml:"projects"`
	}
	err := readYAML(path, &v)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	for _, p := range v.Projects {
		if p.Workflow != "" && !ValidID(p.Workflow) {
			return nil, fmt.Errorf("非法工作流 %s", p.Workflow)
		}
		if !ValidID(p.ID) {
			return nil, fmt.Errorf("非法项目标识 %q", p.ID)
		}
		seen := map[string]bool{}
		for _, r := range p.References {
			if !ValidID(r.Project) || seen[r.Project] || p.ID == r.Project || !validNames(r.Roles) || r.Validate() != nil {
				return nil, fmt.Errorf("项目 %s 的参考配置无效", p.ID)
			}
			seen[r.Project] = true
		}
		if err := ValidRelative(p.RelPath); err != nil {
			return nil, err
		}
	}
	return v.Projects, err
}
func readYAML(path string, out any) error {
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return yaml.Unmarshal(b, out)
}
func ValidRelative(s string) error {
	if s == "" || filepath.IsAbs(s) || strings.Contains(s, `\`) || strings.Contains(s, ":") {
		return fmt.Errorf("非法项目相对路径 %q", s)
	}
	for _, p := range strings.Split(s, "/") {
		if p == ".." || p == "." || p == "" {
			return fmt.Errorf("非法项目相对路径 %q", s)
		}
	}
	return nil
}

// ProjectDir 同时核对词法路径与软链接，防止项目路径穿出约定根目录。
func ProjectDir(root, relative string) (string, error) {
	if err := ValidRelative(relative); err != nil {
		return "", err
	}
	root = Expand(root)
	r, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if real, e := filepath.EvalSymlinks(r); e == nil {
		r = real
	}
	p := filepath.Join(r, filepath.FromSlash(relative))
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(r, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("项目路径越出 projects_root")
	}
	return real, nil
}
