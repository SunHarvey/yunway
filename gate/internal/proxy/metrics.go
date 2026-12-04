package proxy

import (
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// ConnectionMetrics holds one Gate process's counters for the current reporting window.
type ConnectionMetrics struct {
	clientToWindows atomic.Int64
	windowsToClient atomic.Int64

	mu         sync.Mutex
	issued     int64
	issueTotal time.Duration
	issueMax   time.Duration
	failures   map[string]int64 // fixed stage/reason names from the call sites
}

func (m *ConnectionMetrics) TokenIssued(elapsed time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.issued++
	m.issueTotal += elapsed
	m.issueMax = max(m.issueMax, elapsed)
}

func (m *ConnectionMetrics) Failure(stage string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failures == nil {
		m.failures = make(map[string]int64)
	}
	m.failures[stage]++
}

type countedWriter struct {
	dst   io.Writer
	bytes *atomic.Int64
}

func (w countedWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	w.bytes.Add(int64(n))
	return n, err
}

// LogPerformance reports the deltas since the previous sample. Call from one sampler.
func (s *Server) LogPerformance(window time.Duration) {
	if window <= 0 {
		return
	}
	m := s.opts.Metrics
	up, down := m.clientToWindows.Swap(0), m.windowsToClient.Swap(0)
	m.mu.Lock()
	issued, total, longest, failures := m.issued, m.issueTotal, m.issueMax, m.failures
	m.issued, m.issueTotal, m.issueMax, m.failures = 0, 0, 0, nil
	m.mu.Unlock()
	s.mu.Lock()
	online, pending := len(s.sessions), len(s.pending)
	s.mu.Unlock()
	var mean time.Duration
	if issued > 0 {
		mean = total / time.Duration(issued)
	}
	failureFields := make([]slog.Attr, 0, len(failures))
	for stage, count := range failures {
		failureFields = append(failureFields, slog.Int64(stage, count))
	}
	s.log.Info("gate_performance", "window_ms", window.Milliseconds(), "online_sessions", online, "pending_connections", pending,
		"client_to_windows_bps", int64(float64(up)*8/window.Seconds()), "windows_to_client_bps", int64(float64(down)*8/window.Seconds()),
		"tokens_issued", issued, "issue_avg_ms", float64(mean)/float64(time.Millisecond), "issue_max_ms", float64(longest)/float64(time.Millisecond),
		"failures", slog.GroupValue(failureFields...))
}
