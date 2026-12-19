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
	"os/exec"
	"os/signal"
	"syscall"
	"time"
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

	configPath, err := repobeeConfigPath()
	if err != nil {
		return err
	}
	settings, err := settingsPath()
	if err != nil {
		return err
	}
	cache, err := cachePath()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	url := fmt.Sprintf("http://127.0.0.1:%d/", *port)
	l, err := listen(ctx, *port, *wait, os.Stdout)
	switch {
	case errors.Is(err, errAlreadyRunning):
		fmt.Printf("The INDA dashboard is already running at %s\n", url)
		if !*noOpen {
			return exec.Command("open", url).Run()
		}
		return nil
	case errors.Is(err, context.Canceled):
		return nil // stopped while waiting for the port
	case err != nil:
		return err
	}

	loadSettings := func() (Settings, error) { return LoadSettings(settings, *students) }
	s := &Server{
		settings:  loadSettings,
		cachePath: cache,
		now:       time.Now,
		ctx:       ctx,
		snapshot:  LoadCache(cache),
		// Settings, config and roster are re-read on every sync (spec 3.1, 4).
		sync: func(ctx context.Context, prev *Snapshot, scope SyncScope, p Progress) (*Snapshot, error) {
			set, err := loadSettings()
			if err != nil {
				return nil, err
			}
			cfg, err := LoadConfig(configPath)
			if err != nil {
				return nil, err
			}
			roster, err := LoadRoster(set.StudentsFile)
			if err != nil {
				return nil, err
			}
			client, err := NewClient(cfg.BaseURL, cfg.Token)
			if err != nil {
				return nil, err
			}
			return RunSync(ctx, client, cfg.Org, roster, prev, scope, time.Now(), p)
		},
	}

	srv := &http.Server{Handler: s.Handler(*port), ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(l) }()

	fmt.Printf("INDA dashboard at %s (Ctrl-C to stop)\n", url)
	if !*noOpen {
		if err := exec.Command("open", url).Run(); err != nil {
			fmt.Printf("Couldn't open the browser: %v\n", err)
		}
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
