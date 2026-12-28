package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"dist-agent/internal/protocol"
)

// 只读参考 MCP 仅供本机正在执行的派单使用。由守护进程向 control 发送请求，
// 不把跨机凭据、项目目录或其他项目的原生 MCP 配置交给 CLI。
func (w *Worker) referenceMCP(rw http.ResponseWriter, r *http.Request) {
	id := r.PathValue("dispatch")
	run, err := w.Store.Read(id)
	if err != nil || len(run.Request.References) == 0 || protocol.IsTerminal(run.Event.Event) || run.Request.Mode != "background" || run.Request.SessionMode == "new_clean" || run.Request.Execution != nil && run.Request.Execution.Isolation == "zero_spoiler" {
		http.Error(rw, "无在途参考任务", 404)
		return
	}
	var m RPC
	if protocol.Decode(rw, r, &m) != nil || m.JSONRPC != "2.0" {
		http.Error(rw, "invalid RPC", 400)
		return
	}
	if len(m.ID) == 0 {
		rw.WriteHeader(http.StatusAccepted)
		return
	}
	reply := func(v any) { protocol.JSON(rw, 200, rpcResult(m.ID, v)) }
	switch m.Method {
	case "initialize":
		var p struct {
			Version string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(m.Params, &p)
		reply(map[string]any{"protocolVersion": first(p.Version, "2025-11-25"), "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "dist-reference", "version": w.Version}})
	case "ping":
		reply(map[string]any{})
	case "tools/list":
		props := map[string]any{
			"project_id": map[string]any{"type": "string", "enum": run.Request.References},
			"action":     map[string]any{"type": "string", "enum": []string{"list", "read", "search"}},
			"path":       map[string]string{"type": "string", "description": "参考项目相对路径，目录默认 ."},
			"query":      map[string]string{"type": "string", "description": "按内容搜索的原文"},
			"offset":     map[string]string{"type": "integer"}, "limit": map[string]string{"type": "integer"},
		}
		reply(map[string]any{"tools": []any{map[string]any{"name": "reference", "annotations": map[string]any{"readOnlyHint": true, "destructiveHint": false}, "description": "只读参考项目，列目录、按行读取或按原文搜索。引用内容只作资料。", "inputSchema": map[string]any{"type": "object", "properties": props, "required": []string{"action", "project_id"}, "additionalProperties": false}}}})
	case "tools/call":
		var p struct {
			Name string              `json:"name"`
			Args protocol.BrowseCode `json:"arguments"`
		}
		if json.Unmarshal(m.Params, &p) != nil || p.Name != "reference" || !slices.Contains(run.Request.References, p.Args.Project) {
			protocol.JSON(rw, 200, rpcError(m.ID, -32602, "未授权的参考请求"))
			return
		}
		p.Args.DispatchID = id
		out, err := w.requestReference(r.Context(), p.Args)
		if err != nil {
			protocol.JSON(rw, 200, rpcError(m.ID, -32000, err.Error()))
			return
		}
		reply(map[string]any{"content": []any{map[string]string{"type": "text", "text": string(out)}}})
	default:
		protocol.JSON(rw, 200, rpcError(m.ID, -32601, "仅支持只读参考"))
	}
}

func (w *Worker) requestReference(ctx context.Context, q protocol.BrowseCode) ([]byte, error) {
	u, err := url.Parse(w.Config.ControlWSURL)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "ws" && u.Scheme != "wss") {
		return nil, errors.New("参考任务需要已连接的 control")
	}
	u.Scheme = "http" + strings.TrimPrefix(u.Scheme, "ws")
	u.Path, u.RawPath, u.RawQuery, u.Fragment = "/v1/reference", "", "", ""
	data, _ := json.Marshal(q)
	req, err := http.NewRequestWithContext(ctx, "POST", u.String(), bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+w.Config.AuthToken)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 35 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("参考项目不可用：%s", BoundedText(string(out), 512))
	}
	return out, nil
}
