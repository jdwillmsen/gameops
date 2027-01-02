package life

import (
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/memory"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/skill"
)

const tickLength = 50 * time.Millisecond

// Memory is the record a unit keeps across restarts; *memory.Store is one.
type Memory interface {
	RememberDeath(pos [3]float32, dim int32, lost int) error
	RecalledDeath() (memory.Death, time.Duration, bool)
	ForgetDeath() error
	RememberBed(memory.Bed) error
	RecalledBed() (memory.Bed, bool)
	ForgetBed() error
}

// noteMemory reports a record that could not be written; the unit carries on
// with what it holds in memory.
func (l *Life) noteMemory(err error) {
	if err != nil {
		l.logEvent("memory_write_failed", map[string]any{"error": err.Error()})
	}
}

// keepDeath records a death worth a trip; one that lost nothing also replaces
// whatever older death was recorded.
func (l *Life) keepDeath(d lastDeath) {
	switch {
	case l.cfg.Memory == nil || !l.cfg.Recover:
	case d.known && d.lost > 0:
		l.noteMemory(l.cfg.Memory.RememberDeath(d.pos, d.dim, d.lost))
	default:
		l.forgetDeath()
	}
}

func (l *Life) forgetDeath() {
	if l.cfg.Memory != nil {
		l.noteMemory(l.cfg.Memory.ForgetDeath())
	}
}

// consultMemory reads the record once a session, when the unit is first fit to
// act on it, and afterwards keeps the bed up to date.
func (l *Life) consultMemory(s belief.Snapshot) {
	if l.cfg.Memory == nil || !s.Spawned || s.Dead || !s.PositionKnown {
		return
	}
	l.mu.Lock()
	first := !l.recalled
	l.recalled = true
	l.mu.Unlock()
	if first {
		l.recallDeath()
		l.recallBed()
		l.spawnSets = s.SpawnSets
		return
	}
	l.noteBed(s)
	l.checkBed(s)
}

func (l *Life) recallDeath() {
	if !l.cfg.Recover {
		return
	}
	d, age, ok := l.cfg.Memory.RecalledDeath()
	if !ok {
		return
	}
	ticks := uint64(age / tickLength)
	if ticks > recoverWindow {
		l.forgetDeath()
		return
	}
	l.mu.Lock()
	// The subtraction may wrap; the age taken from it later wraps back.
	l.death = lastDeath{pos: mgl32.Vec3(d.Pos), dim: d.Dim, lost: d.Lost, known: true, at: l.tick - ticks, recalled: true}
	l.mu.Unlock()
	if l.recoverSettleUntil == 0 {
		// The first spawn of this process starts the settle; a reconnect
		// recalls the same death and must not hold the unit still again.
		l.recoverSettleUntil = l.tick + recoverSettleTicks
	}
}

// recallBed makes the remembered bed home, for a unit with no configured one.
func (l *Life) recallBed() {
	if l.learned {
		// The last session's bed may belong to another world.
		l.cfg.Home, l.learned, l.home = nil, false, homeState{}
	}
	if l.cfg.Home != nil {
		return
	}
	if b, ok := l.cfg.Memory.RecalledBed(); ok {
		l.useBed(b)
		l.home = newHomeState(l.cfg)
	}
}

func (l *Life) useBed(b memory.Bed) {
	l.bed, l.learned = b, true
	l.cfg.Home = &protocol.BlockPos{b.Stand[0], b.Stand[1], b.Stand[2]}
}

// noteBed remembers the bed beside a respawn point the server has just set,
// which is when it is certainly loaded.
func (l *Life) noteBed(s belief.Snapshot) {
	if s.SpawnSets == l.spawnSets {
		return
	}
	l.spawnSets = s.SpawnSets
	if !s.SpawnKnown || s.Dimension != 0 {
		return
	}
	stand := protocol.BlockPos{s.SpawnPoint[0], s.SpawnPoint[1], s.SpawnPoint[2]}
	bed, ok := skill.FindBed(l.world, stand)
	if !ok {
		return
	}
	b := memory.Bed{Stand: s.SpawnPoint, Bed: [3]int32{bed.X(), bed.Y(), bed.Z()}}
	l.noteMemory(l.cfg.Memory.RememberBed(b))
	if l.cfg.Home == nil || l.learned {
		l.useBed(b)
		l.logEvent("home_learned", nil)
	}
}

// checkBed forgets a learned home whose bed is seen to be gone.
func (l *Life) checkBed(s belief.Snapshot) {
	if !l.learned || s.Dimension != 0 {
		return
	}
	if _, known := l.world.Block(protocol.BlockPos{l.bed.Bed[0], l.bed.Bed[1], l.bed.Bed[2]}); !known {
		return
	}
	if _, ok := skill.FindBed(l.world, *l.cfg.Home); ok {
		return
	}
	l.cfg.Home, l.learned, l.home = nil, false, homeState{}
	l.noteMemory(l.cfg.Memory.ForgetBed())
	l.logEvent("home_forgotten", nil)
}
