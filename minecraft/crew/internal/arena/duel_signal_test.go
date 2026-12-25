package arena

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/tactics"
)

// squadSim is a SquadPolicy that starts and ends the sim's rounds, with the
// squads' side of it reduced to a note of when each start signal arrived.
type squadSim struct {
	*SquadPolicy
	s *duelSim
	// goes is when the red squad took each go.
	goes []time.Time
}

func (p *squadSim) Go() error {
	p.s.round++
	p.s.armed, p.s.goAt = true, p.s.clock.Now()
	return p.SquadPolicy.Go()
}

func (p *squadSim) Disarm() error {
	p.s.armed = false
	return p.SquadPolicy.Disarm()
}

func (p *squadSim) RoundTrip(req *http.Request) (*http.Response, error) {
	var d squadDuel
	if err := json.NewDecoder(req.Body).Decode(&d); err != nil {
		return nil, err
	}
	if d.State == "go" && strings.Contains(req.URL.Path, "lab-red") {
		p.goes = append(p.goes, p.s.clock.Now())
	}
	return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
}

func newSquadDuelRig(t *testing.T) (*duelRig, *squadSim) {
	t.Helper()
	r := newDuelRig()
	r.d.Rounds = 1
	p := &squadSim{SquadPolicy: newSquadPolicy(t, &url.URL{Scheme: "http", Host: "squads.test"}, nil), s: r.s}
	p.Client = &http.Client{Transport: p}
	r.d.Policy = p
	return r, p
}

// slowOnce makes the first standing check of name after the start signal take
// that long.
func (r *duelRig) slowOnce(name string, delay time.Duration) {
	sim, done := r.f.Respond, false
	r.f.Respond = func(cmd string) (string, error) {
		if r.s.armed && !done && strings.HasPrefix(cmd, "testfor @e[name=") && warriorName(cmd) == name {
			done = true
			r.clock.Sleep(delay)
		}
		return sim(cmd)
	}
}

func requireLapsed(t *testing.T, r *duelRig, rounds []DuelRound, err error) {
	t.Helper()
	if len(rounds) != 1 || rounds[0].Outcome != DuelAborted || rounds[0].Winner != "" {
		t.Errorf("rounds = %+v, want the one round aborted with no winner", rounds)
	}
	if err == nil || !strings.Contains(err.Error(), "signal lapsed") || !strings.Contains(err.Error(), "unrenewed for 5") {
		t.Errorf("err = %v, want it to say the signal lapsed and for how long", err)
	}
	for _, c := range r.sink.Cards {
		if c.Outcome != tactics.OutcomeAborted {
			t.Errorf("card outcome %q; a round the units sat out must not teach the trainer", c.Outcome)
		}
	}
}

// Both of one side die while a console command holds the director past the
// signal's lifetime. The eliminations then renew the signal, so its age alone
// no longer shows the stretch the units spent without it.
func TestDuelDoesNotDecideARoundWhoseSignalLapsed(t *testing.T) {
	r, _ := newSquadDuelRig(t)
	r.s.die(1, "Tinder", 10*time.Second)
	r.s.die(1, "Agate", 10*time.Second)
	r.slowOnce("Rusty", 50*time.Second)
	rounds, err := r.d.Run(context.Background())
	requireLapsed(t, r, rounds, err)
}

func TestDuelDoesNotTimeOutARoundWhoseSignalLapsed(t *testing.T) {
	r, p := newSquadDuelRig(t)
	r.slowOnce("Rusty", 55*time.Second)
	rounds, err := r.d.Run(context.Background())
	requireLapsed(t, r, rounds, err)
	if last := p.goes[len(p.goes)-1]; last.Sub(r.s.goAt) > 10*time.Second {
		t.Errorf("a lapsed signal was sent again %s into the round", last.Sub(r.s.goAt))
	}
}

// Nobody dies and the round has minutes left, so only the lapse can end it.
func TestDuelStopsALapsedRoundAtThePollThatSawIt(t *testing.T) {
	r, _ := newSquadDuelRig(t)
	r.d.RoundTimeout = 5 * time.Minute
	r.slowOnce("Rusty", 55*time.Second)
	rounds, err := r.d.Run(context.Background())
	requireLapsed(t, r, rounds, err)
	// One 5s poll and the reading that outlasted the signal.
	if len(rounds) == 1 && rounds[0].Seconds != 60 {
		t.Errorf("the round ran %vs, want it stopped at 60s", rounds[0].Seconds)
	}
}

// A squad that missed a renewal lets its signal lapse on the last one it took,
// whatever the other squad heard.
func TestSquadPolicyDoesNotCountARenewalOneSquadMissed(t *testing.T) {
	for _, missed := range []string{"lab-red", "lab-blue"} {
		f, base := newFakeSquads(t)
		p := newSquadPolicy(t, base, nil)
		clock := newFakeClock()
		p.lease.now = clock.Now
		if err := p.Arm(Roster{Red: []string{"Rusty", "Slate"}, Blue: []string{"Tinder", "Agate"}}); err != nil {
			t.Fatal(err)
		}
		if err := p.Go(); err != nil {
			t.Fatal(err)
		}
		clock.Sleep(30 * time.Second)
		f.mu.Lock()
		f.status[missed] = http.StatusServiceUnavailable
		f.mu.Unlock()
		if err := p.Beat(); err == nil {
			t.Fatalf("%s: a refused beat reported success", missed)
		}
		clock.Sleep(20 * time.Second)
		if got := p.lease.longest(); got != 50*time.Second {
			t.Errorf("%s missed a beat: unrenewed for %s, want 50s", missed, got)
		}
	}
}

// Every command answers in time or is asked again, so a signal renewed between
// them never lapses however long one poll's reading takes.
func TestDuelRenewsTheSignalBetweenConsoleCommands(t *testing.T) {
	r, p := newSquadDuelRig(t)
	r.d.RoundTimeout = 3 * time.Minute
	sim, unanswered := r.f.Respond, 0
	r.f.Respond = func(cmd string) (string, error) {
		if r.s.armed && strings.HasPrefix(cmd, "testfor @e[name=") && warriorName(cmd) == "Rusty" && unanswered < 6 {
			unanswered++
			r.clock.Sleep(replyWait)
			return "", ErrNoReply
		}
		return sim(cmd)
	}
	rounds := r.run(t)
	if rounds[0].Outcome != DuelTimeout {
		t.Errorf("round = %+v, want it to run to its timeout", rounds[0])
	}
	for i := 1; i < len(p.goes); i++ {
		if gap := p.goes[i].Sub(p.goes[i-1]); gap >= 45*time.Second {
			t.Errorf("%s between start signals, past the squads' lifetime", gap)
		}
	}
}

func TestDuelSendsNoExtraSignalInAHealthyRound(t *testing.T) {
	r, p := newSquadDuelRig(t)
	r.d.Poll = MaxDuelPoll
	r.run(t)
	// The start and one renewal for each of the four polls in a minute.
	if len(p.goes) != 5 {
		t.Errorf("%d start signals sent, want 5", len(p.goes))
	}
}

// Tags stay until they are removed, so a slow console costs the round nothing.
func TestDuelDoesNotAbortATaggedRoundForASlowConsole(t *testing.T) {
	r := newDuelRig()
	r.d.Rounds = 1
	policy := &ConsolePolicy{Console: r.f}
	r.d.Policy = policy
	sim, done := r.f.Respond, false
	r.f.Respond = func(cmd string) (string, error) {
		if strings.HasSuffix(cmd, "add duel_go") {
			r.s.round, r.s.armed, r.s.goAt = 1, true, r.clock.Now()
		}
		if r.s.armed && !done && strings.HasPrefix(cmd, "testfor @e[name=") {
			done = true
			r.clock.Sleep(2 * time.Minute)
		}
		return sim(cmd)
	}
	if rounds := r.run(t); rounds[0].Outcome != DuelTimeout {
		t.Errorf("round = %+v, want it scored", rounds[0])
	}
}
