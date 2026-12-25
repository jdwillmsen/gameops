package skill

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// An answer arriving between the look that left the screen shut and the move
// that followed gets that move refused, so it is asked once more.
func TestBuildAsksARefusedHotbarMoveAgain(t *testing.T) {
	t.Parallel()
	r, _, b := towerBuild(t, 16, 9)
	refused := false
	r.onWrite = func(pk packet.Packet) bool {
		p, ok := pk.(*packet.ItemStackRequest)
		if !ok || refused || !r.chestClosed {
			return false
		}
		if _, move := p.Requests[0].Actions[0].(*protocol.PlaceStackRequestAction); !move {
			return false
		}
		refused = true
		id := p.Requests[0].RequestID
		// Answered after the input: the unit is still writing.
		r.onTick = func() {
			r.onTick = nil
			r.send(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{Status: statusScreenShut, RequestID: id}}})
		}
		return true
	}
	for i := range hotbarSlots {
		r.give(i, idDirt, 4)
	}
	if st, err := r.run(b, 8000); st != Done || err != nil || !refused {
		t.Fatalf("status %v, err %v, refused %v", st, err, refused)
	}
}
