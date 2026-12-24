package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/config"
	"golang.org/x/oauth2"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func get(t *testing.T, url string) (int, error) {
	t.Helper()
	resp, err := (&http.Client{Timeout: time.Second}).Get(url)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, nil
}

// startStuckAtSignIn runs a unit whose sign-in never returns and waits for its
// /healthz. ok is false when run gave up first: it binds its own status port,
// so another process can take a free one before it does.
func startStuckAtSignIn(t *testing.T) (cfg config.Config, stuck <-chan struct{}, ok bool) {
	t.Helper()
	t.Setenv("STATUS_ADDR", freeAddr(t))
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	reached := make(chan struct{})
	open := func(ctx context.Context, _ config.Config) (oauth2.TokenSource, error) {
		close(reached)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan int, 1)
	go func() { done <- run(ctx, cancel, cfg, open, logging.New("")) }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		code, err := get(t, "http://"+cfg.StatusAddr+"/healthz")
		if err == nil {
			if code != http.StatusOK {
				t.Fatalf("healthz = %d, want 200", code)
			}
			break
		}
		if time.Now().After(deadline) {
			select {
			case <-reached:
				t.Fatalf("healthz never answered while sign-in was stuck: %v", err)
			default:
				t.Fatalf("healthz never answered: %v", err)
			}
		}
		select {
		case code := <-done:
			t.Logf("run exited %d before healthz answered", code)
			return cfg, reached, false
		case <-time.After(20 * time.Millisecond):
		}
	}

	t.Cleanup(func() {
		start := time.Now()
		cancel()
		select {
		case <-done:
			// An unbounded Shutdown held run open for five seconds on a
			// connection that never sent a request; the wait below is only a
			// hang detector, so the speed of the return is asserted here.
			if took := time.Since(start); took > 3*time.Second {
				t.Errorf("run took %v to return after cancel, want well under 5s", took)
			}
		case <-time.After(30 * time.Second):
			t.Error("run did not return after cancel")
		}
	})
	return cfg, reached, true
}

// The kubelet restarts a unit whose /healthz does not answer within the
// liveness window, so a slow start of anything the unit needs from the
// network (sign-in, the control plane) must not hold the status server back.
func TestStatusServerAnswersWhileStartupIsStuckOnTheNetwork(t *testing.T) {
	t.Setenv("MC_HOST", "example.invalid")
	t.Setenv("MC_USERNAME", "crew")
	t.Setenv("CONTROL_URL", "http://crew-control.invalid:8080")
	t.Setenv("CONTROL_TOKEN", "t")

	cfg, stuck, ok := startStuckAtSignIn(t)
	for attempt := 1; !ok; attempt++ {
		if attempt == 3 {
			t.Fatalf("run exited before healthz answered, %d times", attempt)
		}
		cfg, stuck, ok = startStuckAtSignIn(t)
	}

	select {
	case <-stuck:
	case <-time.After(5 * time.Second):
		t.Fatal("startup never reached sign-in")
	}
	if code, err := get(t, "http://"+cfg.StatusAddr+"/healthz"); err != nil || code != http.StatusOK {
		t.Errorf("healthz = %d, %v while sign-in is stuck; want 200", code, err)
	}
	if code, err := get(t, "http://"+cfg.StatusAddr+"/readyz"); err != nil || code != http.StatusServiceUnavailable {
		t.Errorf("readyz = %d, %v; want 503 until the unit is in the world", code, err)
	}
}

// A unit that cannot bind its status address is unobservable to the kubelet,
// so it must fail the process rather than finish "successfully".
func TestRunFailsWhenTheStatusAddressIsTaken(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	t.Setenv("MC_HOST", "example.invalid")
	t.Setenv("MC_USERNAME", "crew")
	t.Setenv("STATUS_ADDR", l.Addr().String())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	open := func(ctx context.Context, _ config.Config) (oauth2.TokenSource, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan int, 1)
	go func() { done <- run(ctx, cancel, cfg, open, logging.New("")) }()
	select {
	case code := <-done:
		if code != 1 {
			t.Errorf("exit code = %d, want 1", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not return after the status listener failed")
	}
}
