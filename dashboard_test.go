package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

func iss(title, state string) Issue {
	return Issue{Title: title, State: state, CreatedAt: t0, URL: "https://x/" + title + "/" + state}
}

func TestCellStatus(t *testing.T) {
	for _, tc := range []struct {
		name   string
		issues []Issue
		want   Status
	}{
		{"one open pass", []Issue{iss("Pass", "open")}, StatusPass},
		{"one open komp", []Issue{iss("Komp", "open")}, StatusKomp},
		{"one open fail", []Issue{iss("Fail", "open")}, StatusFail},
		{"uppercase", []Issue{iss("PASS", "open")}, StatusPass},
		{"open with closed history", []Issue{iss("Pass", "open"), iss("Komp", "closed")}, StatusPass},
		{"no issues", nil, StatusNone},
		{"closed only", []Issue{iss("Komp", "closed")}, StatusFix},
		{"two open", []Issue{iss("Pass", "open"), iss("Komp", "open")}, StatusFix},
		{"two open plus closed", []Issue{iss("Pass", "open"), iss("Pass", "open"), iss("Fail", "closed")}, StatusFix},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, _ := CellStatus(tc.issues); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestIsGradingTitle(t *testing.T) {
	for title, want := range map[string]bool{
		"Pass": true, "PASS": true, "komp ": true, "  Fail": true, "KoMp": true,
		"Komp - see notes": false, "Exercise 3.1": false, "🎯 Getting Started": false,
		"Passing": false, "": false, "Pass Fail": false,
	} {
		if got := IsGradingTitle(title); got != want {
			t.Errorf("%q: got %v, want %v", title, got, want)
		}
	}
}

func TestOverdueBoundary(t *testing.T) {
	week := 7 * 24 * time.Hour
	if IsOverdue(t0, t0.Add(week-time.Second)) {
		t.Error("one second before 7 days must not be overdue")
	}
	if !IsOverdue(t0, t0.Add(week)) {
		t.Error("exactly 7 days must be overdue")
	}
}

func TestKompFlags(t *testing.T) {
	day := 24 * time.Hour
	komp := func(c *Comment) Issue { k := iss("Komp", "open"); k.LastComment = c; return k }
	for _, tc := range []struct {
		name              string
		k                 Issue
		now               time.Time
		answered, overdue bool
	}{
		{"no comments, under a week", komp(nil), t0.Add(6 * day), false, false},
		{"no comments, a week", komp(nil), t0.Add(7 * day), false, true},
		{"student answered beats overdue", komp(&Comment{"alice", t0.Add(day)}), t0.Add(30 * day), true, false},
		{"teacher comment restarts the clock", komp(&Comment{"carol", t0.Add(3 * day)}), t0.Add(9 * day), false, false},
		{"a week after the teacher comment", komp(&Comment{"dave", t0.Add(3 * day)}), t0.Add(10 * day), false, true},
		{"teacher logins ignore case", komp(&Comment{"Carol", t0.Add(3 * day)}), t0.Add(4 * day), false, false},
		{"another TA counts as the student", komp(&Comment{"someta", t0.Add(day)}), t0.Add(2 * day), true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, o := KompFlags(tc.k, []string{"carol", "dave"}, tc.now)
			if a != tc.answered || o != tc.overdue {
				t.Errorf("got answered=%v overdue=%v", a, o)
			}
		})
	}
}

func TestBuildCellView(t *testing.T) {
	late := t0.Add(8 * 24 * time.Hour)
	repo := "https://gh/o/a-task-1"
	answered := iss("Komp", "open")
	answered.LastComment = &Comment{"alice", t0.Add(time.Hour)}
	cases := []struct {
		name    string
		cell    Cell
		status  Status
		overdue bool
		url     string
	}{
		{"komp overdue links to issue", Cell{RepoExists: true, RepoURL: repo, Issues: []Issue{iss("Komp", "open")}}, StatusKomp, true, "https://x/Komp/open"},
		{"answered komp is not overdue", Cell{RepoExists: true, RepoURL: repo, Issues: []Issue{answered}}, StatusKomp, false, "https://x/Komp/open"},
		{"pass is never overdue", Cell{RepoExists: true, RepoURL: repo, Issues: []Issue{iss("Pass", "open")}}, StatusPass, false, "https://x/Pass/open"},
		{"fix is never overdue, links to issues page", Cell{RepoExists: true, RepoURL: repo, Issues: []Issue{iss("Komp", "closed")}}, StatusFix, false, repo + "/issues"},
		{"none links to issues page", Cell{RepoExists: true, RepoURL: repo}, StatusNone, false, repo + "/issues"},
		{"missing repo has no link", Cell{}, StatusNone, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := BuildCellView(tc.cell, nil, late)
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

func TestGetOnlyTransportRefusesWrites(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	c, err := NewClient(srv.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		req, _ := http.NewRequest(m, srv.URL+"/x", strings.NewReader("{}"))
		if _, err := c.http.Do(req); !errors.Is(err, errNotGET) {
			t.Errorf("%s: got %v, want refusal", m, err)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("%d write requests reached the server", hits.Load())
	}
}

// fakeGitHub serves an org and fails the test on any non-GET or missing token.
func fakeGitHub(t *testing.T, fail string) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	repos := []string{"alice-task-1", "alice-task-2", "bob-task-1", "other-task-3", "unrelated", "alice-task-x"}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("non-GET request: %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "token tok" {
			t.Errorf("missing token on %s", r.URL)
		}
		if fail != "" && strings.Contains(r.URL.Path, fail) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if r.URL.Path == "/orgs/O/repos" {
			// Two pages, to exercise pagination.
			names := repos[:2]
			if r.URL.Query().Get("page") == "2" {
				names = repos[2:]
			} else {
				w.Header().Set("Link", fmt.Sprintf(`<%s/orgs/O/repos?per_page=100&page=2>; rel="next"`, srv.URL))
			}
			out := []Repo{}
			for _, n := range names {
				out = append(out, Repo{n, "https://gh/O/" + n})
			}
			json.NewEncoder(w).Encode(out)
			return
		}
		if r.URL.Path == "/repos/O/alice-task-1/issues" {
			fmt.Fprint(w, `[
			 {"number":3,"title":"Pass","state":"open","created_at":"2026-10-05T11:00:00Z","html_url":"u3","user":{"login":"carol"}},
			 {"number":2,"title":"Komp","state":"closed","created_at":"2026-09-24T11:00:00Z","html_url":"u2","user":{"login":"dave"}},
			 {"number":1,"title":"Exercise 1.1","state":"open","created_at":"2026-09-01T11:00:00Z","html_url":"u1","user":{"login":"alice"}},
			 {"number":4,"title":"Pass","state":"open","created_at":"2026-10-06T11:00:00Z","html_url":"u4","user":{"login":"alice"},"pull_request":{"url":"x"}}
			]`)
			return
		}
		fmt.Fprint(w, `[]`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestListGradingIssuesFetchesLastKompComment(t *testing.T) {
	var paths []string
	var mu sync.Mutex
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("non-GET request: %s %s", r.Method, r.URL)
		}
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/repos/O/r/issues":
			fmt.Fprint(w, `[
			 {"number":5,"title":"Komp","state":"open","comments":3,"created_at":"2026-10-01T11:00:00Z","html_url":"u5","user":{"login":"carol"}},
			 {"number":4,"title":"Komp","state":"open","comments":0,"created_at":"2026-10-01T11:00:00Z","html_url":"u4","user":{"login":"carol"}},
			 {"number":3,"title":"Komp","state":"closed","comments":2,"created_at":"2026-09-01T11:00:00Z","html_url":"u3","user":{"login":"carol"}},
			 {"number":2,"title":"Pass","state":"open","comments":2,"created_at":"2026-09-01T11:00:00Z","html_url":"u2","user":{"login":"carol"}}
			]`)
		case "/repos/O/r/issues/5/comments":
			if r.URL.Query().Get("page") == "2" {
				fmt.Fprint(w, `[{"created_at":"2026-10-04T09:00:00Z","user":{"login":"alice"}}]`)
				return
			}
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/O/r/issues/5/comments?per_page=100&page=2>; rel="next"`, srv.URL))
			fmt.Fprint(w, `[{"created_at":"2026-10-02T09:00:00Z","user":{"login":"alice"}},{"created_at":"2026-10-03T09:00:00Z","user":{"login":"carol"}}]`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			fmt.Fprint(w, `[]`)
		}
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "tok")
	issues, err := c.ListGradingIssues(context.Background(), "O", "r")
	if err != nil {
		t.Fatal(err)
	}
	want := &Comment{"alice", time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)}
	if lc := issues[0].LastComment; lc == nil || *lc != *want {
		t.Errorf("issue 5 last comment = %+v, want %+v", lc, want)
	}
	for _, i := range issues[1:] {
		if i.LastComment != nil {
			t.Errorf("issue %d got a last comment, only open komps with comments should", i.Number)
		}
	}
	if len(paths) != 3 {
		t.Errorf("requests %v: want the issue list and two pages of #5's comments", paths)
	}
}

func TestRunSync(t *testing.T) {
	srv := fakeGitHub(t, "")
	c, _ := NewClient(srv.URL, "tok")
	s, err := RunSync(context.Background(), c, "O", []string{"alice", "bob"}, nil, ScopeGraded, t0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(s.Tasks) != "[1 2]" {
		t.Errorf("tasks = %v (other students' and malformed repos must not add rows)", s.Tasks)
	}
	if len(s.Cells) != 4 {
		t.Fatalf("got %d cells, want 4", len(s.Cells))
	}
	var bob2, alice1 *Cell
	for i := range s.Cells {
		c := &s.Cells[i]
		switch {
		case c.Student == "bob" && c.Task == 2:
			bob2 = c
		case c.Student == "alice" && c.Task == 1:
			alice1 = c
		}
	}
	if bob2.RepoExists {
		t.Error("bob-task-2 doesn't exist")
	}
	if len(alice1.Issues) != 2 {
		t.Fatalf("alice-task-1: got %d issues, want 2 (PR and exercise dropped): %+v", len(alice1.Issues), alice1.Issues)
	}
	if alice1.Issues[0].Number != 3 || alice1.Issues[0].Author != "carol" {
		t.Errorf("newest issue first, with its author: %+v", alice1.Issues[0])
	}
}

// progressRecorder records what RunSync reports.
type progressRecorder struct {
	mu       sync.Mutex
	grid     *Snapshot
	fetching []int
	fetched  map[int][]Issue
}

func (p *progressRecorder) SyncStarted(grid *Snapshot, fetching []int) {
	p.grid, p.fetching, p.fetched = grid, fetching, map[int][]Issue{}
}

func (p *progressRecorder) CellFetched(index int, issues []Issue) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fetched[index] = issues
}

func TestRunSyncReportsCellsAsTheyArrive(t *testing.T) {
	srv := fakeGitHub(t, "")
	c, _ := NewClient(srv.URL, "tok")
	cached := []Issue{iss("Komp", "open")}
	prev := &Snapshot{Org: "O", Cells: []Cell{
		{Student: "alice", Task: 1, RepoExists: true, Issues: cached},
		{Student: "alice", Task: 2, RepoExists: true, Issues: []Issue{iss("Pass", "open")}},
	}}
	rec := &progressRecorder{}
	s, err := RunSync(context.Background(), c, "O", []string{"alice", "bob"}, prev, ScopeGraded, t0, rec)
	if err != nil {
		t.Fatal(err)
	}

	// The grid starts from the cache, and the workers don't write to it.
	var started Cell
	for _, cell := range rec.grid.Cells {
		if cell.Student == "alice" && cell.Task == 1 {
			started = cell
		}
	}
	if status, _ := CellStatus(started.Issues); status != StatusKomp {
		t.Errorf("alice-task-1 started as %s, want its cached komp", status)
	}
	if len(rec.fetching) != 2 || len(rec.fetched) != 2 {
		t.Fatalf("fetching %v, fetched %v, want alice-task-1 and bob-task-1", rec.fetching, rec.fetched)
	}
	for _, i := range rec.fetching {
		if fmt.Sprint(rec.fetched[i]) != fmt.Sprint(s.Cells[i].Issues) {
			t.Errorf("cell %d: reported %v, final %v", i, rec.fetched[i], s.Cells[i].Issues)
		}
	}
}

func TestRunSyncSkipsCachedPasses(t *testing.T) {
	var fetched sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/orgs/O/repos" {
			fmt.Fprintf(w, `[{"name":"alice-task-1","html_url":"new-url"},{"name":"alice-task-2","html_url":"u"},{"name":"bob-task-1","html_url":"u"},{"name":"bob-task-2","html_url":"u"}]`)
			return
		}
		fetched.Store(r.URL.Path, true)
		fmt.Fprint(w, `[]`)
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "tok")

	pass := []Issue{iss("Pass", "open")}
	prev := &Snapshot{Org: "O", Cells: []Cell{
		{Student: "alice", Task: 1, RepoExists: true, RepoURL: "old-url", Issues: pass},
		{Student: "alice", Task: 2, RepoExists: true, Issues: []Issue{iss("Komp", "open")}},
		{Student: "bob", Task: 1, RepoExists: true, Issues: []Issue{iss("Pass", "open"), iss("Pass", "open")}},
		{Student: "carol", Task: 1, RepoExists: true, Issues: pass}, // no longer on the roster
		{Student: "bob", Task: 3, RepoExists: true, Issues: pass},   // repo has since gone
	}}

	rec := &progressRecorder{}
	s, err := RunSync(context.Background(), c, "O", []string{"alice", "bob"}, prev, ScopeGraded, t0, rec)
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := fetched.Load("/repos/O/alice-task-1/issues"); ok {
		t.Error("a cell cached as Pass was fetched")
	}
	for _, repo := range []string{"alice-task-2", "bob-task-1", "bob-task-2"} {
		if _, ok := fetched.Load("/repos/O/" + repo + "/issues"); !ok {
			t.Errorf("%s wasn't fetched", repo)
		}
	}
	if len(rec.fetching) != 3 {
		t.Errorf("%d cells reported as fetching, want the 3 repos fetched", len(rec.fetching))
	}
	if len(s.Cells) != 4 {
		t.Fatalf("got %d cells, want 4 (roster and repo list still decide the grid)", len(s.Cells))
	}
	for _, cell := range s.Cells {
		status, _ := CellStatus(cell.Issues)
		if cell.Student == "alice" && cell.Task == 1 {
			if status != StatusPass || cell.RepoURL != "new-url" {
				t.Errorf("kept pass: status %s, url %s", status, cell.RepoURL)
			}
		} else if status != StatusNone {
			t.Errorf("%s task %d: status %s, want the fresh empty result", cell.Student, cell.Task, status)
		}
	}

	// A cache from another org says nothing about this one.
	fetched.Clear()
	prev.Org = "Other"
	if _, err := RunSync(context.Background(), c, "O", []string{"alice", "bob"}, prev, ScopeGraded, t0, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := fetched.Load("/repos/O/alice-task-1/issues"); !ok {
		t.Error("a pass cached from another org was trusted")
	}
}

func TestRunSyncScopes(t *testing.T) {
	repos := []string{"alice-task-1", "bob-task-1", "alice-task-2", "bob-task-2", "alice-task-3", "bob-task-3", "alice-task-4"}
	prev := &Snapshot{Org: "O", Cells: []Cell{
		{Student: "alice", Task: 1, RepoExists: true, Issues: []Issue{iss("Pass", "open")}},
		{Student: "bob", Task: 1, RepoExists: true, Issues: []Issue{}},
		{Student: "alice", Task: 2, RepoExists: true, Issues: []Issue{iss("Komp", "closed")}}, // closed still counts as graded
		{Student: "bob", Task: 2, RepoExists: true, Issues: []Issue{iss("Pass", "open")}},
		{Student: "alice", Task: 3, RepoExists: true, Issues: []Issue{}},
		{Student: "bob", Task: 3, RepoExists: true, Issues: []Issue{}},
		// Task 4 is new: nothing cached.
	}}
	tests := []struct {
		name  string
		prev  *Snapshot
		scope SyncScope
		want  []string
	}{
		{"graded skips passes and ungraded tasks", prev, ScopeGraded, []string{"alice-task-2", "bob-task-1"}},
		{"ungraded takes empty and new tasks", prev, ScopeUngraded, []string{"alice-task-3", "alice-task-4", "bob-task-3"}},
		{"all takes everything", prev, ScopeAll, []string{"alice-task-1", "alice-task-2", "alice-task-3", "alice-task-4", "bob-task-1", "bob-task-2", "bob-task-3"}},
		{"no cache fetches everything", nil, ScopeGraded, []string{"alice-task-1", "alice-task-2", "alice-task-3", "alice-task-4", "bob-task-1", "bob-task-2", "bob-task-3"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			var fetched []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/orgs/O/repos" {
					var list []string
					for _, name := range repos {
						list = append(list, fmt.Sprintf(`{"name":%q,"html_url":"u"}`, name))
					}
					fmt.Fprint(w, "["+strings.Join(list, ",")+"]")
					return
				}
				mu.Lock()
				fetched = append(fetched, strings.Split(r.URL.Path, "/")[3])
				mu.Unlock()
				fmt.Fprint(w, `[{"number":9,"title":"Fail","state":"open","created_at":"2026-10-05T11:00:00Z","html_url":"fresh","user":{"login":"ta"}}]`)
			}))
			defer srv.Close()
			c, _ := NewClient(srv.URL, "tok")

			s, err := RunSync(context.Background(), c, "O", []string{"alice", "bob"}, tt.prev, tt.scope, t0, nil)
			if err != nil {
				t.Fatal(err)
			}
			sort.Strings(fetched)
			if fmt.Sprint(fetched) != fmt.Sprint(tt.want) {
				t.Errorf("fetched %v, want %v", fetched, tt.want)
			}
			for _, cell := range s.Cells {
				if !cell.RepoExists {
					continue
				}
				repo := fmt.Sprintf("%s-task-%d", cell.Student, cell.Task)
				status, _ := CellStatus(cell.Issues)
				if slices.Contains(tt.want, repo) {
					if status != StatusFail {
						t.Errorf("%s: fetched, but status is %s", repo, status)
					}
					continue
				}
				var was []Issue
				for _, p := range tt.prev.Cells {
					if p.Student == cell.Student && p.Task == cell.Task {
						was = p.Issues
					}
				}
				if len(cell.Issues) != len(was) || cell.Issues == nil {
					t.Errorf("%s: skipped, but issues changed from %v to %v", repo, was, cell.Issues)
				}
			}
		})
	}
}

func TestSyncEndpointScope(t *testing.T) {
	old := &Snapshot{Version: cacheVersion, Org: "O"}
	var got SyncScope
	s, h := newTestServer(t, func(_ context.Context, prev *Snapshot, scope SyncScope, _ Progress) (*Snapshot, error) {
		got = scope
		if prev != old {
			t.Error("the sync should be given the cached snapshot")
		}
		return old, nil
	})
	s.snapshot = old

	for query, want := range map[string]SyncScope{"": ScopeGraded, "?scope=ungraded": ScopeUngraded, "?scope=all": ScopeAll} {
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

func TestPaginationStaysOnHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `<https://evil.example/next>; rel="next"`)
		fmt.Fprint(w, `[]`)
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "tok")
	if _, err := c.ListRepos(context.Background(), "O"); err == nil || !strings.Contains(err.Error(), "another host") {
		t.Errorf("got %v", err)
	}
}

func newTestServer(t *testing.T, syncFn func(context.Context, *Snapshot, SyncScope, Progress) (*Snapshot, error)) (*Server, http.Handler) {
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

func TestFailedSyncKeepsOldData(t *testing.T) {
	old := &Snapshot{Version: cacheVersion, SyncedAt: t0.Add(-time.Hour), Org: "O"}
	s, h := newTestServer(t, func(context.Context, *Snapshot, SyncScope, Progress) (*Snapshot, error) {
		return nil, errors.New("boom")
	})
	s.snapshot = old
	if err := SaveCache(s.cachePath, old); err != nil {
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

func TestSyncFailureMidwayReturnsNothing(t *testing.T) {
	srv := fakeGitHub(t, "bob-task-1")
	c, _ := NewClient(srv.URL, "tok")
	if s, err := RunSync(context.Background(), c, "O", []string{"alice", "bob"}, nil, ScopeGraded, t0, nil); err == nil || s != nil {
		t.Errorf("got snapshot=%v err=%v, want no snapshot and an error", s, err)
	}
}

// liveSync drives a sync by hand so a test can inspect the state between steps.
func liveSync(t *testing.T, s *Server, h http.Handler, final func() (*Snapshot, error), during func(p Progress)) {
	t.Helper()
	s.sync = func(_ context.Context, _ *Snapshot, _ SyncScope, p Progress) (*Snapshot, error) {
		during(p)
		return final()
	}
	if w := request(h, "POST", "/api/sync", "127.0.0.1:4748", ""); w.Code != http.StatusAccepted {
		t.Fatalf("got %d", w.Code)
	}
	waitIdle(t, s)
}

func TestLiveGridDuringSync(t *testing.T) {
	old := &Snapshot{Version: cacheVersion, SyncedAt: t0.Add(-time.Hour), Org: "O", Students: []string{"alice", "bob"}, Tasks: []int{1}, Cells: []Cell{
		{Student: "alice", Task: 1, RepoExists: true, Issues: []Issue{iss("Komp", "open")}},
		{Student: "bob", Task: 1, RepoExists: true, Issues: []Issue{}},
	}}
	grid := func() *Snapshot {
		g := *old
		g.Cells = slices.Clone(old.Cells)
		return &g
	}
	status := func(st State, i int) Status { return st.Cells[i].Status }

	t.Run("cells update one at a time and a failure goes back", func(t *testing.T) {
		s, h := newTestServer(t, nil)
		s.snapshot = old
		if err := SaveCache(s.cachePath, old); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(s.cachePath)

		liveSync(t, s, h, func() (*Snapshot, error) { return nil, errors.New("boom") }, func(p Progress) {
			p.SyncStarted(grid(), []int{0, 1})
			st := s.state()
			if !st.Cells[0].Fetching || !st.Cells[1].Fetching || status(st, 0) != StatusKomp || st.Sync.Total != 2 || st.Sync.Done != 0 {
				t.Errorf("at start: %+v", st)
			}
			p.CellFetched(0, []Issue{iss("Pass", "open")})
			st = s.state()
			if st.Cells[0].Fetching || !st.Cells[1].Fetching || status(st, 0) != StatusPass || st.Sync.Done != 1 {
				t.Errorf("after one cell: %+v", st)
			}
			if !st.SyncedAt.Equal(old.SyncedAt) {
				t.Errorf("last synced moved during a sync: %v", st.SyncedAt)
			}
		})

		st := s.state()
		if status(st, 0) != StatusKomp || st.Cells[0].Fetching || st.Cells[1].Fetching || st.Sync.Error != "boom" {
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
		done.Cells[0].Issues = []Issue{iss("Pass", "open")}
		liveSync(t, s, h, func() (*Snapshot, error) { return done, nil }, func(p Progress) {
			p.SyncStarted(grid(), []int{0})
			p.CellFetched(0, done.Cells[0].Issues)
			if _, err := os.Stat(s.cachePath); err == nil {
				t.Error("cache written before the sync finished")
			}
		})
		st := s.state()
		if status(st, 0) != StatusPass || !st.SyncedAt.Equal(t0) || LoadCache(s.cachePath) == nil {
			t.Errorf("after success: %+v", st)
		}
	})

	t.Run("a first sync shows a grid but isn't synced until it completes", func(t *testing.T) {
		s, h := newTestServer(t, nil)
		liveSync(t, s, h, func() (*Snapshot, error) { return nil, errors.New("boom") }, func(p Progress) {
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
	s, h := newTestServer(t, func(context.Context, *Snapshot, SyncScope, Progress) (*Snapshot, error) {
		<-release
		return &Snapshot{Version: cacheVersion}, nil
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
	_, h := newTestServer(t, func(context.Context, *Snapshot, SyncScope, Progress) (*Snapshot, error) { return &Snapshot{}, nil })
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

func TestCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d", "cache.json")
	if LoadCache(path) != nil {
		t.Error("missing cache must load as nil")
	}
	in := &Snapshot{Version: cacheVersion, Org: "O", SyncedAt: t0, Students: []string{"a"}, Tasks: []int{1}, Cells: []Cell{{Student: "a", Task: 1, Issues: []Issue{}}}}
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

func TestLoadConfigAndRoster(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "c.ini")
	os.WriteFile(cfgPath, []byte("[repobee]\nbase_url = https://h/api/v3\norg_name = O\ntoken = t\n\n[junit4]\ntoken = wrong\n"), 0o600)
	cfg, err := LoadConfig(cfgPath)
	if err != nil || cfg != (Config{"https://h/api/v3", "O", "t"}) {
		t.Errorf("got %+v, %v", cfg, err)
	}
	os.WriteFile(cfgPath, []byte("[repobee]\nbase_url = https://h\n"), 0o600)
	if _, err := LoadConfig(cfgPath); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Errorf("missing keys: %v", err)
	}

	rPath := filepath.Join(dir, "s.txt")
	os.WriteFile(rPath, []byte("bob\n\nalice\nbob\n"), 0o600)
	if r, err := LoadRoster(rPath); err != nil || fmt.Sprint(r) != "[alice bob]" {
		t.Errorf("got %v, %v", r, err)
	}
	os.WriteFile(rPath, []byte("alice bob\n"), 0o600)
	if _, err := LoadRoster(rPath); err == nil {
		t.Error("a group line must be an error")
	}
}

func TestListReposFetchesEveryPageInOrder(t *testing.T) {
	const pages = 20
	var inFlight, peak atomic.Int64
	org := pagedOrg(t, pages, 5*time.Millisecond)
	inner := org.Config.Handler
	org.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		if r.URL.Query().Get("per_page") != "100" {
			t.Errorf("per_page lost: %s", r.URL)
		}
		inner.ServeHTTP(w, r)
	})
	c, _ := NewClient(org.URL, "tok")
	repos, err := c.ListRepos(context.Background(), "O")
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != pages {
		t.Fatalf("got %d repos, want %d", len(repos), pages)
	}
	for i, r := range repos {
		if want := fmt.Sprintf("s%d-task-1", i+1); r.Name != want {
			t.Errorf("repo %d is %s, want %s", i, r.Name, want)
		}
	}
	if p := peak.Load(); p < 2 || p > maxConcurrent {
		t.Errorf("%d requests at once, want 2 to %d", p, maxConcurrent)
	}
}

// listReposFrom answers page n (1 when absent) with a Link header and a status.
func listReposFrom(t *testing.T, answer func(base string, page string) (link string, status int)) ([]Repo, error) {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		link, status := answer(srv.URL+"/orgs/O/repos?per_page=100&page=", page)
		w.Header().Set("Link", link)
		w.WriteHeader(status)
		fmt.Fprintf(w, `[{"name":"p%s"}]`, page)
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "tok")
	return c.ListRepos(context.Background(), "O")
}

func TestListReposPagingEdges(t *testing.T) {
	t.Run("one failed page fails the list", func(t *testing.T) {
		repos, err := listReposFrom(t, func(base, page string) (string, int) {
			if page == "3" {
				return "", http.StatusInternalServerError
			}
			return fmt.Sprintf(`<%s2>; rel="next", <%s5>; rel="last"`, base, base), http.StatusOK
		})
		if err == nil || repos != nil || !strings.Contains(err.Error(), "500") {
			t.Errorf("got %v, %v, want no repos and the 500", repos, err)
		}
	})
	t.Run("a page added meanwhile is included", func(t *testing.T) {
		repos, err := listReposFrom(t, func(base, page string) (string, int) {
			switch page {
			case "1":
				return fmt.Sprintf(`<%s2>; rel="next", <%s2>; rel="last"`, base, base), http.StatusOK
			case "2":
				return fmt.Sprintf(`<%s3>; rel="next", <%s3>; rel="last"`, base, base), http.StatusOK
			}
			return "", http.StatusOK
		})
		if err != nil || fmt.Sprint(repos) != "[{p1 } {p2 } {p3 }]" {
			t.Errorf("got %v, %v", repos, err)
		}
	})
	t.Run("a last link to another host is refused", func(t *testing.T) {
		_, err := listReposFrom(t, func(string, string) (string, int) {
			return `<https://evil.example/r?page=3>; rel="last"`, http.StatusOK
		})
		if err == nil || !strings.Contains(err.Error(), "another host") {
			t.Errorf("got %v", err)
		}
	})
}

func TestStateETag(t *testing.T) {
	s, h := newTestServer(t, nil)
	s.snapshot = &Snapshot{Version: cacheVersion, SyncedAt: t0, Org: "O", Students: []string{"alice"}, Tasks: []int{1},
		Cells: []Cell{{Student: "alice", Task: 1, RepoExists: true, Issues: []Issue{iss("Komp", "open")}}}}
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
	s.now = func() time.Time { return t0.Add(OverdueAfter) }
	if w := poll(etag); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"overdue":true`) {
		t.Errorf("newly overdue: %d %s", w.Code, w.Body)
	}
}
