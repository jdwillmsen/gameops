package skill

import (
	"maps"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/act"
)

const creativeWindow byte = 9

// creativeIDs are the creative-inventory IDs of the items the rig's server
// can place; they differ from the item IDs, as on the wire.
var creativeIDs = map[int32]uint32{idDirt: 700, idCobblestone: 701, idOakPlanks: 702, idGlass: 703, idOakLog: 704, idWheatSeeds: 705, idHoe: 706}

// extraBlocks are placeable block items beyond the nine a hotbar holds, for
// a task that needs more block types than slots.
var extraBlocks = map[string]int32{
	"stone": 30, "sand": 31, "brick_block": 32, "white_wool": 33, "gold_block": 34,
	"iron_block": 35, "diamond_block": 36, "emerald_block": 37, "lapis_block": 38, "obsidian": 39,
	"oak_stairs": 140, "purpur_pillar": 141, "piston": 142, "hopper": 143,
	"iron_door": 144, "repeater": 145, "water_bucket": 146,
	"stone_bricks": 200, "spruce_planks": 201, "wooden_door": 202, "ladder": 203,
	"white_concrete": 204, "red_concrete": 205, "sea_lantern": 206,
	"farmland": 208, "carrot": 210,
	"melon_seeds": 211, "pumpkin_seeds": 212, "pumpkin": 213, "melon_block": 214,
	"smooth_stone": 215, "lever": 216, "dispenser": 217, "glass_pane": 218,
}

// sownAs names the block a seed becomes on the server.
var sownAs = map[string]string{
	"wheat_seeds": "wheat", "carrot": "carrots", "melon_seeds": "melon_stem", "pumpkin_seeds": "pumpkin_stem",
}

func init() {
	for name, id := range extraBlocks {
		itemTable = append(itemTable, protocol.ItemEntry{Name: "minecraft:" + name, RuntimeID: int16(id)})
		creativeIDs[id] = uint32(800 + id)
	}
}

// goCreative puts the unit in creative mode on a server that opens the
// inventory screen and answers creative takes. The answers come from a
// goroutine because the actuator waits for them with its lock released.
func (r *rig) goCreative() {
	r.t.Helper()
	const unitID = 5
	r.tracker.SetUniqueID(unitID)
	r.tracker.Apply(&packet.UpdatePlayerGameType{GameType: 1, PlayerUniqueID: unitID})
	r.Actuator.SetCreative(r.tracker.Creative)
	var items []protocol.CreativeItem
	ids := maps.Clone(creativeIDs)
	maps.Copy(ids, r.moreCreative)
	for item, cid := range ids {
		items = append(items, protocol.CreativeItem{CreativeItemNetworkID: cid, Item: protocol.ItemStack{ItemType: protocol.ItemType{NetworkID: item}, Count: 1}})
	}
	r.Actuator.Apply(&packet.CreativeContent{Items: items})

	in := make(chan packet.Packet, 8)
	done := make(chan struct{})
	r.onWrite = func(pk packet.Packet) bool {
		switch p := pk.(type) {
		case *packet.Interact:
			in <- p
			return true
		case *packet.ItemStackRequest:
			switch p.Requests[0].Actions[0].(type) {
			case *protocol.CraftCreativeStackRequestAction, *protocol.DestroyStackRequestAction:
				in <- p
				return true
			}
		}
		return false
	}
	go func() {
		defer close(done)
		stackID := int32(900)
		for pk := range in {
			switch p := pk.(type) {
			case *packet.Interact:
				r.Actuator.Apply(&packet.ContainerOpen{WindowID: creativeWindow, ContainerType: 0xff, ContainerEntityUniqueID: -1})
			case *packet.ItemStackRequest:
				req := p.Requests[0]
				actions := req.Actions
				var destroy *protocol.DestroyStackRequestAction
				if d, ok := actions[0].(*protocol.DestroyStackRequestAction); ok {
					destroy, actions = d, actions[1:]
				}
				craft := actions[0].(*protocol.CraftCreativeStackRequestAction)
				take := actions[1].(*protocol.TakeStackRequestAction)
				refuse := func(status uint8) {
					r.Actuator.Apply(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{RequestID: req.RequestID, Status: status}}})
				}
				// As on the lab: a take onto an occupied slot is only accepted
				// in the request that destroys exactly the stack there, and a
				// refused request changes nothing.
				held := r.inv[take.Destination.Slot]
				if destroy != nil {
					if destroy.Source.Slot != take.Destination.Slot || held.count == 0 ||
						destroy.Source.StackNetworkID != held.id || int(destroy.Count) != held.count {
						refuse(act.StatusBadSource)
						continue
					}
					held = slotStack{}
				}
				if held.count > 0 {
					refuse(act.StatusOccupied)
					continue
				}
				r.inv[take.Destination.Slot] = slotStack{}
				for item, cid := range ids {
					if cid == craft.CreativeItemNetworkID {
						stackID++
						r.inv[take.Destination.Slot] = slotStack{item, int(take.Count), stackID}
					}
				}
				r.Actuator.Apply(&packet.ItemStackResponse{Responses: []protocol.ItemStackResponse{{
					RequestID: req.RequestID,
					ContainerInfo: []protocol.StackResponseContainerInfo{{
						Container: protocol.FullContainerName{ContainerID: protocol.ContainerCombinedHotBarAndInventory},
						SlotInfo:  []protocol.StackResponseSlotInfo{{Slot: take.Destination.Slot, HotbarSlot: take.Destination.Slot, Count: take.Count, StackNetworkID: stackID}},
					}},
				}}})
			}
		}
	}()
	r.t.Cleanup(func() {
		close(in)
		<-done
	})
}

// stateWorld gives the rig's block map the states a unit's store has, none.
type stateWorld struct{ simWorld }

func (w stateWorld) State(p protocol.BlockPos) (string, map[string]any, bool) {
	n, ok := w.simWorld[p]
	return n, nil, ok
}
