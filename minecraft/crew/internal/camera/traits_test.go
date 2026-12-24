package camera

import (
	"bytes"
	"testing"

	"github.com/sandertv/gophertunnel/minecraft/protocol"
)

func TestLookReadsTraits(t *testing.T) {
	m := protocol.NewEntityMetadata()
	m[protocol.EntityDataKeyVariant] = int32(5)
	m[protocol.EntityDataKeyMarkVariant] = int32(3)
	m[protocol.EntityDataKeyTradeTier] = int32(2)
	m.SetFlag(protocol.EntityDataKeyFlags, protocol.EntityDataFlagTamed)
	got := lookOf(m, entityLook{}).Traits
	if want := (entityTraits{Variant: 5, Mark: 3, Tier: 2, Bits: traitTamed}); got != want {
		t.Fatalf("traits = %+v, want %+v", got, want)
	}
	if got := lookOf(protocol.EntityMetadata{protocol.EntityDataKeyVariant: int32(1000)}, entityLook{}).Traits.Variant; got != 0 {
		t.Fatalf("an oversized variant read as %d", got)
	}
}

func TestEntityTraitsFrameLayout(t *testing.T) {
	looks := map[uint64]entityLook{
		300: {Traits: entityTraits{Variant: 14, Mark: 6, Tier: 4, Bits: traitAngry}},
		2:   {Flags: entBaby},
	}
	frames := lookFrames(looks)
	want := []byte{frameEntityTraits, 1, 0xac, 0x02, 14, 6, 4, 2}
	if len(frames) != 2 || !bytes.Equal(frames[1], want) {
		t.Fatalf("frames = % x", frames)
	}
	if got := lookFrames(map[uint64]entityLook{2: {Flags: entBaby}}); len(got) != 1 {
		t.Fatalf("an entity with no traits sent % x", got)
	}
}
