package arena

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The entrance is what happens before a boss: a light show round the floor and
// a 3 x 3 lift in the middle of it. Both change blocks only for a few seconds,
// and every block is first saved into the world with `structure save`, so what
// goes back is what was there, not what the generator planned.
//
// The lock is a scoreboard objective because the server refuses a second one
// and keeps it across a restart, along with the saves.
const (
	showObjective = "gameops_show"
	showArea      = ShowArea
	showPrefix    = "gameops:show_"

	lightCount  = 24
	lightRadius = 52
	lightGroup  = 3

	// liftReach is how far the lift's cage stands from the centre cell.
	liftReach = 2

	// The server runs one console line a tick, so every line of a step costs
	// 50 ms: the counts above are what fits a show of this length.
	showStep = 400 * time.Millisecond

	// staleTicks is how old a lock must be before the next start takes it for
	// a dead director's: two minutes, several times a whole entrance.
	staleTicks = 2400

	loadTries   = 40
	clearTries  = 4
	restoreWait = 5 * time.Second
)

// ShowArea is the ticking area an entrance holds while its blocks are changed.
const ShowArea = "gameops_show"

// ShowHeld reports whether an entrance holds the arena, running or cut short.
func ShowHeld(c Console) (bool, error) {
	out, err := c.Exec("scoreboard players test #ox " + showObjective + " -2147483648 2147483647")
	if err != nil {
		return false, err
	}
	// Only a reply that shows the objective exists counts: a lock is taken a
	// moment before its origin is written.
	return scorePattern.MatchString(out) || strings.Contains(out, "has no scores recorded"), nil
}

// ErrShowRunning means another entrance holds the arena.
var ErrShowRunning = errors.New("arena: a show is already running, or one was interrupted: put the blocks back with `arenadirector show --restore`")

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
	// Mob is the boss that will appear; the lift stays shut for one that does
	// not fit it. Empty runs the lift with nothing on it.
	Mob string

	Out     io.Writer
	Now     func() time.Time
	Sleep   func(time.Duration)
	Context context.Context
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

// shaft selects what is inside the open lift below floor level.
func (e *Entrance) shaft(sel string) string {
	o := e.Origin
	return fmt.Sprintf("@%sx=%d,y=%d,z=%d,dx=2,dy=1,dz=2]", sel, o.X-1, o.Y-2, o.Z-1)
}

// liftVolume selects everything on, in or over the lift and its cage.
func (e *Entrance) liftVolume(sel string) string {
	o := e.Origin
	return fmt.Sprintf("@%sx=%d,y=%d,z=%d,dx=%d,dy=4,dz=%d]",
		sel, o.X-liftReach, o.Y-2, o.Z-liftReach, 2*liftReach, 2*liftReach)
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

// saves lists every box a show can have changed, whether or not this one will:
// a restore must cover what an earlier, differently configured run left.
func (e *Entrance) saves(lights, lift bool) []saved {
	var all []saved
	// The lift goes first so that its cage comes down as soon as it can.
	if lift {
		o := e.Origin
		all = append(all, saved{
			name: showPrefix + "lift",
			from: Point{X: o.X - liftReach, Y: o.Y - 2, Z: o.Z - liftReach},
			to:   Point{X: o.X + liftReach, Y: o.Y + 2, Z: o.Z + liftReach},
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
	if err := e.lock(); err != nil {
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

func (e *Entrance) lock() error {
	for try := 0; ; try++ {
		out, err := e.send("scoreboard objectives add " + showObjective + " dummy")
		if err != nil {
			return err
		}
		if strings.Contains(out, "Added new objective") {
			break
		}
		if !strings.Contains(out, "already exists") {
			return fmt.Errorf("arena: could not take the show lock: %q", strings.TrimSpace(out))
		}
		if try > 0 || !e.stale() {
			return ErrShowRunning
		}
		e.logf("arena: putting back what an interrupted show left")
		if err := e.Restore(); err != nil {
			return err
		}
	}
	now, err := e.gametime()
	if err != nil {
		_, _ = e.send("scoreboard objectives remove " + showObjective)
		return err
	}
	_, err = e.send(
		fmt.Sprintf("scoreboard players set #ox %s %d", showObjective, e.Origin.X),
		fmt.Sprintf("scoreboard players set #oy %s %d", showObjective, e.Origin.Y),
		fmt.Sprintf("scoreboard players set #oz %s %d", showObjective, e.Origin.Z),
		fmt.Sprintf("scoreboard players set #start %s %d", showObjective, now))
	return err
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

func (e *Entrance) score(who string) (int, bool, error) {
	out, err := e.send(fmt.Sprintf("scoreboard players test %s %s -2147483648 2147483647", who, showObjective))
	if err != nil {
		return 0, false, err
	}
	m := scorePattern.FindStringSubmatch(out)
	if m == nil {
		return 0, false, nil
	}
	v, err := strconv.Atoi(m[1])
	return v, err == nil, err
}

// stale reads a lock with no start time as live: it may be one being taken.
func (e *Entrance) stale() bool {
	start, ok, err := e.score("#start")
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

// prepare loads the chunks and saves every block about to change. Nothing may
// be changed unless all of it is saved.
func (e *Entrance) prepare(lift bool) error {
	if _, err := e.send(e.loadArea()); err != nil {
		return err
	}
	saves := e.saves(e.Lights, lift)
	var cmds []string
	for _, s := range saves {
		cmds = append(cmds, s.save())
	}
	var out string
	for range loadTries {
		if err := e.stopped(); err != nil {
			return err
		}
		var err error
		if out, err = e.send(cmds...); err != nil {
			return err
		}
		missing := 0
		for _, s := range saves {
			if !replyFor(out, "Saved a structure with name ", s.name) {
				missing++
			}
		}
		if missing == 0 {
			return nil
		}
		e.sleep(time.Second)
	}
	return fmt.Errorf("arena: could not save the blocks first, so nothing was changed: %q", lastLine(out))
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
			cmds = append(cmds, fmt.Sprintf("setblock %d %d %d sea_lantern", c.X, c.Y, c.Z))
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
	for _, s := range e.saves(true, false) {
		dark = append(dark, s.load())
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
	outside := e.at(0, 1, -liftReach-3)
	if err := e.clearLift(outside); err != nil {
		return err
	}
	const r = liftReach
	err := e.step(showStep,
		fmt.Sprintf("fill %s %s iron_bars", e.at(-r, 1, -r), e.at(r, 2, -r)),
		fmt.Sprintf("fill %s %s iron_bars", e.at(-r, 1, r), e.at(r, 2, r)),
		fmt.Sprintf("fill %s %s iron_bars", e.at(-r, 1, 1-r), e.at(-r, 2, r-1)),
		fmt.Sprintf("fill %s %s iron_bars", e.at(r, 1, 1-r), e.at(r, 2, r-1)),
		fmt.Sprintf("fill %s %s air", e.at(-1, -2, -1), e.at(1, 0, 1)),
		"playsound tile.piston.in "+e.effectsAt()+" "+e.at(0, 1, 0)+" 4 0.6",
	)
	if err != nil {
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
			"tp "+e.shaft("a[")+" "+outside,
			fmt.Sprintf("fill %s %s %s", e.at(-1, dy, -1), e.at(1, dy, 1), block),
			fmt.Sprintf("tp @e[type=!player,type=!item,x=%d,y=%d,z=%d,dx=2,dy=%d,dz=2] %s",
				e.Origin.X-1, e.Origin.Y-2, e.Origin.Z-1, dy+2, e.onPlatform(dy+1)),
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
// It does nothing when no lock is held.
func (e *Entrance) Restore() error {
	out, err := e.send("scoreboard players test #ox " + showObjective + " -2147483648 2147483647")
	if err != nil {
		return err
	}
	if strings.Contains(out, "No objective was found") {
		return nil
	}
	// The chunks must be loaded for a block to go back.
	if _, err := e.send(e.loadArea()); err != nil {
		return err
	}
	return e.restore()
}

// restore runs even after a stop request, and waits out a server restart: the
// lock and the saves are only dropped once every block is back.
func (e *Entrance) restore() error {
	quiet := *e
	quiet.Context = nil
	var err error
	for range loadTries {
		if err = quiet.putBack(); err == nil || errors.Is(err, errOtherOrigin) {
			return err
		}
		quiet.sleep(restoreWait)
	}
	return fmt.Errorf("arena: blocks may still be changed; run `arenadirector show --restore` at the same origin: %w", err)
}

var errOtherOrigin = errors.New("arena: the interrupted show is at another origin")

func (e *Entrance) putBack() error {
	for _, c := range []struct {
		who  string
		want int
	}{{"#ox", e.Origin.X}, {"#oy", e.Origin.Y}, {"#oz", e.Origin.Z}} {
		got, ok, err := e.score(c.who)
		if err != nil {
			return err
		}
		// A lock with no origin was taken and nothing more: no block changed.
		if ok && got != c.want {
			return fmt.Errorf("%w: %s is %d, not %d", errOtherOrigin, c.who, got, c.want)
		}
	}
	if _, err := e.send(
		"tp "+e.shaft("a[")+" "+e.at(0, 1, -liftReach-3),
		"tp "+e.shaft("e[type=!player,")+" "+e.onPlatform(1),
		"effect "+e.effectsAt()+" darkness 0",
	); err != nil {
		return err
	}
	saves := e.saves(true, true)
	var loads, deletes []string
	for _, s := range saves {
		loads = append(loads, s.load())
		deletes = append(deletes, "structure delete "+s.name)
	}
	out, err := e.send(loads...)
	if err != nil {
		return err
	}
	// "Queued" means the chunks are not loaded yet, so the block is not back.
	for _, s := range saves {
		if !replyFor(out, "Loaded a structure of name ", s.name) && !replyFor(out, "The structure ", s.name) {
			return fmt.Errorf("arena: %s is not back yet: %q", s.name, lastLine(out))
		}
	}
	// A save left behind would be loaded by a later restore.
	out, err = e.send(deletes...)
	if err != nil {
		return err
	}
	for _, s := range saves {
		if !replyFor(out, "Structure ", s.name) && !replyFor(out, "The structure ", s.name) {
			return fmt.Errorf("arena: %s is still saved: %q", s.name, lastLine(out))
		}
	}
	out, err = e.send("tickingarea remove "+showArea, "scoreboard objectives remove "+showObjective)
	if err != nil {
		return err
	}
	if !strings.Contains(out, "Removed objective") && !strings.Contains(out, "No objective was found") {
		return fmt.Errorf("arena: the show lock is still held: %q", lastLine(out))
	}
	return nil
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
