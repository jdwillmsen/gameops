package offboard

import (
	"context"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

func retireRig(t *testing.T) (*rig, work.Item) {
	t.Helper()
	r := newRig(t)
	if _, err := r.c.Tracker.Hello("u1", "s1", lifecycle.PhaseReady, "",
		lifecycle.Facts{Capabilities: []string{lifecycle.CapabilityDrain}}, r.now); err != nil {
		t.Fatal(err)
	}
	running := r.queue(`{"template":"goto"}`)
	r.take()
	r.keepRetire()
	return r, running
}

func (r *rig) keepRetire() {
	r.c.Declared = func() []Declared {
		return []Declared{{ID: "u1", World: "w", Retire: true}}
	}
	r.c.Reporting = func(string) bool { return true }
}

func TestRetireStartsADrain(t *testing.T) {
	r, _ := retireRig(t)
	r.step()
	r.want(lifecycle.Draining, lifecycle.SignalDrain)
	rec, _ := r.c.Tracker.Get("u1")
	if d := rec.Draining(); d == nil || d.Reason != lifecycle.ReasonDeclaredRetire {
		t.Fatalf("drain = %+v", rec.Draining())
	}
}

func TestRetireDrainIsIdempotentAcrossRestartAndReload(t *testing.T) {
	r, running := retireRig(t)
	r.step()
	r.want(lifecycle.Draining, lifecycle.SignalDrain)
	first, _ := r.c.Tracker.Get("u1")
	at := first.Draining().At

	r.step()
	r.restart()
	r.keepRetire()
	if _, err := r.c.Tracker.Hello("u1", "s1", lifecycle.PhaseReady, "",
		lifecycle.Facts{Capabilities: []string{lifecycle.CapabilityDrain}}, r.now); err != nil {
		t.Fatal(err)
	}
	r.step()
	rec, _ := r.c.Tracker.Get("u1")
	if rec.Draining() == nil || !rec.Draining().At.Equal(at) {
		t.Fatalf("second drain after restart: %+v", rec.Draining())
	}

	r.report(running, work.Done)
	r.step()
	r.returnRun(work.Done, true)
	r.c.Tracker.Beat("u1", "s1", lifecycle.PhaseParked, "", r.now)
	r.step()
	if rec, _ := r.c.Tracker.Get("u1"); rec.Draining() == nil || !rec.Parked {
		t.Fatal("parked unit lost its drain")
	}
	parked, _ := r.c.Tracker.Get("u1")
	r.step()
	if rec, _ := r.c.Tracker.Get("u1"); rec.Draining() == nil || !rec.Draining().At.Equal(parked.Draining().At) {
		t.Fatalf("parked unit drained again: %+v", rec.Draining())
	}
}

func TestRetireDoesNotDrainAUnitThatIsNotReporting(t *testing.T) {
	r, _ := retireRig(t)
	r.c.Reporting = func(string) bool { return false }
	r.step()
	r.want(lifecycle.Ready, lifecycle.SignalOff)
}

func TestRetireDoesNotDrainAStoppedUnit(t *testing.T) {
	r, _ := retireRig(t)
	r.c.Declared = func() []Declared {
		return []Declared{{ID: "u1", World: "w", Retire: true, Stopped: true}}
	}
	r.step()
	r.want(lifecycle.Ready, lifecycle.SignalOff)
}

func TestDroppingRetireBeforeTheDrainStartsCancelsNothing(t *testing.T) {
	r := newRig(t)
	if _, err := r.c.Tracker.Hello("u1", "s1", lifecycle.PhaseReady, "",
		lifecycle.Facts{Capabilities: []string{lifecycle.CapabilityDrain}}, r.now); err != nil {
		t.Fatal(err)
	}
	queued := r.queue(`{"template":"haul"}`)
	r.c.Declared = func() []Declared {
		return []Declared{{ID: "u1", World: "w", Retire: false}}
	}
	r.c.Reporting = func(string) bool { return true }
	r.step()
	r.want(lifecycle.Ready, lifecycle.SignalOff)
	if it, _ := r.store.Get(context.Background(), queued.ID); it.State == work.Cancelled {
		t.Fatal("queued work was cancelled")
	}
}

func parkRetired(t *testing.T, r *rig, running work.Item) {
	t.Helper()
	r.step()
	r.report(running, work.Done)
	r.step()
	r.returnRun(work.Done, true)
	r.c.Tracker.Beat("u1", "s1", lifecycle.PhaseParked, "", r.now)
	r.step()
}

func TestAParkedRetiredUnitClosesItsCameraSockets(t *testing.T) {
	r, running := retireRig(t)
	cams := &hub{}
	r.c.Cameras = cams
	parkRetired(t, r, running)
	if !cams.closed["u1"] {
		t.Error("camera sockets still open")
	}
}

func TestAParkedRetiredUnitResolvesItsAlertsAsRetired(t *testing.T) {
	r, running := retireRig(t)
	alerts := map[string]string{}
	r.c.Alerts = func(unit string, _ time.Time) { alerts[unit] = "retired" }
	parkRetired(t, r, running)
	if alerts["u1"] != "retired" {
		t.Errorf("alerts = %v", alerts)
	}
}

func TestAParkedRetiredUnitRecordsItsPlotVacant(t *testing.T) {
	r, running := retireRig(t)
	r.c.Plots = &Plots{}
	parkRetired(t, r, running)
	if !r.c.Plots.Vacant("u1") {
		t.Error("plot not vacant")
	}
}

func TestUnparkHoldsTheCameraAndPlotAgainWithoutASecondReturn(t *testing.T) {
	r := newRig(t)
	if _, err := r.c.Tracker.Hello("u1", "s1", lifecycle.PhaseReady, "",
		lifecycle.Facts{Capabilities: []string{lifecycle.CapabilityDrain}}, r.now); err != nil {
		t.Fatal(err)
	}
	cams := &hub{}
	alerts := 0
	r.c.Cameras = cams
	r.c.Plots = &Plots{}
	r.c.Alerts = func(string, time.Time) { alerts++ }
	r.drain()
	r.step()
	r.returnRun(work.Done, true)
	r.c.Tracker.Beat("u1", "s1", lifecycle.PhaseParked, "", r.now)
	r.step()
	if !cams.closed["u1"] || !r.c.Plots.Vacant("u1") || alerts == 0 {
		t.Fatalf("parked claims: cameras %v vacant %v alerts %d", cams.closed["u1"], r.c.Plots.Vacant("u1"), alerts)
	}
	resolved := alerts
	if err := r.c.Tracker.Unpark("u1", r.now); err != nil {
		t.Fatal(err)
	}
	r.step()
	if cams.closed["u1"] {
		t.Error("camera sockets still closed")
	}
	if r.c.Plots.Vacant("u1") {
		t.Error("plot still vacant")
	}
	if alerts != resolved {
		t.Errorf("alerts resolved again: %d", alerts)
	}
	if open, _ := r.store.Open(context.Background(), "u1"); len(open) != 0 {
		t.Fatalf("open work after unpark: %d", len(open))
	}
	r.want(lifecycle.Provisioning, lifecycle.SignalOff)
	r.restart()
	r.c.Cameras, r.c.Plots = cams, &Plots{}
	r.step()
	r.want(lifecycle.Provisioning, lifecycle.SignalOff)
	if open, _ := r.store.Open(context.Background(), "u1"); len(open) != 0 {
		t.Fatalf("return queued after restart: %d", len(open))
	}
}

type hub struct{ closed map[string]bool }

func (h *hub) Close(unit string) {
	if h.closed == nil {
		h.closed = map[string]bool{}
	}
	h.closed[unit] = true
}
func (h *hub) Open(unit string) {
	if h.closed != nil {
		delete(h.closed, unit)
	}
}
