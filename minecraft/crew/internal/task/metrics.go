package task

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// A haul that succeeds this quickly found nothing to move. It is counted as
// idle, by the same rule crew-control applies to its own series, so that done
// means work on both.
const idlePollMax = 2 * time.Second

func metricOutcome(template, state string, took time.Duration) string {
	if state == Done && template == "haul" && took > 0 && took <= idlePollMax {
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
