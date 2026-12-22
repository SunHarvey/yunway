package api

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestFailureLogMergesRepeats(t *testing.T) {
	var got []string
	l := newFailureLog(time.Hour, 2, func(ip, detail string) { got = append(got, ip+"|"+detail) })
	for range 300 {
		l.add("192.0.2.1")
	}
	l.add("192.0.2.2")
	for i := range 50 { // 超出跟踪上限的来源合并成一条
		l.add(fmt.Sprintf("198.51.100.%d", i))
	}
	want := []string{"192.0.2.1|密钥无效", "192.0.2.2|密钥无效", "|密钥无效（来源 IP 过多，合并记录）"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}

	got = nil
	l.flush("192.0.2.1")
	l.flush("192.0.2.2") // 没有重复，不用汇总
	l.flush(otherIPs)
	want = []string{"192.0.2.1|密钥无效，60 分钟内另有 299 次", "|密钥无效，60 分钟内另有 49 次"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}

	got = nil
	l.add("192.0.2.1") // 新窗口重新开始
	if !slices.Equal(got, []string{"192.0.2.1|密钥无效"}) {
		t.Fatalf("got %q", got)
	}
}

func TestFailureLogFlushesAfterWindow(t *testing.T) {
	got := make(chan string, 4)
	l := newFailureLog(50*time.Millisecond, 10, func(ip, detail string) { got <- detail })
	l.add("192.0.2.1")
	l.add("192.0.2.1")
	for range 2 {
		select {
		case <-got:
		case <-time.After(3 * time.Second):
			t.Fatal("窗口结束后应写汇总记录")
		}
	}
}
