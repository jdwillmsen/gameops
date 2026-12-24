package dnsevict

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type events []string

func (e *events) Info(s string, _ map[string]any)  { *e = append(*e, s) }
func (e *events) Warn(s string, _ map[string]any)  { *e = append(*e, s) }
func (e *events) Error(s string, _ map[string]any) { *e = append(*e, s) }

// run drives a watch with a clock that moves 30 s a tick, answering lookup n
// with answer(n), and stops it after ticks ticks.
func run(t *testing.T, dir string, at time.Time, ticks int, answer func(int) error) (events, bool, time.Duration) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now, n, log := at, 0, events{}
	Watch{
		Dir:    dir,
		Record: filepath.Join(dir, "record"),
		Hosts:  []string{"server"},
		After:  5 * time.Minute,
		Every:  30 * time.Second,
		Log:    &log,
		Now:    func() time.Time { return now },
		Lookup: func(context.Context, string) error { n++; return answer(n) },
		Tick: func(d time.Duration) <-chan time.Time {
			c := make(chan time.Time, 1)
			if ticks--; ticks < 0 {
				cancel()
				return c
			}
			now = now.Add(d)
			c <- now
			return c
		},
	}.Run(ctx)
	_, err := os.Stat(filepath.Join(dir, "evict-me"))
	return log, err == nil, now.Sub(at)
}

var timeout = &net.DNSError{Err: "i/o timeout", IsTimeout: true}

var noon = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func TestEvictsOnlyAfterFiveMinutesOfNothing(t *testing.T) {
	log, filled, took := run(t, t.TempDir(), noon, 100, func(int) error { return timeout })
	if !filled || took != 5*time.Minute || len(log) != 1 || log[0] != "dns_evict" {
		t.Fatalf("filled=%v after %v, log %v", filled, took, log)
	}
	if _, filled, _ := run(t, t.TempDir(), noon, 9, func(int) error { return timeout }); filled {
		t.Fatal("evicted before five minutes")
	}
}

func TestOneAnswerDisarms(t *testing.T) {
	for name, first := range map[string]error{"success": nil, "no such host": &net.DNSError{Err: "no such host", IsNotFound: true}} {
		calls := 0
		_, filled, _ := run(t, t.TempDir(), noon, 100, func(n int) error {
			calls = n
			if n == 3 {
				return first
			}
			return timeout
		})
		if filled || calls != 3 {
			t.Errorf("%s: filled=%v after %d lookups", name, filled, calls)
		}
	}
}

func TestOneEvictionAnHour(t *testing.T) {
	dir := t.TempDir()
	fail := func(int) error { return errors.New("server misbehaving") }
	run(t, dir, noon, 100, fail)
	if err := os.Remove(filepath.Join(dir, "evict-me")); err != nil {
		t.Fatal(err)
	}
	log, filled, _ := run(t, dir, noon.Add(10*time.Minute), 20, fail)
	if filled || len(log) != 1 || log[0] != "dns_evict_held" {
		t.Fatalf("within the hour: filled=%v log %v", filled, log)
	}
	// The replacement that is still cut off goes once the hour has passed.
	if _, filled, _ := run(t, dir, noon.Add(20*time.Minute), 200, fail); !filled {
		t.Fatal("never evicted again")
	}
}

func TestNoRecordNoEviction(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "record"), 0o700); err != nil {
		t.Fatal(err)
	}
	log, filled, _ := run(t, dir, noon, 100, func(int) error { return timeout })
	if filled || len(log) != 1 || log[0] != "dns_evict_unrecorded" {
		t.Fatalf("filled=%v log %v", filled, log)
	}
}

func TestHosts(t *testing.T) {
	got := Hosts("server.ns.svc", "http://crew-control:8080", "10.0.0.1", "", "http://[::1]:80")
	if len(got) != 2 || got[0] != "server.ns.svc" || got[1] != "crew-control" {
		t.Fatalf("got %v", got)
	}
}
