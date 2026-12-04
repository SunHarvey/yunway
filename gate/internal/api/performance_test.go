package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"yunway/gate/internal/proxy"
	"yunway/gate/internal/testutil"
)

func TestGatePerformanceWindow(t *testing.T) {
	e := newEnv(t)
	var logs bytes.Buffer
	p := proxy.New(e.c, proxy.Options{
		Logger: slog.New(slog.NewJSONHandler(&logs, nil)), Metrics: &e.c.ConnectMetrics,
		TLSConfig: e.c.ProxyCert.TLSConfig(), RequireNLA: true,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	served := make(chan error, 1)
	go func() { served <- p.Serve(ln) }()
	path := "/api/v1/servers/" + e.srv.ID + "/connect"
	if got := e.do("POST", path, "", nil, nil); got != 401 {
		t.Fatalf("missing login: %d", got)
	}
	_, login := e.login("alice", "Alice-Pass-123", "")
	token := login["access_token"].(string)
	if got := e.do("POST", "/api/v1/servers/missing/connect", token, nil, nil); got != 404 {
		t.Fatalf("missing grant: %d", got)
	}
	var ticket struct {
		Token string
		Pin   string `json:"tls_sha256"`
	}
	if got := e.do("POST", path, token, nil, &ticket); got != 200 {
		t.Fatalf("connect status: %d", got)
	}
	// A TCP availability check that closes before sending the first packet.
	probe, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	probe.Close()
	conn, _, err := testutil.DialRDP(ln.Addr().String(), ticket.Pin, ticket.Token, true)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	payload := bytes.Repeat([]byte("x"), 32000)
	if _, err = conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(conn, make([]byte, len(payload))); err != nil {
		t.Fatal(err)
	}
	p.LogPerformance(time.Second)
	conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := p.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	p.LogPerformance(time.Second)
	p.LogPerformance(time.Second)

	type sample struct {
		Message  string         `json:"msg"`
		Online   int            `json:"online_sessions"`
		Up       int64          `json:"client_to_windows_bps"`
		Down     int64          `json:"windows_to_client_bps"`
		Issued   int            `json:"tokens_issued"`
		Mean     float64        `json:"issue_avg_ms"`
		Max      float64        `json:"issue_max_ms"`
		Failures map[string]int `json:"failures"`
	}
	var windows []sample
	decoder := json.NewDecoder(&logs)
	for {
		var s sample
		if err := decoder.Decode(&s); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if s.Message == "gate_performance" {
			windows = append(windows, s)
		}
	}
	if len(windows) != 3 {
		t.Fatalf("got %d metric records", len(windows))
	}
	active, drained, idle := windows[0], windows[1], windows[2]
	if active.Online != 1 || active.Up <= 0 || active.Down <= 0 || active.Issued != 1 || active.Mean <= 0 || active.Mean != active.Max {
		t.Fatalf("live transfer and successful issuance missing: %+v", active)
	}
	if active.Failures["api_auth"] != 1 || active.Failures["api_grant"] != 1 || active.Failures["proxy_bad_packet"]+drained.Failures["proxy_bad_packet"] != 1 {
		t.Fatalf("incorrect failures: %+v / %+v", active.Failures, drained.Failures)
	}
	if drained.Online != 0 || drained.Issued != 0 || idle.Up != 0 || idle.Down != 0 || idle.Mean != 0 || len(idle.Failures) != 0 {
		t.Fatalf("counters carried into idle window: %+v / %+v", drained, idle)
	}
}
