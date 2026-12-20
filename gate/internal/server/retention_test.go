package server

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"yunway/gate/internal/config"
	"yunway/gate/internal/journal"
	"yunway/gate/internal/testutil"
)

func TestStartupLogRetention(t *testing.T) {
	// 服务器本地时间跨年，UTC 仍是前一天。
	today := time.Date(2027, 1, 4, 0, 15, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	tests := []struct {
		name   string
		extra  string
		oldest int // 仍保留的最早审计日志距今天数
	}{
		{"existing config with only log_retention_days", "", 29},
		{"keep today only", `, "audit_retention_days": 1`, 0},
		{"keep seven days", `, "audit_retention_days": 7`, 6},
		{"nonpositive value uses default", `, "audit_retention_days": 0`, 29},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			data := `{"proxy":{"public_host":"gate.example"},"log_retention_days":180` + tc.extra + `}`
			if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			loaded, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			c := testutil.NewCore(t, func(cfg *config.Config) {
				cfg.AuditRetentionDays = loaded.AuditRetentionDays
				cfg.LogRetentionDays = loaded.LogRetentionDays
				cfg.Backup.KeepDays = 0
			})
			c.Now = func() time.Time { return today }
			var wantAudit, wantSessions []string
			for _, age := range []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 29, 30, 31, 180, 181} {
				day := today.AddDate(0, 0, -age).Format(time.DateOnly)
				for _, j := range []*journal.Journal{c.Audit, c.Sessions} {
					if err := os.WriteFile(filepath.Join(j.Dir(), day+".jsonl"), []byte("{}\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if age <= tc.oldest {
					wantAudit = append(wantAudit, day)
				}
				if age <= 180 {
					wantSessions = append(wantSessions, day)
				}
			}

			// 同步执行启动清理，无需等待下一次定时任务。
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			backgroundJobs(ctx, c)
			for _, check := range []struct {
				j    *journal.Journal
				want []string
			}{{c.Audit, wantAudit}, {c.Sessions, wantSessions}} {
				got, err := check.j.Days()
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(got, check.want) {
					t.Errorf("%s: remaining dates %v, want %v", check.j.Dir(), got, check.want)
				}
			}
		})
	}
}

func TestDailyBackupCalendarWindow(t *testing.T) {
	c := testutil.NewCore(t, func(cfg *config.Config) { cfg.Backup.KeepDays = 3 })
	today := time.Date(2027, 1, 2, 0, 15, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	c.Now = func() time.Time { return today }
	dir := filepath.Join(c.Cfg.DataDir, "backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const expired = "state-2026-11-30.json"
	const oldestKept = "state-2026-12-31.json"
	const unrelated = "state-2026-02-30.json"
	for _, name := range []string{expired, oldestKept, unrelated} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	path, err := DailyBackup(c)
	if err != nil || filepath.Base(path) != "state-2027-01-02.json" {
		t.Fatalf("local backup date: %s, %v", path, err)
	}
	if _, err := os.Stat(filepath.Join(dir, expired)); !os.IsNotExist(err) {
		t.Fatalf("expired backup still present: %v", err)
	}
	for _, name := range []string{oldestKept, unrelated} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDailyBackupRepairsInvalidSnapshot(t *testing.T) {
	c := testutil.NewCore(t, func(cfg *config.Config) { cfg.Backup.KeepDays = 2 })
	path, err := DailyBackup(c)
	if err != nil || path == "" {
		t.Fatalf("initial backup: %q %v", path, err)
	}
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.CreateUser("added", "", "Local-Test-Password-321", false); err != nil {
		t.Fatal(err)
	}
	if name, err := DailyBackup(c); name != "" || err != nil {
		t.Fatalf("duplicate: %q %v", name, err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != string(old) {
		t.Fatal("valid snapshot was replaced")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if name, err := DailyBackup(c); name != path || err != nil {
		t.Fatalf("repair: %q %v", name, err)
	}
	want, err := os.ReadFile(c.Store.Path())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.Store.Path(), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.CopyTo(path); err == nil {
		t.Fatal("invalid source copied")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != string(want) {
		t.Fatal("last good snapshot lost")
	}
}
