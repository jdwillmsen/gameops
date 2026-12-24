package task

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// A haul that succeeds having moved nothing found nothing to do. It is counted
// as idle so that done means work. How long it took says nothing: a haul
// between close chests moves a full load in under two seconds.
func metricOutcome(template, state string, moved int) string {
	if state == Done && template == haulTemplate && moved == 0 {
		return "idle"
	}
	return state
}

// Counted by the unit as each task ends, so none is missed between the
// controller's polls. Both labels come from closed lists.
var (
	metricTasksFinished = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "crew_tasks_finished_total",
		Help: "Tasks the unit finished, by template and by how they ended.",
	}, []string{"kind", "outcome"})
	metricTaskFailures = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "crew_task_failures_total",
		Help: "Tasks that failed, by template and reason code.",
	}, []string{"kind", "reason"})
)
