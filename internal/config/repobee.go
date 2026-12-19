package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Repobee is what the dashboard needs from the repobee config.
type Repobee struct {
	BaseURL string
	Org     string
	Token   string
}

// RepobeePath is where repobee keeps its config (spec 7).
func RepobeePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return repobeePath(runtime.GOOS, home, os.Getenv), nil
}

// repobeePath follows the appdirs library, which repobee uses to pick the folder.
func repobeePath(goos, home string, getenv func(string) string) string {
	var dir string
	switch goos {
	case "darwin":
		dir = filepath.Join(home, "Library", "Application Support")
	case "windows":
		if dir = getenv("LOCALAPPDATA"); dir == "" {
			dir = filepath.Join(home, "AppData", "Local")
		}
		dir = filepath.Join(dir, "Simon Lars\u00e9n") // repobee's author
	default:
		if dir = getenv("XDG_CONFIG_HOME"); dir == "" {
			dir = filepath.Join(home, ".config")
		}
	}
	return filepath.Join(dir, "repobee", "config.ini")
}

// LoadRepobee reads base_url, org_name and token from the [repobee] section.
func LoadRepobee(path string) (Repobee, error) {
	f, err := os.Open(path)
	if err != nil {
		return Repobee{}, fmt.Errorf("couldn't read the repobee config: %w", err)
	}
	defer f.Close()

	var cfg Repobee
	inSection := false
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			inSection = strings.EqualFold(line, "[repobee]")
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || !inSection {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "base_url":
			cfg.BaseURL = value
		case "org_name":
			cfg.Org = value
		case "token":
			cfg.Token = value
		}
	}
	if err := scanner.Err(); err != nil {
		return Repobee{}, fmt.Errorf("couldn't read the repobee config: %w", err)
	}

	var missing []string
	for _, f := range []struct{ name, value string }{{"base_url", cfg.BaseURL}, {"org_name", cfg.Org}, {"token", cfg.Token}} {
		if f.value == "" {
			missing = append(missing, f.name)
		}
	}
	if len(missing) > 0 {
		return Repobee{}, fmt.Errorf("the repobee config at %s is missing %s", path, strings.Join(missing, ", "))
	}
	if !strings.HasPrefix(cfg.BaseURL, "https://") {
		return Repobee{}, errors.New("base_url in the repobee config must use https")
	}
	return cfg, nil
}

// LoadRoster reads one KTH id per line, sorted and without duplicates.
func LoadRoster(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("couldn't read the student list: %w", err)
	}
	seen := map[string]bool{}
	var students []string
	for n, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(strings.Fields(line)) > 1 {
			return nil, fmt.Errorf("%s line %d: expected one KTH id per line", path, n+1)
		}
		if !seen[line] {
			seen[line] = true
			students = append(students, line)
		}
	}
	if len(students) == 0 {
		return nil, fmt.Errorf("no students in %s", path)
	}
	sort.Strings(students)
	return students, nil
}
