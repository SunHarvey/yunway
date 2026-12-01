package server

import (
	"net/http"

	"yunway/gate/internal/admin"
	"yunway/gate/internal/api"
	"yunway/gate/internal/core"
)

// NewHTTPHandler 组装所有 HTTP 路由。
func NewHTTPHandler(c *core.Core) (http.Handler, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})
	api.New(c).Register(mux)
	if c.Cfg.Admin.Enabled {
		h, err := admin.New(c)
		if err != nil {
			return nil, err
		}
		h.Register(mux)
	}
	return securityHeaders(mux), nil
}

// securityHeaders 给所有响应加上基本的安全响应头。
func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Referrer-Policy", "no-referrer")
		if r.TLS != nil {
			hd.Set("Strict-Transport-Security", "max-age=31536000")
		}
		h.ServeHTTP(w, r)
	})
}
