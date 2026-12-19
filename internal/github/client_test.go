package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/evref/inda-grading-dashboard/internal/grading"
)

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
	want := &grading.Comment{Author: "alice", CreatedAt: time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)}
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

// pagedOrg serves an org's repo list in pages of one repo each, with GitHub's
// Link header, after a delay.
func pagedOrg(tb testing.TB, pages int, delay time.Duration) *httptest.Server {
	tb.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(delay)
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		page = max(page, 1)
		if page < pages {
			link := srv.URL + r.URL.Path + "?per_page=100&page="
			w.Header().Set("Link", fmt.Sprintf(`<%s%d>; rel="next", <%s%d>; rel="last"`, link, page+1, link, pages))
		}
		json.NewEncoder(w).Encode([]Repo{{Name: fmt.Sprintf("s%d-task-1", page), URL: "u"}})
	}))
	tb.Cleanup(srv.Close)
	return srv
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
	if p := peak.Load(); p < 2 || p > MaxConcurrent {
		t.Errorf("%d requests at once, want 2 to %d", p, MaxConcurrent)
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

func BenchmarkListRepos(b *testing.B) {
	srv := pagedOrg(b, 20, 30*time.Millisecond)
	c, err := NewClient(srv.URL, "tok")
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		repos, err := c.ListRepos(context.Background(), "O")
		if err != nil || len(repos) != 20 {
			b.Fatalf("%d repos, %v", len(repos), err)
		}
	}
}
