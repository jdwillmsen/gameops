package skill

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

const (
	// Between looks at empty source chests: 5 s at 20 ticks per second.
	haulPollTicks = 100
	// Consecutive failed attempts that end a haul.
	maxRetries = 3
)

type haulPhase int

const (
	hSources haulPhase = iota
	hDeposit
	hIdle
)

// Haul empties source chests into a destination chest until each item has
// been moved as many times as wanted, waiting for items to arrive.
type Haul struct {
	world   ChestWorld
	self    func() belief.Snapshot
	sources []protocol.BlockPos
	dest    protocol.BlockPos
	want    map[string]int
	opts    []Option

	started bool
	// base is what the unit already carried of each item, none of which counts
	// toward what was asked.
	base  map[string]int
	moved map[string]int
	// spare is what of base is beyond the reserve, left behind by an earlier
	// haul: it goes to the destination besides, and is not counted as moved.
	spare map[string]int
	// clearing says the bag has to be emptied of spare before anything more
	// can be taken, and spareErr why some of it would not go.
	clearing, sparing bool
	spareErr          error

	phase   haulPhase
	srcIdx  int
	queue   []string
	idle    int
	active  bool // the round took or moved something
	fails   int
	lastErr error

	sub       Skill
	subItem   string
	subBefore int

	seen    ChestSeen
	hasSeen bool
}

// NewHaul moves up to want[item] of each item from the source chests into the
// destination chest, however many trips that takes.
func NewHaul(world ChestWorld, self func() belief.Snapshot, sources []protocol.BlockPos, dest protocol.BlockPos, want map[string]int, opts ...Option) Skill {
	h := &Haul{world: world, self: self, sources: sources, dest: dest, want: map[string]int{}, opts: opts, moved: map[string]int{}}
	for k, v := range want {
		h.want[k] = v
	}
	var o options
	for _, f := range opts {
		f(&o)
	}
	if o.log != nil {
		h.opts = append(slices.Clip(opts), WithLogger(haulLog{o.log}))
	}
	return h
}

// haulLog drops the chest listing each visit writes: a haul makes one or more
// visits every few seconds, and the runner's finish line carries the last one.
type haulLog struct{ Logger }

func (l haulLog) Info(event string, f map[string]any) {
	if event != "chest_contents" {
		l.Logger.Info(event, f)
	}
}

func (h *Haul) Name() string { return "haul" }

// Seen is the last chest the haul closed. The runner reads it after every
// step, so each source is reported as it closes and the destination last.
func (h *Haul) Seen() (ChestSeen, bool) { return h.seen, h.hasSeen }

func (h *Haul) Ready(s belief.Snapshot) error {
	if err := overworld(s); err != nil {
		return err
	}
	if len(h.sources) == 0 || len(h.want) == 0 {
		return errors.New("nothing to haul")
	}
	return nil
}

// Progress is the total moved into the destination so far.
func (h *Haul) Progress() int {
	n := 0
	for _, v := range h.moved {
		n += v
	}
	return n
}

// Stop shuts whatever chest the running step has open.
func (h *Haul) Stop(a Actuator) {
	if st, ok := h.sub.(Stopper); ok {
		st.Stop(a)
	}
}

// Resume resumes the visit in progress; a haul between visits has nothing to
// forget.
func (h *Haul) Resume() {
	if r, ok := h.sub.(Resumer); ok {
		r.Resume()
	}
}

func (h *Haul) items() []string {
	out := make([]string, 0, len(h.want))
	for k := range h.want {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (h *Haul) carried(s belief.Snapshot, item string) int {
	return max(0, count(s, item)-h.base[item])
}

func (h *Haul) done() bool {
	for item, n := range h.want {
		if h.moved[item] < n {
			return false
		}
	}
	return true
}

func (h *Haul) stopFail(a Actuator, err error) (Status, error) {
	h.Stop(a)
	h.sub = nil
	return Failed, err
}

func (h *Haul) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return h.stopFail(a, err)
	}
	if err := overworld(h.self()); err != nil {
		return h.stopFail(a, err)
	}
	if !h.started {
		h.started, h.base, h.spare = true, map[string]int{}, map[string]int{}
		for item := range h.want {
			h.base[item] = count(h.self(), item)
			if keep, ok := policyOf(h.opts).Reserve(item); ok {
				h.spare[item] = max(h.base[item]-keep, 0)
			}
		}
	}
	for {
		if h.sub != nil {
			st, err := h.sub.Step(ctx, a)
			if st == Running {
				return Running, nil
			}
			if o, stop := h.endSub(st, err); stop {
				return o, h.lastErr
			}
			continue
		}
		switch h.phase {
		case hSources:
			if (h.clearing || h.done()) && h.storeSpare() {
				continue
			}
			if h.clearing {
				// Room made: back to the first source without a wait.
				h.clearing, h.srcIdx = false, 0
			}
			if h.done() {
				return Done, nil
			}
			if st, err := h.nextSource(); st != Running {
				return st, err
			}
		case hDeposit:
			if st, err := h.nextDeposit(); st != Running {
				return st, err
			}
		case hIdle:
			// A haul waiting on empty sources may as well put these away.
			if h.storeSpare() {
				continue
			}
			if h.idle >= haulPollTicks {
				h.phase, h.idle = hSources, 0
				h.srcIdx, h.active = 0, false
				continue
			}
			h.idle++
			p := a.Pose()
			if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
				return Failed, err
			}
			return Running, nil
		}
	}
}

// fault records a failed attempt and says whether the haul gives up.
func (h *Haul) fault(err error) bool {
	h.lastErr = err
	if h.fails++; h.fails >= maxRetries {
		h.lastErr = fmt.Errorf("haul gave up after repeated failures: %w", err)
		return true
	}
	return false
}

// storeSpare starts a deposit of what an earlier haul left, if any is still
// to go.
func (h *Haul) storeSpare() bool {
	snap := h.self()
	for _, item := range h.items() {
		n := min(h.spare[item], count(snap, item))
		if n <= 0 {
			continue
		}
		sk := NewDepositChest(h.world, h.self, h.dest, item, n, h.opts...)
		if err := sk.Ready(snap); err != nil {
			h.spare[item], h.spareErr = 0, err
			continue
		}
		h.sub, h.subItem, h.subBefore, h.sparing = sk, item, count(snap, item), true
		return true
	}
	return false
}

// spared books a finished deposit of leftovers. One that fails is not tried
// again by this haul: the next finds them still carried.
func (h *Haul) spared(st Status, err error) {
	h.sparing = false
	gone := max(h.subBefore-count(h.self(), h.subItem), 0)
	h.base[h.subItem] -= gone
	h.spare[h.subItem] -= gone
	if st == Failed {
		h.spare[h.subItem], h.spareErr = 0, err
	}
}

// blocked says the unit carries nothing of the cargo and can take none.
func (h *Haul) blocked(s belief.Snapshot) bool {
	for item := range h.want {
		if h.carried(s, item) > 0 || roomFor(s, item) > 0 {
			return false
		}
	}
	return true
}

// endSub books a finished sub-skill. stop is true when the haul is over, with
// the status to report.
func (h *Haul) endSub(st Status, err error) (Status, bool) {
	sub := h.sub
	h.sub = nil
	if sr, ok := sub.(Seer); ok {
		if v, ok := sr.Seen(); ok {
			h.seen, h.hasSeen = v, true
		}
	}
	if h.sparing {
		h.spared(st, err)
		return Running, false
	}
	switch s := sub.(type) {
	case *Withdraw:
		for _, n := range s.Taken() {
			if n > 0 {
				h.active, h.fails = true, 0
			}
		}
		if st == Failed {
			h.srcIdx = len(h.sources)
			if h.fault(err) {
				return Failed, true
			}
		} else if s.Full() {
			h.srcIdx = len(h.sources)
			// A full bag with none of the cargo in it has nothing to deliver,
			// and would wait like this for ever.
			if h.blocked(h.self()) {
				for _, n := range h.spare {
					if n > 0 {
						h.clearing = true
						return Running, false
					}
				}
				h.lastErr = ErrInventoryFull
				if h.spareErr != nil {
					h.lastErr = h.spareErr
				}
				return Failed, true
			}
		}
	default:
		if delta := h.subBefore - h.carried(h.self(), h.subItem); delta > 0 {
			h.moved[h.subItem] += delta
			h.active, h.fails = true, 0
		}
		if st == Failed && h.fault(err) {
			return Failed, true
		}
	}
	return Running, false
}

// nextSource starts a withdraw from the next source, or moves on to
// depositing once every source has been visited. It returns Running when it
// started something or changed phase.
func (h *Haul) nextSource() (Status, error) {
	snap := h.self()
	want := map[string]int{}
	for item, n := range h.want {
		if left := n - h.moved[item] - h.carried(snap, item); left > 0 {
			want[item] = left
		}
	}
	if h.srcIdx >= len(h.sources) || len(want) == 0 {
		h.phase, h.queue = hDeposit, nil
		for _, item := range h.items() {
			if h.carried(snap, item) > 0 {
				h.queue = append(h.queue, item)
			}
		}
		return Running, nil
	}
	sk := NewWithdrawChest(h.world, h.self, h.sources[h.srcIdx], want, h.opts...)
	h.srcIdx++
	return h.begin(sk, "", snap)
}

func (h *Haul) nextDeposit() (Status, error) {
	if len(h.queue) == 0 {
		h.phase = hSources
		h.srcIdx = 0
		if !h.active {
			h.phase, h.idle = hIdle, 0
		}
		h.active = false
		return Running, nil
	}
	item := h.queue[0]
	h.queue = h.queue[1:]
	snap := h.self()
	n := min(h.carried(snap, item), h.want[item]-h.moved[item])
	if n <= 0 {
		return Running, nil
	}
	return h.begin(NewDepositChest(h.world, h.self, h.dest, item, n, h.opts...), item, snap)
}

// begin starts a sub-skill, counting a failed Ready as a failed attempt.
func (h *Haul) begin(sk Skill, item string, snap belief.Snapshot) (Status, error) {
	if err := sk.Ready(snap); err != nil {
		if h.fault(err) {
			return Failed, h.lastErr
		}
		if item == "" {
			h.srcIdx = len(h.sources)
		}
		return Running, nil
	}
	h.sub, h.subItem, h.subBefore = sk, item, h.carried(snap, item)
	return Running, nil
}
