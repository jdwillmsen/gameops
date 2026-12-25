package main

import (
	"fmt"
	"sync"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/unitevent"
)

// clipPostEvery bounds the events sent for one reason. The actuator's log limit
// alone would let a wedged unit write 720 rows an hour into the history.
const clipPostEvery = 10 * time.Minute

// clipPosts outlives the session, so a unit that keeps reconnecting does not
// post again each time.
var clipPosts = &postLimit{now: time.Now}

type postLimit struct {
	now func() time.Time

	mu     sync.Mutex
	posted map[string]time.Time
	held   map[string]uint64
}

// take says whether to post a clip that stands for itself and dropped others,
// and how many clips no post has carried since the last one.
func (l *postLimit) take(reason string, dropped uint64) (uint64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.posted == nil {
		l.posted, l.held = map[string]time.Time{}, map[string]uint64{}
	}
	now := l.now()
	if last, ok := l.posted[reason]; ok && now.Sub(last) < clipPostEvery {
		l.held[reason] += dropped + 1
		return 0, false
	}
	unposted := l.held[reason] + dropped
	l.posted[reason], l.held[reason] = now, 0
	return unposted, true
}

// clipReporter also tells the controller of a clip. A correction in free space
// stays a log line and a counter: it is nearly every correction, which the
// controller already raises as rubberbanding.
type clipReporter struct {
	log   act.CorrectionLogger
	limit *postLimit
}

func (c clipReporter) Info(event string, fields map[string]any) {
	c.log.Info(event, fields)
	code, _ := fields["reason_code"].(string)
	if code != act.ClipPredictedInside && code != act.ClipCorrectedInside {
		return
	}
	dropped, _ := fields["suppressed"].(uint64)
	unposted, ok := c.limit.take(code, dropped)
	if !ok {
		return
	}
	unitevent.Emit(unitevent.Event{Kind: event, ReasonCode: code, Reason: clipText(fields, unposted)})
}

// clipText puts the block names first: the controller keeps only the start of a
// reason.
func clipText(fields map[string]any, unposted uint64) string {
	s := fmt.Sprintf("feet %v on %v; %v %v", fields["feet"], fields["below"], fields["skill"], fields["depth"])
	if unposted > 0 {
		s += fmt.Sprintf("; +%d", unposted)
	}
	return s
}
