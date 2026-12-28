package worldclock

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

func registry(overworldName string) *packet.SyncWorldClocks {
	return &packet.SyncWorldClocks{
		PayloadType: protocol.ClockPayloadTypeInitializeRegistry,
		Clocks: []protocol.WorldClockData{
			{ID: 3, Name: "minecraft:the_end", Time: 5},
			{ID: 7, Name: overworldName, Time: 6000},
		},
	}
}

func update(states ...protocol.SyncWorldClockStateData) *packet.SyncWorldClocks {
	return &packet.SyncWorldClocks{PayloadType: protocol.ClockPayloadTypeSyncState, SyncStates: states}
}

func TestReadGivesOnlyTheOverworldsClock(t *testing.T) {
	const overworldID = "minecraft:overworld"
	cases := []struct {
		name   string
		before *packet.SyncWorldClocks
		packet *packet.SyncWorldClocks
		ticks  int32
		paused bool
		ok     bool
	}{
		{name: "named with the namespace", packet: registry(overworldID), ticks: 6000, ok: true},
		{name: "named without the namespace", packet: registry("overworld"), ticks: 6000, ok: true},
		{name: "no overworld clock named", packet: registry("minecraft:nether")},
		{
			name:   "paused update among others",
			before: registry(overworldID),
			packet: update(
				protocol.SyncWorldClockStateData{ClockID: 3, Time: 9},
				protocol.SyncWorldClockStateData{ClockID: 7, Time: 6020, Paused: true},
			),
			ticks: 6020, paused: true, ok: true,
		},
		{
			name:   "update for another clock only",
			before: registry(overworldID),
			packet: update(protocol.SyncWorldClockStateData{ClockID: 3, Time: 9}),
		},
		{
			// 0 is also the zero Reader's id, so it must not match by accident.
			name:   "update before the clock is named",
			packet: update(protocol.SyncWorldClockStateData{ClockID: 0, Time: 9}),
		},
		{
			name:   "time marker",
			before: registry(overworldID),
			packet: &packet.SyncWorldClocks{PayloadType: protocol.ClockPayloadTypeAddTimeMarker, AddClockID: 7},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var r Reader
			if tc.before != nil {
				r.Read(tc.before)
			}
			ticks, paused, ok := r.Read(tc.packet)
			if ticks != tc.ticks || paused != tc.paused || ok != tc.ok {
				t.Errorf("Read = %d, %v, %v, want %d, %v, %v", ticks, paused, ok, tc.ticks, tc.paused, tc.ok)
			}
		})
	}
}
