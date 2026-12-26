package skill

import (
	"slices"
	"strings"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

const (
	idIronSword  = 301
	idIronHelmet = 400
	idIronBoots  = 403
)

var secondChest = protocol.BlockPos{8, 1, 8}

func returnRig(t *testing.T) (*rig, simWorld) {
	w := chestWorld()
	w[secondChest] = "chest"
	r := newRig(t, w, feetAt(6, 1, 5))
	r.resends = true
	r.send(&packet.InventoryContent{WindowID: 0, Content: make([]protocol.ItemInstance, 36)})
	return r, w
}

func (r *rig) carried() []string {
	var out []string
	s := r.self()
	for _, it := range s.Inventory {
		out = append(out, it.Name)
	}
	for _, it := range s.Worn {
		out = append(out, "worn "+it.Name)
	}
	if s.Offhand != nil {
		out = append(out, "offhand "+s.Offhand.Name)
	}
	return out
}

func stored(chests ...*[27]slotStack) map[int32]int {
	out := map[int32]int{}
	for _, c := range chests {
		for _, s := range c {
			if s.count > 0 {
				out[s.item] += s.count
			}
		}
	}
	return out
}

func TestReturnPutsEverythingCarriedWornAndHeldIntoTheChest(t *testing.T) {
	r, w := returnRig(t)
	r.give(0, idIronSword, 1)
	r.give(1, idCobblestone, 64)
	r.give(2, idCobblestone, 6)
	r.give(3, idDirt, 3)
	r.wearBody(0, idIronHelmet)
	r.wearBody(3, idIronBoots)
	r.wearBody(4, idDirt)

	s := NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos})
	st, err := r.run(s, 2000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v, still carried %v", st, err, r.carried())
	}
	got := stored(r.chestFor(chestPos))
	for item, n := range map[int32]int{idIronSword: 1, idCobblestone: 70, idDirt: 4, idIronHelmet: 1, idIronBoots: 1} {
		if got[item] != n {
			t.Errorf("chest holds %d of item %d, want %d", got[item], item, n)
		}
	}
	if c := r.carried(); len(c) != 0 {
		t.Errorf("still carried: %v", c)
	}
	if open, _, _ := r.Container(); open {
		t.Error("a window was left open")
	}
	if _, ok := s.(Seer).Seen(); !ok {
		t.Error("the chest's contents were not reported")
	}
}

func TestReturnSpillsIntoTheNextChestOfTheRow(t *testing.T) {
	r, w := returnRig(t)
	first := r.chestFor(chestPos)
	for i := range first[:26] {
		first[i] = slotStack{idGravel, 64, int32(800 + i)}
	}
	r.give(0, idCobblestone, 64)
	r.give(1, idDirt, 64)

	st, err := r.run(NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos, secondChest}), 2000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v, still carried %v", st, err, r.carried())
	}
	if got := stored(first, r.chestFor(secondChest)); got[idCobblestone] != 64 || got[idDirt] != 64 {
		t.Errorf("stored %v", got)
	}
}

func TestReturnKeepsWhatTheChestsWillNotTake(t *testing.T) {
	r, w := returnRig(t)
	full := r.chestFor(chestPos)
	for i := range full {
		full[i] = slotStack{idGravel, 64, int32(800 + i)}
	}
	r.give(0, idIronSword, 1)
	r.give(1, idCobblestone, 64)
	r.wearBody(0, idIronHelmet)

	st, err := r.run(NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), 2000)
	if st != Failed || err == nil || !strings.HasPrefix(err.Error(), "return incomplete: chest is full") {
		t.Fatalf("status %v, err %v", st, err)
	}
	got := r.carried()
	slices.Sort(got)
	// The helmet is off and carried: nothing is dropped to make it go.
	if want := []string{"cobblestone", "iron_helmet", "iron_sword"}; !slices.Equal(got, want) {
		t.Errorf("carried %v, want %v", got, want)
	}
	if len(r.drops) != 0 {
		t.Errorf("something was dropped: %v", r.drops)
	}
}

func TestReturnKeepsItsItemsWhenNoChestCanBeOpened(t *testing.T) {
	r, w := returnRig(t)
	r.ignoreOpen = true
	r.give(0, idCobblestone, 5)
	r.give(1, idDirt, 5)

	st, err := r.run(NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), 3000)
	if st != Failed || err == nil || !strings.HasPrefix(err.Error(), "return incomplete") {
		t.Fatalf("status %v, err %v", st, err)
	}
	if r.have("cobblestone") != 5 || r.have("dirt") != 5 {
		t.Errorf("carried %v", r.carried())
	}
}

func TestReturnKeepsAPieceTheServerWillNotGiveUp(t *testing.T) {
	r, w := returnRig(t)
	r.refuseWear = true
	r.wearBody(1, idIronHelmet)

	st, err := r.run(NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), 2000)
	if st != Failed || err == nil || !strings.Contains(err.Error(), "kept a worn piece on") {
		t.Fatalf("status %v, err %v", st, err)
	}
	if len(r.self().Worn) != 1 {
		t.Errorf("carried %v", r.carried())
	}
}

// A unit that believes it carries nothing is asked again after a look inside a
// chest, which has the server send what it really holds.
func TestReturnIsNotDoneOnBeliefAlone(t *testing.T) {
	r, w := returnRig(t)
	r.nextID++
	r.inv[5] = slotStack{idCobblestone, 9, r.nextID}

	st, err := r.run(NewReturnInventory(w, r.self, []protocol.BlockPos{chestPos}), 2000)
	if st != Done || err != nil {
		t.Fatalf("status %v, err %v", st, err)
	}
	if got := stored(r.chestFor(chestPos)); got[idCobblestone] != 9 {
		t.Errorf("stored %v", got)
	}
}
