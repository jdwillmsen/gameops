package events_test

import (
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
)

// The store exempts the kind by name, which the lifecycle owns.
func TestTheExemptedKindIsTheLifecycles(t *testing.T) {
	if events.KindLifecycle != lifecycle.Kind {
		t.Fatalf("exempted kind %q, lifecycle writes %q", events.KindLifecycle, lifecycle.Kind)
	}
}
