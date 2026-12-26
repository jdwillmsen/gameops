// Package offboard moves each draining unit on: it ends the work the unit
// holds, has it return what it carries and lets it leave. All it remembers is
// in the lifecycle record and the work queue, so every step can be taken again
// after a restart of either side.
package offboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
)

const (
	// DrainTimeout is how long a unit's current task may run on. It is under
	// the unit's own task timeout.
	DrainTimeout = 10 * time.Minute

	// Operator is who the queue records as having asked for the return.
	Operator = "lifecycle"

	template = "return_inventory"
	// The unit takes no more chests than this.
	maxChests = 8
)

// Chest is a block of the world's return place.
type Chest struct {
	X int `json:"x"`
	Y int `json:"y"`
	Z int `json:"z"`
}

// Holding is a unit's own report of what it has on it.
type Holding struct {
	At time.Time
	// Empty is true only of a unit that is in the world, has been sent its
	// inventory and holds, wears and carries in the offhand nothing.
	Empty bool
	// Known says the unit was in the world with its inventory sent.
	Known bool
}

// Controller takes the steps. Run it from one goroutine.
type Controller struct {
	Tracker *lifecycle.Tracker
	Work    work.Store
	Chests  func(ctx context.Context, world string) ([]Chest, error)
	Holding func(unit string) (Holding, bool)
	// Release gives up what else a unit holds, its squad place and job
	// steps. It is called again until the unit has left.
	Release func(ctx context.Context, unit string) error
	// Wake ends the unit's held poll, so what was queued goes out at once.
	Wake    func(unit string)
	Timeout time.Duration

	// ended is when each unit's return was first seen to have finished, which
	// an inventory report has to be newer than.
	ended map[string]time.Time
}

// Step takes one step for every draining unit. One unit's failure does not
// hold up another.
func (c *Controller) Step(ctx context.Context, now time.Time) error {
	if c.ended == nil {
		c.ended = map[string]time.Time{}
	}
	var errs []error
	for _, r := range c.Tracker.List(false) {
		d := r.Draining()
		if d == nil || r.State != lifecycle.Draining && r.State != lifecycle.Offboarding || r.Parked {
			continue
		}
		var err error
		if c.Release != nil {
			err = c.Release(ctx, r.ID)
		}
		if r.State == lifecycle.Draining {
			err = errors.Join(err, c.finishWork(ctx, r.ID, d, now))
		} else if !d.Returned && d.AbandonedBy == "" {
			err = errors.Join(err, c.returnItems(ctx, r, d, now))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.ID, err))
		}
	}
	return errors.Join(errs...)
}

// Units marks draining units as gone to the job scheduler, which then hands
// their queued steps to others without counting an attempt, and picks them for
// no new ones.
func (c *Controller) Units(statuses []ledger.UnitStatus) []ledger.UnitStatus {
	for i := range statuses {
		if r, ok := c.Tracker.Get(statuses[i].ID); ok && r.Draining() != nil {
			statuses[i].Online = false
		}
	}
	return statuses
}

// cancelQueued ends the tasks the unit has not taken and returns those it has.
// A queued job step is left for the scheduler to take back, and counts as held
// until it has.
func (c *Controller) cancelQueued(ctx context.Context, unit string, keep func(work.Item) bool) ([]work.Item, error) {
	open, err := c.Work.Open(ctx, unit)
	if err != nil {
		return nil, err
	}
	var held []work.Item
	for _, it := range open {
		if it.Kind != work.KindTask || keep(it) {
			continue
		}
		if it.JobID != nil && it.State == work.Queued {
			held = append(held, it)
			continue
		}
		now, cancelled, err := c.Work.CancelQueued(ctx, unit, it.ID, "unit_draining")
		if err != nil {
			return nil, err
		}
		if !cancelled && (now.State == work.Delivered || now.State == work.Running) {
			held = append(held, now)
		}
	}
	return held, nil
}

func (c *Controller) finishWork(ctx context.Context, unit string, d *lifecycle.Drain, now time.Time) error {
	held, err := c.cancelQueued(ctx, unit, func(work.Item) bool { return false })
	if err != nil {
		return err
	}
	if len(held) == 0 {
		return c.Tracker.Offboard(unit, now)
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DrainTimeout
	}
	if now.Sub(d.At) < timeout {
		return nil
	}
	for _, it := range held {
		_, cmd, err := c.Work.CancelTask(ctx, unit, it.ID, Operator)
		if err != nil {
			return err
		}
		if cmd != nil {
			c.wake(unit)
		}
	}
	return nil
}

func (c *Controller) returnItems(ctx context.Context, r lifecycle.Record, d *lifecycle.Drain, now time.Time) error {
	held, err := c.cancelQueued(ctx, r.ID, func(it work.Item) bool { return isReturn(it) })
	if err != nil || len(held) > 0 {
		return err
	}
	if d.Task == "" {
		return c.queueReturn(ctx, r, now)
	}
	id, err := uuid.Parse(d.Task)
	if err != nil {
		return c.Tracker.ReturnFinished(r.ID, d.Task, false, now)
	}
	it, err := c.Work.Get(ctx, id)
	// One pruned from the queue finished long ago; the inventory still says
	// how it went.
	if err != nil && !errors.Is(err, work.ErrNotFound) {
		return err
	}
	if err == nil && (it.State == work.Queued || it.State == work.Delivered || it.State == work.Running) {
		delete(c.ended, r.ID)
		return nil
	}
	seen, ok := c.ended[r.ID]
	if !ok {
		c.ended[r.ID] = now
		return nil
	}
	h, ok := c.Holding(r.ID)
	if !ok || !h.Known || !h.At.After(seen) {
		return nil
	}
	delete(c.ended, r.ID)
	return c.Tracker.ReturnFinished(r.ID, d.Task, h.Empty, now)
}

// queueReturn adopts a return already open, which a restart between queueing
// it and recording it leaves behind, and queues one otherwise.
func (c *Controller) queueReturn(ctx context.Context, r lifecycle.Record, now time.Time) error {
	open, err := c.Work.Open(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, it := range open {
		if isReturn(it) {
			return c.Tracker.ReturnQueued(r.ID, it.ID.String(), now)
		}
	}
	chests, err := c.Chests(ctx, r.World)
	if err != nil {
		return fmt.Errorf("return place: %w", err)
	}
	if len(chests) == 0 {
		return errors.New("world has no return chest")
	}
	body, err := json.Marshal(struct {
		Template string  `json:"template"`
		Chests   []Chest `json:"chests"`
	}{template, chests[:min(len(chests), maxChests)]})
	if err != nil {
		return err
	}
	it, err := c.Work.Enqueue(ctx, r.ID, work.KindTask, body, Operator)
	if err != nil {
		return err
	}
	c.wake(r.ID)
	return c.Tracker.ReturnQueued(r.ID, it.ID.String(), now)
}

func (c *Controller) wake(unit string) {
	if c.Wake != nil {
		c.Wake(unit)
	}
}

func isReturn(it work.Item) bool {
	var b struct {
		Template string `json:"template"`
	}
	return it.Kind == work.KindTask && json.Unmarshal(it.Body, &b) == nil && b.Template == template
}
