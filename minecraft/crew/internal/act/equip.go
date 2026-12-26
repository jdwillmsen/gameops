package act

import (
	"fmt"
	"time"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
)

// armourSlots are the worn slots a stack request names, in the order the
// server lists them: helmet, chest, legs, boots.
const armourSlots = 4

// OpenInventory shows the unit's own inventory screen, closing any other
// window first, and reports whether it is up. CloseContainer shuts it.
func (a *Actuator) OpenInventory() bool {
	a.openInventory(time.Now().Add(inventoryOpenIn))
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cont.open && a.cont.kind == inventoryWindow
}

// Equip moves one inventory stack onto an empty armour slot, returning the
// request ID to poll with Response. A stack request is the only way a client
// moves a worn piece: the server answers it and sends no slot update, which
// is why belief reads the answer. The server refuses it unless the inventory
// screen is open.
func (a *Actuator) Equip(from belief.Item, armourSlot int) (requestID int32, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if armourSlot < 0 || armourSlot >= armourSlots {
		return 0, fmt.Errorf("slot %d is not an armour slot", armourSlot)
	}
	if from.Slot < 0 || from.Slot >= inventorySlots || from.Count < 1 {
		return 0, fmt.Errorf("slot %d holds no piece to wear", from.Slot)
	}

	place := &protocol.PlaceStackRequestAction{}
	place.Count = 1
	place.Source = protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
		Slot:           byte(from.Slot),
		StackNetworkID: from.StackNetworkID,
	}
	place.Destination = protocol.StackRequestSlotInfo{
		Container: protocol.FullContainerName{ContainerID: protocol.ContainerArmor},
		Slot:      byte(armourSlot),
	}
	id := a.nextRequest
	err = a.w.WritePacket(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{{
		RequestID: id,
		Actions:   []protocol.StackRequestAction{place},
	}}})
	if err != nil {
		return 0, err
	}
	a.nextRequest -= 2
	if item, ok := a.itemIDs[from.Name]; ok {
		a.reqItem[id] = item
	}
	return id, nil
}

// OffhandSlot names the offhand to Unequip, beside the armour slots 0 to 3.
const OffhandSlot = armourSlots

// offhandRequestSlot is how a stack request names the offhand's only slot.
const offhandRequestSlot = 1

// Unequip moves a worn piece, or what the offhand holds, into an empty
// inventory slot, returning the request ID to poll with Response. Like Equip
// it needs the inventory screen open.
func (a *Actuator) Unequip(from belief.Item, bodySlot, toSlot int) (requestID int32, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if bodySlot < 0 || bodySlot > OffhandSlot {
		return 0, fmt.Errorf("slot %d is not worn or held", bodySlot)
	}
	if toSlot < 0 || toSlot >= inventorySlots || from.Count < 1 || from.Count > 255 {
		return 0, fmt.Errorf("cannot take %d into slot %d", from.Count, toSlot)
	}
	source := protocol.StackRequestSlotInfo{
		Container:      protocol.FullContainerName{ContainerID: protocol.ContainerArmor},
		Slot:           byte(bodySlot),
		StackNetworkID: from.StackNetworkID,
	}
	if bodySlot == OffhandSlot {
		source.Container.ContainerID, source.Slot = protocol.ContainerOffhand, offhandRequestSlot
	}
	take := &protocol.PlaceStackRequestAction{}
	take.Count = byte(from.Count)
	take.Source = source
	take.Destination = protocol.StackRequestSlotInfo{
		Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
		Slot:      byte(toSlot),
	}
	id := a.nextRequest
	err = a.w.WritePacket(&packet.ItemStackRequest{Requests: []protocol.ItemStackRequest{{
		RequestID: id,
		Actions:   []protocol.StackRequestAction{take},
	}}})
	if err != nil {
		return 0, err
	}
	a.nextRequest -= 2
	if item, ok := a.itemIDs[from.Name]; ok {
		a.reqItem[id] = item
	}
	return id, nil
}
