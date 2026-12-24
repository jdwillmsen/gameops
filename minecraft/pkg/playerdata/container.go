package playerdata

import (
	"errors"
	"fmt"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

const (
	// ContainerSlots is what a chest, a barrel and a shulker box each hold.
	ContainerSlots = 27
	// MaxContainerRecord is the largest block entity decoded: ten times the
	// largest chunk's whole list of them in the measured world.
	MaxContainerRecord = 2 << 20
)

var errContainer = errors.New("not a readable container")

// DecodeContainer reads the stacks of one placed container from its block
// entity, a single compound. The stacks are read by the same rules and
// bounds as a player's, and at most one is kept for each slot the block has.
func DecodeContainer(data []byte) ([]Item, error) {
	if len(data) > MaxContainerRecord {
		return nil, errContainer
	}
	if err := guard(data); err != nil {
		return nil, err
	}
	var m compound
	if err := nbt.UnmarshalEncoding(data, &m, nbt.LittleEndian); err != nil {
		return nil, fmt.Errorf("%w: %v", errContainer, err)
	}
	read := &reader{spare: maxContained}
	var filled [ContainerSlots]bool
	out := []Item{}
	for _, item := range read.items(m["Items"], true, true, 0) {
		if item.Slot < 0 || item.Slot >= ContainerSlots || filled[item.Slot] {
			continue
		}
		filled[item.Slot] = true
		out = append(out, item)
	}
	return out, nil
}
