package main

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/telemetry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

// claimsEvery is how often claims are tended. It is well under both the lag a
// claim is allowed and the silence that counts as not watching.
const claimsEvery = 10 * time.Second

// claimStore holds the claims, nil until there is somewhere to keep them.
type claimStore struct {
	p atomic.Pointer[chestclaim.Store]

	mu sync.Mutex
	// unshared is the units whose last hello to this process did not say
	// they leave others' stock alone. History is not asked: it may have been
	// written by a crew-control that dropped what it did not know.
	unshared map[string]bool
}

// said records a unit's hello.
func (c *claimStore) said(unit string, capabilities []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.unshared == nil {
		c.unshared = map[string]bool{}
	}
	c.unshared[unit] = !slices.Contains(capabilities, chestclaim.Capability)
}

// released is the units of the roster that no longer share chests, whose
// claims they could neither use nor give up.
func (c *claimStore) released(units []roster.Unit) []unitSeen {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []unitSeen
	for _, u := range units {
		if c.unshared[u.ID] {
			out = append(out, unitSeen{World: u.World, ID: u.ID})
		}
	}
	return out
}

func (c *claimStore) set(s chestclaim.Store) { c.p.Store(&s) }

func (c *claimStore) get() chestclaim.Store {
	if s := c.p.Load(); s != nil {
		return *s
	}
	return nil
}

type unitSeen struct {
	World, ID string
	Online    bool
}

func retiredUnits(life *lifecycle.Tracker) []unitSeen {
	var out []unitSeen
	for _, r := range life.List(true) {
		if r.State == lifecycle.Retired {
			out = append(out, unitSeen{World: r.World, ID: r.ID})
		}
	}
	return out
}

// mountClaims gives the unit routes those of shared chests.
func mountClaims(api *work.API, claims *claimStore, units roster.View, life *lifecycle.Tracker, log *logging.Logger) {
	h := &chestclaim.Handler{
		Store: claims.get,
		World: func(id string) (string, bool) {
			u, ok := units.Get(id)
			return u.World, ok
		},
		Gone: func(world string) []string {
			var out []string
			for _, u := range append(retiredUnits(life), claims.released(units.Units())...) {
				if u.World == world {
					out = append(out, u.ID)
				}
			}
			return out
		},
		Now: time.Now,
		Failed: func(unit string, err error) {
			event := "chest_claim_failed"
			if errors.Is(err, chestclaim.ErrFull) {
				event = "chest_claim_bound_reached"
			}
			log.Warn(event, logging.Fields{"unit": unit, "error": err.Error()})
		},
	}
	api.HandleUnitMarked("POST /v1/units/{id}/chest/begin", h.Begin)
	api.HandleUnitMarked("POST /v1/units/{id}/chest/end", h.End)
	api.HandleUnitMarked("POST /v1/units/{id}/chest/keep", h.Keep)
}

// tendClaims tends each world's claims: the units about are renewed, and the
// released ones freed. A world that fails is left as it was, to be counted as
// unwatched, and does not stop the others.
func tendClaims(ctx context.Context, s chestclaim.Store, now time.Time, units, released []unitSeen) error {
	seen, free := map[string][]string{}, map[string][]string{}
	for _, u := range units {
		if u.Online {
			seen[u.World] = append(seen[u.World], u.ID)
		} else if _, ok := seen[u.World]; !ok {
			seen[u.World] = nil
		}
	}
	for _, u := range released {
		free[u.World] = append(free[u.World], u.ID)
		if _, ok := seen[u.World]; !ok {
			seen[u.World] = nil
		}
	}
	var errs []error
	for _, world := range slices.Sorted(maps.Keys(seen)) {
		if err := s.Tend(ctx, world, now, seen[world], free[world]); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func runClaims(ctx context.Context, claims *claimStore, units *registry.Registry, life *lifecycle.Tracker, poller *telemetry.Poller, log *logging.Logger) {
	tick := time.NewTicker(claimsEvery)
	defer tick.Stop()
	var last string
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			s := claims.get()
			if s == nil {
				continue
			}
			online := onlineUnits(poller)
			var seen []unitSeen
			for _, u := range units.Snapshot().Roster.Units() {
				seen = append(seen, unitSeen{World: u.World, ID: u.ID, Online: online[u.ID]})
			}
			released := append(retiredUnits(life), claims.released(units.Snapshot().Roster.Units())...)
			if err := tendClaims(ctx, s, now, seen, released); err != nil && !errors.Is(err, chestclaim.ErrOff) {
				// Once for as long as it stays the same.
				if m := err.Error(); m != last {
					last = m
					log.Warn("chest_claims_untended", logging.Fields{"error": m})
				}
			}
		}
	}
}
