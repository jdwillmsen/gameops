package arena

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The entrance is what happens before a boss: a light show round the floor and
// a 3 x 3 lift in the middle of it. Both change blocks only for a few seconds,
// and every block is first saved into the world with `structure save`, so what
// goes back is what was there, not what the generator planned.
//
// The lock is a scoreboard objective, which the server keeps across a restart
// along with the saves. It names its owner, and every command that changes or
// deletes anything runs only while that is still the sender: the server checks
// it in the same line, so a show that was taken over changes nothing more.
const (
	showObjective = "gameops_show"
	showArea      = ShowArea
	showPrefix    = "gameops:show_"

	// Scores of the lock. A gamertag cannot hold an underscore, so none of
	// these can be a player.
	scoreOwner = "show_owner"
	scoreStart = "show_start"
	scoreX     = "show_ox"
	scoreY     = "show_oy"
	scoreZ     = "show_oz"
	scoreParts = "show_parts"
	scoreOK    = "show_ok"

	partLights = 1
	partLift   = 2
	partPit    = 4
	knownParts = partLights | partLift | partPit

	anyScore = "-2147483648..2147483647"

	lightCount  = 24
	lightRadius = 52
	lightGroup  = 3

	// liftReach is how far the lift's cage stands from the centre cell.
	liftReach = 2
	// cageRoof is how far above the floor the cage is closed, clear of the
	// tallest mob the lift carries.
	cageRoof = 4

	// The server runs one console line a tick, so every line of a step costs
	// 50 ms: the counts above are what fits a show of this length.
	showStep = 400 * time.Millisecond

	// staleTicks is how old a lock must be before the next start takes it for
	// a dead director's: two minutes, several times a whole entrance.
	staleTicks = 2400

	loadTries   = 40
	arenaTries  = 10
	clearTries  = 4
	restoreWait = 5 * time.Second
)

// ShowArea is the ticking area an entrance holds while its blocks are changed.
const ShowArea = "gameops_show"

// ShowHeld reports whether an entrance holds the arena, running or cut short.
func ShowHeld(c Console) (bool, error) {
	out, err := c.Exec(testScore(scoreOwner))
	if err != nil {
		return false, err
	}
	switch {
	case scorePattern.MatchString(out), strings.Contains(out, "has no scores recorded"):
		return true, nil
	case strings.Contains(out, "No objective was found"), strings.Contains(out, "no tracked player"):
		return false, nil
	}
	return false, fmt.Errorf("arena: could not tell whether a show holds the arena: %q", strings.TrimSpace(out))
}

func testScore(who string) string {
	return fmt.Sprintf("scoreboard players test %s %s -2147483648 2147483647", who, showObjective)
}

// ErrShowRunning means another entrance holds the arena.
var ErrShowRunning = errors.New("arena: a show is already running: wait for it to finish. If its director is gone, `arenadirector show --restore` puts the blocks back once the lock is two minutes of game time old (--force sooner)")

var (
	errShowYoung   = errors.New("arena: the lock is under two minutes old, so its show may still be running: wait and run --restore again, or add --force if no director is running")
	errTakenOver   = errors.New("arena: another run took this show's lock; its blocks are that run's to put back")
	errNoLock      = errors.New("arena: there is no show lock")
	errOtherOrigin = errors.New("arena: the interrupted show is at another origin")
	errNewerParts  = errors.New("arena: the lock records blocks this build cannot put back, so it keeps the lock: restore with a newer build")
)

// liftCarries are the bosses that stand in a 3 x 3 shaft and do not wreck it.
// A warden has its own way out of the ground, a wither's arrival explodes, and
// the dragon and the ghast are far too wide; anything unlisted is left out.
var liftCarries = map[string]bool{
	"ravager": true, "iron_golem": true, "hoglin": true, "zoglin": true,
	"evocation_illager": true, "vindicator": true, "pillager": true, "piglin": true,
	"piglin_brute": true, "zombie": true, "husk": true, "drowned": true,
	"skeleton": true, "stray": true, "bogged": true, "wither_skeleton": true,
	"creeper": true, "enderman": true, "blaze": true, "witch": true, "breeze": true,
}

// LiftFits reports whether the lift can bring this mob up.
func LiftFits(mob string) bool { return liftCarries[strings.TrimPrefix(mob, "minecraft:")] }

// Entrance runs the show and the lift at one arena.
type Entrance struct {
	Console Console
	// Origin is the floor block in the middle of the arena, which differs
	// between the servers the arena stands on.
	Origin Point
	Lights bool
	Lift   bool
	// Leftovers has the pit take the waves' surviving mobs, which only the
	// director between two waves may say there are.
	Leftovers bool
	// Force lets Restore take over a lock that may still be a running show's.
	Force bool
	// Mob is the boss that will appear; the lift stays shut for one that does
	// not fit it. Empty runs the lift with nothing on it.
	Mob string

	Out     io.Writer
	Now     func() time.Time
	Sleep   func(time.Duration)
	Context context.Context

	// token is this run's mark in the lock.
	token int
	// parts is what this run has saved and recorded, and so may have changed.
	parts int
	// releasing says the lock's removal has been sent.
	releasing bool
}

// fresh forgets an earlier run and takes a new mark.
func (e *Entrance) fresh() {
	e.token = rand.IntN(1<<30) + 1
	e.parts, e.releasing = 0, false
}

// guard makes cmd run only while this run owns the lock.
func (e *Entrance) guard(cmd string) string {
	return fmt.Sprintf("execute if score %s %s matches %d run %s", scoreOwner, showObjective, e.token, cmd)
}

func (e *Entrance) logf(format string, args ...any) {
	if e.Out != nil {
		fmt.Fprintf(e.Out, format+"\n", args...)
	}
}

func (e *Entrance) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Entrance) stopped() error {
	if e.Context == nil {
		return nil
	}
	return e.Context.Err()
}

func (e *Entrance) sleep(d time.Duration) {
	switch {
	case d <= 0:
	case e.Sleep != nil:
		e.Sleep(d)
	case e.Context == nil:
		time.Sleep(d)
	default:
		select {
		case <-time.After(d):
		case <-e.Context.Done():
		}
	}
}

// send runs the commands in one write and waits for the replies. A late reply
// reads as an empty one.
func (e *Entrance) send(cmds ...string) (string, error) {
	out, err := ExecPatiently(e.Console, strings.Join(cmds, "\n"))
	if errors.Is(err, ErrNoReply) {
		e.logf("%v", err)
		return "", nil
	}
	return out, err
}

// sender is a console that can write without reading a reply back.
type sender interface{ Send(cmd string) error }

// step runs commands whose reply nothing reads, in the middle of the show,
// which a stop request ends.
func (e *Entrance) step(wait time.Duration, cmds ...string) error {
	if err := e.stopped(); err != nil {
		return err
	}
	from := e.now()
	var err error
	if s, ok := e.Console.(sender); ok {
		err = s.Send(strings.Join(cmds, "\n"))
	} else {
		_, err = e.send(cmds...)
	}
	if err != nil {
		return err
	}
	e.sleep(wait - e.now().Sub(from))
	return e.stopped()
}

func (e *Entrance) at(dx, dy, dz int) string {
	return fmt.Sprintf("%d %d %d", e.Origin.X+dx, e.Origin.Y+dy, e.Origin.Z+dz)
}

func (e *Entrance) near(radius int) string {
	return fmt.Sprintf("@a[x=%d,y=%d,z=%d,r=%d]", e.Origin.X, e.Origin.Y, e.Origin.Z, radius)
}

func (e *Entrance) effectsAt() string { return e.near(90) }

// shaft selects what is inside an open hole, up to its floor layer.
func (e *Entrance) shaft(h hole, sel string) string {
	o := e.Origin
	return fmt.Sprintf("@%sx=%d,y=%d,z=%d,dx=2,dy=2,dz=2]", sel, o.X-1, o.Y-2, o.Z+h.dz-1)
}

// volume selects everything on, in or over a hole and its fence.
func (e *Entrance) volume(h hole, sel string) string {
	o := e.Origin
	return fmt.Sprintf("@%sx=%d,y=%d,z=%d,dx=%d,dy=%d,dz=%d]",
		sel, o.X-liftReach, o.Y-2, o.Z+h.dz-liftReach, 2*liftReach, cageRoof+2, 2*liftReach)
}

// outside is where a player is moved to from a hole.
func (e *Entrance) outside(h hole) string { return e.at(0, 1, h.dz-liftReach-3) }

func (e *Entrance) fill(x0, y0, z0, x1, y1, z1 int, block string) string {
	return e.guard(fmt.Sprintf("fill %s %s %s", e.at(x0, y0, z0), e.at(x1, y1, z1), block))
}

// LightCells are the floor blocks of the show's ring, in the order they light.
func LightCells(o Point) []Point {
	cells := make([]Point, lightCount)
	for i := range cells {
		a := 2 * math.Pi * float64(i) / lightCount
		cells[i] = Point{
			X: o.X + int(math.Round(lightRadius*math.Cos(a))),
			Y: o.Y,
			Z: o.Z + int(math.Round(lightRadius*math.Sin(a))),
		}
	}
	return cells
}

type saved struct {
	name     string
	from, to Point
}

// saves lists the boxes of the parts given.
func (e *Entrance) saves(parts int) []saved {
	var all []saved
	// The holes go first so that a cage comes down as soon as it can.
	for _, h := range holes(parts) {
		name := showPrefix + "lift"
		if h == pitHole {
			name = showPrefix + "pit"
		}
		o := e.Origin
		all = append(all, saved{
			name: name,
			from: Point{X: o.X - liftReach, Y: o.Y - 2, Z: o.Z + h.dz - liftReach},
			to:   Point{X: o.X + liftReach, Y: o.Y + cageRoof, Z: o.Z + h.dz + liftReach},
		})
	}
	if parts&partLights != 0 {
		for i, c := range LightCells(e.Origin) {
			all = append(all, saved{name: fmt.Sprintf("%sl%d", showPrefix, i), from: c, to: c})
		}
	}
	return all
}

// holes are the openings the parts include.
func holes(parts int) []hole {
	var all []hole
	if parts&partLift != 0 {
		all = append(all, liftHole)
	}
	if parts&partPit != 0 {
		all = append(all, pitHole)
	}
	return all
}

func (s saved) save() string {
	return fmt.Sprintf("structure save %s %d %d %d %d %d %d false disk",
		s.name, s.from.X, s.from.Y, s.from.Z, s.to.X, s.to.Y, s.to.Z)
}

func (s saved) load() string {
	return fmt.Sprintf("structure load %s %d %d %d", s.name, s.from.X, s.from.Y, s.from.Z)
}

// replyFor reports whether a line of out contains want followed by the whole
// name, so that l1's answer is not read as l12's.
func replyFor(out, want, name string) bool {
	return regexp.MustCompile(want + regexp.QuoteMeta(name) + `(\s|$)`).MatchString(out)
}

// Play runs the entrance and calls summon once, at the moment the boss should
// appear: with the foot of the shaft when the lift is carrying it, and with nil
// when it should appear where it normally does. summon still runs, with nil,
// when the show cannot, so a fight never waits on it; only a stop request
// leaves it uncalled. A nil summon runs the show alone.
func (e *Entrance) Play(summon func(at *Point)) (err error) {
	called := false
	appear := func(at *Point) {
		called = true
		if summon != nil {
			summon(at)
		}
	}
	defer func() {
		if !called && e.stopped() == nil {
			appear(nil)
		}
	}()
	if e.Console == nil {
		return fmt.Errorf("arena: no console")
	}
	if !e.Lights && !e.Lift {
		return nil
	}
	e.fresh()
	if err := e.acquire(); err != nil {
		return err
	}
	// Runs before the fallback summon above, so the lift is shut again before
	// anything is summoned on the floor.
	defer func() {
		if rerr := e.restore(); rerr != nil {
			err = errors.Join(err, rerr)
		}
	}()
	lift := e.Lift && (e.Mob == "" || LiftFits(e.Mob))
	if e.Lift && !lift {
		e.logf("arena: %s does not go on the lift; it appears on the floor", e.Mob)
	}
	parts := 0
	if e.Lights {
		parts |= partLights
	}
	if lift {
		parts |= partLift
	}
	if err := e.prepare(parts); err != nil {
		return err
	}
	if e.Lights {
		if err := e.lightShow(); err != nil {
			return fmt.Errorf("arena: show: %w", err)
		}
	}
	if !lift {
		return nil
	}
	if err := e.stopped(); err != nil {
		return err
	}
	if err := e.rise(appear); err != nil {
		return fmt.Errorf("arena: lift: %w", err)
	}
	return nil
}

// acquire takes the lock, or leaves nothing behind.
func (e *Entrance) acquire() error {
	err := e.lock()
	// The claim may have landed before the failure. Nothing has changed yet,
	// so this only drops a lock that would block for two minutes, and does
	// nothing if the lock is somebody else's.
	if err != nil && !errors.Is(err, ErrShowRunning) && e.owned() == nil {
		err = errors.Join(err, e.restore())
	}
	return err
}

func (e *Entrance) lock() error {
	for try := 0; ; try++ {
		// The reply is not relied on: who holds the lock is read back.
		if _, err := e.send("scoreboard objectives add " + showObjective + " dummy"); err != nil {
			return err
		}
		mine, err := e.claim(0, false)
		if errors.Is(err, errNoLock) {
			return fmt.Errorf("arena: could not take the show lock")
		}
		if err != nil || mine {
			return err
		}
		if try > 0 || !e.stale() {
			return ErrShowRunning
		}
		e.logf("arena: putting back what an interrupted show left")
		old := *e
		if err := old.Restore(); err != nil {
			return err
		}
	}
}

// claim makes this run the owner, provided the lock still has the owner it was
// last seen with, or none. The server decides it line by line, so of two
// claimants one wins.
func (e *Entrance) claim(old int, owned bool) (bool, error) {
	now, err := e.gametime()
	if err != nil {
		return false, err
	}
	when := fmt.Sprintf("unless score %s %s matches %s", scoreOwner, showObjective, anyScore)
	if owned {
		when = fmt.Sprintf("if score %s %s matches %d", scoreOwner, showObjective, old)
	}
	set := func(who string, v int) string {
		return fmt.Sprintf("execute %s run scoreboard players set %s %s %d", when, who, showObjective, v)
	}
	if _, err := e.send(set(scoreStart, now), set(scoreOwner, e.token)); err != nil {
		return false, err
	}
	got, ok, err := e.score(scoreOwner)
	return ok && got == e.token, err
}

// owned is nil while the lock is this run's.
func (e *Entrance) owned() error {
	got, ok, err := e.score(scoreOwner)
	switch {
	case err != nil:
		return err
	case !ok || got != e.token:
		return errTakenOver
	}
	return nil
}

var gametimePattern = regexp.MustCompile(`Gametime is (\d+)`)

func (e *Entrance) gametime() (int, error) {
	out, err := e.send("time query gametime")
	if err != nil {
		return 0, err
	}
	m := gametimePattern.FindStringSubmatch(out)
	if m == nil {
		return 0, fmt.Errorf("arena: could not read the game time: %q", strings.TrimSpace(out))
	}
	return strconv.Atoi(m[1])
}

var scorePattern = regexp.MustCompile(`Score (-?\d+) is`)

// score reads one of the lock's scores. Only the server saying so counts as
// there being none: a lost reply is an error.
func (e *Entrance) score(who string) (int, bool, error) {
	out, err := e.send(testScore(who))
	if err != nil {
		return 0, false, err
	}
	if m := scorePattern.FindStringSubmatch(out); m != nil {
		v, err := strconv.Atoi(m[1])
		return v, err == nil, err
	}
	switch {
	case strings.Contains(out, "has no scores recorded"), strings.Contains(out, "no tracked player"):
		return 0, false, nil
	case strings.Contains(out, "No objective was found"):
		return 0, false, errNoLock
	}
	return 0, false, fmt.Errorf("arena: no answer about %s: %q", who, strings.TrimSpace(out))
}

// stale reads a lock with no start time as live: it may be one being taken.
func (e *Entrance) stale() bool {
	start, ok, err := e.score(scoreStart)
	if err != nil || !ok {
		return false
	}
	now, err := e.gametime()
	return err == nil && now-start > staleTicks
}

// loadArea keeps the chunks of every changed block loaded. A leftover area
// under this name is the same area, so a refusal to add it twice is fine.
func (e *Entrance) loadArea() string {
	const reach = lightRadius + 1
	o := e.Origin
	return fmt.Sprintf("tickingarea add %d 0 %d %d 0 %d %s", o.X-reach, o.Z-reach, o.X+reach, o.Z+reach, showArea)
}

// prepare loads the chunks, checks the arena is there, saves every block about
// to change and writes all of that to disk. Nothing may be changed before it
// returns.
func (e *Entrance) prepare(parts int) error {
	if _, err := e.send(e.loadArea()); err != nil {
		return err
	}
	if err := e.checkArena(parts); err != nil {
		return err
	}
	saves := e.saves(parts)
	var cmds []string
	for _, s := range saves {
		cmds = append(cmds, e.guard(s.save()))
	}
	var out string
	missing := len(saves)
	for try := 0; missing > 0 && try < loadTries; try++ {
		if try > 0 {
			e.sleep(time.Second)
		}
		if err := e.stopped(); err != nil {
			return err
		}
		var err error
		if out, err = e.send(cmds...); err != nil {
			return err
		}
		missing = 0
		for _, s := range saves {
			if !replyFor(out, "Saved a structure with name ", s.name) {
				missing++
			}
		}
	}
	if missing > 0 {
		return fmt.Errorf("arena: could not save the blocks first, so nothing was changed: %q", lastLine(out))
	}
	if err := e.record(map[string]int{scoreX: e.Origin.X, scoreY: e.Origin.Y, scoreZ: e.Origin.Z, scoreParts: parts}); err != nil {
		return err
	}
	e.parts = parts
	// A crash mid-show must find the saves and the lock.
	return e.saveWorld()
}

// record writes scores into the lock and reads each back.
func (e *Entrance) record(scores map[string]int) error {
	names := slices.Sorted(maps.Keys(scores))
	var cmds []string
	for _, who := range names {
		cmds = append(cmds, e.guard(fmt.Sprintf("scoreboard players set %s %s %d", who, showObjective, scores[who])))
	}
	if _, err := e.send(cmds...); err != nil {
		return err
	}
	for _, who := range names {
		got, ok, err := e.score(who)
		if err != nil {
			return err
		}
		if !ok || got != scores[who] {
			return fmt.Errorf("arena: the show lock did not take %s", who)
		}
	}
	return nil
}

// checkArena refuses to change anything where the arena is not: the holes and
// the lights need solid floor with open air over it, as the generator demands.
// The conditions go to the server in a few long lines, which it answers far
// faster than a line a block.
func (e *Entrance) checkArena(parts int) error {
	var lines []string
	add := func(word string, cells []Point) {
		var b strings.Builder
		b.WriteString("execute")
		for _, c := range cells {
			fmt.Fprintf(&b, " %s block %d %d %d air", word, c.X, c.Y, c.Z)
		}
		fmt.Fprintf(&b, " run scoreboard players add %s %s 1", scoreOK, showObjective)
		lines = append(lines, b.String())
	}
	for _, h := range holes(parts) {
		var floor, open []Point
		o := e.Origin
		o.Z += h.dz
		for x := o.X - liftReach; x <= o.X+liftReach; x++ {
			for z := o.Z - liftReach; z <= o.Z+liftReach; z++ {
				for y := o.Y - 3; y <= o.Y+cageRoof; y++ {
					if c := (Point{X: x, Y: y, Z: z}); y <= o.Y {
						floor = append(floor, c)
					} else {
						open = append(open, c)
					}
				}
			}
		}
		add("unless", floor)
		add("if", open)
	}
	if parts&partLights != 0 {
		floor := LightCells(e.Origin)
		open := slices.Clone(floor)
		for i := range open {
			open[i].Y++
		}
		add("unless", floor)
		add("if", open)
	}
	cmds := append([]string{e.guard(fmt.Sprintf("scoreboard players set %s %s 0", scoreOK, showObjective))}, lines...)
	// The chunks may still be loading, so a short count is asked again.
	for try := range arenaTries {
		if try > 0 {
			e.sleep(time.Second)
		}
		if err := e.stopped(); err != nil {
			return err
		}
		if _, err := e.send(cmds...); err != nil {
			return err
		}
		met, ok, err := e.score(scoreOK)
		if err != nil {
			return err
		}
		if ok && met == len(lines) {
			return nil
		}
	}
	return fmt.Errorf("arena: there is no arena to change at %d %d %d: the floor under the lift, pit and lights must be solid with open air above, so nothing was changed",
		e.Origin.X, e.Origin.Y, e.Origin.Z)
}

// saveWorld gets the world as it stands onto disk.
func (e *Entrance) saveWorld() error {
	d := &Director{Console: e.Console, Sleep: e.sleep, Out: e.Out}
	if !d.saveWorld() {
		return fmt.Errorf("arena: the world could not be written to disk")
	}
	return nil
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return lines[len(lines)-1]
}

func (e *Entrance) lightShow() error {
	cells := LightCells(e.Origin)
	centre := e.at(0, 1, 0)
	err := e.step(1200*time.Millisecond,
		"effect "+e.effectsAt()+" darkness 16 0 true",
		"title "+e.effectsAt()+" actionbar Something stirs below",
		"playsound mob.warden.heartbeat "+e.effectsAt()+" "+centre+" 4 0.6",
	)
	if err != nil {
		return err
	}
	light := func(from, to int) []string {
		var cmds []string
		for _, c := range cells[from:to] {
			cmds = append(cmds, e.guard(fmt.Sprintf("setblock %d %d %d sea_lantern", c.X, c.Y, c.Z)))
		}
		return cmds
	}
	for i := 0; i < lightCount; i += lightGroup {
		pitch := 0.6 + 1.2*float64(i)/lightCount
		cmds := append(light(i, i+lightGroup),
			fmt.Sprintf("playsound note.pling %s %s 4 %.2f", e.effectsAt(), centre, pitch))
		if err := e.step(showStep+100*time.Millisecond, cmds...); err != nil {
			return err
		}
	}
	var dark []string
	for _, s := range e.saves(partLights) {
		dark = append(dark, e.guard(s.load()))
	}
	// The ring goes out and comes back, each running round it by itself.
	if err := e.step(2*time.Second, dark...); err != nil {
		return err
	}
	if err := e.step(2*time.Second, light(0, lightCount)...); err != nil {
		return err
	}
	return e.step(time.Second,
		"particle minecraft:huge_explosion_emitter "+e.at(0, 2, 0),
		"particle minecraft:knockback_roar_particle "+e.at(0, 1, 0),
		"playsound random.explode "+e.effectsAt()+" "+centre+" 4 0.7",
		"camerashake add "+e.effectsAt()+" 0.5 1 positional",
	)
}

// rise opens the shaft inside a cage, has the boss summoned at the bottom and
// lifts it a layer at a time. The cage keeps players from falling in, and
// restore takes it away and puts the floor back.
func (e *Entrance) rise(appear func(at *Point)) error {
	h := liftHole
	outside := e.outside(h)
	if err := e.clear(h, outside); err != nil {
		return err
	}
	const r, top = liftReach, cageRoof
	fill := e.fill
	// Players are moved in the same write as the cage goes up round the lift.
	err := e.step(showStep,
		"tp "+e.volume(h, "a[")+" "+outside,
		fill(-r, 1, -r, r, top-1, -r, "iron_bars"),
		fill(-r, 1, r, r, top-1, r, "iron_bars"),
		fill(-r, 1, 1-r, -r, top-1, r-1, "iron_bars"),
		fill(r, 1, 1-r, r, top-1, r-1, "iron_bars"),
		fill(-r, top, -r, r, top, r, "iron_bars"),
		fill(-1, -2, -1, 1, 0, 1, "air"),
		"playsound tile.piston.in "+e.effectsAt()+" "+e.at(0, 1, 0)+" 4 0.6",
	)
	if err != nil {
		return err
	}
	// A boss summoned into a shaft another run has shut would be buried.
	if err := e.owned(); err != nil {
		return err
	}
	foot := Point{X: e.Origin.X, Y: e.Origin.Y - 2, Z: e.Origin.Z}
	appear(&foot)
	e.sleep(2 * showStep)
	for dy := -2; dy <= 0; dy++ {
		block := "polished_deepslate"
		if dy == 0 {
			block = "gilded_blackstone"
		}
		// Whatever stands on the platform is moved up in the same tick as the
		// layer appears under it.
		err := e.step(showStep,
			"tp "+e.shaft(h, "a[")+" "+outside,
			fill(-1, dy, -1, 1, dy, 1, block),
			fmt.Sprintf("tp @e[type=!player,type=!item,x=%d,y=%d,z=%d,dx=2,dy=%d,dz=2] %s",
				e.Origin.X-1, e.Origin.Y-2, e.Origin.Z-1, dy+2, e.onPlatform(h, dy+1)),
			"playsound tile.piston.out "+e.effectsAt()+" "+e.at(0, 1, 0)+" 4 0.6",
			"particle minecraft:campfire_smoke_particle "+e.at(0, 1, 0),
		)
		if err != nil {
			return err
		}
	}
	e.sleep(showStep)
	return nil
}

// clear moves everything off a hole. A client can report its old place for a
// moment after being moved, so it takes more than one try.
func (e *Entrance) clear(h hole, outside string) error {
	var out string
	for range clearTries {
		if _, err := e.send(
			"tp "+e.volume(h, "a[")+" "+outside,
			"tp "+e.volume(h, "e[type=!player,")+" "+outside,
		); err != nil {
			return err
		}
		e.sleep(showStep)
		var err error
		if out, err = e.send("testfor " + e.volume(h, "e[")); err != nil {
			return err
		}
		if strings.Contains(out, "No targets matched") {
			return e.stopped()
		}
	}
	return fmt.Errorf("something is still on it, so it stayed shut: %q", lastLine(out))
}

// onPlatform is the middle of a hole, dy above the floor, in entity
// coordinates.
func (e *Entrance) onPlatform(h hole, dy int) string {
	return fmt.Sprintf("%g %d %g", float64(e.Origin.X)+0.5, e.Origin.Y+dy, float64(e.Origin.Z+h.dz)+0.5)
}

// Restore puts back what an interrupted entrance left, and releases the lock.
// It does nothing when no lock is held, and leaves one that may be a running
// show's alone unless forced.
func (e *Entrance) Restore() error {
	r := *e
	r.fresh()
	old, owned, err := r.score(scoreOwner)
	if errors.Is(err, errNoLock) {
		return nil
	}
	if err != nil {
		return err
	}
	if owned && !r.Force && !r.stale() {
		return errShowYoung
	}
	if err := r.sameOrigin(); err != nil {
		return err
	}
	// The chunks must be loaded for a block to go back.
	if _, err := r.send(r.loadArea()); err != nil {
		return err
	}
	mine, err := r.claim(old, owned)
	if err != nil {
		return err
	}
	if !mine {
		return ErrShowRunning
	}
	// Read once nobody else can write it. No record means nothing was changed.
	if r.parts, _, err = r.score(scoreParts); err != nil {
		return err
	}
	if err := r.sameOrigin(); err != nil {
		return err
	}
	return r.restore()
}

// sameOrigin refuses to load saves anywhere but where they were taken.
func (e *Entrance) sameOrigin() error {
	parts, _, err := e.score(scoreParts)
	if err != nil || parts == 0 {
		return err
	}
	if parts&^knownParts != 0 {
		return fmt.Errorf("%w (%s is %d)", errNewerParts, scoreParts, parts)
	}
	for _, c := range []struct {
		who  string
		want int
	}{{scoreX, e.Origin.X}, {scoreY, e.Origin.Y}, {scoreZ, e.Origin.Z}} {
		got, ok, err := e.score(c.who)
		if err != nil {
			return err
		}
		if !ok || got != c.want {
			return fmt.Errorf("%w: %s is %d, not %d", errOtherOrigin, c.who, got, c.want)
		}
	}
	return nil
}

// restore runs even after a stop request, and waits out a server restart: the
// lock is only dropped once every block is back.
func (e *Entrance) restore() error {
	quiet := *e
	quiet.Context = nil
	var err error
	for range loadTries {
		err = quiet.putBack()
		if err == nil || errors.Is(err, errTakenOver) {
			return err
		}
		quiet.sleep(restoreWait)
	}
	return fmt.Errorf("arena: blocks may still be changed; run `arenadirector show --restore` at the same origin. If a save is gone for good, rebuild those blocks, then `scoreboard objectives remove %s`: %w", showObjective, err)
}

func (e *Entrance) putBack() error {
	if err := e.owned(); err != nil {
		if errors.Is(err, errNoLock) {
			// Gone because this run removed it and the reply was lost.
			if e.releasing {
				return nil
			}
			return errTakenOver
		}
		return err
	}
	if err := e.loadSaves(); err != nil {
		return err
	}
	// The saves are left in the world. The server writes a structure delete to
	// disk at once but blocks and scores only later, so after a crash a
	// deleted save could be missing while the show's blocks are still there.
	// The next run overwrites them, and only a lock makes them load.
	e.releasing = true
	out, err := e.send(e.guard("tickingarea remove "+showArea), e.guard("scoreboard objectives remove "+showObjective))
	if err != nil {
		return err
	}
	if !strings.Contains(out, "Removed objective") && !strings.Contains(out, "No objective was found") {
		return fmt.Errorf("arena: the show lock is still held: %q", lastLine(out))
	}
	return nil
}

// loadSaves puts back what was recorded as saved, and asks for the world to be
// written to disk while the lock still says what to undo.
func (e *Entrance) loadSaves() error {
	if e.parts == 0 {
		return nil
	}
	saves := e.saves(e.parts)
	cmds := []string{"effect " + e.effectsAt() + " darkness 0"}
	// Moved in the same write as the floor goes back, ahead of it.
	for _, h := range holes(e.parts) {
		cmds = append(cmds,
			"tp "+e.shaft(h, "e[type=!player,")+" "+e.onPlatform(h, 1),
			"tp "+e.shaft(h, "a[")+" "+e.outside(h),
		)
	}
	for _, s := range saves {
		cmds = append(cmds, e.guard(s.load()))
	}
	out, err := e.send(cmds...)
	if err != nil {
		return err
	}
	// Anything but "Loaded" means the block is not back: not found, or queued
	// until the chunks load.
	for _, s := range saves {
		if !replyFor(out, "Loaded a structure of name ", s.name) {
			return fmt.Errorf("arena: %s is not back: %q", s.name, lastLine(out))
		}
	}
	return e.saveWorld()
}

func (d *Director) spawnAny(s spawn) error {
	if d.entering(s) {
		return d.spawnBoss(s)
	}
	return d.spawnWaveMob(s)
}

// entering reports whether a spawn is the boss that appears in the middle.
func (d *Director) entering(s spawn) bool {
	return (d.Show || d.Lift) && s.Boss && s.Point == d.Layout.Boss
}

// spawnBoss summons a boss behind its entrance. A show that fails is reported
// and the fight goes on.
func (d *Director) spawnBoss(s spawn) error {
	e := &Entrance{
		Console: d.Console, Origin: d.Layout.Origin(), Lights: d.Show, Lift: d.Lift, Mob: s.Type,
		Out: d.Out, Now: d.Now, Sleep: d.Sleep, Context: d.Interrupt,
	}
	var summoned bool
	var serr error
	if err := e.Play(func(at *Point) {
		if at != nil {
			s.Point = *at
		}
		summoned, serr = true, d.spawnWaveMob(s)
	}); err != nil {
		d.logf("%v", err)
	}
	if !summoned {
		return d.interrupted()
	}
	return serr
}
