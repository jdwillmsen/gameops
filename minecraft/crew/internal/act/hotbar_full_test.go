package act

import (
	"errors"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const axeID = cobblestone + 40

func axe(stackID, damage int32) protocol.ItemInstance {
	s := protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: axeID}, Count: 1}
	if damage > 0 {
		s.NBTData = map[string]any{"Damage": damage}
	}
	return protocol.ItemInstance{StackNetworkID: stackID, Stack: s}
}

// wornAxeBar is a hotbar of nine worn axes, the most worn in slot 4.
func wornAxeBar() (*Actuator, *sink) {
	target := protocol.BlockPos{1, 1, 2}
	a, s := newPlacer(stoneBelow(target), mgl32.Vec3{1.5, 1, 2.5}, 20, axe(9, 0))
	a.itemIDs["stone_axe"] = axeID
	for slot := 0; slot < hotbarSlots; slot++ {
		damage := int32(120)
		if slot == 4 {
			damage = 128
		}
		put(a, slot, axe(int32(100+slot), damage))
	}
	return a, s
}

func put(a *Actuator, slot int, it protocol.ItemInstance) {
	a.Apply(&packet.InventorySlot{WindowID: 0, Slot: uint32(slot), NewItem: it})
}

func swapAnswer(a *Actuator, req protocol.ItemStackRequest, from, to byte, atFrom, atTo int32) {
	a.Apply(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
		RequestID: req.RequestID,
		ContainerInfo: []protocol.StackResponseContainerInfo{{
			Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
			SlotInfo: []protocol.StackResponseSlotInfo{
				{Slot: from, Count: 1, StackNetworkID: atFrom},
				{Slot: to, Count: 1, StackNetworkID: atTo},
			},
		}},
	}}})
}

func lastSwap(t *testing.T, s *sink) (protocol.ItemStackRequest, *protocol.SwapStackRequestAction) {
	t.Helper()
	moves := stackRequests(s)
	if len(moves) != 1 {
		t.Fatalf("sent %d requests, want 1", len(moves))
	}
	swap, ok := moves[0].Requests[0].Actions[0].(*protocol.SwapStackRequestAction)
	if !ok {
		t.Fatalf("action = %T, want a swap", moves[0].Requests[0].Actions[0])
	}
	return moves[0].Requests[0], swap
}

// A hotbar holding nothing but worn copies of a tool takes a new one at once.
func TestHoldSwapsANewToolForTheMostWornOnAFullHotbar(t *testing.T) {
	a, s := wornAxeBar()
	if err := a.Hold("stone_axe", 10); !errors.Is(err, ErrItemMoving) {
		t.Fatalf("err = %v, want ErrItemMoving", err)
	}
	req, swap := lastSwap(t, s)
	if swap.Source.Slot != 20 || swap.Source.StackNetworkID != 9 || swap.Destination.Slot != 4 || swap.Destination.StackNetworkID != 104 {
		t.Fatalf("swap = %+v", swap)
	}
	swapAnswer(a, req, 20, 4, 104, 9)
	if got := a.inv[4]; got.StackNetworkID != 9 || a.damageLocked(4) != 0 {
		t.Errorf("slot 4 = %+v", got)
	}
	if got := a.inv[20]; got.StackNetworkID != 104 || a.damageLocked(20) != 128 {
		t.Errorf("slot 20 = %+v", got)
	}
}

// The stored copy brought up is the least damaged, not the first: a worn one
// traded onto the hotbar would only be traded back.
func TestHoldBringsUpTheLeastDamagedStoredTool(t *testing.T) {
	a, s := wornAxeBar()
	put(a, 12, axe(50, 125))
	if err := a.Hold("stone_axe", 10); !errors.Is(err, ErrItemMoving) {
		t.Fatalf("err = %v", err)
	}
	if _, swap := lastSwap(t, s); swap.Source.Slot != 20 {
		t.Errorf("source = %d, want the new axe in 20", swap.Source.Slot)
	}
}

func TestHoldSwapsNothingWhenNoCopyWouldGain(t *testing.T) {
	a, s := wornAxeBar()
	put(a, 20, axe(9, 128))
	if err := a.Hold("stone_axe", 10); err == nil || errors.Is(err, ErrItemMoving) {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if n := len(stackRequests(s)); n != 0 {
		t.Errorf("sent %d requests", n)
	}
}

// With every slot taken another stack cannot be put away, so it changes places
// with the one wanted.
func TestHoldSwapsWithAnotherStackInAFullInventory(t *testing.T) {
	a, s := wornAxeBar()
	stone := func(id int32) protocol.ItemInstance { return cobbleInstance(5, id) }
	for slot := 1; slot < inventorySlots; slot++ {
		if slot != 20 {
			put(a, slot, stone(int32(200+slot)))
		}
	}
	put(a, 0, stone(200))
	if err := a.Hold("stone_axe", 1); !errors.Is(err, ErrItemMoving) {
		t.Fatalf("err = %v", err)
	}
	req, swap := lastSwap(t, s)
	if swap.Source.Slot != 20 || swap.Destination.Slot != 8 || swap.Destination.StackNetworkID != 208 {
		t.Fatalf("swap = %+v", swap)
	}
	swapAnswer(a, req, 20, 8, 208, 9)
	if a.inv[8].Stack.NetworkID != axeID || a.inv[20].Stack.NetworkID != cobblestone {
		t.Errorf("slot 8 = %+v, slot 20 = %+v", a.inv[8], a.inv[20])
	}
}

// A full inventory has to give a hotbar slot away: not the weapon's, the food's
// or another tool's while something else is there.
func TestHoldSparesWeaponAndFoodInAFullInventory(t *testing.T) {
	a, s := wornAxeBar()
	const sword, bread, pick = axeID + 1, axeID + 2, axeID + 3
	a.itemIDs["iron_sword"], a.itemIDs["bread"], a.itemIDs["stone_pickaxe"] = sword, bread, pick
	one := func(id, stackID int32, n uint16) protocol.ItemInstance {
		return protocol.ItemInstance{StackNetworkID: stackID, Stack: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: id}, Count: n}}
	}
	for slot := 0; slot < inventorySlots; slot++ {
		if slot != 20 {
			put(a, slot, cobbleInstance(5, int32(200+slot)))
		}
	}
	put(a, 3, cobbleInstance(1, 203))
	for slot := 0; slot < hotbarSlots; slot++ {
		if slot != 3 {
			put(a, slot, one(pick, int32(300+slot), 1))
		}
	}
	put(a, 7, one(bread, 307, 16))
	put(a, 8, one(sword, 308, 1))
	if err := a.Hold("stone_axe", 1); !errors.Is(err, ErrItemMoving) {
		t.Fatalf("err = %v", err)
	}
	if _, swap := lastSwap(t, s); swap.Destination.Slot != 3 {
		t.Errorf("gave up slot %d, want 3", swap.Destination.Slot)
	}
}

// Of stored copies the plain one comes up, though a named one is newer.
func TestHoldBringsUpAPlainToolBeforeANamedOne(t *testing.T) {
	a, s := wornAxeBar()
	named := axe(9, 0)
	named.Stack.NBTData = map[string]any{"display": map[string]any{"Name": "Keeper"}}
	put(a, 20, named)
	put(a, 22, axe(60, 50))
	if err := a.Hold("stone_axe", 10); !errors.Is(err, ErrItemMoving) {
		t.Fatalf("err = %v", err)
	}
	if _, swap := lastSwap(t, s); swap.Source.Slot != 22 {
		t.Errorf("source = %d, want the plain axe in 22", swap.Source.Slot)
	}
}
