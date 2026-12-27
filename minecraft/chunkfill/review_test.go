package main

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/df-mc/goleveldb/leveldb"
)

// A weapon a mob spawns with may still be one a player lost once it carries a
// name or an enchantment.
func TestNamedOrEnchantedWeaponIsCarried(t *testing.T) {
	for _, weapon := range []string{"minecraft:trident", "minecraft:bow", "minecraft:crossbow", "minecraft:golden_sword"} {
		for name, c := range map[string]struct {
			tag  map[string]any
			want actorClass
		}{
			"plain":     {nil, classWild},
			"worn down": {map[string]any{"Damage": int32(3)}, classWild},
			"named":     {map[string]any{"display": map[string]any{"Name": "Old Faithful"}}, classCarrying},
			"enchanted": {map[string]any{"ench": []any{map[string]any{"id": int16(17), "lvl": int16(3)}}}, classCarrying},
		} {
			for _, hand := range []string{"Mainhand", "Offhand"} {
				item := map[string]any{"Name": weapon, "Count": uint8(1)}
				if c.tag != nil {
					item["tag"] = c.tag
				}
				if got := classify([]byte(actor(t, 1, map[string]any{hand: []any{item}}))); got != c.want {
					t.Errorf("%s %s in %s: class = %v, want %v", name, weapon, hand, got, c.want)
				}
			}
		}
	}
}

// loot is a wild mob that picked something up.
func loot(t *testing.T, uid int64) string {
	t.Helper()
	return actor(t, uid, map[string]any{"Mainhand": []any{map[string]any{"Name": "minecraft:white_wool", "Count": uint8(1)}}})
}

func mustApply(t *testing.T, dst string, p plan) map[string]string {
	t.Helper()
	if _, err := apply(dst, p, true); err != nil {
		t.Fatal(err)
	}
	got := contents(t, dst)
	sound(t, got)
	return got
}

func TestReplaceChecksAnUnlistedRecordBeforeOverwriting(t *testing.T) {
	source := func(mob string) string {
		return makeWorld(t, merge(chunkRecords(here, "old"), listing(here, a1), map[string]string{actorPrefix + a1: mob}))
	}
	target := func(mob string) string {
		return makeWorld(t, merge(chunkRecords(here, "new"), map[string]string{actorPrefix + a1: mob}))
	}
	dst := target(actor(t, 1, wolf, named))
	_, err := planFor(source(actor(t, 1, wolf)), dst, reviewed(t, dst, "0 1 1 replace"))
	if err == nil || !strings.Contains(err.Error(), "protected entity (minecraft:wolf)") {
		t.Errorf("an unlisted pet was not protected: %v", err)
	}
	dst = target(loot(t, 1))
	got := mustApply(t, dst, mustPlan(t, source(actor(t, 1)), dst, reviewed(t, dst, "0 1 1 replace")))
	if got[actorPrefix+a1] != loot(t, 1) || got[string(here.digestKey())] != a1 {
		t.Error("an unlisted carrying mob was overwritten")
	}
}

// Two chunks listing one mob is damage a world can already hold.
func TestReplaceKeepsAMobAnotherChunkAlsoLists(t *testing.T) {
	for name, src := range map[string]map[string]string{
		"not in the source": chunkRecords(away, "old"),
		"in the source":     merge(chunkRecords(away, "old"), listing(away, a1), map[string]string{actorPrefix + a1: actor(t, 1, map[string]any{"moved": int32(1)})}),
	} {
		dst := makeWorld(t, merge(chunkRecords(here, "new"), chunkRecords(away, "new"),
			listing(here, a1), listing(away, a1), map[string]string{actorPrefix + a1: actor(t, 1)}))
		got := mustApply(t, dst, mustPlan(t, makeWorld(t, src), dst, reviewed(t, dst, "0 9 9 replace")))
		if got[actorPrefix+a1] != actor(t, 1) || got[string(here.digestKey())] != a1 || got[string(away.digestKey())] != "" {
			t.Errorf("%s: here %q, away %q", name, got[string(here.digestKey())], got[string(away.digestKey())])
		}
	}
}

func TestKeptMobKeepsItsUniqueID(t *testing.T) {
	src := makeWorld(t, merge(chunkRecords(here, "old"), listing(here, a2), map[string]string{actorPrefix + a2: actor(t, 1)}))
	dst := makeWorld(t, merge(chunkRecords(here, "new"), listing(here, a1), map[string]string{actorPrefix + a1: loot(t, 1)}))
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 replace"))
	got := mustApply(t, dst, p)
	if _, twin := got[actorPrefix+a2]; twin || got[string(here.digestKey())] != a1 || p.Report["actors skipped: UniqueID in use"] != 1 {
		t.Errorf("twin of the kept mob: listed %q, report %v", got[string(here.digestKey())], p.Report)
	}
}

func TestUndoDoesNotRestoreAUniqueIDNowInUse(t *testing.T) {
	src := makeWorld(t, chunkRecords(here, "old"))
	dst := makeWorld(t, merge(chunkRecords(here, "new"), listing(here, a1), map[string]string{actorPrefix + a1: actor(t, 7)}))
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 replace"))
	mustApply(t, dst, p)
	server(t, dst, merge(listing(away, a2), map[string]string{actorPrefix + a2: actor(t, 7)}))
	_, report, err := undo(dst, p, true)
	if err != nil {
		t.Fatal(err)
	}
	got := contents(t, dst)
	sound(t, got)
	if _, twin := got[actorPrefix+a1]; twin || got[string(here.digestKey())] != "" || got[actorPrefix+a2] == "" {
		t.Errorf("twin restored: here %q", got[string(here.digestKey())])
	}
	if report["actors not brought back: UniqueID in use"] != 1 {
		t.Errorf("report %v", report)
	}
}

// The copy the restore wrote goes in the same undo, so it holds nothing back.
func TestUndoRestoresAMobWhoseUniqueIDTheUndoFrees(t *testing.T) {
	src := makeWorld(t, merge(chunkRecords(here, "old"), listing(here, a2), map[string]string{actorPrefix + a2: actor(t, 7)}))
	dst := makeWorld(t, merge(chunkRecords(here, "new"), listing(here, a1), map[string]string{actorPrefix + a1: actor(t, 7)}))
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 replace"))
	mustApply(t, dst, p)
	if _, _, err := undo(dst, p, true); err != nil {
		t.Fatal(err)
	}
	got := contents(t, dst)
	sound(t, got)
	if got[actorPrefix+a1] != actor(t, 7) || got[string(here.digestKey())] != a1 {
		t.Errorf("not restored: here %q", got[string(here.digestKey())])
	}
}

// Two appends at once pick the same log name; only one may publish it, and what
// it publishes must be its own batch.
func TestAppendsAtOnceKeepTheirOwnBatches(t *testing.T) {
	for range 50 {
		dir := makeWorld(t, map[string]string{"a": "1"})
		var wg sync.WaitGroup
		var paths [4]string
		var errs [4]error
		for i := range paths {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var b leveldb.Batch
				b.Put([]byte("k"), []byte{byte(i)})
				paths[i], errs[i] = appendLog(dir, &b)
			}()
		}
		wg.Wait()
		for i, path := range paths {
			if errs[i] != nil {
				if !errors.Is(errs[i], fs.ErrExist) {
					t.Fatalf("append %d: %v", i, errs[i])
				}
				continue
			}
			var got []byte
			if err := readRecords(path, func(b []byte) error { got = append(got, b[len(b)-1]); return nil }); err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0] != byte(i) {
				t.Fatalf("append %d published %v", i, got)
			}
			if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o644 {
				t.Fatalf("the new log: %v, %v", st.Mode(), err)
			}
		}
	}
}

// The first record is the one a fresh cursor has no buffer for.
func TestCursorKeepsAnEmptyFirstValue(t *testing.T) {
	inTable := makeWorld(t, map[string]string{"\x00": "", "b": "2"})
	inLog := makeWorld(t, map[string]string{"b": "2"})
	server(t, inLog, map[string]string{"\x00": ""})
	for name, dir := range map[string]string{"table": inTable, "log": inLog} {
		w, err := openWorld(dir)
		if err != nil {
			t.Fatal(err)
		}
		c := w.cursor()
		if !c.next() || string(c.key) != "\x00" || c.value == nil {
			t.Errorf("%s: an empty value reads as absent: %q %#v", name, c.key, c.value)
		}
		if err := c.done(); err != nil {
			t.Error(err)
		}
		w.close()
	}
}

func TestAppendSaysWhenTheLogIsAlreadyPublished(t *testing.T) {
	var b leveldb.Batch
	b.Put([]byte("c"), []byte("3"))
	fail := errors.New("too many open files")

	open, sync := openDir, syncDir
	t.Cleanup(func() { openDir, syncDir = open, sync })

	dir := makeWorld(t, map[string]string{"a": "1"})
	openDir = func(string) (*os.File, error) { return nil, fail }
	if path, err := appendLog(dir, &b); err == nil || path != "" {
		t.Errorf("open failed: %q, %v", path, err)
	}
	if _, ok := contents(t, dir)["c"]; ok {
		t.Error("published although the directory could not be opened")
	}

	openDir, syncDir = open, func(*os.File) error { return fail }
	path, err := appendLog(dir, &b)
	if !errors.Is(err, fail) || path == "" || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "already") {
		t.Errorf("sync failed: %q, %v", path, err)
	}
	if contents(t, dir)["c"] != "3" {
		t.Error("the log is not there")
	}
}

func TestCompareSeesActors(t *testing.T) {
	world := func(mob string) string {
		w := chunkRecords(here, "same")
		if mob != "" {
			w = merge(w, listing(here, a1), map[string]string{actorPrefix + a1: mob})
		}
		return makeWorld(t, w)
	}
	list := []entry{{Chunk: here, Mode: modeRepair}}
	for name, c := range map[string]struct {
		src, dst string
		want     comparison
	}{
		"same mob":    {actor(t, 1), actor(t, 1), comparison{Identical: 1}},
		"missing mob": {actor(t, 1), "", comparison{ActorsOnly: 1}},
		"extra mob":   {"", actor(t, 1), comparison{ActorsOnly: 1}},
		"changed mob": {actor(t, 1), actor(t, 1, named), comparison{ActorsOnly: 1}},
	} {
		got, err := compare(world(c.src), world(c.dst), list)
		if err != nil || got != c.want {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, c.want)
		}
	}
}

func TestUndoRunsOncePerApply(t *testing.T) {
	src := makeWorld(t, chunkRecords(here, "old"))
	dst := makeWorld(t, merge(chunkRecords(here, "new"), listing(here, a1), map[string]string{actorPrefix + a1: actor(t, 1)}))
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 replace"))
	mustApply(t, dst, p)
	if _, _, err := undo(dst, p, true); err != nil {
		t.Fatal(err)
	}
	// The mob dies after the undo.
	server(t, dst, listing(here), actorPrefix+a1)
	if _, _, err := undo(dst, p, true); err == nil || !strings.Contains(err.Error(), "already undone") {
		t.Errorf("a second undo: %v", err)
	}
	if _, ok := contents(t, dst)[actorPrefix+a1]; ok {
		t.Error("a mob that died after the undo was revived")
	}
}

func TestUndoRunsAgainAfterAnotherApply(t *testing.T) {
	src := makeWorld(t, chunkRecords(here, "old"))
	dst := makeWorld(t, chunkRecords(here, "new"))
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 replace"))
	for i := range 2 {
		mustApply(t, dst, p)
		if _, _, err := undo(dst, p, true); err != nil {
			t.Fatalf("round %d: %v", i, err)
		}
	}
}

func TestUndoLeavesASurvivingMobWhereItWalked(t *testing.T) {
	src := makeWorld(t, merge(chunkRecords(here, "old"), chunkRecords(there, "old")))
	dst := makeWorld(t, merge(chunkRecords(here, "hole"), chunkRecords(there, "hole"), listing(here, a1), map[string]string{actorPrefix + a1: actor(t, 1)}))
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 repair\n0 2 1 repair"))
	mustApply(t, dst, p)
	walked := actor(t, 1, map[string]any{"moved": int32(1)})
	server(t, dst, merge(listing(here), listing(there, a1), map[string]string{actorPrefix + a1: walked}))
	if _, _, err := undo(dst, p, true); err != nil {
		t.Fatal(err)
	}
	got := contents(t, dst)
	sound(t, got)
	if got[string(there.digestKey())] != a1 || got[string(here.digestKey())] != "" || got[actorPrefix+a1] != walked {
		t.Errorf("forced back: here %q, there %q", got[string(here.digestKey())], got[string(there.digestKey())])
	}
}

// A mob the restore itself listed elsewhere goes back.
func TestUndoReturnsAMobTheRestoreMoved(t *testing.T) {
	src := makeWorld(t, merge(chunkRecords(here, "old"), chunkRecords(there, "old"), listing(there, a1), map[string]string{actorPrefix + a1: actor(t, 1)}))
	dst := makeWorld(t, merge(chunkRecords(here, "new"), chunkRecords(there, "new"), listing(here, a1), map[string]string{actorPrefix + a1: actor(t, 1)}))
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 replace\n0 2 1 replace"))
	mustApply(t, dst, p)
	if _, _, err := undo(dst, p, true); err != nil {
		t.Fatal(err)
	}
	got := contents(t, dst)
	sound(t, got)
	if got[string(here.digestKey())] != a1 || got[string(there.digestKey())] != "" {
		t.Errorf("not put back: here %q, there %q", got[string(here.digestKey())], got[string(there.digestKey())])
	}
}

func TestCompareKeepsActorAndRecordDifferencesApart(t *testing.T) {
	world := func(biome, mob string) string {
		return makeWorld(t, merge(chunkRecords(here, "same"), listing(here, a1),
			map[string]string{rec(here, 0x2b): biome, actorPrefix + a1: mob}))
	}
	src := world("plains", actor(t, 1))
	list := []entry{{Chunk: here, Mode: modeRepair}}
	for name, c := range map[string]struct {
		dst  string
		want comparison
	}{
		"actors":  {world("plains", actor(t, 1, named)), comparison{ActorsOnly: 1}},
		"records": {world("desert", actor(t, 1)), comparison{SameBlocks: 1}},
		"both":    {world("desert", actor(t, 1, named)), comparison{SameBlocks: 1}},
	} {
		if got, err := compare(src, c.dst, list); err != nil || got != c.want {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, c.want)
		}
	}
}

// The record holding the UniqueID goes back to its own earlier value in the
// same undo, so restoring its old neighbour makes no new pair.
func TestUndoRestoresBothOfAPairTheWorldAlreadyHeld(t *testing.T) {
	src := makeWorld(t, merge(chunkRecords(here, "old"), listing(here, a2), map[string]string{actorPrefix + a2: actor(t, 7, map[string]any{"moved": int32(1)})}))
	dst := makeWorld(t, merge(chunkRecords(here, "new"), listing(here, a1, a2),
		map[string]string{actorPrefix + a1: actor(t, 7), actorPrefix + a2: actor(t, 7)}))
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 replace"))
	mustApply(t, dst, p)
	_, report, err := undo(dst, p, true)
	if err != nil {
		t.Fatal(err)
	}
	got := contents(t, dst)
	sound(t, got)
	if got[actorPrefix+a1] != actor(t, 7) || got[actorPrefix+a2] != actor(t, 7) || got[string(here.digestKey())] != a1+a2 {
		t.Errorf("not put back: listed %q, report %v", got[string(here.digestKey())], report)
	}
}

// A repair keeps the target's record, so its UniqueID is not freed by another
// chunk of the same list that replaces the one listing it.
func TestRepairKeptRecordKeepsItsUniqueID(t *testing.T) {
	src := makeWorld(t, merge(chunkRecords(here, "old"), chunkRecords(there, "old"), listing(here, a2), listing(there, a1),
		map[string]string{actorPrefix + a1: actor(t, 9), actorPrefix + a2: actor(t, 7)}))
	dst := makeWorld(t, merge(chunkRecords(here, "new"), chunkRecords(there, "hole"), listing(here, a1),
		map[string]string{actorPrefix + a1: actor(t, 7)}))
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 replace\n0 2 1 repair"))
	got := mustApply(t, dst, p)
	if _, twin := got[actorPrefix+a2]; twin || got[actorPrefix+a1] != actor(t, 7) || p.Report["actors skipped: UniqueID in use"] != 1 {
		t.Errorf("twin of the relinked record: here %q, report %v", got[string(here.digestKey())], p.Report)
	}
}
