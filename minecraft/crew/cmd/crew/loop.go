package main

import (
	"context"
	"errors"
	"math/rand"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/presence"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/sessionid"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/unitevent"
)

// A session lasting at least this long is treated as healthy and resets the
// reconnect backoff. Without it, a unit that connects and is immediately
// kicked retries as eagerly as one recovering from a momentary blip.
const stableSession = 60 * time.Second

// A session that went silent only after this long had been working, and is
// retried like any other drop.
const silentRecovery = 30 * time.Minute

func silentDelay(before int, min time.Duration) time.Duration {
	d := min
	for i := 0; i < before && d < maxSilentDelay; i++ {
		d *= 2
	}
	if d > maxSilentDelay {
		return max(min, maxSilentDelay)
	}
	return d
}

type loopLogger interface {
	Info(event string, fields map[string]any)
	Error(event string, fields map[string]any)
}

type loopOptions struct {
	minDelay, maxDelay time.Duration
	// after is time.After outside tests, and now is time.Now when nil.
	after func(time.Duration) <-chan time.Time
	now   func() time.Time
}

// connectFunc runs one session until it ends, calling spawned once the unit
// is in the world.
type connectFunc func(ctx context.Context, spawned func()) error

// runConnectLoop keeps crew connected for the life of the process, except
// while the gate holds it out. It reconnects rather than exiting, because
// exiting moves the retry loop into Kubernetes: a coarser backoff, a fresh
// pod, and a token reload on every attempt.
func runConnectLoop(ctx context.Context, opt loopOptions, gate presence.Gate, connect connectFunc, onEnd func(), log loopLogger) {
	delay := opt.minDelay
	first := true
	silent := 0
	now := opt.now
	if now == nil {
		now = time.Now
	}
	for ctx.Err() == nil {
		if !first {
			wait := jitter(delay)
			log.Info("reconnecting", map[string]any{"in_ms": wait.Milliseconds()})
			select {
			case <-opt.after(wait):
			case <-ctx.Done():
				return
			}
		}
		first = false

		sess, release, err := gate.Admit(ctx)
		if err != nil {
			return
		}
		started := now()
		sid := sessionid.Begin()
		joined := false
		err = connect(sess, func() { joined = true; gate.Connected(true) })
		lasted := now().Sub(started)
		gate.Connected(false)
		parked := sess.Err() != nil
		release()
		onEnd()
		if ctx.Err() != nil {
			return
		}
		if parked {
			// A deliberate disconnect is not a failure, so it neither grows
			// the backoff nor delays the return once the gate admits again.
			log.Info("session_parked", map[string]any{"session_lasted_ms": lasted.Milliseconds(), "session_id": sid})
			delay = opt.minDelay
			first = true
			continue
		}
		if err != nil {
			log.Error("session_error", map[string]any{"error": err.Error(), "session_lasted_ms": lasted.Milliseconds(), "session_id": sid})
			unitevent.Emit(unitevent.Event{Kind: "session_error", ReasonCode: task.ReasonSessionLost, Reason: err.Error(), SessionID: sid})
		} else {
			log.Info("session_ended", map[string]any{"session_lasted_ms": lasted.Milliseconds(), "session_id": sid})
		}
		switch {
		case !joined:
			// However long it took to fail, an attempt that never got into the
			// world says nothing for the server having recovered.
			delay = max(delay, backoff(delay, 0, opt.minDelay, opt.maxDelay))
		case errors.Is(err, errServerSilent) && lasted < silentRecovery:
			// A silent session always outlasts stableSession, which would retry
			// a server that keeps doing it as eagerly as after one blip.
			delay = silentDelay(silent, opt.minDelay)
			silent++
		default:
			delay = backoff(delay, lasted, opt.minDelay, opt.maxDelay)
			silent = 0
		}
	}
}

func backoff(current, lasted, min, max time.Duration) time.Duration {
	if lasted >= stableSession {
		return min
	}
	if next := current * 2; next < max {
		return next
	}
	return max
}

// jitter spreads reconnects so a server restart does not bring every unit
// back in lockstep, at the moment the server can least take it.
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	return d/2 + time.Duration(rand.Int63n(int64(d/2)+1))
}
