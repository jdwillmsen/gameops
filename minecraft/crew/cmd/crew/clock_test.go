package main

import (
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

func TestSeedClockTrustsOnlyALockedDay(t *testing.T) {
	seeded := func(rules []protocol.GameRule) string {
		tr := belief.New(time.Now)
		seedClock(tr.SetClock, rules, 18000)
		return tr.Snapshot().Env.DayPhase
	}
	if got := seeded(nil); got != "" {
		t.Errorf("running day: phase = %q before the server gives the time, want unknown", got)
	}
	locked := []protocol.GameRule{{Name: "dodaylightcycle", Value: false}}
	if got := seeded(locked); got != belief.PhaseNight {
		t.Errorf("locked day: phase = %q, want night", got)
	}
}
