// Command inda-dashboard serves a local, read-only grid of INDA grading status.
// See SPEC.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/evref/inda-grading-dashboard/internal/config"
	"github.com/evref/inda-grading-dashboard/internal/github"
	"github.com/evref/inda-grading-dashboard/internal/server"
	"github.com/evref/inda-grading-dashboard/internal/snapshot"
)

const defaultPort = 4748

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "inda-dashboard:", err)
		os.Exit(1)
	}
}

func run() error {
	port := flag.Int("port", defaultPort, "port to serve on")
	noOpen := flag.Bool("no-open", false, "don't open the browser")
	wait := flag.Bool("wait", false, "if the port is taken, wait for it to free up instead of exiting")
	students := flag.String("students", "", "path to the student list, instead of students_file in the settings")
	flag.Parse()

	configPath, err := config.RepobeePath()
	if err != nil {
		return err
	}
	settings, err := config.SettingsPath()
	if err != nil {
		return err
	}
	cache, err := snapshot.CachePath()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	url := fmt.Sprintf("http://127.0.0.1:%d/", *port)
	l, err := server.Listen(ctx, *port, *wait, os.Stdout)
	switch {
	case errors.Is(err, server.ErrAlreadyRunning):
		fmt.Printf("The INDA dashboard is already running at %s\n", url)
		if !*noOpen {
			return openBrowser(url)
		}
		return nil
	case errors.Is(err, context.Canceled):
		return nil // stopped while waiting for the port
	case err != nil:
		return err
	}

	loadSettings := func() (config.Settings, error) { return config.LoadSettings(settings, *students) }
	// Settings, config and roster are re-read on every sync (spec 3.1, 4).
	sync := func(ctx context.Context, prev *snapshot.Snapshot, scope snapshot.SyncScope, p snapshot.Progress) (*snapshot.Snapshot, error) {
		set, err := loadSettings()
		if err != nil {
			return nil, err
		}
		cfg, err := config.LoadRepobee(configPath)
		if err != nil {
			return nil, err
		}
		roster, err := config.LoadRoster(set.StudentsFile)
		if err != nil {
			return nil, err
		}
		client, err := github.NewClient(cfg.BaseURL, cfg.Token)
		if err != nil {
			return nil, err
		}
		return snapshot.RunSync(ctx, client, cfg.Org, roster, prev, scope, time.Now(), p)
	}
	s := server.New(ctx, cache, loadSettings, sync)

	srv := &http.Server{Handler: s.Handler(*port), ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(l) }()

	fmt.Printf("INDA dashboard at %s (Ctrl-C to stop)\n", url)
	if !*noOpen {
		// On Linux this can last as long as the browser is open, so don't wait for it.
		go func() {
			if err := openBrowser(url); err != nil {
				fmt.Printf("Couldn't open the browser: %v\n", err)
			}
		}()
	}

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}
