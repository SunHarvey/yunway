package api

import (
	"fmt"
	"sync"
	"time"
)

// failureLog 合并记录不需要登录就能触发的失败，避免有人用大量请求写满审计日志。
//
// 同一来源 IP 在一个时间窗口内只立即记第一次，其余的在窗口结束时汇总成一条。
// 同时跟踪的 IP 达到 maxIPs 后，新的 IP 合并到一起记录，记录条数和占用的内存都有上限。
// 这里只限制记录，不拒绝请求：密钥正确的改密代理可能和出错的那台共用出口 IP。
type failureLog struct {
	window time.Duration
	maxIPs int
	record func(ip, detail string)

	mu      sync.Mutex
	repeats map[string]int // 窗口内第一次之后的次数
}

const otherIPs = "" // 超出 maxIPs 的来源

func newFailureLog(window time.Duration, maxIPs int, record func(ip, detail string)) *failureLog {
	return &failureLog{window: window, maxIPs: maxIPs, record: record, repeats: map[string]int{}}
}

func (l *failureLog) add(ip string) {
	l.mu.Lock()
	if _, ok := l.repeats[ip]; !ok && len(l.repeats) >= l.maxIPs {
		ip = otherIPs
	}
	if _, ok := l.repeats[ip]; ok {
		l.repeats[ip]++
		l.mu.Unlock()
		return
	}
	l.repeats[ip] = 0
	l.mu.Unlock()

	detail := "密钥无效"
	if ip == otherIPs {
		detail = "密钥无效（来源 IP 过多，合并记录）"
	}
	l.record(ip, detail)
	time.AfterFunc(l.window, func() { l.flush(ip) })
}

func (l *failureLog) flush(ip string) {
	l.mu.Lock()
	n := l.repeats[ip]
	delete(l.repeats, ip)
	l.mu.Unlock()
	if n > 0 {
		l.record(ip, fmt.Sprintf("密钥无效，%d 分钟内另有 %d 次", int(l.window.Minutes()), n))
	}
}
