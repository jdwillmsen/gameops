// Package prune runs a chunked retention delete that survives a slow table.
//
// A DELETE on a table with many indexes costs far more per row than the
// insert path, so a fixed short statement timeout fails exactly when there is
// the most to delete. Run gives each chunk room, halves the chunk when one
// still times out, and bounds the whole pass so a sick database cannot hold
// the loop forever.
package prune

import (
	"context"
	"errors"
	"time"
)

// Limits sizes a pass. The zero value of a field means its default.
type Limits struct {
	// Chunk is the rows one delete may take at first.
	Chunk int
	// MinChunk is the smallest chunk worth retrying with.
	MinChunk int
	// Timeout bounds one delete statement.
	Timeout time.Duration
	// Budget bounds the whole pass.
	Budget time.Duration
}

// Defaults are sized from the 2026-11-29 failure: 5,000 rows of a 3M-row,
// nine-index table did not finish in 5 s.
const (
	DefaultChunk    = 5000
	DefaultMinChunk = 250
	DefaultTimeout  = 60 * time.Second
	DefaultBudget   = 15 * time.Minute
)

func (l Limits) withDefaults() Limits {
	if l.Chunk <= 0 {
		l.Chunk = DefaultChunk
	}
	if l.MinChunk <= 0 {
		l.MinChunk = DefaultMinChunk
	}
	if l.MinChunk > l.Chunk {
		l.MinChunk = l.Chunk
	}
	if l.Timeout <= 0 {
		l.Timeout = DefaultTimeout
	}
	if l.Budget <= 0 {
		l.Budget = DefaultBudget
	}
	return l
}

// Observer is told how a pass for a table ended: how many rows it removed and
// the error that stopped it, nil when it finished. A nil Observer is ignored.
type Observer func(table string, rows int, err error)

// Report forwards to o when it is set.
func (o Observer) Report(table string, rows int, err error) {
	if o != nil {
		o(table, rows, err)
	}
}

// Run calls del repeatedly until a call removes fewer rows than it was asked
// for, the budget runs out or ctx ends. del gets a context that expires after
// the per-chunk timeout and the row limit for that call. A chunk that times
// out is retried at half the size, down to MinChunk; a chunk that fails
// otherwise, or times out at the minimum, ends the pass. It returns the rows
// removed so far with any error, so a partial pass is still counted.
func Run(ctx context.Context, l Limits, del func(ctx context.Context, limit int) (int, error)) (int, error) {
	l = l.withDefaults()
	ctx, cancel := context.WithTimeout(ctx, l.Budget)
	defer cancel()
	total, chunk := 0, l.Chunk
	// A client-side timeout does not stop the server's statement at once: it
	// can finish its deletes after the retry started, leaving the retry with
	// nothing to do. An empty result right after a timeout therefore proves
	// nothing, and one more call must confirm it.
	afterTimeout := false
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		cctx, ccancel := context.WithTimeout(ctx, l.Timeout)
		n, err := del(cctx, chunk)
		timedOut := cctx.Err() != nil
		ccancel()
		total += n
		switch {
		case err == nil:
			if n < chunk && !(n == 0 && afterTimeout) {
				return total, nil
			}
			afterTimeout = false
			// Grow back after a transient stall, so one slow call does not
			// shrink the rest of the pass.
			if n == chunk {
				chunk = min(chunk*2, l.Chunk)
			}
		case ctx.Err() == nil && timedOut && errors.Is(err, context.DeadlineExceeded) && chunk > l.MinChunk:
			chunk = max(chunk/2, l.MinChunk)
			afterTimeout = true
		default:
			return total, err
		}
	}
}
