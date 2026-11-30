package metrics

import (
	"slices"

	"github.com/prometheus/client_golang/prometheus"
)

// Tables the retention prune works on, the closed set of the table label.
const (
	PruneEvent    = "event"
	PruneWork     = "work"
	PrunePosition = "position"
)

// PruneTables lists every value of the prune table label.
var PruneTables = []string{PruneEvent, PruneWork, PrunePosition}

type pruneSeries struct {
	rows, fails *prometheus.CounterVec
	ok, last    *prometheus.GaugeVec
}

// WatchPrune registers the retention prune series. They are not per unit, so
// they sit outside the crew_fleet_ catalogue, like the event store's.
func (f *Fleet) WatchPrune() {
	p := &pruneSeries{
		rows: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "crew_prune_rows_total",
			Help: "Rows the daily retention prune deleted, by table (event, work, position). A pass that failed part way still counts the rows it removed.",
		}, []string{"table"}),
		fails: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "crew_prune_failures_total",
			Help: "Retention prune passes that ended in an error, by table (event, work, position). Rows past retention stay until a later pass clears them.",
		}, []string{"table"}),
		ok: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "crew_prune_last_run_ok",
			Help: "1 when the table's latest prune pass finished, 0 when it ended in an error. Absent until the first pass after a start.",
		}, []string{"table"}),
		last: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "crew_prune_last_success_timestamp_seconds",
			Help: "Unix time of the table's latest prune pass that finished. Absent until the first one after a start.",
		}, []string{"table"}),
	}
	f.reg.MustRegister(p.rows, p.fails, p.ok, p.last)
	for _, t := range PruneTables {
		p.rows.WithLabelValues(t)
		p.fails.WithLabelValues(t)
	}
	f.prune = p
}

// PruneFinished records how a retention prune pass for table ended: err is nil
// when it finished. A table outside the closed list is ignored so the label
// cannot grow, and so is a call before WatchPrune.
func (f *Fleet) PruneFinished(table string, rows int, err error) {
	p := f.prune
	if p == nil || !slices.Contains(PruneTables, table) {
		return
	}
	p.rows.WithLabelValues(table).Add(float64(max(rows, 0)))
	if err != nil {
		p.fails.WithLabelValues(table).Inc()
		p.ok.WithLabelValues(table).Set(0)
		return
	}
	p.ok.WithLabelValues(table).Set(1)
	p.last.WithLabelValues(table).SetToCurrentTime()
}
