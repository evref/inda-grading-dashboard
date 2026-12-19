package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRepobeeAndRoster(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "c.ini")
	os.WriteFile(cfgPath, []byte("[repobee]\nbase_url = https://h/api/v3\norg_name = O\ntoken = t\n\n[junit4]\ntoken = wrong\n"), 0o600)
	cfg, err := LoadRepobee(cfgPath)
	if err != nil || cfg != (Repobee{"https://h/api/v3", "O", "t"}) {
		t.Errorf("got %+v, %v", cfg, err)
	}
	os.WriteFile(cfgPath, []byte("[repobee]\nbase_url = https://h\n"), 0o600)
	if _, err := LoadRepobee(cfgPath); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Errorf("missing keys: %v", err)
	}

	rPath := filepath.Join(dir, "s.txt")
	os.WriteFile(rPath, []byte("bob\n\nalice\nbob\n"), 0o600)
	if r, err := LoadRoster(rPath); err != nil || fmt.Sprint(r) != "[alice bob]" {
		t.Errorf("got %v, %v", r, err)
	}
	os.WriteFile(rPath, []byte("alice bob\n"), 0o600)
	if _, err := LoadRoster(rPath); err == nil {
		t.Error("a group line must be an error")
	}
}

func TestRepobeePath(t *testing.T) {
	home := filepath.Join("h", "me")
	for _, tc := range []struct {
		name, goos string
		env        map[string]string
		want       string
	}{
		{"macOS", "darwin", map[string]string{"XDG_CONFIG_HOME": "ignored"}, filepath.Join(home, "Library", "Application Support", "repobee", "config.ini")},
		{"Linux", "linux", nil, filepath.Join(home, ".config", "repobee", "config.ini")},
		{"Linux with XDG_CONFIG_HOME", "linux", map[string]string{"XDG_CONFIG_HOME": "xdg"}, filepath.Join("xdg", "repobee", "config.ini")},
		{"Windows", "windows", map[string]string{"LOCALAPPDATA": "local"}, filepath.Join("local", "Simon Larsén", "repobee", "config.ini")},
		{"Windows without LOCALAPPDATA", "windows", nil, filepath.Join(home, "AppData", "Local", "Simon Larsén", "repobee", "config.ini")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := repobeePath(tc.goos, home, func(k string) string { return tc.env[k] }); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}
