// Package alert 统计异常事件（登录失败、令牌被拒等），超过阈值时通过 webhook 发送告警。
//
// webhook 发送的是 {"msgtype":"text","text":{"content":"..."}}，
// 钉钉群机器人和企业微信群机器人都能直接接收这种格式。
package alert

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// 事件类型。
const (
	LoginFailure = "login_failure"
	TokenReject  = "token_reject"
)

// Monitor 统计事件并在超过阈值时告警。
type Monitor struct {
	webhook    string
	window     time.Duration
	thresholds map[string]int
	log        *slog.Logger
	client     *http.Client
	now        func() time.Time

	mu       sync.Mutex
	events   map[string][]time.Time
	lastSent map[string]time.Time
	// Sent 记录发送过的告警文本（测试用）。
	sent []string
}

// New 创建 Monitor。webhook 为空时只写日志。
func New(webhook string, window time.Duration, loginThreshold, tokenThreshold int, log *slog.Logger) *Monitor {
	if window <= 0 {
		window = 5 * time.Minute
	}
	return &Monitor{
		webhook: webhook,
		window:  window,
		thresholds: map[string]int{
			LoginFailure: loginThreshold,
			TokenReject:  tokenThreshold,
		},
		log:      log,
		client:   &http.Client{Timeout: 10 * time.Second},
		now:      time.Now,
		events:   map[string][]time.Time{},
		lastSent: map[string]time.Time{},
	}
}

var titles = map[string]string{
	LoginFailure: "登录失败次数异常",
	TokenReject:  "代理拒绝连接次数异常",
}

// Record 记录一次事件。
func (m *Monitor) Record(kind, detail string) {
	if m == nil {
		return
	}
	th := m.thresholds[kind]
	if th <= 0 {
		return
	}
	now := m.now()
	m.mu.Lock()
	list := m.events[kind]
	cut := now.Add(-m.window)
	i := 0
	for i < len(list) && list[i].Before(cut) {
		i++
	}
	list = append(list[i:], now)
	m.events[kind] = list
	fire := len(list) >= th && now.Sub(m.lastSent[kind]) >= m.window
	if fire {
		m.lastSent[kind] = now
	}
	count := len(list)
	m.mu.Unlock()
	if fire {
		m.Send(fmt.Sprintf("【云栈告警】%s：最近 %s 内 %d 次。最近一次：%s",
			titles[kind], m.window, count, detail))
	}
}

// SendThrottled 发送告警，但同一个 key 在统计窗口内只发一次（例如同一台服务器的指纹不一致，使用者反复重试时不刷屏）。
// 返回是否真的发送了。
func (m *Monitor) SendThrottled(key, text string) bool {
	if m == nil {
		return false
	}
	now := m.now()
	m.mu.Lock()
	k := "once:" + key
	if t, ok := m.lastSent[k]; ok && now.Sub(t) < m.window {
		m.mu.Unlock()
		m.log.Warn("告警（窗口内已发送过，不重复发送）", "text", text)
		return false
	}
	m.lastSent[k] = now
	m.mu.Unlock()
	m.Send(text)
	return true
}

// Send 立即发送一条告警（异步）。
func (m *Monitor) Send(text string) {
	if m == nil {
		return
	}
	m.log.Warn("告警", "text", text)
	m.mu.Lock()
	m.sent = append(m.sent, text)
	m.mu.Unlock()
	if m.webhook == "" {
		return
	}
	go func() {
		body, _ := json.Marshal(map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": text},
		})
		resp, err := m.client.Post(m.webhook, "application/json", bytes.NewReader(body))
		if err != nil {
			m.log.Error("发送告警失败", "err", err)
			return
		}
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			m.log.Error("发送告警失败", "status", resp.Status)
		}
	}()
}

// SentMessages 返回已发送的告警（测试用）。
func (m *Monitor) SentMessages() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.sent...)
}
