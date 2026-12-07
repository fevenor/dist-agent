package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"dist-agent/internal/defaults"
	"gopkg.in/yaml.v3"
)

func defaultHostID(hostname string) string {
	parts := strings.FieldsFunc(strings.ToLower(hostname), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
	id := strings.Join(parts, "-")
	if id == "" {
		return "win-pc"
	}
	return strings.TrimRight(id[:min(len(id), 128)], "-")
}

func setupConfig(hostID, address, token string) ([]byte, error) {
	hostID, address, token = strings.TrimSpace(hostID), strings.TrimSpace(address), strings.TrimSpace(token)
	if !defaults.ValidID(hostID) {
		return nil, errors.New("请填写有效的主机标识，例如 win-pc")
	}
	if token == "" {
		return nil, errors.New("请填写主控提供的局域网 Token")
	}
	bareAddress := !strings.Contains(address, "://")
	if bareAddress {
		address = "ws://" + address
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("请填写主控 IP 或域名及端口，例如 192.168.1.10:7700")
	}
	switch u.Scheme {
	case "http", "ws":
		u.Scheme = "ws"
	case "https", "wss":
		u.Scheme = "wss"
	default:
		return nil, errors.New("主控地址仅支持 IP/域名、http(s) 或 ws(s)")
	}
	if bareAddress && u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), "7700")
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/v1/ws"
	}
	if u.Path != "/v1/ws" {
		return nil, errors.New("请填写主控的 7700 端口地址，不是 DSH 网页地址")
	}
	return yaml.Marshal(struct {
		HostID       string `yaml:"host_id"`
		ControlWSURL string `yaml:"control_ws_url"`
		AuthToken    string `yaml:"auth_token"`
	}{hostID, u.String(), token})
}

func saveSetupConfig(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return errors.New("配置文件已存在，已保留原内容；请重新启动程序")
	}
	if err != nil {
		return fmt.Errorf("无法保存配置，请将程序放在可写目录：%w", err)
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("配置保存失败：%w", err)
	}
	return nil
}
