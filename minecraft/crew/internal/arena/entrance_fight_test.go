package arena

import (
	"context"
	"strings"
	"testing"
	"time"
)

func arenaLayout() Layout {
	o := testOrigin
	l := testLayout()
	l.Center = Point{X: o.X, Y: o.Y + 1, Z: o.Z}
	l.GroundY = o.Y
	l.Boss = Point{X: o.X, Y: o.Y + 2, Z: o.Z}
	return l
}

func entranceDirector(w *world, show, lift bool) *Director {
	now := time.Unix(0, 0)
	return &Director{
		Console: w, Layout: arenaLayout(), Book: testBook(), Show: show, Lift: lift,
		Now:   func() time.Time { return now },
		Sleep: func(d time.Duration) { now = now.Add(d) },
	}
}

func TestDirectorBossEntranceIsOffByDefault(t *testing.T) {
	w := newWorld()
	d := entranceDirector(w, false, false)
	if err := d.spawnBoss(spawn{Type: "ravager", Tier: 5, Boss: true, Point: d.Layout.Boss}); err != nil {
		t.Fatal(err)
	}
	if w.sentIndex("scoreboard objectives") >= 0 || w.sentIndex("structure") >= 0 {
		t.Fatalf("an entrance ran with both flags off: %v", w.sent)
	}
	if w.sentIndex("execute positioned 440 -42 0 run summon ravager") < 0 {
		t.Fatalf("not summoned at the dais: %v", w.sent)
	}
}

func TestDirectorBossComesUpTheLift(t *testing.T) {
	w := newWorld()
	before := w.snapshot()
	d := entranceDirector(w, true, true)
	if err := d.spawnBoss(spawn{Type: "ravager", Tier: 5, Boss: true, Point: d.Layout.Boss}); err != nil {
		t.Fatal(err)
	}
	summon := w.sentIndex("execute positioned 440 -46 0 run summon ravager")
	if summon < 0 || w.sentIndex("fill 439 -46 -1 441 -44 1 air") > summon {
		t.Fatalf("not summoned into the open shaft: %v", w.sent)
	}
	w.assertPutBack(t, before)
}

func TestDirectorBossStillAppearsWhileAShowIsRunning(t *testing.T) {
	w := newWorld()
	w.objectives[showObjective] = map[string]int{scoreOwner: 1, scoreStart: w.gametime}
	d := entranceDirector(w, true, true)
	if err := d.spawnBoss(spawn{Type: "ravager", Tier: 5, Boss: true, Point: d.Layout.Boss}); err != nil {
		t.Fatal(err)
	}
	if w.sentIndex("execute positioned 440 -42 0 run summon ravager") < 0 || w.sentIndex("fill") >= 0 {
		t.Fatalf("want a plain summon: %v", w.sent)
	}
}

func TestDirectorInterruptedEntranceSummonsNothing(t *testing.T) {
	w := newWorld()
	d := entranceDirector(w, true, true)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d.Interrupt = ctx
	if err := d.spawnBoss(spawn{Type: "ravager", Tier: 5, Boss: true, Point: d.Layout.Boss}); err == nil {
		t.Fatal("want the interrupt")
	}
	for _, c := range w.sent {
		if strings.Contains(c, "summon") {
			t.Fatalf("summoned after the stop: %q", c)
		}
	}
}

func TestOnlyTheDaisBossGetsAnEntrance(t *testing.T) {
	d := entranceDirector(newWorld(), true, true)
	if d.entering(spawn{Type: "pillager", Tier: 4, Point: d.Layout.Pens[0].Spawn}) {
		t.Error("a pen mob got one")
	}
	if d.entering(spawn{Type: "evocation_illager", Tier: 4, Boss: true, Point: d.Layout.Pens[0].Spawn}) {
		t.Error("a pen boss got one")
	}
	if !d.entering(spawn{Type: "ravager", Tier: 5, Boss: true, Point: d.Layout.Boss}) {
		t.Error("the dais boss got none")
	}
}

// bossArena sends the entrance's commands to the world and the fight's to the
// boss sim.
func bossArena(w *world, s *bossSim) *FakeConsole {
	return &FakeConsole{Respond: func(cmd string) (string, error) {
		if strings.Contains(cmd, "structure ") || strings.Contains(cmd, "show_") {
			return w.Exec(cmd)
		}
		for _, p := range []string{"execute if score show_owner", "execute unless ", "execute if block", "save ", "structure ", "scoreboard objectives add gameops", "scoreboard objectives remove gameops",
			"scoreboard players test show_", "time ", "tickingarea add 3", "tickingarea remove gameops",
			"fill ", "setblock ", "effect @a"} {
			if strings.HasPrefix(cmd, p) {
				return w.Exec(cmd)
			}
		}
		if strings.HasPrefix(cmd, "testfor @e[x=") {
			return "No targets matched selector", nil
		}
		return s.Exec(cmd)
	}}
}

func TestBossTestUsesTheLift(t *testing.T) {
	for mob, at := range map[string]string{"ravager": "summon ravager \"W\" 440 -46 0", "warden": "summon warden \"W\" 440 "} {
		w, s := newWorld(), newBossSim()
		before := w.snapshot()
		f := bossArena(w, s)
		b, recs := newBossTest(f, newFakeClock())
		b.Layout, b.Mob, b.Lift = arenaLayout(), mob, true
		if _, err := b.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(*recs) != 1 || f.Count(at) != 1 {
			t.Fatalf("%s: %d records, %q sent %d times:\n%s", mob, len(*recs), at, f.Count(at), strings.Join(f.Cmds, "\n"))
		}
		if mob == "warden" && f.Count(`summon warden "W" 440 -46 0`) != 0 {
			t.Fatal("a warden went into the shaft")
		}
		w.assertPutBack(t, before)
	}
}
