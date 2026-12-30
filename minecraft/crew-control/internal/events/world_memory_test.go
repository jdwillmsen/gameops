package events

import (
	"context"
	"testing"
	"time"
)

func TestMemoryFiltersByTheWorldAnEventWasStoredIn(t *testing.T) {
	m := NewMemory()
	world := "alpha"
	m.WorldOf = func(string) string { return world }
	add := func() {
		if err := m.Append(context.Background(), []Event{{Unit: "crew-01", Kind: "online", Severity: SevInfo, At: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	add()
	world = "beta"
	add()
	p, err := m.Query(context.Background(), Query{World: "alpha"})
	if err != nil || len(p.Events) != 1 || p.Events[0].ID != 1 {
		t.Fatalf("%v %+v", err, p.Events)
	}
}
