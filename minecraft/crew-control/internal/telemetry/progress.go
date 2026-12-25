package telemetry

import "time"

// ProgressAt is, for each unit on a task, when the task's counter last changed
// or the unit last moved.
func (p *Poller) ProgressAt() map[string]time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[string]time.Time{}
	for i, u := range p.units {
		if t := p.tracks[i]; t.taskID != "" {
			out[u.ID] = t.progressAt
		}
	}
	return out
}
