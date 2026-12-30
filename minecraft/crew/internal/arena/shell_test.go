package arena

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	foreignCreeper = "[2026-01-01 12:00:00:000 INFO] Found Creeper"
	foreignMiss    = "[2026-01-01 12:00:00:000 ERROR] No targets matched selector"
	realMiss       = "[2026-01-01 12:00:01:000 ERROR] No targets matched selector"
	realFound      = "[2026-01-01 12:00:01:000 INFO] Found Zombie, Zombie"
)

// fakeServer is a server console as the shell sees it: each line written to it
// is run in order, and its reply reaches the log after lag reads.
type fakeServer struct {
	clock   *fakeClock
	log     []string
	queued  []string
	replies map[string]string
	sent    []string // every line written, markers included

	lag, waiting int
	// ahead is logged at once, before anything written is run.
	ahead []string
	// inside is logged just before the reply, as another writer's line that
	// got between two of ours would be.
	inside []string
	dead   bool // runs nothing that is written
	writes int
}

func newFakeServer(replies map[string]string) *fakeServer {
	return &fakeServer{clock: newFakeClock(), log: []string{"server booted"}, replies: replies}
}

func (s *fakeServer) console() *shellConsole {
	return &shellConsole{
		sendArgs: []string{"send-command"},
		logsArgs: []string{"logs"},
		run:      s.run,
		now:      s.clock.Now,
		sleep:    s.clock.Sleep,
	}
}

func (s *fakeServer) run(name string, args []string) ([]byte, error) {
	if name == "logs" {
		if s.waiting--; s.waiting < 0 {
			s.log, s.queued = append(s.log, s.queued...), nil
		}
		return []byte(strings.Join(s.log, "\n") + "\n"), nil
	}
	s.writes++
	s.log = append(s.log, s.ahead...)
	if s.dead {
		return nil, nil
	}
	for _, cmd := range strings.Split(args[0], "\n") {
		s.sent = append(s.sent, cmd)
		if area, ok := strings.CutPrefix(cmd, "tickingarea remove "); ok {
			s.queued = append(s.queued, "[2026-01-01 12:00:01:000 ERROR] No ticking areas named "+area+" exist in the current dimension.")
			continue
		}
		s.queued = append(s.queued, s.inside...)
		if reply := s.replies[cmd]; reply != "" {
			s.queued = append(s.queued, strings.Split(reply, "\n")...)
		}
	}
	s.waiting = s.lag
	return nil, nil
}

func mustExec(t *testing.T, c Console, cmd string) string {
	t.Helper()
	out, err := c.Exec(cmd)
	if err != nil {
		t.Fatalf("Exec(%q): %v", cmd, err)
	}
	return out
}

func TestShellConsoleReturnsOnlyItsOwnReply(t *testing.T) {
	s := newFakeServer(map[string]string{"testfor a": "Found Zombie", "testfor b": "Found Skeleton"})
	c := s.console()
	if got := mustExec(t, c, "testfor a"); got != "Found Zombie" {
		t.Errorf("first output = %q", got)
	}
	if got := mustExec(t, c, "testfor b"); got != "Found Skeleton" {
		t.Errorf("second output = %q", got)
	}
}

func TestShellConsoleKeepsAMultiLineReplyWhole(t *testing.T) {
	reply := "There are 2/30 players online:\nRusty, Slate"
	s := newFakeServer(map[string]string{"list": reply})
	if got := mustExec(t, s.console(), "list"); got != reply {
		t.Errorf("output = %q, want %q", got, reply)
	}
}

func TestShellConsoleReturnsNothingForASilentCommand(t *testing.T) {
	s := newFakeServer(nil)
	s.ahead = []string{foreignCreeper}
	if got := mustExec(t, s.console(), "scoreboard players add x y 1"); got != "" {
		t.Errorf("output = %q, want none", got)
	}
}

func TestShellConsoleIgnoresALineLoggedBeforeTheSend(t *testing.T) {
	s := newFakeServer(map[string]string{"testfor x": realMiss})
	c := s.console()
	mustExec(t, c, "testfor x")
	s.log = append(s.log, foreignCreeper)
	s.lag = 3
	if got := mustExec(t, c, "testfor x"); got != realMiss {
		t.Errorf("output = %q, want only the reply", got)
	}
}

func TestShellConsoleIgnoresOthersLinesAheadOfTheReply(t *testing.T) {
	for name, foreign := range map[string]string{"a foreign find": foreignCreeper, "a foreign miss": foreignMiss} {
		for answer, tc := range map[string]struct {
			reply string
			want  int
		}{"zero": {realMiss, 0}, "two": {realFound, 2}} {
			t.Run(name+", answer "+answer, func(t *testing.T) {
				s := newFakeServer(map[string]string{"testfor x": tc.reply})
				s.ahead, s.lag = []string{foreign}, 3
				got := mustExec(t, s.console(), "testfor x")
				if got != tc.reply {
					t.Errorf("output = %q, want %q", got, tc.reply)
				}
				if n, err := ParseCount(got); err != nil || n != tc.want {
					t.Errorf("count = %d, %v, want %d", n, err, tc.want)
				}
			})
		}
	}
}

func TestShellConsoleDoesNotGuessWhenAnotherReplyGetsBetweenTheMarkers(t *testing.T) {
	for name, tc := range map[string]struct{ foreign, real string }{
		"a find beside zero": {foreignCreeper, realMiss},
		"a miss beside two":  {foreignMiss, realFound},
		"a find beside two":  {foreignCreeper, realFound},
	} {
		s := newFakeServer(map[string]string{"testfor x": tc.real})
		s.inside = []string{tc.foreign}
		if n, err := ParseCount(mustExec(t, s.console(), "testfor x")); err == nil {
			t.Errorf("%s: count = %d, want an error", name, n)
		}
	}
}

func TestShellConsoleWaitsForALateReply(t *testing.T) {
	s := newFakeServer(map[string]string{"testfor x": realFound})
	s.lag, s.ahead = 40, []string{foreignMiss}
	if got := mustExec(t, s.console(), "testfor x"); got != realFound {
		t.Errorf("output = %q, want the reply", got)
	}
}

func TestShellConsoleSaysWhenNoReplyComes(t *testing.T) {
	s := newFakeServer(nil)
	s.dead, s.ahead = true, []string{foreignMiss}
	start := s.clock.Now()
	got, err := s.console().Exec("testfor x")
	if !errors.Is(err, ErrNoReply) || got != "" {
		t.Errorf("Exec = %q, %v, want ErrNoReply and no output", got, err)
	}
	if took := s.clock.Now().Sub(start); took < replyWait || took > replyWait+time.Second {
		t.Errorf("gave up after %v, want about %v", took, replyWait)
	}
}

func TestShellConsoleSurvivesARestart(t *testing.T) {
	s := newFakeServer(map[string]string{"testfor x": realFound})
	for i := range 20 {
		s.log = append(s.log, fmt.Sprintf("old line %d", i))
	}
	c := s.console()
	mustExec(t, c, "testfor x")
	s.log = []string{"server booted"}
	if got := mustExec(t, c, "testfor x"); got != realFound {
		t.Errorf("output = %q after the log got shorter", got)
	}

	// Restarted between the send and the reply: the marker goes with the log.
	lost := s.console()
	lost.run = func(name string, args []string) ([]byte, error) {
		out, err := s.run(name, args)
		if name != "logs" {
			s.queued = s.queued[1:]
			s.log = []string{"server booted"}
		}
		return out, err
	}
	if got, err := lost.Exec("testfor x"); !errors.Is(err, ErrNoReply) {
		t.Errorf("Exec = %q, %v, want ErrNoReply", got, err)
	}
}

// The marker must change nothing, and must not read as the arena being used.
func TestShellConsoleMarkersAreHarmless(t *testing.T) {
	s := newFakeServer(map[string]string{"testfor x": realMiss})
	c := s.console()
	mustExec(t, c, "testfor x")
	mustExec(t, c, "testfor x")
	if len(s.sent) != 6 {
		t.Fatalf("sent %q, want each command between two markers", s.sent)
	}
	var markers []string
	for i, cmd := range s.sent {
		if i%3 == 1 {
			continue
		}
		name, ok := strings.CutPrefix(cmd, "tickingarea remove crew-reply-")
		if !ok || slices.Contains(markers, name) {
			t.Errorf("marker %q, want a removal of an area with its own unused name", cmd)
		}
		markers = append(markers, name)
	}
	for _, line := range s.log {
		if strings.Contains(line, "Added ticking area") || strings.Contains(line, "Removed ticking area") {
			t.Errorf("a marker logged %q", line)
		}
	}
}

// A reply that came back shows the server has drained what was sent, so only a
// send that was never confirmed holds the next one back.
func TestShellConsoleCountsTheLinesItHasNotSeenDrained(t *testing.T) {
	s := newFakeServer(nil)
	c := s.console()
	unreadable := true
	c.run = func(name string, args []string) ([]byte, error) {
		if name == "logs" && unreadable {
			return nil, errors.New("pod is gone")
		}
		return s.run(name, args)
	}
	if _, err := c.Exec("one"); err == nil {
		t.Fatal("an unreadable log passed")
	}
	sentAt := c.last
	unreadable = false
	mustExec(t, c, "two")
	if gap := c.last.Sub(sentAt); gap < 3*time.Second/commandRate {
		t.Errorf("%v after an unconfirmed send, want room for its three lines", gap)
	}
	sentAt = c.last
	mustExec(t, c, "three")
	if gap := c.last.Sub(sentAt); gap > settle {
		t.Errorf("%v after a confirmed send, want only the wait for its reply", gap)
	}
}

func TestExecPatientlySendsOnceAndKeepsWaiting(t *testing.T) {
	s := newFakeServer(map[string]string{"testfor x": realFound})
	s.lag = int(replyWait/settle) * 3 / 2
	got, err := ExecPatiently(s.console(), "testfor x")
	if err != nil || got != realFound || s.writes != 1 {
		t.Errorf("ExecPatiently = %q, %v after %d sends", got, err, s.writes)
	}

	s = newFakeServer(nil)
	s.dead = true
	start := s.clock.Now()
	if _, err := ExecPatiently(s.console(), "testfor x"); !errors.Is(err, ErrNoReply) || s.writes != 1 {
		t.Errorf("ExecPatiently = %v after %d sends, want ErrNoReply after one", err, s.writes)
	}
	if took := s.clock.Now().Sub(start); took > replyTries*(replyWait+time.Second) {
		t.Errorf("gave up after %v, want about %v", took, replyTries*replyWait)
	}
}

func TestShellConsoleReportsFailures(t *testing.T) {
	clock := newFakeClock()
	c := &shellConsole{
		sendArgs: []string{"send-command"},
		logsArgs: []string{"logs"},
		run: func(string, []string) ([]byte, error) {
			return nil, errors.New("no container")
		},
		now:   clock.Now,
		sleep: clock.Sleep,
	}
	if _, err := c.Exec("testfor @e[tag=arena_wave]"); err == nil || !strings.Contains(err.Error(), "no container") {
		t.Errorf("Exec error = %v", err)
	}
}

func TestShellConsoleSendReadsNoLog(t *testing.T) {
	s := newFakeServer(map[string]string{"testfor @e": realFound})
	c := s.console()
	start := s.clock.Now()
	if err := c.Send("setblock 0 0 0 sand\nsetblock 1 0 0 sand"); err != nil {
		t.Fatal(err)
	}
	if !s.clock.Now().Equal(start) || !slices.Equal(s.sent, []string{"setblock 0 0 0 sand", "setblock 1 0 0 sand"}) {
		t.Fatalf("sent %v after %v", s.sent, s.clock.Now().Sub(start))
	}
	// The next command still waits out what was sent without being confirmed.
	if _, err := c.Exec("testfor @e"); err != nil {
		t.Fatal(err)
	}
	if got := s.clock.Now().Sub(start); got < 2*time.Second/commandRate {
		t.Errorf("followed after only %v", got)
	}
}
