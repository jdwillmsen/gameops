package task

import (
	"testing"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

const gotoBody = `{"template":"goto","to":{"x":40,"y":64,"z":0}}`

// A goto waits behind other work, and the unit may leave the dimension its
// coordinates were given in before the walk begins.
func TestAQueuedGotoKeepsTheDimensionItWasAcceptedIn(t *testing.T) {
	end := belief.Snapshot{Spawned: true, Dimension: packet.DimensionEnd}
	for _, tc := range []struct {
		name     string
		accepted belief.Snapshot
		startsIn int32
		failed   bool
	}{
		{"in the world", end, packet.DimensionOverworld, true},
		// Where the sender meant is unknown, so the walk takes the dimension
		// it starts in.
		{"not in the world", belief.Snapshot{}, packet.DimensionEnd, false},
		{"dead", belief.Snapshot{Spawned: true, Dead: true, Dimension: packet.DimensionEnd}, packet.DimensionOverworld, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap := tc.accepted
			goTo, err := ParseTemplate([]byte(gotoBody))
			if err != nil {
				t.Fatal(err)
			}
			sk, err := Expand(goTo, unloadedWorld{}, func() belief.Snapshot { return snap })
			if err != nil {
				t.Fatal(err)
			}
			snap = belief.Snapshot{Spawned: true, Dimension: tc.startsIn}
			err = sk[0].Ready(snap)
			if failed := err != nil && ReasonCode(err.Error()) == ReasonDimensionChanged; failed != tc.failed {
				t.Fatalf("Ready: %v, want a dimension_changed failure: %v", err, tc.failed)
			}
		})
	}
}

// The same through the queue: the task ahead ends, then the goto starts.
func TestRunnerFailsAGotoQueuedInAnotherDimension(t *testing.T) {
	snap := belief.Snapshot{Spawned: true, Dimension: packet.DimensionEnd}
	self := func() belief.Snapshot { return snap }
	r := NewRunner(func(tpl Template) ([]skill.Skill, error) {
		if tpl.Template != gotoTemplate {
			return []skill.Skill{&fakeSkill{name: "work", steps: 1}}, nil
		}
		return Expand(tpl, unloadedWorld{}, self)
	}, &fakeAct{}, self, time.Minute, &captureLog{})
	if _, err := r.Submit(tpl()); err != nil {
		t.Fatal(err)
	}
	goTo, err := ParseTemplate([]byte(gotoBody))
	if err != nil {
		t.Fatal(err)
	}
	queued, err := r.Submit(goTo)
	if err != nil {
		t.Fatal(err)
	}
	r.step(t.Context())
	snap.Dimension = packet.DimensionOverworld
	for range 5 {
		r.step(t.Context())
	}
	if got := stateOf(t, r, queued.ID); got.State != Failed || got.ReasonCode != ReasonDimensionChanged {
		t.Fatalf("state %s, code %q; want failed for the dimension", got.State, got.ReasonCode)
	}
}
