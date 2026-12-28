package worker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
	"gopkg.in/yaml.v3"
)

func TestBrowseAndMetadataStayInsideProject(t *testing.T) {
	w := newTestWorker(t)
	dir := filepath.Join(w.Config.ProjectsRoot, "demo")
	_ = AtomicWrite(filepath.Join(dir, "AGENTS.md"), []byte("remote rules"), 0600)
	_ = AtomicWrite(filepath.Join(dir, ".agents/skills/openspec-explore/SKILL.md"), []byte("---\nname: openspec-explore\ndescription: Research\n---\nprivate content"), 0600)
	_ = os.Mkdir(filepath.Join(dir, "openspec"), 0700)
	out, e := w.Browse(protocol.BrowseRequest{})
	if e != nil {
		t.Fatal(e)
	}
	if len(out.Entries) != 1 || out.Entries[0].SkillCount != 1 || !out.Entries[0].HasOpenSpec {
		t.Fatal(out)
	}
	meta, e := w.ProjectMeta(protocol.ProjectMetaPull{ProjectID: "demo"})
	if e != nil || meta.AgentsMD != "remote rules" || meta.Skills[0].Description != "Research" {
		t.Fatal(meta, e)
	}
	for _, path := range []string{"..", "../escape", "/tmp", `C:\escape`} {
		if _, e := w.Browse(protocol.BrowseRequest{RelPath: path}); e == nil {
			t.Fatal("escape accepted", path)
		}
	}
	outside := t.TempDir()
	if e = os.Symlink(outside, filepath.Join(w.Config.ProjectsRoot, "outside")); e == nil {
		if _, e = w.Browse(protocol.BrowseRequest{RelPath: "outside"}); e == nil {
			t.Fatal("symlink escape")
		}
	}
	_ = AtomicWrite(filepath.Join(dir, "AGENTS.md"), bytes.Repeat([]byte("x"), 129<<10), 0600)
	if _, e = w.ProjectMeta(protocol.ProjectMetaPull{ProjectID: "demo"}); e == nil {
		t.Fatal("oversize metadata")
	}
}
func TestDownloadUsesConfiguredHostAndWhitelistedPath(t *testing.T) {
	w := newTestWorker(t)
	w.Config.ControlWSURL = "wss://worker-control.local:7700/v1/ws"
	for _, raw := range []string{"/v1/sync/dev.tar.gz?hash=x", "http://192.0.2.2:7700/v1/sync/dev.tar.gz?hash=x"} {
		u, e := w.downloadURL(raw)
		if e != nil || u.String() != "https://worker-control.local:7700/v1/sync/dev.tar.gz?hash=x" {
			t.Fatal(u, e)
		}
	}
	for _, raw := range []string{"/other", "/v1/sync/../secret", "http://x/v1/releases/../../secret", "/v1/sync/%2e%2e/secret", "file:///v1/sync/foo", "http://user:pass@x/v1/sync/a"} {
		if _, e := w.downloadURL(raw); e == nil {
			t.Fatal("accepted", raw)
		}
	}
}
func TestSyncReplacesBundleAndPreservesNativeFiles(t *testing.T) {
	w := newTestWorker(t)
	b := syncArchive(t, map[string]string{"AGENTS.md": "rules", "skills/old/SKILL.md": "old"})
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+w.Config.AuthToken {
			t.Error("missing bearer")
		}
		_, _ = rw.Write(b)
	}))
	defer srv.Close()
	w.Config.ControlWSURL = strings.Replace(srv.URL, "http", "ws", 1) + "/v1/ws"
	q := SyncRequest{Bundle: "dev", SyncHash: digest(b), BundleURL: "http://old-host/v1/sync/dev.tar.gz"}
	if e := w.ApplySync(context.Background(), q); e != nil {
		t.Fatal(e)
	}
	b = syncArchive(t, map[string]string{"AGENTS.md": "new"})
	q.SyncHash = digest(b)
	if e := w.ApplySync(context.Background(), q); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(w.Home, "synced/dev/skills/old")); !os.IsNotExist(e) {
		t.Fatal("stale skill survived")
	}
	if w.policy.SyncBundle != "dev" || w.policy.SyncHash != q.SyncHash {
		t.Fatal(w.policy)
	}
}
func TestAgentRuntimeConfigIsolation(t *testing.T) {
	home, native, project := t.TempDir(), t.TempDir(), t.TempDir()
	_ = AtomicWrite(filepath.Join(native, ".codex/auth.json"), []byte(`{"token":"fixture"}`), 0600)
	_ = os.MkdirAll(filepath.Join(native, ".codex/sessions"), 0700)
	original := "model = \"model-test\"\nmodel_provider = \"route\"\n[mcp_servers.private]\nurl = \"http://private.invalid\"\n[model_providers.route]\nname = \"route\"\nbase_url = \"http://model.invalid\"\nwire_api = \"responses\"\n[hooks]\nsecret = true\n"
	_ = AtomicWrite(filepath.Join(native, ".codex/config.toml"), []byte(original), 0600)
	rules := "dev rules: {{project_dir}} 与 {{session_id}} 必须保留原文\n"
	_ = AtomicWrite(filepath.Join(home, "synced/dev/AGENTS.md"), []byte(rules), 0600)
	_ = AtomicWrite(filepath.Join(home, "synced/dev/skills/demo/SKILL.md"), []byte("dev skill"), 0600)
	_ = AtomicWrite(filepath.Join(home, "synced/dev/global-mcp.yaml"), []byte("mcpServers:\n  search:\n    url: http://search.invalid\n"), 0600)
	_ = AtomicWrite(filepath.Join(home, "synced/walkthrough/AGENTS.md"), []byte("中文"), 0600)
	extra := map[string]string{"dispatch_id": "d-runtime", "user_home": native}
	// 同步包里的 MCP 只在派单显式 enable_mcps 时按需挂载；零剧透会话即便声明了也一律不挂。
	searchMCP := &protocol.Execution{Runtime: "codex", Loadout: &protocol.Loadout{EnableMCPs: []string{"search"}}}
	for _, mode := range []string{"new", "new_clean", "resume"} {
		out, e := prepareRuntime(home, "dev", "codex-cli", mode, project, extra, searchMCP)
		if e != nil {
			t.Fatal(e)
		}
		dir := strings.TrimPrefix(out.Env[0], "CODEX_HOME=")
		b, _ := os.ReadFile(filepath.Join(dir, "config.toml"))
		if strings.Contains(string(b), "private.invalid") || strings.Contains(string(b), "[hooks]") || !strings.Contains(string(b), "model.invalid") || !strings.Contains(string(b), "approval_policy = \"never\"") {
			t.Fatal(string(b))
		}
		if mode == "new_clean" && strings.Contains(string(b), "search.invalid") {
			t.Fatal("development MCP leaked")
		}
		if mode != "new_clean" && !strings.Contains(string(b), "search.invalid") {
			t.Fatal("enabled synced MCP missing")
		}
		auth, _ := os.ReadFile(filepath.Join(dir, "auth.json"))
		if !strings.Contains(string(auth), "fixture") {
			t.Fatal("auth missing")
		}
	}
	// 未声明 enable_mcps 的运行时不挂载任何同步 MCP（用完即撤、平时休眠）。
	bare, e := prepareRuntime(home, "dev", "codex-cli", "new", project, extra, nil)
	if e != nil {
		t.Fatal(e)
	}
	bareCfg, _ := os.ReadFile(filepath.Join(strings.TrimPrefix(bare.Env[0], "CODEX_HOME="), "config.toml"))
	if strings.Contains(string(bareCfg), "search.invalid") {
		t.Fatalf("synced MCP must only mount on demand: %s", bareCfg)
	}
	out, e := prepareRuntime(home, "dev", "dsh", "new", project, extra, &protocol.Execution{Runtime: "dsh", Loadout: &protocol.Loadout{EnableMCPs: []string{"search"}}})
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(out.Args[1])
	if e != nil {
		t.Fatal(e)
	}
	var patch []map[string]any
	if yaml.Unmarshal(b, &patch) != nil || !bytes.Contains(b, []byte("customSkillDirs")) || !bytes.Contains(b, []byte("dsh-mcp-client")) {
		t.Fatal(string(b))
	}
	if bytes.Contains(b, []byte("dsh-persona")) || bytes.Contains(b, []byte("{{project_dir}}")) || out.PromptPrefix != rules {
		t.Fatalf("DSH 规则未作为原文提示词前缀传入: prefix=%q patch=%s", out.PromptPrefix, b)
	}
	// 新基线：AGY ACP 与通用 ACP 解除一刀切拒绝，支持按需 zero_spoiler 隔离与会话级 Skill/MCP 注入。
	agyClean, e := prepareRuntime(home, "dev", "antigravity-cli", "new_clean", project, map[string]string{"dispatch_id": "clean-agy-acp", "runtime": "agy", "transport": "acp", "executable": "agy"}, nil)
	if e != nil || !slices.Contains(agyClean.Args, "--include-default-customizations=false") || len(agyClean.MCPServers) != 0 {
		t.Fatalf("AGY ACP zero_spoiler isolation failed: %+v err=%v", agyClean, e)
	}
	zClean, e := prepareRuntime(home, "dev", "z-cli", "new_clean", project, map[string]string{"dispatch_id": "clean-zcli", "runtime": "acp", "executable": "z-cli"}, nil)
	if e != nil || !strings.Contains(zClean.PromptPrefix, "零剧透隔离模式") || len(zClean.MCPServers) != 0 {
		t.Fatalf("ACP clean isolation failed: %+v err=%v", zClean, e)
	}
	zAssets, e := prepareRuntime(home, "dev", "z-cli", "new", project, map[string]string{"dispatch_id": "assets-zcli", "runtime": "acp", "executable": "z-cli"}, &protocol.Execution{Runtime: "acp", Loadout: &protocol.Loadout{InjectSkills: []string{"demo"}}})
	if e != nil || !strings.Contains(zAssets.PromptPrefix, "dev skill") {
		t.Fatalf("ACP skill prompt injection failed: %+v err=%v", zAssets, e)
	}
	b, _ = os.ReadFile(filepath.Join(native, ".codex/config.toml"))
	if string(b) != original {
		t.Fatal("native modified")
	}
}
func TestReadOnlyAndRuntimeOptionsBeforePositionals(t *testing.T) {
	templates := defaults.DefaultAgentTemplates()
	// Codex 的会话编号是独立位置参数，--json 不带值。
	for _, args := range [][]string{templates["codex-cli"].Cmd, templates["codex-cli"].ResumeCmd} {
		out := commandOptions(args, []string{"--test-option", "value"})
		for i, arg := range out {
			if arg == "-" || arg == "{{session_id}}" {
				if i < 2 || out[i-2] != "--test-option" {
					t.Fatal(out)
				}
				break
			}
		}
	}
	legacyDSH := defaults.AgentTemplate{
		Cmd:       []string{"dsh", "--profile", "headless", "--json", "--approval-policy", "never", "-"},
		Stdin:     true,
		ResumeCmd: []string{"dsh", "--profile", "headless", "--json", "--approval-policy", "never", "--session-id", "{{session_id}}", "-"},
	}
	resume := commandOption(legacyDSH.ResumeCmd, "--permission-mode", "read-only")
	resume = dshLauncherOptions(resume, []string{"--patch", "runtime-patch.yml"})
	want := []string{"dsh", "--profile", "headless", "--patch", "runtime-patch.yml", "--json", "--approval-policy", "never", "--permission-mode", "read-only", "--session-id", "{{session_id}}", "-"}
	if !reflect.DeepEqual(resume, want) {
		t.Fatalf("DSH 续跑参数错误: got %q want %q", resume, want)
	}
	r := Run{Request: protocol.TaskDispatch{SessionMode: "resume", SessionID: "session-fixture"}}
	expanded, err := expandCommand(defaults.AgentTemplate{ResumeCmd: resume}, r, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want[len(want)-2] = "session-fixture"
	if !reflect.DeepEqual(expanded, want) {
		t.Fatalf("DSH 展开后的参数错误: %q", expanded)
	}
	cmd := dshLauncherOptions(commandOption(legacyDSH.Cmd, "--permission-mode", "read-only"), []string{"--patch", "runtime-patch.yml"})
	want = []string{"dsh", "--profile", "headless", "--patch", "runtime-patch.yml", "--json", "--approval-policy", "never", "--permission-mode", "read-only", "-"}
	if !reflect.DeepEqual(cmd, want) {
		t.Fatalf("DSH 新任务参数错误: %q", cmd)
	}
	defaultCmd := dshLauncherOptions(templates["dsh"].Cmd, []string{"--patch", "runtime-patch.yml"})
	wantDefault := []string{"dsh", "--profile", "acp", "--patch", "runtime-patch.yml"}
	if !reflect.DeepEqual(defaultCmd, wantDefault) {
		t.Fatalf("DSH 默认参数错误: got %q want %q", defaultCmd, wantDefault)
	}
	out := commandOption(templates["codex-cli"].Cmd, "--sandbox", "read-only")
	if strings.Count(strings.Join(out, " "), "--sandbox") != 1 {
		t.Fatal(out)
	}
	if !reflect.DeepEqual(commandOptions([]string{"custom"}, nil), []string{"custom"}) {
		t.Fatal("custom changed")
	}
}
func TestIncrementalAgentLogAndObservedEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output.log")
	l := agentLogReader{}
	var event protocol.TaskEvent
	appendLog := func(text string) {
		f, e := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if e != nil {
			t.Fatal(e)
		}
		_, _ = f.WriteString(text)
		f.Close()
	}
	appendLog(`{"event":"init","conversation_id":"agy-`)
	l.read(path, &event, false)
	if event.SessionID != "" {
		t.Fatal(event)
	}
	offset := l.offset
	appendLog("session\"}\n")
	l.read(path, &event, false)
	if event.SessionID != "agy-session" || l.offset <= offset {
		t.Fatal(event, l.offset)
	}
	appendLog(`{"event":"result","result":{"conversation_id":"agy-session","status":"SUCCESS","response":"done","denied_actions":[{"action":"command"}]}}` + "\n")
	l.read(path, &event, false)
	if event.Event != "needs_input" || event.Summary != "done" {
		t.Fatal(event)
	}
	event.SessionID = "preserved"
	l.read(path, &event, false)
	if event.SessionID != "preserved" {
		t.Fatal("rescanned old log")
	}
	appendLog(`{"type":"final","sessionId":"dsh-session","reason":{"kind":"error","error":{"message":"missing credentials"}},"text":""}`)
	l.read(path, &event, true)
	if event.Event != "failed" || event.SessionID != "dsh-session" || event.Summary != "missing credentials" {
		t.Fatal(event)
	}
}
func TestOpenSpecArgumentPolicy(t *testing.T) {
	for _, q := range []openSpecArgs{
		{"context", nil}, {"schemas", []string{"--json"}}, {"instructions", []string{"proposal", "--change", "demo-change", "--schema", "spec-driven"}},
		{"list", []string{"--specs", "--json"}}, {"list", []string{"--changes", "--sort", "name", "--json"}}, {"list", []string{"--sort", "recent", "--archived"}},
		{"validate", []string{"--all", "--report", "findings", "--json"}}, {"validate", []string{"--report", "full"}},
		{"new", []string{"change", "demo-change"}}, {"new", []string{"change", "demo-change", "--schema", "spec-driven", "--json"}}, {"new", []string{"change", "demo-change", "--json", "--schema", "spec-driven"}},
	} {
		args, write, err := validateOpenSpec(q)
		if err != nil || write != (q.Subcommand == "new") || !reflect.DeepEqual(args, append([]string{q.Subcommand}, q.Args...)) {
			t.Fatal(q, args, write, err)
		}
	}
	for _, q := range []openSpecArgs{
		{"archive", nil}, {"apply", nil}, {"init", nil}, {"update", nil}, {"new", []string{"change", "../escape"}},
		{"new", []string{"change", "ok", "--all"}}, {"new", []string{"change", "ok", "extra"}}, {"new", []string{"change", "ok", "--schema"}},
		{"new", []string{"change", "ok", "--schema", "../escape"}}, {"new", []string{"change", "ok", "--type", "spec"}},
		{"validate", []string{"--exec"}}, {"show", []string{"/etc/passwd"}}, {"show", []string{"x\ny"}}, {"show", []string{"x\x00y"}}, {"status", []string{"--change", "--json"}},
		{"list", []string{"--sort", "foo"}}, {"validate", []string{"--report", "bar"}}, {"list", []string{"--sort"}}, {"validate", []string{"--report"}},
	} {
		if _, _, err := validateOpenSpec(q); err == nil {
			t.Fatal("非法参数被接受", q)
		}
	}
	w := newTestWorker(t)
	dir := filepath.Join(w.Config.ProjectsRoot, "demo")
	_ = os.Mkdir(filepath.Join(dir, "openspec"), 0700)
	w.policy.ReadOnly["demo"] = true
	for _, args := range [][]string{{"change", "test-change"}, {"change", "test-change", "--schema", "spec-driven", "--json"}} {
		result := w.proxy.openSpec(context.Background(), json.RawMessage("1"), "demo", dir, defaults.DefaultMCPUpstreams()["serena"], map[string]any{"subcommand": "new", "args": args})
		if result.Error == nil || result.Error.Code != -32001 {
			t.Fatal(result)
		}
	}
	cfg := defaults.MCPUpstream{ReadTools: []string{"execute_shell_command"}}
	if w.proxy.allowed("code/demo", "demo", cfg, "execute_shell_command") {
		t.Fatal("shell allowed by override")
	}
	tool, _ := json.Marshal(openSpecTool())
	for _, sample := range []string{"--specs", "--changes", "--schema", "--report", "--sort", "--json"} {
		if !bytes.Contains(tool, []byte(sample)) {
			t.Fatal("工具说明缺少常用参数", sample)
		}
	}
}

func TestDiffIsBoundedAndReadOnly(t *testing.T) {
	dir := tempProject(t)
	base, e := Head(dir)
	if e != nil {
		t.Fatal(e)
	}
	_ = os.WriteFile(filepath.Join(dir, "large.txt"), bytes.Repeat([]byte("large line\n"), 70000), 0600)
	tree, e := Tree(dir)
	if e != nil {
		t.Fatal(e)
	}
	w := newTestWorker(t)
	w.Config.ProjectsRoot = filepath.Dir(dir)
	w.policy.Projects["demo"] = defaults.Project{ID: "demo", RelPath: filepath.Base(dir)}
	out, e := w.Diff(context.Background(), protocol.DiffRequest{ProjectID: "demo", BaselineCommit: base, CandidateTreeHash: tree})
	if e != nil || !out.Truncated || out.Bytes != 512<<10 || !strings.Contains(out.Diff, "diff --git") {
		t.Fatal(out.Bytes, out.Truncated, e)
	}
	after, _ := Head(dir)
	if after != base {
		t.Fatal("diff committed")
	}
	if _, e = w.Diff(context.Background(), protocol.DiffRequest{ProjectID: "demo", BaselineCommit: "--output=/tmp/x", CandidateTreeHash: tree}); e == nil {
		t.Fatal("flag injection")
	}
}

func TestDarwinBundleDetectionAndResignRollback(t *testing.T) {
	if got := darwinAppBundle("/Users/wm/Applications/DistAgent.app/Contents/MacOS/dist-agent"); got != "/Users/wm/Applications/DistAgent.app" {
		t.Fatalf("unexpected bundle path: %q", got)
	}
	for _, raw := range []string{"/usr/local/bin/dist-agent", "/tmp/DistAgent.app/dist-agent", "/tmp/.app/Contents/MacOS/dist-agent", "/tmp/DistAgent.app/Contents/Resources/dist-agent"} {
		if got := darwinAppBundle(raw); got != "" {
			t.Fatalf("unexpected bundle match for %q: %q", raw, got)
		}
	}

	app := filepath.Join(t.TempDir(), "DistAgent.app")
	exe := filepath.Join(app, "Contents", "MacOS", "dist-agent")
	if e := AtomicWrite(exe, []byte("old-bin"), 0755); e != nil {
		t.Fatal(e)
	}
	if e := AtomicWrite(exe+".new", []byte("new-bin"), 0755); e != nil {
		t.Fatal(e)
	}
	origSign := signDarwinBundle
	t.Cleanup(func() { signDarwinBundle = origSign })

	signedApps := []string{}
	signDarwinBundle = func(_ context.Context, gotApp string) error {
		signedApps = append(signedApps, gotApp)
		return errors.New("codesign failed fixture")
	}
	if resigned, e := replaceExecutable(context.Background(), exe, "darwin"); e == nil || resigned {
		t.Fatalf("expected codesign failure, got resigned=%v err=%v", resigned, e)
	}
	b, e := os.ReadFile(exe)
	if e != nil || string(b) != "old-bin" {
		t.Fatalf("old binary not restored on codesign failure: %q (%v)", b, e)
	}
	if len(signedApps) != 2 || signedApps[0] != app || signedApps[1] != app {
		t.Fatalf("unexpected sign attempts on rollback: %v", signedApps)
	}

	signedApps = nil
	if e := AtomicWrite(exe+".new", []byte("new-bin"), 0755); e != nil {
		t.Fatal(e)
	}
	signDarwinBundle = func(_ context.Context, gotApp string) error {
		signedApps = append(signedApps, gotApp)
		return nil
	}
	if resigned, e := replaceExecutable(context.Background(), exe, "darwin"); e != nil || !resigned {
		t.Fatalf("expected darwin resign success, got resigned=%v err=%v", resigned, e)
	}
	b, e = os.ReadFile(exe)
	if e != nil || string(b) != "new-bin" {
		t.Fatalf("new binary not active: %q (%v)", b, e)
	}
	if len(signedApps) != 1 || signedApps[0] != app {
		t.Fatalf("unexpected sign attempts on success: %v", signedApps)
	}

	w := newTestWorker(t)
	realHash, _ := protocol.BinaryInfo()
	w.mu.Lock()
	w.policy.InstalledReleaseHash = "rel12345"
	w.policy.InstalledSignedHash = realHash
	w.mu.Unlock()
	if got := w.Hello().BinaryHash; got != "rel12345" {
		t.Fatalf("expected release hash mapping %q, got %q", "rel12345", got)
	}
	w.mu.Lock()
	w.policy.InstalledSignedHash = "stale999"
	w.mu.Unlock()
	if got := w.Hello().BinaryHash; got != realHash {
		t.Fatalf("expected fallback to real binary hash %q, got %q", realHash, got)
	}
	w.recordInstalledHashes(exe, "sha256:abcdef0123456789", false)
	if w.policy.InstalledReleaseHash != "" || w.policy.InstalledSignedHash != "" {
		t.Fatalf("expected cleared installed hashes when not resigned: %+v", w.policy)
	}
}

// 真实 stdio 子进程记录启动/调用次数，用于区分连接恢复与错误地重放调用。
func newMCPRecoveryFixture(t *testing.T) (*Worker, *httptest.Server, string) {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 fixture unavailable")
	}
	w := newTestWorker(t)
	script := filepath.Join(w.Home, "mcp-recovery.py")
	code := `import sys,json,pathlib,time
journal=pathlib.Path(sys.argv[1])
def record(text):
 with journal.open('a') as f: f.write(text+'\n')
record('start')
marker=''
for line in sys.stdin:
 r=json.loads(line)
 if 'id' not in r: continue
 method=r.get('method'); params=r.get('params') or {}; result={}
 if method=='initialize':
  marker=params.get('clientInfo',{}).get('name','')
  record('init:'+marker)
  if marker=='hang-init': time.sleep(5)
  if marker=='fail-init':
   print(json.dumps({'jsonrpc':'2.0','id':r['id'],'error':{'code':-32105,'message':'fixture init rejected','data':{'kept':True}}}),flush=True);continue
  result={'protocolVersion':'2025-11-25','capabilities':{'tools':{}},'serverInfo':{'name':'fixture','version':'1'}}
 elif method=='tools/list':result={'tools':[{'name':'read_file','inputSchema':{'type':'object'}}]}
 elif method=='tools/call':
  record('call')
  if params.get('arguments',{}).get('crash'):sys.exit(1)
  result={'content':[{'type':'text','text':marker}]}
 print(json.dumps({'jsonrpc':'2.0','id':r['id'],'result':result}),flush=True)
`
	if err = os.WriteFile(script, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	w.upstreams["serena"] = defaults.MCPUpstream{Cmd: []string{python, script, filepath.Join(w.Home, "mcp-journal")}, IdleTimeoutMin: 1, ReadTools: []string{"read_file"}}
	srv := httptest.NewServer(w.Handler())
	t.Cleanup(func() { w.proxy.Close(); srv.Close() })
	params := map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "original-init", "version": "1"}}
	reply, status, sid, err := recoveryRPC(srv.URL, "", "initialize", params)
	if err != nil || status != 200 || reply.Error != nil || sid == "" {
		t.Fatal(reply, status, sid, err)
	}
	_, status, _, err = recoveryRPC(srv.URL, sid, "notifications/initialized", nil)
	if err != nil || status != 202 {
		t.Fatal(status, err)
	}
	// 仅握手、探活不启动代码上游。后续恢复用例从一次真实的工具查询开始。
	if _, err := os.Stat(filepath.Join(w.Home, "mcp-journal")); !os.IsNotExist(err) {
		t.Fatal("initialize 启动了上游")
	}
	if reply, _, _, err = recoveryRPC(srv.URL, sid, "ping", nil); err != nil || reply.Error != nil {
		t.Fatal(reply, err)
	}
	if _, err := os.Stat(filepath.Join(w.Home, "mcp-journal")); !os.IsNotExist(err) {
		t.Fatal("ping 启动了上游")
	}
	if reply, _, _, err = recoveryRPC(srv.URL, sid, "tools/list", nil); err != nil || reply.Error != nil {
		t.Fatal(reply, err)
	}
	return w, srv, sid
}
func recoveryRPC(base, sid, method string, params any) (RPC, int, string, error) {
	request := RPC{JSONRPC: "2.0", Method: method}
	if !strings.HasPrefix(method, "notifications/") {
		request.ID = json.RawMessage("1")
	}
	request.Params, _ = json.Marshal(params)
	b, _ := json.Marshal(request)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", base+"/mcp/code/demo", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if sid != "" {
		req.Header.Set("Mcp-Session-Id", sid)
		req.Header.Set("MCP-Protocol-Version", "2025-11-25")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return RPC{}, 0, "", err
	}
	defer res.Body.Close()
	var reply RPC
	if res.StatusCode == 200 {
		err = json.NewDecoder(res.Body).Decode(&reply)
	}
	return reply, res.StatusCode, res.Header.Get("Mcp-Session-Id"), err
}
func expireMCPUpstream(t *testing.T, w *Worker, sid string) *upstream {
	t.Helper()
	w.proxy.mu.Lock()
	s := w.proxy.sessions[sid]
	u := s.proc
	u.mu.Lock()
	u.last = time.Now().Add(-2 * time.Minute)
	u.mu.Unlock()
	w.proxy.mu.Unlock()
	w.proxy.reapIdle(time.Now())
	w.proxy.mu.Lock()
	retained := w.proxy.sessions[sid] == s && s.proc == nil && w.proxy.processes["code/demo"] == nil
	w.proxy.mu.Unlock()
	if !retained {
		t.Fatal("空闲回收没有保留会话并释放上游")
	}
	select {
	case <-s.done:
		t.Fatal("回收上游误关会话")
	default:
	}
	return u
}
func TestMCPOriginalSessionHealsAfterIdleOrUpstreamExit(t *testing.T) {
	for _, method := range []string{"tools/list", "tools/call"} {
		t.Run(method, func(t *testing.T) {
			w, srv, sid := newMCPRecoveryFixture(t)
			old := expireMCPUpstream(t, w, sid)
			params := map[string]any{"name": "read_file", "arguments": map[string]any{}}
			reply, status, _, err := recoveryRPC(srv.URL, sid, method, params)
			if err != nil || status != 200 || reply.Error != nil {
				t.Fatal(reply, status, err)
			}
			w.proxy.mu.Lock()
			current := w.proxy.sessions[sid].proc
			w.proxy.mu.Unlock()
			if current == nil || current == old {
				t.Fatal("上游未重建")
			}
			if method == "tools/call" && !bytes.Contains(reply.Result, []byte("original-init")) {
				t.Fatal("未复用初始化参数", string(reply.Result))
			}
			current.stop()
			reply, status, _, err = recoveryRPC(srv.URL, sid, "tools/call", params)
			if err != nil || status != 200 || reply.Error != nil || !bytes.Contains(reply.Result, []byte("original-init")) {
				t.Fatal("意外退出后恢复失败", reply, status, err)
			}
		})
	}
}
func TestMCPConcurrentRecoveryStartsOneUpstream(t *testing.T) {
	w, srv, sid := newMCPRecoveryFixture(t)
	expireMCPUpstream(t, w, sid)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reply, status, _, err := recoveryRPC(srv.URL, sid, "tools/call", map[string]any{"name": "read_file", "arguments": map[string]any{}})
			if err != nil || status != 200 || reply.Error != nil || !bytes.Contains(reply.Result, []byte("original-init")) {
				t.Error(reply, status, err)
			}
		}()
	}
	wg.Wait()
	journal, err := os.ReadFile(filepath.Join(w.Home, "mcp-journal"))
	if err != nil || strings.Count(string(journal), "start\n") != 2 || strings.Count(string(journal), "init:original-init\n") != 2 || strings.Count(string(journal), "call\n") != 12 {
		t.Fatal(string(journal), err)
	}
}
func TestMCPFailedInitializationIsRemovedAndFailedCallsAreNotReplayed(t *testing.T) {
	w, srv, sid := newMCPRecoveryFixture(t)
	expireMCPUpstream(t, w, sid)
	for _, marker := range []string{"fail-init", "hang-init"} {
		params, _ := json.Marshal(map[string]any{"protocolVersion": "2025-11-25", "clientInfo": map[string]string{"name": marker}})
		// fail-init 要等 fixture 子进程真实返回错误码：高负载下拉起 python3 可能超过 150ms，只有 hang-init 需要短时限。
		limit := 150 * time.Millisecond
		if marker == "fail-init" {
			limit = 5 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		_, _, err := w.proxy.process(ctx, "code/demo", params)
		cancel()
		if err == nil {
			t.Fatal("初始化失败未上报", marker)
		}
		if marker == "fail-init" {
			var rpcErr *RPCError
			if !errors.As(err, &rpcErr) || rpcErr.Code != -32105 {
				t.Fatal("上游错误码被吞", err)
			}
		}
		w.proxy.mu.Lock()
		left := w.proxy.processes["code/demo"]
		w.proxy.mu.Unlock()
		if left != nil {
			t.Fatal("残留半初始化进程")
		}
	}
	reply, status, _, err := recoveryRPC(srv.URL, sid, "tools/call", map[string]any{"name": "read_file", "arguments": map[string]any{"crash": true}})
	if err != nil || status != 200 || reply.Error == nil {
		t.Fatal(reply, status, err)
	}
	journal, _ := os.ReadFile(filepath.Join(w.Home, "mcp-journal"))
	if strings.Count(string(journal), "call\n") != 1 {
		t.Fatal("已发送的失败调用被重放", string(journal))
	}
	if err = w.ConfigureProject(defaults.Project{ID: "demo", RelPath: "demo", MCPBackend: "none"}); err != nil {
		t.Fatal(err)
	}
	reply, status, _, err = recoveryRPC(srv.URL, sid, "tools/list", nil)
	if err != nil || status != 200 || reply.Error == nil {
		t.Fatal("不可解析项目必须返回 RPC 错误而非 404", reply, status, err)
	}
}
func TestMCPSSEActivityAndImmediateSessionClose(t *testing.T) {
	for _, reason := range []string{"delete", "expire", "proxy-close"} {
		t.Run(reason, func(t *testing.T) {
			w, srv, sid := newMCPRecoveryFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/mcp/code/demo", nil)
			req.Header.Set("Accept", "text/event-stream")
			req.Header.Set("Mcp-Session-Id", sid)
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			reader := bufio.NewReader(res.Body)
			if line, err := reader.ReadString('\n'); err != nil || line != ": connected\n" {
				t.Fatal(line, err)
			}
			if _, err := reader.ReadString('\n'); err != nil {
				t.Fatal(err)
			}
			w.proxy.mu.Lock()
			session := w.proxy.sessions[sid]
			session.last = time.Now().Add(-23 * time.Hour)
			w.proxy.mu.Unlock()
			w.proxy.Notify("code/demo")
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					t.Fatal(err)
				}
				if line == "\n" {
					break
				}
			}
			w.proxy.mu.Lock()
			last := session.last
			w.proxy.mu.Unlock()
			if time.Since(last) > time.Second {
				t.Fatal("SSE 消息未刷新活动时间", last)
			}
			ended := make(chan error, 1)
			go func() { _, err := io.Copy(io.Discard, reader); ended <- err }()
			switch reason {
			case "delete":
				req, _ := http.NewRequest("DELETE", srv.URL+"/mcp/code/demo", nil)
				req.Header.Set("Mcp-Session-Id", sid)
				r, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				r.Body.Close()
				if r.StatusCode != 204 {
					t.Fatal(r.StatusCode)
				}
			case "expire":
				w.proxy.mu.Lock()
				session.last = time.Now().Add(-25 * time.Hour)
				w.proxy.mu.Unlock()
				w.proxy.reapIdle(time.Now())
			case "proxy-close":
				w.proxy.Close()
			}
			select {
			case err := <-ended:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("会话关闭后 SSE 未立即结束")
			}
			select {
			case <-session.done:
			default:
				t.Fatal("会话 done 未关闭")
			}
		})
	}
}
func TestWorkerLogTailIsBoundedUTF8AndKeepsFullDefault(t *testing.T) {
	w := newTestWorker(t)
	content := "OLD_HEAD\n" + strings.Repeat("中文测试", 100000) + "\nLATEST_FINAL_JSON"
	path := filepath.Join(w.Store.LogDir("tail-test"), "output.log")
	if err := AtomicWrite(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(w.Handler())
	defer srv.Close()
	for _, raw := range []string{"", "0", "-1", "18", "19", "20", "32768", "1048576", "2097152"} {
		t.Run(raw, func(t *testing.T) {
			res, err := http.Get(srv.URL + "/logs/tail-test?tail_bytes=" + raw)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			b, err := io.ReadAll(res.Body)
			if err != nil || res.StatusCode != 200 {
				t.Fatal(res.StatusCode, err)
			}
			tail, _ := strconv.Atoi(raw)
			if tail <= 0 {
				if string(b) != content {
					t.Fatal("默认完整日志行为改变")
				}
				return
			}
			tail = min(tail, 1<<20)
			if len(b) > tail || !utf8.Valid(b) || !strings.HasSuffix(content, string(b)) || !strings.HasSuffix(string(b), "LATEST_FINAL_JSON") || res.Header.Get("X-Log-Truncated") != "true" || res.Header.Get("X-Log-Total-Bytes") != strconv.Itoa(len(content)) {
				t.Fatalf("尾部错误: bytes=%d headers=%v valid=%t", len(b), res.Header, utf8.Valid(b))
			}
		})
	}
	if err := AtomicWrite(path, []byte("短日志"), 0600); err != nil {
		t.Fatal(err)
	}
	res, err := http.Get(srv.URL + "/logs/tail-test?tail_bytes=32768")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if string(b) != "短日志" || res.Header.Get("X-Log-Truncated") != "false" || res.Header.Get("X-Log-Total-Bytes") != "9" {
		t.Fatal(string(b), res.Header)
	}
	res, err = http.Get(srv.URL + "/logs/tail-test?tail_bytes=not-an-integer")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatal(res.StatusCode)
	}
}
func TestSummaryUTF8LimitAndRunnerPreservesFullLog(t *testing.T) {
	for _, summary := range []string{"短消息", strings.Repeat("a", summaryMaxBytes), strings.Repeat("中文测试", 5000), strings.Repeat("a", summaryMaxBytes+1)} {
		result := boundedSummary(summary)
		if !utf8.ValidString(result) || len(result) > summaryMaxBytes {
			t.Fatal("摘要越界或不是 UTF-8", len(result))
		}
		if len(summary) <= summaryMaxBytes {
			if result != summary {
				t.Fatal("短摘要被修改")
			}
		} else if !strings.HasSuffix(result, summaryTruncatedMarker) || !strings.HasPrefix(summary, strings.TrimSuffix(result, summaryTruncatedMarker)) {
			t.Fatal("摘要截断错误")
		}
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip(err)
	}
	home := t.TempDir()
	store := Store{Home: home}
	summary := strings.Repeat("中文测试", 5000)
	script := filepath.Join(home, "agent.py")
	if err = os.WriteFile(script, []byte(`import json
print(json.dumps({'type':'item.completed','item':{'type':'agent_message','text':'中文测试'*5000}},ensure_ascii=False),flush=True)
`), 0600); err != nil {
		t.Fatal(err)
	}
	r := Run{Request: protocol.TaskDispatch{DispatchID: "summary-test", TaskID: "summary-task", ProjectID: "demo", Mode: "background", TimeoutSec: 10}, ProjectDir: home, Template: defaults.AgentTemplate{Cmd: []string{python, script}}}
	if err = store.Create(&r); err != nil {
		t.Fatal(err)
	}
	if err = ExecuteRun(home, "summary-test"); err != nil {
		t.Fatal(err)
	}
	r, err = store.Read("summary-test")
	if err != nil || r.Event.Summary != boundedSummary(summary) || r.Event.Event != "completed" {
		t.Fatal(r.Event.Event, len(r.Event.Summary), err)
	}
	b, err := os.ReadFile(filepath.Join(store.LogDir("summary-test"), "output.log"))
	if err != nil || !bytes.Contains(b, []byte(summary)) {
		t.Fatal("完整输出日志被截断", len(b), err)
	}
}

func TestAgentRuntimeKindAliasesAndExplicitOverride(t *testing.T) {
	for _, tc := range []struct{ name, executable, runtime, want string }{
		{"codex-cli", "wrapper", "", "codex"}, {"DSH.EXE", "wrapper", "", "dsh"}, {"ANTIGRAVITY-CLI", "wrapper", "", "agy"},
		{"my-codex-alias", "codex", "", "codex"}, {"my-codex-alias", "/usr/local/bin/Codex.EXE", "", "codex"},
		{"my-dsh-alias", `C:\tools\DSH.exe`, "", "dsh"}, {"my-agy-alias", "/opt/bin/agy", "", "agy"},
		{"wrapped", "wrapper", " CoDeX ", "codex"}, {"wrapped", "wrapper", " AGY.EXE ", "agy"},
		{"codex-cli", "codex", "custom", "custom"}, {"dsh", "dsh", "other-runtime", "custom"}, {"unknown", "script", "", ""}, {"unknown", "", "", ""},
	} {
		template := defaults.AgentTemplate{Runtime: tc.runtime}
		if tc.executable != "" {
			template.Cmd = []string{tc.executable}
		}
		if got := agentRuntimeKind(tc.name, template); got != tc.want {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
}

func TestRuntimeAliasesRetainIsolationAndModelCatalog(t *testing.T) {
	home, native, project := t.TempDir(), t.TempDir(), t.TempDir()
	catalog := filepath.Join(native, "catalogs", "models.json")
	if err := AtomicWrite(catalog, []byte(`{"models":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(filepath.Join(native, ".codex", "config.toml"), []byte("model = \"example-model\"\nmodel_catalog_json = \"~/catalogs/models.json\" # local catalog\n[mcp_servers.private]\nurl = \"http://private.invalid\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bundle := range []string{"dev", "walkthrough"} {
		if err := AtomicWrite(filepath.Join(home, "synced", bundle, "AGENTS.md"), []byte(bundle+" rules"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, executable, runtime string }{{"my-codex-alias", "codex", ""}, {"my-codex-alias", "/usr/local/bin/codex", ""}, {"wrapped", "wrapper", "codex"}} {
		for _, mode := range []string{"new", "new_clean"} {
			extra := map[string]string{"dispatch_id": "alias-runtime", "user_home": native, "executable": tc.executable, "runtime": tc.runtime}
			alias, err := PrepareAgentRuntime(home, "dev", tc.name, mode, project, extra)
			if err != nil {
				t.Fatal(tc, mode, err)
			}
			builtin, err := PrepareAgentRuntime(home, "dev", "codex-cli", mode, project, map[string]string{"dispatch_id": "alias-runtime", "user_home": native})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(alias, builtin) {
				t.Fatal("别名隔离与内置不一致", alias, builtin)
			}
			configPath := filepath.Join(strings.TrimPrefix(alias.Env[0], "CODEX_HOME="), "config.toml")
			b, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(b), "model_catalog_json = "+strconv.Quote(catalog)) || strings.Contains(string(b), "private.invalid") {
				t.Fatal(string(b))
			}
			if mode == "new_clean" && (!strings.Contains(string(b), "memories = false") || alias.PromptPrefix != "walkthrough rules") {
				t.Fatal("clean 隔离缺失", string(b), alias)
			}
		}
	}
	for _, value := range []string{`"~/catalogs/models.json"`, `'~/catalogs/models.json'`, `"/absolute/models.json"`} {
		input := "model_catalog_json = " + value + "\n[model_providers.demo]\nname = \"demo\"\n"
		out := codexModelConfig(input, native)
		want := strconv.Quote(catalog)
		if strings.Contains(value, "/absolute/") {
			want = value
		}
		if !strings.Contains(out, "model_catalog_json = "+want) || !strings.Contains(out, "[model_providers.demo]") {
			t.Fatal(out)
		}
	}
	for _, tc := range []struct{ name, runtime, executable string }{{"my-agy-alias", "", "agy"}, {"wrapped", "agy", "wrapper"}} {
		_, err := PrepareAgentRuntime(home, "dev", tc.name, "new_clean", project, map[string]string{"dispatch_id": "clean-agy", "user_home": native, "runtime": tc.runtime, "executable": tc.executable})
		if err == nil || !strings.Contains(err.Error(), "clean") {
			t.Fatal("别名绕过 agy 隔离拒绝", err)
		}
	}
	custom, err := PrepareAgentRuntime(home, "dev", "codex-cli", "new_clean", project, map[string]string{"dispatch_id": "custom", "user_home": native, "runtime": "custom", "executable": "codex"})
	if err == nil || !strings.Contains(err.Error(), "clean") || !reflect.DeepEqual(custom, AgentRuntime{}) {
		t.Fatal("custom 不得静默接受未验证 clean 隔离", custom, err)
	}
}

func TestRuntimeAliasReadOnlyOptions(t *testing.T) {
	legacy := map[string]defaults.AgentTemplate{
		"codex-cli":       defaults.DefaultAgentTemplates()["codex-cli"],
		"dsh":             {Cmd: []string{"dsh", "--profile", "headless", "--json", "--approval-policy", "never", "-"}, Stdin: true, ResumeCmd: []string{"dsh", "--profile", "headless", "--json", "--approval-policy", "never", "--session-id", "{{session_id}}", "-"}},
		"antigravity-cli": {Cmd: []string{"agy", "--input-format", "stream-json", "--output-format", "stream-json", "--mode", "accept-edits"}, Stdin: true, ResumeArgs: []string{"--conversation", "{{session_id}}"}},
	}
	for _, tc := range []struct{ alias, builtin string }{{"my-codex-alias", "codex-cli"}, {"my-dsh-alias", "dsh"}, {"my-agy-alias", "antigravity-cli"}} {
		template := legacy[tc.builtin]
		got := readOnlyAgentTemplate(tc.alias, template)
		want := readOnlyAgentTemplate(tc.builtin, template)
		if !reflect.DeepEqual(got, want) {
			t.Fatal(tc, got, want)
		}
		switch agentRuntimeKind(tc.alias, template) {
		case "codex":
			if !strings.Contains(strings.Join(got.Cmd, " "), "--sandbox read-only") || !strings.Contains(strings.Join(got.ResumeCmd, " "), `-c sandbox_mode="read-only" {{session_id}} -`) {
				t.Fatal(got)
			}
		case "dsh":
			if !strings.Contains(strings.Join(got.ResumeCmd, " "), "--permission-mode read-only --session-id {{session_id}} -") {
				t.Fatal(got)
			}
		case "agy":
			if !strings.Contains(strings.Join(got.Cmd, " "), "--mode plan") {
				t.Fatal(got)
			}
		}
		template.Runtime = "custom"
		if got := readOnlyAgentTemplate(tc.builtin, template); !reflect.DeepEqual(got, template) {
			t.Fatal("custom 仍受家族注入", got)
		}
	}
	// ACP transports 通过协议选项或 family-specific runtime patch 设定只读模式。
	for _, name := range []string{"z-cli", "codebuddy"} {
		tpl := defaults.DefaultAgentTemplates()[name]
		if got := readOnlyAgentTemplate(name, tpl); !reflect.DeepEqual(got, tpl) {
			t.Fatalf("ACP 模板不应被注入命令行只读参数: %s got=%+v", name, got)
		}
	}
}

func TestAGYAliasRunnerWrapsJSONStdinAndCustomKeepsRaw(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip(err)
	}
	for _, explicit := range []bool{false, true} {
		t.Run(strconv.FormatBool(explicit), func(t *testing.T) {
			home := t.TempDir()
			executable := filepath.Join(home, "agy")
			if err := os.Symlink(python, executable); err != nil {
				t.Skip(err)
			}
			script := filepath.Join(home, "capture.py")
			if err := os.WriteFile(script, []byte("import sys,pathlib,json\npathlib.Path('stdin.txt').write_text(sys.stdin.read())\nprint(json.dumps({'event':'result','result':{'status':'SUCCESS','response':'captured'}}))\n"), 0600); err != nil {
				t.Fatal(err)
			}
			template := defaults.AgentTemplate{Cmd: []string{executable, script, "--input-format", "stream-json", "--output-format", "stream-json"}, Stdin: true}
			if explicit {
				template.Runtime = "custom"
			}
			store := Store{Home: home}
			prompt := "带换行的提示词\n末行"
			r := Run{Request: protocol.TaskDispatch{DispatchID: "alias-stdin", TaskID: "task", ProjectID: "demo", Mode: "background", Selection: protocol.Selection{Harness: "my-agy-alias"}, TimeoutSec: 10}, ProjectDir: home, Prompt: prompt, Template: template}
			if err = store.Create(&r); err != nil {
				t.Fatal(err)
			}
			if err = ExecuteRun(home, "alias-stdin"); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(home, "stdin.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if explicit {
				if string(b) != prompt {
					t.Fatal("custom stdin 被改写", string(b))
				}
			} else {
				var input struct {
					Event   string `json:"event"`
					Message struct {
						Content string `json:"content"`
					} `json:"message"`
				}
				if err = json.Unmarshal(b, &input); err != nil || input.Event != "user" || input.Message.Content != prompt || !bytes.HasSuffix(b, []byte("\n")) {
					t.Fatal(string(b), err)
				}
			}
		})
	}
}

func TestEmptyOverrideHidesAndRejectsBuiltinAgent(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "demo"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := defaults.WorkerConfig{HostID: "hidden-fixture", ProjectsRoot: root, Overrides: defaults.Overrides{AgentTemplates: map[string]defaults.AgentTemplate{"dsh": {Cmd: []string{}}}}}
	w, err := New(t.TempDir(), cfg, "dev", false)
	if err != nil {
		t.Fatal(err)
	}
	defer w.proxy.Close()
	for _, h := range w.Hello().Harnesses {
		if h.Name == "dsh" {
			t.Fatal("已隐藏的 dsh 仍暴露")
		}
	}
	_, err = w.Dispatch(protocol.TaskDispatch{DispatchID: "hidden-agent", TaskID: "hidden-task", ProjectID: "demo", Mode: "background", Selection: protocol.Selection{Harness: "dsh"}, Payload: protocol.DispatchPayload{Prompt: "fixture"}})
	if err == nil || err.Error() != "未知后台执行工具 harness" {
		t.Fatal(err)
	}
	if _, err = w.Store.Read("hidden-agent"); !os.IsNotExist(err) {
		t.Fatal("禁用入口仍产生任务", err)
	}
}

func TestWorkerInstanceIDAndAcceptedDispatch(t *testing.T) {
	w := newTestWorker(t)
	first, again := w.Hello(), w.Hello()
	if first.InstanceID == "" || first.InstanceID != again.InstanceID {
		t.Fatal(first.InstanceID, again.InstanceID)
	}
	other, err := New(w.Home, w.Config, "dev", false)
	if err != nil {
		t.Fatal(err)
	}
	defer other.proxy.Close()
	if other.Hello().InstanceID == first.InstanceID {
		t.Fatal("重建 Worker 复用了 instance_id")
	}
	w.Desktop = true
	q := protocol.TaskDispatch{DispatchID: "accepted-desktop", TaskID: "accepted-task", ProjectID: "demo", Mode: "desktop", Payload: protocol.DispatchPayload{Prompt: "fixture"}}
	accepted, err := w.Dispatch(q)
	if err != nil {
		t.Fatal(err)
	}
	r, err := w.Store.Read(q.DispatchID)
	if err != nil || r.Event.Event != "accepted" || accepted["event"] != "accepted" || accepted["facts"].(protocol.RunFacts).ResultReady {
		t.Fatal(accepted, r.Event, err)
	}
	if !strings.Contains(r.Prompt, "最后一行输出单行 JSON 对象") || !strings.Contains(r.Prompt, "summary（纯文本字符串）") || !strings.Contains(r.Prompt, "如任务另有约定字段（如 verdict 等）一并放入同一 JSON 对象中") {
		t.Fatal("提示词没有单行 JSON 字符串契约")
	}
	againAccepted, err := w.Dispatch(q)
	if err != nil || againAccepted["event"] != "accepted" || againAccepted["already_exists"] != true {
		t.Fatal(againAccepted, err)
	}
}
func TestDispatchReplyIncludesSynchronousRunnerFailure(t *testing.T) {
	w := newTestWorker(t)
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip(err)
	}
	w.agents["fixture"] = defaults.AgentTemplate{Cmd: []string{python, "-c", "print('unused')"}, Runtime: "custom"}
	t.Setenv("DIST_AGENT_DIRECT_RUNNER", "1")
	if err = os.WriteFile(filepath.Join(w.Home, "logs"), []byte("blocks runner log directory"), 0600); err != nil {
		t.Fatal(err)
	}
	q := protocol.TaskDispatch{DispatchID: "runner-fails", TaskID: "runner-fails", ProjectID: "demo", Mode: "background", Selection: protocol.Selection{Harness: "fixture"}}
	reply, err := w.Dispatch(q)
	if err != nil {
		t.Fatal(err)
	}
	if reply["event"] != "failed" || !reply["facts"].(protocol.RunFacts).ResultReady {
		t.Fatal(reply)
	}
	r, err := w.Store.Read(q.DispatchID)
	if err != nil || r.Event.ErrorCategory != "runtime_crash" {
		t.Fatal(r.Event, err)
	}
}
func TestDesktopHookSummaryIsBoundedAndLogComplete(t *testing.T) {
	w := newTestWorker(t)
	w.Desktop = true
	q := protocol.TaskDispatch{DispatchID: "hook-long", TaskID: "hook-long", ProjectID: "demo", Mode: "desktop"}
	if _, err := w.Dispatch(q); err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("桌面结论", 6000)
	if err := w.Hook(protocol.Hook{DispatchID: q.DispatchID, Event: "completed", Summary: text}); err != nil {
		t.Fatal(err)
	}
	r, err := w.Store.Read(q.DispatchID)
	if err != nil || r.Event.Summary != boundedSummary(text) || !utf8.ValidString(r.Event.Summary) || len(r.Event.Summary) > 16<<10 {
		t.Fatal(len(r.Event.Summary), err)
	}
	log, err := os.ReadFile(filepath.Join(w.Store.LogDir(q.DispatchID), "output.log"))
	if err != nil || string(log) != text+"\n" {
		t.Fatal("Hook 完整日志丢失", err)
	}
	q.DispatchID = "hook-next"
	q.TaskID = "hook-next"
	if _, err = w.Dispatch(q); err != nil {
		t.Fatal("completed 未释放桌面锁", err)
	}
}
func TestUnmarshalHookStructuredSummary(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{"event":"needs_input","summary":{"answer":"中文", "items": [1,2]},"needs_input_reason":"确认","session_id":"session-one"}`, `{"answer":"中文","items":[1,2]}`},
		{`{"event":"needs_input","summary":["中文", {"ok":true}],"needs_input_reason":"确认","session_id":"session-one"}`, `["中文",{"ok":true}]`},
		{`{"event":"needs_input","summary":"纯文本","needs_input_reason":"确认","session_id":"session-one"}`, "纯文本"},
		{`{"event":"needs_input","summary":null,"needs_input_reason":"确认","session_id":"session-one"}`, ""},
		{`{"event":"needs_input","needs_input_reason":"确认","session_id":"session-one"}`, ""},
	} {
		h, ok := unmarshalHook([]byte(tc.raw))
		if !ok || h.Summary != tc.want || h.Event != "needs_input" || h.NeedsInputReason != "确认" || h.SessionID != "session-one" {
			t.Fatal(h, ok)
		}
		var event protocol.TaskEvent
		parseAgentEvent(map[string]any{"type": "agent_message", "text": tc.raw}, &event)
		if event.Event != "needs_input" || event.NeedsInputReason != "确认" || event.SessionID != "session-one" {
			t.Fatal(event)
		}
		if tc.want != "" && event.Summary != tc.want {
			t.Fatal(event.Summary)
		}
	}
	for _, raw := range []string{`{"summary":123}`, `{"summary":true}`, `{bad}`, `{"event":3}`} {
		if _, ok := unmarshalHook([]byte(raw)); ok {
			t.Fatal("accepted malformed", raw)
		}
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip(err)
	}
	home := t.TempDir()
	store := Store{Home: home}
	script := filepath.Join(home, "result.py")
	if err = os.WriteFile(script, []byte("import json,os,pathlib\npathlib.Path(os.environ['DIST_RESULT_FILE']).write_text(json.dumps({'event':'needs_input','summary':{'detail':'中文'},'needs_input_reason':'fixture confirm'},ensure_ascii=False))\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r := Run{Request: protocol.TaskDispatch{DispatchID: "structured-result", TaskID: "structured-task", ProjectID: "demo", Mode: "background", TimeoutSec: 10}, ProjectDir: home, Template: defaults.AgentTemplate{Cmd: []string{python, script}}}
	if err = store.Create(&r); err != nil {
		t.Fatal(err)
	}
	if err = ExecuteRun(home, r.Request.DispatchID); err != nil {
		t.Fatal(err)
	}
	r, err = store.Read(r.Request.DispatchID)
	if err != nil || r.Event.Event != "needs_input" || r.Event.Summary != `{"detail":"中文"}` || r.Event.NeedsInputReason != "fixture confirm" {
		t.Fatal(r.Event, err)
	}
}

func TestClassifyFailureQuotaAndNegativeCases(t *testing.T) {
	for _, tc := range []struct {
		text string
		want string
	}{
		{"exceeded retry limit, last status: 429 Too Many Requests", "quota_exceeded"},
		{"[1308][已达到 5 小时的使用上限]", "quota_exceeded"},
		{"HTTP 429", "quota_exceeded"},
		{"http status code 429", "quota_exceeded"},
		{"429 rate limited by upstream", "quota_exceeded"},
		{"Too Many Requests", "quota_exceeded"},
		{"API quota exceeded for model", "quota_exceeded"},
		{"assertion failed: expected 3 got 4", "business_or_test_failed"},
		{"internal/worker/runner.go:429: assertion failed: expected 3 got 4", "business_or_test_failed"},
		{"code.go:429: assertion failed", "business_or_test_failed"},
		{"commit a429bc1 failed the test suite", "business_or_test_failed"},
		{"assertion failed: expected 429 got 430", "business_or_test_failed"},
		{"exit status 1\nexpected 429 items, got 430", "business_or_test_failed"},
		{"permission denied", "tool_error"},
		{"connection refused", "network_error"},
	} {
		if got := classifyFailure(tc.text); got != tc.want {
			t.Errorf("classifyFailure(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}

func TestDSHLauncherOptionsAndDispatchPlacement(t *testing.T) {
	templates := defaults.DefaultAgentTemplates()
	legacyDSH := defaults.AgentTemplate{
		Cmd:       []string{"dsh", "--profile", "headless", "--json", "--approval-policy", "never", "-"},
		Stdin:     true,
		ResumeCmd: []string{"dsh", "--profile", "headless", "--json", "--approval-policy", "never", "--session-id", "{{session_id}}", "-"},
	}
	runtimePatch := []string{"--patch", "/runtime/dsh-patch.yml"}

	// 1. 传统 headless dsh 模板 Cmd，且不修改原切片底层数组。
	orig := make([]string, len(legacyDSH.Cmd), len(legacyDSH.Cmd)+4)
	copy(orig, legacyDSH.Cmd)
	origSnap := append([]string{}, orig...)
	gotBuiltinCmd := dshLauncherOptions(orig, runtimePatch)
	wantBuiltinCmd := []string{"dsh", "--profile", "headless", "--patch", "/runtime/dsh-patch.yml", "--json", "--approval-policy", "never", "-"}
	if !reflect.DeepEqual(gotBuiltinCmd, wantBuiltinCmd) {
		t.Fatalf("内置 dsh Cmd 插入错误: got %q want %q", gotBuiltinCmd, wantBuiltinCmd)
	}
	if !reflect.DeepEqual(orig, origSnap) {
		t.Fatalf("原切片被就地修改: got %q want %q", orig, origSnap)
	}

	// 2. DSH 继续使用现有 headless 模板，ACP 新入口由通用 ACP 运行器处理。
	gotBuiltinResume := dshLauncherOptions(legacyDSH.ResumeCmd, runtimePatch)
	wantBuiltinResume := []string{"dsh", "--profile", "headless", "--patch", "/runtime/dsh-patch.yml", "--json", "--approval-policy", "never", "--session-id", "{{session_id}}", "-"}
	if !reflect.DeepEqual(gotBuiltinResume, wantBuiltinResume) {
		t.Fatalf("内置 dsh ResumeCmd 插入错误: got %q want %q", gotBuiltinResume, wantBuiltinResume)
	}
	if gotDefault := dshLauncherOptions(templates["dsh"].Cmd, runtimePatch); !reflect.DeepEqual(gotDefault, []string{"dsh", "--profile", "acp", "--patch", "/runtime/dsh-patch.yml"}) {
		t.Fatalf("默认 DSH Cmd 插入错误: got %q", gotDefault)
	}

	// 5. 位置 profile 名形式（含与不含模板级 --patch）。
	gotPositional := dshLauncherOptions([]string{"dsh", "headless", "--json", "--approval-policy", "never", "-"}, runtimePatch)
	wantPositional := []string{"dsh", "headless", "--patch", "/runtime/dsh-patch.yml", "--json", "--approval-policy", "never", "-"}
	if !reflect.DeepEqual(gotPositional, wantPositional) {
		t.Fatalf("位置 profile 插入错误: got %q want %q", gotPositional, wantPositional)
	}
	gotPositionalWithPatch := dshLauncherOptions([]string{"dsh", "headless", "--patch", "/path/dsh-glm-max.yml", "--json", "-"}, runtimePatch)
	wantPositionalWithPatch := []string{"dsh", "headless", "--patch", "/path/dsh-glm-max.yml", "--patch", "/runtime/dsh-patch.yml", "--json", "-"}
	if !reflect.DeepEqual(gotPositionalWithPatch, wantPositionalWithPatch) {
		t.Fatalf("位置 profile + 模板 patch 插入错误: got %q want %q", gotPositionalWithPatch, wantPositionalWithPatch)
	}

	// 6. 非启动器选项在首位、仅启动器参数、--from-default-profile、等号形式与空 options。
	gotAppFirst := dshLauncherOptions([]string{"dsh", "--add-dir", "/x", "--json", "-"}, runtimePatch)
	wantAppFirst := []string{"dsh", "--patch", "/runtime/dsh-patch.yml", "--add-dir", "/x", "--json", "-"}
	if !reflect.DeepEqual(gotAppFirst, wantAppFirst) {
		t.Fatalf("应用选项在首位插入错误: got %q want %q", gotAppFirst, wantAppFirst)
	}
	gotLauncherOnly := dshLauncherOptions([]string{"dsh", "--from-default-profile", "headless", "--patch=/path/m.yml"}, runtimePatch)
	wantLauncherOnly := []string{"dsh", "--from-default-profile", "headless", "--patch=/path/m.yml", "--patch", "/runtime/dsh-patch.yml"}
	if !reflect.DeepEqual(gotLauncherOnly, wantLauncherOnly) {
		t.Fatalf("仅启动器参数追加错误: got %q want %q", gotLauncherOnly, wantLauncherOnly)
	}
	if gotEmpty := dshLauncherOptions(orig, nil); !reflect.DeepEqual(gotEmpty, origSnap) {
		t.Fatalf("空 options 未原样返回: got %q", gotEmpty)
	}

	// 3 & 4 & 7. 通过真实 Dispatch 验证自定义 dsh（read_only + new/resume）及 codex 回归。
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip(err)
	}
	t.Setenv("DIST_AGENT_DIRECT_RUNNER", "1")
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	if err = AtomicWrite(filepath.Join(fakeHome, ".codex/auth.json"), []byte(`{"token":"fixture"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err = AtomicWrite(filepath.Join(fakeHome, ".codex/config.toml"), []byte("model = \"fixture\"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// 在临时 PATH 中准备名为 dsh 的可执行桩，既支持入口名 dsh 也支持自定义 runtime: dsh。
	binDir := t.TempDir()
	dshStub := filepath.Join(binDir, "dsh")
	if err = os.Symlink(python, dshStub); err != nil {
		t.Skip(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	w := newTestWorker(t)
	// 阻止 launchRunner 创建 logs 目录，使 Dispatch 同步完成落盘而不拉起后台进程。
	if err = os.WriteFile(filepath.Join(w.Home, "logs"), []byte("block runner spawn"), 0600); err != nil {
		t.Fatal(err)
	}
	customCmd := []string{python, "--profile", "headless", "--patch", "/path/dsh-glm-max.yml", "--json", "--permission-mode", "danger-full-access", "-"}
	customResume := []string{python, "--profile", "headless", "--patch", "/path/dsh-glm-max.yml", "--json", "--permission-mode", "danger-full-access", "--session-id", "{{session_id}}", "-"}
	w.agents["dsh-glm-max"] = defaults.AgentTemplate{
		Runtime:   "dsh",
		Cmd:       customCmd,
		ResumeCmd: customResume,
		Stdin:     true,
	}
	w.agents["dsh"] = defaults.AgentTemplate{
		Cmd:       append([]string{dshStub}, customCmd[1:]...),
		ResumeCmd: append([]string{dshStub}, customResume[1:]...),
		Stdin:     true,
	}

	for _, tc := range []struct {
		id         string
		agentName  string
		wantBin    string
		sessionMod string
		sessionID  string
	}{
		{"dsh-custom-new", "dsh-glm-max", python, "new", ""},
		{"dsh-custom-resume", "dsh-glm-max", python, "resume", "session-resume-1"},
		{"dsh-entry-resume", "dsh", dshStub, "resume", "session-resume-2"},
	} {
		q := protocol.TaskDispatch{
			DispatchID:  tc.id,
			TaskID:      tc.id,
			ProjectID:   "demo",
			Mode:        "background",
			Selection:   protocol.Selection{Harness: tc.agentName},
			SessionMode: tc.sessionMod,
			SessionID:   tc.sessionID,
			VCSAndScope: protocol.VCSAndScope{ReadOnly: true},
			Payload:     protocol.DispatchPayload{Prompt: "inspect"},
		}
		if _, err := w.Dispatch(q); err != nil {
			t.Fatalf("%s dispatch 失败: %v", tc.id, err)
		}
		r, err := w.Store.Read(tc.id)
		if err != nil {
			t.Fatalf("%s 读取 run 失败: %v", tc.id, err)
		}
		runtimeFile := filepath.Join(w.Home, "runtime", "runs", tc.id, "dsh-patch.yml")
		wantCmd := []string{tc.wantBin, "--profile", "headless", "--patch", "/path/dsh-glm-max.yml", "--patch", runtimeFile, "--json", "--permission-mode", "read-only", "-"}
		if !reflect.DeepEqual(r.Template.Cmd, wantCmd) {
			t.Fatalf("%s Cmd 错误:\n got: %q\nwant: %q", tc.id, r.Template.Cmd, wantCmd)
		}
		wantResume := []string{tc.wantBin, "--profile", "headless", "--patch", "/path/dsh-glm-max.yml", "--patch", runtimeFile, "--json", "--permission-mode", "read-only", "--session-id", "{{session_id}}", "-"}
		if !reflect.DeepEqual(r.Template.ResumeCmd, wantResume) {
			t.Fatalf("%s ResumeCmd 错误:\n got: %q\nwant: %q", tc.id, r.Template.ResumeCmd, wantResume)
		}
		if strings.Contains(strings.Join(r.Template.Cmd, " "), "danger-full-access") || strings.Contains(strings.Join(r.Template.ResumeCmd, " "), "danger-full-access") {
			t.Fatalf("%s read_only 残留 danger-full-access: cmd=%q resume=%q", tc.id, r.Template.Cmd, r.Template.ResumeCmd)
		}
		expanded, err := expandCommand(r.Template, r, w.Home)
		if err != nil {
			t.Fatalf("%s expandCommand 失败: %v", tc.id, err)
		}
		if tc.sessionMod == "resume" {
			wantExpanded := append([]string{}, wantResume...)
			wantExpanded[len(wantExpanded)-2] = tc.sessionID
			if !reflect.DeepEqual(expanded, wantExpanded) {
				t.Fatalf("%s resume 展开错误:\n got: %q\nwant: %q", tc.id, expanded, wantExpanded)
			}
		} else if !reflect.DeepEqual(expanded, wantCmd) {
			t.Fatalf("%s new 展开错误:\n got: %q\nwant: %q", tc.id, expanded, wantCmd)
		}
	}

	// 7. 回归：codex 模板（runtime codex）仍走 commandOptions，-c 位于 - 与 {{session_id}} 之前。
	w.agents["codex-fixture"] = defaults.AgentTemplate{
		Runtime:   "codex",
		Cmd:       []string{python, "exec", "--json", "--cd", "{{project_dir}}", "--sandbox", "workspace-write", "-"},
		ResumeCmd: []string{python, "exec", "resume", "--json", "{{session_id}}", "-"},
		Stdin:     true,
	}
	codexReq := protocol.TaskDispatch{
		DispatchID:  "codex-regression",
		TaskID:      "codex-regression",
		ProjectID:   "demo",
		Mode:        "background",
		Selection:   protocol.Selection{Harness: "codex-fixture"},
		SessionMode: "new_clean",
		VCSAndScope: protocol.VCSAndScope{ReadOnly: true},
		Payload:     protocol.DispatchPayload{Prompt: "inspect"},
	}
	if _, err := w.Dispatch(codexReq); err != nil {
		t.Fatalf("codex dispatch 失败: %v", err)
	}
	codexRun, err := w.Store.Read(codexReq.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	dashIdx := -1
	firstCIdx := -1
	for i, arg := range codexRun.Template.Cmd {
		if arg == "-c" && firstCIdx == -1 {
			firstCIdx = i
		}
		if arg == "-" {
			dashIdx = i
			break
		}
	}
	if firstCIdx < 0 || dashIdx < 0 || firstCIdx >= dashIdx || !strings.Contains(strings.Join(codexRun.Template.Cmd, " "), "--sandbox read-only") {
		t.Fatalf("codex Cmd 回归失败: %q", codexRun.Template.Cmd)
	}
	resumeJoined := strings.Join(codexRun.Template.ResumeCmd, " ")
	if !strings.Contains(resumeJoined, `-c project_doc_max_bytes=0`) || !strings.HasSuffix(resumeJoined, " {{session_id}} -") {
		t.Fatalf("codex ResumeCmd 回归失败: %q", codexRun.Template.ResumeCmd)
	}
}

func TestDSHLauncherOptionsAcceptedByRealDSH(t *testing.T) {
	dshPath, err := exec.LookPath("dsh")
	if err != nil {
		t.Skip("本机未安装 dsh，跳过真实启动器验证")
	}
	dir := t.TempDir()
	modelPatch := filepath.Join(dir, "model.yml")
	runtimePatch := filepath.Join(dir, "runtime.yml")
	if err := os.WriteFile(modelPatch, []byte("- id: skill-filesystem\n  config:\n    includeDefaultRoots: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runtimePatch, []byte("- id: skill-filesystem\n  config:\n    includeDefaultRoots: false\n    customSkillDirs: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	dshHome := filepath.Join(dir, "dsh-home")
	cases := []struct {
		name           string
		base           []string
		wantModelPatch bool
	}{
		{"builtin", []string{"dsh", "--profile", "headless", "--json", "--approval-policy", "never", "-"}, false},
		{"custom-with-template-patch", []string{"dsh", "--profile", "headless", "--patch", modelPatch, "--json", "--permission-mode", "read-only", "-"}, true},
		{"positional-profile", []string{"dsh", "headless", "--json", "--approval-policy", "never", "-"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			built := dshLauncherOptions(tc.base, []string{"--patch", runtimePatch})
			// --dump-config 仅接受启动器参数且不启动任何 profile，截断首个应用参数（--json）之前的部分交由真实启动器校验。
			appIdx := -1
			for i := 1; i < len(built); i++ {
				if built[i] == "--json" {
					appIdx = i
					break
				}
			}
			if appIdx < 0 {
				t.Fatalf("未找到应用参数边界: %q", built)
			}
			args := append(append([]string{}, built[1:appIdx]...), "--dump-config")
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, dshPath, args...)
			cmd.Env = append(os.Environ(), "DSH_HOME="+dshHome)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("真实 dsh 拒绝参数 %q: %v\n输出: %s", args, err, out)
			}
			text := string(out)
			if strings.Contains(strings.ToLower(text), "unknown option") {
				t.Fatalf("真实 dsh 报告 unknown option: %s", text)
			}
			runtimePos := strings.Index(text, runtimePatch)
			if runtimePos < 0 {
				t.Fatalf("真实 dsh --dump-config 未加载运行期 patch %s:\n%s", runtimePatch, text)
			}
			if tc.wantModelPatch {
				modelPos := strings.Index(text, modelPatch)
				if modelPos < 0 || modelPos > runtimePos {
					t.Fatalf("真实 dsh --dump-config 模板级 patch 顺序异常 (model=%d runtime=%d)", modelPos, runtimePos)
				}
			}
		})
	}
}
