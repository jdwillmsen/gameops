package task

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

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
