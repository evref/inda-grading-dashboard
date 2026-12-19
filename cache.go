package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const cacheVersion = 1

// Cell is one student's stored data for one task.
type Cell struct {
	Student    string  `json:"student"`
	Task       int     `json:"task"`
	RepoExists bool    `json:"repo_exists"`
	RepoURL    string  `json:"repo_url,omitempty"`
	Issues     []Issue `json:"issues"`
}

// Snapshot is the result of one complete sync, and the cache file's contents.
type Snapshot struct {
	Version  int       `json:"version"`
	SyncedAt time.Time `json:"synced_at"`
	Org      string    `json:"org"`
	Students []string  `json:"students"`
	Tasks    []int     `json:"tasks"`
	Cells    []Cell    `json:"cells"`
}

func cachePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".cache", "inda-dashboard", "cache.json"), nil
}

// LoadCache returns the cached snapshot, or nil when there is none or it can't
// be used. Those cases all mean the same to the user: sync first (spec 5).
func LoadCache(path string) *Snapshot {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil || s.Version != cacheVersion {
		return nil
	}
	return &s
}

// SaveCache replaces the cache atomically, readable by this user only.
func SaveCache(path string, s *Snapshot) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("couldn't create the cache folder: %w", err)
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "cache-*.tmp") // created with mode 0600
	if err != nil {
		return fmt.Errorf("couldn't write the cache: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("couldn't write the cache: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("couldn't write the cache: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("couldn't write the cache: %w", err)
	}
	return nil
}
