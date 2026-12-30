package main

import (
	"context"
	"errors"
	"net/http"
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

// claimsEvery is how often claims are renewed for units that are about. It is
// far under how long an unrenewed claim lasts.
const claimsEvery = time.Minute

// claimStore holds the claims, nil until there is somewhere to keep them.
type claimStore struct {
	p atomic.Pointer[chestclaim.Store]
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

// mountClaims gives the unit routes the shared-chest pair.
func mountClaims(api *work.API, claims *claimStore, units roster.View, life *lifecycle.Tracker, log *logging.Logger) {
	h := &chestclaim.Handler{
		Store: claims.get,
		World: func(id string) (string, bool) {
			u, ok := units.Get(id)
			return u.World, ok
		},
		Gone: func(world string) []string {
			var out []string
			for _, u := range retiredUnits(life) {
				if u.World == world {
					out = append(out, u.ID)
				}
			}
			return out
		},
		Now: time.Now,
		Failed: func(unit string, err error) {
			log.Warn("chest_claim_failed", logging.Fields{"unit": unit, "error": err.Error()})
		},
	}
	api.HandleUnit("POST /v1/units/{id}/chest/begin", func(w http.ResponseWriter, r *http.Request, unit string) { h.Begin(w, r, unit) })
	api.HandleUnit("POST /v1/units/{id}/chest/end", func(w http.ResponseWriter, r *http.Request, unit string) { h.End(w, r, unit) })
}

// tendClaims renews the units that are about, frees the retired ones and drops
// what has expired. Nothing is swept after a failure, which would otherwise
// count against a unit that was about and could not be renewed.
func tendClaims(ctx context.Context, s chestclaim.Store, now time.Time, units, retired []unitSeen) error {
	for _, u := range units {
		if u.Online {
			if err := s.Renew(ctx, u.World, u.ID, now); err != nil {
				return err
			}
		}
	}
	for _, u := range retired {
		if err := s.Release(ctx, u.World, u.ID); err != nil {
			return err
		}
	}
	return s.Sweep(ctx, now)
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
			if err := tendClaims(ctx, s, now, seen, retiredUnits(life)); err != nil && !errors.Is(err, chestclaim.ErrOff) {
				// Once for as long as it stays the same.
				if m := err.Error(); m != last {
					last = m
					log.Warn("chest_claims_untended", logging.Fields{"error": m})
				}
			}
		}
	}
}
