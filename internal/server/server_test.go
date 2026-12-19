package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/evref/inda-grading-dashboard/internal/config"
	"github.com/evref/inda-grading-dashboard/internal/grading"
	"github.com/evref/inda-grading-dashboard/internal/snapshot"
)

var t0 = time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

func iss(title, state string) grading.Issue {
	return grading.Issue{Title: title, State: state, CreatedAt: t0, URL: "https://x/" + title + "/" + state}
}

func newTestServer(t *testing.T, syncFn func(context.Context, *snapshot.Snapshot, snapshot.SyncScope, snapshot.Progress) (*snapshot.Snapshot, error)) (*Server, http.Handler) {
	t.Helper()
	s := &Server{
		cachePath: filepath.Join(t.TempDir(), "sub", "cache.json"),
		now:       func() time.Time { return t0 },
		ctx:       context.Background(),
		sync:      syncFn,
	}
	return s, s.Handler(4748)
}

func request(h http.Handler, method, path, host, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Host = host
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func waitIdle(t *testing.T, s *Server) {
	t.Helper()
	for i := 0; i < 500; i++ {
		s.mu.Lock()
		r := s.running
		s.mu.Unlock()
		if !r {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("sync never finished")
}

func TestBuildCellView(t *testing.T) {
	late := t0.Add(8 * 24 * time.Hour)
	repo := "https://gh/o/a-task-1"
	answered := iss("Komp", "open")
	answered.LastComment = &grading.Comment{Author: "alice", CreatedAt: t0.Add(time.Hour)}
	cases := []struct {
		name    string
		cell    snapshot.Cell
		status  grading.Status
		overdue bool
		url     string
	}{
		{"komp overdue links to issue", snapshot.Cell{RepoExists: true, RepoURL: repo, Issues: []grading.Issue{iss("Komp", "open")}}, grading.StatusKomp, true, "https://x/Komp/open"},
		{"answered komp is not overdue", snapshot.Cell{Student: "alice", RepoExists: true, RepoURL: repo, Issues: []grading.Issue{answered}}, grading.StatusKomp, false, "https://x/Komp/open"},
		{"pass is never overdue", snapshot.Cell{RepoExists: true, RepoURL: repo, Issues: []grading.Issue{iss("Pass", "open")}}, grading.StatusPass, false, "https://x/Pass/open"},
		{"fix is never overdue, links to issues page", snapshot.Cell{RepoExists: true, RepoURL: repo, Issues: []grading.Issue{iss("Komp", "closed")}}, grading.StatusFix, false, repo + "/issues"},
		{"none links to issues page", snapshot.Cell{RepoExists: true, RepoURL: repo}, grading.StatusNone, false, repo + "/issues"},
		{"missing repo has no link", snapshot.Cell{}, grading.StatusNone, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := BuildCellView(tc.cell, late)
			if v.Status != tc.status || v.Overdue != tc.overdue || v.URL != tc.url {
				t.Errorf("got %s overdue=%v url=%q", v.Status, v.Overdue, v.URL)
			}
			if wantAnswered := tc.name == "answered komp is not overdue"; v.Answered != wantAnswered {
				t.Errorf("answered=%v, want %v", v.Answered, wantAnswered)
			}
			if v.Issues == nil {
				t.Error("issues must encode as a list, not null")
			}
		})
	}
}

// The settings apply to the page already open, without a sync or restart.
func TestStateUsesSettings(t *testing.T) {
	s, _ := newTestServer(t, nil)
	s.snapshot = &snapshot.Snapshot{Version: snapshot.CacheVersion, SyncedAt: t0, Org: "O"}
	var set config.Settings
	var setErr error
	s.settings = func() (config.Settings, error) { return set, setErr }

	if st := s.state(); st.WorkbenchURL != "" || st.SettingsError != "" {
		t.Errorf("no workbench: %+v", st)
	}
	set = config.Settings{WorkbenchURL: "http://w/"}
	if st := s.state(); st.WorkbenchURL != "http://w/" {
		t.Errorf("workbench: %+v", st)
	}
	set, setErr = config.Settings{}, errors.New("bad settings")
	if st := s.state(); st.SettingsError != "bad settings" || !st.HasData {
		t.Errorf("broken settings must be reported and keep the grid: %+v", st)
	}
}

// Only the repo's own student can answer a komp.
func TestStateAnsweredByOwnStudentOnly(t *testing.T) {
	s, _ := newTestServer(t, nil)
	komp := iss("Komp", "open")
	komp.LastComment = &grading.Comment{Author: "alice", CreatedAt: t0}
	s.snapshot = &snapshot.Snapshot{Version: snapshot.CacheVersion, SyncedAt: t0, Org: "O", Students: []string{"alice", "bob"}, Tasks: []int{1},
		Cells: []snapshot.Cell{
			{Student: "alice", Task: 1, RepoExists: true, Issues: []grading.Issue{komp}},
			{Student: "bob", Task: 1, RepoExists: true, Issues: []grading.Issue{komp}},
		}}
	if st := s.state(); !st.Cells[0].Answered || st.Cells[1].Answered || st.Counts.Answered != 1 {
		t.Errorf("want only alice's komp answered: %+v", st)
	}
}

func TestSyncEndpointScope(t *testing.T) {
	old := &snapshot.Snapshot{Version: snapshot.CacheVersion, Org: "O"}
	var got snapshot.SyncScope
	s, h := newTestServer(t, func(_ context.Context, prev *snapshot.Snapshot, scope snapshot.SyncScope, _ snapshot.Progress) (*snapshot.Snapshot, error) {
		got = scope
		if prev != old {
			t.Error("the sync should be given the cached snapshot")
		}
		return old, nil
	})
	s.snapshot = old

	for query, want := range map[string]snapshot.SyncScope{"": snapshot.ScopeGraded, "?scope=ungraded": snapshot.ScopeUngraded, "?scope=all": snapshot.ScopeAll} {
		if w := request(h, "POST", "/api/sync"+query, "127.0.0.1:4748", ""); w.Code != http.StatusAccepted {
			t.Fatalf("%q: got %d", query, w.Code)
		}
		waitIdle(t, s)
		if got != want {
			t.Errorf("%q: scope %s, want %s", query, got, want)
		}
	}
	if w := request(h, "POST", "/api/sync?scope=nonsense", "127.0.0.1:4748", ""); w.Code != http.StatusBadRequest {
		t.Errorf("unknown scope: got %d", w.Code)
	}
}

func TestFailedSyncKeepsOldData(t *testing.T) {
	old := &snapshot.Snapshot{Version: snapshot.CacheVersion, SyncedAt: t0.Add(-time.Hour), Org: "O"}
	s, h := newTestServer(t, func(context.Context, *snapshot.Snapshot, snapshot.SyncScope, snapshot.Progress) (*snapshot.Snapshot, error) {
		return nil, errors.New("boom")
	})
	s.snapshot = old
	if err := snapshot.SaveCache(s.cachePath, old); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(s.cachePath)

	if w := request(h, "POST", "/api/sync", "127.0.0.1:4748", "http://127.0.0.1:4748"); w.Code != http.StatusAccepted {
		t.Fatalf("got %d", w.Code)
	}
	waitIdle(t, s)

	st := s.state()
	if !st.HasData || !st.SyncedAt.Equal(old.SyncedAt) || st.Sync.Error != "boom" {
		t.Errorf("state after failure: %+v", st)
	}
	after, _ := os.ReadFile(s.cachePath)
	if string(before) != string(after) {
		t.Error("cache changed after a failed sync")
	}
}

// liveSync drives a sync by hand so a test can inspect the state between steps.
func liveSync(t *testing.T, s *Server, h http.Handler, final func() (*snapshot.Snapshot, error), during func(p snapshot.Progress)) {
	t.Helper()
	s.sync = func(_ context.Context, _ *snapshot.Snapshot, _ snapshot.SyncScope, p snapshot.Progress) (*snapshot.Snapshot, error) {
		during(p)
		return final()
	}
	if w := request(h, "POST", "/api/sync", "127.0.0.1:4748", ""); w.Code != http.StatusAccepted {
		t.Fatalf("got %d", w.Code)
	}
	waitIdle(t, s)
}

func TestLiveGridDuringSync(t *testing.T) {
	old := &snapshot.Snapshot{Version: snapshot.CacheVersion, SyncedAt: t0.Add(-time.Hour), Org: "O", Students: []string{"alice", "bob"}, Tasks: []int{1}, Cells: []snapshot.Cell{
		{Student: "alice", Task: 1, RepoExists: true, Issues: []grading.Issue{iss("Komp", "open")}},
		{Student: "bob", Task: 1, RepoExists: true, Issues: []grading.Issue{}},
	}}
	grid := func() *snapshot.Snapshot {
		g := *old
		g.Cells = slices.Clone(old.Cells)
		return &g
	}
	status := func(st State, i int) grading.Status { return st.Cells[i].Status }

	t.Run("cells update one at a time and a failure goes back", func(t *testing.T) {
		s, h := newTestServer(t, nil)
		s.snapshot = old
		if err := snapshot.SaveCache(s.cachePath, old); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(s.cachePath)

		liveSync(t, s, h, func() (*snapshot.Snapshot, error) { return nil, errors.New("boom") }, func(p snapshot.Progress) {
			p.SyncStarted(grid(), []int{0, 1})
			st := s.state()
			if !st.Cells[0].Fetching || !st.Cells[1].Fetching || status(st, 0) != grading.StatusKomp || st.Sync.Total != 2 || st.Sync.Done != 0 {
				t.Errorf("at start: %+v", st)
			}
			p.CellFetched(0, []grading.Issue{iss("Pass", "open")})
			st = s.state()
			if st.Cells[0].Fetching || !st.Cells[1].Fetching || status(st, 0) != grading.StatusPass || st.Sync.Done != 1 {
				t.Errorf("after one cell: %+v", st)
			}
			if !st.SyncedAt.Equal(old.SyncedAt) {
				t.Errorf("last synced moved during a sync: %v", st.SyncedAt)
			}
		})

		st := s.state()
		if status(st, 0) != grading.StatusKomp || st.Cells[0].Fetching || st.Cells[1].Fetching || st.Sync.Error != "boom" {
			t.Errorf("after failure: %+v", st)
		}
		after, _ := os.ReadFile(s.cachePath)
		if string(before) != string(after) {
			t.Error("cache changed after a failed sync")
		}
	})

	t.Run("cache is only written on success", func(t *testing.T) {
		s, h := newTestServer(t, nil)
		s.snapshot = old
		done := grid()
		done.SyncedAt = t0
		done.Cells[0].Issues = []grading.Issue{iss("Pass", "open")}
		liveSync(t, s, h, func() (*snapshot.Snapshot, error) { return done, nil }, func(p snapshot.Progress) {
			p.SyncStarted(grid(), []int{0})
			p.CellFetched(0, done.Cells[0].Issues)
			if _, err := os.Stat(s.cachePath); err == nil {
				t.Error("cache written before the sync finished")
			}
		})
		st := s.state()
		if status(st, 0) != grading.StatusPass || !st.SyncedAt.Equal(t0) || snapshot.LoadCache(s.cachePath) == nil {
			t.Errorf("after success: %+v", st)
		}
	})

	t.Run("a first sync shows a grid but isn't synced until it completes", func(t *testing.T) {
		s, h := newTestServer(t, nil)
		liveSync(t, s, h, func() (*snapshot.Snapshot, error) { return nil, errors.New("boom") }, func(p snapshot.Progress) {
			p.SyncStarted(grid(), []int{0, 1})
			if st := s.state(); !st.HasData || st.SyncedAt != nil {
				t.Errorf("during: %+v", st)
			}
		})
		if st := s.state(); st.HasData || len(st.Cells) != 0 {
			t.Errorf("after failure: %+v", st)
		}
	})
}

func TestConcurrentSyncRejected(t *testing.T) {
	release := make(chan struct{})
	s, h := newTestServer(t, func(context.Context, *snapshot.Snapshot, snapshot.SyncScope, snapshot.Progress) (*snapshot.Snapshot, error) {
		<-release
		return &snapshot.Snapshot{Version: snapshot.CacheVersion}, nil
	})
	if w := request(h, "POST", "/api/sync", "127.0.0.1:4748", ""); w.Code != http.StatusAccepted {
		t.Fatalf("first: %d", w.Code)
	}
	if w := request(h, "POST", "/api/sync", "127.0.0.1:4748", ""); w.Code != http.StatusConflict {
		t.Errorf("second: got %d, want 409", w.Code)
	}
	close(release)
	waitIdle(t, s)
}

func TestForeignRequestsRefused(t *testing.T) {
	_, h := newTestServer(t, func(context.Context, *snapshot.Snapshot, snapshot.SyncScope, snapshot.Progress) (*snapshot.Snapshot, error) {
		return &snapshot.Snapshot{}, nil
	})
	if w := request(h, "GET", "/api/state", "evil.example:4748", ""); w.Code != http.StatusForbidden {
		t.Errorf("foreign host: got %d", w.Code)
	}
	if w := request(h, "POST", "/api/sync", "127.0.0.1:4748", "https://evil.example"); w.Code != http.StatusForbidden {
		t.Errorf("foreign origin: got %d", w.Code)
	}
	if w := request(h, "GET", "/", "127.0.0.1:4748", ""); w.Code != http.StatusOK {
		t.Errorf("own page: got %d", w.Code)
	}
}

func TestStateETag(t *testing.T) {
	s, h := newTestServer(t, nil)
	s.snapshot = &snapshot.Snapshot{Version: snapshot.CacheVersion, SyncedAt: t0, Org: "O", Students: []string{"alice"}, Tasks: []int{1},
		Cells: []snapshot.Cell{{Student: "alice", Task: 1, RepoExists: true, Issues: []grading.Issue{iss("Komp", "open")}}}}
	poll := func(etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/state", nil)
		r.Host = "127.0.0.1:4748"
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	first := poll("")
	etag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || etag == "" || first.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("first poll: %d, headers %v", first.Code, first.Header())
	}
	if w := poll(etag); w.Code != http.StatusNotModified || w.Body.Len() != 0 {
		t.Errorf("unchanged: %d with %d bytes", w.Code, w.Body.Len())
	}
	// A komp becoming overdue changes the state without a sync.
	s.now = func() time.Time { return t0.Add(grading.OverdueAfter) }
	if w := poll(etag); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"overdue":true`) {
		t.Errorf("newly overdue: %d %s", w.Code, w.Body)
	}
}

// BenchmarkStatePoll is one poll of an unchanged grid by a page that has it.
func BenchmarkStatePoll(b *testing.B) {
	snap := &snapshot.Snapshot{Version: snapshot.CacheVersion, SyncedAt: t0, Org: "O"}
	for i := range 24 {
		snap.Students = append(snap.Students, fmt.Sprintf("student%d", i))
	}
	for t := 1; t <= 13; t++ {
		snap.Tasks = append(snap.Tasks, t)
		for _, s := range snap.Students {
			snap.Cells = append(snap.Cells, snapshot.Cell{Student: s, Task: t, RepoExists: true, RepoURL: "https://gh/O/r", Issues: []grading.Issue{iss("Pass", "open")}})
		}
	}
	s := &Server{now: func() time.Time { return t0 }, ctx: context.Background(), snapshot: snap}
	h := s.Handler(4748)
	etag, sent := "", 0
	b.ReportAllocs()
	for b.Loop() {
		r := httptest.NewRequest("GET", "/api/state", nil)
		r.Host = "127.0.0.1:4748"
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		etag = w.Header().Get("ETag")
		sent = w.Body.Len()
	}
	b.ReportMetric(float64(sent), "bytes-sent/op")
}
