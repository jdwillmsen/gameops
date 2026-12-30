package main

import (
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/chestgate"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

type noGate struct{ chestgate.Gate }

// Skills find the gate, and the rest of what an actuator does, by asking the
// actuator what it can do.
func TestASharingUnitsActuatorKeepsEverythingItCanDo(t *testing.T) {
	a := &act.Actuator{}
	if _, ok := (&unit{}).hands(a).(chestgate.Holder); ok {
		t.Error("a unit that does not share chests has a gate")
	}
	hands := (&unit{chests: noGate{}}).hands(a)
	if _, ok := hands.(chestgate.Holder); !ok {
		t.Error("no gate")
	}
	if _, ok := hands.(skill.Equipper); !ok {
		t.Error("cannot put armour on")
	}
	if _, ok := hands.(skill.Unequipper); !ok {
		t.Error("cannot take armour off")
	}
	if _, ok := hands.(skill.Furnacer); !ok {
		t.Error("cannot work a furnace")
	}
}
