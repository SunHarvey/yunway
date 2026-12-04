package core_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"yunway/gate/internal/core"
	"yunway/gate/internal/store"
	"yunway/gate/internal/testutil"
)

func TestConcurrentFirstPin(t *testing.T) {
	c, _, srv, win := setup(t)
	start := make(chan struct{})
	results := make(chan string, 16)
	for i := 0; i < cap(results); i++ {
		go func() {
			<-start
			res, err := c.CheckServerIdentity(context.Background(), srv.ID, core.AuditEntry{})
			if err != nil {
				results <- err.Error()
				return
			}
			results <- res.Status
		}()
	}
	close(start)
	counts := map[string]int{}
	for i := 0; i < cap(results); i++ {
		counts[<-results]++
	}
	if counts["pinned"] != 1 || counts["match"] != 15 || c.Store.Snapshot().ServerByID(srv.ID).PubKeyFingerprint != win.Fingerprint() {
		t.Fatalf("concurrent pin results: %v", counts)
	}
}

func TestAddressChangedDuringProbe(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		t.Run(fmt.Sprintf("pinned=%v", pinned), func(t *testing.T) {
			c, _, srv, win := setup(t)
			ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			if err := c.Store.Update(func(st *store.State) error {
				s := st.ServerByID(srv.ID)
				s.Address = ln.Addr().String()
				if pinned {
					s.PubKeyFingerprint = win.Fingerprint()
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				_, err := c.CheckServerIdentity(ctx, srv.ID, core.AuditEntry{})
				result <- err
			}()
			ln.SetDeadline(time.Now().Add(2 * time.Second))
			probe, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer probe.Close()
			// A second Gate rewrites the address before the first Gate receives a certificate.
			peer, err := store.Open(c.Cfg.DataDir)
			if err != nil {
				t.Fatal(err)
			}
			if err := peer.Update(func(st *store.State) error {
				st.ServerByID(srv.ID).Address = "127.0.0.1:1234"
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			target, err := net.Dial("tcp", win.Addr)
			if err != nil {
				t.Fatal(err)
			}
			defer target.Close()
			go io.Copy(target, probe)
			go io.Copy(probe, target)
			if err := <-result; !errors.Is(err, core.ErrServerIdentityChanged) {
				t.Fatalf("old probe was accepted for a new address: %v", err)
			}
			if !pinned && peer.Snapshot().ServerByID(srv.ID).PubKeyFingerprint != "" {
				t.Fatal("old address pinned on new target")
			}
		})
	}
}

func BenchmarkConcurrentPinnedIdentity(b *testing.B) {
	c := testutil.NewCore(b)
	win := testutil.NewFakeWindows(b)
	if err := c.Store.Update(func(st *store.State) error {
		for i := 0; i < 100; i++ {
			name := fmt.Sprintf("win-%d", i)
			st.Servers = append(st.Servers, &store.Server{ID: name, Name: name, Address: win.Addr, PubKeyFingerprint: win.Fingerprint()})
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			r, err := c.CheckServerIdentity(context.Background(), "win-1", core.AuditEntry{})
			if err != nil || r.Status != "match" {
				b.Errorf("pin check: %v, %v", r, err)
				return
			}
		}
	})
}
