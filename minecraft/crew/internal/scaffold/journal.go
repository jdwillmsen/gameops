// Package scaffold records the temporary blocks a unit places to reach high
// work, on disk, so that whatever interrupts the work the unit still knows
// which blocks in the world are its own to take down.
package scaffold

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	// MaxBlocks caps what a unit's work may have up at once, over every world.
	MaxBlocks = 32
	// MaxAway caps the pillars left behind, apart from the work's blocks.
	MaxAway = 32
	// MaxFailures is how many cleanups may fail in a row before the unit
	// stops starting them on its own.
	MaxFailures = 3
	// retryAfter spaces the cleanups a unit starts by itself, so whatever
	// stopped one has a chance to pass before the next.
	retryAfter = 30 * time.Second
)

// ErrFull says no more blocks may be recorded until some are taken down.
var ErrFull = errors.New("too many scaffold blocks are still standing")

// ErrAwayFull says no more pillars may be left behind until some are removed.
var ErrAwayFull = errors.New("too many pillars are left behind; remove_scaffold takes them down")

// Block is one recorded scaffold block.
type Block struct {
	World     string   `json:"world"`
	Dimension int32    `json:"dimension"`
	Pos       [3]int32 `json:"pos"`
	Name      string   `json:"block"`
	// Away marks a pillar the unit left behind on its way somewhere. A cleanup
	// of its own only takes it down when the unit is close by again.
	Away bool `json:"away,omitempty"`
}

// near is how close, over the ground, a unit must be to a block left behind for
// a cleanup of its own to bother with it.
const near = 8

// Near says a unit at (x, z) is close enough to take the block down unasked.
func (b Block) Near(x, z float32) bool {
	return !b.Away || math.Hypot(float64(b.Pos[0])+0.5-float64(x), float64(b.Pos[2])+0.5-float64(z)) <= near
}

type contents struct {
	Blocks   []Block `json:"blocks"`
	Failures int     `json:"failures,omitempty"`
	// Supply is the chest the blocks were last fetched from.
	Supply *Chest `json:"supply,omitempty"`
}

// Chest is a materials chest in one world and dimension.
type Chest struct {
	World     string   `json:"world"`
	Dimension int32    `json:"dimension"`
	Pos       [3]int32 `json:"pos"`
}

// Journal is the record, safe for concurrent use. It names no block until
// SetWorld has said which world the unit is in.
type Journal struct {
	mu    sync.Mutex
	path  string
	world string
	c     contents
	// failedAt is when a cleanup last left blocks standing.
	failedAt time.Time
	now      func() time.Time
}

// Open reads the record at path, which need not exist yet. A record that
// cannot be read is an error and is left as it is: treating it as empty would
// forget blocks still standing.
func Open(path string) (*Journal, error) {
	j := &Journal{path: path, now: time.Now}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return j, nil
	case err != nil:
		return nil, fmt.Errorf("scaffold record: %w", err)
	}
	if err := json.Unmarshal(raw, &j.c); err != nil {
		return nil, fmt.Errorf("scaffold record: %w", err)
	}
	return j, nil
}

// SetWorld names the world the unit is in. It must not carry anything secret:
// it is written to disk beside each block.
func (j *Journal) SetWorld(world string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.world = world
}

// Add records a block about to be placed. It must succeed before the block is
// sent to the server, so that nothing can stand unrecorded.
func (j *Journal) Add(dimension int32, pos [3]int32, name string) error {
	return j.add(Block{Dimension: dimension, Pos: pos, Name: name})
}

// AddAway is Add for a block of a pillar the unit is leaving behind.
func (j *Journal) AddAway(dimension int32, pos [3]int32, name string) error {
	return j.add(Block{Dimension: dimension, Pos: pos, Name: name, Away: true})
}

func (j *Journal) add(b Block) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.world == "" {
		return errors.New("scaffold record: the world is not known yet")
	}
	b.World = j.world
	if slices.Contains(j.c.Blocks, b) {
		return nil
	}
	// Nothing is dropped to make room: a forgotten block is one nobody can find.
	switch {
	case b.Away && j.count(true) >= MaxAway:
		return ErrAwayFull
	case !b.Away && j.count(false) >= MaxBlocks:
		return ErrFull
	}
	next := j.c
	next.Blocks = append(slices.Clone(j.c.Blocks), b)
	// New scaffolding gets its own tries, whatever an old block used up.
	next.Failures = 0
	return j.save(next)
}

// count is how many recorded blocks are, or are not, left behind. It must be
// called with mu held.
func (j *Journal) count(away bool) int {
	n := 0
	for _, b := range j.c.Blocks {
		if b.Away == away {
			n++
		}
	}
	return n
}

// AwayRoom is how many more blocks may be left behind.
func (j *Journal) AwayRoom() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return max(MaxAway-j.count(true), 0)
}

// SetSupply records where a cleanup may fetch more of the blocks, to climb
// back to ones the unit can no longer reach.
func (j *Journal) SetSupply(dimension int32, pos [3]int32) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	c := Chest{World: j.world, Dimension: dimension, Pos: pos}
	if j.c.Supply != nil && *j.c.Supply == c {
		return nil
	}
	next := j.c
	next.Supply = &c
	return j.save(next)
}

// Supply is that chest, if one is recorded in this world and dimension.
func (j *Journal) Supply(dimension int32) (pos [3]int32, ok bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if s := j.c.Supply; s != nil && s.World == j.world && s.Dimension == dimension {
		return s.Pos, true
	}
	return pos, false
}

// Remove forgets a block that is down, or that something else has replaced.
func (j *Journal) Remove(b Block) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	next := j.c
	next.Blocks = slices.DeleteFunc(slices.Clone(j.c.Blocks), func(x Block) bool { return x == b })
	if len(next.Blocks) == 0 {
		next.Failures = 0
	}
	return j.save(next)
}

// Standing is what the unit's work has up in this world and dimension, highest
// first, which is the order it can be taken down in. Pillars left behind are
// not among it: work does not wait on them, and they have a cap of their own.
func (j *Journal) Standing(dimension int32) []Block {
	return slices.DeleteFunc(j.All(dimension), func(b Block) bool { return b.Away })
}

// All is Standing with the pillars left behind.
func (j *Journal) All(dimension int32) []Block {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []Block
	for _, b := range j.c.Blocks {
		if b.World == j.world && b.Dimension == dimension {
			out = append(out, b)
		}
	}
	slices.SortStableFunc(out, func(a, b Block) int { return int(b.Pos[1]) - int(a.Pos[1]) })
	return out
}

// Due says a cleanup should start on its own for a unit at (x, z).
func (j *Journal) Due(dimension int32, x, z float32) bool {
	if !slices.ContainsFunc(j.All(dimension), func(b Block) bool { return b.Near(x, z) }) {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.c.Failures < MaxFailures && j.now().Sub(j.failedAt) >= retryAfter
}

// GaveUp says blocks are standing that the unit has stopped trying to remove.
func (j *Journal) GaveUp(dimension int32) bool {
	if len(j.All(dimension)) == 0 {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.c.Failures >= MaxFailures
}

// Forget drops the whole record without touching the world, for blocks an
// operator has dealt with or given up on.
func (j *Journal) Forget() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.failedAt = time.Time{}
	return j.save(contents{})
}

// Failed counts a cleanup that ended without finishing. The count holds in
// memory even when it cannot be written, so a bad disk cannot keep a cleanup
// coming back for ever.
func (j *Journal) Failed() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	next := j.c
	next.Failures++
	j.c.Failures = next.Failures
	j.failedAt = j.now()
	return j.save(next)
}

// Retry lets cleanups start again after they were given up.
func (j *Journal) Retry() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.failedAt = time.Time{}
	next := j.c
	next.Failures = 0
	return j.save(next)
}

// save makes the record durable before it is believed: written whole, synced
// and renamed into place. It must be called with mu held.
func (j *Journal) save(next contents) error {
	if err := write(j.path, next); err != nil {
		return fmt.Errorf("scaffold record: %w", err)
	}
	j.c = next
	return nil
}

func write(path string, c contents) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".scaffold-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
