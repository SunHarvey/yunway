package api_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"yunway/gate/internal/api"
	"yunway/gate/internal/core"
	"yunway/gate/internal/proxy"
	"yunway/gate/internal/store"
	"yunway/gate/internal/totp"
)

func TestTOTPReplayAcrossClientAndAdmin(t *testing.T) {
	a := newEnv(t)
	b := peerEnv(t, a)
	if err := a.c.Store.Update(func(st *store.State) error {
		st.UserByID(a.usr.ID).IsAdmin = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(30 * time.Second)
	a.c.Now = func() time.Time { return now }
	b.c.Now = func() time.Time { return now }
	sec, _, err := a.c.EnableTOTP(a.usr.ID)
	if err != nil {
		t.Fatal(err)
	}
	code, _ := totp.Code(sec, now)
	if st, _ := a.login("alice", "Alice-Pass-123", code); st != 200 {
		t.Fatalf("initial client login: %d", st)
	}
	if _, err := b.c.Login("alice", "Alice-Pass-123", code, "127.0.0.1", true, "admin"); err != core.ErrTOTPInvalid {
		t.Fatalf("expected admin login to reject reused client code, got %v", err)
	}
}

func peerEnv(t *testing.T, e *env) *env {
	t.Helper()
	c, err := core.Open(e.c.Cfg, e.c.Log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	mux := http.NewServeMux()
	api.New(c).Register(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return &env{t: t, c: c, ts: ts, usr: e.usr, srv: e.srv, win: e.win}
}

func (e *env) assertSession(method, path, bearer string, body any, status int, code string) {
	e.t.Helper()
	var out map[string]any
	if got := e.do(method, path, bearer, body, &out); got != status || (code != "" && out["error"] != code) || (method == "GET" && status == 200 && (out == nil || len(out) != 0)) {
		e.t.Fatalf("%s %s: got %d, error %v; want %d %s", method, path, got, out["error"], status, code)
	}
}

func TestClientSessionAcrossGates(t *testing.T) {
	a := newEnv(t)
	b := peerEnv(t, a)
	start := time.Now().Truncate(30 * time.Second)
	a.c.Now = func() time.Time { return start }
	b.c.Now = func() time.Time { return start }
	secret, _, err := a.c.EnableTOTP(a.usr.ID)
	if err != nil {
		t.Fatal(err)
	}
	codeA, _ := totp.Code(secret, start)
	st, ar := a.login("alice", "Alice-Pass-123", codeA)
	if st != 200 {
		t.Fatalf("initial login: %d", st)
	}
	at := ar["access_token"].(string)
	b.assertSession("GET", "/api/v1/session", at, nil, 200, "")
	connectPath := "/api/v1/servers/" + a.srv.ID + "/connect"
	var conn map[string]any
	if st := a.do("POST", connectPath, at, nil, &conn); st != 200 {
		t.Fatalf("initial connect: %d", st)
	}
	if st, out := b.login("alice", "Alice-Pass-123", ""); st != 401 || out["error"] != "totp_required" {
		t.Fatalf("missing TOTP: %d", st)
	}
	if st, out := b.login("alice", "Alice-Pass-123", codeA); st != 401 || out["error"] != "totp_invalid" {
		t.Fatalf("cross-Gate replay: %d", st)
	}
	b.assertSession("GET", "/api/v1/session", at, nil, 200, "")
	b.c.Now = func() time.Time { return start.Add(30 * time.Second) }
	codeB, _ := totp.Code(secret, b.c.Now())
	st, br := b.login("alice", "Alice-Pass-123", codeB)
	if st != 200 {
		t.Fatalf("takeover login: %d", st)
	}
	bt := br["access_token"].(string)
	a.assertSession("GET", "/api/v1/session", bt, nil, 200, "")
	for _, path := range []string{"/api/v1/session", "/api/v1/me", "/api/v1/servers/" + a.srv.ID + "/credential"} {
		a.assertSession("GET", path, at, nil, 401, "session_replaced")
	}
	a.assertSession("POST", connectPath, at, nil, 401, "session_replaced")
	if _, err := a.c.Authorize(conn["token"].(string), "127.0.0.1"); err == nil {
		t.Fatal("unused superseded token accepted")
	}
	later := start.Add(a.c.Cfg.Security.ClientSessionTTL.Duration + time.Minute)
	a.c.Now = func() time.Time { return later }
	b.c.Now = func() time.Time { return later }
	code, _ := totp.Code(secret, later)
	body := map[string]string{"username": "alice", "password": "Alice-Pass-123", "totp_code": code}
	b.assertSession("GET", "/api/v1/session", bt, nil, 401, "session_expired")
	b.assertSession("GET", "/api/v1/session", at, nil, 401, "session_replaced")
	b.assertSession("POST", "/api/v1/session/reauth", at, body, 401, "session_replaced")
	var renewed map[string]any
	if st := a.do("POST", "/api/v1/session/reauth", bt, body, &renewed); st != 200 {
		t.Fatalf("current expired reauth: %d", st)
	}
	if renewed["expires_at"] == nil || renewed["user"] == nil {
		t.Fatal("reauth did not return login response")
	}
	b.assertSession("GET", "/api/v1/session", renewed["access_token"].(string), nil, 200, "")
}

func TestRevokedClientSessionRequiresFreshLogin(t *testing.T) {
	a := newEnv(t)
	st, out := a.login("alice", "Alice-Pass-123", "")
	if st != 200 {
		t.Fatalf("initial login: %d", st)
	}
	bearer := out["access_token"].(string)
	if err := a.c.Store.Update(func(st *store.State) error { st.UserByID(a.usr.ID).TokenGen++; return nil }); err != nil {
		t.Fatal(err)
	}
	a.assertSession("GET", "/api/v1/session", bearer, nil, 401, "session_revoked")
	a.assertSession("POST", "/api/v1/session/reauth", bearer, map[string]string{"username": "alice", "password": "Alice-Pass-123"}, 401, "session_revoked")
}

func TestConcurrentClientLoginsLeaveExactlyOneCurrent(t *testing.T) {
	a := newEnv(t)
	b := peerEnv(t, a)
	var wg sync.WaitGroup
	start := make(chan struct{})
	bearers := make(chan string, 2)
	for _, e := range []*env{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			st, out := e.login("alice", "Alice-Pass-123", "")
			if st != 200 {
				t.Errorf("concurrent login: %d", st)
				return
			}
			bearers <- out["access_token"].(string)
		}()
	}
	close(start)
	wg.Wait()
	close(bearers)
	current := 0
	for tok := range bearers {
		var out map[string]any
		switch st := a.do("GET", "/api/v1/session", tok, nil, &out); {
		case st == 200:
			current++
		case st == 401 && out["error"] == "session_replaced":
		default:
			t.Fatalf("unexpected status: %d %v", st, out["error"])
		}
	}
	if current != 1 {
		t.Fatalf("got %d current sessions", current)
	}
}

func TestTakeoverDuringConnectProbe(t *testing.T) {
	a := newEnv(t)
	// A plain test probe is sufficient; production TLS/NLA policy stays unchanged.
	a.c.Cfg.Security.RequireNLA = false
	b := peerEnv(t, a)
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := a.c.Store.Update(func(st *store.State) error {
		st.ServerByID(a.srv.ID).Address = ln.Addr().String()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	st, out := a.login("alice", "Alice-Pass-123", "")
	if st != 200 {
		t.Fatalf("login: %d", st)
	}
	at := out["access_token"].(string)
	response := make(chan int, 1)
	go func() { response <- a.do("POST", "/api/v1/servers/"+a.srv.ID+"/connect", at, nil, nil) }()
	ln.SetDeadline(time.Now().Add(time.Second))
	probe, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	probe.SetDeadline(time.Now().Add(time.Second))
	if _, err := proxy.ReadTPKT(probe); err != nil {
		t.Fatal(err)
	}
	if st, _ := b.login("alice", "Alice-Pass-123", ""); st != 200 {
		t.Fatalf("takeover: %d", st)
	}
	if _, err := probe.Write(proxy.BuildConnectionConfirm(true, false, proxy.ProtocolRDP)); err != nil {
		t.Fatal(err)
	}
	select {
	case st := <-response:
		if st != 401 {
			t.Fatalf("stale connect status: %d", st)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("connect request did not complete")
	}
}

func TestConcurrentReauthCannotReclaimTakeover(t *testing.T) {
	a := newEnv(t)
	b := peerEnv(t, a)
	st, out := a.login("alice", "Alice-Pass-123", "")
	if st != 200 {
		t.Fatalf("login: %d", st)
	}
	at := out["access_token"].(string)
	var refreshed map[string]any
	result := make(chan int, 1)
	go func() {
		result <- a.do("POST", "/api/v1/session/reauth", at, map[string]string{"username": "alice", "password": "Alice-Pass-123"}, &refreshed)
	}()
	st, out = b.login("alice", "Alice-Pass-123", "")
	if st != 200 {
		t.Fatalf("takeover: %d", st)
	}
	switch got := <-result; {
	case got == 200:
		b.assertSession("GET", "/api/v1/session", refreshed["access_token"].(string), nil, 401, "session_replaced")
	case got == 401 && refreshed["error"] == "session_replaced":
	default:
		t.Fatalf("racing reauth status: %d %v", got, refreshed["error"])
	}
	a.assertSession("GET", "/api/v1/session", out["access_token"].(string), nil, 200, "")
}

// 12-03 之前的客户端只认 unauthorized：不带 api.SessionErrorsHeader 时，被顶替、被撤销和过期都返回 unauthorized，
// 让旧客户端回到登录界面；新版客户端带上请求头后仍能拿到具体原因。
func TestLegacyClientGetsUnauthorized(t *testing.T) {
	a := newEnv(t)
	st, out := a.login("alice", "Alice-Pass-123", "")
	if st != 200 {
		t.Fatalf("first login: %d", st)
	}
	old := out["access_token"].(string)
	if st, _ = a.login("alice", "Alice-Pass-123", ""); st != 200 {
		t.Fatalf("second login: %d", st)
	}
	connect := "/api/v1/servers/" + a.srv.ID + "/connect"
	a.assertSession("GET", "/api/v1/servers", old, nil, 401, "session_replaced")
	a.legacyClient = true
	a.assertSession("GET", "/api/v1/servers", old, nil, 401, "unauthorized")
	a.assertSession("POST", connect, old, nil, 401, "unauthorized")
	a.assertSession("GET", "/api/v1/me", "", nil, 401, "unauthorized")
}
