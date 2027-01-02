package offboard

import (
	"context"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
)

// Declared is one unit as the registry lists it for retirement.
type Declared struct {
	ID, World       string
	Retire, Stopped bool
}

// Retiring reports a unit the registry still marks retire.
func (c *Controller) Retiring(id string) bool {
	if c.Declared == nil {
		return false
	}
	for _, u := range c.Declared() {
		if u.ID == id {
			return u.Retire
		}
	}
	return false
}

// held is why a retirement is not starting a drain, empty when it may.
func (c *Controller) held(u Declared) string {
	r, ok := c.Tracker.Get(u.ID)
	switch {
	case !ok || r.State == lifecycle.Retired:
		return "gone"
	case r.Draining() != nil || r.Parked:
		return "already"
	case u.Stopped:
		return "not deployed"
	case c.Reporting == nil || !c.Reporting(u.ID):
		return "not reporting"
	case !r.Capable(lifecycle.CapabilityDrain):
		return "cannot drain"
	case c.Fighting != nil && c.Fighting(u.ID):
		return "in a duel"
	}
	return ""
}

// retire starts a drain for each unit the declaration marked retire, once.
// A unit already draining, parked or gone is left as it is. One that is not
// deployed or not reporting is logged once and left, so a unit registered
// under one world and playing in another is never taken out unasked.
func (c *Controller) retire(ctx context.Context, now time.Time) {
	if c.Declared == nil {
		return
	}
	seen := map[string]bool{}
	for _, u := range c.Declared() {
		seen[u.ID] = true
		if !u.Retire {
			delete(c.heldLog, u.ID)
			continue
		}
		why := c.held(u)
		switch why {
		case "", "already", "gone":
			delete(c.heldLog, u.ID)
		default:
			c.logHeld(u.ID, why)
			continue
		}
		if why != "" {
			continue
		}
		if c.Chests != nil {
			chests, err := c.Chests(ctx, u.World)
			if err != nil || len(chests) == 0 {
				c.logHeld(u.ID, "no return chest")
				continue
			}
		}
		if err := c.Tracker.DrainDeclared(u.ID, now); err != nil {
			c.logHeld(u.ID, err.Error())
			continue
		}
		delete(c.heldLog, u.ID)
		if c.Log != nil {
			c.Log.Info("unit_retire_drain", logging.Fields{"unit": u.ID})
		}
		c.wake(u.ID)
	}
	for id := range c.heldLog {
		if !seen[id] {
			delete(c.heldLog, id)
		}
	}
}

func (c *Controller) logHeld(unit, why string) {
	if c.heldLog == nil {
		c.heldLog = map[string]string{}
	}
	if c.heldLog[unit] == why {
		return
	}
	c.heldLog[unit] = why
	if c.Log != nil {
		c.Log.Info("unit_retire_held", logging.Fields{"unit": unit, "reason": why})
	}
}

// released is the claims an offboarded unit no longer holds: camera sockets,
// alerts and the plot that follows its number.
func (c *Controller) released(now time.Time) {
	for _, r := range c.Tracker.List(true) {
		if !r.Parked && r.State != lifecycle.Retired {
			continue
		}
		if c.Cameras != nil {
			c.Cameras.Close(r.ID)
		}
		if c.Alerts != nil {
			c.Alerts(r.ID, now)
		}
		if c.Plots != nil {
			c.Plots.Vacate(r.ID, now)
		}
	}
	for _, r := range c.Tracker.List(false) {
		if r.Parked {
			continue
		}
		if c.Cameras != nil {
			c.Cameras.Open(r.ID)
		}
		if c.Plots != nil {
			c.Plots.Occupy(r.ID)
		}
	}
}

// CameraHub closes and reopens a unit's camera sockets.
type CameraHub interface {
	Close(unit string)
	Open(unit string)
}
