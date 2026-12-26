package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"dist-agent/internal/protocol"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"dist-agent/internal/defaults"
	"dist-agent/internal/worker"
	"gopkg.in/yaml.v3"
)

const defaultActivePreset = "balanced-mix"

// PersistedState 描述 ~/.dist-agent/state.json 中保存的轻量热偏好。
type PersistedState struct {
	ActivePreset string `json:"active_preset"`
}

func (s *Control) stateFilePath() string {
	return filepath.Join(s.Home, "state.json")
}

func (s *Control) loadPersistedState() error {
	b, err := os.ReadFile(s.stateFilePath())
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(bytes.TrimSpace(b)) == 0) {
		s.mu.Lock()
		s.activePreset = defaultActivePreset
		s.mu.Unlock()
		return nil
	}
	if err != nil {
		return err
	}
	var st PersistedState
	if err := json.Unmarshal(b, &st); err != nil {
		return err
	}
	s.mu.Lock()
	s.activePreset = strings.TrimSpace(st.ActivePreset)
	if s.activePreset == "" {
		s.activePreset = defaultActivePreset
	}
	s.mu.Unlock()
	return nil
}

func (s *Control) loadAgentsV2OrDefault() (defaults.AgentsV2, error) {
	agents, _, err := defaults.LoadAgentsV2(s.Home)
	if err == nil {
		return agents, nil
	}
	// 旧版 harnesses/executors 结构的测试或过渡文件回退内置默认配置，避免阻塞目录查询。
	if strings.Contains(err.Error(), "旧版 harnesses/executors") {
		return defaults.DefaultAgentsV2(), nil
	}
	return defaults.DefaultAgentsV2(), err
}

func (s *Control) effectiveActivePresetLocked(agents defaults.AgentsV2) string {
	cand := strings.TrimSpace(s.activePreset)
	if cand == "" {
		cand = defaultActivePreset
	}
	if _, ok := agents.Presets[cand]; ok {
		return cand
	}
	if _, ok := agents.Presets[defaultActivePreset]; ok {
		return defaultActivePreset
	}
	if len(agents.Presets) == 0 {
		return ""
	}
	keys := make([]string, 0, len(agents.Presets))
	for k := range agents.Presets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys[0]
}

// SetActivePreset 校验预设存在后持久化到 ~/.dist-agent/state.json。
func (s *Control) SetActivePreset(preset string) (string, error) {
	preset = strings.TrimSpace(preset)
	if !defaults.ValidID(preset) {
		return "", errors.New("需要合法的预设标识 preset")
	}
	agents, err := s.loadAgentsV2OrDefault()
	if err != nil {
		return "", err
	}
	if _, ok := agents.Presets[preset]; !ok {
		return "", fmt.Errorf("未知模型预设 %q", preset)
	}
	b, err := json.MarshalIndent(PersistedState{ActivePreset: preset}, "", "  ")
	if err != nil {
		return "", err
	}
	if err := worker.AtomicWrite(s.stateFilePath(), append(b, '\n'), 0600); err != nil {
		return "", err
	}
	s.mu.Lock()
	s.activePreset = preset
	s.mu.Unlock()
	return preset, nil
}

func (s *Control) harnessesMapLocked() map[string][]protocol.HarnessCapability {
	out := make(map[string][]protocol.HarnessCapability, len(s.hosts))
	for id, h := range s.hosts {
		if len(h.Harnesses) == 0 {
			out[id] = []protocol.HarnessCapability{}
			continue
		}
		out[id] = slices.Clone(h.Harnesses)
	}
	return out
}

func sanitizeRolesV2(roles map[string]defaults.RoleV2) map[string]defaults.RoleV2 {
	out := make(map[string]defaults.RoleV2, len(roles))
	for id, r := range roles {
		r.Instructions = ""
		out[id] = r
	}
	return out
}

func sanitizeHeavyMCPs(mcps map[string]protocol.HeavyMCPSpec) map[string]protocol.HeavyMCPSpec {
	out := make(map[string]protocol.HeavyMCPSpec, len(mcps))
	for id, m := range mcps {
		m.Env = nil
		out[id] = m
	}
	return out
}

func (s *Control) catalogSnapshot() (map[string]any, error) {
	agentsV2, aerr := s.loadAgentsV2OrDefault()
	tpls, terr := s.workflowTemplatesV2()
	if terr != nil && len(tpls) == 0 {
		tpls = defaults.DefaultWorkflowTemplates()
	}
	s.mu.Lock()
	activePreset := s.effectiveActivePresetLocked(agentsV2)
	harnesses := s.harnessesMapLocked()
	s.mu.Unlock()
	out := map[string]any{
		"active_preset":      activePreset,
		"presets":            agentsV2.Presets,
		"model_routing":      agentsV2.ModelRouting,
		"harnesses":          harnesses,
		"roles_v2":           sanitizeRolesV2(agentsV2.Roles),
		"heavy_mcps":         sanitizeHeavyMCPs(agentsV2.HeavyMCPs),
		"workflow_templates": tpls,
	}
	if aerr != nil {
		out["agents_v2_error"] = aerr.Error()
	}
	if terr != nil {
		out["workflows_error"] = terr.Error()
	}
	return out, nil
}

func decodeHarnessesProbeResult(raw json.RawMessage) ([]protocol.HarnessCapability, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var list []protocol.HarnessCapability
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, err
		}
		return list, nil
	}
	var wrapped struct {
		Harnesses []protocol.HarnessCapability `json:"harnesses"`
	}
	if err := json.Unmarshal(trimmed, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Harnesses, nil
}

// refreshCapabilities 向指定或全部在线主机下发 capabilities.probe，并更新内存 harnesses。
func (s *Control) refreshCapabilities(ctx context.Context, hostID string) (map[string]any, error) {
	if hostID != "" {
		if !defaults.ValidID(hostID) {
			return nil, errors.New("需要合法 host_id")
		}
		s.mu.Lock()
		h, exists := s.hosts[hostID]
		connected := s.peers[hostID] != nil || (hostID == "control-local" && s.Local != nil)
		s.mu.Unlock()
		if !exists {
			return nil, fmt.Errorf("未知主机 %q", hostID)
		}
		if !connected && h.State != protocol.HostOnline && h.State != protocol.HostBusy {
			return nil, errHostDisconnected
		}
	}
	targets := s.targets(hostID)
	results := map[string]string{}
	errs := map[string]string{}
	updated := map[string][]protocol.HarnessCapability{}
	for _, id := range targets {
		cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		raw, err := s.Call(cctx, id, "capabilities.probe", map[string]any{})
		cancel()
		if err != nil {
			results[id] = err.Error()
			errs[id] = err.Error()
			continue
		}
		list, perr := decodeHarnessesProbeResult(raw)
		if perr != nil {
			results[id] = perr.Error()
			errs[id] = perr.Error()
			continue
		}
		s.mu.Lock()
		hv := s.hosts[id]
		hv.Harnesses = list
		s.hosts[id] = hv
		s.mu.Unlock()
		updated[id] = list
		results[id] = "ok"
	}
	s.mu.Lock()
	allHarnesses := s.harnessesMapLocked()
	s.mu.Unlock()
	if len(updated) == 0 {
		for k, v := range allHarnesses {
			updated[k] = v
		}
	}
	return map[string]any{
		"ok":        len(errs) == 0,
		"harnesses": allHarnesses,
		"results":   results,
		"errors":    errs,
	}, nil
}

func (s *Control) settingsLocked() map[string]any {
	return map[string]any{
		"sync_cron":            s.Config.SyncCron,
		"default_primary_host": s.Config.DefaultPrimaryHost,
		"default_mcp_backend":  s.Config.DefaultMCPBackend,
		"no_progress_min":      s.Config.NoProgressMin,
		"control_listen":       s.Config.ControlListen,
		"local_api":            s.Config.LocalAPI,
		"projects_root":        s.Config.ProjectsRoot,
	}
}
func (s *Control) updateSettings(values map[string]json.RawMessage) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.Config
	for key, b := range values {
		if key == "no_progress_min" {
			var n int
			if err := json.Unmarshal(b, &n); err != nil {
				var str string
				if serr := json.Unmarshal(b, &str); serr != nil {
					return nil, errors.New("no_progress_min 必须是整数")
				}
				parsed, perr := strconv.Atoi(strings.TrimSpace(str))
				if perr != nil {
					return nil, errors.New("no_progress_min 必须是整数")
				}
				n = parsed
			}
			if n < 0 {
				return nil, errors.New("no_progress_min 不可为负")
			}
			c.NoProgressMin = n
			continue
		}
		var v string
		if err := json.Unmarshal(b, &v); err != nil || string(b) == "null" {
			return nil, errors.New("设置项必须是字符串")
		}
		switch key {
		case "sync_cron":
			c.SyncCron = v
		case "default_primary_host":
			if v != "" && !defaults.ValidID(v) {
				return nil, errors.New("默认主机标识非法")
			}
			c.DefaultPrimaryHost = v
		case "default_mcp_backend":
			if v != "serena" && v != "desktop-commander" && v != "none" {
				return nil, errors.New("非法 mcp_backend")
			}
			c.DefaultMCPBackend = v
		default:
			return nil, errors.New("不允许修改设置: " + key)
		}
	}
	var cron *CronSpec
	var next time.Time
	var err error
	if c.SyncCron != "" {
		cron, err = ParseCron(c.SyncCron)
		if err != nil {
			return nil, err
		}
		next = cron.Next(time.Now())
		if next.IsZero() {
			return nil, errors.New("Cron 没有可执行日期")
		}
	}
	path := s.ConfigPath
	if path == "" {
		path = filepath.Join(s.Home, "control.yaml")
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		b, err = yaml.Marshal(s.Config)
	}
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err = yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("control.yaml 必须是映射")
	}
	mapping := doc.Content[0]
	for key, raw := range values {
		if key == "no_progress_min" {
			val := strconv.Itoa(c.NoProgressMin)
			found := false
			for i := 0; i < len(mapping.Content); i += 2 {
				if mapping.Content[i].Value == key {
					mapping.Content[i+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: val}
					found = true
					break
				}
			}
			if !found {
				mapping.Content = append(mapping.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: val})
			}
			continue
		}
		var value string
		_ = json.Unmarshal(raw, &value)
		found := false
		for i := 0; i < len(mapping.Content); i += 2 {
			if mapping.Content[i].Value == key {
				mapping.Content[i+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
				found = true
				break
			}
		}
		if !found {
			mapping.Content = append(mapping.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
		}
	}
	b, err = yaml.Marshal(&doc)
	if err != nil {
		return nil, err
	}
	if err = worker.AtomicWrite(path, b, 0600); err != nil {
		return nil, err
	}
	s.Config.SyncCron, s.Config.DefaultPrimaryHost, s.Config.DefaultMCPBackend, s.Config.NoProgressMin = c.SyncCron, c.DefaultPrimaryHost, c.DefaultMCPBackend, c.NoProgressMin
	s.cron, s.nextSync = cron, next
	return s.settingsLocked(), nil
}

type releaseFileState struct {
	size       int64
	modTime    time.Time
	binaryHash string
}

func (s *Control) releaseState() map[string]any {
	b, _ := os.ReadFile(filepath.Join(s.Home, "releases", "version"))
	version := strings.TrimSpace(string(b))
	if version == "" {
		version = s.Version
	}
	// 与主控状态锁分离；并发轮询共用一次缓存填充，不持 s.mu 做磁盘 IO。
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	if s.releaseCache == nil {
		s.releaseCache = map[string]releaseFileState{}
	}
	platforms := map[string]any{}
	for _, name := range []string{"linux-amd64", "linux-arm64", "darwin-arm64", "darwin-amd64", "windows-amd64.exe", "windows-arm64.exe"} {
		v := map[string]any{"ready": false}
		platforms[name] = v
		path := filepath.Join(s.Home, "releases", name)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			delete(s.releaseCache, name)
			continue
		}
		cached, ok := s.releaseCache[name]
		if !ok || cached.size != info.Size() || !cached.modTime.Equal(info.ModTime()) {
			f, err := os.Open(path)
			if err != nil {
				delete(s.releaseCache, name)
				continue
			}
			h := sha256.New()
			size, readErr := io.Copy(h, f)
			current, statErr := f.Stat()
			closeErr := f.Close()
			if readErr != nil || statErr != nil || closeErr != nil || size != info.Size() || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
				delete(s.releaseCache, name)
				continue
			}
			cached = releaseFileState{size: size, modTime: info.ModTime(), binaryHash: hex.EncodeToString(h.Sum(nil))[:8]}
			s.releaseCache[name] = cached
		}
		v["ready"], v["binary_hash"], v["size_bytes"] = true, cached.binaryHash, cached.size
	}
	return map[string]any{"version": version, "platforms": platforms}
}

// RegisterHost 只改 hosts.<id> 的两项元数据，保留原有配置和实时连接。
func (s *Control) RegisterHost(id, displayName, syncBundle string) (HostView, error) {
	if !defaults.ValidID(id) || id == "control-local" {
		return HostView{}, errors.New("非法或保留的 host_id")
	}
	if syncBundle == "" {
		syncBundle = "dev"
	}
	if syncBundle != "dev" && syncBundle != "walkthrough" {
		return HostView{}, errors.New("sync_bundle 仅允许 dev 或 walkthrough")
	}
	if displayName == "" {
		displayName = id
	}
	s.mu.Lock()
	path := s.ConfigPath
	if path == "" {
		path = filepath.Join(s.Home, "control.yaml")
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		b, err = yaml.Marshal(s.Config)
	}
	if err != nil {
		s.mu.Unlock()
		return HostView{}, err
	}
	var doc yaml.Node
	if err = yaml.Unmarshal(b, &doc); err != nil {
		s.mu.Unlock()
		return HostView{}, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		s.mu.Unlock()
		return HostView{}, errors.New("control.yaml 必须是映射")
	}
	mapping := func(parent *yaml.Node, key string) *yaml.Node {
		for i := 0; i < len(parent.Content); i += 2 {
			if parent.Content[i].Value == key {
				return parent.Content[i+1]
			}
		}
		node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		parent.Content = append(parent.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, node)
		return node
	}
	hosts := mapping(doc.Content[0], "hosts")
	if hosts.Kind == yaml.ScalarNode && hosts.Tag == "!!null" {
		hosts.Kind = yaml.MappingNode
		hosts.Tag = "!!map"
		hosts.Value = ""
	}
	if hosts.Kind != yaml.MappingNode {
		s.mu.Unlock()
		return HostView{}, errors.New("hosts 必须是映射")
	}
	host := mapping(hosts, id)
	if host.Kind != yaml.MappingNode {
		s.mu.Unlock()
		return HostView{}, errors.New("主机配置必须是映射")
	}
	for _, item := range [][2]string{{"display_name", displayName}, {"sync_bundle", syncBundle}} {
		node := mapping(host, item[0])
		node.Kind = yaml.ScalarNode
		node.Tag = "!!str"
		node.Value = item[1]
		node.Content = nil
	}
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	indent := 2
	for _, line := range strings.Split(string(b), "\n") {
		n := len(line) - len(strings.TrimLeft(line, " "))
		if n > 0 && strings.TrimSpace(line) != "" {
			indent = n
			break
		}
	}
	encoder.SetIndent(indent)
	err = encoder.Encode(&doc)
	_ = encoder.Close()
	if err == nil {
		err = worker.AtomicWrite(path, out.Bytes(), 0600)
	}
	if err != nil {
		s.mu.Unlock()
		return HostView{}, err
	}
	if s.Config.Hosts == nil {
		s.Config.Hosts = map[string]defaults.Host{}
	}
	s.Config.Hosts[id] = defaults.Host{DisplayName: displayName, SyncBundle: syncBundle}
	h, exists := s.hosts[id]
	oldBundle := h.SyncBundle
	if !exists {
		h.HostID = id
		h.State = protocol.HostOffline
	}
	h.DisplayName, h.SyncBundle = displayName, syncBundle
	s.hosts[id] = h
	s.mu.Unlock()
	if oldBundle != syncBundle && (h.State == protocol.HostOnline || h.State == protocol.HostBusy) {
		s.background(func(ctx context.Context) {
			if e := s.syncHost(ctx, id, false); e != nil {
				s.notice(id, e.Error())
			}
		})
	}
	return h, nil
}

func (s *Control) hostOnboarding(id, bundle string, includeToken bool) (map[string]any, error) {
	if id == "" {
		id = "new-worker"
	}
	if !defaults.ValidID(id) || id == "control-local" {
		return nil, errors.New("非法或保留的 host_id")
	}
	if bundle == "" {
		bundle = "dev"
	}
	if bundle != "dev" && bundle != "walkthrough" {
		return nil, errors.New("非法 sync_bundle")
	}
	s.mu.Lock()
	listen, token := s.Config.ControlListen, "<auth_token>"
	if includeToken {
		token = s.Config.AuthToken
	}
	s.mu.Unlock()
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return nil, err
	}
	if host == "" || host == "0.0.0.0" || host == "::" || net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback() {
		host = "127.0.0.1"
		addrs, _ := net.InterfaceAddrs()
		for _, addr := range addrs {
			ip, _, e := net.ParseCIDR(addr.String())
			if e == nil && ip.To4() != nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
				host = ip.String()
				break
			}
		}
	}
	address := net.JoinHostPort(host, port)
	httpURL, wsURL := "http://"+address, "ws://"+address+"/v1/ws"
	quoteJSON := func(v string) string { b, _ := json.Marshal(v); return string(b) }
	workerYAML := "host_id: " + quoteJSON(id) + "\ncontrol_ws_url: " + quoteJSON(wsURL) + "\nauth_token: " + quoteJSON(token) + "\n"
	sh := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\"'\"'") + "'" }
	ps := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }
	config := "umask 077\nmkdir -p \"$HOME/.dist-agent\"\n# 已有配置请先备份；以下命令仅创建新配置。\nif [ ! -e \"$HOME/.dist-agent/worker.yaml\" ]; then\ncat > \"$HOME/.dist-agent/worker.yaml\" <<'DIST_AGENT_CONFIG'\n" + workerYAML + "DIST_AGENT_CONFIG\nfi\n"
	linux := "set -e\n" + config + "mkdir -p \"$HOME/.local/bin\"\ncurl -fSL -H " + sh("Authorization: Bearer "+token) + " " + sh(httpURL+"/v1/releases/linux-amd64") + " -o \"$HOME/.local/bin/dist-agent\"\nchmod 755 \"$HOME/.local/bin/dist-agent\"\n\"$HOME/.local/bin/dist-agent\" worker --headless --config \"$HOME/.dist-agent/worker.yaml\"\n"
	mac := "set -e\n" + config + "# Apple Silicon 使用 arm64；Intel 使用 amd64，可按目标机器修改。\narch=arm64\n[ \"$(uname -m)\" = x86_64 ] && arch=amd64\napp=\"$HOME/Applications/DistAgent.app\"\nmkdir -p \"$app/Contents/MacOS\" \"$app/Contents/Resources\"\ncurl -fSL -H " + sh("Authorization: Bearer "+token) + " " + sh(httpURL) + "/v1/releases/darwin-\"$arch\" -o \"$app/Contents/MacOS/dist-agent\"\nchmod 755 \"$app/Contents/MacOS/dist-agent\"\ncat > \"$app/Contents/Info.plist\" <<'DIST_AGENT_PLIST'\n<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n<plist version=\"1.0\"><dict><key>CFBundleIdentifier</key><string>com.dist-agent.worker</string><key>CFBundleExecutable</key><string>dist-agent</string><key>CFBundleName</key><string>dist-agent</string><key>CFBundleDisplayName</key><string>dist-agent</string><key>CFBundlePackageType</key><string>APPL</string><key>CFBundleIconFile</key><string>AppIcon.icns</string><key>LSUIElement</key><true/><key>NSLocalNetworkUsageDescription</key><string>连接你的 dist-agent 主控并在局域网内提供代码和桌面任务服务。</string></dict></plist>\nDIST_AGENT_PLIST\ncodesign --force --deep --sign - \"$app\"\n# 首次启动按系统提示授权本地网络与所需桌面权限。\n\"$app/Contents/MacOS/dist-agent\" worker --tray --config \"$HOME/.dist-agent/worker.yaml\"\n"
	windows := "$ErrorActionPreference = 'Stop'\n# 在选定的便携目录执行；保留已有 worker.yaml。\nInvoke-WebRequest -Uri " + ps(httpURL+"/v1/releases/windows-amd64") + " -Headers @{ Authorization = " + ps("Bearer "+token) + " } -OutFile 'dist-agent.exe'\nif (-not (Test-Path 'worker.yaml')) {\n@'\n" + workerYAML + "'@ | Set-Content -Encoding UTF8 'worker.yaml'\n}\n.\\dist-agent.exe worker --tray --config .\\worker.yaml\n"
	return map[string]any{"host_id": id, "sync_bundle": bundle, "control_http_url": httpURL, "control_ws_url": wsURL, "worker_yaml": workerYAML, "linux_cmd": linux, "macos_cmd": mac, "windows_ps_cmd": windows, "release": s.releaseState()}, nil
}
