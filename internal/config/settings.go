// Package config reads what the dashboard needs from the user's machine: their settings,
// the repobee config and the student list.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Settings is what each TA sets for themselves, outside the repo (spec 7).
type Settings struct {
	Teachers     []string `json:"teachers"`      // GitHub logins, usually just the TA's own (spec 3.4)
	StudentsFile string   `json:"students_file"` // absolute, or starting with ~/
	WorkbenchURL string   `json:"workbench_url"` // optional: shows the workbench link
}

// SettingsPath is where the settings file is.
func SettingsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "inda-dashboard", "settings.json"), nil
}

// LoadSettings reads and checks the settings file. A non-empty students replaces
// students_file, which may then be left out. On an error the Settings are zero.
func LoadSettings(path, students string) (Settings, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Settings{}, fmt.Errorf("no settings file at %s. Run make settings in the project folder, then fill it in", path)
	}
	if err != nil {
		return Settings{}, fmt.Errorf("couldn't read the settings: %w", err)
	}
	var s Settings
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields() // a misspelled key must not be silently ignored
	if err := dec.Decode(&s); err != nil {
		return Settings{}, fmt.Errorf("%s isn't valid: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return Settings{}, fmt.Errorf("%s isn't valid: unexpected text after the settings", path)
	}

	for i, t := range s.Teachers {
		s.Teachers[i] = strings.TrimSpace(t)
	}
	s.Teachers = slices.DeleteFunc(s.Teachers, func(t string) bool { return t == "" })
	if students != "" {
		s.StudentsFile = students
	}
	var missing []string
	if len(s.Teachers) == 0 {
		missing = append(missing, "teachers")
	}
	if s.StudentsFile == "" {
		missing = append(missing, "students_file")
	}
	if len(missing) > 0 {
		return Settings{}, fmt.Errorf("fill in %s in %s", strings.Join(missing, " and "), path)
	}

	if rest, ok := strings.CutPrefix(s.StudentsFile, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return Settings{}, err
		}
		s.StudentsFile = filepath.Join(home, rest)
	}
	// A relative path would depend on where the program was started. One given
	// with --students is fine, since the user is in that folder.
	if students == "" && !filepath.IsAbs(s.StudentsFile) {
		return Settings{}, fmt.Errorf("students_file in %s must be a full path, or start with ~/", path)
	}
	if s.WorkbenchURL != "" {
		u, err := url.Parse(s.WorkbenchURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return Settings{}, fmt.Errorf("workbench_url in %s must be an http or https address", path)
		}
	}
	return s, nil
}
