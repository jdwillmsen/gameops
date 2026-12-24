package main

import (
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
)

func TestHeldUnitsReadAsOfflineToTheScheduler(t *testing.T) {
	snap := []telemetry.Status{{ID: "crew-01", Online: true}, {ID: "crew-02", Online: true}}
	got := withoutHeld(snap, func(id string) bool { return id == "crew-02" })
	if !got[0].Online || got[1].Online {
		t.Errorf("got %+v", got)
	}
	if !snap[1].Online {
		t.Error("the poller's own reading was changed")
	}
}
