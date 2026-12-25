package camera

import (
	"encoding/binary"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

// The block entity frame carries what is drawn on the signs, banners and heads
// of one sub-chunk, and replaces whatever the viewer had for it:
//
//	block entities [24][cx i32][cy i32][cz i32][n u16]{cell u16, kind u8, ...}...
//	  sign   (1)   2 x {flags u8, r g b u8, len u16, text}, front then back; flag bit 0 is glowing
//	  banner (2)   base u8, flags u8, n u8, {colour u8, len u8, pattern code}...; flag bit 0 is an ominous banner
//	  head   (3)   skull type u8, turn u8 in 360/256 degree steps
//
// cell is the block's index in the sub-chunk, (y*16+z)*16+x. Banner colours are
// the game's own numbering, 0 black to 15 white. Sign text is what a player
// typed: it is only ever drawn as text.
const (
	frameBlockEntities byte = 24

	beSign   byte = 1
	beBanner byte = 2
	beHead   byte = 3
	beBed    byte = 4

	signGlowing   byte = 1
	bannerOminous byte = 1
)

const (
	// A sign side holds four short lines in the game; this leaves room for
	// multi-byte text and no room for abuse.
	maxSignText = 384
	// The game stacks six patterns by hand and 16 by command.
	maxBannerPatterns = 16
	// Past these a block entity is left undrawn: per sub-chunk, so one frame
	// stays small, and in all, so a long walk cannot grow without bound.
	maxEntitiesPerSub = 128
	maxBlockEntities  = 4096
	// A sub-chunk of full chests stays well under this.
	maxBlockEntityData = 2 << 20
)

// blockEntity is one encoded record, without its cell.
type blockEntity []byte

func (e blockEntity) kind() byte { return e[0] }

// kindOfBlock is which kind of block entity a material can show, or zero.
func kindOfBlock(name string) byte {
	base, _ := splitVariant(name)
	switch {
	case strings.HasSuffix(base, "_sign"):
		return beSign
	case base == "standing_banner", base == "wall_banner":
		return beBanner
	case base == "skull", strings.HasSuffix(base, "_skull"),
		strings.HasSuffix(base, "_head") && !strings.Contains(base, "piston"):
		return beHead
	case base == "bed":
		return beBed
	}
	return 0
}

// blockEntityOf encodes what the camera draws of one block entity; ok is false
// for every other kind. Fields of the wrong type read as absent.
func blockEntityOf(data map[string]any) (e blockEntity, ok bool) {
	switch id, _ := data["id"].(string); id {
	case "Sign", "HangingSign":
		e = blockEntity{beSign}
		front, isNew := data["FrontText"].(map[string]any)
		if !isNew {
			// The layout from before signs had two sides.
			front = data
		}
		back, _ := data["BackText"].(map[string]any)
		return appendSignSide(appendSignSide(e, front), back), true
	case "Banner":
		var flags byte
		if nbtNumber(data["Type"]) == 1 {
			flags = bannerOminous
		}
		e = blockEntity{beBanner, byte(nbtNumber(data["Base"]) & 15), flags, 0}
		patterns, _ := data["Patterns"].([]any)
		for _, p := range patterns {
			m, _ := p.(map[string]any)
			code, _ := m["Pattern"].(string)
			if code == "" || len(code) > 8 || e[3] >= maxBannerPatterns {
				continue
			}
			e = append(e, byte(nbtNumber(m["Color"])&15), byte(len(code)))
			e = append(e, code...)
			e[3]++
		}
		return e, true
	case "Skull":
		turn, _ := data["Rotation"].(float32)
		if f := float64(turn); math.IsNaN(f) || math.IsInf(f, 0) {
			turn = 0
		}
		return blockEntity{beHead, byte(nbtNumber(data["SkullType"])), angleByte(turn)}, true
	case "Bed":
		return blockEntity{beBed, byte(nbtNumber(data["color"]) & 15)}, true
	}
	return nil, false
}

func appendSignSide(e blockEntity, side map[string]any) blockEntity {
	text, _ := side["Text"].(string)
	argb := uint32(0xff000000)
	if v, ok := side["SignTextColor"].(int32); ok {
		argb = uint32(v)
	}
	var flags byte
	if nbtNumber(side["IgnoreLighting"]) != 0 {
		flags = signGlowing
	}
	text = signText(text)
	e = append(e, flags, byte(argb>>16), byte(argb>>8), byte(argb))
	e = binary.LittleEndian.AppendUint16(e, uint16(len(text)))
	return append(e, text...)
}

// signText is a sign's text as the page gets it: valid UTF-8, without control
// characters or formatting codes, and bounded.
func signText(s string) string {
	var b strings.Builder
	code := false
	for _, r := range s {
		switch {
		case code:
			code = false
		case r == '§':
			code = true
		case r == utf8.RuneError || (r != '\n' && unicode.IsControl(r)):
		case b.Len()+utf8.RuneLen(r) > maxSignText:
			return b.String()
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func nbtNumber(v any) int64 {
	switch n := v.(type) {
	case byte:
		return int64(n)
	case int16:
		return int64(n)
	case int32:
		return int64(n)
	case int64:
		return n
	}
	return 0
}

// cellOf is the sub-chunk and cell a block position falls in.
func cellOf(x, y, z int32) (key [3]int32, cell uint16) {
	return [3]int32{x >> 4, y >> 4, z >> 4}, uint16((y&15<<4|z&15)<<4 | x&15)
}

func positionOf(data map[string]any) (protocol.BlockPos, bool) {
	x, xok := data["x"].(int32)
	y, yok := data["y"].(int32)
	z, zok := data["z"].(int32)
	return protocol.BlockPos{x, y, z}, xok && yok && zok
}

// sectionEntities reads the block entities that follow a sub-chunk's blocks.
func sectionEntities(key [3]int32, data []byte) (map[uint16]blockEntity, bool) {
	found, ok := blockEntitiesIn(data, func(at [3]int32) bool { return at == key })
	return found[key], ok
}

// columnEntities reads the block entities of a whole legacy chunk, by the Y
// index of the sub-chunk each is in.
func columnEntities(cx, cz int32, data []byte) (map[int32]map[uint16]blockEntity, bool) {
	found, ok := blockEntitiesIn(data, func(at [3]int32) bool { return at[0] == cx && at[2] == cz })
	out := make(map[int32]map[uint16]blockEntity, len(found))
	for at, entities := range found {
		out[at[1]] = entities
	}
	return out, ok
}

// blockEntitiesIn reads the block entities in the sub-chunks wanted. Data that
// stops making sense ends the read and keeps what came before; the blocks are
// unaffected. ok is false for that case.
func blockEntitiesIn(data []byte, wanted func([3]int32) bool) (out map[[3]int32]map[uint16]blockEntity, ok bool) {
	if len(data) > maxBlockEntityData {
		return nil, false
	}
	r := &nbtReader{b: data}
	for len(r.b) > 0 {
		m, err := r.compound()
		if err != nil {
			return out, false
		}
		pos, placed := positionOf(m)
		if !placed {
			continue
		}
		at, cell := cellOf(pos.X(), pos.Y(), pos.Z())
		e, drawn := blockEntityOf(m)
		if !wanted(at) || !drawn || len(out[at]) >= maxEntitiesPerSub {
			continue
		}
		if out == nil {
			out = map[[3]int32]map[uint16]blockEntity{}
		}
		if out[at] == nil {
			out[at] = map[uint16]blockEntity{}
		}
		out[at][cell] = e
	}
	return out, true
}

func encodeBlockEntities(key [3]int32, entities map[uint16]blockEntity) []byte {
	f := []byte{frameBlockEntities}
	for _, c := range key {
		f = binary.LittleEndian.AppendUint32(f, uint32(c))
	}
	f = binary.LittleEndian.AppendUint16(f, uint16(len(entities)))
	cells := make([]uint16, 0, len(entities))
	for c := range entities {
		cells = append(cells, c)
	}
	slices.Sort(cells)
	for _, c := range cells {
		f = binary.LittleEndian.AppendUint16(f, c)
		f = append(f, entities[c]...)
	}
	return f
}
