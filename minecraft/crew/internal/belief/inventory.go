package belief

import (
	"fmt"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// inventorySize is the main inventory with the hotbar: window 0, slots 0-35.
// Armor, the offhand and containers arrive in other windows and are not kept.
const inventorySize = 36

// The armour window holds the four worn pieces in this order; the chest is
// the one elytra can stand in for.
const (
	armourSlots     = 4
	armourChestSlot = 1
)

// armourNames name the armour window's slots as the status API reports them.
var armourNames = [armourSlots]string{"helmet", "chest", "legs", "boots"}

// hotbarSlots are the first slots of that inventory.
const hotbarSlots = 9

const (
	// offhandWindowSlot is the only slot of the offhand window.
	offhandWindowSlot = 0
	// offhandIndex is the offhand's place among the body slots.
	offhandIndex = armourSlots
)

func (t *Tracker) setBodyLocked(i int, s stackRef) {
	if i == offhandIndex {
		t.offhand = s
	} else {
		t.armour[i] = s
	}
	if !s.empty() {
		t.lastWorn[i] = s
	}
}

// Item is one non-empty inventory stack.
type Item struct {
	Slot int    `json:"slot"`
	Name string `json:"name"` // no minecraft: prefix
	// Count is a belief like the rest: a pickup the server never announced
	// leaves it low.
	Count int `json:"count"`
	// StackNetworkID is what a later item request must quote for the stack.
	StackNetworkID int32 `json:"stack_network_id"`
	// DurabilityPct is how much of the item's wear is left, 0 to 100; nil
	// for an item that cannot wear out and for a stack whose damage cannot
	// be read, so unknown is never shown as full or as broken.
	DurabilityPct *int `json:"durability_pct,omitempty"`
	// Wire is the stack exactly as the server last sent it, nil when only
	// its ID and count are known. A held stack quoted without its data (a
	// name, enchantments, damage) does not match the server's, which then
	// hits with a bare fist.
	Wire *protocol.ItemStack `json:"-"`
}

type stackRef struct {
	itemID  int32
	count   int
	stackID int32
	wire    *protocol.ItemStack
}

func (s stackRef) empty() bool { return s.itemID == 0 || s.count == 0 }

func refOf(it protocol.ItemInstance) stackRef {
	wire := it.Stack
	return stackRef{itemID: it.Stack.NetworkID, count: int(it.Stack.Count), stackID: it.StackNetworkID, wire: &wire}
}

// ItemNames gives the tracker the server's item table, once per session. Item
// packets carry only runtime IDs, so without it stacks are named by ID.
func (t *Tracker) ItemNames(entries []protocol.ItemEntry) {
	names := make(map[int32]string, len(entries))
	for _, e := range entries {
		names[int32(e.RuntimeID)] = strings.TrimPrefix(e.Name, "minecraft:")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.itemNames = names
}

// applyInventoryLocked reports whether the packet was one the inventory reads.
func (t *Tracker) applyInventoryLocked(pk packet.Packet) bool {
	switch p := pk.(type) {
	case *packet.ContainerOpen:
		t.window, t.opened = uint32(p.WindowID), map[int32]protocol.ItemStack{}
	case *packet.InventoryContent:
		if p.WindowID == protocol.WindowIDArmour {
			t.s.ContentsSent[1]++
			t.armour = [armourSlots]stackRef{}
			for i := 0; i < len(p.Content) && i < armourSlots; i++ {
				t.setBodyLocked(i, refOf(p.Content[i]))
			}
			return true
		}
		if p.WindowID == protocol.WindowIDOffHand {
			t.s.ContentsSent[2]++
			t.offhand = stackRef{}
			if len(p.Content) > offhandWindowSlot {
				t.setBodyLocked(offhandIndex, refOf(p.Content[offhandWindowSlot]))
			}
			return true
		}
		if p.WindowID != 0 {
			if t.opened != nil && p.WindowID == t.window {
				for _, it := range p.Content {
					t.noteOpened(it)
				}
			}
			return true
		}
		t.s.InventoryPending = false
		t.s.ContentsSent[0]++
		t.inv = [inventorySize]stackRef{}
		for i := 0; i < len(p.Content) && i < inventorySize; i++ {
			t.inv[i] = refOf(p.Content[i])
		}
	case *packet.InventorySlot:
		if p.WindowID == protocol.WindowIDArmour {
			if p.Slot < armourSlots {
				t.setBodyLocked(int(p.Slot), refOf(p.NewItem))
			}
			return true
		}
		if p.WindowID == protocol.WindowIDOffHand {
			t.setBodyLocked(offhandIndex, refOf(p.NewItem))
			return true
		}
		if p.WindowID == 0 && p.Slot < inventorySize {
			t.inv[p.Slot] = refOf(p.NewItem)
		} else if t.opened != nil && p.WindowID != 0 && p.WindowID == t.window {
			t.noteOpened(p.NewItem)
		}
	case *packet.InventoryTransaction:
		// Pickups arrive as a server transaction, not as slot updates. Its
		// world-sourced actions describe the item entity and are skipped.
		if _, normal := p.TransactionData.(*protocol.NormalTransactionData); !normal && p.TransactionData != nil {
			return true
		}
		for _, a := range p.Actions {
			if w, ok := a.WindowID.Value(); a.SourceType == protocol.InventoryActionSourceContainer && ok && w == 0 && a.InventorySlot < inventorySize {
				t.inv[a.InventorySlot] = refOf(a.NewItem)
			}
		}
	case *packet.ItemStackResponse:
		// A deposit changes the unit's own stack only here; no slot packet
		// follows it.
		for _, r := range p.Responses {
			if r.Status != 0 {
				continue
			}
			leftBehind := t.leftInContainer(r)
			// Taken before the slots change: a move may name its destination
			// after it has named the source it emptied.
			before := t.inv
			offBody := t.takenOffLocked(r)
			t.wearLocked(r)
			for _, c := range r.ContainerInfo {
				if c.Container.ContainerID != protocol.ContainerCombinedHotBarAndInventory {
					continue
				}
				for _, s := range c.SlotInfo {
					if int(s.Slot) >= inventorySize {
						continue
					}
					cur := &t.inv[s.Slot]
					switch {
					case s.Count == 0:
						*cur = stackRef{}
					case !cur.empty():
						if other, swapped := swappedFrom(before, c.SlotInfo, s); swapped {
							other.count, other.stackID = int(s.Count), s.StackNetworkID
							*cur = other
							continue
						}
						// The response does not name the item, so a slot
						// belief has lost cannot be rebuilt from it.
						cur.count, cur.stackID = int(s.Count), s.StackNetworkID
					default:
						// A withdraw or a move into an empty slot: the response
						// gives only a stack ID, which a whole stack keeps and a
						// split or renamed one does not.
						var from protocol.ItemStack
						chest, ok := t.opened[s.StackNetworkID]
						if piece, taken := offBody(s.StackNetworkID); taken {
							piece.count, piece.stackID = int(s.Count), s.StackNetworkID
							*cur = piece
							continue
						} else if ok {
							from = chest
						} else if moved, found := movedFrom(before, r, s.StackNetworkID); found {
							moved.count, moved.stackID = int(s.Count), s.StackNetworkID
							*cur = moved
							continue
						} else {
							from, ok = leftBehind()
						}
						if ok {
							wire := from
							*cur = stackRef{itemID: from.NetworkID, count: int(s.Count), stackID: s.StackNetworkID, wire: &wire}
						}
					}
				}
			}
		}
	default:
		return false
	}
	return true
}

// takenOffLocked finds what a response takes off the body or out of the
// offhand, and clears the offhand slot it empties. The response's inventory
// slot gives only a stack ID, which the piece keeps or, on some servers, does
// not; then the one piece the same response emptied is it.
func (t *Tracker) takenOffLocked(r protocol.ItemStackResponse) func(id int32) (stackRef, bool) {
	var emptied []stackRef
	for _, c := range r.ContainerInfo {
		for _, s := range c.SlotInfo {
			if s.Count != 0 {
				continue
			}
			switch c.Container.ContainerID {
			case protocol.ContainerArmor:
				if int(s.Slot) < armourSlots {
					emptied = append(emptied, t.lastWorn[s.Slot])
				}
			case protocol.ContainerOffhand:
				emptied = append(emptied, t.lastWorn[offhandIndex])
				t.offhand = stackRef{}
			}
		}
	}
	return func(id int32) (stackRef, bool) {
		if len(emptied) == 0 {
			return stackRef{}, false
		}
		for _, from := range t.lastWorn {
			if !from.empty() && from.stackID == id {
				return from, true
			}
		}
		if from := emptied[0]; len(emptied) == 1 && !from.empty() {
			return from, true
		}
		return stackRef{}, false
	}
}

func (t *Tracker) itemLocked(slot int, s stackRef) Item {
	name := t.nameOfLocked(s)
	return Item{Slot: slot, Name: name, Count: s.count, StackNetworkID: s.stackID, Wire: s.wire, DurabilityPct: durabilityPct(name, s.wire)}
}

func (t *Tracker) offhandLocked() *Item {
	if t.offhand.empty() {
		return nil
	}
	it := t.itemLocked(offhandWindowSlot, t.offhand)
	return &it
}

func (t *Tracker) wornLocked() []Item {
	var out []Item
	for i, s := range t.armour {
		if !s.empty() {
			out = append(out, t.itemLocked(i, s))
		}
	}
	return out
}

// wearLocked folds a piece moved onto the armour slots into belief. The
// response names the stack by ID alone, and the stack is still in the
// inventory slot it left until that slot's own info is applied, so the item is
// read from there; it must run before the inventory slots are.
func (t *Tracker) wearLocked(r protocol.ItemStackResponse) {
	for _, c := range r.ContainerInfo {
		if c.Container.ContainerID != protocol.ContainerArmor {
			continue
		}
		for _, s := range c.SlotInfo {
			if int(s.Slot) >= armourSlots {
				continue
			}
			if s.Count == 0 {
				t.armour[s.Slot] = stackRef{}
				continue
			}
			if from, ok := t.wornFrom(r, s.StackNetworkID); ok {
				from.count, from.stackID = int(s.Count), s.StackNetworkID
				t.setBodyLocked(int(s.Slot), from)
			}
		}
	}
}

// wornFrom finds the inventory stack a response moved onto the armour.
func (t *Tracker) wornFrom(r protocol.ItemStackResponse, id int32) (stackRef, bool) {
	return movedFrom(t.inv, r, id)
}

// movedFrom finds the stack of the unit's own inventory that a response moved
// elsewhere: the one that kept the stack ID, else the one the same response
// emptied, because a server may issue the moved stack a new ID.
func movedFrom(inv [inventorySize]stackRef, r protocol.ItemStackResponse, id int32) (stackRef, bool) {
	for _, from := range inv {
		if !from.empty() && from.stackID == id {
			return from, true
		}
	}
	for _, c := range r.ContainerInfo {
		if c.Container.ContainerID != protocol.ContainerCombinedHotBarAndInventory {
			continue
		}
		for _, s := range c.SlotInfo {
			if s.Count == 0 && int(s.Slot) < inventorySize && !inv[s.Slot].empty() {
				return inv[s.Slot], true
			}
		}
	}
	return stackRef{}, false
}

// swappedFrom finds the stack that changed places into a slot: it keeps its ID,
// and the answer lists the slot it left as well.
func swappedFrom(inv [inventorySize]stackRef, slots []protocol.StackResponseSlotInfo, s protocol.StackResponseSlotInfo) (stackRef, bool) {
	for _, o := range slots {
		if o.Slot == s.Slot || int(o.Slot) >= inventorySize || s.StackNetworkID == 0 {
			continue
		}
		if from := inv[o.Slot]; !from.empty() && from.stackID == s.StackNetworkID {
			return from, true
		}
	}
	return stackRef{}, false
}

// noteOpened remembers which item a stack in the open container is, because
// a withdraw's response names the stack by ID alone.
func (t *Tracker) noteOpened(it protocol.ItemInstance) {
	if it.StackNetworkID != 0 && it.Stack.NetworkID != 0 {
		t.opened[it.StackNetworkID] = it.Stack
	}
}

// leftInContainer finds the item of a stack that stayed in the container
// after a partial withdraw: it shares the item with the part that left.
func (t *Tracker) leftInContainer(r protocol.ItemStackResponse) func() (protocol.ItemStack, bool) {
	return func() (protocol.ItemStack, bool) {
		for _, c := range r.ContainerInfo {
			if c.Container.ContainerID != protocol.ContainerLevelEntity {
				continue
			}
			for _, s := range c.SlotInfo {
				if from, ok := t.opened[s.StackNetworkID]; ok && s.Count > 0 {
					return from, true
				}
			}
		}
		return protocol.ItemStack{}, false
	}
}

func (t *Tracker) inventoryLocked() []Item {
	out := make([]Item, 0, inventorySize)
	for slot, s := range t.inv {
		if s.empty() {
			continue
		}
		name, ok := t.itemNames[s.itemID]
		if !ok {
			name = fmt.Sprintf("item#%d", s.itemID)
		}
		out = append(out, Item{Slot: slot, Name: name, Count: s.count, StackNetworkID: s.stackID, Wire: s.wire, DurabilityPct: durabilityPct(name, s.wire)})
	}
	return out
}

func (t *Tracker) nameOfLocked(s stackRef) string {
	if name, ok := t.itemNames[s.itemID]; ok {
		return name
	}
	return fmt.Sprintf("item#%d", s.itemID)
}

func (t *Tracker) chestLocked() string {
	if c := t.armour[armourChestSlot]; !c.empty() {
		return t.nameOfLocked(c)
	}
	return ""
}

func (t *Tracker) armourLocked() []ArmourPiece {
	var out []ArmourPiece
	for i, s := range t.armour {
		if s.empty() {
			continue
		}
		name := t.nameOfLocked(s)
		out = append(out, ArmourPiece{Slot: armourNames[i], Name: name, DurabilityPct: durabilityPct(name, s.wire)})
	}
	return out
}

// Placed records a stack the unit put in an inventory slot itself, as a craft
// does. The server's answer names no item, so a slot that was empty would
// otherwise stay empty in belief.
func (t *Tracker) Placed(slot int, itemID int32, count int, stackID int32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if slot < 0 || slot >= inventorySize {
		return
	}
	// A new stack carries no data; one added to keeps what it had.
	wire := &protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: itemID}, Count: uint16(count)}
	if old := t.inv[slot]; old.itemID == itemID && old.wire != nil {
		w := *old.wire
		w.Count = uint16(count)
		wire = &w
	}
	t.inv[slot] = stackRef{itemID: itemID, count: count, stackID: stackID, wire: wire}
}
