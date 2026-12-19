package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"syscall"
	"time"
)

// identityPath answers who is serving, so a second inda-dashboard can tell a
// running one from another program.
const (
	identityPath = "/_inda/identity"
	identityName = "inda-dashboard"
)

// waitPoll is how often Listen checks whether a taken port is free.
var waitPoll = 2 * time.Second

type identity struct {
	Name string `json:"name"`
}

// ErrAlreadyRunning means another inda-dashboard holds the port.
var ErrAlreadyRunning = errors.New("an INDA dashboard is already running")

// wsaeaddrinuse is Windows' own error for a taken port, which doesn't match
// syscall.EADDRINUSE. No other system has an error with this number.
const wsaeaddrinuse = syscall.Errno(10048)

// Listen takes port on 127.0.0.1. If it's held, the error is ErrAlreadyRunning
// when an INDA dashboard holds it, and says the port is in use otherwise.
// With wait, it instead says so once and returns when the port frees up, so the
// launchd agent doesn't exit and restart over and over.
func Listen(ctx context.Context, port int, wait bool, out io.Writer) (net.Listener, error) {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	for waiting := false; ; waiting = true {
		// Probe first: macOS allows listening on 127.0.0.1 alongside a program
		// that holds the port on all interfaces.
		running, reachable := probe(ctx, addr)
		if !reachable {
			l, err := net.Listen("tcp", addr)
			if err == nil {
				return l, nil
			}
			if !errors.Is(err, syscall.EADDRINUSE) && !errors.Is(err, wsaeaddrinuse) {
				return nil, err
			}
		}
		if !wait {
			if running {
				return nil, ErrAlreadyRunning
			}
			return nil, fmt.Errorf("port %d is in use by another program: run with --port <n>", port)
		}
		if !waiting {
			fmt.Fprintf(out, "Port %d is in use: waiting for it to free up\n", port)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(waitPoll):
		}
	}
}

// probe asks who's on addr. running means an INDA dashboard; reachable means
// something accepted the connection.
func probe(ctx context.Context, addr string) (running, reachable bool) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	// Connect first: Windows can take the whole timeout to refuse a connection to
	// a free port, and an HTTP request wouldn't say that connecting was the problem.
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return false, false
	}
	conn.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+identityPath, nil)
	if err != nil {
		return false, false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		var opErr *net.OpError
		return false, !(errors.As(err, &opErr) && opErr.Op == "dial")
	}
	defer resp.Body.Close()
	var id identity
	err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&id)
	return err == nil && resp.StatusCode == http.StatusOK && id.Name == identityName, true
}
