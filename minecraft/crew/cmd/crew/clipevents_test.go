package main

import (
	"testing"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/unitevent"
)

type clipLog struct{ lines int }

func (l *clipLog) Info(string, map[string]any) { l.lines++ }

func TestOnlyAClipInsideABlockReachesTheController(t *testing.T) {
	var sent []unitevent.Event
	unitevent.SetSink(func(e unitevent.Event) { sent = append(sent, e) })
	defer unitevent.SetSink(nil)
	log := &clipLog{}
	for _, code := range act.ClipReasons {
		clipReporter{log}.Info("movement_clip", map[string]any{"reason_code": code, "depth": 0.4, "skill": "haul", "feet": "stone", "below": "dirt"})
	}
	if log.lines != len(act.ClipReasons) {
		t.Errorf("logged %d clips, want all %d", log.lines, len(act.ClipReasons))
	}
	if len(sent) != 2 || sent[0].ReasonCode != act.ClipPredictedInside || sent[1].ReasonCode != act.ClipCorrectedInside {
		t.Fatalf("sent %+v, want the two clips inside a block", sent)
	}
	want := "body 0.4 blocks into a shape during haul: feet stone, below dirt"
	if sent[0].Kind != "movement_clip" || sent[0].Reason != want {
		t.Errorf("event = %+v, want a movement_clip saying %q", sent[0], want)
	}
}
