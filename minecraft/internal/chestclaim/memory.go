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
	unit    string
	expires time.Time
}

// Memory is the store for local runs and tests; it forgets everything on exit.
type Memory struct {
	mu     sync.Mutex
	claims map[claimKey]claim
	leases map[leaseKey]lease
}

var _ Store = (*Memory)(nil)

func NewMemory() *Memory {
	return &Memory{claims: map[claimKey]claim{}, leases: map[leaseKey]lease{}}
}

func (m *Memory) Begin(_ context.Context, v Visit, now time.Time, gone []string) (map[string]int, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	at := leaseKey{v.World, v.Chest.ID()}
	if l, ok := m.leases[at]; ok && l.unit != v.Unit && now.Before(l.expires) {
		return nil, true, nil
	}
	m.leases[at] = lease{v.Unit, now.Add(LeaseTTL)}
	floor := map[string]int{}
	for k, c := range m.claims {
		if k.world == v.World && k.chest == at.chest && k.unit != v.Unit &&
			!slices.Contains(gone, k.unit) && Live(c.renewed, now) {
			floor[k.item] += c.amount
		}
	}
	return floor, false, nil
}

func (m *Memory) End(_ context.Context, v Visit, now time.Time, d Delta) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	chest := v.Chest.ID()
	keep := Clean(d.Keep)
	for item, n := range Clean(d.Stored) {
		if keep[item] == 0 {
			continue
		}
		k := claimKey{v.World, chest, item, v.Unit}
		held := 0
		if c, ok := m.claims[k]; ok && Live(c.renewed, now) {
			held = c.amount
		}
		m.claims[k] = claim{min(keep[item], held+n), now}
	}
	for item, n := range Clean(d.Taken) {
		k := claimKey{v.World, chest, item, v.Unit}
		c, ok := m.claims[k]
		if !ok || !Live(c.renewed, now) {
			continue
		}
		if c.amount <= n {
			delete(m.claims, k)
			continue
		}
		m.claims[k] = claim{c.amount - n, now}
	}
	at := leaseKey{v.World, chest}
	if m.leases[at].unit == v.Unit {
		delete(m.leases, at)
	}
	return nil
}

func (m *Memory) Renew(_ context.Context, world, unit string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, c := range m.claims {
		if k.world == world && k.unit == unit && Live(c.renewed, now) {
			c.renewed = now
			m.claims[k] = c
		}
	}
	return nil
}

func (m *Memory) Release(_ context.Context, world, unit string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.claims {
		if k.world == world && k.unit == unit {
			delete(m.claims, k)
		}
	}
	for k, l := range m.leases {
		if k.world == world && l.unit == unit {
			delete(m.leases, k)
		}
	}
	return nil
}

func (m *Memory) Sweep(_ context.Context, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, c := range m.claims {
		if !Live(c.renewed, now) {
			delete(m.claims, k)
		}
	}
	for k, l := range m.leases {
		if !now.Before(l.expires) {
			delete(m.leases, k)
		}
	}
	return nil
}
