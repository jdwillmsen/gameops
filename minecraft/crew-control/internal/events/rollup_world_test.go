package events

import (
	"strings"
	"testing"
	"time"
)

// A roll-up with no world would be read as the unit's current one, carrying
// work done in a private world out with a unit that moved.
func TestARollupKeepsTheWorldItsTasksWereIn(t *testing.T) {
	c := NewCollapser()
	at := time.Date(2026, 10, 20, 12, 0, 1, 0, time.UTC)
	hint := Hint{Template: "haul", Took: time.Second}
	done := func(world string, after time.Duration) []Event {
		return c.Push(Event{Unit: "crew-01", At: at.Add(after), Kind: "task_done", Payload: []byte(`{"world":"` + world + `"}`)}, hint)
	}
	out := done("beta", 0)
	out = append(out, done("alpha", time.Second)...)
	out = append(out, c.Flush()...)
	if len(out) != 2 || !strings.Contains(string(out[0].Payload), `"world":"beta"`) || !strings.Contains(string(out[1].Payload), `"world":"alpha"`) {
		for _, e := range out {
			t.Errorf("%s", e.Payload)
		}
		t.Fatalf("%d roll-ups", len(out))
	}
}
