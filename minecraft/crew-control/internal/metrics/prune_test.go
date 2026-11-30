package metrics

import (
	"errors"
	"testing"
)

// pruneValue reads one table's series; the shared helpers add a world label
// these series do not have. ok is false when the series is absent.
func pruneValue(t *testing.T, f *Fleet, name, table string) (v float64, ok bool) {
	t.Helper()
	mf := families(t, f)[name]
	for _, m := range mf.GetMetric() {
		if labelsOf(m)["table"] != table {
			continue
		}
		if m.Counter != nil {
			return m.Counter.GetValue(), true
		}
		return m.Gauge.GetValue(), true
	}
	return 0, false
}

func TestPruneOutcomesAreCountedAndFlagged(t *testing.T) {
	f := worldsFleet()
	f.PruneFinished(PruneEvent, 1, nil) // before WatchPrune: ignored, no panic
	f.WatchPrune()
	get := func(name string) (float64, bool) { return pruneValue(t, f, name, PruneEvent) }
	if v, ok := get("crew_prune_failures_total"); !ok || v != 0 {
		t.Fatalf("failures start at %v (present %v), want an explicit 0", v, ok)
	}
	if _, ok := get("crew_prune_last_run_ok"); ok {
		t.Fatal("last_run_ok present before any pass")
	}
	f.PruneFinished(PruneEvent, 40, errors.New("context deadline exceeded"))
	if v, _ := get("crew_prune_rows_total"); v != 40 {
		t.Errorf("rows = %v, want the partial 40", v)
	}
	if v, _ := get("crew_prune_failures_total"); v != 1 {
		t.Errorf("failures = %v, want 1", v)
	}
	if v, ok := get("crew_prune_last_run_ok"); !ok || v != 0 {
		t.Errorf("last_run_ok = %v (present %v) after a failure, want 0", v, ok)
	}
	if _, ok := get("crew_prune_last_success_timestamp_seconds"); ok {
		t.Error("a failed pass set the success timestamp")
	}
	f.PruneFinished(PruneEvent, 4267, nil)
	if v, _ := get("crew_prune_last_run_ok"); v != 1 {
		t.Errorf("last_run_ok = %v after a clean pass, want 1", v)
	}
	if v, _ := get("crew_prune_last_success_timestamp_seconds"); v <= 0 {
		t.Errorf("last success = %v, want a timestamp", v)
	}
	f.PruneFinished("elsewhere", 1, nil)
	if n := len(families(t, f)["crew_prune_rows_total"].Metric); n != len(PruneTables) {
		t.Errorf("%d prune series, want %d", n, len(PruneTables))
	}
}
