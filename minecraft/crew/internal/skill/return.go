package skill

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

const (
	// A chest nearer than this is left to the deposit's own walk; one further
	// off may not even be loaded, so the unit walks toward it first.
	returnNear   = 16
	returnWithin = 4
	// The inventory's slots, hotbar included.
	mainSlots = 36
	// Whatever hands the unit its kit may only just have been told the unit
	// is emptying itself, so nothing moves until it has had time to stop.
	returnLead = 100
)

// gridHolder is implemented by an actuator that can tell what a failed craft
// left in a crafting grid, which the inventory does not list.
type gridHolder interface {
	GridHeld() (own, table bool)
	EmptyGrid()
}

// Unequipper is implemented by an actuator that can take off what is worn or
// held in the offhand. Like Equipper it is apart from Actuator.
type Unequipper interface {
	Unequip(from belief.Item, bodySlot, toSlot int) (int32, error)
	OpenInventory() bool
}

// ReturnInventory puts everything the unit carries, wears and holds into a row
// of chests. It never drops anything: what the chests will not take stays with
// the unit, and the skill fails saying so.
type ReturnInventory struct {
	world  ChestWorld
	self   func() belief.Snapshot
	chests []protocol.BlockPos
	opts   []Option
	log    Logger

	// step is the walk or the deposit under way, for item at chest.
	step  Skill
	item  string
	chest int
	// next is the first chest not yet found full of an item, broken the chests
	// that cannot be walked to or opened, and why the last thing that stopped
	// a stack going in.
	next   map[string]int
	broken map[int]bool
	why    error

	// screen says the inventory is shown to take a worn piece off, and kept
	// the body slots the server would not give up.
	screen   bool
	pending  bool
	settling bool
	req      int32
	body     int
	waited   int
	kept     [act.OffhandSlot + 1]bool

	// confirmed says a chest has been opened since the last stack moved, which
	// has the server send everything the unit carries again. asked is what it
	// had sent when that chest was opened.
	confirmed bool
	asked     [3]uint32

	// had is how much of each item the unit held before the first of it was
	// put away, put how much the chests have taken since, and bare the body
	// slots taken off. Together they show a server that hands things back.
	had  map[string]int
	put  map[string]int
	bare [act.OffhandSlot + 1]bool

	lead     int
	regarded bool

	// table is the trip under way to take back what a craft left in a crafting
	// table, which the server keeps until a table is opened again and destroys
	// if the unit leaves first. visited keeps it to one trip.
	table   Skill
	visited bool

	seen    ChestSeen
	hasSeen bool
}

// NewReturnInventory fills the chests in order.
func NewReturnInventory(world ChestWorld, self func() belief.Snapshot, chests []protocol.BlockPos, opts ...Option) Skill {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return &ReturnInventory{world: world, self: self, chests: chests, opts: opts, log: o.log, next: map[string]int{}, broken: map[int]bool{}, had: map[string]int{}, put: map[string]int{}}
}

func (r *ReturnInventory) Name() string { return "return_inventory" }

func (r *ReturnInventory) Ready(s belief.Snapshot) error { return overworld(s) }

// Seen is the last chest the skill closed.
func (r *ReturnInventory) Seen() (ChestSeen, bool) { return r.seen, r.hasSeen }

// Stop shuts whatever window the skill has open.
func (r *ReturnInventory) Stop(a Actuator) {
	if st, ok := r.step.(Stopper); ok {
		st.Stop(a)
	}
	if open, _, _ := a.Container(); open {
		_ = a.CloseContainer()
	}
}

// Resume picks the next stack afresh: a fight may have used up some of what
// the step under way was counting on.
func (r *ReturnInventory) Resume() {
	r.count(r.step)
	// An interrupted trip to the table is made again.
	if r.table != nil {
		r.table, r.visited = nil, false
	}
	r.step, r.screen, r.pending, r.settling, r.waited, r.confirmed = nil, false, false, false, 0, false
}

func (r *ReturnInventory) Step(ctx context.Context, a Actuator) (Status, error) {
	before := a.Ticks()
	st, err := r.advance(ctx, a)
	// A step that only moved on to the next still owes the tick its input.
	if st == Running && a.Ticks() == before {
		p := a.Pose()
		if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
			r.Stop(a)
			return Failed, err
		}
	}
	return st, err
}

func (r *ReturnInventory) fail(a Actuator, err error) (Status, error) {
	r.Stop(a)
	return Failed, fmt.Errorf("return incomplete: %w", err)
}

func (r *ReturnInventory) advance(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return r.fail(a, err)
	}
	snap := r.self()
	if err := overworld(snap); err != nil {
		return r.fail(a, err)
	}
	if snap.InventoryUnknown {
		if r.waited++; r.waited >= chunkWaitTicks {
			return r.fail(a, errors.New("the server has not sent the inventory"))
		}
		return Running, nil
	}
	if r.lead < returnLead {
		r.lead++
		return Running, nil
	}
	if r.step != nil {
		r.advanceStep(ctx, a)
		return Running, nil
	}
	if r.table != nil {
		if st, _ := r.table.Step(ctx, a); st != Running {
			r.table.(Stopper).Stop(a)
			r.table = nil
		}
		return Running, nil
	}
	if !r.pending && !r.settling {
		if name := r.cameBack(snap); name != "" {
			return r.fail(a, fmt.Errorf("%s came back after it was put away: something is giving the unit its kit, or it keeps picking more up", name))
		}
	}
	if r.screen {
		return r.takeOff(a, snap)
	}
	// Weapons go last, so a unit attacked on the way still has one.
	if name, n, ok := r.pick(snap, func(n string) bool { return armourSlotOf(n) < 0 && !isWeapon(n) }); ok {
		r.begin(a, name, n)
		return Running, nil
	}
	if name, n, ok := r.pick(snap, func(n string) bool { return armourSlotOf(n) >= 0 }); ok {
		r.begin(a, name, n)
		return Running, nil
	}
	if _, _, ok := r.onBody(snap); ok {
		return r.takeOff(a, snap)
	}
	if name, n, ok := r.pick(snap, isWeapon); ok {
		r.begin(a, name, n)
		return Running, nil
	}
	if len(snap.Inventory) == 0 && len(snap.Worn) == 0 && snap.Offhand == nil {
		if r.confirmed {
			return r.finish(a, snap)
		}
		// What the unit believes it moved is not proof that it did.
		i := r.chestFor("")
		if i >= len(r.chests) {
			return r.fail(a, r.why)
		}
		r.begin(a, "", i)
		return Running, nil
	}
	why := r.why
	if why == nil {
		why = errors.New("some items could not be moved")
	}
	return r.fail(a, why)
}

// finish ends a return that believes it is empty, once the server has sent all
// of it again and no craft has left anything behind.
func (r *ReturnInventory) finish(a Actuator, snap belief.Snapshot) (Status, error) {
	for i, n := range snap.ContentsSent {
		if n == r.asked[i] {
			if r.waited++; r.waited >= answerTicks {
				return r.fail(a, errors.New("the server did not send the inventory again"))
			}
			return Running, nil
		}
	}
	g, ok := a.(gridHolder)
	if !ok {
		return Done, nil
	}
	own, table := g.GridHeld()
	switch {
	case own && !r.regarded:
		r.regarded = true
		g.EmptyGrid()
	case table && !r.visited:
		steps := []Skill{&emptyTableGrid{Craft{world: r.world, self: r.self}}}
		// One already in reach is opened from here: it may have no spot to
		// stand closer to it.
		if _, inReach := findTable(r.world, a.Pose()); !inReach {
			at, found := r.tableByChest()
			if !found {
				return r.fail(a, errors.New("items are left in a crafting table's grid and no table is near to take them back"))
			}
			steps = append([]Skill{NewNear(r.world, r.self, at, tableStand)}, steps...)
		}
		r.visited = true
		r.table = &sequence{steps: steps}
	case own || table:
		return r.fail(a, errors.New("items are left in the crafting grid"))
	default:
		return Done, nil
	}
	r.recheck()
	return Running, nil
}

// recheck has the inventory asked for and put away again, after a grid gave
// something up. What comes out of one was never counted, so it is not a sign of
// anything handing it back.
func (r *ReturnInventory) recheck() {
	r.confirmed, r.waited = false, 0
	clear(r.had)
	clear(r.put)
}

// tableByChest is a crafting table near one of the chests.
func (r *ReturnInventory) tableByChest() (protocol.BlockPos, bool) {
	for _, chest := range r.chests {
		if at, ok := findBlock(r.world, chest, craftingTable, tableSearch); ok {
			return at, true
		}
	}
	return protocol.BlockPos{}, false
}

// holding is how much of an item the unit carries, wears and holds.
func holding(s belief.Snapshot, name string) int {
	n := count(s, name)
	for _, it := range s.Worn {
		if it.Name == name {
			n += it.Count
		}
	}
	if s.Offhand != nil && s.Offhand.Name == name {
		n += s.Offhand.Count
	}
	return n
}

// cameBack names something the unit holds again after giving it up, or "".
func (r *ReturnInventory) cameBack(s belief.Snapshot) string {
	for _, it := range s.Worn {
		if r.bare[it.Slot] {
			return it.Name
		}
	}
	if s.Offhand != nil && r.bare[act.OffhandSlot] {
		return s.Offhand.Name
	}
	// Less than was put away is taken for a pickup and put away too. That
	// stops once as much again as the unit started with has turned up, which
	// keeps the chests from filling for ever.
	for name, n := range r.put {
		if h := holding(s, name); n > 0 && h > 0 && h+n >= 2*r.had[name] {
			return name
		}
	}
	return ""
}

// count adds what a deposit got into its chest to what has been put away.
func (r *ReturnInventory) count(step Skill) {
	if dep, ok := step.(*Deposit); ok {
		r.put[dep.item] += dep.moved
		dep.moved = 0
	}
}

func isWeapon(name string) bool {
	if name == "bow" || name == "crossbow" || name == "trident" || name == "mace" {
		return true
	}
	return strings.HasSuffix(name, "_sword") || strings.HasSuffix(name, "_axe") || strings.HasSuffix(name, "_spear")
}

// pick is the first item by name of those wanted that still has a chest to try,
// with how many of it are carried.
func (r *ReturnInventory) pick(s belief.Snapshot, want func(string) bool) (string, int, bool) {
	var names []string
	for _, it := range s.Inventory {
		if want(it.Name) && r.chestFor(it.Name) < len(r.chests) {
			names = append(names, it.Name)
		}
	}
	if len(names) == 0 {
		return "", 0, false
	}
	name := slices.Min(names)
	return name, count(s, name), true
}

func (r *ReturnInventory) chestFor(item string) int {
	i := r.next[item]
	for i < len(r.chests) && r.broken[i] {
		i++
	}
	return i
}

// begin starts the walk to the item's chest, or what to do at it when it is
// near: the deposit, or with no item a look inside.
func (r *ReturnInventory) begin(a Actuator, item string, n int) {
	r.item, r.chest = item, r.chestFor(item)
	r.confirmed = false
	at := r.chests[r.chest]
	p := a.Pose()
	d := centre(at).Sub(p.Feet)
	if _, loaded := r.world.Block(at); !loaded || d.X()*d.X()+d.Z()*d.Z() > returnNear*returnNear {
		r.step = NewGoHome(r.world, r.self, at, returnWithin, r.opts...)
		return
	}
	r.step = r.atChest(item, n)
}

func (r *ReturnInventory) atChest(item string, n int) Skill {
	at := r.chests[r.chest]
	if item == "" {
		r.asked = r.self().ContentsSent
		return NewInspect(r.world, r.self, at, r.opts...)
	}
	dep := NewDepositChest(r.world, r.self, at, item, n, r.opts...).(*Deposit)
	dep.skipRefused = true
	if _, ok := r.had[item]; !ok {
		r.had[item] = holding(r.self(), item)
	}
	return dep
}

func (r *ReturnInventory) advanceStep(ctx context.Context, a Actuator) {
	step := r.step
	st, err := step.Step(ctx, a)
	if st == Running {
		return
	}
	r.step = nil
	r.count(step)
	if seer, ok := step.(Seer); ok {
		if seen, ok := seer.Seen(); ok {
			r.seen, r.hasSeen = seen, true
		}
	}
	_, walk := step.(*GoHome)
	dep, deposit := step.(*Deposit)
	if st != Failed {
		switch {
		// The walk is followed by what it was for, without asking again how
		// far off the chest is.
		case walk:
			r.step = r.atChest(r.item, count(r.self(), r.item))
		case !deposit:
			r.confirmed, r.waited = true, 0
		}
		return
	}
	r.why = err
	// An item the server cannot name a request for says nothing against the
	// chest or the other items.
	if errors.Is(err, errUnknownItem) {
		r.next[r.item] = len(r.chests)
		return
	}
	// Anything that stopped the unit before it could move a stack is the
	// chest's trouble, and would stop the next item the same way.
	if !deposit || dep.phase != dMove {
		r.broken[r.chest] = true
	} else {
		r.next[r.item] = r.chest + 1
	}
	if r.log != nil {
		r.log.Info("return_chest_passed_over", map[string]any{"item": r.item, "error": err.Error()})
	}
}

// onBody is the next worn or offhand piece still to take off.
func (r *ReturnInventory) onBody(s belief.Snapshot) (belief.Item, int, bool) {
	for _, it := range s.Worn {
		if !r.kept[it.Slot] {
			return it, it.Slot, true
		}
	}
	if s.Offhand != nil && !r.kept[act.OffhandSlot] {
		return *s.Offhand, act.OffhandSlot, true
	}
	return belief.Item{}, 0, false
}

func freeSlot(s belief.Snapshot) (int, bool) {
	var used [mainSlots]bool
	for _, it := range s.Inventory {
		if it.Slot >= 0 && it.Slot < mainSlots {
			used[it.Slot] = true
		}
	}
	// The last free slot, since a kit handed out by hotbar slot would replace
	// a piece put in the first.
	for i := mainSlots - 1; i >= 0; i-- {
		if !used[i] {
			return i, true
		}
	}
	return 0, false
}

// keepOn leaves what is worn where it is.
func (r *ReturnInventory) keepOn(why error) {
	r.note(why)
	for i := range r.kept {
		r.kept[i] = true
	}
}

// note records why a piece stays on.
func (r *ReturnInventory) note(why error) {
	r.why = why
	if r.log != nil {
		r.log.Info("return_piece_kept", map[string]any{"error": why.Error(), "slot": r.body})
	}
}

// takeOff moves worn pieces into free inventory slots, one a request, with the
// inventory screen open, which the server requires.
func (r *ReturnInventory) takeOff(a Actuator, snap belief.Snapshot) (Status, error) {
	u, ok := a.(Unequipper)
	if !ok {
		r.keepOn(errors.New("this unit cannot take armour off"))
		return Running, nil
	}
	if !r.screen {
		if _, free := freeSlot(snap); !free {
			r.keepOn(errors.New("no free slot to take armour off into"))
			return Running, nil
		}
		if !u.OpenInventory() {
			r.keepOn(errors.New("the inventory screen did not open"))
			return Running, nil
		}
		r.screen, r.waited = true, 0
		return Running, nil
	}
	if r.pending {
		status, answered := a.Response(r.req)
		if !answered {
			if r.waited++; r.waited >= answerTicks {
				r.pending = false
				r.keepOn(errors.New("no answer to taking armour off"))
			}
			return Running, nil
		}
		r.pending, r.waited = false, 0
		if status == act.StatusOK {
			r.settling = true
		} else {
			r.kept[r.body] = true
			r.note(fmt.Errorf("server kept a worn piece on with status %d", status))
		}
	}
	if r.settling {
		// Belief reads the same answer, so wait until it shows the slot empty.
		still := r.body == act.OffhandSlot && snap.Offhand != nil ||
			slices.ContainsFunc(snap.Worn, func(it belief.Item) bool { return it.Slot == r.body })
		if still {
			if r.waited++; r.waited >= answerTicks {
				r.settling, r.kept[r.body] = false, true
				r.note(errors.New("inventory did not show a piece taken off"))
			}
			return Running, nil
		}
		r.settling, r.waited, r.bare[r.body] = false, 0, true
	}
	open, _, _ := a.Container()
	it, body, more := r.onBody(snap)
	to, free := freeSlot(snap)
	if !open || !more || !free {
		// Shut, so the deposit can open a chest again. With no slot free the
		// pieces already off go into the chest first.
		r.screen = false
		if open {
			if err := a.CloseContainer(); err != nil {
				return r.fail(a, err)
			}
		}
		return Running, nil
	}
	req, err := u.Unequip(it, body, to)
	if err != nil {
		r.body, r.kept[body] = body, true
		r.note(err)
		return Running, nil
	}
	r.pending, r.req, r.body, r.waited = true, req, body, 0
	return Running, nil
}
