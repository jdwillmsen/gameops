// Package arena drives a Colosseum wave run from the server console. It only
// emits commands the arena mob-buffs spike proved on Bedrock: no behaviour
// pack, no players targeted, lab only.
package arena

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Outcome is how a run ended.
const (
	OutcomeBossDown = "boss_down"
	OutcomeCleared  = "cleared"
	OutcomeWipe     = "wipe"
	OutcomeTimeout  = "timeout"
	OutcomeError    = "error"
	// OutcomeUnknown is a run whose mobs vanished with nothing to show they
	// died.
	OutcomeUnknown = "unknown"
)

// Result is the one-line tuning record a run prints.
type Result struct {
	Tier          int    `json:"tier"`
	Outcome       string `json:"outcome"`
	WavesCleared  int    `json:"waves_cleared"`
	WavesTotal    int    `json:"waves_total"`
	WarriorDeaths int    `json:"warrior_deaths"`
	// Kits are the catalog kits handed to the warriors, in their order.
	Kits []string `json:"kits,omitempty"`
	// KitsNote says what about those kits went unchecked.
	KitsNote string `json:"kits_note,omitempty"`
	// DeathsSource says whose count WarriorDeaths is, set only when the run
	// was given the units' own records: "units", or "director" when they
	// could not be read at the end.
	DeathsSource    string  `json:"deaths_source,omitempty"`
	Rallies         int     `json:"rallies"`
	DurationSeconds float64 `json:"duration_s"`
}

// Status is what the arena currently holds, for `arena.sh status`.
type Status struct {
	ArenaWave int             `json:"arena_wave"`
	Boss      int             `json:"boss"`
	Warriors  map[string]bool `json:"warriors,omitempty"`
}

// Director runs waves over a Console. Its clock and sleep are replaceable so
// the whole run can be tested offline.
type Director struct {
	Console Console
	Layout  Layout
	Book    *WaveBook
	// Units reads each warrior's own totals. A warrior that dies again before
	// the next poll is one death to the director and two in the unit's record.
	Units TotalsSource

	deathsBefore map[string]UnitDamage

	// lastPlaced throttles recovery teleports: a failed respawn detector must
	// not bounce a warrior every poll.
	lastPlaced map[string]time.Time

	Tier          int
	MaxLive       int
	Pause         time.Duration
	Poll          time.Duration
	WaveTimeout   time.Duration
	RunTimeout    time.Duration
	Warriors      []string
	WarriorMisses int
	// Settle is how long the arena's chunks get to load after the ticking
	// areas are added; the first fill and summon fail while they are not.
	Settle        time.Duration
	OpenStartGate bool
	PlaceSquad    bool
	// Kits spawns every wave mob the lab's kit catalog covers from it.
	Kits bool
	// KeepMobLoot leaves mob loot on, so wave mobs drop their gear.
	KeepMobLoot bool
	// Show runs the light show before a boss, and Lift brings one that fits up
	// through the centre of the floor.
	Show bool
	Lift bool
	// WarriorKits are catalog kits ("vanguard/t5"), one per warrior in
	// Warriors order, handed out before wave one. "air/t<n>" is the flying
	// kit: elytra on the chest, firework rockets on the hotbar and a sword.
	WarriorKits []string

	// Observer, when set, is told about deaths and kills as the run sees them.
	Observer FightObserver

	Out   io.Writer
	Now   func() time.Time
	Sleep func(time.Duration)

	// Interrupt, once done, ends the run at its next console command or
	// pause. Cleanup still runs. Nil never interrupts.
	Interrupt context.Context

	// gateOpened says this run cleared the start gate and owes its bars back.
	gateOpened bool
	cleaning   bool
	// fought is every mob type this run's waves summon.
	fought []string
	// sofar is the types of the waves started, any of which may still be about.
	sofar []string
	// fightFrom is when a boss's entrance let it go.
	fightFrom time.Time
	// sawChange is set once a mob of this fight has turned into another type.
	sawChange bool

	// Resolved in prepare from the wave book, which keeps an explicit zero
	// meaningful: zero disables rallies instead of falling back to a default.
	rallyAfter time.Duration
	rallyEvery time.Duration
}

func (d *Director) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Director) sleep(dur time.Duration) {
	if dur <= 0 {
		return
	}
	if d.Sleep != nil {
		d.Sleep(dur)
		return
	}
	if d.Interrupt == nil || d.cleaning {
		time.Sleep(dur)
		return
	}
	select {
	case <-time.After(dur):
	case <-d.Interrupt.Done():
	}
}

// interrupted is why the run must stop, or nil. Cleanup is never stopped.
func (d *Director) interrupted() error {
	if d.Interrupt == nil || d.cleaning || d.Interrupt.Err() == nil {
		return nil
	}
	return fmt.Errorf("arena: run interrupted: %w", d.Interrupt.Err())
}

func (d *Director) logf(format string, args ...any) {
	out := d.Out
	if out == nil {
		out = io.Discard
	}
	fmt.Fprintf(out, format+"\n", args...)
}

func (d *Director) noteDeath(name string) {
	if d.Observer != nil {
		d.Observer.WarriorDied(name)
	}
}

func (d *Director) noteKills(n int) {
	if d.Observer != nil && n > 0 {
		d.Observer.MobsKilled(n)
	}
}

// repairFloor patches blast craters; a fill that finds no air is not an error.
func (d *Director) repairFloor() error {
	for _, cmd := range floorRepairCommands(d.Layout) {
		out, err := d.exec(cmd)
		if err != nil {
			return err
		}
		if line, bad := fillErrorLine(out); bad {
			return fmt.Errorf("arena: floor repair failed: %s", line)
		}
	}
	return nil
}

// fillFailures are the errors Bedrock logs for a rejected fill. The console is
// shared with the lab's crew units, whose own block and selector errors land in
// the same reply window, so any other ERROR line is not the fill's.
var fillFailures = []string{
	"outside of the world",
	"the block couldn't be placed",
	"too many blocks",
	"syntax error",
}

// fillErrorLine reports the first fill failure the console logged. Bedrock
// logs a rejected fill as an ERROR line while send-command still exits zero,
// so the reply is the only place the director can see it. A replace that finds
// no air is expected after a quiet wave and is reported as "0 blocks filled"
// or "No blocks were filled", which are not failures.
func fillErrorLine(out string) (string, bool) {
	for _, line := range strings.Split(out, "\n") {
		if !strings.Contains(line, "ERROR") {
			continue
		}
		lower := strings.ToLower(line)
		for _, f := range fillFailures {
			if strings.Contains(lower, f) {
				return strings.TrimSpace(line), true
			}
		}
	}
	return "", false
}

// exec lets an unanswered command pass with an empty reply, which no count
// reads as zero: ending a fight over a console that is behind is worse.
func (d *Director) exec(cmd string) (string, error) {
	if err := d.interrupted(); err != nil {
		return "", err
	}
	out, err := d.Console.Exec(cmd)
	if errors.Is(err, ErrNoReply) {
		d.logf("%v", err)
		return "", nil
	}
	return out, err
}

func (d *Director) prepare() error {
	if d.Console == nil {
		return fmt.Errorf("arena: no console")
	}
	if d.Book == nil {
		return fmt.Errorf("arena: no wave book")
	}
	if d.Tier < 0 || d.Tier > 5 {
		return fmt.Errorf("arena: tier %d is outside 0..5", d.Tier)
	}
	for _, b := range floorRepairBoxes(d.Layout) {
		if n := b.volume(); n > maxFill {
			return fmt.Errorf("arena: floor_radius %d produces a %d-block fill, over Bedrock's %d-block limit",
				d.Layout.FloorRadius, n, maxFill)
		}
	}
	if d.MaxLive <= 0 {
		d.MaxLive = d.Book.MaxLive
	}
	if d.Pause <= 0 {
		d.Pause = d.Book.Pause.Duration
	}
	if d.WaveTimeout <= 0 {
		d.WaveTimeout = d.Book.WaveTimeout.Duration
	}
	if d.Poll <= 0 {
		d.Poll = 2 * time.Second
	}
	if d.WarriorMisses <= 0 {
		d.WarriorMisses = 3
	}
	if d.RunTimeout <= 0 {
		d.RunTimeout = 30 * time.Minute
	}
	d.rallyAfter, d.rallyEvery = 20*time.Second, 25*time.Second
	if d.Book.RallyAfter != nil {
		d.rallyAfter = d.Book.RallyAfter.Duration
	}
	if d.Book.RallyEvery != nil {
		d.rallyEvery = d.Book.RallyEvery.Duration
	}
	if d.rallyAfter < 0 {
		return fmt.Errorf("arena: rally_after must not be negative")
	}
	if d.rallyEvery < 0 {
		return fmt.Errorf("arena: rally_every must not be negative")
	}
	if d.rallyAfter > 0 && d.rallyEvery <= 0 {
		return fmt.Errorf("arena: rally_every must be positive when rallies are on")
	}
	if d.rallyAfter > 0 && len(d.Warriors) == 0 && d.selectedWaveRallies() {
		return fmt.Errorf("arena: rallies are on but no warriors were given")
	}
	if d.Out == nil {
		d.Out = io.Discard
	}
	return nil
}

// selectedWaveRallies reports whether any wave this tier can reach would try to
// pull its survivors to a warrior.
func (d *Director) selectedWaveRallies() bool {
	for _, w := range d.Book.UpTo(d.Tier) {
		if w.rallies() {
			return true
		}
	}
	return false
}

// Run executes the selected waves and returns the tuning record. A wave may
// be cleared, or the run may end on the boss, a squad wipe or a timeout.
func (d *Director) Run() (Result, error) {
	d.deathsBefore = nil
	d.gateOpened, d.cleaning = false, false
	result, err := d.run()
	if result.Kits = d.WarriorKits; len(result.Kits) > 0 {
		result.KitsNote = enchantmentsNote
	}
	if err == nil && d.deathsBefore != nil {
		d.countDeathsFromUnits(&result)
	}
	return result, err
}

func (d *Director) run() (Result, error) {
	if err := d.prepare(); err != nil {
		return Result{}, err
	}
	waves := d.Book.UpTo(d.Tier)
	if len(waves) == 0 {
		return Result{}, fmt.Errorf("arena: tier %d leaves no waves", d.Tier)
	}
	result := Result{Tier: d.Tier, WavesTotal: len(waves)}
	start := d.now()

	if err := d.validateWaves(waves); err != nil {
		return result, err
	}
	for _, name := range d.Warriors {
		if err := validateWarriorName(name); err != nil {
			return result, err
		}
	}
	// A name or kit that kitting will refuse must be refused before anyone is
	// tagged or teleported.
	if err := d.validateKitting(); err != nil {
		return result, err
	}
	if len(d.Warriors) > 0 {
		if err := refuseDraining(d.Console, d.Warriors); err != nil {
			return result, err
		}
	}
	if err := d.addTickingAreas(); err != nil {
		return result, err
	}
	defer d.cleanupRun()
	if err := d.stopMobLoot(); err != nil {
		return result, err
	}
	if err := d.tagWarriors(); err != nil {
		return result, err
	}
	if err := d.resetMarks(); err != nil {
		return result, err
	}
	d.sawChange, d.sofar, d.fought = false, nil, nil
	for _, w := range waves {
		d.fought = append(d.fought, w.mobTypes()...)
	}
	d.killTurned(d.fought)
	d.sleep(d.Settle)
	if err := d.checkSpawnCells(waves); err != nil {
		return result, err
	}
	if err := d.repairFloor(); err != nil {
		return result, err
	}
	if err := d.closeAllPens(); err != nil {
		return result, err
	}
	if d.OpenStartGate {
		if d.Layout.StartGate.Open == "" {
			return result, fmt.Errorf("arena: layout has no start gate command")
		}
		if err := d.openStartGate(); err != nil {
			return result, err
		}
	}
	if d.PlaceSquad {
		if d.Layout.FloorRadius <= 0 {
			d.logf("arena: layout has no floor; skipping squad placement")
		} else {
			for i, name := range d.Warriors {
				if err := d.placeWarrior(name, i); err != nil {
					return result, err
				}
			}
		}
	}
	if err := d.kitWarriors(); err != nil {
		return result, err
	}
	alive, deaths, err := d.warriorBaseline()
	if err != nil {
		return result, err
	}
	result.WarriorDeaths = deaths
	if d.Units != nil {
		// A run asked to count from the units must not start without a
		// baseline: the number it reported would be the wrong one.
		if d.deathsBefore, err = d.unitTotals(); err != nil {
			return result, fmt.Errorf("arena: read the units' death counts: %w", err)
		}
	}
	if d.Observer != nil {
		d.Observer.FightStart(start)
	}

	for wi, wave := range waves {
		waveStart := d.now()
		if d.expired(start, waveStart) != "" {
			result.Outcome = OutcomeTimeout
			result.DurationSeconds = d.now().Sub(start).Seconds()
			return result, nil
		}
		if wi > 0 {
			if err := d.retagWarriors(); err != nil {
				return result, err
			}
		}
		if err := d.closeWavePens(wave); err != nil {
			return result, err
		}
		pending, err := d.waveSpawns(wave)
		if err != nil {
			return result, err
		}
		d.sofar = append(d.sofar, wave.mobTypes()...)
		d.logf("arena: wave %d/%d %s (%d mobs, tier %d)", wi+1, len(waves), wave.Name, len(pending), wave.MaxTier())

		outcome, cleared, err := d.runWave(wave, pending, start, waveStart, alive, &result)
		if err != nil {
			result.Outcome = OutcomeError
			return result, err
		}
		if outcome == OutcomeWipe || outcome == OutcomeTimeout {
			changed, err := d.changed(d.sofar)
			if err != nil {
				result.Outcome = OutcomeError
				return result, err
			}
			if changed {
				outcome = OutcomeUnknown
			}
		}
		if outcome == OutcomeBossDown && wi < len(waves)-1 {
			// A boss that is not the finale is one more cleared wave; only the
			// last boss ends the run.
			result.WavesCleared++
			d.logf("arena: wave %d cleared (%.1fs)", wi+1, d.now().Sub(start).Seconds())
			outcome = ""
			cleared = false
		}
		if outcome != "" {
			if outcome == OutcomeBossDown {
				result.WavesCleared++
			}
			result.Outcome = outcome
			result.DurationSeconds = d.now().Sub(start).Seconds()
			return result, nil
		}
		if cleared {
			result.WavesCleared++
			result.DurationSeconds = d.now().Sub(start).Seconds()
			d.logf("arena: wave %d cleared (%.1fs)", wi+1, result.DurationSeconds)
		}
		if wi < len(waves)-1 {
			if err := d.repairFloor(); err != nil {
				return result, err
			}
		}
		if wi < len(waves)-1 {
			d.sleep(d.pauseAfter(wave))
		}
	}
	result.Outcome = OutcomeCleared
	result.DurationSeconds = d.now().Sub(start).Seconds()
	return result, nil
}

// runWave spawns in batches up to the live cap and polls until the wave is
// empty, the boss falls, the squad is gone or a timeout fires.
func (d *Director) runWave(wave Wave, pending []spawn, runStart, waveStart time.Time, alive map[string]*warriorState, result *Result) (outcome string, cleared bool, err error) {
	pens := map[int]bool{}
	for _, m := range wave.Mobs {
		if m.Pen > 0 {
			pens[m.Pen] = true
		}
	}
	opened := false
	bossSpawned := false
	bossSeen := false
	live := 0
	spawnedBatch := false
	waveStarted := false
	var rallyAt time.Time
	rallyRound := 0
	phases := append([]Phase(nil), wave.Phases...)
	phaseAt := 0
	// expected is the live count the next poll should see if nothing died;
	// the shortfall is the kills since the last poll.
	expected := 0

	for {
		if len(pending) > 0 && live < d.MaxLive {
			n := d.MaxLive - live
			if n > len(pending) {
				n = len(pending)
			}
			for _, sp := range pending[:n] {
				if err := d.spawnAny(sp); err != nil {
					return "", false, err
				}
				if sp.Boss {
					bossSpawned = true
				}
			}
			pending = pending[n:]
			expected += n
			spawnedBatch = true
			if !waveStarted {
				waveStarted = true
				if d.rallyAfter > 0 && wave.rallies() {
					rallyAt = d.now().Add(d.rallyAfter)
				}
			}
			if !opened {
				if err := d.openPens(pens); err != nil {
					return "", false, err
				}
				opened = true
			}
		}

		if err := d.holdChanges(d.sofar); err != nil {
			return "", false, err
		}
		if _, err := d.changed(d.sofar); err != nil {
			return "", false, err
		}

		if why := d.expired(runStart, waveStart); why != "" {
			d.logf("arena: %s timeout in %s", wave.Name, why)
			return OutcomeTimeout, false, nil
		}

		if wave.Boss {
			// Phases are time spent fighting, so an entrance does not count.
			from := waveStart
			if d.fightFrom.After(from) {
				from = d.fightFrom
			}
			for phaseAt < len(phases) && phases[phaseAt].At.Duration <= d.now().Sub(from) {
				p := phases[phaseAt]
				phaseAt++
				if p.Callout != "" {
					d.logf("arena: %s: %s", wave.Name, p.Callout)
				}
				for _, cmd := range p.Commands {
					if _, err := d.exec(cmd); err != nil {
						return "", false, err
					}
				}
			}
		}

		if bossSpawned {
			n, err := d.countMobs(bossCountCommand(), "boss")
			if err != nil {
				return "", false, err
			}
			if n > 0 {
				bossSeen = true
			}
			// Only trust the miss after a count that found the boss; a summon
			// that failed must not read as an instant win.
			if bossSeen && n == 0 {
				left, err := d.survivors(bossMark, d.sofar)
				if err != nil {
					return "", false, err
				}
				if left {
					d.logf("arena: %s is gone or changed, with nothing to show it died", wave.Name)
					return OutcomeUnknown, false, nil
				}
				d.logf("arena: %s is down", wave.Name)
				d.noteKills(1)
				return OutcomeBossDown, false, nil
			}
		}

		wiped, err := d.checkWarriors(alive, result)
		if err != nil {
			return "", false, err
		}
		if wiped {
			d.logf("arena: squad wiped in %s", wave.Name)
			return OutcomeWipe, false, nil
		}

		live, err = d.countMobs(countCommand(), "wave")
		if err != nil {
			return "", false, err
		}
		d.noteKills(expected - live)
		expected = live
		if live == 0 {
			// A successful summon that leaves nothing to count means the map
			// was not loaded or the entity never appeared; reading that as a
			// clear would skip the rest of the run.
			if spawnedBatch {
				return "", false, fmt.Errorf("arena: wave %q summoned mobs but counted none", wave.Name)
			}
			if len(pending) > 0 {
				continue
			}
			left, err := d.survivors(waveMark, d.sofar)
			if err != nil {
				return "", false, err
			}
			if left {
				d.logf("arena: %s has mobs gone or changed, with nothing to show they died", wave.Name)
				return OutcomeUnknown, false, nil
			}
			return "", true, nil
		}
		spawnedBatch = false
		if !rallyAt.IsZero() && !d.now().Before(rallyAt) {
			issued, err := d.rally(alive, rallyRound)
			if err != nil {
				return "", false, err
			}
			if issued {
				result.Rallies++
				rallyRound++
				d.logf("arena: rally %d mobs", live)
			}
			// Schedule from now, not from the missed mark, so a slow console
			// cannot fire a burst of catch-up teleports.
			rallyAt = d.now().Add(d.rallyEvery)
		}
		d.sleep(d.Poll)
	}
}

// countTries is how many reads a count may take. Another session flooding the
// console can queue a reply behind tens of seconds of its own commands, and a
// run of half an hour should not end over one late reply.
const countTries = 8

// countCmd asks again when a count was not answered, or was answered twice over
// in ways that disagree.
func (d *Director) countCmd(cmd, what string) (int, error) {
	var lastErr error
	for range countTries {
		out, err := d.exec(cmd)
		if err != nil {
			return 0, err
		}
		n, err := ParseCount(out)
		if err == nil {
			return n, nil
		}
		lastErr = err
	}
	return 0, fmt.Errorf("arena: count %s: %w", what, lastErr)
}

// zeroReads is how many reads in a row must find no mob before a fight counts
// as empty.
const zeroReads = 3

// countMobs is countCmd for a count that ends a fight when it reaches zero. One
// read is thin evidence for that, so a zero is only believed when it repeats.
func (d *Director) countMobs(cmd, what string) (int, error) {
	n, err := d.countCmd(cmd, what)
	for i := 1; i < zeroReads && err == nil && n == 0; i++ {
		d.sleep(time.Second)
		n, err = d.countCmd(cmd, what)
	}
	return n, err
}

// expired names the limit that has passed: the whole run or the current wave.
func (d *Director) expired(runStart, waveStart time.Time) string {
	now := d.now()
	if d.RunTimeout > 0 && now.Sub(runStart) > d.RunTimeout {
		return "run"
	}
	if d.WaveTimeout > 0 && now.Sub(waveStart) > d.WaveTimeout {
		return "wave"
	}
	return ""
}

func (d *Director) pauseAfter(w Wave) time.Duration {
	if w.Pause != nil {
		return w.Pause.Duration
	}
	return d.Pause
}

// rally anchors on the first warrior the squad list still sees standing, so a
// dead leader sends the mobs to the next one instead of a corpse.
func (d *Director) rally(states map[string]*warriorState, round int) (bool, error) {
	anchor, ok := d.rallyAnchor(states)
	if !ok {
		return false, nil
	}
	pos, err := d.rallyPosition(anchor)
	if err != nil {
		// Never guess an offset: an unread anchor may be at the floor edge.
		d.logf("arena: rally skipped: cannot read %s position: %v", anchor, err)
		return false, nil
	}
	dest, dx, dz, relative := d.rallyDestination(pos, round)
	if relative {
		cmd, err := rallyCommand(anchor, dx, dz)
		if err != nil {
			return false, err
		}
		if _, err := d.exec(cmd); err != nil {
			return false, err
		}
		return true, nil
	}
	if _, err := d.exec(rallyAbsoluteCommand(dest)); err != nil {
		return false, err
	}
	return true, nil
}

func (d *Director) rallyAnchor(states map[string]*warriorState) (string, bool) {
	for _, name := range d.Warriors {
		if st := states[name]; st != nil && st.live {
			return name, true
		}
	}
	return "", false
}

func (d *Director) rallyPosition(name string) (TargetPosition, error) {
	cmd, err := rallyQueryCommand(name)
	if err != nil {
		return TargetPosition{}, err
	}
	out, err := d.exec(cmd)
	if err != nil {
		return TargetPosition{}, err
	}
	return ParseTargetPosition(out)
}

// rallyDestination walks the ring from this round's place. An offset is only
// usable when its destination, measured from the layout centre rather than the
// anchor, stays inside the floor; otherwise the survivors move towards the
// centre instead of into the stands.
func (d *Director) rallyDestination(anchor TargetPosition, round int) (dest TargetPosition, dx, dz int, relative bool) {
	for i := range rallyOffsets {
		o := rallyOffsets[(round+i)%len(rallyOffsets)]
		p := TargetPosition{X: anchor.X + float64(o[0]), Y: anchor.Y, Z: anchor.Z + float64(o[1])}
		if d.onFloor(p) {
			return p, o[0], o[1], true
		}
	}
	return d.rallyFallback(anchor), 0, 0, false
}

func (d *Director) onFloor(p TargetPosition) bool {
	if d.Layout.FloorRadius <= 0 {
		return true
	}
	safe := float64(d.Layout.FloorRadius - 2)
	return math.Hypot(p.X-float64(d.Layout.Center.X), p.Z-float64(d.Layout.Center.Z)) <= safe
}

func (d *Director) rallyFallback(anchor TargetPosition) TargetPosition {
	cx, cz := float64(d.Layout.Center.X), float64(d.Layout.Center.Z)
	dx, dz := cx-anchor.X, cz-anchor.Z
	dist := math.Hypot(dx, dz)
	x, z := anchor.X, anchor.Z
	if dist > 0 {
		x += 6 * dx / dist
		z += 6 * dz / dist
	}
	if d.Layout.FloorRadius > 0 {
		x, z = clampRadius(x, z, cx, cz, float64(d.Layout.FloorRadius-2))
	}
	return TargetPosition{X: x, Y: anchor.Y, Z: z}
}

// clampRadius keeps a point inside r of the centre. A negative r (a floor too
// small for any rally) collapses to the centre.
func clampRadius(x, z, cx, cz, r float64) (float64, float64) {
	if r < 0 {
		r = 0
	}
	dx, dz := x-cx, z-cz
	dist := math.Hypot(dx, dz)
	if dist <= r || dist == 0 {
		return x, z
	}
	return cx + dx/dist*r, cz + dz/dist*r
}

// addTickingAreas loads the arena's chunks: Bedrock refuses every summon and
// fill outside a ticking area, and the build script removes its own areas on
// exit. Failure here aborts before a single mob is spawned.
func (d *Director) addTickingAreas() error {
	for i, a := range d.Layout.Areas {
		if _, err := d.exec(tickingAddCommand(i, a)); err != nil {
			// The rollback is cleanup: an interrupt must not stop it, or the
			// areas stay and count against the server's ten. Area i goes too,
			// since an add that errored may still have run.
			d.cleaning = true
			for j := i; j >= 0; j-- {
				_, _ = d.exec(tickingRemoveCommand(j))
			}
			return err
		}
	}
	return nil
}

// removeTickingAreas is best-effort: cleanup must not mask the run's outcome.
func (d *Director) removeTickingAreas() {
	for i := range d.Layout.Areas {
		_, _ = d.exec(tickingRemoveCommand(i))
	}
}

// cleanupRun runs on every exit path, including timeout and a mid-wave error,
// so buffed mobs, open pens and ticking areas never outlive the run.
func (d *Director) cleanupRun() {
	d.cleaning = true
	d.untagWarriors()
	_, _ = d.exec(killWaveCommand())
	d.killTurned(d.fought)
	// After the kill, so the leftover mobs drop nothing either.
	if err := d.restoreMobLoot(); err != nil {
		d.logf("arena: mob loot may still be off: %v", err)
	}
	_ = d.closeAllPens()
	// Before the areas go: a fill on unloaded chunks places nothing.
	d.closeStartGate()
	d.saveWorld()
	d.removeTickingAreas()
}

const (
	// saveTries bounds the wait for `save query` to report the world flushed.
	saveTries = 30
	// resumeTries bounds how often an unconfirmed `save resume` is repeated.
	resumeTries = 10

	saveHeld = "The command is already running"
)

var serverPrefix = regexp.MustCompile(`^(?:NO LOG FILE! - )?\[\d{4}-\d{2}-\d{2} [\d:]+ [A-Z]+\] `)

// ServerSaid reports whether message is a whole line of out. The console also
// carries player names and script output, so containing the words is not enough.
func ServerSaid(out, message string) bool {
	for _, line := range strings.Split(out, "\n") {
		if serverPrefix.ReplaceAllString(strings.TrimSpace(line), "") == message {
			return true
		}
	}
	return false
}

// SaveRefused reports whether out holds the server's refusal of a `save hold`
// because saving is already paused.
func SaveRefused(out string) bool { return ServerSaid(out, saveHeld) }

// resumedLine is the server's answer to a `save resume` that took. The case,
// the noun and the full stop are left open: read too strictly, a reworded line
// would fail every copy of a world whose saving is back on.
var resumedLine = regexp.MustCompile(`(?i)^changes to the \w+ are resumed\.?$`)

// ResumeConfirmed reports whether out holds the server's own line saying
// saving is on again. Nothing else confirms it.
func ResumeConfirmed(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		if resumedLine.MatchString(serverPrefix.ReplaceAllString(strings.TrimSpace(line), "")) {
			return true
		}
	}
	return false
}

// saveWorld writes the loaded chunks to disk before their areas are released:
// the closing fills have been seen lost without it, probably because the chunks
// unloaded unsaved. Best-effort, like the rest of cleanup.
func (d *Director) saveWorld() bool {
	out, err := d.exec("save hold")
	// A hold that errored may still have reached the server, so only a refusal
	// leaves nothing to resume: that pause is another job's, and resuming it
	// would change the world under its copy.
	for asked := 0; err == nil; asked++ {
		if SaveRefused(out) {
			d.logf("arena: the arena was not saved: another job has paused saving")
			return false
		}
		if strings.Contains(strings.ToLower(out), "ready to be copied") {
			d.resumeSaving()
			return true
		}
		if asked == saveTries {
			err = errors.New("the server never reported it ready")
			break
		}
		if asked > 0 {
			d.sleep(time.Second)
		}
		out, err = d.exec("save query")
	}
	d.logf("arena: the arena was not saved: %v", err)
	d.resumeSaving()
	return false
}

// RetryResume calls attempt, which sends one `save resume`, until it says
// there is nothing more to do or the tries run out: while a save is unfinished
// the server answers with a refusal and saving stays off.
func RetryResume(sleep func(time.Duration), attempt func() (done bool)) (done bool) {
	for i := 0; i < resumeTries && !done; i++ {
		if i > 0 {
			sleep(time.Second)
		}
		done = attempt()
	}
	return done
}

// resumeSaving repeats the resume until the server confirms it.
func (d *Director) resumeSaving() {
	var out string
	var err error
	if RetryResume(d.sleep, func() bool {
		out, err = d.exec("save resume")
		return err == nil && ResumeConfirmed(out)
	}) {
		return
	}
	d.logf("arena: save resume was not confirmed, saving may still be held: %q %v", strings.TrimSpace(out), err)
}

func (d *Director) openStartGate() error {
	if err := d.interrupted(); err != nil {
		return err
	}
	// Owed from before the command: one that errors may still have run.
	d.gateOpened = true
	out, err := d.exec(d.Layout.StartGate.Open)
	if err != nil {
		return err
	}
	// A gate that was already clear is not this run's to close.
	d.gateOpened = !filledNothing(out)
	return nil
}

// closeStartGate puts the bars back into the gate the run opened. Only air is
// replaced, so nothing put there since is overwritten.
func (d *Director) closeStartGate() {
	if !d.gateOpened {
		return
	}
	d.gateOpened = false
	if !d.gatewayEmptied() {
		d.logf("arena: the start gate is still open: someone is standing in it")
		return
	}
	out, err := d.exec(d.Layout.StartGate.Gate.Fill("iron_bars") + " replace air")
	if err != nil {
		d.logf("arena: the start gate is still open: %v", err)
		return
	}
	if line, bad := fillErrorLine(out); bad {
		d.logf("arena: the start gate is still open: %s", line)
	}
}

var fillCount = regexp.MustCompile(`(\d+) blocks filled`)

// filledNothing says a fill's reply reports no block changed. The reply window
// is shared, so any fill in it that did change blocks leaves the answer unknown
// and counts as false.
func filledNothing(out string) bool {
	counts := fillCount.FindAllStringSubmatch(out, -1)
	for _, c := range counts {
		if c[1] != "0" {
			return false
		}
	}
	return len(counts) > 0 || strings.Contains(out, "No blocks were filled")
}

// gatewayWaits is how many seconds a player gets to step out of the gateway
// before the gate is left open.
const gatewayWaits = 10

// gatewayEmptied waits until no player is in the gate box, so bars are never
// filled in around a unit. As with a mob count, a single "nobody there" may be
// another session's reply, so it must repeat. A read that fails or answers
// neither way counts as occupied: an open gate is only a repair, a unit inside
// bars is stuck.
func (d *Director) gatewayEmptied() bool {
	empty := 0
	for i := 0; ; i++ {
		out, err := d.exec(gatewayCommand(d.Layout.StartGate.Gate))
		if err == nil && strings.Contains(out, "No targets matched") && !strings.Contains(out, "Found ") {
			if empty++; empty >= zeroReads {
				return true
			}
		} else {
			empty = 0
			if i >= gatewayWaits {
				return false
			}
		}
		d.sleep(time.Second)
	}
}

// tagWarriors marks the squad as targets for the run. It stops at the first
// failure; cleanupRun still untags every name, so nothing stays tagged.
func (d *Director) tagWarriors() error {
	for _, name := range d.Warriors {
		cmd, err := warriorTagCommand(name)
		if err != nil {
			return err
		}
		if _, err := d.exec(cmd); err != nil {
			return err
		}
	}
	return nil
}

// retagWarrior re-applies the tag to one warrior. Tags may not survive a
// death, and adding is idempotent: a reply or error saying the target already
// has the tag, or that nothing was added, is success.
func (d *Director) retagWarrior(name string) error {
	cmd, err := warriorTagCommand(name)
	if err != nil {
		return err
	}
	if _, err := d.exec(cmd); err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "already") || strings.Contains(msg, "could not add") {
			return nil
		}
		return err
	}
	return nil
}

func (d *Director) retagWarriors() error {
	for _, name := range d.Warriors {
		if err := d.retagWarrior(name); err != nil {
			return err
		}
	}
	return nil
}

// untagWarriors is best-effort so cleanup cannot mask the run's outcome.
func (d *Director) untagWarriors() {
	for _, name := range d.Warriors {
		if cmd, err := warriorUntagCommand(name); err == nil {
			_, _ = d.exec(cmd)
		}
	}
}

func (d *Director) closeAllPens() error {
	for _, p := range d.Layout.Pens {
		if _, err := d.exec(penCloseCommand(p)); err != nil {
			return err
		}
	}
	return nil
}

func (d *Director) closeWavePens(w Wave) error {
	for _, id := range wavePens(w) {
		p, ok := d.Layout.Pen(id)
		if !ok {
			return fmt.Errorf("arena: wave %q uses unknown pen %d", w.Name, id)
		}
		if _, err := d.exec(penCloseCommand(p)); err != nil {
			return err
		}
	}
	return nil
}

func (d *Director) openPens(pens map[int]bool) error {
	ids := make([]int, 0, len(pens))
	for id := range pens {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	for _, id := range ids {
		p, ok := d.Layout.Pen(id)
		if !ok {
			return fmt.Errorf("arena: unknown pen %d", id)
		}
		if _, err := d.exec(p.Open); err != nil {
			return err
		}
	}
	return nil
}

func wavePens(w Wave) []int {
	seen := map[int]bool{}
	var ids []int
	for _, m := range w.Mobs {
		if m.Pen > 0 && !seen[m.Pen] {
			seen[m.Pen] = true
			ids = append(ids, m.Pen)
		}
	}
	sort.Ints(ids)
	return ids
}

// waveSpawns expands a wave's counts into one spawn per mob. Pen 0 means the
// dais, which is how a boss appears at the arena centre.
func (d *Director) waveSpawns(w Wave) ([]spawn, error) {
	var out []spawn
	for _, m := range w.Mobs {
		at := d.Layout.Boss
		if m.Pen > 0 {
			p, ok := d.Layout.Pen(m.Pen)
			if !ok {
				return nil, fmt.Errorf("arena: wave %q uses unknown pen %d", w.Name, m.Pen)
			}
			at = p.Spawn
		}
		for range m.Count {
			out = append(out, spawn{
				Type:    m.Mob,
				Name:    m.Name,
				Variant: m.Variant,
				Tier:    m.Tier,
				Boss:    w.Boss && isBossMob(m.Mob),
				Point:   at,
				Native:  m.Native,
			})
		}
	}
	return out, nil
}

// checkSpawnCells fails the run before wave one when a spawn point the waves
// use is not open air. A mob summoned inside a block suffocates within
// seconds, which otherwise surfaces only as a wave that "counted none"; this
// happens when the built arena no longer matches the layout.
func (d *Director) checkSpawnCells(waves []Wave) error {
	checked := map[Point]bool{}
	for _, w := range waves {
		spawns, err := d.waveSpawns(w)
		if err != nil {
			return err
		}
		for _, sp := range spawns {
			if checked[sp.Point] {
				continue
			}
			checked[sp.Point] = true
			for _, dy := range []int{0, 1} {
				if err := d.checkAirAt(w.Name, sp.Point.X, sp.Point.Y+dy, sp.Point.Z); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// checkAirAt asks the console about one block and retries a reply that had
// no verdict for it: the console is asynchronous, and a column in a chunk
// that is still loading answers nothing usable. After the retries the run
// goes on, since a silent console is not proof of a blocked cell.
func (d *Director) checkAirAt(wave string, x, y, z int) error {
	at := fmt.Sprintf("%d,%d,%d", x, y, z)
	for range 3 {
		out, err := d.exec(fmt.Sprintf("testforblock %d %d %d air", x, y, z))
		if err != nil {
			return err
		}
		for _, line := range strings.Split(out, "\n") {
			switch {
			case strings.Contains(line, "The block at "+at+" ") && strings.Contains(line, "(expected:"):
				return fmt.Errorf("arena: wave %q spawns at %d %d %d but the cell is not open air (%s); rebuild the arena with arena.sh build",
					wave, x, y, z, strings.TrimSpace(line))
			case strings.Contains(line, "found the block at "+at):
				return nil
			}
		}
		d.sleep(time.Second)
	}
	d.logf("arena: no answer for the block at %s; spawn cell unchecked", at)
	return nil
}

func (d *Director) spawnWaveMob(s spawn) error {
	recipe, ok := d.Book.Tiers[s.Tier]
	if !ok {
		return fmt.Errorf("arena: no recipe for tier %d", s.Tier)
	}
	s.Kit = d.Kits && s.kitFits()
	for _, cmd := range s.commands(recipe) {
		out, err := d.exec(cmd)
		if err != nil {
			return err
		}
		if strings.Contains(out, "Unable to summon") || strings.Contains(out, " not found.") {
			return fmt.Errorf("arena: spawn %s failed: %s", s.Type, strings.TrimSpace(out))
		}
	}
	return nil
}

// warriorKitPattern is a catalog kit: a role and a tier.
var warriorKitPattern = regexp.MustCompile(`^[a-z]+/t[1-6]$`)

// ValidateWarriorKits checks kits against the squad before a run starts.
func ValidateWarriorKits(warriors, kits []string) error {
	if len(kits) == 0 {
		return nil
	}
	if len(kits) != len(warriors) {
		return fmt.Errorf("arena: %d warrior kits for %d warriors", len(kits), len(warriors))
	}
	for _, k := range kits {
		if !warriorKitPattern.MatchString(k) {
			return fmt.Errorf("arena: warrior kit %q is not <role>/t<1-6>", k)
		}
	}
	return nil
}

// warriorKitGap is the wait after each warrior's kit: a squad keeps close to
// its leader, and a kit dropped while a neighbour stands on it is picked up
// by the neighbour. Pickup and the kit's own arranging take about 2 s.
const warriorKitGap = 3 * time.Second

// kitWarriors hands each warrior its catalog kit where it stands, one at a
// time, and refuses to go on unless every piece arrived.
func (d *Director) kitWarriors() (err error) {
	if err := d.validateKitting(); err != nil {
		return err
	}
	defer d.releaseKitPack()
	defer func() {
		if err != nil {
			d.restoreKits(err)
		}
	}()
	if err := d.emptyWarriors(); err != nil {
		return err
	}
	for i, kit := range d.WarriorKits {
		name := d.Warriors[i]
		if err := d.giveKit(name, kit); err != nil {
			return err
		}
		d.logf("arena: kitted %s with %s", name, kit)
		d.sleep(warriorKitGap)
	}
	return d.verifyKits()
}

func (d *Director) giveKit(name, kit string) error {
	out, err := d.exec(fmt.Sprintf("execute as %s at @s run function kits/%s", fighter(name), kit))
	if err != nil {
		return err
	}
	// A warrior who is not online matches no one, and its kit would
	// silently never arrive.
	if strings.Contains(out, " not found.") || strings.Contains(out, "No targets matched") {
		return fmt.Errorf("arena: kit %s for %s failed: %s", kit, name, strings.TrimSpace(out))
	}
	return nil
}

func (d *Director) validateWaves(waves []Wave) error {
	for _, w := range waves {
		for _, id := range wavePens(w) {
			if _, ok := d.Layout.Pen(id); !ok {
				return fmt.Errorf("arena: wave %q uses unknown pen %d", w.Name, id)
			}
		}
	}
	return nil
}

// squadReplaceInterval is the least time between recovery teleports for one
// warrior. The check runs every poll, so without it a position read that keeps
// failing would bounce the warrior off the floor each time.
const squadReplaceInterval = 5 * time.Second

func (d *Director) placeWarrior(name string, i int) error {
	_, err := d.squadPlace(name, i)
	return err
}

func (d *Director) squadPlace(name string, i int) (Point, error) {
	p := squadStartPoint(d.Layout, i)
	cmd, err := squadPlaceCommand(name, p)
	if err != nil {
		return Point{}, err
	}
	if _, err := d.exec(cmd); err != nil {
		return Point{}, err
	}
	d.logf("arena: placed %s", name)
	return p, nil
}

// replaceWarrior returns one warrior to its start cell unless it was already
// returned within squadReplaceInterval. The state's remembered position moves
// with the teleport so the next poll does not read it as a second stray.
func (d *Director) replaceWarrior(name string, i int, st *warriorState) error {
	now := d.now()
	if last, ok := d.lastPlaced[name]; ok && now.Sub(last) < squadReplaceInterval {
		return nil
	}
	p, err := d.squadPlace(name, i)
	if err != nil {
		return err
	}
	if d.lastPlaced == nil {
		d.lastPlaced = map[string]time.Time{}
	}
	d.lastPlaced[name] = now
	st.pos = TargetPosition{X: float64(p.X), Y: float64(p.Y), Z: float64(p.Z)}
	st.havePos = true
	// An asynchronous console may still report the pre-teleport position for
	// one poll; that is our own move, not a death.
	st.ignoreJump = true
	return nil
}

// observeWarrior polls a standing warrior's position. A jump larger than the
// floor itself is a respawn at the world spawn, so it counts as a death even
// when the miss grace hid the down: that is the only signal a quick respawn
// leaves. A warrior that just respawned, or that is beyond the floor's rally
// margin, is walked back to its start cell; the anchor may already be in the
// hub when the mobs are rallied.
func (d *Director) observeWarrior(name string, i int, st *warriorState, respawned bool, result *Result) error {
	pos, err := d.rallyPosition(name)
	readable := err == nil
	hasFloor := d.Layout.FloorRadius > 0
	jumped := false
	if readable {
		if hasFloor && st.havePos && !st.ignoreJump {
			moved := math.Hypot(pos.X-st.pos.X, pos.Z-st.pos.Z)
			jumped = moved > float64(d.Layout.FloorRadius*2)
		}
		if jumped && !st.deathCounted {
			result.WarriorDeaths++
			st.deaths++
			d.noteDeath(name)
			d.logf("arena: warrior %s died away from the squad", name)
		}
		st.pos, st.havePos = pos, true
		st.ignoreJump = false
	}
	if jumped || respawned {
		// The death this poll reports is now accounted for; the next down
		// starts a fresh count.
		st.deathCounted = false
		if err := d.retagWarrior(name); err != nil {
			return err
		}
	}
	// Without a floor there is no start cell to return to, and a jump threshold
	// of zero would read ordinary movement as a respawn at the world spawn.
	if !hasFloor || !d.PlaceSquad {
		return nil
	}
	if readable {
		dist := math.Hypot(pos.X-float64(d.Layout.Center.X), pos.Z-float64(d.Layout.Center.Z))
		if jumped || dist > float64(d.Layout.FloorRadius+10) {
			return d.replaceWarrior(name, i, st)
		}
	}
	if respawned {
		return d.replaceWarrior(name, i, st)
	}
	return nil
}

// warriorState is one warrior's standing across polls. A miss is held for a
// few polls before it counts as a death: Bedrock can drop a target from the
// selector while it respawns.
type warriorState struct {
	up           bool
	live         bool
	misses       int
	downSeen     bool
	havePos      bool
	ignoreJump   bool
	deathCounted bool
	deaths       int
	pos          TargetPosition
}

// warriorBaseline remembers who is standing before the first wave. Deaths are
// counted from this set, so a name that never appears is a setup error rather
// than a death.
func (d *Director) warriorBaseline() (map[string]*warriorState, int, error) {
	states := map[string]*warriorState{}
	any := false
	for _, name := range d.Warriors {
		cmd, err := warriorCommand(name)
		if err != nil {
			return nil, 0, err
		}
		n, err := d.countCmd(cmd, "warrior "+name)
		if err != nil {
			return nil, 0, err
		}
		states[name] = &warriorState{up: n > 0, live: n > 0}
		if n > 0 {
			any = true
		}
	}
	if len(d.Warriors) > 0 && !any {
		return nil, 0, fmt.Errorf("arena: none of the warriors %v are in the world", d.Warriors)
	}
	return states, 0, nil
}

// checkWarriors rechecks every warrior on every poll and reports a wipe only
// when all of them are currently down. A down-and-respawned warrior counts as
// standing again and later deaths are counted again.
func (d *Director) checkWarriors(states map[string]*warriorState, result *Result) (bool, error) {
	if len(states) == 0 {
		return false, nil
	}
	standing := false
	for i, name := range d.Warriors {
		st := states[name]
		if st == nil {
			continue
		}
		cmd, err := warriorCommand(name)
		if err != nil {
			return false, err
		}
		n, err := d.countCmd(cmd, "warrior "+name)
		if err != nil {
			return false, err
		}
		if n > 0 {
			respawned := st.downSeen
			st.up, st.live, st.misses, st.downSeen = true, true, 0, false
			standing = true
			if err := d.observeWarrior(name, i, st, respawned, result); err != nil {
				return false, err
			}
			continue
		}
		st.live = false
		st.downSeen = true
		st.misses++
		if st.misses < d.WarriorMisses {
			// A short gap may be a respawn; keep a previously standing
			// warrior standing so it cannot flip the squad to a wipe.
			if st.up {
				standing = true
			}
			continue
		}
		if st.up {
			result.WarriorDeaths++
			st.deaths++
			st.deathCounted = true
			d.noteDeath(name)
			d.logf("arena: warrior %s is down", name)
		}
		st.up = false
	}
	return !standing, nil
}

// Reset clears only this director's mobs; warriors and players are untouched.
func (d *Director) Reset() error {
	if d.Console == nil {
		return fmt.Errorf("arena: no console")
	}
	if _, err := d.exec(killWaveCommand()); err != nil {
		return err
	}
	return d.restoreMobLoot()
}

// Status reports the live wave population and which warriors are standing.
func (d *Director) Status() (Status, error) {
	if d.Console == nil {
		return Status{}, fmt.Errorf("arena: no console")
	}
	var st Status
	n, err := d.countCmd(countCommand(), "wave")
	if err != nil {
		return st, err
	}
	st.ArenaWave = n
	n, err = d.countCmd(bossCountCommand(), "boss")
	if err != nil {
		return st, err
	}
	st.Boss = n
	if len(d.Warriors) > 0 {
		st.Warriors = map[string]bool{}
		for _, name := range d.Warriors {
			cmd, err := warriorCommand(name)
			if err != nil {
				return st, err
			}
			up, err := d.countCmd(cmd, "warrior "+name)
			if err != nil {
				return st, err
			}
			st.Warriors[name] = up > 0
		}
	}
	return st, nil
}
