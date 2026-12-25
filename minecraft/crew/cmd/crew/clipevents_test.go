package main

import (
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/life"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/task"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/unitevent"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/blocks"
)

type clipLog struct{ lines int }

func (l *clipLog) Info(event string, _ map[string]any) {
	if event == "movement_clip" {
		l.lines++
	}
}

func sentEvents(t *testing.T) *[]unitevent.Event {
	t.Helper()
	var sent []unitevent.Event
	unitevent.SetSink(func(e unitevent.Event) { sent = append(sent, e) })
	t.Cleanup(func() { unitevent.SetSink(nil) })
	return &sent
}

func clip(code string, suppressed uint64) map[string]any {
	return map[string]any{"reason_code": code, "depth": 0.4, "skill": "haul", "feet": "stone", "below": "dirt", "suppressed": suppressed}
}

func TestOnlyAClipInsideABlockReachesTheController(t *testing.T) {
	sent := sentEvents(t)
	log := &clipLog{}
	r := clipReporter{log, &postLimit{now: time.Now}}
	for _, code := range act.ClipReasons {
		r.Info("movement_clip", clip(code, 0))
	}
	if log.lines != len(act.ClipReasons) {
		t.Errorf("logged %d clips, want all %d", log.lines, len(act.ClipReasons))
	}
	got := *sent
	if len(got) != 2 || got[0].ReasonCode != act.ClipPredictedInside || got[1].ReasonCode != act.ClipCorrectedInside {
		t.Fatalf("sent %+v, want the two clips inside a block", got)
	}
	want := "feet stone on dirt; haul 0.4"
	if got[0].Kind != "movement_clip" || got[0].Reason != want {
		t.Errorf("event = %+v, want a movement_clip saying %q", got[0], want)
	}
}

func TestAClipIsPostedOncePerReasonPerWindowWithWhatItDropped(t *testing.T) {
	sent := sentEvents(t)
	at := time.Unix(1000, 0)
	log := &clipLog{}
	r := clipReporter{log, &postLimit{now: func() time.Time { return at }}}

	r.Info("movement_clip", clip(act.ClipPredictedInside, 0))
	for i := 0; i < 3; i++ {
		at = at.Add(10 * time.Second)
		r.Info("movement_clip", clip(act.ClipPredictedInside, 2))
	}
	if len(*sent) != 1 || log.lines != 4 {
		t.Fatalf("posted %d and logged %d inside the window, want 1 and 4", len(*sent), log.lines)
	}
	at = time.Unix(1000, 0).Add(clipPostEvery)
	r.Info("movement_clip", clip(act.ClipPredictedInside, 5))
	// Three held clips, each standing for two more, and five before this one.
	if got := *sent; len(got) != 2 || !strings.HasSuffix(got[1].Reason, "; +14") {
		t.Fatalf("sent %+v, want a second post carrying +14", got)
	}
	at = at.Add(clipPostEvery)
	r.Info("movement_clip", clip(act.ClipPredictedInside, 0))
	if got := *sent; len(got) != 3 || strings.Contains(got[2].Reason, "+") {
		t.Errorf("sent %+v, want the count cleared once carried", got)
	}
}

func TestTheLongestClipTextSurvivesTheControllersCut(t *testing.T) {
	// The longest vanilla block and skill names, against crew-control's limit.
	block := "waxed_weathered_cut_copper_double_slab"
	got := clipText(map[string]any{"feet": block, "below": block, "skill": "enderman/lowground", "depth": 0.42}, 99999)
	if len(got) > 120 {
		t.Errorf("%d bytes, want at most 120: %q", len(got), got)
	}
}

// The actuator logs through whatever it is given, so only running one shows the
// reporter is what it was given.
func TestAUnitsActuatorReportsItsClips(t *testing.T) {
	sent := sentEvents(t)
	old := clipPosts
	clipPosts = &postLimit{now: time.Now}
	t.Cleanup(func() { clipPosts = old })

	tracker := belief.New(time.Now)
	tracker.Spawn(7, mgl32.Vec3{0, 32768, 0}, 0, 0, 0)
	// No chunk has arrived, so the body stands in blocks it must take as solid.
	world := blocks.New(noNames{}, 4)
	runner := task.NewRunner(nil, nil, tracker.Snapshot, time.Minute, nopLog{})
	lf := life.New(life.Config{}, world, tracker.Snapshot, nopLog{}, rand.New(rand.NewSource(1)))
	u := newUnit(7, tracker, world, nil, runner, lf, &recordingConn{})
	u.correctionLog = &clipLog{}

	u.apply(&packet.Respawn{State: packet.RespawnStateReadyToSpawn, Position: mgl32.Vec3{4, 101.62, 5}})
	if u.actuator() == nil {
		t.Fatal("no actuator after the spawn position arrived")
	}
	if err := u.actuator().Tick(act.Input{}); err != nil {
		t.Fatal(err)
	}
	if got := *sent; len(got) != 1 || got[0].ReasonCode != act.ClipPredictedInside {
		t.Fatalf("sent %+v, want one predicted_inside_block", got)
	}
}
