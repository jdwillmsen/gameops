package metrics

import "github.com/prometheus/client_golang/prometheus"

// WatchHistory exports whether the stored unit history has been read, without
// which no unit is retired and no removed unit's work is failed.
func (f *Fleet) WatchHistory(read func() bool) {
	f.reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "crew_registry_history_read",
		Help: "1 once the stored unit history has been read, 0 before. Alert on 0 that lasts.",
	}, func() float64 {
		if read() {
			return 1
		}
		return 0
	}))
}

// WatchRegistry exports whether the unit declaration on disk is the one in
// force, so a refused file is seen without reading the logs.
func (f *Fleet) WatchRegistry(valid func() bool) {
	f.reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "crew_registry_valid",
		Help: "1 while the last read of the unit registry was accepted, 0 while it was refused and an older declaration (or CREW_UNITS) stands in. Alert on 0.",
	}, func() float64 {
		if valid() {
			return 1
		}
		return 0
	}))
}
