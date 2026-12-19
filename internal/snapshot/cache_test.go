package snapshot

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/evref/inda-grading-dashboard/internal/grading"
)

func TestCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d", "cache.json")
	if LoadCache(path) != nil {
		t.Error("missing cache must load as nil")
	}
	in := &Snapshot{Version: CacheVersion, Org: "O", SyncedAt: t0, Students: []string{"a"}, Tasks: []int{1}, Cells: []Cell{{Student: "a", Task: 1, Issues: []grading.Issue{}}}}
	if err := SaveCache(path, in); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	if out := LoadCache(path); out == nil || out.Org != "O" || len(out.Cells) != 1 {
		t.Errorf("round trip: %+v", out)
	}
	os.WriteFile(path, []byte("{not json"), 0o600)
	if LoadCache(path) != nil {
		t.Error("corrupt cache must load as nil")
	}
	os.WriteFile(path, []byte(`{"version":999}`), 0o600)
	if LoadCache(path) != nil {
		t.Error("unknown version must load as nil")
	}
}
