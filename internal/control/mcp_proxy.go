package control

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"dist-agent/internal/defaults"
	"dist-agent/internal/protocol"
)

func (s *Control) proxyCodeMCP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("project_id")
	if !defaults.ValidID(id) {
		http.Error(w, "非法项目标识", 400)
		return
	}
	p := s.Project(id)
	s.mu.Lock()
	h, ok := s.hosts[p.PrimaryHost]
	token := s.Config.AuthToken
	s.mu.Unlock()
	if !ok || h.State == protocol.HostOffline || h.State == protocol.HostUnreachable || p.MCPBackend == "none" {
		http.Error(w, "项目代码 MCP 不可用", 503)
		return
	}
	u, err := url.Parse(strings.TrimRight(h.MCPBaseURL, "/") + "/mcp/code/" + url.PathEscape(id))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		http.Error(w, "工作机 MCP 地址非法", 502)
		return
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = u.Scheme, u.Host
			pr.Out.URL.Path, pr.Out.URL.RawPath = u.Path, u.RawPath
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery
			pr.Out.Host = u.Host
			pr.Out.Header.Del("Origin")
			pr.Out.Header.Set("Authorization", "Bearer "+token)
		},
		FlushInterval: -1, // SSE 立即刷新；不设置整包超时。
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "工作机 MCP 连接失败", 502)
		},
	}
	proxy.ServeHTTP(w, r)
}
