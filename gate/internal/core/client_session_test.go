package core_test

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"yunway/gate/internal/config"
	"yunway/gate/internal/core"
	"yunway/gate/internal/ids"
	"yunway/gate/internal/proxy"
	"yunway/gate/internal/store"
	"yunway/gate/internal/testutil"
	"yunway/gate/internal/token"
)

func TestTakeoverDisconnectsOnlySupersededPeerConnections(t *testing.T) {
	a, u, srv, _ := setup(t)
	const pw = "Synthetic-Pass-1"
	if _, err := a.SetUserPassword(u.ID, pw); err != nil {
		t.Fatal(err)
	}
	adminUser, _, err := a.CreateUser("operator", "Operator", pw, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Update(func(st *store.State) error {
		st.UserByID(u.ID).IsAdmin = true
		st.Grants = append(st.Grants, &store.Grant{ID: ids.New(), UserID: adminUser.ID, ServerID: srv.ID})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	old, addr := startProxy(t, a)
	b := reopen(t, a)
	_, addrB := startProxy(t, b)
	login := func(c *core.Core, username string) (string, token.AccessClaims) {
		t.Helper()
		_, bearer, claims, err := c.ClientLogin(username, pw, "", "127.0.0.1", nil)
		if err != nil {
			t.Fatal(err)
		}
		return bearer, claims
	}
	issue := func(c *core.Core, claims token.AccessClaims) string {
		t.Helper()
		ticket, err := c.IssueClientConnToken(claims, srv.ID, "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		return ticket
	}
	echo := func(c io.ReadWriter) {
		t.Helper()
		if _, err := c.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
	}
	_, claimsA := login(a, u.Username)
	_, unrelated := login(b, adminUser.Username)
	admin, err := a.Login(u.Username, pw, "", "127.0.0.1", true, "admin")
	if err != nil {
		t.Fatal(err)
	}
	oldBearer, claimsAdmin, err := a.Signer.IssueAccess(token.KindAdmin, admin.ID, admin.TokenGen, time.Hour, a.Now())
	if err != nil {
		t.Fatal(err)
	}
	oldRDP, _, err := testutil.DialRDP(addr, proxyFP(t, a), issue(a, claimsA), true)
	if err != nil {
		t.Fatal(err)
	}
	defer oldRDP.Close()
	oldRDP.SetDeadline(time.Now().Add(5 * time.Second))
	echo(oldRDP)
	otherRDP, _, err := testutil.DialRDP(addr, proxyFP(t, a), issue(b, unrelated), true)
	if err != nil {
		t.Fatal(err)
	}
	defer otherRDP.Close()
	otherRDP.SetDeadline(time.Now().Add(5 * time.Second))
	echo(otherRDP)
	// Simulate a proxy that consumed its ticket just before takeover and only registers after it.
	target, err := a.Authorize(issue(a, claimsA), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { done <- old.Shutdown(ctx) }()
	bearerB, claimsB := login(b, u.Username)
	expectClosed(t, oldRDP, "superseded peer")
	echo(otherRDP)
	if err := a.OnSessionStart(proxy.SessionInfo{UserID: target.UserID, ServerID: target.ServerID, ClientSession: target.ClientSession, UserGen: target.UserGen}); !errors.Is(err, store.ErrSessionReplaced) {
		t.Fatalf("late registration: %v", err)
	}
	if _, err := a.IssueClientConnToken(claimsA, srv.ID, "127.0.0.1"); !errors.Is(err, store.ErrSessionReplaced) {
		t.Fatalf("late issuance: %v", err)
	}
	newRDP, _, err := testutil.DialRDP(addrB, proxyFP(t, b), issue(a, claimsB), true)
	if err != nil {
		t.Fatal(err)
	}
	defer newRDP.Close()
	newRDP.SetDeadline(time.Now().Add(5 * time.Second))
	echo(newRDP)
	if err := b.Proxy.Supersede(u.ID, claimsB.Session); err != nil {
		t.Fatal(err)
	}
	echo(newRDP)
	_, fresh, same, err := a.ClientLogin(u.Username, pw, "", "127.0.0.1", &claimsB)
	if err != nil || same.Session != claimsB.Session || fresh == bearerB {
		t.Fatal("reauth failed to retain the current session")
	}
	echo(newRDP)
	if _, err := b.Signer.ParseAccess(oldBearer, token.KindAdmin, b.Now()); err != nil || b.Store.Snapshot().UserByID(u.ID).TokenGen != claimsAdmin.Gen {
		t.Fatal("client takeover affected admin session")
	}
	otherRDP.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestTakeoverDuringNegotiation(t *testing.T) {
	for _, notify := range []bool{true, false} {
		name := "reconcile"
		if notify {
			name = "peer notification"
		}
		t.Run(name, func(t *testing.T) {
			a, u, srv, _ := setup(t, func(cfg *config.Config) { cfg.Proxy.AllowPlainRDP = true })
			const pw = "Synthetic-Pass-1"
			if _, err := a.SetUserPassword(u.ID, pw); err != nil {
				t.Fatal(err)
			}
			backend, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer backend.Close()
			if err := a.Store.Update(func(st *store.State) error {
				st.ServerByID(srv.ID).Address = backend.Addr().String()
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			_, addr := startProxy(t, a)
			b := reopen(t, a)
			if notify {
				startProxy(t, b)
			}
			login := func(c *core.Core) token.AccessClaims {
				t.Helper()
				_, _, claims, err := c.ClientLogin(u.Username, pw, "", "127.0.0.1", nil)
				if err != nil {
					t.Fatal(err)
				}
				return claims
			}
			ticket, err := a.IssueClientConnToken(login(a), srv.ID, "127.0.0.1")
			if err != nil {
				t.Fatal(err)
			}
			client, err := net.DialTimeout("tcp", addr, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			client.SetWriteDeadline(time.Now().Add(time.Second))
			if _, err := client.Write(proxy.BuildConnectionRequest(ticket, true)); err != nil {
				t.Fatal(err)
			}
			backend.(*net.TCPListener).SetDeadline(time.Now().Add(2 * time.Second))
			upstream, err := backend.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer upstream.Close()
			upstream.SetReadDeadline(time.Now().Add(time.Second))
			if _, err := proxy.ReadTPKT(upstream); err != nil {
				t.Fatal(err)
			}
			// Keep the backend stalled before the NLA response; the session is pending, not online.
			login(b)
			expectClosed(t, client, "client socket during NLA handshake")
			expectClosed(t, upstream, "Windows socket during NLA handshake")
		})
	}
}
