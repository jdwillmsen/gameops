package skill

// waitingOf is what holds a step up, for a skill that runs one inside itself:
// unsaid, the wait is not shown and counts against the task's time.
func waitingOf(s Skill) (string, bool) {
	if w, ok := s.(Waiter); ok {
		return w.Waiting()
	}
	return "", false
}

// Waiting is what holds the walk, the visit or the trip to a table up.
func (r *ReturnInventory) Waiting() (string, bool) {
	if r.step != nil {
		return waitingOf(r.step)
	}
	return waitingOf(r.table)
}

// Waiting is what holds the chest visit under way up.
func (h *Haul) Waiting() (string, bool) { return waitingOf(h.sub) }

// Waiting is what holds the deposit under way up.
func (s *HerdStore) Waiting() (string, bool) {
	if s.steps == nil {
		return "", false
	}
	return s.steps.Waiting()
}

// Waiting is what holds the deposit under way up.
func (s *FarmStore) Waiting() (string, bool) {
	if s.steps == nil {
		return "", false
	}
	return s.steps.Waiting()
}

// Waiting is what holds the running step up.
func (q *sequence) Waiting() (string, bool) {
	if q.idx < len(q.steps) {
		return waitingOf(q.steps[q.idx])
	}
	return "", false
}
