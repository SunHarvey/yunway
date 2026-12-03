// Package journal 把审计日志和会话记录按天写入 JSON Lines 文件（每行一条），并支持倒序读取。
package journal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Journal 是一个按天切分的追加写日志。
type Journal struct {
	dir string
	mu  sync.Mutex
	f   *os.File
	day string
	now func() time.Time
}

// Open 打开（不存在时创建）日志目录。
func Open(dir string) (*Journal, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Journal{dir: dir, now: time.Now}, nil
}

// Dir 返回日志目录。
func (j *Journal) Dir() string { return j.dir }

// Append 追加一条记录（任意可 JSON 序列化的值）。
func (j *Journal) Append(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	j.mu.Lock()
	defer j.mu.Unlock()
	day := j.now().Format("2006-01-02")
	if j.f == nil || day != j.day {
		if j.f != nil {
			j.f.Close()
		}
		f, err := os.OpenFile(filepath.Join(j.dir, day+".jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			j.f = nil
			return err
		}
		j.f, j.day = f, day
	}
	_, err = j.f.Write(b)
	return err
}

// Close 关闭当前文件。
func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f != nil {
		err := j.f.Close()
		j.f = nil
		return err
	}
	return nil
}

// Days 返回所有有日志的日期（新的在前）。
func (j *Journal) Days() ([]string, error) {
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		return nil, err
	}
	var days []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".jsonl") {
			days = append(days, strings.TrimSuffix(name, ".jsonl"))
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(days)))
	return days, nil
}

// ReadDay 读取某一天的全部记录（按时间倒序），每条交给 fn 解析；fn 返回 false 时停止。
func (j *Journal) ReadDay(day string, fn func(raw []byte) bool) error {
	if _, err := time.Parse("2006-01-02", day); err != nil {
		return fmt.Errorf("日期格式应为 YYYY-MM-DD")
	}
	f, err := os.Open(filepath.Join(j.dir, day+".jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return err
	}
	const blockSize = 64 << 10
	const maxLine = 1 << 20 // Same per-record bound as the former scanner.
	size := info.Size()
	end := size // Exclusive end of the next record to deliver.
	block := make([]byte, min(size, blockSize))
	for right := size; right > 0; {
		left := max(int64(0), right-int64(len(block)))
		part := block[:right-left]
		if _, err := f.ReadAt(part, left); err != nil {
			return err
		}
		emit := func(start int64) (bool, error) {
			if end-start >= maxLine {
				return false, errors.New("日志记录超过 1 MiB")
			}
			var line []byte
			if end <= right {
				line = bytes.Clone(part[start-left : end-left])
			} else {
				// The line spans blocks. Fetch it once at its known length.
				line = make([]byte, end-start)
				if _, err := f.ReadAt(line, start); err != nil {
					return false, err
				}
			}
			return fn(bytes.TrimSuffix(line, []byte{'\r'})), nil
		}
		for before := len(part); before > 0; {
			idx := bytes.LastIndexByte(part[:before], '\n')
			if idx < 0 {
				break
			}
			pos := left + int64(idx)
			if pos+1 < size { // A terminal newline ends the last record.
				if more, err := emit(pos + 1); !more || err != nil {
					return err
				}
			}
			end = pos
			before = idx
		}
		if end-left >= maxLine {
			return errors.New("日志记录超过 1 MiB")
		}
		if left == 0 {
			_, err := emit(0)
			return err
		}
		right = left
	}
	return nil
}

// ReadRecent 从最近一天开始倒序读取，最多读 maxDays 天、limit 条。
func (j *Journal) ReadRecent(maxDays, limit int, fn func(raw []byte) bool) error {
	days, err := j.Days()
	if err != nil {
		return err
	}
	n := 0
	for i, d := range days {
		if i >= maxDays {
			break
		}
		stop := false
		if err := j.ReadDay(d, func(raw []byte) bool {
			if !fn(raw) {
				return true // 过滤掉，继续读
			}
			n++
			if n >= limit {
				stop = true
				return false
			}
			return true
		}); err != nil {
			return err
		}
		if stop {
			break
		}
	}
	return nil
}

// PruneBefore 删除文件名日期早于 firstDay 的日志，保留 firstDay 当天。
func (j *Journal) PruneBefore(firstDay time.Time) (int, error) {
	days, err := j.Days()
	if err != nil {
		return 0, err
	}
	cutoff := firstDay.Format(time.DateOnly)
	removed := 0
	var removeErr error
	for _, d := range days {
		if d < cutoff {
			if _, err := time.Parse(time.DateOnly, d); err != nil {
				continue
			}
			err := os.Remove(filepath.Join(j.dir, d+".jsonl"))
			if os.IsNotExist(err) { // 平滑升级期间另一个 Gate 进程可能已清理该文件。
				continue
			}
			if err != nil {
				removeErr = errors.Join(removeErr, err)
				continue
			}
			removed++
		}
	}
	return removed, removeErr
}
