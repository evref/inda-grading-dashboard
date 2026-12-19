package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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
