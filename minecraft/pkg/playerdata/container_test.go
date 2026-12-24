package playerdata

import "testing"

func chestEntity(items ...any) c {
	return c{"id": "Chest", "x": int32(1), "y": int32(2), "z": int32(3), "Items": items}
}

func TestDecodeContainerReadsStacksByTheRulesOfAPlayers(t *testing.T) {
	items, err := DecodeContainer(encode(t, chestEntity(
		item("minecraft:iron_pickaxe", 1, 5, c{"Damage": int32(40), "ench": []any{c{"id": int16(15), "lvl": int16(3)}}}),
		box("minecraft:blue_shulker_box", 7, item("minecraft:diamond", 12, 3, nil)),
		item("", 0, 8, nil),
	)))
	if err != nil || len(items) != 2 {
		t.Fatalf("%+v, %v", items, err)
	}
	if pick := items[0]; pick.Slot != 5 || pick.Damage != 40 || pick.MaxDamage == 0 || len(pick.Enchants) != 1 {
		t.Errorf("pickaxe = %+v", pick)
	}
	if in := items[1].Contents; len(in) != 1 || in[0].Name != "diamond" || in[0].Count != 12 || in[0].Slot != 3 {
		t.Errorf("box = %+v", items[1])
	}
}

func TestDecodeContainerBoundsAHandMadeOne(t *testing.T) {
	var many []any
	for i := range 250 {
		many = append(many, item("minecraft:stick", 1, uint8(i), nil))
	}
	many = append([]any{item("minecraft:dirt", 1, 200, nil), item("minecraft:dirt", 1, 0, nil), item("minecraft:sand", 1, 0, nil)}, many...)
	items, err := DecodeContainer(encode(t, chestEntity(many...)))
	if err != nil || len(items) > ContainerSlots {
		t.Fatalf("%d stacks, %v", len(items), err)
	}
	seen := map[int]bool{}
	for _, it := range items {
		if it.Slot < 0 || it.Slot >= ContainerSlots || seen[it.Slot] {
			t.Errorf("slot %d is out of range or repeated", it.Slot)
		}
		seen[it.Slot] = true
	}

	inner := item("minecraft:diamond", 1, 0, nil)
	for range maxNesting + 3 {
		inner = box("minecraft:shulker_box", 0, inner)
	}
	items, err = DecodeContainer(encode(t, chestEntity(inner)))
	if err != nil || len(items) != 1 || depthOf(items[0]) != maxNesting {
		t.Fatalf("%+v, %v", items, err)
	}
}

func TestDecodeContainerRefusesOversizedAndMalformed(t *testing.T) {
	big := chestEntity()
	big["CustomName"] = string(make([]byte, 30_000))
	var filler []any
	for range 80 {
		filler = append(filler, string(make([]byte, 30_000)))
	}
	big["filler"] = filler
	data := encode(t, big)
	if len(data) <= MaxContainerRecord {
		t.Fatalf("fixture is %d bytes, under the limit", len(data))
	}
	whole := encode(t, chestEntity(item("minecraft:stick", 1, 0, nil)))
	lying := []byte{tagCompound, 0, 0, tagList, 5, 0, 'I', 't', 'e', 'm', 's', tagCompound, 0xff, 0xff, 0xff, 0x7f, tagEnd}
	for name, data := range map[string][]byte{
		"oversized": data, "cut short": whole[:len(whole)-4], "garbage": []byte("not nbt"), "empty": nil, "lying list": lying,
	} {
		if items, err := DecodeContainer(data); err == nil {
			t.Errorf("%s: read as a container: %+v", name, items)
		}
	}
}
