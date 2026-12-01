package alert

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestThresholdAndWebhook(t *testing.T) {
	got := make(chan map[string]any, 4)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		got <- m
	}))
	defer ts.Close()
	m := New(ts.URL, time.Minute, 3, 0, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Unix(1_800_000_000, 0)
	m.now = func() time.Time { return now }
	for i := 0; i < 5; i++ {
		m.Record(LoginFailure, "test")
	}
	if n := len(m.SentMessages()); n != 1 {
		t.Fatalf("同一窗口内应只告警一次, got %d", n)
	}
	select {
	case msg := <-got:
		if msg["msgtype"] != "text" {
			t.Fatalf("webhook 格式不对: %v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("没有收到 webhook")
	}
	m.Record(TokenReject, "x") // 阈值为 0 表示不告警
	if n := len(m.SentMessages()); n != 1 {
		t.Fatalf("阈值为 0 的事件不应告警, got %d", n)
	}
	now = now.Add(2 * time.Minute)
	for i := 0; i < 3; i++ {
		m.Record(LoginFailure, "test")
	}
	if n := len(m.SentMessages()); n != 2 {
		t.Fatalf("新窗口应再次告警, got %d", n)
	}
}
