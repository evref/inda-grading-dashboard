// Package grading holds the rules that turn grading issues into a cell's status.
package grading

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

// Status is what a cell shows (spec 3.3).
type Status string

const (
	StatusNone Status = "none"
	StatusPass Status = "pass"
	StatusKomp Status = "komp"
	StatusFail Status = "fail"
	StatusFix  Status = "fix" // needs fixing: not exactly one open grading issue
)

// OverdueAfter is how long a komp may wait for the student before it is
// flagged (spec 3.4).
const OverdueAfter = 7 * 24 * time.Hour

var gradingTitle = regexp.MustCompile(`(?i)^\s*(pass|fail|komp)\s*$`)

// Issue is a grading issue as stored in the cache.
type Issue struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	State     string    `json:"state"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
	URL       string    `json:"html_url"`
	// LastComment is the newest comment on an open Komp issue. It is only fetched
	// for those, so it is nil for every other issue and for a komp with no comments.
	LastComment *Comment `json:"last_comment,omitempty"`
}

// Comment is who commented on an issue, and when.
type Comment struct {
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

// IsTeacher reports whether login is one of teachers (Settings.Teachers), whose
// comments mean the komp is waiting on the student. A last comment by anyone else
// means the student has answered (spec 3.4).
func IsTeacher(login string, teachers []string) bool {
	return slices.ContainsFunc(teachers, func(t string) bool { return strings.EqualFold(login, t) })
}

// IsGradingTitle reports whether an issue title is a grade.
func IsGradingTitle(title string) bool { return gradingTitle.MatchString(title) }

// Grade returns the status a grading issue's title stands for.
func Grade(title string) Status {
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "pass":
		return StatusPass
	case "komp":
		return StatusKomp
	case "fail":
		return StatusFail
	}
	return StatusNone
}

// CellStatus applies the table in spec 3.3 and returns the one open grading
// issue when there is exactly one.
func CellStatus(issues []Issue) (Status, *Issue) {
	var open *Issue
	openCount := 0
	for i := range issues {
		if issues[i].State == "open" {
			openCount++
			open = &issues[i]
		}
	}
	switch {
	case openCount == 1:
		return Grade(open.Title), open
	case len(issues) == 0:
		return StatusNone, nil
	default:
		return StatusFix, nil
	}
}

// IsOverdue reports whether a komp waiting on the student since since is due at
// now. It is evaluated when the state is served, not at sync time.
func IsOverdue(since, now time.Time) bool {
	return !now.Before(since.Add(OverdueAfter))
}

// KompFlags works out the outlines of a cell whose open grading issue is the
// komp k (spec 3.4). The student has answered when the last comment isn't a
// teacher's, and that takes priority over overdue. Otherwise the komp is overdue
// a week after it was opened or after the last teacher comment, whichever is later.
func KompFlags(k Issue, teachers []string, now time.Time) (answered, overdue bool) {
	since := k.CreatedAt
	if c := k.LastComment; c != nil {
		if !IsTeacher(c.Author, teachers) {
			return true, false
		}
		if c.CreatedAt.After(since) {
			since = c.CreatedAt
		}
	}
	return false, IsOverdue(since, now)
}
