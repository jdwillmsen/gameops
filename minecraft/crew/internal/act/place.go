package act

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/inventory"
	"github.com/jdwillmsen/gameops/minecraft/crew/internal/world/shape"
)

// topFace is the face index of a block's upper side.
const (
	bottomFace = 0
	topFace    = 1
)

// placeReach is how far the target's centre may lie from the eye, matching
// the server's placement reach.
const placeReach = 4.5

// stackLimit is what a merged stack is assumed to hold; the server answers
// StatusOccupied past it, which the caller reads as a refusal.
const stackLimit = 64

// moveWaitTicks is how many ticks a move to the hotbar may wait for its
// answer before the actuator gives it up and lets a later attempt move the
// stack again. It is as long as the wait a placing skill allows the server
// to answer a move, so the actuator gives a move up no earlier than the
// placement that asked for it stops waiting.
const moveWaitTicks = 300

var errNoBlockWorld = errors.New("the solid names no blocks")

var (
	// ErrOccupied says the target is not air or a block a placement may
	// overwrite. An unknown target counts: the unit never places into what
	// it has not been told about.
	ErrOccupied = errors.New("the target is not air or replaceable")
	// ErrOutOfReach says the target's centre is more than placeReach from
	// the eye.
	ErrOutOfReach = errors.New("the target is out of reach")
	// ErrNoSupport says no known solid block adjoins the target to click.
	ErrNoSupport = errors.New("no solid neighbour to place against")
	// ErrNoItem says the item is neither on the hotbar nor anywhere else in
	// the inventory.
	ErrNoItem = errors.New("no such item in the inventory")
	// ErrItemMoving says a stack is on its way from the inventory to the
	// hotbar; the caller simply tries again until it lands.
	ErrItemMoving = errors.New("the item is moving to the hotbar")
)

// BlockWorld is what a Solid offers when it also knows block names and the
// network hash of each: a placement must click a known neighbour and quote
// the hash the server has for the block it clicked.
type BlockWorld interface {
	Block(protocol.BlockPos) (name string, known bool)
	BlockHash(protocol.BlockPos) (hash uint32, known bool)
}

// sideFaces lists the side neighbours of a target with the face of each the
// target sits against and the hit point on that face, in the order ties
// break. The face indices are the protocol's: 2 north (-Z), 3 south (+Z),
// 4 west (-X), 5 east (+X).
var sideFaces = [...]struct {
	off  [3]int32
	face int32
	hit  mgl32.Vec3
}{
	{[3]int32{0, 0, -1}, 3, mgl32.Vec3{0.5, 0.5, 1}},
	{[3]int32{0, 0, 1}, 2, mgl32.Vec3{0.5, 0.5, 0}},
	{[3]int32{-1, 0, 0}, 5, mgl32.Vec3{1, 0.5, 0.5}},
	{[3]int32{1, 0, 0}, 4, mgl32.Vec3{0, 0.5, 0.5}},
}

// PlaceOnTop places the held block on the upper face of the block at against,
// which is how a unit pillars up under its own feet. hash is the clicked
// block's network hash from its UpdateBlock.
func (a *Actuator) PlaceOnTop(against protocol.BlockPos, hotbar int, held belief.Item, hash uint32) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	inst, err := a.instance(held)
	if err != nil {
		return err
	}
	return a.useOnBlock(against, topFace, mgl32.Vec3{0.5, 1, 0.5}, hotbar, inst, hash)
}

// PlaceBlock places one of item into the target cell, clicking the block
// below it on its top face or, when that is not a known solid, the side face
// nearest the eye, or the underside of the block above when nothing else holds. It selects a hotbar slot holding the item, first moving a
// stack there from the main inventory; while that request travels it reports
// ErrItemMoving and the caller tries again. A creative unit holding none of
// the item takes it from the creative inventory first.
func (a *Actuator) PlaceBlock(target protocol.BlockPos, item string) error {
	if err := a.stockCreative(item); err != nil {
		return err
	}
	// Checked before the screen is opened, so an attempt that cannot place
	// opens nothing, and again after: the world moves while it opens.
	a.mu.Lock()
	_, _, _, _, err := a.placementLocked(target)
	a.mu.Unlock()
	if err != nil {
		return err
	}
	defer a.screenForMove(item, 1)()
	a.mu.Lock()
	defer a.mu.Unlock()
	against, face, hit, hash, err := a.placementLocked(target)
	if err != nil {
		return err
	}
	slot, held, err := a.holdItem(item)
	if err != nil {
		return err
	}
	// The transaction carries no rotation of its own; the look rides the
	// next input the caller sends, so the pose is aimed here.
	a.pose.Yaw, a.pose.Pitch = lookAt(a.pose.Feet.Add(mgl32.Vec3{0, eyeHeight, 0}), origin(against).Add(hit))
	if err := a.w.WritePacket(&packet.MobEquipment{
		EntityRuntimeID: a.runtimeID,
		NewItem:         held,
		InventorySlot:   byte(slot),
		HotBarSlot:      byte(slot),
	}); err != nil {
		return err
	}
	return a.useOnBlock(against, face, hit, slot, held, hash)
}

// placementLocked finds the block a placement into target would click, or why
// there can be none.
func (a *Actuator) placementLocked(target protocol.BlockPos) (against protocol.BlockPos, face int32, hit mgl32.Vec3, hash uint32, err error) {
	w, ok := a.solid.(BlockWorld)
	if !ok {
		return against, 0, hit, 0, errNoBlockWorld
	}
	if name, known := w.Block(target); !known || !replaceable(name) {
		return against, 0, hit, 0, ErrOccupied
	}
	eye := a.pose.Feet.Add(mgl32.Vec3{0, eyeHeight, 0})
	if centre(target).Sub(eye).Len() > placeReach {
		return against, 0, hit, 0, ErrOutOfReach
	}
	against, face, hit, hash, ok = a.support(target, eye, w)
	if !ok {
		return against, 0, hit, 0, ErrNoSupport
	}
	return against, face, hit, hash, nil
}

// stockCreative takes the item first when a creative unit holds none of it on
// the hotbar. A stack in the backpack does not count: moving it up needs a
// free slot, which a hotbar of taken stacks lacks, and a take makes room.
func (a *Actuator) stockCreative(item string) error {
	a.mu.Lock()
	if !a.creativeLocked() {
		a.mu.Unlock()
		return nil
	}
	id, known := a.itemIDs[item]
	if !known {
		a.mu.Unlock()
		return nil
	}
	for _, s := range a.inv[:hotbarSlots] {
		if s.Stack.NetworkID == id && s.Stack.Count > 0 {
			a.mu.Unlock()
			return nil
		}
	}
	a.mu.Unlock()
	return a.TakeCreative(item)
}

// Hold brings a stack of the item to the hotbar without placing it, so that a
// caller can do so while standing still. ErrItemMoving means ask again.
func (a *Actuator) Hold(item string, n int) error {
	defer a.screenForMove(item, n)()
	a.mu.Lock()
	defer a.mu.Unlock()
	// A move still on its way is waited for: holding the item already would
	// otherwise drop it unanswered.
	if a.move != 0 {
		status, done := a.responses[a.move]
		switch {
		case done:
			delete(a.responses, a.move)
			a.move = 0
			if status != StatusOK {
				return a.refusedLocked(status)
			}
			a.moveRefused = false
		case a.tick-a.moveTick >= moveWaitTicks:
			a.abandonMove()
		default:
			return ErrItemMoving
		}
	}
	if _, _, err := a.holdItem(item); err != nil {
		return err
	}
	if from, short := a.shortOnHotbar(a.itemIDs[item], n); short {
		return a.moveToHotbar(from, a.inv[from])
	}
	return nil
}

// shortOnHotbar says the hotbar has fewer than n of the item while the main
// inventory has more, and in which slot.
func (a *Actuator) shortOnHotbar(id int32, n int) (from int, short bool) {
	have := 0
	for _, s := range a.inv[:hotbarSlots] {
		if s.Stack.NetworkID == id {
			have += int(s.Stack.Count)
		}
	}
	if have >= n {
		return 0, false
	}
	for from := hotbarSlots; from < inventorySlots; from++ {
		if s := a.inv[from]; s.Stack.NetworkID == id && s.Stack.Count > 0 {
			return from, true
		}
	}
	return 0, false
}

// screenForMove opens the inventory screen when holding item means moving a
// stack up from the main inventory: the server refuses any stack request on
// the unit's own slots while that screen is shut. The returned func closes
// what was opened and is for the caller to run once the move has been sent.
func (a *Actuator) screenForMove(item string, n int) func() {
	a.mu.Lock()
	needed := a.moveNeededLocked(item, n)
	a.mu.Unlock()
	if !needed || !a.openInventory(time.Now().Add(inventoryOpenIn)) {
		return func() {}
	}
	return func() { _ = a.CloseContainer() }
}

// moveNeededLocked says whether holdItem is about to send a move for item.
func (a *Actuator) moveNeededLocked(item string, n int) bool {
	id, ok := a.itemIDs[item]
	if !ok {
		return false
	}
	if _, _, held := a.hotbarHolding(id); held {
		if _, short := a.shortOnHotbar(id, n); !short {
			return false
		}
	}
	if a.move != 0 {
		// An answered move may have only stowed a stack, leaving the item still
		// to be brought up; a refused one is reported without another.
		status, done := a.responses[a.move]
		if done && status != StatusOK || !done && a.tick-a.moveTick < moveWaitTicks {
			return false
		}
	}
	for _, s := range a.inv[hotbarSlots:inventorySlots] {
		if s.Stack.NetworkID == id && s.Stack.Count > 0 {
			if _, _, room := a.hotbarDest(id, int(s.Stack.Count)); room {
				return true
			}
			_, _, room := a.stowDest(id)
			return room
		}
	}
	return false
}

// useOnBlock sends the click on a block face that places the held stack.
// Both placers share it so their packets stay identical.
func (a *Actuator) useOnBlock(against protocol.BlockPos, face int32, hit mgl32.Vec3, hotbar int, held protocol.ItemInstance, hash uint32) error {
	return a.w.WritePacket(&packet.InventoryTransaction{TransactionData: &protocol.UseItemTransactionData{
		ActionType:       protocol.UseItemActionClickBlock,
		TriggerType:      protocol.TriggerTypePlayerInput,
		BlockPosition:    against,
		BlockFace:        face,
		HotBarSlot:       int32(hotbar),
		Hand:             protocol.HandSlotMainHand,
		HeldItem:         held,
		Position:         a.pose.Feet.Add(mgl32.Vec3{0, eyeHeight, 0}),
		ClickedPosition:  hit,
		BlockRuntimeID:   hash,
		ClientPrediction: protocol.ClientPredictionSuccess,
	}})
}

// support finds the block the placement clicks: the one below the target on
// its top face, else the side neighbour whose face the eye is nearest. An
// interactive block is never clicked, because the server would open it
// instead of placing.
func (a *Actuator) support(target protocol.BlockPos, eye mgl32.Vec3, w BlockWorld) (against protocol.BlockPos, face int32, hit mgl32.Vec3, hash uint32, ok bool) {
	below := protocol.BlockPos{target.X(), target.Y() - 1, target.Z()}
	if h, clickable := a.clickable(below, w); clickable {
		return below, topFace, mgl32.Vec3{0.5, 1, 0.5}, h, true
	}
	best := float32(math.MaxFloat32)
	for _, s := range sideFaces {
		n := protocol.BlockPos{target.X() + s.off[0], target.Y() + s.off[1], target.Z() + s.off[2]}
		h, clickable := a.clickable(n, w)
		if !clickable {
			continue
		}
		if d := origin(n).Add(s.hit).Sub(eye).Len(); d < best {
			against, face, hit, hash, ok, best = n, s.face, s.hit, h, true, d
		}
	}
	if !ok {
		// Last, because it is the only face a unit above cannot see: hanging a
		// block under one is how a floor gets started out over open air.
		above := protocol.BlockPos{target.X(), target.Y() + 1, target.Z()}
		if h, clickable := a.clickable(above, w); clickable {
			return above, bottomFace, mgl32.Vec3{0.5, 0, 0.5}, h, true
		}
	}
	return against, face, hit, hash, ok
}

// clickable says the block is known, solid and safe to click, and quotes the
// hash the server must be given for it. An interactive block is not
// clickable: clicking it opens its interface instead of placing.
func (a *Actuator) clickable(p protocol.BlockPos, w BlockWorld) (uint32, bool) {
	name, known := w.Block(p)
	if !known || Interactive(name) || !a.solid.Solid(p) {
		return 0, false
	}
	return w.BlockHash(p)
}

// Interactive names the blocks the server answers a click on by opening a
// container or interface instead of placing: chests, the furnace family,
// doors and gates, buttons and levers, shulker boxes and the craft and
// storage blocks that take a use before a build does. Beds and anvils come
// in named variants ("teal_bed", "chipped_anvil"), so the families match by
// suffix; a plain substring would also take "bedrock".
func Interactive(name string) bool {
	for _, part := range []string{"chest", "door", "gate", "button", "shulker", "furnace", "smoker"} {
		if strings.Contains(name, part) {
			return true
		}
	}
	// A click on any of these changes its setting.
	if strings.HasSuffix(name, "_repeater") || strings.HasSuffix(name, "_comparator") || strings.HasPrefix(name, "daylight_detector") {
		return true
	}
	if strings.HasSuffix(name, "_bed") || strings.HasSuffix(name, "_anvil") {
		return true
	}
	return name == "crafting_table" || name == "barrel" || name == "smoker" ||
		name == "lever" || name == "bed" || name == "anvil" ||
		name == "enchanting_table" || name == "hopper" || name == "dropper" ||
		name == "dispenser" || name == "noteblock" || name == "loom" ||
		name == "grindstone" || name == "stonecutter_block" || name == "cartography_table" ||
		name == "smithing_table" || name == "brewing_stand" || name == "beacon" ||
		name == "lectern" || name == "crafter"
}

// replaceable names the blocks a placement may overwrite; everything else,
// known or not, is treated as occupied.
func replaceable(name string) bool {
	return shape.Empty(name) || name == "water" || name == "flowing_water"
}

// holdItem resolves the hotbar slot holding item. A stack found only in the
// main inventory is moved onto the hotbar first, and the move's answer is
// awaited across calls.
func (a *Actuator) holdItem(item string) (slot int, held protocol.ItemInstance, err error) {
	id, ok := a.itemIDs[item]
	if !ok {
		return 0, held, ErrNoItem
	}
	if slot, held, ok := a.hotbarHolding(id); ok {
		a.touchSlot(slot)
		// A move still pending once the item is already held, as when a late
		// answer to an abandoned move landed the stack, has nothing left to
		// do: its refusal must not be read when the hotbar next runs out.
		if a.move != 0 {
			if _, done := a.responses[a.move]; done {
				delete(a.responses, a.move)
				a.move = 0
			} else {
				a.abandonMove()
			}
		}
		return slot, held, nil
	}
	if a.move != 0 {
		status, done := a.responses[a.move]
		switch {
		case done:
			delete(a.responses, a.move)
			a.move = 0
			if status != StatusOK {
				return 0, held, a.refusedLocked(status)
			}
			a.moveRefused = false
			if slot, held, ok := a.hotbarHolding(id); ok {
				return slot, held, nil
			}
		case a.tick-a.moveTick >= moveWaitTicks:
			// The server never answered the move. Give it up, or no stack
			// could be pulled from the main inventory for the rest of the
			// session.
			a.abandonMove()
		default:
			return 0, held, ErrItemMoving
		}
	}
	for from := hotbarSlots; from < inventorySlots; from++ {
		if s := a.inv[from]; s.Stack.NetworkID == id && s.Stack.Count > 0 {
			return 0, held, a.moveToHotbar(from, s)
		}
	}
	return 0, held, ErrNoItem
}

// refusedLocked answers a refused move. The first is asked again on a later
// call, which opens the screen afresh: an answer can arrive between the look
// that left it shut and the move that followed.
func (a *Actuator) refusedLocked(status uint8) error {
	if !a.moveRefused {
		a.moveRefused = true
		return ErrItemMoving
	}
	a.moveRefused = false
	return fmt.Errorf("server refused the move to the hotbar with status %d", status)
}

// abandonMove gives up on a move the server never answered. A late answer to
// it is never read as the answer to the move that replaces it, though its
// item stays noted so a late success still lands in the inventory.
func (a *Actuator) abandonMove() {
	a.abandoned[a.move] = true
	a.move = 0
}

// hotbarHolding finds the slot whose stack is the item.
func (a *Actuator) hotbarHolding(id int32) (slot int, held protocol.ItemInstance, ok bool) {
	for slot := 0; slot < hotbarSlots; slot++ {
		if s := a.inv[slot]; s.Stack.NetworkID == id && s.Stack.Count > 0 {
			return slot, s, true
		}
	}
	return 0, protocol.ItemInstance{}, false
}

// moveToHotbar asks the server to move a whole stack into a hotbar slot so a
// later attempt can hold it, and reports ErrItemMoving for this one.
func (a *Actuator) moveToHotbar(from int, s protocol.ItemInstance) error {
	to, dst, ok := a.hotbarDest(s.Stack.NetworkID, int(s.Stack.Count))
	if !ok {
		// A full hotbar is emptied by one stack first; the next attempt then
		// finds the slot free.
		victim, empty, room := a.stowDest(s.Stack.NetworkID)
		if !room {
			return errors.New("no hotbar slot free for the item")
		}
		from, s, to, dst = victim, a.inv[victim], empty, 0
	}
	move := &protocol.PlaceStackRequestAction{}
	move.Count = byte(s.Stack.Count)
	move.Source = protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
		Slot:           byte(from),
		StackNetworkID: s.StackNetworkID,
	}
	move.Destination = protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
		Slot:           byte(to),
		StackNetworkID: dst,
	}
	req := a.nextRequest
	if err := a.w.WritePacket(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{{
		RequestID: req,
		Actions:   []protocol.StackRequestAction{move},
	}}}); err != nil {
		return err
	}
	if a.correctionLogger != nil {
		// Slots only: enough to tell a stow from a stack brought up.
		a.correctionLogger.Info("hotbar_move", map[string]any{"from": from, "to": to})
	}
	// The server accepts the negative odd IDs a client counts down through.
	a.nextRequest -= 2
	a.reqItem[req] = s.Stack.NetworkID
	a.move = req
	a.moveTick = a.tick
	return ErrItemMoving
}

// stowDest picks the hotbar stack to put away and the empty slot behind the
// hotbar it goes to. A single item is likely a tool in use, so a stack of
// several is preferred.
func (a *Actuator) stowDest(keep int32) (victim, empty int, ok bool) {
	// Stowing a stack of the item being brought up would undo the move.
	victim = -1
	for s := hotbarSlots - 1; s >= 0; s-- {
		if a.inv[s].Stack.NetworkID == keep {
			continue
		}
		if victim < 0 {
			victim = s
		}
		if a.inv[s].Stack.Count > 1 {
			victim = s
			break
		}
	}
	if victim < 0 {
		return 0, 0, false
	}
	for s := hotbarSlots; s < inventorySlots; s++ {
		if a.inv[s].Stack.Count == 0 {
			return victim, s, true
		}
	}
	return 0, 0, false
}

// toolLocked says the item is a tool, which is a stack of one and never takes
// another on top.
func (a *Actuator) toolLocked(id int32) bool {
	for name, nid := range a.itemIDs {
		if nid == id {
			return inventory.ToolKind(name) != ""
		}
	}
	return false
}

// hotbarDest is where a stack of n of the item lands: the first empty hotbar
// slot, else a partial stack of the same item with room.
func (a *Actuator) hotbarDest(id int32, n int) (slot int, dst int32, ok bool) {
	for s := 0; s < hotbarSlots; s++ {
		if a.inv[s].Stack.Count == 0 {
			return s, 0, true
		}
	}
	if a.toolLocked(id) {
		return 0, 0, false
	}
	for s := 0; s < hotbarSlots; s++ {
		if t := a.inv[s]; t.Stack.NetworkID == id && int(t.Stack.Count)+n <= stackLimit {
			return s, t.StackNetworkID, true
		}
	}
	return 0, 0, false
}

// applyWindow0Locked folds an accepted answer's own-inventory slot changes
// into a.inv. The answer names counts and stack IDs but never items, so a
// slot that held a stack keeps its item, an emptied one is cleared, and one
// a take filled gets the item the request carried.
func (a *Actuator) applyWindow0Locked(r protocol.ItemStackResponse, takenIn int32) {
	for _, c := range r.ContainerInfo {
		if c.Container.ContainerID != protocol.ContainerCombinedHotBarAndInventory {
			continue
		}
		for _, s := range c.SlotInfo {
			if int(s.Slot) >= inventorySlots {
				continue
			}
			cur := a.inv[s.Slot]
			switch {
			case s.Count == 0:
				a.inv[s.Slot] = protocol.ItemInstance{}
			case cur.Stack.NetworkID != 0 && cur.Stack.Count > 0:
				a.inv[s.Slot] = protocol.ItemInstance{
					StackNetworkID: s.StackNetworkID,
					Stack:          protocol.ItemStack{ItemType: cur.Stack.ItemType, Count: uint16(s.Count)},
				}
			case takenIn != 0:
				a.inv[s.Slot] = protocol.ItemInstance{
					StackNetworkID: s.StackNetworkID,
					Stack:          protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: takenIn}, Count: uint16(s.Count)},
				}
			}
		}
	}
}

func origin(b protocol.BlockPos) mgl32.Vec3 {
	return mgl32.Vec3{float32(b.X()), float32(b.Y()), float32(b.Z())}
}

func centre(b protocol.BlockPos) mgl32.Vec3 {
	return origin(b).Add(mgl32.Vec3{0.5, 0.5, 0.5})
}

// lookAt gives the yaw and pitch, in degrees, that face a point from the eye.
func lookAt(eye, to mgl32.Vec3) (yaw, pitch float32) {
	d := to.Sub(eye)
	yaw = float32(math.Atan2(float64(-d.X()), float64(d.Z())) * 180 / math.Pi)
	pitch = float32(math.Atan2(float64(-d.Y()), math.Hypot(float64(d.X()), float64(d.Z()))) * 180 / math.Pi)
	return yaw, pitch
}
