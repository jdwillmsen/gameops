package path

import (
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

type webs struct{}

func (webs) Block(protocol.BlockPos) (string, bool) { return "web", true }

// The server lets a body into a cobweb, but no walk should be planned through
// one.
func TestACobwebIsNoWallToTheBodyAndStillOneToThePlanner(t *testing.T) {
	if NewSolid(webs{}).Solid(protocol.BlockPos{}) {
		t.Error("the body collides with a cobweb")
	}
	if Passable("web") {
		t.Error("the planner walks through a cobweb")
	}
}
