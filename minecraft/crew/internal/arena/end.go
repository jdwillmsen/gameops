package arena

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"
)

// Dimension ids as querytarget reports them.
const (
	dimOverworld = 0
	dimNether    = 1
	dimEnd       = 2
)

// dimensionNames are the names execute-in takes, by dimension id.
var dimensionNames = map[int]string{dimOverworld: "overworld", dimNether: "nether", dimEnd: "the_end"}

const (
	endDragon = "ender_dragon"
	// eyeHeight is how far above its feet querytarget reports a player.
	eyeHeight = 1.62
	// endGround is the highest a unit placed on the island stands; one above
	// it is still in the air over it.
	endGround = 75
	// endSquadZ puts the squad beside the exit portal, clear of its rim.
	endSquadZ = 24
	// endPlaceTries bounds how often a teleport is re-read and re-sent.
	endPlaceTries = 5

	entryPoll = 2 * time.Second
	// dyingListed outlasts the time testfor still finds a fatally hit dragon,
	// under five seconds.
	dyingListed = 6 * time.Second

	// dragonMark is the scoreboard objective a fought dragon is put on. Its
	// entry stays while the dragon is unloaded, over a restart too, and goes
	// when the dragon dies.
	dragonMark = "crew_dragon"
	// fightStamp is a second objective on which fightHolder, no player, holds a
	// number unique to the fight. A server killed without saving can lose a
	// dragon along with its entry, and then it has lost this number too.
	fightStamp  = "crew_dragon_run"
	fightHolder = "crew_dragon_fight"
	// dyingWait bounds how long a killed dragon keeps its entry, about 14 s
	// measured.
	dyingWait = 30 * time.Second
)

// ErrDragonLeft marks a fought dragon that is still on the scoreboard after
// every attempt to kill it.
var ErrDragonLeft = errors.New("an ender dragon a run fought is still alive where no command reaches it")

// endAreas keeps the whole of the dragon's flight loaded: a dragon outside
// every loaded chunk reads exactly like a dead one.
var endAreas = []Area{
	{X0: -160, Z0: -160, X1: -1, Z1: -1},
	{X0: 0, Z0: -160, X1: 159, Z1: -1},
	{X0: -160, Z0: 0, X1: -1, Z1: 159},
	{X0: 0, Z0: 0, X1: 159, Z1: 159},
}

// endPortalClear removes the exit portal a dead dragon leaves lit, which would
// carry a warrior striking a perched dragon home. The portal's height follows
// the terrain, so the fill covers every height the island can have.
const endPortalClear = "execute in the_end run fill -3 40 -3 3 90 3 air replace end_portal"

// UnitPlace is where a unit stood before the test moved it.
type UnitPlace struct {
	Dimension int
	// Position is the unit's feet.
	Position TargetPosition
}

// parseUnitPlace reads one player's querytarget reply.
func parseUnitPlace(out string) (UnitPlace, error) {
	for i := 0; i < len(out); i++ {
		if out[i] != '[' {
			continue
		}
		var targets []struct {
			Dimension *int           `json:"dimension"`
			Position  TargetPosition `json:"position"`
		}
		if err := json.NewDecoder(strings.NewReader(out[i:])).Decode(&targets); err != nil || len(targets) == 0 || targets[0].Dimension == nil {
			continue
		}
		p := targets[0].Position
		p.Y -= eyeHeight
		return UnitPlace{Dimension: *targets[0].Dimension, Position: p}, nil
	}
	return UnitPlace{}, fmt.Errorf("no querytarget JSON in %q", strings.TrimSpace(out))
}

// DragonTest fights the End's dragon with the squad Runs times, a unit
// bringing it back with end crystals in between. No dragon is made while one
// is alive. The squad is moved to the End and put
// back where it was on every way out.
type DragonTest struct {
	Console   Console
	Warriors  []string
	CrewNames []string
	Runs      int
	Timeout   time.Duration
	Poll      time.Duration
	// Settle is how long the End gets to load, and to spawn its own dragon,
	// before the dragons are counted.
	Settle time.Duration

	// Units, when set, supplies each warrior's own death count, which sees
	// deaths quicker than a poll.
	Units TotalsSource
	// Tasks places the crystals that respawn the dragon.
	Tasks UnitTasks
	// SummonFallback lets a run whose respawn failed summon a dragon instead,
	// which its record says. Without it the series stops there.
	SummonFallback bool

	// Lab and StateFile keep the squad's homes across runs that die; an
	// empty StateFile keeps them in memory only.
	Lab       string
	StateFile string

	Record   func(BossRecord) error
	Observer FightObserver

	Out   io.Writer
	Now   func() time.Time
	Sleep func(time.Duration)

	d    *Director
	rimY int
	// stamp is this fight's number on fightStamp.
	stamp int64
}

func (t *DragonTest) validate() error {
	if t.Console == nil {
		return fmt.Errorf("arena: no console")
	}
	if len(t.Warriors) == 0 {
		return fmt.Errorf("arena: a dragon test needs at least one warrior")
	}
	for _, w := range t.Warriors {
		if err := validateWarriorName(w); err != nil {
			return err
		}
		// Only units may be moved between dimensions.
		if !slices.Contains(t.CrewNames, w) {
			return fmt.Errorf("arena: warrior %q is not a crew name", w)
		}
	}
	if t.Timeout <= 0 {
		return fmt.Errorf("arena: timeout must be positive")
	}
	return nil
}

func (t *DragonTest) logf(format string, args ...any) {
	if t.Out != nil {
		fmt.Fprintf(t.Out, format+"\n", args...)
	}
}

func inEnd(cmd string) string { return "execute in the_end run " + cmd }

// locate reads where a unit is. Its error wraps ErrNoReply only when the server
// never answered: an answer with no position in it is a unit between death and
// respawn, and silence is not.
func (t *DragonTest) locate(name string) (UnitPlace, error) {
	cmd, err := rallyQueryCommand(name)
	if err != nil {
		return UnitPlace{}, err
	}
	var unreadable, silent error
	// Silence is given up on sooner: each wait for it is a long one, and the
	// fight's other checks stand behind it.
	for tries, quiet := 0, 0; tries < countTries && quiet < replyTries; tries++ {
		if err := t.d.interrupted(); err != nil {
			return UnitPlace{}, err
		}
		out, err := t.Console.Exec(cmd)
		if errors.Is(err, ErrNoReply) {
			t.logf("%v", err)
			silent, quiet = err, quiet+1
			continue
		}
		if err != nil {
			return UnitPlace{}, err
		}
		p, err := parseUnitPlace(out)
		if err == nil {
			return p, nil
		}
		unreadable = err
	}
	if unreadable == nil {
		unreadable = silent
	}
	return UnitPlace{}, fmt.Errorf("arena: locate %s: %w", name, unreadable)
}

// moveCommand moves whoever the selector matches.
func moveCommand(selector string, p UnitPlace) string {
	return fmt.Sprintf("execute as %s in %s run tp @s %.2f %.2f %.2f",
		selector, dimensionNames[p.Dimension], p.Position.X, p.Position.Y, p.Position.Z)
}

// place puts one warrior on the island beside the portal and confirms it
// landed. spreadplayers finds the ground, whose height differs by world.
func (t *DragonTest) place(name string, i int) error {
	x := squadOffsets[i%len(squadOffsets)]
	cmds := []string{
		// Covers the fall between the two teleports.
		fmt.Sprintf("effect %s slow_falling 5 0 true", fighter(name)),
		moveCommand(fighter(name), UnitPlace{Dimension: dimEnd, Position: TargetPosition{X: float64(x), Y: endGround, Z: endSquadZ}}),
		inEnd(fmt.Sprintf("spreadplayers %d %d 0 2 %s", x, endSquadZ, fighter(name))),
	}
	for range endPlaceTries {
		for _, cmd := range cmds {
			if _, err := t.d.exec(cmd); err != nil {
				return err
			}
		}
		t.d.sleep(time.Second)
		p, err := t.locate(name)
		if err != nil {
			return err
		}
		if p.Dimension == dimEnd && p.Position.Y < endGround {
			t.logf("arena: placed %s in the End", name)
			return nil
		}
	}
	return fmt.Errorf("arena: %s did not reach the ground in the End", name)
}

func (t *DragonTest) dragons() (int, error) {
	return t.d.countMobs("testfor @e[type="+endDragon+"]", "dragons")
}

// dragon leaves exactly one living dragon, with nothing to heal it, and says
// how it came to be there.
func (t *DragonTest) dragon(ctx context.Context) (string, error) {
	if _, err := t.d.exec(endPortalClear); err != nil {
		return "", err
	}
	n, err := t.dragons()
	if err != nil {
		return "", err
	}
	how := DragonAlive
	if n == 0 {
		how = DragonRespawned
		if err := t.respawn(ctx); err != nil {
			if i := t.d.interrupted(); i != nil {
				return "", i
			}
			if !t.SummonFallback {
				return "", fmt.Errorf("arena: the dragon was not respawned: %w", err)
			}
			// The crystals may have worked unseen, so only a count the server
			// answered adds a dragon.
			up, cerr := t.dragons()
			if cerr != nil {
				return "", errors.Join(err, cerr)
			}
			if up == 0 {
				t.logf("arena: SUMMON FALLBACK: the dragon was not respawned: %v", err)
				how = DragonSummoned
				if _, err := t.d.exec(inEnd("summon " + endDragon + " 0 90 20")); err != nil {
					return "", err
				}
				t.d.sleep(2 * time.Second)
			}
		}
		if n, err = t.dragons(); err != nil {
			return "", err
		}
	}
	if n != 1 {
		return "", fmt.Errorf("arena: %d ender dragons are alive, want exactly one", n)
	}
	if err := t.markDragon(); err != nil {
		return "", err
	}
	// Warriors cannot reach the tops of the pillars, and a respawn restores
	// every crystal there.
	for _, cmd := range []string{"kill @e[type=ender_crystal]", endPortalClear} {
		if _, err := t.d.exec(cmd); err != nil {
			return "", err
		}
	}
	return how, nil
}

// marked reports whether a dragon on the scoreboard still exists, loaded or
// not, and whether there is a scoreboard to say so. A reply that says neither
// is an error.
func (t *DragonTest) marked() (on, counted bool, err error) {
	out, err := ExecPatiently(t.Console, "scoreboard players test * "+dragonMark+" 1 1")
	switch {
	case err != nil:
	case strings.Contains(out, "is in range 1 to 1"):
		return true, true, nil
	case strings.Contains(out, "No "+dragonMark+" score for"),
		strings.Contains(out, "There are no tracked players"):
		return false, true, nil
	case strings.Contains(out, "No objective was found by the name '"+dragonMark+"'"):
		return false, false, nil
	default:
		err = fmt.Errorf("unreadable reply %q", strings.TrimSpace(out))
	}
	return false, false, fmt.Errorf("arena: cannot tell whether a dragon is left: %w", err)
}

// died reports whether a dragon testfor no longer finds has died. Its entry
// goes then, and stays on one that is only out of sight.
func (t *DragonTest) died() (bool, error) {
	for start := t.d.now(); ; t.d.sleep(entryPoll) {
		if err := t.d.interrupted(); err != nil {
			return false, err
		}
		on, counted, err := t.marked()
		switch {
		case err != nil:
			return false, err
		case !counted:
			t.logf("arena: testfor finds no dragon, but the %s objective is gone, so nothing says it died", dragonMark)
			return false, nil
		case !on:
			// Read after the entry: a server lost and back since then has lost
			// the number by now.
			held, err := t.stamped()
			if err == nil && !held {
				t.logf("arena: testfor finds no dragon and %s holds no entry, but %s no longer holds this fight's number %d, as after a server killed without saving", dragonMark, fightStamp, t.stamp)
			}
			return held, err
		case t.d.now().Sub(start) >= dyingWait:
			t.logf("arena: testfor finds no dragon, but %s still holds its entry after %s", dragonMark, dyingWait)
			return false, nil
		}
	}
}

// markDragon puts the dragon about to be fought on the scoreboard, so that no
// run can lose it unnoticed.
func (t *DragonTest) markDragon() error {
	for _, cmd := range []string{
		"scoreboard objectives add " + dragonMark + " dummy",
		"scoreboard players set @e[type=" + endDragon + "] " + dragonMark + " 1",
	} {
		if _, err := t.d.exec(cmd); err != nil {
			return err
		}
	}
	on, _, err := t.marked()
	if err == nil && !on {
		err = errors.New("arena: the dragon did not go on the scoreboard")
	}
	if err != nil {
		return err
	}
	// Written after the entry, so that no save holds it and not the entry.
	t.stamp = t.d.now().Unix()
	for _, cmd := range []string{
		"scoreboard objectives add " + fightStamp + " dummy",
		fmt.Sprintf("scoreboard players set %s %s %d", fightHolder, fightStamp, t.stamp),
	} {
		if _, err := t.d.exec(cmd); err != nil {
			return err
		}
	}
	held, err := t.stamped()
	if err == nil && !held {
		err = errors.New("arena: the fight's number did not go on the scoreboard")
	}
	return err
}

// stamped reports whether the scoreboard still holds this fight's number.
func (t *DragonTest) stamped() (bool, error) {
	out, err := ExecPatiently(t.Console, fmt.Sprintf("scoreboard players test %s %s %d %d", fightHolder, fightStamp, t.stamp, t.stamp))
	if err != nil {
		return false, fmt.Errorf("arena: cannot read the fight's number: %w", err)
	}
	return strings.Contains(out, fmt.Sprintf("Score %d is in range %d to %d", t.stamp, t.stamp, t.stamp)), nil
}

// killAndWait kills every loaded dragon and reports whether no marked one is
// left once a dying one has had time to go.
func (t *DragonTest) killAndWait() (bool, error) {
	if _, err := t.d.exec("kill @e[type=" + endDragon + "]"); err != nil {
		return false, err
	}
	for start := t.d.now(); ; t.d.sleep(entryPoll) {
		on, _, err := t.marked()
		if err != nil || !on {
			return err == nil, err
		}
		if t.d.now().Sub(start) >= dyingWait {
			return false, nil
		}
	}
}

// removeDragon kills the dragon a fight left alive, and reports whether it is
// gone. A kill reaches nothing outside the loaded chunks and calls that no
// error, so one that is still on the scoreboard gets the End loaded again and a
// second kill.
func (t *DragonTest) removeDragon() (bool, error) {
	if gone, err := t.killAndWait(); err != nil || gone {
		return gone, err
	}
	if err := t.loadEnd(); err != nil {
		return false, err
	}
	t.d.sleep(t.Settle)
	return t.killAndWait()
}

// Run moves the squad to the End, fights Runs times and puts every unit back.
// Like BossTest.Run it ends with a NotAloneError when a player outside the
// crew is or comes online.
func (t *DragonTest) Run(ctx context.Context) (done []BossRecord, err error) {
	if err := t.validate(); err != nil {
		return nil, err
	}
	if err := CheckAlone(t.Console, t.CrewNames); err != nil {
		return nil, err
	}
	if err := refuseDraining(t.Console, t.Warriors); err != nil {
		return nil, err
	}
	t.d = &Director{Console: t.Console, Out: t.Out, Now: t.Now, Sleep: t.Sleep, Interrupt: ctx}

	// Read before anything moves, so a unit that is missing stops the test
	// with nothing to undo.
	homes, left, err := t.homes()
	if err != nil {
		return nil, err
	}

	wounded := left
	// The kill reaches nothing while the End is unloaded, so until the step
	// below has run with it loaded, the next run has to try again.
	unchecked := left
	defer func() {
		t.d.cleaning = true
		dragonLeft := unchecked
		if wounded {
			// The next run's first dragon must be a whole one.
			t.logf("arena: killing the dragon the last fight left alive")
			gone, e := t.removeDragon()
			if !gone && e == nil {
				e = fmt.Errorf("arena: %w; the next run does not start until it is gone", ErrDragonLeft)
			}
			err = errors.Join(err, e)
			dragonLeft = dragonLeft || !gone
		}
		homes.Leftover = &dragonLeft
		err = errors.Join(err, t.restore(homes))
		for i := range endAreas {
			_, _ = t.d.exec(inEnd("tickingarea remove " + dragonAreaName(i)))
		}
	}()
	if err := t.loadEnd(); err != nil {
		return nil, err
	}
	// The squad goes first: an End no player has entered has not spawned its
	// own dragon yet, and summoning then would make two.
	for i, name := range t.Warriors {
		if err := t.place(name, i); err != nil {
			return nil, err
		}
	}
	t.d.sleep(t.Settle)

	// An earlier run that died, or could not reach its dragon, may have left it
	// wounded. The scoreboard says so even when the state file does not.
	on, _, err := t.marked()
	if err != nil {
		return nil, err
	}
	if left || on {
		t.logf("arena: killing any dragon an earlier run left alive")
		gone, err := t.removeDragon()
		if err != nil {
			return nil, err
		}
		if !gone {
			// Trying again on the way out would only repeat this.
			wounded = false
			return nil, fmt.Errorf("arena: not starting: %w; it may be outside the loaded areas, so have somebody in the End near it, "+
				"load where it may be with `execute in the_end run tickingarea add circle <x> 64 <z> 4 find`, "+
				"and look with `execute in the_end run testfor @e[type=%s]`; once it is dealt with, remove that area with "+
				"`execute in the_end run tickingarea remove find` and run `scoreboard objectives remove %s` and `scoreboard objectives remove %s`",
				ErrDragonLeft, endDragon, dragonMark, fightStamp)
		}
		t.d.sleep(t.Settle)
		unchecked = false
	}

	killed := true
	for run := 1; run <= max(t.Runs, 1); run++ {
		if err := t.d.interrupted(); err != nil {
			return done, err
		}
		if err := CheckAlone(t.Console, t.CrewNames); err != nil {
			return done, err
		}
		// A dragon the squad did not kill keeps its wounds; each run is
		// measured against a whole one.
		if !killed {
			gone, err := t.removeDragon()
			if err != nil {
				return done, err
			}
			if !gone {
				wounded, unchecked = false, true
				return done, fmt.Errorf("arena: stopping the series: %w", ErrDragonLeft)
			}
			t.d.sleep(t.Settle)
		}
		for i, name := range t.Warriors {
			if err := t.place(name, i); err != nil {
				return done, err
			}
		}
		rec, err := t.fight(ctx, run)
		var busy *NotAloneError
		failed := err != nil && !errors.As(err, &busy)
		// A fight that never started has nothing to record.
		if rec.Outcome == "" {
			return done, errors.Join(err, busyErr(busy))
		}
		killed = rec.Outcome == BossKilled
		wounded = !killed
		done = append(done, rec)
		if t.Record != nil {
			if e := t.Record(rec); e != nil {
				return done, errors.Join(err, e)
			}
		}
		if failed || busy != nil {
			return done, err
		}
	}
	return done, nil
}

// loadEnd keeps the dragon's flight loaded and confirms the server took every
// area: with one missing, the End unloads when the squad is dead, and an
// unloaded dragon reads as a gone one.
func (t *DragonTest) loadEnd() error {
	for i, a := range endAreas {
		// A run that was killed leaves its areas, and an add would fail.
		for _, cmd := range []string{"tickingarea remove " + dragonAreaName(i), dragonAreaCommand(i, a)} {
			if _, err := t.d.exec(inEnd(cmd)); err != nil {
				return err
			}
		}
	}
	// A list nobody heard says nothing about the areas, so it is waited for.
	out, err := ExecPatiently(t.Console, "tickingarea list all-dimensions")
	if err != nil {
		return fmt.Errorf("arena: cannot confirm the End's ticking areas: %w", err)
	}
	for i := range endAreas {
		if !strings.Contains(out, dragonAreaName(i)) {
			return fmt.Errorf("arena: the server did not take ticking area %s (it allows ten)", dragonAreaName(i))
		}
	}
	return nil
}

func dragonAreaName(i int) string { return fmt.Sprintf("crew-dragon-%d", i) }

func dragonAreaCommand(i int, a Area) string {
	return fmt.Sprintf("tickingarea add %d 0 %d %d 0 %d %s", a.X0, a.Z0, a.X1, a.Z1, dragonAreaName(i))
}

// homeSlack is how far from its recorded place a returned unit may read.
const homeSlack = 3.0

func isHome(p, home UnitPlace) bool {
	d := p.Position
	return p.Dimension == home.Dimension && math.Hypot(d.X-home.Position.X, d.Z-home.Position.Z) <= homeSlack &&
		math.Abs(d.Y-home.Position.Y) <= homeSlack
}

// restore returns every warrior to where it was and reports any it could not,
// keeping those on record for the next run.
func (t *DragonTest) restore(h homesFile) error {
	var errs []error
	for _, name := range t.Warriors {
		home := h.Homes[name]
		err := fmt.Errorf("arena: %s is not back where it was", name)
		for range endPlaceTries {
			if _, e := t.d.exec(moveCommand(anyState(name), home)); e != nil {
				err = e
				t.d.sleep(time.Second)
				continue
			}
			t.d.sleep(time.Second)
			if p, e := t.locate(name); e == nil && isHome(p, home) {
				t.logf("arena: returned %s", name)
				delete(h.Homes, name)
				err = nil
				break
			}
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(append(errs, t.saveHomes(h))...)
}

func (t *DragonTest) totals() map[string]UnitDamage {
	if t.Units == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), damageReadTimeout)
	defer cancel()
	totals, err := t.Units.Totals(ctx, t.Warriors)
	if err != nil {
		t.logf("arena: the units' death counts are unreadable: %v", err)
	}
	return totals
}

// unitDeaths is each warrior's own count of the fight's deaths, or false when
// any unit was not on one connection throughout.
func (t *DragonTest) unitDeaths(before, after map[string]UnitDamage) (map[string]int, bool) {
	deaths := map[string]int{"total": 0}
	for _, name := range t.Warriors {
		was, had := before[name]
		now, has := after[name]
		if !had || !has || was.SessionID == "" || now.SessionID != was.SessionID || now.Deaths < was.Deaths {
			return nil, false
		}
		deaths[name] = int(now.Deaths - was.Deaths)
		deaths["total"] += deaths[name]
	}
	return deaths, true
}

// unitPerches counts each warrior's perches of the fight between two readings,
// and matches them across the squad. A warrior not on one connection
// throughout, too old to report them, or with more than it keeps, is left out,
// and then so is the squad's count.
func (t *DragonTest) unitPerches(before, after map[string]UnitDamage) (map[string]PerchCount, *SquadPerches) {
	out := map[string]PerchCount{}
	var all []Perch
	for _, name := range t.Warriors {
		was, now := before[name], after[name]
		if was.Perches == nil || now.Perches == nil || was.SessionID == "" || now.SessionID != was.SessionID || now.Perches.Count < was.Perches.Count {
			continue
		}
		var c PerchCount
		var fresh uint64
		for _, p := range now.Perches.Latest {
			if p.N <= was.Perches.Count {
				continue
			}
			fresh++
			all = append(all, p)
			if !p.Portal {
				c.Elsewhere++
				continue
			}
			c.Seen++
			if p.Reached {
				c.Reached++
			}
			if p.Hit {
				c.Hit++
			}
		}
		if fresh == now.Perches.Count-was.Perches.Count {
			out[name] = c
		}
	}
	if len(out) != len(t.Warriors) {
		return out, nil
	}
	return out, squadPerches(all)
}

// perchSlack is how far apart two warriors' sightings of one perch may lie, in
// milliseconds: their clocks and packets differ.
const perchSlack = 3000

// squadPerches joins sightings that overlap in time into one perch each.
func squadPerches(all []Perch) *SquadPerches {
	out := &SquadPerches{}
	for _, portal := range []bool{true, false} {
		var seen []Perch
		for _, p := range all {
			if p.Portal == portal {
				seen = append(seen, p)
			}
		}
		slices.SortFunc(seen, func(a, b Perch) int { return cmp.Compare(a.From, b.From) })
		var groups []Perch
		for _, p := range seen {
			if n := len(groups); n > 0 && p.From <= groups[n-1].To+perchSlack {
				groups[n-1].To = max(groups[n-1].To, p.To)
				groups[n-1].Reached = groups[n-1].Reached || p.Reached
				continue
			}
			groups = append(groups, p)
		}
		if !portal {
			out.Elsewhere = len(groups)
			continue
		}
		out.Seen = len(groups)
		for _, g := range groups {
			if !g.Reached {
				out.NobodyReached++
			}
		}
	}
	return out
}

// fight returns a BossAborted record together with the NotAloneError when a
// player outside the crew comes online during it.
func (t *DragonTest) fight(ctx context.Context, run int) (BossRecord, error) {
	how, err := t.dragon(ctx)
	if err != nil {
		return BossRecord{}, err
	}
	// A respawn leaves a unit at the portal.
	if how != DragonAlive {
		for i, name := range t.Warriors {
			if err := t.place(name, i); err != nil {
				return BossRecord{}, err
			}
		}
	}
	// Read after the respawn, so a death during it is not the fight's.
	before := t.totals()
	start := t.d.now()
	if t.Observer != nil {
		t.Observer.FightStart(start)
	}
	deaths := map[string]int{"total": 0}
	for _, name := range t.Warriors {
		deaths[name] = 0
	}
	away := map[string]bool{}
	// stranded warriors died and could not be sent back yet.
	stranded := map[string]bool{}
	poll := t.Poll
	if poll <= 0 {
		poll = 3 * time.Second
	}

	var busy *NotAloneError
	var failed error
	outcome, checked := "", start
	// stood is a result the squad had before anything failed.
	stood := false
	// The fight's end and the units' counts at it, where the looking that
	// follows is no part of the fight.
	var gone time.Time
	var atGone map[string]UnitDamage
	// settle records a fight whose dragon testfor stopped finding at a moment.
	settle := func(at time.Time, counts map[string]UnitDamage) {
		gone, atGone = at, counts
		outcome = BossUnknown
		died, err := t.died()
		switch {
		case err != nil:
			failed = err
		case died:
			outcome = BossKilled
			if t.Observer != nil {
				t.Observer.MobsKilled(1)
			}
		}
		// The wait is long enough for a player to join, and after the last run
		// nothing else would look.
		errors.As(CheckAlone(t.Console, t.CrewNames), &busy)
	}
poll:
	for outcome == "" {
		if err := t.d.interrupted(); err != nil {
			failed = err
			break
		}
		t.d.sleep(poll)
		if t.d.now().Sub(checked) >= playerCheckEvery {
			checked = t.d.now()
			if err := CheckAlone(t.Console, t.CrewNames); errors.As(err, &busy) {
				outcome = BossAborted
				break
			} else if err != nil {
				failed = err
				break
			}
		}
		// The dragon is read first: its death lights the exit portal, and a
		// warrior carried home by it did not die.
		n, err := t.dragons()
		if err != nil {
			failed = err
			break
		}
		if n == 0 {
			settle(t.d.now(), t.totals())
			break
		}
		down := 0
		var back []int
		for i, name := range t.Warriors {
			p, err := t.locate(name)
			// A silent console says nothing about the unit: it is neither up
			// nor down until the server answers.
			if errors.Is(err, ErrNoReply) {
				continue
			}
			// An answer with no position is a unit between death and respawn.
			if err == nil && p.Dimension == dimEnd && !stranded[name] {
				away[name] = false
				continue
			}
			down++
			if err != nil {
				continue
			}
			if !away[name] {
				away[name] = true
				deaths[name]++
				deaths["total"]++
				if t.Observer != nil {
					t.Observer.WarriorDied(name)
				}
				t.logf("arena: warrior %s died", name)
			}
			back = append(back, i)
		}
		switch {
		case down == len(t.Warriors):
			outcome = BossWipe
		case t.d.now().Sub(start) >= t.Timeout:
			outcome = BossTimeout
		}
		if outcome != "" {
			// A dragon that died as the fight ended is still listed for a few
			// seconds, so look once more. The fight itself ends here.
			stood = true
			earlier := outcome
			gone, atGone = t.d.now(), t.totals()
			t.d.sleep(dyingListed)
			n, err := t.dragons()
			switch {
			case err != nil:
				failed = err
			case n == 0:
				settle(gone, atGone)
				if failed != nil && outcome != BossKilled {
					outcome = earlier
				}
			}
			break
		}
		for _, i := range back {
			name := t.Warriors[i]
			err := t.place(name, i)
			if stop := t.d.interrupted(); stop != nil {
				failed = stop
				break poll
			}
			// It stays counted as down, and is sent again on the next poll,
			// unless silence is all that says it did not arrive.
			stranded[name] = err != nil && !errors.Is(err, ErrNoReply)
			if err != nil {
				t.logf("arena: %v", err)
			}
		}
	}
	if stop := t.d.interrupted(); failed == nil && stop != nil {
		failed = stop
	}
	// A dragon already read as dead stays a kill, however late the stop came.
	if failed != nil && outcome != BossKilled && !stood {
		outcome = BossFailed
	}

	after := atGone
	if gone.IsZero() {
		gone, after = t.d.now(), t.totals()
	}
	rec := BossRecord{
		TS:      start.UTC().Format(time.RFC3339),
		Boss:    endDragon,
		Effects: []string{},
		Outcome: outcome,
		Seconds: roundTenth(gone.Sub(start).Seconds()),
		Deaths:  deaths,
		Run:     run,
		Dragon:  how,
	}
	if own, ok := t.unitDeaths(before, after); ok {
		rec.Deaths = own
	}
	rec.Perches, rec.SquadPerches = t.unitPerches(before, after)
	for _, name := range t.Warriors {
		if c, ok := rec.Perches[name]; ok {
			t.logf("arena: run %d: %s perches seen %d, reached %d, hit %d, stops elsewhere %d", run, name, c.Seen, c.Reached, c.Hit, c.Elsewhere)
		}
	}
	if s := rec.SquadPerches; s != nil {
		t.logf("arena: run %d: squad perches %d, nobody reached %d", run, s.Seen, s.NobodyReached)
	}
	t.logf("arena: run %d: %s after %.1fs, %d deaths", run, outcome, rec.Seconds, rec.Deaths["total"])
	return rec, errors.Join(failed, busyErr(busy))
}
