package metrics

import "github.com/prometheus/client_golang/prometheus"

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
