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

	anyScore = "-2147483648..2147483647"

	lightCount  = 24
	lightRadius = 52
	lightGroup  = 3

	// reach covers the arena, the top of its outer wall included, which is
	// 120 blocks from the centre. farVolume is what a sound keeps for a
	// listener past its normal range; nearer ones hear it as before.
	reach     = 121
	farVolume = 0.4

	// liftReach is how far the lift's cage stands from the centre cell.
	liftReach = 2
	// cageRoof is how far above the floor the cage is closed, clear of the
	// tallest mob the lift carries standing on the raised platform.
	cageRoof = 6
	// liftTop is the platform's highest layer above the floor.
	liftTop = 2
	// markerTop is how high the column of light over a standing boss reaches.
	markerTop = 18

	// The reveal is what makes the boss impossible to miss: a slow climb, a
	// stand above the floor and a way back down.
	fadeWait  = 1500 * time.Millisecond
	layerBeat = time.Second
	standFor  = 4500 * time.Millisecond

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
	// Force lets Restore take over a lock that may still be a running show's.
	Force bool
	// Mob is the boss that will appear; the lift stays shut for one that does
	// not fit it. Empty runs the lift with nothing on it.
	Mob string
	// Name is what the boss is announced as; empty takes it from Mob.
	Name string

	Out     io.Writer
	Now     func() time.Time
	Sleep   func(time.Duration)
	Context context.Context

	// token is this run's mark in the lock.
	token int
	// parts is what this run has saved and recorded, and so may have changed.
	parts int
	// released is when the floor came back and the barriers went.
	released time.Time
	// releasing says the lock's removal has been sent.
	releasing bool
}

// fresh forgets an earlier run and takes a new mark.
func (e *Entrance) fresh() {
	e.token = rand.IntN(1<<30) + 1
	e.parts, e.releasing, e.released = 0, false, time.Time{}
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

func (e *Entrance) effectsAt() string { return e.near(reach) }

// sound plays a sound from a place to everyone in the arena.
func (e *Entrance) sound(name, from string, volume, pitch float64) string {
	return fmt.Sprintf("playsound %s %s %s %g %.2g %g", name, e.effectsAt(), from, volume, pitch, farVolume)
}

// shaft selects what is inside the open lift below floor level.
func (e *Entrance) shaft(sel string) string {
	o := e.Origin
	return fmt.Sprintf("@%sx=%d,y=%d,z=%d,dx=2,dy=1,dz=2]", sel, o.X-1, o.Y-2, o.Z-1)
}

// liftVolume selects everything on, in or over the lift and its cage.
func (e *Entrance) liftVolume(sel string) string {
	o := e.Origin
	return fmt.Sprintf("@%sx=%d,y=%d,z=%d,dx=%d,dy=%d,dz=%d]",
		sel, o.X-liftReach, o.Y-2, o.Z-liftReach, 2*liftReach, cageRoof+2, 2*liftReach)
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

// saves lists the boxes of the lights, the lift or both.
func (e *Entrance) saves(lights, lift bool) []saved {
	var all []saved
	// The lift goes first so that its cage comes down as soon as it can.
	if lift {
		o := e.Origin
		all = append(all, saved{
			name: showPrefix + "lift",
			from: Point{X: o.X - liftReach, Y: o.Y - 2, Z: o.Z - liftReach},
			to:   Point{X: o.X + liftReach, Y: o.Y + markerTop, Z: o.Z + liftReach},
		})
	}
	if lights {
		for i, c := range LightCells(e.Origin) {
			all = append(all, saved{name: fmt.Sprintf("%sl%d", showPrefix, i), from: c, to: c})
		}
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
	if err := e.prepare(lift); err != nil {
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
func (e *Entrance) prepare(lift bool) error {
	if _, err := e.send(e.loadArea()); err != nil {
		return err
	}
	if err := e.checkArena(e.Lights, lift); err != nil {
		return err
	}
	saves := e.saves(e.Lights, lift)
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
	parts := 0
	if e.Lights {
		parts |= partLights
	}
	if lift {
		parts |= partLift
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

// checkArena refuses to change anything where the arena is not: the lift and
// the lights need solid floor with open air over it, as the generator demands.
// The conditions go to the server in a few long lines, which it answers far
// faster than a line a block.
func (e *Entrance) checkArena(lights, lift bool) error {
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
	if lift {
		var floor, open []Point
		o := e.Origin
		for x := o.X - liftReach; x <= o.X+liftReach; x++ {
			for z := o.Z - liftReach; z <= o.Z+liftReach; z++ {
				for y := o.Y - 3; y <= o.Y+markerTop; y++ {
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
	if lights {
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
	return fmt.Errorf("arena: there is no arena to change at %d %d %d: the floor under the lift and lights must be solid with open air above, so nothing was changed",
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
		e.sound("mob.warden.heartbeat", centre, 4, 0.6),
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
			e.sound("note.pling", centre, 4, pitch))
		if err := e.step(showStep+100*time.Millisecond, cmds...); err != nil {
			return err
		}
	}
	var dark []string
	for _, s := range e.saves(true, false) {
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
		e.sound("random.explode", centre, 4, 0.7),
		"camerashake add "+e.effectsAt()+" 0.5 1 positional",
	)
}

// rise opens the shaft inside a cage, has the boss summoned at the bottom and
// lifts it a layer at a time. The cage keeps players from falling in, and
// restore takes it away and puts the floor back.
func (e *Entrance) rise(appear func(at *Point)) error {
	// Darkness hid the climb; it needs a moment to leave the screen.
	if _, err := e.send("effect " + e.effectsAt() + " darkness 0"); err != nil {
		return err
	}
	e.sleep(fadeWait)
	outside := e.at(0, 1, -liftReach-3)
	if err := e.clearLift(outside); err != nil {
		return err
	}
	const r, top = liftReach, cageRoof
	fill := func(x0, y0, z0, x1, y1, z1 int, block string) string {
		return e.guard(fmt.Sprintf("fill %s %s %s", e.at(x0, y0, z0), e.at(x1, y1, z1), block))
	}
	centre := e.at(0, 1, 0)
	// Barriers hold everything in and cannot be seen. Players are moved in the
	// same write as they go up round the lift.
	err := e.step(showStep,
		"tp "+e.liftVolume("a[")+" "+outside,
		fill(-r, 1, -r, r, top-1, -r, "barrier"),
		fill(-r, 1, r, r, top-1, r, "barrier"),
		fill(-r, 1, 1-r, -r, top-1, r-1, "barrier"),
		fill(r, 1, 1-r, r, top-1, r-1, "barrier"),
		fill(-r, top, -r, r, top, r, "barrier"),
		fill(-1, -2, -1, 1, 0, 1, "air"),
		e.sound("tile.piston.in", centre, 4, 0.6),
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
	// Everything inside the barriers that is not a player is the boss.
	mobs := fmt.Sprintf("@e[type=!player,type=!item,x=%d,y=%d,z=%d,dx=2,dy=%d,dz=2]",
		e.Origin.X-1, e.Origin.Y-2, e.Origin.Z-1, top+1)
	players := "tp " + e.shaft("a[") + " " + outside
	// It is out of reach behind the barriers; the weakness keeps it from
	// reaching through them.
	if _, err := e.send("effect " + mobs + " weakness 30 255 true"); err != nil {
		return err
	}
	e.sleep(2 * showStep)
	move := func(layer, feet int, block string) error {
		cmds := []string{players, fill(-1, layer, -1, 1, layer, 1, block)}
		// Whatever stands on the platform moves in the same write as the layer
		// appears under it or leaves it.
		cmds = append(cmds, "tp "+mobs+" "+e.onPlatform(feet),
			e.sound("tile.piston.out", centre, 4, 0.6),
			"particle minecraft:campfire_smoke_particle "+e.at(0, feet, 0))
		return e.step(layerBeat, cmds...)
	}
	for dy := -2; dy <= liftTop; dy++ {
		// Bright against the sand and lit from below: a dark boss on a dark
		// platform is lost from across the floor.
		block := "red_concrete"
		if dy == liftTop {
			block = "sea_lantern"
		}
		if err := move(dy, dy+1, block); err != nil {
			return err
		}
	}
	var stand []string
	for _, x := range []int{-1, 1} {
		for _, z := range []int{-1, 1} {
			stand = append(stand, fill(x, liftTop+1, z, x, liftTop+1, z, "light_block_15"))
		}
	}
	// A column of light above the roof picks the boss out from across the arena.
	stand = append(stand,
		fill(0, cageRoof+2, 0, 0, markerTop, 0, `end_rod ["facing_direction"=1]`),
		e.sound("mob.enderdragon.growl", centre, 4, 0.8),
		"title "+e.effectsAt()+" title "+e.bossName(),
	)
	if err := e.step(standFor, stand...); err != nil {
		return err
	}
	if err := e.step(0, fill(0, cageRoof+2, 0, 0, markerTop, 0, "air")); err != nil {
		return err
	}
	for dy := liftTop; dy > 0; dy-- {
		if err := move(dy, dy, "air"); err != nil {
			return err
		}
	}
	_, err = e.send("effect " + mobs + " weakness 0")
	return err
}

// bossName is the on-screen line: one line, whatever the wave book calls it.
func (e *Entrance) bossName() string {
	name := e.Name
	if name == "" {
		words := strings.Split(strings.TrimPrefix(e.Mob, "minecraft:"), "_")
		for i, w := range words {
			if w != "" {
				words[i] = strings.ToUpper(w[:1]) + w[1:]
			}
		}
		name = strings.Join(words, " ")
	}
	if name = strings.Join(strings.Fields(name), " "); name == "" {
		return "The challenger"
	}
	return name
}

// clearLift moves everything off the lift. A client can report its old place
// for a moment after being moved, so it takes more than one try.
func (e *Entrance) clearLift(outside string) error {
	var out string
	for range clearTries {
		if _, err := e.send(
			"tp "+e.liftVolume("a[")+" "+outside,
			"tp "+e.liftVolume("e[type=!player,")+" "+outside,
		); err != nil {
			return err
		}
		e.sleep(showStep)
		var err error
		if out, err = e.send("testfor " + e.liftVolume("e[")); err != nil {
			return err
		}
		if strings.Contains(out, "No targets matched") {
			return e.stopped()
		}
	}
	return fmt.Errorf("something is still on it, so it stayed shut: %q", lastLine(out))
}

// onPlatform is the middle of the platform's top, in entity coordinates.
func (e *Entrance) onPlatform(dy int) string {
	return fmt.Sprintf("%g %d %g", float64(e.Origin.X)+0.5, e.Origin.Y+dy, float64(e.Origin.Z)+0.5)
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
		e.released = quiet.released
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
	saves := e.saves(e.parts&partLights != 0, e.parts&partLift != 0)
	cmds := []string{
		"tp " + e.shaft("a[") + " " + e.at(0, 1, -liftReach-3),
		"tp " + e.shaft("e[type=!player,") + " " + e.onPlatform(1),
		"effect " + e.effectsAt() + " darkness 0",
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
	e.released = e.now()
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
		Console: d.Console, Origin: d.Layout.Origin(), Lights: d.Show, Lift: d.Lift, Mob: s.Type, Name: s.Name,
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
	if e.Lift {
		// A boss held behind barriers has not started to fight.
		if d.fightFrom = e.released; d.fightFrom.IsZero() {
			d.fightFrom = d.now()
		}
	}
	return serr
}
