package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"dist-agent/internal/defaults"
)

var changeName = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`)
var openspecRead = map[string]bool{"context": true, "schemas": true, "list": true, "show": true, "status": true, "instructions": true, "validate": true}
var openspecFlags = map[string]bool{
	"--json": false, "--change": true, "--schema": true, "--strict": false, "--type": true,
	"--specs": false, "--changes": false, "--all": false, "--archived": false,
	"--sort": true, "--report": true,
}

type openSpecArgs struct {
	Subcommand string   `json:"subcommand"`
	Args       []string `json:"args"`
}

func validateOpenSpec(q openSpecArgs) ([]string, bool, error) {
	write := q.Subcommand == "new"
	if !write && !openspecRead[q.Subcommand] {
		return nil, false, errors.New("OpenSpec 子命令不允许")
	}
	if len(q.Args) > 32 {
		return nil, write, errors.New("OpenSpec 参数过多")
	}
	for _, arg := range q.Args {
		if arg == "" || len(arg) > 256 || strings.Contains(arg, "..") || strings.ContainsAny(arg, "/\\\r\n\x00:") {
			return nil, write, errors.New("OpenSpec 参数路径非法")
		}
	}
	start := 0
	if write {
		if len(q.Args) < 2 || q.Args[0] != "change" || !changeName.MatchString(q.Args[1]) {
			return nil, true, errors.New("仅允许 new change <kebab-name> [--schema <kebab-name>] [--json]")
		}
		start = 2
	}
	for i := start; i < len(q.Args); i++ {
		arg := q.Args[i]
		if write && arg != "--schema" && arg != "--json" {
			return nil, true, errors.New("new change 仅允许 --schema 与 --json")
		}
		if strings.HasPrefix(arg, "-") {
			needs, ok := openspecFlags[arg]
			if !ok {
				return nil, write, errors.New("OpenSpec flag 不允许: " + arg)
			}
			if needs {
				i++
				if i >= len(q.Args) || !changeName.MatchString(q.Args[i]) {
					return nil, write, errors.New("OpenSpec flag 缺少合法值")
				}
				value := q.Args[i]
				if arg == "--sort" && value != "recent" && value != "name" {
					return nil, write, errors.New("--sort 仅允许 recent 或 name")
				}
				if arg == "--report" && value != "full" && value != "findings" {
					return nil, write, errors.New("--report 仅允许 full 或 findings")
				}
			}
		} else if !changeName.MatchString(arg) {
			return nil, write, errors.New("OpenSpec 位置参数必须是 kebab-case 标识")
		}
	}
	return append([]string{q.Subcommand}, q.Args...), write, nil
}
func openSpecTool() map[string]any {
	return map[string]any{
		"name":        "dist_openspec",
		"description": "在远端项目执行受控 OpenSpec 查询、校验与创建提案。只读可用 list --specs --json、validate --all --report findings --json；new change demo-change --schema spec-driven --json 受只读门控。archive/apply/init/update 不允许，实施和归档须派单。",
		"inputSchema": map[string]any{
			"type": "object", "required": []string{"subcommand"}, "additionalProperties": false,
			"properties": map[string]any{
				"subcommand": map[string]any{"type": "string", "enum": []string{"context", "schemas", "list", "show", "status", "instructions", "validate", "new"}, "description": "仅限所列查询/校验命令与 new change；new 属于写操作。"},
				"args":       map[string]any{"type": "array", "items": map[string]string{"type": "string"}, "description": `独立参数数组，不经 shell。示例：["--specs","--json"]、["--changes","--sort","name","--json"]、["--all","--report","findings","--json"]；new 用 ["change","demo-change","--schema","spec-driven","--json"]。--sort 仅 recent/name，--report 仅 full/findings；查询还支持 --archived、--change、--schema、--strict、--type。禁止路径分隔符与 ..。`},
			},
		},
	}
}

type cappedOutput struct {
	bytes.Buffer
	truncated bool
}

func (b *cappedOutput) Write(p []byte) (int, error) {
	n := len(p)
	remaining := (512 << 10) - b.Len()
	if remaining < len(p) {
		b.truncated = true
		p = p[:remaining]
	}
	_, _ = b.Buffer.Write(p)
	return n, nil
}
func (p *Proxy) openSpec(ctx context.Context, id json.RawMessage, project, dir string, cfg defaults.MCPUpstream, args map[string]any) RPC {
	if !p.allowed("code/"+project, project, cfg, "dist_openspec") || !isDir(filepath.Join(dir, "openspec")) {
		return rpcError(id, -32001, "tool blocked by dist-agent gateway policy")
	}
	b, _ := json.Marshal(args)
	var q openSpecArgs
	if json.Unmarshal(b, &q) != nil {
		return rpcError(id, -32602, "invalid OpenSpec arguments")
	}
	cmdArgs, write, err := validateOpenSpec(q)
	if err != nil {
		return rpcError(id, -32602, err.Error())
	}
	p.w.mu.Lock()
	ro := p.w.policy.ReadOnly[project]
	p.w.mu.Unlock()
	if write && (ro || !contains(cfg.WriteTools, "dist_openspec")) || !write && !contains(cfg.ReadTools, "dist_openspec") {
		return rpcError(id, -32001, "tool blocked by dist-agent gateway policy")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "openspec", cmdArgs...)
	cmd.Dir = dir
	var output cappedOutput
	cmd.Stdout = &output
	cmd.Stderr = &output
	err = cmd.Run()
	text := output.String()
	if err != nil {
		text += "\n" + err.Error()
	}
	if output.truncated {
		text += "\n[输出截断]"
	}
	return rpcResult(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": err != nil})
}
