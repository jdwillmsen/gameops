// Package worldclock reads the overworld's time out of the server's clock
// packets. A current server sends these in place of SetTime: it names its
// clocks once, then reports each by ID.
package worldclock

import (
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const overworld = "overworld"

// Reader remembers which clock is the overworld's. The zero value is ready.
type Reader struct {
	id    uint64
	known bool
}

// Read gives the overworld's time and whether its clock is paused. ok is false
// for a packet that says nothing of it, or one that arrives before the clock
// has been named.
func (r *Reader) Read(p *packet.SyncWorldClocks) (ticks int32, paused, ok bool) {
	switch p.PayloadType {
	case protocol.ClockPayloadTypeInitializeRegistry:
		for _, c := range p.Clocks {
			if strings.TrimPrefix(c.Name, "minecraft:") == overworld {
				r.id, r.known = c.ID, true
				return c.Time, c.Paused, true
			}
		}
	case protocol.ClockPayloadTypeSyncState:
		for _, s := range p.SyncStates {
			if r.known && s.ClockID == r.id {
				return s.Time, s.Paused, true
			}
		}
	}
	return 0, false, false
}
