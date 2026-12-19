package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // the same on Windows
	abs := filepath.ToSlash(filepath.Join(home, "abs.txt"))
	path := filepath.Join(home, "settings.json")

	if _, err := LoadSettings(path, ""); err == nil || !strings.Contains(err.Error(), "make settings") {
		t.Errorf("a missing file must say how to create it, got %v", err)
	}

	cases := []struct {
		name, json, students string
		want                 Settings
		wantErr              string
	}{
		{"complete", `{"students_file":"` + abs + `","workbench_url":"http://127.0.0.1:4749/"}`, "",
			Settings{abs, "http://127.0.0.1:4749/"}, ""},
		{"home folder", `{"students_file":"~/s.txt"}`, "", Settings{filepath.Join(home, "s.txt"), ""}, ""},
		{"flag replaces the file", `{"students_file":"` + abs + `"}`, "other.txt", Settings{"other.txt", ""}, ""},
		{"not filled in", `{"students_file":""}`, "", Settings{}, "fill in students_file in"},
		{"flag makes the key optional", `{}`, "/o.txt", Settings{"/o.txt", ""}, ""},
		{"relative path", `{"students_file":"s.txt"}`, "", Settings{}, "full path"},
		{"misspelled key", `{"student_file":"` + abs + `"}`, "", Settings{}, "student_file"},
		{"not JSON", `students_file = /s.txt`, "", Settings{}, "isn't valid"},
		{"trailing text", `{"students_file":"` + abs + `"} x`, "", Settings{}, "isn't valid"},
		{"script link", `{"students_file":"` + abs + `","workbench_url":"javascript:alert(1)"}`, "", Settings{}, "workbench_url"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.json), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := LoadSettings(path, tc.students)
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("got error %v, want %q", err, tc.wantErr)
			}
		})
	}
}
