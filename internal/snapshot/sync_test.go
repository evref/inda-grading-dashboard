package snapshot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/evref/inda-grading-dashboard/internal/github"
	"github.com/evref/inda-grading-dashboard/internal/grading"
)

var t0 = time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

func iss(title, state string) grading.Issue {
	return grading.Issue{Title: title, State: state, CreatedAt: t0, URL: "https://x/" + title + "/" + state}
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
			out := []github.Repo{}
			for _, n := range names {
				out = append(out, github.Repo{Name: n, URL: "https://gh/O/" + n})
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

func TestRunSync(t *testing.T) {
	srv := fakeGitHub(t, "")
	c, _ := github.NewClient(srv.URL, "tok")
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
	fetched  map[int][]grading.Issue
}

func (p *progressRecorder) SyncStarted(grid *Snapshot, fetching []int) {
	p.grid, p.fetching, p.fetched = grid, fetching, map[int][]grading.Issue{}
}

func (p *progressRecorder) CellFetched(index int, issues []grading.Issue) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fetched[index] = issues
}

func TestRunSyncReportsCellsAsTheyArrive(t *testing.T) {
	srv := fakeGitHub(t, "")
	c, _ := github.NewClient(srv.URL, "tok")
	cached := []grading.Issue{iss("Komp", "open")}
	prev := &Snapshot{Org: "O", Cells: []Cell{
		{Student: "alice", Task: 1, RepoExists: true, Issues: cached},
		{Student: "alice", Task: 2, RepoExists: true, Issues: []grading.Issue{iss("Pass", "open")}},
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
	if status, _ := grading.CellStatus(started.Issues); status != grading.StatusKomp {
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
	c, _ := github.NewClient(srv.URL, "tok")

	pass := []grading.Issue{iss("Pass", "open")}
	prev := &Snapshot{Org: "O", Cells: []Cell{
		{Student: "alice", Task: 1, RepoExists: true, RepoURL: "old-url", Issues: pass},
		{Student: "alice", Task: 2, RepoExists: true, Issues: []grading.Issue{iss("Komp", "open")}},
		{Student: "bob", Task: 1, RepoExists: true, Issues: []grading.Issue{iss("Pass", "open"), iss("Pass", "open")}},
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
		status, _ := grading.CellStatus(cell.Issues)
		if cell.Student == "alice" && cell.Task == 1 {
			if status != grading.StatusPass || cell.RepoURL != "new-url" {
				t.Errorf("kept pass: status %s, url %s", status, cell.RepoURL)
			}
		} else if status != grading.StatusNone {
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
		{Student: "alice", Task: 1, RepoExists: true, Issues: []grading.Issue{iss("Pass", "open")}},
		{Student: "bob", Task: 1, RepoExists: true, Issues: []grading.Issue{}},
		{Student: "alice", Task: 2, RepoExists: true, Issues: []grading.Issue{iss("Komp", "closed")}}, // closed still counts as graded
		{Student: "bob", Task: 2, RepoExists: true, Issues: []grading.Issue{iss("Pass", "open")}},
		{Student: "alice", Task: 3, RepoExists: true, Issues: []grading.Issue{}},
		{Student: "bob", Task: 3, RepoExists: true, Issues: []grading.Issue{}},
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
			c, _ := github.NewClient(srv.URL, "tok")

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
				status, _ := grading.CellStatus(cell.Issues)
				if slices.Contains(tt.want, repo) {
					if status != grading.StatusFail {
						t.Errorf("%s: fetched, but status is %s", repo, status)
					}
					continue
				}
				var was []grading.Issue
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

func TestSyncFailureMidwayReturnsNothing(t *testing.T) {
	srv := fakeGitHub(t, "bob-task-1")
	c, _ := github.NewClient(srv.URL, "tok")
	if s, err := RunSync(context.Background(), c, "O", []string{"alice", "bob"}, nil, ScopeGraded, t0, nil); err == nil || s != nil {
		t.Errorf("got snapshot=%v err=%v, want no snapshot and an error", s, err)
	}
}
