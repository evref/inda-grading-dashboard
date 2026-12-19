// Package snapshot builds the grid of every student and task from GitHub, and caches it.
package snapshot

import (
	"context"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/evref/inda-grading-dashboard/internal/github"
	"github.com/evref/inda-grading-dashboard/internal/grading"
)

var taskRepo = regexp.MustCompile(`^(.+)-task-([1-9][0-9]*)$`)

// Progress receives a sync's results as they arrive.
type Progress interface {
	// SyncStarted is called once, before any issues are fetched, with the grid as
	// it stands (the receiver owns it) and the indexes of the cells being fetched.
	SyncStarted(grid *Snapshot, fetching []int)
	// CellFetched is called for each repo fetched. It may be called concurrently.
	CellFetched(index int, issues []grading.Issue)
}

type noProgress struct{}

func (noProgress) SyncStarted(*Snapshot, []int)     {}
func (noProgress) CellFetched(int, []grading.Issue) {}

// SyncScope says which repos a sync fetches (spec 4).
type SyncScope string

const (
	ScopeGraded   SyncScope = "graded"   // tasks with a cached grading issue, except cells cached as Pass
	ScopeUngraded SyncScope = "ungraded" // tasks with no cached grading issue
	ScopeAll      SyncScope = "all"      // every repo
)

// RunSync fetches a complete Snapshot. Repos outside scope keep their issues from
// prev. With no usable prev, every repo is fetched whatever the scope. Any failure
// returns an error and no snapshot, so the caller keeps its old data (spec 4:
// all-or-nothing).
func RunSync(ctx context.Context, c *github.Client, org string, students []string, prev *Snapshot, scope SyncScope, now time.Time, progress Progress) (*Snapshot, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if progress == nil {
		progress = noProgress{}
	}

	repos, err := c.ListRepos(ctx, org)
	if err != nil {
		return nil, err
	}

	roster := map[string]string{}
	for _, s := range students {
		roster[strings.ToLower(s)] = s
	}
	type key struct {
		student string
		task    int
	}
	found := map[key]github.Repo{}
	taskSet := map[int]bool{}
	for _, r := range repos {
		m := taskRepo.FindStringSubmatch(r.Name)
		if m == nil {
			continue
		}
		student, ok := roster[strings.ToLower(m[1])]
		if !ok {
			continue
		}
		task, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		found[key{student, task}] = r
		taskSet[task] = true
	}

	cached := map[key][]grading.Issue{}
	graded := map[int]bool{}
	if prev == nil || prev.Org != org {
		scope = ScopeAll
	} else {
		for _, c := range prev.Cells {
			cached[key{c.Student, c.Task}] = c.Issues
			if len(c.Issues) > 0 {
				graded[c.Task] = true
			}
		}
	}
	shouldFetch := func(k key) bool {
		switch scope {
		case ScopeAll:
			return true
		case ScopeUngraded:
			return !graded[k.task]
		}
		status, _ := grading.CellStatus(cached[k])
		return graded[k.task] && status != grading.StatusPass
	}

	tasks := make([]int, 0, len(taskSet))
	for t := range taskSet {
		tasks = append(tasks, t)
	}
	sort.Ints(tasks)

	var toFetch []int
	cells := make([]Cell, 0, len(students)*len(tasks))
	for _, t := range tasks {
		for _, s := range students {
			cell := Cell{Student: s, Task: t, Issues: []grading.Issue{}}
			if r, ok := found[key{s, t}]; ok {
				cell.RepoExists, cell.RepoURL = true, r.URL
				if issues := cached[key{s, t}]; issues != nil {
					cell.Issues = issues
				}
				if shouldFetch(key{s, t}) {
					toFetch = append(toFetch, len(cells))
				}
			}
			cells = append(cells, cell)
		}
	}

	snapshot := &Snapshot{
		Version:  CacheVersion,
		SyncedAt: now.UTC(),
		Org:      org,
		Students: students,
		Tasks:    tasks,
		Cells:    cells,
	}
	grid := *snapshot
	grid.Cells = slices.Clone(cells)
	progress.SyncStarted(&grid, toFetch)

	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
		sem      = make(chan struct{}, github.MaxConcurrent)
	)
loop:
	for _, i := range toFetch {
		cell := &cells[i]
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break loop
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			repo := found[key{cell.Student, cell.Task}].Name
			issues, err := c.ListGradingIssues(ctx, org, repo)
			if err != nil {
				errOnce.Do(func() { firstErr = err; cancel() })
				return
			}
			sort.Slice(issues, func(a, b int) bool { return issues[a].CreatedAt.After(issues[b].CreatedAt) })
			cell.Issues = issues
			progress.CellFetched(i, issues)
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return snapshot, nil
}
