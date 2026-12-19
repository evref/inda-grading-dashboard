package grading

import (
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
