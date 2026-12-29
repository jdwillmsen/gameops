package skill

import (
	"context"
	"errors"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/inventory"
)

// ErrInventoryFull says there is no slot and no part-filled stack for what the
// unit is after.
var ErrInventoryFull = errors.New("inventory is full")

// WithPolicy sets how much of a material a task leaves with the unit when it
// puts the rest away.
func WithPolicy(p inventory.Policy) Option { return func(o *options) { o.policy = &p } }

func policyOf(opts []Option) inventory.Policy {
	var o options
	for _, f := range opts {
		f(&o)
	}
	if o.policy != nil {
		return *o.policy
	}
	return inventory.Default()
}

// roomFor is how many more of an item the inventory can take.
func roomFor(s belief.Snapshot, item string) int {
	room := (inventorySlots - len(s.Inventory)) * fullStack
	for _, it := range s.Inventory {
		if it.Name == item {
			room += max(fullStack-it.Count, 0)
		}
	}
	return max(room, 0)
}

// surplusOf is what the unit carries of an item beyond its reserve.
func surplusOf(s belief.Snapshot, pol inventory.Policy, item string) int {
	keep, ok := pol.Reserve(item)
	if !ok {
		return 0
	}
	return max(count(s, item)-keep, 0)
}

// Store is the deposit a gather ends with: what was gathered, and with it
// whatever earlier runs left in the bag beyond the unit's reserve.
type Store struct {
	Skill
	world ChestWorld
	self  func() belief.Snapshot
	chest protocol.BlockPos
	item  string
	qty   int
	opts  []Option
}

// NewStore deposits at least qty of item into the chest.
func NewStore(world ChestWorld, self func() belief.Snapshot, chest protocol.BlockPos, item string, qty int, opts ...Option) Skill {
	return &Store{world: world, self: self, chest: chest, item: item, qty: qty, opts: opts}
}

func (s *Store) Name() string { return "deposit_chest" }

// Ready fixes the amount, which is only known once the gathering is over.
func (s *Store) Ready(sn belief.Snapshot) error {
	n := max(s.qty, surplusOf(sn, policyOf(s.opts), s.item))
	d := NewDepositChest(s.world, s.self, s.chest, s.item, n, s.opts...).(*Deposit)
	d.enough = s.qty
	s.Skill = d
	return s.Skill.Ready(sn)
}

func (s *Store) Stop(a Actuator) {
	if st, ok := s.Skill.(Stopper); ok {
		st.Stop(a)
	}
}

func (s *Store) Resume() {
	if r, ok := s.Skill.(Resumer); ok {
		r.Resume()
	}
}

func (s *Store) Waiting() (string, bool) {
	if w, ok := s.Skill.(Waiter); ok {
		return w.Waiting()
	}
	return "", false
}

func (s *Store) Seen() (ChestSeen, bool) {
	if sr, ok := s.Skill.(Seer); ok {
		return sr.Seen()
	}
	return ChestSeen{}, false
}

// Unload puts a unit's surplus of an item away before the work that would pick
// up more of it, when the bag has no room for what that work is to bring.
// Without it a full unit fails before it ever reaches its deposit.
type Unload struct {
	inner Skill
	world ChestWorld
	self  func() belief.Snapshot
	chest protocol.BlockPos
	item  string
	qty   int
	opts  []Option

	store    *Deposit
	seen     ChestSeen
	hasSeen  bool
	unloaded bool
	// after is what the unit held of the item once unloaded, before the work
	// could add to it.
	after int
	// working says the inner skill has taken over; ready, that it needs no
	// Ready of its own.
	working, ready bool
}

// NewUnload runs inner after making room for qty of item.
func NewUnload(world ChestWorld, self func() belief.Snapshot, chest protocol.BlockPos, item string, qty int, inner Skill, opts ...Option) Skill {
	u := &Unload{inner: inner, world: world, self: self, chest: chest, item: item, qty: qty, opts: opts}
	if p, ok := inner.(Progresser); ok {
		return progressing{u, p}
	}
	return u
}

// Unwrap is the work the unit does once it has room.
func (u *Unload) Unwrap() Skill { return u.inner }

func (u *Unload) Name() string {
	if u.store != nil {
		return u.store.Name()
	}
	return u.inner.Name()
}

func (u *Unload) Ready(s belief.Snapshot) error {
	if err := overworld(s); err != nil {
		return err
	}
	u.store, u.working, u.ready = nil, false, false
	if roomFor(s, u.item) < u.qty {
		if n := surplusOf(s, policyOf(u.opts), u.item); n > 0 {
			u.store = NewDepositChest(u.world, u.self, u.chest, u.item, n, u.opts...).(*Deposit)
			return u.store.Ready(s)
		}
		if roomFor(s, u.item) == 0 {
			return ErrInventoryFull
		}
	}
	u.working, u.ready = true, true
	return u.inner.Ready(s)
}

func (u *Unload) Step(ctx context.Context, a Actuator) (Status, error) {
	if u.store != nil {
		st, err := u.store.Step(ctx, a)
		if v, ok := u.store.Seen(); ok {
			u.seen, u.hasSeen = v, true
		}
		if st != Done {
			return st, err
		}
		// The work starts in the same tick, so it still carries one input.
		u.store, u.unloaded, u.after = nil, true, count(u.self(), u.item)
	}
	if !u.ready {
		if err := u.inner.Ready(u.self()); err != nil {
			return Failed, err
		}
		u.ready = true
	}
	u.working = true
	return u.inner.Step(ctx, a)
}

// Unloaded says, once, that the bag was just emptied, and what of the item was
// left in it: the count progress now starts from.
func (u *Unload) Unloaded() (int, bool) {
	done := u.unloaded
	u.unloaded = false
	return u.after, done
}

func (u *Unload) current() Skill {
	if u.store != nil {
		return u.store
	}
	return u.inner
}

func (u *Unload) Stop(a Actuator) {
	if st, ok := u.current().(Stopper); ok {
		st.Stop(a)
	}
}

func (u *Unload) Resume() {
	if u.store != nil {
		u.store.Resume()
		return
	}
	if !u.working {
		return
	}
	if r, ok := u.inner.(Resumer); ok {
		r.Resume()
		return
	}
	u.ready = false
}

func (u *Unload) Waiting() (string, bool) {
	if w, ok := u.current().(Waiter); ok {
		return w.Waiting()
	}
	return "", false
}

func (u *Unload) Seen() (ChestSeen, bool) {
	if sr, ok := u.current().(Seer); ok {
		if v, ok := sr.Seen(); ok {
			return v, true
		}
	}
	return u.seen, u.hasSeen
}

func (u *Unload) Spent() bool {
	s, ok := u.inner.(Spender)
	return ok && s.Spent()
}

func (u *Unload) Stalled() bool {
	s, ok := u.inner.(Spender)
	return ok && s.Stalled()
}

// progressing is an Unload whose work counts its own progress. The others are
// counted from the inventory by whoever runs them.
type progressing struct {
	*Unload
	of Progresser
}

func (p progressing) Progress() int {
	if !p.working {
		return 0
	}
	return p.of.Progress()
}
