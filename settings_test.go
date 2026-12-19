package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLoadSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "settings.json")

	if _, err := LoadSettings(path, ""); err == nil || !strings.Contains(err.Error(), "make settings") {
		t.Errorf("a missing file must say how to create it, got %v", err)
	}

	cases := []struct {
		name, json, students string
		want                 Settings
		wantErr              string
	}{
		{"complete", `{"teachers":[" carol ", "dave", ""],"students_file":"/s.txt","workbench_url":"http://127.0.0.1:4749/"}`, "",
			Settings{[]string{"carol", "dave"}, "/s.txt", "http://127.0.0.1:4749/"}, ""},
		{"home folder", `{"teachers":["carol"],"students_file":"~/s.txt"}`, "", Settings{[]string{"carol"}, filepath.Join(home, "s.txt"), ""}, ""},
		{"flag replaces the file", `{"teachers":["carol"],"students_file":"/s.txt"}`, "other.txt", Settings{[]string{"carol"}, "other.txt", ""}, ""},
		{"flag makes the key optional", `{"teachers":["carol"]}`, "/o.txt", Settings{[]string{"carol"}, "/o.txt", ""}, ""},
		{"not filled in", `{"teachers":[""],"students_file":""}`, "", Settings{}, "teachers and students_file"},
		{"no teachers", `{"students_file":"/s.txt"}`, "", Settings{}, "fill in teachers in"},
		{"relative path", `{"teachers":["carol"],"students_file":"s.txt"}`, "", Settings{}, "full path"},
		{"misspelled key", `{"teachers":["carol"],"student_file":"/s.txt"}`, "", Settings{}, "student_file"},
		{"not JSON", `teachers = carol`, "", Settings{}, "isn't valid"},
		{"trailing text", `{"teachers":["carol"],"students_file":"/s.txt"} x`, "", Settings{}, "isn't valid"},
		{"script link", `{"teachers":["carol"],"students_file":"/s.txt","workbench_url":"javascript:alert(1)"}`, "", Settings{}, "workbench_url"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.json), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := LoadSettings(path, tc.students)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("got error %v, want %q", err, tc.wantErr)
			}
		})
	}
}

// The settings apply to the grid already on screen, without a sync or restart.
func TestStateUsesSettings(t *testing.T) {
	s, _ := newTestServer(t, nil)
	komp := iss("Komp", "open")
	komp.LastComment = &Comment{"Carol", t0.Add(-time.Hour)}
	s.snapshot = &Snapshot{Version: cacheVersion, SyncedAt: t0, Org: "O", Students: []string{"alice"}, Tasks: []int{1},
		Cells: []Cell{{Student: "alice", Task: 1, RepoExists: true, Issues: []Issue{komp}}}}

	var set Settings
	var setErr error
	s.settings = func() (Settings, error) { return set, setErr }

	if st := s.state(); st.Counts.Answered != 1 || st.WorkbenchURL != "" {
		t.Errorf("unknown commenter: %+v", st)
	}
	set = Settings{Teachers: []string{"carol"}, WorkbenchURL: "http://w/"}
	if st := s.state(); st.Counts.Answered != 0 || st.WorkbenchURL != "http://w/" || st.SettingsError != "" {
		t.Errorf("own comment: %+v", st)
	}
	set, setErr = Settings{}, errors.New("bad settings")
	if st := s.state(); st.SettingsError != "bad settings" || !st.HasData {
		t.Errorf("broken settings must be reported and keep the grid: %+v", st)
	}
}
