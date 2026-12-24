package arena

import (
	"context"
	"errors"
	"fmt"
)

// DefaultSeriesKits is what the lab's unit-kit pack keeps on the vanguard,
// striker and ranger. It puts that back over any lesser kit within seconds, so
// no other default would last a wave.
var DefaultSeriesKits = []string{"vanguard/t5", "duelist/t5", "ranger/t5"}

// SeriesRun is one run of a series as it is reported.
type SeriesRun struct {
	Run int `json:"run"`
	Result
	// Failed says why the run does not count as a clear with a full record.
	Failed string `json:"failed,omitempty"`
}

// RunSeries runs a fresh director the given number of times. It stops after two
// failures in a row, and at once when a warrior is without its kit, and
// returns an error if any run failed.
func RunSeries(runs int, director func() (*Director, error), report func(SeriesRun)) error {
	failed, inARow := 0, 0
	for i := 1; i <= runs; i++ {
		d, err := director()
		if err != nil {
			return err
		}
		if d.Units == nil || len(d.WarriorKits) == 0 {
			return fmt.Errorf("arena: a series needs warrior kits and the units' state url")
		}
		result, err := d.Run()
		rec := SeriesRun{Run: i, Result: result}
		switch {
		case errors.Is(err, ErrKitMissing):
			return fmt.Errorf("arena: run %d not started: %w", i, err)
		case err != nil:
			rec.Failed = err.Error()
		case result.WavesCleared != result.WavesTotal:
			rec.Failed = "ended " + result.Outcome
		case result.DeathsSource != "units":
			rec.Failed = "no complete death count from the units"
		}
		report(rec)
		if errors.Is(err, context.Canceled) {
			return fmt.Errorf("arena: series interrupted at run %d: %w", i, err)
		}
		if rec.Failed == "" {
			inARow = 0
			continue
		}
		failed++
		if inARow++; inARow >= 2 {
			return fmt.Errorf("arena: series stopped after two failed runs in a row, at run %d", i)
		}
	}
	if failed > 0 {
		return fmt.Errorf("arena: %d of %d runs failed", failed, runs)
	}
	return nil
}
