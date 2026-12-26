package main

import (
	"context"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// drainEmote is how a draining unit says so to the server's add-ons, which
// then stop handing it kit. A client can emote only as itself, so no player
// can mark a unit, and it needs no operator rights. An add-on reads it under
// the same id.
const drainEmote = "4c8ae710-df2e-47cd-814d-cc7bf21a3d67"

// An add-on forgets a unit it has not heard from for a few of these.
const markEvery = 2 * time.Second

// markDraining repeats the mark for as long as the session lasts and the unit
// is draining: a new connection has to say it afresh.
func markDraining(ctx context.Context, write func(packet.Packet) error, runtimeID uint64, draining func() bool, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if draining() {
			// A lost mark is followed by the next; a dead connection ends
			// the session on the read side.
			_ = write(&packet.Emote{EntityRuntimeID: runtimeID, EmoteID: drainEmote, EmoteLength: 1, Flags: packet.EmoteFlagMuteChat})
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
