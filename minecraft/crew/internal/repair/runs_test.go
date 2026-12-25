package repair_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/arena"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/repair"
)

const (
	noAreas    = "[2026-01-01 12:00:00:000 ERROR] No ticking areas exist in any dimension."
	listHeader = "[2026-01-01 12:00:00:000 INFO] §aList of all ticking areas in all dimensions"
)

func listing(names ...string) string {
	out := listHeader + "\nOverworld: "
	for _, n := range names {
		out += "\n- " + n + ": -356 0 -814 to -245 0 -703"
	}
	return out + "\n" + string(rune('0'+len(names))) + "/10 ticking areas in use."
}

// areaConsole answers the marker the check sends, then gives one reply per
// list command, repeating the last. A reply may name the marker's own place in
// the log with PROBE to put other output around it.
func areaConsole(replies ...string) *arena.FakeConsole {
	f := &arena.FakeConsole{}
	var probe string
	f.Respond = func(cmd string) (string, error) {
		if name, ok := strings.CutPrefix(cmd, "tickingarea remove "); ok {
			probe = "[2026-01-01 12:00:00:000 ERROR] No ticking areas named " + name + " exist in the current dimension."
			if strings.Contains(strings.Join(replies, ""), "PROBE") {
				return "", nil
			}
			return probe, nil
		}
		reply := replies[0]
		if len(replies) > 1 {
			replies = replies[1:]
		}
		return strings.ReplaceAll(reply, "PROBE", probe), nil
	}
	return f
}

func TestCheckNoRunReadsTheServersAreas(t *testing.T) {
	// What a director's own removal prints, in the same form as a listing.
	removed := "Removed ticking area(s)\n- crew-arena-run-0: 0 0 0 to 15 0 15\n0/10 ticking areas in use."
	for name, tc := range map[string]struct {
		replies []string
		runs    []string // refused, naming these
		unknown bool     // refused because the list cannot be understood
	}{
		"no areas at all":         {replies: []string{noAreas}},
		"only others' areas":      {replies: []string{listing("crew-repair-0", "crew-course-0", "crew-arena-0")}},
		"a run's areas":           {replies: []string{listing("crew-course-0", "crew-arena-run-0", "crew-arena-run-1")}, runs: []string{"crew-arena-run-0", "crew-arena-run-1"}},
		"a late list":             {replies: []string{"40 blocks filled", listing("crew-arena-run-0")}, runs: []string{"crew-arena-run-0"}},
		"a list split in two":     {replies: []string{listHeader + "\nOverworld: ", "- crew-arena-run-2: 0 0 0 to 1 0 1\n1/10 ticking areas in use."}, runs: []string{"crew-arena-run-2"}},
		"an earlier removal":      {replies: []string{removed + "\nPROBE\n" + noAreas}},
		"an earlier listing":      {replies: []string{noAreas + "\nPROBE\n" + listing("crew-arena-run-0")}, runs: []string{"crew-arena-run-0"}},
		"only an earlier listing": {replies: []string{noAreas + "\nPROBE", "40 blocks filled"}, unknown: true},
		"a list never finished":   {replies: []string{listHeader + "\nOverworld: "}, unknown: true},
		"an unfamiliar reply":     {replies: []string{"There are 1 ticking areas in use"}, unknown: true},
		"silence":                 {replies: []string{""}, unknown: true},
	} {
		f := areaConsole(tc.replies...)
		err := repair.CheckNoRun(f)
		switch {
		case tc.runs != nil:
			if !errors.Is(err, repair.ErrRunAreas) || !strings.Contains(err.Error(), "("+strings.Join(tc.runs, ", ")+")") || !strings.Contains(err.Error(), "under way, or was killed") {
				t.Errorf("%s: %v", name, err)
			}
		case tc.unknown:
			if err == nil || errors.Is(err, repair.ErrRunAreas) || !strings.Contains(err.Error(), "cannot tell whether an arena run is under way") {
				t.Errorf("%s: %v", name, err)
			}
		case err != nil:
			t.Errorf("%s: %v", name, err)
		}
		for _, cmd := range f.Cmds {
			if cmd != "tickingarea list all-dimensions" && !strings.HasPrefix(cmd, "tickingarea remove arenarepair-probe-") {
				t.Errorf("%s: sent %q", name, cmd)
			}
		}
	}
}

func TestCheckNoRunFailsWhenTheConsoleDoes(t *testing.T) {
	f := &arena.FakeConsole{Respond: func(string) (string, error) { return "", errors.New("pod is gone") }}
	err := repair.CheckNoRun(f)
	if err == nil || errors.Is(err, repair.ErrRunAreas) || !strings.Contains(err.Error(), "pod is gone") {
		t.Errorf("%v", err)
	}
}

// The check is only as good as its idea of what the director names its areas.
func TestCheckNoRunKnowsTheNameTheDirectorGives(t *testing.T) {
	var added string
	director := &arena.FakeConsole{Respond: func(cmd string) (string, error) {
		if strings.HasPrefix(cmd, "tickingarea add ") {
			added = cmd[strings.LastIndex(cmd, " ")+1:]
			return "", errors.New("far enough")
		}
		return "", nil
	}}
	layout, err := arena.LoadLayout("../../lab/colosseum/layout.json")
	if err != nil {
		t.Fatal(err)
	}
	book, err := arena.DefaultWaves()
	if err != nil {
		t.Fatal(err)
	}
	_, err = (&arena.Director{Console: director, Layout: layout, Book: book, Tier: 1, Warriors: []string{"Rusty"}, Sleep: func(time.Duration) {}}).Run()
	if added == "" {
		t.Fatalf("the director added no area: %v", err)
	}
	if err := repair.CheckNoRun(areaConsole(listing(added))); !errors.Is(err, repair.ErrRunAreas) {
		t.Errorf("an area named %s: %v", added, err)
	}
}

func TestSettleRefusesAtOnceWhenTheCheckDoes(t *testing.T) {
	l := newLag()
	l.ago(time.Second, "Added ticking area from 0, 0, 0 to 15, 0, 15.")
	s := l.settler()
	s.Check = func() error { return repair.ErrRunAreas }
	if err := s.Wait(context.Background(), time.Time{}); !errors.Is(err, repair.ErrRunAreas) || len(l.slept) != 0 {
		t.Errorf("err %v, slept %v", err, l.slept)
	}
}

func TestSettleChecksAgainAfterWaiting(t *testing.T) {
	for name, set := range map[string]func(*lag){
		"a quiet log":       func(l *lag) { l.ago(30*time.Second, "Removed ticking area(s)") },
		"an unreadable log": func(l *lag) { l.err = errors.New("forbidden") },
	} {
		l := newLag()
		set(l)
		s := l.settler()
		s.Check = func() error {
			if len(l.slept) > 0 {
				return repair.ErrRunAreas
			}
			return nil
		}
		if err := s.Wait(context.Background(), time.Time{}); !errors.Is(err, repair.ErrRunAreas) || len(l.slept) != 1 {
			t.Errorf("%s: err %v, slept %v", name, err, l.slept)
		}
	}
}

func TestSettleOffChecksNothing(t *testing.T) {
	l := newLag()
	s := l.settler()
	s.Window = 0
	s.Check = func() error { return repair.ErrRunAreas }
	if err := s.Wait(context.Background(), time.Time{}); err != nil {
		t.Error(err)
	}
}
