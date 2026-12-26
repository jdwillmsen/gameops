package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/drain"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
)

// The wire format crew-control answers a poll with. crew-control's own tests
// hold it to the same header and values.
func TestAPollAnswerSaysWhetherTheUnitIsDraining(t *testing.T) {
	var (
		status int
		value  string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if value != "" {
			w.Header().Set("X-Crew-Drain", value)
		}
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(`{"id":"11111111-1111-4111-8111-111111111111","kind":"task","template":{}}`))
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	sw := drain.Open("", nil)
	c := New(base, unit, token, &stubRunner{}, &capLog{})
	c.Drain(sw)

	for _, step := range []struct {
		status int
		value  string
		want   string
	}{
		{http.StatusNoContent, "", ""},
		{http.StatusNoContent, "drain", drain.PhaseDraining},
		// A controller still reading its records, and an error page, say nothing.
		{http.StatusNoContent, "unknown", drain.PhaseDraining},
		{http.StatusBadGateway, "", drain.PhaseDraining},
		{http.StatusOK, "leave", drain.PhaseParked},
		{http.StatusServiceUnavailable, "off", drain.PhaseParked},
		// A controller that predates draining sends no header: in service.
		{http.StatusNoContent, "", ""},
		{http.StatusOK, "drain", drain.PhaseDraining},
		{http.StatusNoContent, "off", ""},
	} {
		status, value = step.status, step.value
		_, _ = c.poll(context.Background(), "")
		if got := sw.Phase(); got != step.want {
			t.Errorf("after %d %q: phase %q, want %q", step.status, step.value, got, step.want)
		}
	}
}

func leaveItem(id string) workItem {
	item := workItem{ID: id, Kind: "command"}
	item.Command = &struct {
		Name string `json:"name"`
		Task string `json:"task"`
	}{Name: "leave"}
	return item
}

func TestALeaveCommandParksTheUnitAndIsAcknowledged(t *testing.T) {
	sw := drain.Open("", nil)
	c := New(&url.URL{}, unit, token, &stubRunner{}, &capLog{})
	c.Drain(sw)
	const id = "22222222-2222-4222-8222-222222222222"
	c.handle(leaveItem(id))
	if !sw.Parked() {
		t.Fatal("not parked")
	}
	if ev := c.pending[id]; ev.State != task.Done {
		t.Errorf("reported %+v, want done", ev)
	}
	// Redelivered after the controller took the unit back, it must not park it
	// again.
	sw.Apply(drain.Off)
	c.handle(leaveItem(id))
	if sw.Parked() {
		t.Error("a redelivered leave parked the unit")
	}
}

func TestADrainStopsTheStandingPlanAndAParkedUnitSaysSo(t *testing.T) {
	sw := drain.Open("", nil)
	l := NewLifecycle(Identity{})
	l.Drain(sw)
	l.Spawned(Facts{})
	l.setOpen(true)
	if !l.PlanAllowed() {
		t.Fatal("a unit in service must be let work")
	}
	sw.Apply(drain.Drain)
	if l.PlanAllowed() {
		t.Error("a draining unit may start standing work")
	}
	sw.Apply(drain.Leave)
	if phase, _, _ := l.snapshot(); phase != phaseKitting {
		t.Errorf("phase %q while still in the world", phase)
	}
	l.Left()
	if phase, _, _ := l.snapshot(); phase != "parked" {
		t.Errorf("phase %q, want parked", phase)
	}
	sw.Apply(drain.Off)
	if phase, _, _ := l.snapshot(); phase != phaseJoining {
		t.Errorf("phase %q, want joining", phase)
	}
}

// Its kit visit is over and failed, or never to be made, and it must still be
// handed the task that empties it.
func TestADrainingUnitIsReadyWithoutItsKit(t *testing.T) {
	sw := drain.Open("", nil)
	l := NewLifecycle(Identity{})
	l.Drain(sw)
	l.Spawned(Facts{})
	if phase, _, _ := l.snapshot(); phase != phaseKitting {
		t.Fatalf("phase %q, want kitting", phase)
	}
	sw.Apply(drain.Drain)
	if phase, _, _ := l.snapshot(); phase != phaseReady {
		t.Errorf("phase %q, want ready", phase)
	}
	sw.Apply(drain.Off)
	if phase, _, _ := l.snapshot(); phase != phaseKitting {
		t.Errorf("phase %q after an undrain, want kitting", phase)
	}
}
