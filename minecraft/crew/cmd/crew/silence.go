package main

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// A server sends a unit that has nothing to do a packet every few seconds,
// even with every world rule off, so this long without one means the session
// has stopped delivering. The transport drops a frozen server process first,
// but not a hung world whose network thread still answers.
var silenceLimit = 2 * time.Minute

// silenceChecks is how many checks make up the limit.
const silenceChecks = 12

// maxSilentDelay caps the wait between attempts at a server that keeps going
// silent, on top of the limit each attempt takes to find that out.
const maxSilentDelay = 10 * time.Minute

var errServerSilent = errors.New("the server stopped delivering packets")

var metricSilentSessions = promauto.NewCounter(prometheus.CounterOpts{
	Name: "crew_silent_sessions_total",
	Help: "Sessions dropped because no packet from the server was processed for too long.",
})

// silence counts checks in a row that saw nothing new. It counts checks and
// not elapsed time: a process that was itself held back, by a CPU limit or a
// suspended host, would otherwise find a long gap before it read what had
// been waiting for it.
type silence struct {
	seen  uint64
	quiet int
}

func (s *silence) check(packets uint64) bool {
	if packets != s.seen {
		s.seen, s.quiet = packets, 0
		return false
	}
	s.quiet++
	return s.quiet == silenceChecks
}

// watchSilence calls silent once if packets stops rising for limit.
func watchSilence(ctx context.Context, limit time.Duration, packets *atomic.Uint64, silent func()) {
	tick := time.NewTicker(limit / silenceChecks)
	defer tick.Stop()
	var s silence
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if s.check(packets.Load()) {
				silent()
				return
			}
		}
	}
}
