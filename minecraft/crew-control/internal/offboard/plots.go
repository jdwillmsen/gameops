package offboard

import (
	"sync"
	"time"
)

// Plots records which numbered plots are vacant. A plot stays reserved to
// the unit number forever; retiring the unit only marks it vacant.
type Plots struct {
	mu     sync.Mutex
	vacant map[string]time.Time
}

// Vacate records a unit's plot as vacant. Recording it again changes nothing.
func (p *Plots) Vacate(unit string, now time.Time) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.vacant == nil {
		p.vacant = map[string]time.Time{}
	}
	if _, ok := p.vacant[unit]; !ok {
		p.vacant[unit] = now
	}
}

// Occupy records that a unit holds its plot again, after it is declared anew.
func (p *Plots) Occupy(unit string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.vacant, unit)
}

// Vacant reports whether a unit's plot has been recorded vacant.
func (p *Plots) Vacant(unit string) bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.vacant[unit]
	return ok
}
