package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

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

// BenchmarkStatePoll is one poll of an unchanged grid by a page that has it.
func BenchmarkStatePoll(b *testing.B) {
	snap := &Snapshot{Version: cacheVersion, SyncedAt: t0, Org: "O"}
	for i := range 24 {
		snap.Students = append(snap.Students, fmt.Sprintf("student%d", i))
	}
	for t := 1; t <= 13; t++ {
		snap.Tasks = append(snap.Tasks, t)
		for _, s := range snap.Students {
			snap.Cells = append(snap.Cells, Cell{Student: s, Task: t, RepoExists: true, RepoURL: "https://gh/O/r", Issues: []Issue{iss("Pass", "open")}})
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
