package skill

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/chestgate"
)

const inventorySlots = 36

// ErrSourceRejected is the failure of a transfer whose source stack the server
// no longer knows, as when another unit took from it first.
var ErrSourceRejected = errors.New("server rejected the source stack")

// ErrChestChunkNotLoaded is the failure of a withdraw whose target block is
// still unknown after waiting out its chance to arrive, as on a cold join
// where the server has not sent the chunk the chest sits in.
var ErrChestChunkNotLoaded = errors.New("the chest's chunk is not loaded")

// ErrChestNotOpened is the failure of a chest open whose click on a known,
// reachable chest brought no ContainerOpen within its answer window, as on a
// cold join while the unit is still settling into the world. Both a withdraw
// and a deposit open a chest, so both time out into it.
var ErrChestNotOpened = fmt.Errorf("chest did not open within %d ticks", answerTicks)

type withdrawPhase int

const (
	wStart withdrawPhase = iota
	wWalk
	wOpen
	wTake
	wWear
	wDrain
	wClimb
)

// Withdraw moves wanted items from a chest into the inventory.
type Withdraw struct {
	world ChestWorld
	// ground is the world the walk is planned in.
	ground ChestWorld
	self   func() belief.Snapshot
	chest  protocol.BlockPos
	want   map[string]int
	log    Logger
	// groups ask for items by ranking rather than by name.
	groups []group
	// slots bounds the inventory slots withdrawn items may land in, except
	// for the items in anywhere.
	slots    int
	anywhere map[string]bool
	wear     bool
	hurried  bool

	phase wPhaseState
	reach chestApproach
	exit  pitExit

	turn chestTurn

	seen    ChestSeen
	hasSeen bool
}

// wPhaseState holds the mutable state, apart from the fixed request.
type wPhaseState struct {
	p       withdrawPhase
	nav     *navigator
	opened  bool
	waited  int
	clicks  int
	names   map[int32]string
	taken   map[string]int
	full    bool
	drain   error
	pending bool
	reqID   int32
	// The request in flight: the item, how many, and the destination slot.
	item     string
	n        int
	toSlot   int
	before   int
	settling bool
	rejected map[int]bool
	// Whether the inventory screen is up to wear on, the armour piece in flight,
	// and the pieces the server turned down.
	screen      bool
	wearItem    string
	wearPending bool
	wearReq     int32
	wearSlot    int
	wearSettle  bool
	wearSkip    map[int]bool
	worn        int
}

// NewWithdrawChest takes up to want[item] of each listed item out of the
// chest at the position, while the inventory has room, and closes it again.
// It only fills empty slots and stacks of the same item, so a tool in the
// inventory is never displaced.
func NewWithdrawChest(world ChestWorld, self func() belief.Snapshot, chest protocol.BlockPos, want map[string]int, opts ...Option) Skill {
	var o options
	for _, f := range opts {
		f(&o)
	}
	w := &Withdraw{world: world, ground: world, self: self, chest: chest, want: map[string]int{}, log: o.log, groups: o.groups, slots: inventorySlots, anywhere: o.anywhere, wear: o.wear, hurried: o.hurried}
	w.reach.hurried = o.hurried
	w.exit = pitExit{journal: o.scaffold, log: o.log, traps: o.traps}
	if o.hotbar {
		w.slots = hotbarSlots
	}
	for k, v := range want {
		w.want[k] = v
	}
	w.phase = wPhaseState{taken: map[string]int{}, rejected: map[int]bool{}, wearSkip: map[int]bool{}}
	return w
}

func (w *Withdraw) Name() string { return "withdraw_chest" }

func (w *Withdraw) Ready(s belief.Snapshot) error { return overworld(s) }

// Taken is what has left the chest so far, by item.
func (w *Withdraw) Taken() map[string]int {
	out := make(map[string]int, len(w.phase.taken))
	for k, v := range w.phase.taken {
		out[k] = v
	}
	return out
}

// Wears reports whether the visit puts armour on.
func (w *Withdraw) Wears() bool { return w.wear }

// Full reports that the visit ended because wanted items stayed behind with
// nowhere to put them.
func (w *Withdraw) Full() bool { return w.phase.full }

// Resume starts the visit again, keeping what was taken. A request in flight
// is forgotten, so a stack the server moved after the fight began is counted
// short and may be taken once more, up to what the inventory has room for.
func (w *Withdraw) Resume() {
	ph := &w.phase
	w.turn.end(ph.taken)
	w.exit.interrupt()
	ph.p, ph.nav, ph.opened, ph.waited, ph.clicks = wStart, nil, false, 0, 0
	ph.pending, ph.settling, ph.drain = false, false, nil
	ph.screen, ph.wearPending, ph.wearSettle = false, false, false
}

func (w *Withdraw) Step(ctx context.Context, a Actuator) (Status, error) {
	if err := ctx.Err(); err != nil {
		return w.fail(a, err)
	}
	snap := w.self()
	if err := overworld(snap); err != nil {
		return w.fail(a, err)
	}
	for {
		var o outcome
		switch w.phase.p {
		case wStart:
			o = w.start(a)
		case wClimb:
			o = w.climb(a)
		case wWalk:
			o = w.walk(a)
		case wOpen:
			o = w.open(a, snap)
		case wTake:
			o = w.take(a, snap)
		case wWear:
			o = w.wearing(a, snap)
		case wDrain:
			o = w.drain(a)
		}
		if !o.again {
			return o.st, o.err
		}
	}
}

func (w *Withdraw) fail(a Actuator, err error) (Status, error) {
	if open, _, _ := a.Container(); open {
		_ = a.CloseContainer()
	}
	w.turn.end(w.phase.taken)
	return Failed, err
}

// Stop shuts the chest when the skill is abandoned.
func (w *Withdraw) Stop(a Actuator) {
	w.exit.stop(a)
	_, _ = w.fail(a, nil)
}

// Waiting says why a climb out is holding off.
func (w *Withdraw) Waiting() (string, bool) { return w.exit.waiting() }

func (w *Withdraw) failed(a Actuator, err error) outcome {
	st, err := w.fail(a, err)
	return outcome{st: st, err: err}
}

func (w *Withdraw) idle(a Actuator) outcome {
	p := a.Pose()
	if err := a.Tick(act.Input{Yaw: p.Yaw, Pitch: p.Pitch}); err != nil {
		return w.failed(a, err)
	}
	return outcome{st: Running}
}

func (w *Withdraw) start(a Actuator) outcome {
	ph := &w.phase
	name, known := w.world.Block(w.chest)
	if !known {
		// An unknown target is usually a chunk that has not arrived yet, as
		// on a cold join, not a missing chest; it is only given up once the
		// wait says the chunk is not coming.
		limit := chunkWaitTicks
		if w.hurried {
			limit = waitTicks
		}
		if ph.waited++; ph.waited >= limit {
			return w.failed(a, ErrChestChunkNotLoaded)
		}
		return w.idle(a)
	}
	ph.waited = 0
	if name != "chest" && name != "trapped_chest" {
		if g := gateOf(a); g != nil {
			g.Gone(chestAt(w.chest))
		}
		return w.failed(a, errors.New("no chest at the target"))
	}
	p := a.Pose()
	if centre(w.chest).Sub(eyeOf(p.Feet)).Len() <= chestRange {
		w.phase.p = wOpen
		return next
	}
	nav, res := w.reach.pick(w.ground, w.chest, p)
	switch res {
	case approachNone:
		return w.failed(a, errors.New("no standing spot within reach of the chest"))
	case approachGiveUp:
		return w.stuck(a, w.reach.err())
	case approachWait:
		w.reach.pause()
		return w.idle(a)
	}
	w.phase.nav, w.phase.p = nav, wWalk
	return next
}

func (w *Withdraw) walk(a Actuator) outcome {
	st, err := w.phase.nav.step(a)
	switch st {
	case Running:
		return outcome{st: Running}
	case Done:
		w.phase.p = wOpen
		return next
	}
	var te tickError
	if !errors.As(err, &te) && w.reach.walkFailed(err) {
		w.phase.nav, w.phase.p = nil, wStart
		return w.idle(a)
	}
	if errors.As(err, &te) {
		return w.failed(a, fmt.Errorf("getting to the chest: %w", err))
	}
	return w.stuck(a, fmt.Errorf("getting to the chest: %w", err))
}

// stuck is a chest no walk gets to: a unit shut in a pit pillars out and walks
// again, and any other fails with why.
func (w *Withdraw) stuck(a Actuator, reason error) outcome {
	if err := w.exit.outOfPit(w.world, w.self, w.chest, a.Pose(), reason); err != nil {
		return w.failed(a, err)
	}
	w.phase.nav, w.phase.p = nil, wClimb
	return w.idle(a)
}

func (w *Withdraw) climb(a Actuator) outcome {
	done, err := w.exit.step(a)
	switch {
	case err != nil:
		return w.failed(a, err)
	case done:
		w.phase.p, w.reach = wStart, chestApproach{hurried: w.reach.hurried}
		return w.idle(a)
	}
	return outcome{st: Running}
}

func (w *Withdraw) open(a Actuator, snap belief.Snapshot) outcome {
	ph := &w.phase
	if !ph.opened {
		// The turn is had before the chest is opened, so that what is counted
		// in it was counted while no other unit could take from it.
		if g := gateOf(a); g != nil {
			if w.turn.visit == nil {
				w.turn.visit, w.turn.waited = g.Visit(chestAt(w.chest)), 0
				return w.idle(a)
			}
			switch state, _, err := w.turn.visit.Poll(); state {
			case chestgate.Pending:
				if w.turn.waited++; w.hurried && w.turn.waited >= waitTicks {
					return w.failed(a, errNoTurn)
				}
				return w.idle(a)
			case chestgate.Unknown:
				return w.failed(a, err)
			}
		}
		if err := w.clickOn(a, snap); err != nil {
			return w.failed(a, err)
		}
		ph.opened, ph.waited, ph.clicks = true, 0, 1
		return w.idle(a)
	}
	if open, _, pos := a.Container(); open && pos == w.chest && len(a.ContainerContent()) >= chestSlots {
		if ph.clicks > 1 && w.log != nil {
			w.log.Info("chest_open_clicks", map[string]any{"clicks": ph.clicks})
		}
		table := a.ItemTable()
		ph.names = itemNames(table)
		ph.p = wTake
		return next
	}
	if ph.waited++; ph.waited >= answerTicks {
		if w.log != nil {
			// How far the unit stood and what covers the chest, the two
			// things a server that answers no click can still be blamed on.
			above, _ := w.world.Block(protocol.BlockPos{w.chest.X(), w.chest.Y() + 1, w.chest.Z()})
			dist := centre(w.chest).Sub(eyeOf(a.Pose().Feet)).Len()
			w.log.Info("chest_open_clicks", map[string]any{"clicks": ph.clicks, "opened": false, "dist": math.Round(float64(dist)*10) / 10, "above": above})
		}
		ph.drain = ErrChestNotOpened
		ph.p, ph.waited = wDrain, 0
		return next
	}
	// One click can be swallowed, so the same one is sent again while the
	// window stays shut.
	if ph.clicks < openClicks && ph.waited%redoOpenTicks == 0 {
		if err := w.clickOn(a, snap); err != nil {
			return w.failed(a, err)
		}
		ph.clicks++
	}
	return w.idle(a)
}

func (w *Withdraw) clickOn(a Actuator, snap belief.Snapshot) error {
	held := holdable(snap, "")
	hash, known := w.world.BlockHash(w.chest)
	if !known {
		return errors.New("the chest's block is not known")
	}
	p := a.Pose()
	if err := a.SelectHotbar(held.Slot, held); err != nil {
		return err
	}
	return a.OpenChest(w.chest, faceToward(w.chest, eyeOf(p.Feet)), held.Slot, held, hash)
}

// drain waits a few more ticks for a late ContainerOpen so the window is
// closed rather than left open on the server.
func (w *Withdraw) drain(a Actuator) outcome {
	if open, _, _ := a.Container(); open || w.phase.waited >= drainTicks {
		return w.failed(a, w.phase.drain)
	}
	w.phase.waited++
	return w.idle(a)
}

func (w *Withdraw) take(a Actuator, snap belief.Snapshot) outcome {
	ph := &w.phase
	if open, _, pos := a.Container(); !open || pos != w.chest {
		return w.failed(a, errors.New("chest closed before the withdrawal finished"))
	}
	if ph.pending {
		status, answered := a.Response(ph.reqID)
		if !answered {
			if ph.waited++; ph.waited >= answerTicks {
				return w.failed(a, fmt.Errorf("no answer to the withdraw request within %d ticks", answerTicks))
			}
			return w.idle(a)
		}
		ph.pending = false
		switch status {
		case act.StatusOK:
			ph.taken[ph.item] += ph.n
			// The inventory is read from belief, which applies the same
			// response, so wait until it has.
			ph.settling, ph.waited = true, 0
		case act.StatusOccupied:
			ph.rejected[ph.toSlot] = true
		case act.StatusBadSource:
			return w.failed(a, ErrSourceRejected)
		default:
			return w.failed(a, fmt.Errorf("server rejected the withdrawal with status %d", status))
		}
	}
	if ph.settling {
		if count(snap, ph.item) < ph.before+ph.n {
			if ph.waited++; ph.waited >= answerTicks {
				return w.failed(a, fmt.Errorf("inventory did not show the withdrawal within %d ticks", answerTicks))
			}
			return w.idle(a)
		}
		ph.settling = false
	}

	if w.turn.visit != nil && w.turn.visit.Lapsed() {
		return w.failed(a, errLeaseLapsed)
	}
	content := a.ContainerContent()
	ph.full = false
	spare := w.turn.spare(a, ph.names, ph.taken)
	present := w.present(content, spare)
	for i := 0; i < chestSlots && i < len(content); i++ {
		s := content[i].Stack
		if s.Count == 0 || s.NetworkID == 0 {
			continue
		}
		name, known := ph.names[s.NetworkID]
		left := min(w.left(name, present), spare(name))
		if !known || left <= 0 {
			continue
		}
		to, room, ok := w.destination(snap, name, ph.rejected)
		if !ok {
			ph.full = true
			continue
		}
		n := min(left, int(s.Count), room)
		id, err := a.Withdraw(byte(i), n, to, to.Slot)
		if err != nil {
			return w.failed(a, err)
		}
		ph.pending, ph.reqID, ph.item, ph.n, ph.toSlot, ph.before, ph.waited = true, id, name, n, to.Slot, count(snap, name), 0
		return w.idle(a)
	}
	return w.finish(a, snap)
}

// present lists the items the chest holds right now that the unit may take.
func (w *Withdraw) present(content []protocol.ItemInstance, spare func(string) int) map[string]bool {
	out := map[string]bool{}
	for i := 0; i < chestSlots && i < len(content); i++ {
		if s := content[i].Stack; s.Count > 0 && s.NetworkID != 0 && spare(w.phase.names[s.NetworkID]) > 0 {
			out[w.phase.names[s.NetworkID]] = true
		}
	}
	return out
}

// left is how many more of an item the visit may take: its own want, plus its
// group's remaining budget unless a better-ranked item is still in the chest.
func (w *Withdraw) left(name string, present map[string]bool) int {
	left := w.want[name] - w.phase.taken[name]
	for _, g := range w.groups {
		rank := slices.Index(g.names, name)
		if rank < 0 {
			continue
		}
		budget := g.n
		for _, m := range g.names {
			budget -= w.phase.taken[m]
		}
		for _, better := range g.names[:rank] {
			if present[better] {
				budget = 0
			}
		}
		left += max(budget, 0)
	}
	return max(left, 0)
}

// destination finds where a withdrawn item can go: onto a stack of the same
// item that has room, else an empty slot. Slots holding anything else are
// left alone, so a tool is never displaced. The returned Item names the stack
// to merge onto, or only the slot when it is empty.
func (w *Withdraw) destination(s belief.Snapshot, item string, rejected map[int]bool) (to belief.Item, room int, ok bool) {
	limit := w.slots
	if w.anywhere[item] {
		limit = inventorySlots
	}
	used := map[int]bool{}
	for _, it := range s.Inventory {
		used[it.Slot] = true
		if it.Name == item && it.Count < fullStack && it.Slot < limit && !rejected[it.Slot] {
			return it, fullStack - it.Count, true
		}
	}
	// An item that may go anywhere starts past the hotbar, which the items
	// that must be held are waiting for.
	order := make([]int, 0, limit)
	if w.anywhere[item] {
		for slot := hotbarSlots; slot < limit; slot++ {
			order = append(order, slot)
		}
		for slot := 0; slot < hotbarSlots; slot++ {
			order = append(order, slot)
		}
	} else {
		for slot := 0; slot < limit; slot++ {
			order = append(order, slot)
		}
	}
	for _, slot := range order {
		if !used[slot] && !rejected[slot] {
			return belief.Item{Slot: slot}, fullStack, true
		}
	}
	return belief.Item{}, 0, false
}

// Seen is the chest's contents as they stood when the visit finished.
func (w *Withdraw) Seen() (ChestSeen, bool) { return w.seen, w.hasSeen }

// finish records what the chest holds and shuts it, then goes on to wear any
// piece carried for an empty slot.
func (w *Withdraw) finish(a Actuator, snap belief.Snapshot) outcome {
	items := chestItems(a, w.phase.names)
	if w.log != nil {
		w.log.Info("chest_contents", map[string]any{"items": items})
	}
	if err := a.CloseContainer(); err != nil {
		return w.failed(a, err)
	}
	w.turn.end(w.phase.taken)
	w.seen, w.hasSeen = ChestSeen{Chest: w.chest, Items: items, At: time.Now()}, true
	if _, ok := a.(Equipper); w.wear && ok {
		if _, _, found := w.wearable(snap); found {
			w.phase.p, w.phase.screen, w.phase.waited = wWear, false, 0
			return w.idle(a)
		}
	}
	return outcome{st: Done}
}

// armourSlotOf says which worn slot a piece goes on, or -1.
func armourSlotOf(name string) int {
	switch {
	case hasSuffix(name, "helmet"):
		return 0
	case hasSuffix(name, "chestplate"):
		return 1
	case hasSuffix(name, "leggings"):
		return 2
	case hasSuffix(name, "boots"):
		return 3
	}
	return -1
}

var wornNames = [4]string{"helmet", "chest", "legs", "boots"}

func isWorn(s belief.Snapshot, slot int) bool {
	for _, p := range s.Armour {
		if p.Slot == wornNames[slot] {
			return true
		}
	}
	return false
}

// wearable is the next carried piece for a slot with nothing worn on it.
func (w *Withdraw) wearable(snap belief.Snapshot) (it belief.Item, slot int, ok bool) {
	for _, it := range snap.Inventory {
		slot := armourSlotOf(it.Name)
		if slot >= 0 && !isWorn(snap, slot) && !w.phase.wearSkip[slot] {
			return it, slot, true
		}
	}
	return belief.Item{}, 0, false
}

// wearing puts on carried armour wherever nothing is worn, one piece at a time.
// Not only what this visit took: a visit that failed part way leaves its pieces
// carried, and a later one does not take them again.
//
// The chest is already shut: its screen has no armour slots, and the server
// refuses a move onto one unless the inventory screen is shown. A screen that
// will not open or a piece the server will not wear leaves it in the inventory
// and ends the visit normally, since the visit still brought it.
func (w *Withdraw) wearing(a Actuator, snap belief.Snapshot) outcome {
	ph := &w.phase
	eq, ok := a.(Equipper)
	if !ok {
		return w.doneWearing(a)
	}
	if !ph.screen {
		if !eq.OpenInventory() {
			w.wearLog("kit_wear_no_screen", nil)
			return w.doneWearing(a)
		}
		ph.screen = true
		return w.idle(a)
	}
	if open, _, _ := a.Container(); !open {
		w.wearLog("kit_wear_screen_closed", nil)
		return w.doneWearing(a)
	}
	if ph.wearPending {
		status, answered := a.Response(ph.wearReq)
		if !answered {
			if ph.waited++; ph.waited >= answerTicks {
				w.wearLog("kit_wear_no_answer", map[string]any{"item": ph.wearItem})
				return w.doneWearing(a)
			}
			return w.idle(a)
		}
		ph.wearPending, ph.waited = false, 0
		if status == act.StatusOK {
			w.wearLog("kit_wear_accepted", map[string]any{"item": ph.wearItem, "status": status})
			ph.wearSettle = true
		} else {
			w.wearLog("kit_wear_rejected", map[string]any{"item": ph.wearItem, "status": status})
			ph.wearSkip[ph.wearSlot] = true
		}
	}
	if ph.wearSettle {
		// Belief reads the same answer, so wait until it shows the piece.
		if !isWorn(snap, ph.wearSlot) {
			if ph.waited++; ph.waited >= answerTicks {
				return w.doneWearing(a)
			}
			return w.idle(a)
		}
		ph.wearSettle, ph.waited = false, 0
		ph.worn++
	}
	if it, slot, found := w.wearable(snap); found {
		id, err := eq.Equip(it, slot)
		if err != nil {
			w.wearLog("kit_wear_not_sent", map[string]any{"item": it.Name, "error": err.Error()})
			return w.doneWearing(a)
		}
		w.wearLog("kit_wear_sent", map[string]any{"item": it.Name})
		ph.wearPending, ph.wearReq, ph.wearSlot, ph.wearItem, ph.waited = true, id, slot, it.Name, 0
		return w.idle(a)
	}
	return w.doneWearing(a)
}

func (w *Withdraw) wearLog(event string, fields map[string]any) {
	if w.log != nil {
		w.log.Info(event, fields)
	}
}

// doneWearing shuts the inventory screen. Wearing that freed slots the
// withdrawals had skipped for want of room sends the unit back into the chest.
func (w *Withdraw) doneWearing(a Actuator) outcome {
	ph := &w.phase
	if open, _, _ := a.Container(); open {
		if err := a.CloseContainer(); err != nil {
			return w.failed(a, err)
		}
	}
	if ph.full && ph.worn > 0 {
		ph.worn = 0
		ph.p, ph.nav, ph.opened, ph.waited, ph.clicks = wStart, nil, false, 0, 0
		return w.idle(a)
	}
	return outcome{st: Done}
}
