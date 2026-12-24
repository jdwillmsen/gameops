package belief

import (
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func clockRegistry(id uint64, ticks int32) *packet.SyncWorldClocks {
	return &packet.SyncWorldClocks{PayloadType: protocol.ClockPayloadTypeInitializeRegistry,
		Clocks: []protocol.WorldClockData{{ID: id, Name: "minecraft:overworld", Time: ticks}}}
}

func clockState(id uint64, ticks int32, paused bool) *packet.SyncWorldClocks {
	return &packet.SyncWorldClocks{PayloadType: protocol.ClockPayloadTypeSyncState,
		SyncStates: []protocol.SyncWorldClockStateData{{ClockID: id, Time: ticks, Paused: paused}}}
}

func TestTheTimeIsReadFromTheWorldClock(t *testing.T) {
	tr, clk := envTracker(t)
	// A state for a clock nobody has named says nothing.
	tr.Apply(clockState(7, 13000, false))
	if got := tr.Snapshot().Env.DayPhase; got != "" {
		t.Fatalf("phase = %s before the clocks were named", got)
	}
	tr.Apply(clockRegistry(7, 6000))
	if got := tr.Snapshot().Env.DayPhase; got != PhaseDay {
		t.Fatalf("phase = %q at 6000, want day", got)
	}
	// The server's time counts on past a day.
	tr.Apply(clockState(7, 24000+18000, false))
	if got := tr.Snapshot().Env.DayPhase; got != PhaseNight {
		t.Errorf("phase = %s, want night", got)
	}
	tr.Apply(clockState(8, 1000, false))
	if got := tr.Snapshot().Env.DayPhase; got != PhaseNight {
		t.Errorf("phase = %s after another clock's state, want night still", got)
	}
	tr.Apply(clockState(7, 11990, true))
	clk.t = clk.t.Add(time.Hour)
	if got := tr.Snapshot().Env.DayPhase; got != PhaseDay {
		t.Errorf("phase = %s an hour into a paused clock, want day", got)
	}
}
