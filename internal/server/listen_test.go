package server

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// hold serves h on a free port and returns the port and a function to free it.
func hold(t *testing.T, h func(port int) http.Handler) (int, func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	srv := &http.Server{Handler: h(port)}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	return port, func() { srv.Close() }
}

func TestListenRecognisesARunningDashboard(t *testing.T) {
	port, _ := hold(t, func(port int) http.Handler { return (&Server{now: time.Now}).Handler(port) })
	if _, err := Listen(t.Context(), port, false, io.Discard); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("err = %v, want errAlreadyRunning", err)
	}
}

func TestListenRefusesAPortHeldByAnotherProgram(t *testing.T) {
	port, _ := hold(t, func(int) http.Handler { return http.NotFoundHandler() })
	_, err := Listen(t.Context(), port, false, io.Discard)
	if err == nil || errors.Is(err, ErrAlreadyRunning) || !strings.Contains(err.Error(), "another program") {
		t.Fatalf("err = %v, want port in use by another program", err)
	}
}

func TestListenWaitsForThePort(t *testing.T) {
	defer func(d time.Duration) { waitPoll = d }(waitPoll)
	waitPoll = 5 * time.Millisecond

	port, free := hold(t, func(int) http.Handler { return http.NotFoundHandler() })
	said := make(chan string, 10)
	got := make(chan error, 1)
	go func() {
		l, err := Listen(t.Context(), port, true, writerFunc(func(s string) { said <- s }))
		if err == nil {
			l.Close()
		}
		got <- err
	}()
	if s := <-said; !strings.Contains(s, "waiting") {
		t.Errorf("said %q", s)
	}
	free()
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting after the port was freed")
	}
}

func TestListenStopsWaitingWhenCancelled(t *testing.T) {
	port, _ := hold(t, func(int) http.Handler { return http.NotFoundHandler() })
	ctx, cancel := context.WithCancel(t.Context())
	_, err := Listen(ctx, port, true, writerFunc(func(string) { cancel() }))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want cancelled", err)
	}
}

type writerFunc func(string)

func (f writerFunc) Write(p []byte) (int, error) { f(string(p)); return len(p), nil }
