package main

import (
	"context"
	"errors"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/presence"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/life"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/blocks"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/login"
)

func TestSilenceIsCountedInChecksNotElapsedTime(t *testing.T) {
	var s silence
	packets := uint64(1)
	// The first check only notes where the count stands.
	for i := range silenceChecks {
		if s.check(packets) {
			t.Fatalf("fired at check %d, want only after %d quiet ones", i+1, silenceChecks)
		}
	}
	packets++
	if s.check(packets) || s.quiet != 0 {
		t.Fatal("a new packet did not start the count over")
	}
	for range silenceChecks - 1 {
		if s.check(packets) {
			t.Fatal("fired early")
		}
	}
	if !s.check(packets) {
		t.Fatal("never fired")
	}
	if s.check(packets) {
		t.Fatal("fired twice")
	}
}

func startRakNetWorld(t *testing.T, firstSpawnDelay time.Duration) *netherNetWorld {
	t.Helper()
	listener, err := minecraft.ListenConfig{AuthenticationDisabled: true}.Listen("raknet", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	w := &netherNetWorld{
		listener:        listener,
		url:             "127.0.0.1",
		firstSpawnDelay: firstSpawnDelay,
		held:            map[string]bool{},
		left:            make(chan string, 16),
	}
	t.Cleanup(func() { _ = listener.Close() })
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MC_PORT", port)
	return w
}

// sessionAgainst runs one session and ends it after d if it has not ended
// itself, reporting how it ended and whether it had to be stopped.
func sessionAgainst(t *testing.T, w *netherNetWorld, d time.Duration) (spawned, stopped bool, err error) {
	t.Helper()
	cfg := netherNetConfig(t, w.url)
	log := logging.New("")
	tracker := belief.New(time.Now)
	world := blocks.New(newDecoder(log), storedSubChunks(cfg.ViewDistance))
	lf := life.New(lifeConfig(cfg, world), world, tracker.Snapshot, logAdapter{log}, rand.New(rand.NewSource(1)))
	runner := newUnitRunner(func(task.Template) ([]skill.Skill, error) { return nil, nil },
		tracker.Snapshot, time.Minute, logAdapter{log}, lf)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var timedOut atomic.Bool
	err = session(ctx, cfg, authn{identity: login.IdentityData{DisplayName: "crew-01"}}, tracker, world, nil, runner,
		nil, nil, lf, nil, nil, func(context.Context, string) {}, func() {
			spawned = true
			time.AfterFunc(d, func() { timedOut.Store(true); cancel() })
		}, nil, nil, log)
	return spawned, timedOut.Load(), err
}

func TestASessionThatStopsHearingTheServerEnds(t *testing.T) {
	old := silenceLimit
	silenceLimit = 600 * time.Millisecond
	t.Cleanup(func() { silenceLimit = old })

	for name, start := range map[string]func(*testing.T, time.Duration) *netherNetWorld{
		"raknet": startRakNetWorld, "nethernet": startNetherNetWorld,
	} {
		t.Run(name+" silent", func(t *testing.T) {
			w := start(t, 0)
			if name == "raknet" {
				go w.accept()
			}
			before := testutil.ToFloat64(metricSilentSessions)
			logged := captureLogs(t)
			spawned, stopped, err := sessionAgainst(t, w, 20*time.Second)
			if !strings.Contains(logged(), `"event":"session_closed"`) {
				t.Error("the silent session logged no session_closed")
			}
			if !spawned || !errors.Is(err, errServerSilent) {
				t.Fatalf("spawned %v, err %v, want a silent session", spawned, err)
			}
			if stopped {
				t.Error("the session only ended because the test stopped it: the watchdog left the connection up")
			}
			if n := testutil.ToFloat64(metricSilentSessions) - before; n != 1 {
				t.Errorf("counted %v silent sessions, want 1", n)
			}
			select {
			case <-w.left:
			case <-time.After(10 * time.Second):
				t.Error("the server never learned the unit left")
			}
		})
		t.Run(name+" sending", func(t *testing.T) {
			w := start(t, 0)
			w.every = silenceLimit / 6
			if name == "raknet" {
				go w.accept()
			}
			if spawned, _, err := sessionAgainst(t, w, 3*silenceLimit); !spawned || err != nil {
				t.Fatalf("spawned %v, err %v, want the session to run until stopped", spawned, err)
			}
		})
		t.Run(name+" slow to spawn", func(t *testing.T) {
			w := start(t, 3*silenceLimit)
			w.every = silenceLimit / 6
			if name == "raknet" {
				go w.accept()
			}
			if spawned, _, err := sessionAgainst(t, w, silenceLimit); !spawned || err != nil {
				t.Fatalf("spawned %v, err %v: the wait for a spawn was taken for silence", spawned, err)
			}
		})
	}
}

// captureLogs redirects what loggers built from now on write, and returns it.
func captureLogs(t *testing.T) func() string {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	out, errOut := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = f, f
	restore := func() { os.Stdout, os.Stderr = out, errOut }
	t.Cleanup(func() { restore(); _ = f.Close() })
	return func() string {
		restore()
		b, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

// attempt is one session as the loop sees it.
type attempt struct {
	err    error
	lasted time.Duration
	// never is an attempt that did not get into the world.
	never bool
}

// reconnectWaits records what the loop waited before each reconnect.
func reconnectWaits(t *testing.T, attempts ...attempt) []time.Duration {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var got []time.Duration
	var clock time.Time
	calls := 0
	connect := func(_ context.Context, spawned func()) error {
		if calls == len(attempts) {
			cancel()
			return nil
		}
		a := attempts[calls]
		calls++
		if !a.never {
			spawned()
		}
		clock = clock.Add(a.lasted)
		return a.err
	}
	after := func(d time.Duration) <-chan time.Time {
		got = append(got, d)
		return instant(d)
	}
	runConnectLoop(ctx, loopOptions{minDelay: time.Second, maxDelay: time.Minute, after: after, now: func() time.Time { return clock }},
		presence.AlwaysPresent{}, connect, func() {}, discardLog{})
	return got
}

// within checks a wait against the delay it was jittered from.
func within(t *testing.T, n int, got, full time.Duration) {
	t.Helper()
	if got < full/2 || got > full {
		t.Errorf("wait %d = %v, want within [%v, %v]", n, got, full/2, full)
	}
}

var silentAttempt = attempt{err: errServerSilent, lasted: silenceChecks * 10 * time.Second}

func TestLoopBacksOffAServerThatKeepsGoingSilent(t *testing.T) {
	attempts := make([]attempt, 12)
	for i := range attempts {
		attempts[i] = silentAttempt
	}
	full := time.Second
	for i, w := range reconnectWaits(t, attempts...) {
		within(t, i+1, w, full)
		full = min(2*full, maxSilentDelay)
	}
}

func TestLoopForgetsSilenceAfterAnotherKindOfEnd(t *testing.T) {
	got := reconnectWaits(t, silentAttempt, silentAttempt, silentAttempt, attempt{err: errors.New("kicked"), lasted: stableSession}, silentAttempt)
	within(t, 5, got[4], time.Second)
}

func TestLoopForgetsSilenceAfterASessionThatWorkedForLong(t *testing.T) {
	long := attempt{err: errServerSilent, lasted: silentRecovery}
	got := reconnectWaits(t, silentAttempt, silentAttempt, silentAttempt, long, silentAttempt)
	within(t, 4, got[3], time.Second)
	within(t, 5, got[4], time.Second)
}

func TestLoopKeepsBackingOffThroughAttemptsThatNeverSpawn(t *testing.T) {
	// A hung world: the login times out, which takes longer than stableSession.
	timeout := attempt{err: errors.New("spawn: deadline exceeded"), lasted: spawnTimeout, never: true}
	got := reconnectWaits(t, silentAttempt, silentAttempt, silentAttempt, timeout, timeout, silentAttempt)
	// The silent sessions wait 1, 2 and 4 s; the timeouts double on from there
	// and the silent count carries on where it stood.
	for i, full := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 8 * time.Second} {
		within(t, i+1, got[i], full)
	}
}

func TestLoopKeepsALongSilentWaitThroughAnAttemptThatNeverSpawns(t *testing.T) {
	attempts := make([]attempt, 13)
	for i := range attempts {
		attempts[i] = silentAttempt
	}
	attempts[12] = attempt{err: errors.New("spawn: deadline exceeded"), lasted: spawnTimeout, never: true}
	// The silent wait has passed maxDelay by now, and a timeout must not cut it
	// back to that.
	within(t, 13, reconnectWaits(t, attempts...)[12], maxSilentDelay)
}
