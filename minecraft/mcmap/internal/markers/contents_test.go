package markers

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/chunks"
	"github.com/jdwillmsen/gameops/minecraft/pkg/playerdata"
)

func contentsReader(t testing.TB, entries ...entry) *Reader {
	t.Helper()
	r := &Reader{WorkDir: t.TempDir()}
	t.Cleanup(r.Close)
	if err := r.Refresh(world(t, entries...), time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	return r
}

func holding(items ...map[string]any) []any {
	out := []any{}
	for _, it := range items {
		out = append(out, it)
	}
	return out
}

func stackIn(name string, slot uint8) map[string]any {
	return map[string]any{"Name": "minecraft:" + name, "Count": uint8(1), "Slot": slot}
}

func TestOpenReadsOneContainerAndOnlyThatOne(t *testing.T) {
	r := contentsReader(t, blockEntities(t, 1, 0, 0,
		chestAt(3, 60, 4, map[string]any{"Items": holding(stackIn("apple", 2)), "CustomName": "§6Larder"}),
		chestAt(3, 61, 4, map[string]any{"Items": holding(stackIn("bone", 0))}),
		map[string]any{"id": "ShulkerBox", "x": int32(5), "y": int32(60), "z": int32(4), "Items": holding()},
		map[string]any{"id": "Barrel", "x": int32(6), "y": int32(60), "z": int32(4), "LootTable": "loot_tables/x"},
		map[string]any{"id": "Furnace", "x": int32(7), "y": int32(60), "z": int32(4), "Items": holding(stackIn("coal", 0))},
	))
	got, err := r.Open(context.Background(), chunks.Nether, 3, 60, 4)
	if err != nil || got.Kind != "chest" || got.Name != "Larder" || got.Slots != playerdata.ContainerSlots || got.At == nil ||
		len(got.Items) != 1 || got.Items[0].Name != "apple" || got.Items[0].Slot != 2 {
		t.Fatalf("%+v, %v", got, err)
	}
	if got, err := r.Open(context.Background(), chunks.Nether, 5, 60, 4); err != nil || got.Kind != "shulker" || len(got.Items) != 0 || got.Unopened != nil {
		t.Errorf("an empty box = %+v, %v", got, err)
	}
	if got, err := r.Open(context.Background(), chunks.Nether, 6, 60, 4); err != nil || !slices.Equal(got.Unopened, []int{0}) || len(got.Items) != 0 {
		t.Errorf("an unopened barrel = %+v, %v", got, err)
	}
	for name, at := range map[string][3]int32{"nothing": {9, 60, 9}, "a furnace": {7, 60, 4}, "another chunk": {99, 60, 99}} {
		if _, err := r.Open(context.Background(), chunks.Nether, at[0], at[1], at[2]); !errors.Is(err, ErrNoContainer) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if _, err := r.Open(context.Background(), chunks.Overworld, 3, 60, 4); !errors.Is(err, ErrNoContainer) {
		t.Errorf("another dimension = %v", err)
	}
}

// The halves are in two chunks, and either may be the one asked about.
func TestOpenReadsBothHalvesOfALargeChest(t *testing.T) {
	r := contentsReader(t,
		blockEntities(t, 0, 0, 0, chestAt(15, 64, 2, map[string]any{"pairx": int32(16), "pairz": int32(2), "Items": holding(stackIn("apple", 0))})),
		blockEntities(t, 0, 1, 0, chestAt(16, 64, 2, map[string]any{"pairx": int32(15), "pairz": int32(2), "Items": holding(stackIn("bone", 26))})),
	)
	for _, x := range []int32{15, 16} {
		got, err := r.Open(context.Background(), chunks.Overworld, x, 64, 2)
		if err != nil || got.Slots != 54 || len(got.Items) != 2 ||
			got.Items[0].Name != "apple" || got.Items[0].Slot != 0 || got.Items[1].Name != "bone" || got.Items[1].Slot != 53 {
			t.Errorf("asked at %d: %+v, %v", x, got, err)
		}
	}
}

// The game numbers a large chest's slots from the half it calls the lead,
// wherever that half stands.
func TestOpenPutsTheLeadHalfFirst(t *testing.T) {
	for name, lead := range map[string]int32{"the half nearer the origin": 2, "the farther half": 3} {
		half := func(x, other int32, item string) map[string]any {
			m := chestAt(x, 64, 2, map[string]any{"pairx": other, "pairz": int32(2), "Items": holding(stackIn(item, 0)), "pairlead": uint8(0)})
			if x == lead {
				m["pairlead"] = uint8(1)
			}
			return m
		}
		r := contentsReader(t, blockEntities(t, 0, 0, 0, half(2, 3, "apple"), half(3, 2, "bone")))
		want := map[int32]string{2: "apple", 3: "bone"}[lead]
		for _, x := range []int32{2, 3} {
			got, err := r.Open(context.Background(), chunks.Overworld, x, 64, 2)
			if err != nil || len(got.Items) != 2 || got.Items[0].Name != want || got.Items[0].Slot != 0 || got.Items[1].Slot != 27 {
				t.Errorf("%s leads, asked at %d: %+v, %v", name, x, got, err)
			}
		}
	}
}

// A half nobody has opened is named, so that it is not taken for an empty one.
func TestOpenSaysWhichHalfOfALargeChestIsUnopened(t *testing.T) {
	for name, tc := range map[string]struct {
		leadUnopened, otherUnopened bool
		want                        []int
	}{
		"the lead half": {true, false, []int{0}},
		"the other":     {false, true, []int{27}},
		"both":          {true, true, []int{0, 27}},
		"neither":       {false, false, nil},
	} {
		half := func(x, other int32, lead uint8, unopened bool) map[string]any {
			m := chestAt(x, 64, 2, map[string]any{"pairx": other, "pairz": int32(2), "pairlead": lead, "Items": holding()})
			if unopened {
				m["LootTable"] = "loot_tables/x"
			}
			return m
		}
		r := contentsReader(t, blockEntities(t, 0, 0, 0, half(2, 3, 1, tc.leadUnopened), half(3, 2, 0, tc.otherUnopened)))
		got, err := r.Open(context.Background(), chunks.Overworld, 3, 64, 2)
		if err != nil || got.Slots != 54 || len(got.Items) != 0 || !slices.Equal(got.Unopened, tc.want) {
			t.Errorf("%s unopened: %+v, %v", name, got, err)
		}
	}
}

// A chest that names a partner which does not name it back, or one that is
// not beside it, is read alone.
func TestOpenTakesNoStrangerForTheOtherHalf(t *testing.T) {
	r := contentsReader(t, blockEntities(t, 0, 0, 0,
		chestAt(1, 64, 1, map[string]any{"pairx": int32(2), "pairz": int32(1)}),
		chestAt(2, 64, 1, nil),
		chestAt(5, 64, 5, map[string]any{"pairx": int32(9), "pairz": int32(9)}),
		chestAt(9, 64, 9, map[string]any{"pairx": int32(5), "pairz": int32(5)}),
	))
	for _, at := range [][3]int32{{1, 64, 1}, {5, 64, 5}} {
		if got, err := r.Open(context.Background(), chunks.Overworld, at[0], at[1], at[2]); err != nil || got.Slots != 27 || len(got.Items) != 1 {
			t.Errorf("at %v: %+v, %v", at, got, err)
		}
	}
}

func TestOpenRefusesOversizedAndMalformedRecords(t *testing.T) {
	whole := blockEntities(t, 0, 0, 0, chestAt(1, 64, 1, nil))
	huge := blockEntities(t, 0, 1, 0, chestAt(17, 64, 1, nil))
	huge.v = append(huge.v, make([]byte, maxRecord)...)
	cut := blockEntities(t, 0, 2, 0, chestAt(33, 64, 1, nil))
	cut.v = cut.v[:len(cut.v)-3]
	filler := []any{}
	for range 80 {
		filler = append(filler, string(make([]byte, 30_000)))
	}
	heavy := blockEntities(t, 0, 3, 0, chestAt(49, 64, 1, map[string]any{"filler": filler}))
	r := contentsReader(t, whole, huge, cut, heavy)
	for name, x := range map[string]int32{"a record past the size read": 17, "a record cut short": 33, "a chest past the size decoded": 49} {
		if got, err := r.Open(context.Background(), chunks.Overworld, x, 64, 1); !errors.Is(err, ErrUnreadable) {
			t.Errorf("%s = %+v, %v", name, got, err)
		}
	}
}

func TestOpenStopsWhenItsTimeIsUp(t *testing.T) {
	r := contentsReader(t, blockEntities(t, 0, 0, 0, chestAt(1, 64, 1, nil)))
	ctx, cancel := context.WithDeadline(context.Background(), time.Now())
	defer cancel()
	if _, err := r.Open(ctx, chunks.Overworld, 1, 64, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("out of time = %v", err)
	}
	// And while every turn is taken, a request waits no longer than that.
	for range maxContentReads {
		r.queue() <- struct{}{}
	}
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := r.Open(ctx, chunks.Overworld, 1, 64, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting for a turn = %v", err)
	}
}

func TestOpenFollowsEachSnapshot(t *testing.T) {
	r := &Reader{WorkDir: t.TempDir()}
	t.Cleanup(r.Close)
	if _, err := r.Open(context.Background(), chunks.Overworld, 1, 64, 1); !errors.Is(err, ErrNoWorld) {
		t.Errorf("before any snapshot = %v", err)
	}
	for _, name := range []string{"apple", "bone", "coal"} {
		entries := blockEntities(t, 0, 0, 0, chestAt(1, 64, 1, map[string]any{"Items": holding(stackIn(name, 0))}))
		if err := r.Refresh(world(t, entries), time.Time{}); err != nil {
			t.Fatal(err)
		}
		if got, err := r.Open(context.Background(), chunks.Overworld, 1, 64, 1); err != nil || got.Items[0].Name != name || got.At != nil {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	if err := r.Refresh(t.TempDir(), time.Time{}); err == nil {
		t.Error("a directory that is no world was opened")
	}
	if got, err := r.Open(context.Background(), chunks.Overworld, 1, 64, 1); err != nil || got.Items[0].Name != "coal" {
		t.Errorf("after a failed refresh: %+v, %v", got, err)
	}
}
