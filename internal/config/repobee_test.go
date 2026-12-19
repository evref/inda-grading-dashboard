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
