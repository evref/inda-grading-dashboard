// Package server serves the dashboard's page and its local API.
package server

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/evref/inda-grading-dashboard/internal/config"
	"github.com/evref/inda-grading-dashboard/internal/grading"
	"github.com/evref/inda-grading-dashboard/internal/snapshot"
)

//go:embed page.html
var pageHTML []byte

// SyncFunc fetches a new snapshot, reporting to p as results arrive.
type SyncFunc func(ctx context.Context, prev *snapshot.Snapshot, scope snapshot.SyncScope, p snapshot.Progress) (*snapshot.Snapshot, error)

// Server holds the current snapshot and the state of any running sync.
type Server struct {
	cachePath string
	sync      SyncFunc
	settings  func() (config.Settings, error) // read on every poll, so edits show without a restart
	now       func() time.Time
	ctx       context.Context // cancels a running sync on shutdown

	mu       sync.Mutex
	snapshot *snapshot.Snapshot // the last completed sync
	live     *snapshot.Snapshot // the grid of a running sync, once it has one
	fetching []bool             // per cell of live: still waiting on GitHub
	running  bool
	done     int
	total    int
	lastErr  string
}

// New returns a Server showing the snapshot cached at cachePath, if there is one.
// Cancelling ctx stops a running sync.
func New(ctx context.Context, cachePath string, settings func() (config.Settings, error), sync SyncFunc) *Server {
	return &Server{
		cachePath: cachePath,
		sync:      sync,
		settings:  settings,
		now:       time.Now,
		ctx:       ctx,
		snapshot:  snapshot.LoadCache(cachePath),
	}
}

// CellView is a cell as the page draws it, worked out at request time so a komp
// can become overdue without a sync (spec 3.4).
type CellView struct {
	Student    string          `json:"student"`
	Task       int             `json:"task"`
	Status     grading.Status  `json:"status"`
	Answered   bool            `json:"answered"`
	Overdue    bool            `json:"overdue"`
	Fetching   bool            `json:"fetching"`
	URL        string          `json:"url,omitempty"`
	RepoExists bool            `json:"repo_exists"`
	Issues     []grading.Issue `json:"issues"`
}

// State is the page's whole view of the world.
type State struct {
	HasData  bool       `json:"has_data"`
	SyncedAt *time.Time `json:"synced_at,omitempty"`
	Org      string     `json:"org,omitempty"`
	Students []string   `json:"students"`
	Tasks    []int      `json:"tasks"`
	Cells    []CellView `json:"cells"`
	// WorkbenchURL is empty when the link is hidden.
	WorkbenchURL  string `json:"workbench_url,omitempty"`
	SettingsError string `json:"settings_error,omitempty"`
	Counts        struct {
		Answered int `json:"answered"`
		Overdue  int `json:"overdue"`
		Fix      int `json:"fix"`
	} `json:"counts"`
	Sync struct {
		Running bool   `json:"running"`
		Done    int    `json:"done"`
		Total   int    `json:"total"`
		Error   string `json:"error,omitempty"`
	} `json:"sync"`
}

// BuildCellView applies the status, answered, overdue and click rules to one cell.
func BuildCellView(c snapshot.Cell, teachers []string, now time.Time) CellView {
	status, open := grading.CellStatus(c.Issues)
	v := CellView{Student: c.Student, Task: c.Task, Status: status, RepoExists: c.RepoExists, Issues: c.Issues}
	if v.Issues == nil {
		v.Issues = []grading.Issue{}
	}
	switch {
	case open != nil:
		v.URL = open.URL
		if status == grading.StatusKomp {
			v.Answered, v.Overdue = grading.KompFlags(*open, teachers, now)
		}
	case c.RepoExists:
		v.URL = c.RepoURL + "/issues"
	}
	return v
}

func (s *Server) state() State {
	var set config.Settings
	var setErr error
	if s.settings != nil {
		set, setErr = s.settings()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	st := State{Students: []string{}, Tasks: []int{}, Cells: []CellView{}, WorkbenchURL: set.WorkbenchURL}
	if setErr != nil {
		st.SettingsError = setErr.Error()
	}
	st.Sync.Running, st.Sync.Done, st.Sync.Total, st.Sync.Error = s.running, s.done, s.total, s.lastErr
	shown := s.snapshot
	if s.live != nil {
		shown = s.live
	}
	if shown == nil {
		return st
	}
	now := s.now()
	st.HasData = true
	if s.snapshot != nil { // a running sync doesn't count as synced until it completes
		syncedAt := s.snapshot.SyncedAt
		st.SyncedAt = &syncedAt
	}
	st.Org, st.Students, st.Tasks = shown.Org, shown.Students, shown.Tasks
	for i, c := range shown.Cells {
		v := BuildCellView(c, set.Teachers, now)
		v.Fetching = s.live != nil && s.fetching[i]
		if v.Answered {
			st.Counts.Answered++
		}
		if v.Overdue {
			st.Counts.Overdue++
		}
		if v.Status == grading.StatusFix {
			st.Counts.Fix++
		}
		st.Cells = append(st.Cells, v)
	}
	return st
}

// startSync begins a sync of scope unless one is running.
func (s *Server) startSync(scope snapshot.SyncScope) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return false
	}
	s.running, s.done, s.total, s.lastErr = true, 0, 0, ""
	go s.runSync(s.snapshot, scope)
	return true
}

func (s *Server) runSync(prev *snapshot.Snapshot, scope snapshot.SyncScope) {
	snap, err := s.sync(s.ctx, prev, scope, s)
	if err == nil {
		err = snapshot.SaveCache(s.cachePath, snap)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running, s.live, s.fetching = false, nil, nil
	if err != nil {
		s.lastErr = err.Error()
		return
	}
	s.snapshot = snap
}

// SyncStarted shows the running sync's grid in place of the last completed one.
func (s *Server) SyncStarted(grid *snapshot.Snapshot, fetching []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live, s.total = grid, len(fetching)
	s.fetching = make([]bool, len(grid.Cells))
	for _, i := range fetching {
		s.fetching[i] = true
	}
}

// CellFetched puts one repo's fresh issues on the running sync's grid.
func (s *Server) CellFetched(index int, issues []grading.Issue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live.Cells[index].Issues = issues
	s.fetching[index] = false
	s.done++
}

// Handler serves the page, its two endpoints and the identity check. Only local pages can reach it:
// a foreign Host (DNS rebinding) or Origin (another site's page) is refused, so
// no website you visit can read grades or start a sync.
func (s *Server) Handler(port int) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(pageHTML)
	})
	mux.HandleFunc("GET "+identityPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(identity{Name: identityName})
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		body, err := json.Marshal(s.state())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// The page sends back the ETag it has, so an unchanged state costs it
		// nothing to parse or draw. no-store still keeps grades off the disk.
		etag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	})
	mux.HandleFunc("POST /api/sync", func(w http.ResponseWriter, r *http.Request) {
		scope := snapshot.ScopeGraded
		switch r.URL.Query().Get("scope") {
		case "":
		case "ungraded":
			scope = snapshot.ScopeUngraded
		case "all":
			scope = snapshot.ScopeAll
		default:
			http.Error(w, "unknown sync scope", http.StatusBadRequest)
			return
		}
		if !s.startSync(scope) {
			http.Error(w, "a sync is already running", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})

	hosts := map[string]bool{
		fmt.Sprintf("127.0.0.1:%d", port): true,
		fmt.Sprintf("localhost:%d", port): true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if !hosts[r.Host] || (origin != "" && !hosts[strings.TrimPrefix(origin, "http://")]) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
