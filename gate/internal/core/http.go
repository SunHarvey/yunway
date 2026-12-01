package core

import (
	"net"
	"net/http"
	"strings"
)

// ClientIP 返回请求的客户端 IP。只有配置了 api.trust_proxy_header 时才读取 X-Forwarded-For
// （取最后一个，即最靠近 Gate 的那层代理记录的地址）。
func (c *Core) ClientIP(r *http.Request) string {
	if c.Cfg.API.TrustProxyHeader {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			return strings.TrimSpace(parts[len(parts)-1])
		}
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}
