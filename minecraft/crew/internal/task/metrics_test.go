package task

import (
	"testing"
	"time"
)

func TestOnlyAQuickSuccessfulHaulIsIdle(t *testing.T) {
	for _, c := range []struct {
		template, state string
		took            time.Duration
		want            string
	}{
		{"haul", Done, time.Second, "idle"},
		{"haul", Done, idlePollMax, "idle"},
		{"haul", Done, idlePollMax + time.Millisecond, Done},
		{"haul", Done, 0, Done},
		{"haul", Failed, time.Second, Failed},
		{"haul", Cancelled, time.Second, Cancelled},
		{"goto", Done, time.Second, Done},
	} {
		if got := metricOutcome(c.template, c.state, c.took); got != c.want {
			t.Errorf("%s %s %s = %s, want %s", c.template, c.state, c.took, got, c.want)
		}
	}
}
