package telemetry

import "time"

// closedTask keeps of the unit's skill name only whether it is smelt, the one
// the rules read: the status is public.
func closedTask(t *TaskSummary) *TaskSummary {
	if t != nil && t.Skill != "" && t.Skill != "smelt" {
		t.Skill = "other"
	}
	return t
}

// SnapshotWithProgress is Snapshot with, for each unit on a task, when the
// task's counter last changed or the unit last moved. Both come from one poll.
func (p *Poller) SnapshotWithProgress() ([]Status, map[string]time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	progress := map[string]time.Time{}
	for i, u := range p.units {
		if t := p.tracks[i]; t.taskID != "" {
			progress[u.ID] = t.progressAt
		}
	}
	return p.snapshotLocked(), progress
}
