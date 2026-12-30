package skill

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/chestgate"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/path"
)

const (
	// The chest opens from 6 blocks; staying well inside leaves room for the
	// unit to still be drifting when the click lands.
	chestRange = 3.0
	chestSlots = 27
	// The item table carries no stack limit, so 64 is assumed. For an item that
	// stacks lower the server answers StatusOccupied, the slot is marked
	// rejected and the next is tried, so a wrong guess costs one request per
	// slot and cannot loop.
	fullStack = 64
	// The first open click is not always answered, as for one sent right after
	// a join while the unit still settles into the world, so it is sent again
	// every redoOpenTicks ticks until the window opens, up to openClicks in
	// all before the answer window makes a further click moot.
	redoOpenTicks = 60
	openClicks    = 4
)

var (
	// ErrChestFull says no slot of the chest takes more of the item.
	ErrChestFull   = errors.New("chest is full")
	errUnknownItem = errors.New("not in the server's item table")
)

// ChestWorld is the block store a deposit needs: blocks to walk and the chest's
// network hash to click it with.
type ChestWorld interface {
	path.Blocks
	BlockHash(protocol.BlockPos) (hash uint32, known bool)
}

type depositPhase int

const (
	dStart depositPhase = iota
	dWalk
	dOpen
	dMove
	dDrain
	dClimb
)

// A ContainerOpen can arrive after the wait gave up. The skill keeps sending
// inputs this many more ticks so a window that opens late is closed rather
// than left open on the server.
const drainTicks = 10

// Deposit moves an item from the inventory into a chest.
type Deposit struct {
	world ChestWorld
	// ground is the world the walk is planned in.
	ground ChestWorld
	self   func() belief.Snapshot
	chest  protocol.BlockPos
	item   string
	qty    int
	log    Logger

	started bool
	base    int
	phase   depositPhase
	nav     *navigator
	reach   chestApproach
	exit    pitExit

	opened   bool
	waited   int
	clicks   int
	names    map[int32]string
	itemID   int32
	rejected map[int]bool

	// Set once the skill has decided to fail but is still draining.
	drainErr error

	seen    ChestSeen
	hasSeen bool

	// The turn at a shared chest, and how much of what was moved it has been
	// told of.
	visit chestgate.Visit
	told  int
	// found is what the chest held as this turn began. renewed says this turn
	// began with the chest already open, so nothing was read as it did.
	found   map[string]int
	renewed bool
	// waited counts the ticks spent waiting for the turn, which a hurried
	// visit does not do for long.
	turnWaited int
	hurried    bool

	pending  bool
	reqID    int32
	reqSlot  int
	reqCount int
	before   int
	settling bool
	// enough, when set, is how many make a deposit that fills the chest a
	// success: what was asked is in, and the rest was extra.
	enough int
	// moved counts what the server has agreed to take. It bounds the deposit
	// when the inventory is filled again as fast as it empties.
	moved int
	// merging says the request in flight adds to a stack already there.
	merging bool
	// skipRefused tries the next slot whatever the reason a merge was refused
	// for: two stacks of one item need not stack at all.
	skipRefused bool
}

// NewDepositChest places qty of item into the chest at the position, filling
// slots 0-26 in order, and closes it again.
func NewDepositChest(world ChestWorld, self func() belief.Snapshot, chest protocol.BlockPos, item string, qty int, opts ...Option) Skill {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return &Deposit{world: world, ground: world, self: self, chest: chest, item: item, qty: qty, log: o.log, exit: pitExit{journal: o.scaffold, log: o.log, traps: o.traps}, rejected: map[int]bool{}, hurried: o.hurried}
}

func (d *Deposit) Name() string { return "deposit_chest" }

func (d *Deposit) Ready(s belief.Snapshot) error {
	if err := overworld(s); err != nil {
		return err
	}
	if have := count(s, d.item); have < d.qty {
		return fmt.Errorf("have %d %s, need %d", have, d.item, d.qty)
	}
	return nil
}

// Resume starts the visit again. Stop shut the chest, and a request in flight
// is forgotten: what was deposited shows in the inventory, which the amount
// left is read from.
func (d *Deposit) Resume() {
	d.report()
	d.exit.interrupt()
	d.phase, d.nav, d.opened, d.waited, d.clicks = dStart, nil, false, 0, 0
	d.pending, d.settling, d.drainErr = false, false, nil
	// The chest is opened anew, and so read anew.
	d.renewed = false
}

func (d *Deposit) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return d.fail(a, err)
	}
	snap := d.self()
	if err := overworld(snap); err != nil {
		return d.fail(a, err)
	}
	have := count(snap, d.item)
	if !d.started {
		d.started, d.base = true, have
	}
	for {
		var o outcome
		switch d.phase {
		case dStart:
			o = d.start(a)
		case dClimb:
			o = d.climb(a)
		case dWalk:
			o = d.walk(a)
		case dOpen:
			o = d.open(a, snap)
		case dMove:
			o = d.move(a, snap, have)
		case dDrain:
			o = d.drain(a)
		}
		if !o.again {
			return o.st, o.err
		}
	}
}

// report gives up the turn at the chest, saying what was stored on it.
func (d *Deposit) report() {
	if d.visit == nil {
		return
	}
	u := chestgate.Usage{Found: d.found}
	if n := d.moved - d.told; n > 0 {
		u.Stored = map[string]int{d.item: n}
	}
	d.visit.End(u)
	d.visit, d.told, d.found = nil, d.moved, nil
}

// renew takes a fresh turn with the chest still open. It reports no contents:
// the chest is not read again, and the last reading is out of date.
func (d *Deposit) renew(g chestgate.Gate) {
	d.report()
	d.visit, d.renewed, d.turnWaited = g.Visit(chestAt(d.chest)), true, 0
}

// awaitTurn waits out a turn that has not come.
func (d *Deposit) awaitTurn(a Actuator) outcome {
	if d.turnWaited++; d.hurried && d.turnWaited >= waitTicks {
		return d.failed(a, ErrNoTurn)
	}
	return d.idle(a)
}

// fail ends the skill with the chest shut.
func (d *Deposit) fail(a Actuator, err error) (Status, error) {
	if open, _, _ := a.Container(); open {
		_ = a.CloseContainer()
	}
	d.report()
	return Failed, err
}

// Stop shuts the chest when the skill is abandoned.
func (d *Deposit) Stop(a Actuator) {
	d.exit.stop(a)
	_, _ = d.fail(a, nil)
}

// Waiting says why a climb out is holding off.
func (d *Deposit) Waiting() (string, bool) { return d.exit.waiting() }

func (d *Deposit) failed(a Actuator, err error) outcome {
	st, err := d.fail(a, err)
	return outcome{st: st, err: err}
}

func (d *Deposit) start(a Actuator) outcome {
	name, known := d.world.Block(d.chest)
	if !known {
		if d.waited++; d.waited >= chunkWaitTicks {
			return d.failed(a, ErrChestChunkNotLoaded)
		}
		return d.idle(a)
	}
	d.waited = 0
	if name != "chest" && name != "trapped_chest" {
		if g := gateOf(a); g != nil {
			g.Gone(chestAt(d.chest))
		}
		return d.failed(a, errors.New("no chest at the target"))
	}
	p := a.Pose()
	if centre(d.chest).Sub(eyeOf(p.Feet)).Len() <= chestRange {
		d.phase = dOpen
		return next
	}
	nav, res := d.reach.pick(d.ground, d.chest, p)
	switch res {
	case approachNone:
		return d.failed(a, errors.New("no standing spot within reach of the chest"))
	case approachGiveUp:
		return d.stuck(a, d.reach.err())
	case approachWait:
		d.reach.pause()
		return d.idle(a)
	}
	d.nav, d.phase = nav, dWalk
	return next
}

// standCell picks the standing spot within reach of a chest that is nearest
// the unit. The chest's own cell is not one: a chest is lower than a block, so
// a unit can stand on it, and one that did tried to open what it stood on.
func standCell(world ChestWorld, chest protocol.BlockPos, p act.Pose) (protocol.BlockPos, bool) {
	best, bestD, found := protocol.BlockPos{}, float32(1e30), false
	const span = 3
	for dx := int32(-span); dx <= span; dx++ {
		for dy := int32(-span); dy <= span; dy++ {
			for dz := int32(-span); dz <= span; dz++ {
				c := protocol.BlockPos{chest.X() + dx, chest.Y() + dy, chest.Z() + dz}
				if c == chest {
					continue
				}
				if centre(chest).Sub(standEye(c)).Len() > chestRange-arriveSlack || !path.Standable(world, c) {
					continue
				}
				if dist := centre(c).Sub(p.Feet).LenSqr(); dist < bestD {
					best, bestD, found = c, dist, true
				}
			}
		}
	}
	return best, found
}

func (d *Deposit) walk(a Actuator) outcome {
	st, err := d.nav.step(a)
	switch st {
	case Running:
		return outcome{st: Running}
	case Done:
		d.phase = dOpen
		return next
	}
	var te tickError
	if !errors.As(err, &te) && d.reach.walkFailed(err) {
		d.nav, d.phase = nil, dStart
		return d.idle(a)
	}
	if errors.As(err, &te) {
		return d.failed(a, fmt.Errorf("getting to the chest: %w", err))
	}
	return d.stuck(a, fmt.Errorf("getting to the chest: %w", err))
}

// stuck is a chest no walk gets to: a unit shut in a pit pillars out and walks
// again, and any other fails with why.
func (d *Deposit) stuck(a Actuator, reason error) outcome {
	if err := d.exit.outOfPit(d.world, d.self, d.chest, a.Pose(), reason); err != nil {
		return d.failed(a, err)
	}
	d.nav, d.phase = nil, dClimb
	return d.idle(a)
}

func (d *Deposit) climb(a Actuator) outcome {
	done, err := d.exit.step(a)
	switch {
	case err != nil:
		return d.failed(a, err)
	case done:
		d.phase, d.reach = dStart, chestApproach{hurried: d.reach.hurried}
		return d.idle(a)
	}
	return outcome{st: Running}
}

func (d *Deposit) idle(a Actuator) outcome {
	p := a.Pose()
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return d.failed(a, err)
	}
	return outcome{st: Running}
}

func (d *Deposit) open(a Actuator, snap belief.Snapshot) outcome {
	if !d.opened {
		// Storing takes nothing from anyone, so it goes ahead whatever the
		// answer; only the claim on what is stored needs a turn.
		if g := gateOf(a); g != nil && g.Keeps(d.item) {
			if d.visit == nil {
				d.visit, d.renewed, d.turnWaited = g.Visit(chestAt(d.chest)), false, 0
				return d.idle(a)
			}
			if state, _, _ := d.visit.Poll(); state == chestgate.Pending {
				return d.awaitTurn(a)
			}
		}
		if err := d.clickOn(a, snap); err != nil {
			return d.failed(a, err)
		}
		d.opened, d.waited, d.clicks = true, 0, 1
		return d.idle(a)
	}
	if open, _, pos := a.Container(); open && pos == d.chest && len(a.ContainerContent()) >= chestSlots {
		if d.clicks > 1 && d.log != nil {
			d.log.Info("chest_open_clicks", map[string]any{"clicks": d.clicks})
		}
		table := a.ItemTable()
		id, ok := table[d.item]
		if !ok {
			return d.failed(a, fmt.Errorf("item %q is %w", d.item, errUnknownItem))
		}
		d.itemID = id
		d.names = itemNames(table)
		d.phase = dMove
		return next
	}
	if d.waited++; d.waited >= answerTicks {
		if d.log != nil {
			d.log.Info("chest_open_clicks", map[string]any{"clicks": d.clicks, "opened": false})
		}
		d.drainErr = ErrChestNotOpened
		d.phase, d.waited = dDrain, 0
		return next
	}
	// One click can be swallowed, so the same one is sent again while the
	// window stays shut.
	if d.clicks < openClicks && d.waited%redoOpenTicks == 0 {
		if err := d.clickOn(a, snap); err != nil {
			return d.failed(a, err)
		}
		d.clicks++
	}
	return d.idle(a)
}

func (d *Deposit) clickOn(a Actuator, snap belief.Snapshot) error {
	held := holdable(snap, d.item)
	hash, known := d.world.BlockHash(d.chest)
	if !known {
		return errors.New("the chest's block is not known")
	}
	p := a.Pose()
	if err := a.SelectHotbar(held.Slot, held); err != nil {
		return err
	}
	return a.OpenChest(d.chest, faceToward(d.chest, eyeOf(p.Feet)), held.Slot, held, hash)
}

// drain waits a few more ticks for a late ContainerOpen, then fails with the
// open's timeout. fail closes the window if it did open.
func (d *Deposit) drain(a Actuator) outcome {
	if open, _, _ := a.Container(); open || d.waited >= drainTicks {
		return d.failed(a, d.drainErr)
	}
	d.waited++
	return d.idle(a)
}

// holdable picks the hotbar stack to hold while clicking: the item itself if
// it is there, else anything, since the click quotes the held item. With an
// empty hotbar it is the zero Item, an empty hand in slot 0.
func holdable(s belief.Snapshot, item string) belief.Item {
	var any belief.Item
	found := false
	for _, it := range s.Inventory {
		if it.Slot >= hotbarSlots {
			continue
		}
		if it.Name == item {
			return it
		}
		if !found {
			any, found = it, true
		}
	}
	// An empty hotbar is a valid state: hold slot 0 with nothing in it.
	return any
}

func (d *Deposit) move(a Actuator, snap belief.Snapshot, have int) outcome {
	if open, _, pos := a.Container(); !open || pos != d.chest {
		return d.failed(a, errors.New("chest closed before the deposit finished"))
	}

	if d.pending {
		status, answered := a.Response(d.reqID)
		if !answered {
			if d.waited++; d.waited >= answerTicks {
				return d.failed(a, fmt.Errorf("no answer to the deposit request within %d ticks", answerTicks))
			}
			return d.idle(a)
		}
		d.pending = false
		if status == act.StatusOK {
			d.moved += d.reqCount
		}
		switch status {
		case act.StatusOK:
			// What is left is read from belief, which applies the same
			// response, so wait until it has.
			d.settling, d.waited = true, 0
		case act.StatusOccupied:
			d.rejected[d.reqSlot] = true
		case act.StatusBadSource:
			return d.failed(a, ErrSourceRejected)
		default:
			if !d.skipRefused || !d.merging {
				return d.failed(a, fmt.Errorf("server rejected the deposit with status %d", status))
			}
			d.rejected[d.reqSlot] = true
		}
	}
	if d.settling {
		if have >= d.before {
			if d.waited++; d.waited >= answerTicks {
				return d.failed(a, fmt.Errorf("inventory did not show the deposit within %d ticks", answerTicks))
			}
			return d.idle(a)
		}
		d.settling = false
	}

	if d.visit != nil {
		switch state, _, _ := d.visit.Poll(); {
		case state == chestgate.Pending:
			return d.awaitTurn(a)
		// A long deposit takes a fresh turn while the old one is still good,
		// so that what it stored is claimed.
		case d.visit.Lapsed():
			d.renew(gateOf(a))
			return d.idle(a)
		case state == chestgate.Granted && d.found == nil && !d.renewed:
			d.found = chestItems(a, d.names)
		}
	}

	remaining := min(d.qty-(d.base-have), d.qty-d.moved)
	if remaining <= 0 {
		return d.finish(a)
	}
	var from belief.Item
	for _, it := range snap.Inventory {
		if it.Name == d.item {
			from = it
			break
		}
	}
	if from.Count == 0 {
		return d.failed(a, fmt.Errorf("no %s left to deposit", d.item))
	}
	content := a.ContainerContent()
	slot, room, ok := d.slotFor(content)
	if !ok {
		if d.enough > 0 && d.moved >= d.enough {
			return d.finish(a)
		}
		return d.failed(a, ErrChestFull)
	}
	n := min(remaining, from.Count, room)
	id, err := a.Deposit(from, n, byte(slot))
	if err != nil {
		return d.failed(a, err)
	}
	d.pending, d.reqID, d.reqSlot, d.reqCount, d.before, d.waited = true, id, slot, n, have, 0
	d.merging = content[slot].Stack.Count > 0 && content[slot].Stack.NetworkID != 0
	return d.idle(a)
}

// slotFor finds the first chest slot that takes more of the item. The server
// never reports a full chest, so fullness is read from the slots: each holds
// another item or a full stack.
func (d *Deposit) slotFor(content []protocol.ItemInstance) (slot, room int, ok bool) {
	for i := 0; i < chestSlots && i < len(content); i++ {
		if d.rejected[i] {
			continue
		}
		s := content[i].Stack
		switch {
		case s.Count == 0 || s.NetworkID == 0:
			return i, fullStack, true
		case s.NetworkID == d.itemID && int(s.Count) < fullStack:
			return i, fullStack - int(s.Count), true
		}
	}
	return 0, 0, false
}

// Seen is the chest's contents as they stood when the deposit finished.
func (d *Deposit) Seen() (ChestSeen, bool) { return d.seen, d.hasSeen }

func (d *Deposit) finish(a Actuator) outcome {
	items := chestItems(a, d.names)
	if d.log != nil {
		d.log.Info("chest_contents", map[string]any{"items": items})
	}
	if err := a.CloseContainer(); err != nil {
		return d.failed(a, err)
	}
	d.report()
	d.seen, d.hasSeen = ChestSeen{Chest: d.chest, Items: items, At: time.Now()}, true
	return outcome{st: Done}
}
