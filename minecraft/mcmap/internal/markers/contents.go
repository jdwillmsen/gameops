package markers

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/df-mc/goleveldb/leveldb"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/chunks"
	"github.com/jdwillmsen/gameops/minecraft/pkg/playerdata"
)

var (
	// ErrNoContainer means the world holds no chest, barrel or shulker box
	// at the block asked about.
	ErrNoContainer = errors.New("no container there")
	// ErrUnreadable means the record that would answer is damaged or past
	// the size read.
	ErrUnreadable = errors.New("container record cannot be read")
	// ErrNoWorld means no snapshot has been opened yet.
	ErrNoWorld = errors.New("no world to read yet")
)

const (
	// maxContentReads is how many containers are read at once, which with
	// the record limits bounds the memory they can ask for.
	maxContentReads = 2
	// contentTimeout bounds one read, the wait for a turn included.
	contentTimeout = 5 * time.Second
)

// Contents is what one placed container holds.
type Contents struct {
	// At is when the snapshot it was read from was taken; absent where
	// that is not known.
	At   *time.Time `json:"asOf,omitempty"`
	Kind string     `json:"kind"`
	Name string     `json:"name,omitempty"`
	// Slots is 27, or 54 for a large chest, whose slots are numbered as
	// the game numbers them: the half it calls the lead is 0 to 26.
	Slots int `json:"slots"`
	// Unopened is the first slot of each generated half nobody has
	// opened. The game has not decided what is in those 27, which is not
	// the same as their being empty.
	Unopened []int             `json:"unopened,omitempty"`
	Items    []playerdata.Item `json:"items"`
}

// Reader reads single containers out of the last snapshot, through a view
// of it held open so that no request reads a mirror being brought up to
// date.
type Reader struct {
	// WorkDir is the reader's own, on the mirror's filesystem.
	WorkDir string

	mu   sync.RWMutex
	db   *leveldb.DB
	done func()
	at   time.Time
	// half is which of the two directories the view in use is not in:
	// opening a view clears what is left in its directory.
	half int

	once  sync.Once
	turns chan struct{}
}

func (r *Reader) queue() chan struct{} {
	r.once.Do(func() { r.turns = make(chan struct{}, maxContentReads) })
	return r.turns
}

// Refresh opens the database at dbDir, a snapshot taken at at, in place of
// the one before. A refresh that fails keeps the one before. It is not to
// be called from two goroutines at once.
func (r *Reader) Refresh(dbDir string, at time.Time) error {
	r.mu.RLock()
	half := r.half
	r.mu.RUnlock()
	db, done, err := chunks.OpenView(dbDir, filepath.Join(r.WorkDir, fmt.Sprintf("view-%d", half)))
	if err != nil {
		return err
	}
	r.mu.Lock()
	old := r.done
	r.db, r.done, r.at, r.half = db, done, at, 1-half
	r.mu.Unlock()
	if old != nil {
		old()
	}
	return nil
}

// Close lets go of the world.
func (r *Reader) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done != nil {
		r.done()
	}
	r.db, r.done = nil, nil
}

// entity is one container's block entity, as far as finding it needs.
type entity struct {
	raw              []byte
	id, name         string
	pairX, pairZ     int32
	paired, unopened bool
	lead             bool
}

var containerKinds = map[string]string{"Chest": "chest", "Barrel": "barrel", "ShulkerBox": "shulker"}

// Open reads the container at a block. Both halves of a large chest are
// read, whichever of them is asked about.
func (r *Reader) Open(ctx context.Context, dim chunks.Dimension, x, y, z int32) (Contents, error) {
	ctx, cancel := context.WithTimeout(ctx, contentTimeout)
	defer cancel()
	turns := r.queue()
	select {
	case turns <- struct{}{}:
		defer func() { <-turns }()
	case <-ctx.Done():
		return Contents{}, ctx.Err()
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.db == nil {
		return Contents{}, ErrNoWorld
	}

	first, err := findContainer(ctx, r.db, dim, x, y, z)
	if err != nil {
		return Contents{}, err
	}
	halves := []entity{first}
	if first.id == "Chest" && first.paired && beside(x, z, first.pairX, first.pairZ) {
		other, err := findContainer(ctx, r.db, dim, first.pairX, y, first.pairZ)
		switch {
		case errors.Is(err, ErrNoContainer):
			// The other half is not saved, so this one is all there is.
		case err != nil:
			return Contents{}, err
		case other.id == "Chest" && other.paired && other.pairX == x && other.pairZ == z:
			halves = append(halves, other)
			// Where the record does not say which half leads, the one
			// nearer the origin of the axes is put first, so that either
			// half asked about answers alike.
			nearer := first.pairX < x || (first.pairX == x && first.pairZ < z)
			if other.lead && !first.lead || other.lead == first.lead && nearer {
				halves[0], halves[1] = halves[1], halves[0]
			}
		}
	}

	out := Contents{Kind: containerKinds[first.id], Slots: len(halves) * playerdata.ContainerSlots, Items: []playerdata.Item{}}
	if !r.at.IsZero() {
		at := r.at.UTC()
		out.At = &at
	}
	for i, half := range halves {
		if out.Name == "" {
			out.Name = CleanName(half.name)
		}
		if half.unopened {
			out.Unopened = append(out.Unopened, i*playerdata.ContainerSlots)
			continue
		}
		items, err := playerdata.DecodeContainer(half.raw)
		if err != nil {
			return Contents{}, ErrUnreadable
		}
		for _, item := range items {
			item.Slot += i * playerdata.ContainerSlots
			out.Items = append(out.Items, item)
		}
	}
	if err := ctx.Err(); err != nil {
		return Contents{}, err
	}
	return out, nil
}

// beside is whether two blocks at one height touch side by side.
func beside(x, z, ox, oz int32) bool {
	dx, dz := int64(x)-int64(ox), int64(z)-int64(oz)
	return dx*dx+dz*dz == 1
}

// findContainer looks through one chunk's block entities for the container
// at a block. The entity's bytes are copied, as they outlive the lookup.
func findContainer(ctx context.Context, db *leveldb.DB, dim chunks.Dimension, x, y, z int32) (entity, error) {
	v, err := db.Get(chunks.RecordKey(chunks.Pos{Dim: dim, X: x >> 4, Z: z >> 4}, tagBlockEntities), nil)
	switch {
	case errors.Is(err, leveldb.ErrNotFound):
		return entity{}, ErrNoContainer
	case err != nil || len(v) > maxRecord:
		return entity{}, ErrUnreadable
	}
	for len(v) > 0 {
		if err := ctx.Err(); err != nil {
			return entity{}, err
		}
		var (
			e                entity
			ex, ey, ez       int32
			hasX, hasY, hasZ bool
			hasPX, hasPZ     bool
		)
		rest, err := fields(v, func(name []byte, tag byte, payload []byte) {
			switch string(name) {
			case "id":
				e.id, _ = stringOf(tag, payload)
			case "x":
				ex, hasX = intOf(tag, payload)
			case "y":
				ey, hasY = intOf(tag, payload)
			case "z":
				ez, hasZ = intOf(tag, payload)
			case "pairx":
				e.pairX, hasPX = intOf(tag, payload)
			case "pairz":
				e.pairZ, hasPZ = intOf(tag, payload)
			case "pairlead":
				lead, _ := intOf(tag, payload)
				e.lead = lead != 0
			case "LootTable":
				e.unopened = true
			case "CustomName":
				e.name, _ = stringOf(tag, payload)
			}
		})
		if err != nil {
			return entity{}, ErrUnreadable
		}
		if hasX && hasY && hasZ && ex == x && ey == y && ez == z && containerKinds[e.id] != "" {
			e.paired = hasPX && hasPZ
			e.raw = v[:len(v)-len(rest)]
			return e, nil
		}
		v = rest
	}
	return entity{}, ErrNoContainer
}
