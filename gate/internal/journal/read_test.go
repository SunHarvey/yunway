package journal

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReverseReadAcrossBlocks(t *testing.T) {
	j, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const day = "2026-12-04"
	path := filepath.Join(j.Dir(), day+".jsonl")
	long := strings.Repeat("X", 145000)
	for _, tc := range []struct {
		data string
		want []string
	}{
		{"", nil}, {"\n", []string{""}}, {"a\n\n", []string{"", "a"}},
		{"first\r\n" + long + "\nlast", []string{"last", long, "first"}},
		{"\n" + strings.Repeat("y", (64<<10)-1) + "\n", []string{strings.Repeat("y", (64<<10)-1), ""}},
	} {
		if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		var got []string
		err := j.ReadDay(day, func(b []byte) bool { got = append(got, string(b)); return true })
		if err != nil || !slices.Equal(got, tc.want) {
			t.Fatalf("bad reverse read of %d bytes: count %d, err %v", len(tc.data), len(got), err)
		}
	}
	// A limited query never reads the oversized older record.
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 2<<20)+"\nnewest\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var got []string
	err = j.ReadRecent(1, 1, func(b []byte) bool { got = append(got, string(b)); return true })
	if err != nil || !slices.Equal(got, []string{"newest"}) {
		t.Fatalf("limited query: %v %v", got, err)
	}
	if err := j.ReadDay(day, func([]byte) bool { return true }); err == nil {
		t.Fatal("expected oversized record error")
	}
}
