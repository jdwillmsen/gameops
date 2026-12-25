package main

import (
	"fmt"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/unitevent"
)

// clipReporter also tells the controller of a clip, on the actuator's own
// per-reason log limit. A correction in free space stays a log line and a
// counter: it is nearly every correction, which the controller already raises
// as rubberbanding.
type clipReporter struct{ log act.CorrectionLogger }

func (c clipReporter) Info(event string, fields map[string]any) {
	c.log.Info(event, fields)
	code, _ := fields["reason_code"].(string)
	if code != act.ClipPredictedInside && code != act.ClipCorrectedInside {
		return
	}
	unitevent.Emit(unitevent.Event{Kind: event, ReasonCode: code, Reason: fmt.Sprintf(
		"body %v blocks into a shape during %v: feet %v, below %v",
		fields["depth"], fields["skill"], fields["feet"], fields["below"])})
}
