package chestclaim

import (
	"context"
	"slices"
	"sync"
	"time"
)

type claimKey struct{ world, chest, item, unit string }

type claim struct {
	amount  int
	renewed time.Time
}

type leaseKey struct{ world, chest string }

type lease struct {
	unit, visit string
	expires     time.Time
}

// Memory is the store for local runs and tests; it forgets everything on exit.
type Memory struct {
	mu     sync.Mutex
	claims map[claimKey]claim
	leases map[leaseKey]lease
	// watched is when each world was last tended.
	watched map[string]time.Time
}

var _ Store = (*Memory)(nil)

func NewMemory() *Memory {
	return &Memory{claims: map[claimKey]claim{}, leases: map[leaseKey]lease{}, watched: map[string]time.Time{}}
}

// resume forgives the time nobody was watching.
func (m *Memory) resume(world string, now time.Time) {
	watched, ok := m.watched[world]
	if ok && now.Sub(watched) <= MaxGap {
		return
	}
	if ok {
		for k, c := range m.claims {
			if k.world == world && Live(c.renewed, watched) {
				c.renewed = Resumed(c.renewed, watched, now)
				m.claims[k] = c
			}
		}
	}
	m.watched[world] = now
}

func (m *Memory) holdings(world, chest string, now time.Time) Holdings {
	h := Holdings{}
	for k, c := range m.claims {
		if k.world == world && k.chest == chest && Live(c.renewed, now) {
			if h[k.unit] == nil {
				h[k.unit] = map[string]int{}
			}
			h[k.unit][k.item] = c.amount
		}
	}
	return h
}

func (m *Memory) rows(world, unit string) (n int) {
	for k := range m.claims {
		if k.world == world && k.unit == unit {
			n++
		}
	}
	return n
}

func (m *Memory) Begin(_ context.Context, v Visit, now time.Time, gone []string) (Grant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resume(v.World, now)
	at := leaseKey{v.World, v.Chest.ID()}
	if l, ok := m.leases[at]; ok && l.unit != v.Unit && now.Before(l.expires) {
		return Grant{Busy: true}, nil
	}
	g := Grant{Visit: NewVisitID(), Floor: map[string]int{}}
	m.leases[at] = lease{v.Unit, g.Visit, now.Add(LeaseTTL)}
	for unit, items := range m.holdings(v.World, at.chest, now) {
		if unit == v.Unit || slices.Contains(gone, unit) {
			continue
		}
		for item, n := range items {
			g.Floor[item] += n
		}
	}
	return g, nil
}

func (m *Memory) End(_ context.Context, v Visit, now time.Time, gone []string, r Report) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resume(v.World, now)
	at := leaseKey{v.World, v.Chest.ID()}
	// Giving the lease up is what makes a report count once.
	if l, ok := m.leases[at]; !ok || l.unit != v.Unit || l.visit != r.Visit || !now.Before(l.expires) {
		return nil
	}
	delete(m.leases, at)
	h := m.holdings(v.World, at.chest, now)
	h.Settle(v.Unit, gone, r)
	var full error
	for unit, items := range h {
		for item, n := range items {
			k := claimKey{v.World, at.chest, item, unit}
			c, exists := m.claims[k]
			if n <= 0 {
				delete(m.claims, k)
				continue
			}
			if !exists && m.rows(v.World, unit) >= MaxUnitClaims {
				full = ErrFull
				continue
			}
			if unit == v.Unit {
				c.renewed = now
			}
			c.amount = n
			m.claims[k] = c
		}
	}
	return full
}

func (m *Memory) Declare(_ context.Context, world, unit string, now time.Time, keep map[string]int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resume(world, now)
	keep = Clean(keep)
	for k, c := range m.claims {
		if k.world != world || k.unit != unit || c.amount <= keep[k.item] {
			continue
		}
		if keep[k.item] == 0 {
			delete(m.claims, k)
			continue
		}
		c.amount = keep[k.item]
		m.claims[k] = c
	}
	return nil
}

func (m *Memory) Tend(_ context.Context, world string, now time.Time, seen, released []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resume(world, now)
	m.watched[world] = now
	for k, c := range m.claims {
		if k.world != world {
			continue
		}
		switch {
		case slices.Contains(released, k.unit) || !Live(c.renewed, now):
			delete(m.claims, k)
		case slices.Contains(seen, k.unit):
			c.renewed = now
			m.claims[k] = c
		}
	}
	for k, l := range m.leases {
		if k.world == world && (slices.Contains(released, l.unit) || !now.Before(l.expires)) {
			delete(m.leases, k)
		}
	}
	return nil
}
