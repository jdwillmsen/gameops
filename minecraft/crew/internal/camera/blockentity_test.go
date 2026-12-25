package camera

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/belief"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// trailer is block entities as they follow a sub-chunk's blocks.
func trailer(t *testing.T, entities ...map[string]any) []byte {
	t.Helper()
	var out []byte
	for _, e := range entities {
		b, err := nbt.MarshalEncoding(e, nbt.NetworkLittleEndian)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b...)
	}
	return out
}

func at(x, y, z int32, data map[string]any) map[string]any {
	data["x"], data["y"], data["z"] = x, y, z
	return data
}

func signData(text string) map[string]any {
	return map[string]any{"id": "Sign", "FrontText": map[string]any{"Text": text, "SignTextColor": int32(-16776961), "IgnoreLighting": byte(1)},
		"BackText": map[string]any{"Text": ""}}
}

type signSide struct {
	flags   byte
	r, g, b byte
	text    string
}

func readSides(t *testing.T, e blockEntity) (front, back signSide) {
	t.Helper()
	if e.kind() != beSign {
		t.Fatalf("kind %d, want a sign", e.kind())
	}
	p := []byte(e[1:])
	side := func() signSide {
		n := int(binary.LittleEndian.Uint16(p[4:]))
		s := signSide{p[0], p[1], p[2], p[3], string(p[6 : 6+n])}
		p = p[6+n:]
		return s
	}
	front, back = side(), side()
	if len(p) != 0 {
		t.Fatalf("%d bytes left over", len(p))
	}
	return front, back
}

func TestSignRecord(t *testing.T) {
	e, ok := blockEntityOf(signData("§cred <img src=x>\nsecond\x00\ttab"))
	if !ok {
		t.Fatal("a sign was not read")
	}
	front, back := readSides(t, e)
	want := signSide{signGlowing, 0, 0, 255, "red <img src=x>\nsecondtab"}
	if front != want || back.text != "" || back.flags != 0 {
		t.Errorf("front %+v back %+v", front, back)
	}
	// The layout from before two-sided signs.
	e, _ = blockEntityOf(map[string]any{"id": "Sign", "Text": "old", "SignTextColor": int32(-1)})
	if front, _ = readSides(t, e); front.text != "old" || front.r != 255 {
		t.Errorf("old layout front %+v", front)
	}
}

func TestSignTextIsBounded(t *testing.T) {
	for _, long := range []string{strings.Repeat("a", 20000), strings.Repeat("界", 20000), string([]byte{0xff, 0xfe, 'a'})} {
		got := signText(long)
		if len(got) > maxSignText || !utf8.ValidString(got) {
			t.Errorf("%d bytes, valid %v", len(got), utf8.ValidString(got))
		}
	}
}

func TestBannerAndHeadRecords(t *testing.T) {
	patterns := []any{map[string]any{"Pattern": "cre", "Color": int32(1)}, map[string]any{"Pattern": "far too long a code", "Color": int32(2)}, "junk"}
	for range 40 {
		patterns = append(patterns, map[string]any{"Pattern": "bo", "Color": int32(4)})
	}
	e, ok := blockEntityOf(map[string]any{"id": "Banner", "Base": int32(15), "Type": int32(1), "Patterns": patterns})
	if !ok || !bytes.HasPrefix(e, []byte{beBanner, 15, bannerOminous, maxBannerPatterns, 1, 3, 'c', 'r', 'e', 4, 2, 'b', 'o'}) {
		t.Errorf("banner % x ok %v", e, ok)
	}
	e, ok = blockEntityOf(map[string]any{"id": "Skull", "SkullType": byte(3), "Rotation": float32(90)})
	if !ok || !bytes.Equal(e, []byte{beHead, 3, 64}) {
		t.Errorf("head % x ok %v", e, ok)
	}
	if _, ok := blockEntityOf(map[string]any{"id": "Chest"}); ok {
		t.Error("a chest has nothing to draw")
	}
}

func TestSectionEntities(t *testing.T) {
	key := [3]int32{-1, 4, 0}
	data := trailer(t,
		at(-16, 64, 0, signData("here")),
		at(-1, 79, 15, map[string]any{"id": "Skull", "Rotation": float32(0)}),
		at(0, 64, 0, signData("another sub-chunk")),
		map[string]any{"id": "Sign"},
		at(-2, 64, 0, map[string]any{"id": "Chest", "Items": []any{map[string]any{"Count": byte(1), "Name": "minecraft:stick"}}}),
	)
	got, ok := sectionEntities(key, data)
	if !ok || len(got) != 2 || got[0] == nil || got[0xfff] == nil {
		t.Fatalf("got %d entities, ok %v", len(got), ok)
	}
}

// Whatever follows a bad byte is unreadable, so it is given up, and nothing
// about the data may cost more than its own size.
func TestMalformedBlockEntityData(t *testing.T) {
	key := [3]int32{0, 0, 0}
	good := trailer(t, at(1, 0, 0, signData("kept")))
	huge := []byte{0xfe, 0xff, 0xff, 0xff, 0x0f} // a count of two billion
	bad := map[string][]byte{
		"not a compound":  {0x7f},
		"cut off":         good[:len(good)/2],
		"huge int array":  append([]byte{10, 0, 11, 1, 'a'}, huge...),
		"huge list":       append([]byte{10, 0, 9, 1, 'a', 10}, huge...),
		"huge byte array": append([]byte{10, 0, 7, 1, 'a'}, huge...),
		"huge string":     {10, 0, 8, 1, 'a', 0xff, 0xff, 0xff, 0xff, 0x0f},
		"deep":            append([]byte{10, 0}, bytes.Repeat([]byte{10, 0}, 100000)...),
		"negative list":   {10, 0, 9, 1, 'a', 10, 1},
		"list of nothing": {10, 0, 9, 1, 'a', 0, 4},
	}
	for name, tail := range bad {
		got, ok := sectionEntities(key, append(bytes.Clone(good), tail...))
		if ok || len(got) != 1 {
			t.Errorf("%s: ok %v, %d entities kept", name, ok, len(got))
		}
	}
	if got, ok := sectionEntities(key, make([]byte, maxBlockEntityData+1)); ok || got != nil {
		t.Errorf("oversized data was read")
	}
}

func FuzzSectionEntities(f *testing.F) {
	f.Add([]byte{10, 0, 8, 2, 'i', 'd', 4, 'S', 'i', 'g', 'n', 0})
	f.Add([]byte{10, 0, 9, 1, 'a', 9, 2, 9, 2, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		sectionEntities([3]int32{}, data)
	})
}

// signDecoder reads every sub-chunk as a floor of signs, with the payload as
// its block entity data.
type signDecoder struct{ fakeDecoder }

func (signDecoder) SubChunk(payload []byte) (Section, error) {
	s := Section{Palette: []string{"minecraft:air", "minecraft:standing_sign@0"}, BlockEntities: payload}
	for i := range 256 {
		s.Cells[i] = 1
	}
	return s, nil
}
func (signDecoder) BlockName(id uint32) (string, bool) {
	return map[uint32]string{1: "minecraft:standing_sign@4", 2: "minecraft:air"}[id], true
}

func signHub(t *testing.T) (*Hub, *Viewer) {
	t.Helper()
	h, _ := newLocatedHub(t, 4)
	h.dec = signDecoder{}
	v, err := h.Attach()
	if err != nil {
		t.Fatal(err)
	}
	return h, v
}

// entityCounts is how many block entities each frame of the sub-chunk at
// 0,0,0 carried, in order, with the last frame's bytes.
func entityFrames(t *testing.T, v *Viewer) (counts []int, last []byte) {
	t.Helper()
	ms, err := drain(t, v)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ofType(ms, frameBlockEntities) {
		counts = append(counts, int(binary.LittleEndian.Uint16(m[13:])))
		last = m
	}
	return counts, last
}

func sendSubChunk(h *Hub, payload []byte) {
	pk := subChunkPacket(0, 0, 0)
	pk.SubChunkEntries[0].RawPayload = protocol.Option(payload)
	h.Apply(pk, &sink{})
}

func actorData(h *Hub, x, y, z int32, data map[string]any) {
	h.Apply(&packet.BlockActorData{Position: protocol.BlockPos{x, y, z}, NBTData: data}, &sink{})
}

func update(h *Hub, x, y, z int32, block uint32) {
	h.Apply(&packet.UpdateBlock{Position: protocol.BlockPos{x, y, z}, NewBlockRuntimeID: block}, &sink{})
}

func TestSignsReachViewersAndFollowTheWorld(t *testing.T) {
	h, v := signHub(t)
	sendSubChunk(h, trailer(t, at(3, 0, 0, signData("first"))))
	counts, m := entityFrames(t, v)
	if fmt.Sprint(counts) != "[1]" || !bytes.Contains(m, []byte("first")) {
		t.Fatalf("replay sent %v", counts)
	}

	// A late viewer is sent them with the sub-chunk.
	late, err := h.Attach()
	if err != nil {
		t.Fatal(err)
	}
	if counts, _ := entityFrames(t, late); fmt.Sprint(counts) != "[1]" {
		t.Fatalf("late viewer got %v", counts)
	}
	late.Close()

	actorData(h, 3, 0, 0, signData("edited"))
	if counts, m := entityFrames(t, v); fmt.Sprint(counts) != "[1]" || !bytes.Contains(m, []byte("edited")) {
		t.Fatalf("edit sent %v", counts)
	}
	// The same again is not news.
	actorData(h, 3, 0, 0, signData("edited"))
	if counts, _ := entityFrames(t, v); len(counts) != 0 {
		t.Fatalf("unchanged data sent %v", counts)
	}

	// Turned, it is still a sign.
	update(h, 3, 0, 0, 1)
	if counts, _ := entityFrames(t, v); len(counts) != 0 {
		t.Fatalf("a sign that stayed a sign sent %v", counts)
	}
	update(h, 3, 0, 0, 2)
	if counts, _ := entityFrames(t, v); fmt.Sprint(counts) != "[0]" {
		t.Fatalf("breaking the sign sent %v", counts)
	}
	if h.blockEntityCount != 0 || len(h.blockEntities) != 0 {
		t.Errorf("%d still held", h.blockEntityCount)
	}
}

// A sub-chunk sent again is the whole truth about it, and bad data in it costs
// its block entities, never its blocks.
func TestResentSubChunkReplacesBlockEntities(t *testing.T) {
	h, v := signHub(t)
	sendSubChunk(h, trailer(t, at(3, 0, 0, signData("gone soon"))))
	entityFrames(t, v)
	sendSubChunk(h, []byte{10, 0, 9, 1, 'a', 10, 0xfe, 0xff, 0xff, 0xff, 0x0f})
	if counts, _ := entityFrames(t, v); fmt.Sprint(counts) != "[0]" {
		t.Fatalf("sent %v", counts)
	}
	if s := h.Stats(); s.DecodeFailures != 1 || s.SubChunksHeld != 1 {
		t.Errorf("stats %+v", s)
	}
}

func TestBlockEntitiesAreCapped(t *testing.T) {
	h, _ := signHub(t)
	var many []map[string]any
	for i := range int32(256) {
		many = append(many, at(i&15, 0, i>>4, signData("x")))
	}
	sendSubChunk(h, trailer(t, many...))
	if h.blockEntityCount != maxEntitiesPerSub {
		t.Fatalf("%d held for one sub-chunk", h.blockEntityCount)
	}
	for i := range int32(maxBlockEntities * 2) {
		actorData(h, i*16, 16, 0, signData("x"))
	}
	if h.blockEntityCount != maxBlockEntities {
		t.Errorf("%d held in all", h.blockEntityCount)
	}
	// Sub-chunk 3 is nearer than the last one kept, so it pushes that one out.
	actorData(h, 16, 0, 16, signData("near"))
	if h.blockEntityCount != maxBlockEntities || len(h.blockEntities[[3]int32{1, 0, 1}]) != 1 {
		t.Errorf("%d held, %d near the unit", h.blockEntityCount, len(h.blockEntities[[3]int32{1, 0, 1}]))
	}
	h.Reset()
	if h.blockEntityCount != 0 || len(h.blockEntities) != 0 {
		t.Errorf("%d held after a reset", h.blockEntityCount)
	}
}

// A legacy chunk carries the block entities of its whole column after the
// biomes and the border byte.
func TestLegacyChunkSendsItsBlockEntities(t *testing.T) {
	chunk := terrainChunk(t, 0, 0)
	chunk.RawPayload = append(chunk.RawPayload, trailer(t,
		at(3, 0, 0, signData("low")), at(4, 70, 0, signData("high")), at(40, 0, 0, signData("next door")))...)
	h := New(Options{Decoder: NewNetworkDecoder(nil), Self: belief.New(time.Now), MaxViewers: 1, QueueLimit: 1 << 16, Tick: time.Hour})
	h.Apply(chunk, nil)
	if h.decodeFailures.Load() != 0 {
		t.Fatalf("%d decode failures", h.decodeFailures.Load())
	}
	low, high := h.blockEntities[[3]int32{0, 0, 0}], h.blockEntities[[3]int32{0, 4, 0}]
	if h.blockEntityCount != 2 || len(low) != 1 || len(high) != 1 || !bytes.Contains(high[6<<8|4], []byte("high")) {
		t.Fatalf("held %d: low %d, high %d", h.blockEntityCount, len(low), len(high))
	}

	// Sent again without them, the column holds none.
	h.Apply(terrainChunk(t, 0, 0), nil)
	if h.blockEntityCount != 0 {
		t.Fatalf("%d still held", h.blockEntityCount)
	}
}

func TestBedColourIsEncoded(t *testing.T) {
	e, ok := blockEntityOf(map[string]any{"id": "Bed", "color": uint8(11)})
	if !ok || e.kind() != beBed || len(e) != 2 || e[1] != 11 {
		t.Fatalf("bed: %v %v", e, ok)
	}
	if kindOfBlock("bed@0,1") != beBed {
		t.Fatal("a bed block is not matched to its entity")
	}
}
