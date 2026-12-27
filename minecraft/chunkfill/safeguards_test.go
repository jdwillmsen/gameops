package main

import (
	"bufio"
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/journal"
)

// reviewed is a list carrying the fingerprints of the target as it is now.
func reviewed(t *testing.T, dst, text string) []entry {
	t.Helper()
	list, err := readList(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	w, err := openWorld(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	want := map[chunk]bool{}
	for _, e := range list {
		want[e.Chunk] = true
	}
	have, err := load(w, want)
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range list {
		if e.Mode != modeFill {
			if list[i].Want, err = pin(w, e.Chunk, have[e.Chunk]); err != nil {
				t.Fatal(err)
			}
		}
	}
	return list
}

func planFor(src, dst string, list []entry) (plan, error) {
	s, err := openWorld(src)
	if err != nil {
		return plan{}, err
	}
	defer s.close()
	d, err := openWorld(dst)
	if err != nil {
		return plan{}, err
	}
	defer d.close()
	return build(s, d, list)
}

func mustPlan(t *testing.T, src, dst string, list []entry) plan {
	t.Helper()
	p, err := planFor(src, dst, list)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// server makes the changes a running server would, as one more log.
func server(t *testing.T, dir string, put map[string]string, del ...string) {
	t.Helper()
	var b leveldb.Batch
	for k, v := range put {
		b.Put([]byte(k), []byte(v))
	}
	for _, k := range del {
		b.Delete([]byte(k))
	}
	if _, err := appendLog(dir, &b); err != nil {
		t.Fatal(err)
	}
}

// sound fails on an actor listed twice or listed without its record.
func sound(t *testing.T, got map[string]string) {
	t.Helper()
	seen := map[string]bool{}
	for k, v := range got {
		if _, ok := parseDigestKey([]byte(k)); !ok {
			continue
		}
		for _, id := range splitIDs([]byte(v)) {
			if seen[id] {
				t.Errorf("actor %s is listed twice", id)
			}
			seen[id] = true
			if _, ok := got[actorPrefix+id]; !ok {
				t.Errorf("actor %s is listed without a record", id)
			}
		}
	}
}

var (
	named = map[string]any{"CustomName": "Rex"}
	wolf  = map[string]any{"identifier": "minecraft:wolf", "IsTamed": uint8(1)}
)

const (
	a1, a2, a3, a4, a5 = "AAAAAAAA", "BBBBBBBB", "CCCCCCCC", "DDDDDDDD", "EEEEEEEE"
)

var here, there, away = chunk{0, 1, 1}, chunk{0, 2, 1}, chunk{0, 9, 9}

func chunkRecords(c chunk, block string) map[string]string {
	return map[string]string{rec(c, tagVersion): "v", rec(c, tagSubchunk, 0): block}
}

func merge(ms ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range ms {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

func listing(c chunk, ids ...string) map[string]string {
	return map[string]string{string(c.digestKey()): strings.Join(ids, "")}
}

func TestProtected(t *testing.T) {
	item := func(name string, count uint8) []any {
		return []any{map[string]any{"Name": name, "Count": count}}
	}
	for name, c := range map[string]struct {
		extra map[string]any
		want  bool
	}{
		"plain zombie":        {nil, false},
		"empty hands":         {map[string]any{"Mainhand": item("", 0), "OwnerNew": int64(-1), "LeasherID": int64(-1)}, false},
		"skeleton's bow":      {map[string]any{"identifier": "minecraft:skeleton", "Mainhand": item("minecraft:bow", 1)}, false},
		"named":               {named, true},
		"tamed":               {map[string]any{"IsTamed": uint8(1)}, true},
		"saddled":             {map[string]any{"Saddled": uint8(1)}, true},
		"chested":             {map[string]any{"Chested": uint8(1)}, true},
		"owned":               {map[string]any{"OwnerNew": int64(7)}, true},
		"leashed":             {map[string]any{"LeasherID": int64(7)}, true},
		"carrying":            {map[string]any{"ChestItems": item("minecraft:dirt", 1)}, true},
		"ridden":              {map[string]any{"LinksTag": []any{map[string]any{"entityID": int64(3)}}}, true},
		"villager":            {map[string]any{"identifier": "minecraft:villager_v2"}, true},
		"farm animal":         {map[string]any{"identifier": "minecraft:cow"}, true},
		"dropped item":        {map[string]any{"identifier": "minecraft:item"}, true},
		"armour stand":        {map[string]any{"identifier": "minecraft:armor_stand"}, true},
		"from an add-on":      {map[string]any{"identifier": "custom:thing"}, true},
		"chest minecart":      {map[string]any{"identifier": "minecraft:chest_minecart"}, true},
		"unreadable identity": {map[string]any{"identifier": int64(1)}, true},
	} {
		var extra []map[string]any
		if c.extra != nil {
			extra = append(extra, c.extra)
		}
		want := classWild
		if c.want {
			want = classOwned
		}
		if got := classify([]byte(actor(t, 1, extra...))); got != want {
			t.Errorf("%s: class = %v, want %v", name, got, want)
		}
	}
	for _, k := range []string{"Mainhand", "Offhand", "Armor"} {
		if got := classify([]byte(actor(t, 1, map[string]any{k: item("minecraft:diamond_sword", 1)}))); got != classCarrying {
			t.Errorf("%s: class = %v, want carrying", k, got)
		}
	}
	if !protected([]byte("not nbt")) {
		t.Error("an unreadable record is not protected")
	}
}

func TestPinIgnoresWildMobsOnly(t *testing.T) {
	src := makeWorld(t, chunkRecords(here, "old"))
	dst := makeWorld(t, chunkRecords(here, "new"))
	list := reviewed(t, dst, "0 1 1 replace")
	server(t, dst, merge(listing(here, a1), map[string]string{actorPrefix + a1: actor(t, 1)}))
	p, err := planFor(src, dst, list)
	if err != nil {
		t.Fatalf("a wild mob made the list stale: %v", err)
	}
	if p.Report["actors removed with a replaced chunk"] != 1 {
		t.Errorf("report %v", p.Report)
	}
	server(t, dst, merge(listing(here, a1, a2), map[string]string{actorPrefix + a2: actor(t, 2, wolf)}))
	if _, err := planFor(src, dst, list); err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Errorf("a pet that walked in did not make the list stale: %v", err)
	}
}

func TestReplaceNeverRemovesOrOverwritesProtected(t *testing.T) {
	for name, src := range map[string]map[string]string{
		"removed":     chunkRecords(here, "old"),
		"overwritten": merge(chunkRecords(here, "old"), listing(here, a1), map[string]string{actorPrefix + a1: actor(t, 1, wolf, named)}),
	} {
		dst := makeWorld(t, merge(chunkRecords(here, "new"), listing(here, a1), map[string]string{actorPrefix + a1: actor(t, 1, wolf)}))
		_, err := planFor(makeWorld(t, src), dst, reviewed(t, dst, "0 1 1 replace"))
		if err == nil || !strings.Contains(err.Error(), "protected entity (minecraft:wolf)") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestActorMovedBetweenReplacedChunks(t *testing.T) {
	pet := map[string]string{actorPrefix + a1: actor(t, 1, wolf)}
	src := makeWorld(t, merge(chunkRecords(here, "old"), chunkRecords(there, "old"), listing(here, a1), pet))
	dst := makeWorld(t, merge(chunkRecords(here, "new"), chunkRecords(there, "new"), listing(there, a1), pet))
	before := clone(t, dst)
	for _, order := range []string{"0 1 1 replace\n0 2 1 replace", "0 2 1 replace\n0 1 1 replace"} {
		p := mustPlan(t, src, dst, reviewed(t, dst, order))
		out := clone(t, dst)
		if _, err := apply(out, p, true); err != nil {
			t.Fatal(err)
		}
		got := contents(t, out)
		sound(t, got)
		if got[string(here.digestKey())] != a1 || got[actorPrefix+a1] == "" {
			t.Errorf("%q: the moved actor is lost: %q", order, got[string(here.digestKey())])
		}
		if d, notes, err := verify(before, out, p); err != nil || d.Wrong+d.Unplanned+d.Dangling != 0 {
			t.Errorf("%q: verify %+v %v %v", order, d, notes, err)
		}
	}
}

func TestSkippedActors(t *testing.T) {
	// a1 has since moved to a chunk outside the plan; a2's ID belongs to a3.
	src := makeWorld(t, merge(chunkRecords(here, "old"), listing(here, a1, a2),
		map[string]string{actorPrefix + a1: actor(t, 1), actorPrefix + a2: actor(t, 2)}))
	dst := makeWorld(t, merge(chunkRecords(away, "v"), listing(away, a1, a3),
		map[string]string{actorPrefix + a1: actor(t, 1), actorPrefix + a3: actor(t, 2)}))
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 fill"))
	if p.Report["actors skipped: now in another chunk"] != 1 || p.Report["actors skipped: UniqueID in use"] != 1 {
		t.Errorf("report %v", p.Report)
	}
	if _, err := apply(dst, p, true); err != nil {
		t.Fatal(err)
	}
	got := contents(t, dst)
	sound(t, got)
	if got[string(here.digestKey())] != "" {
		t.Errorf("listed %q", got[string(here.digestKey())])
	}
	if _, ok := got[actorPrefix+a2]; ok {
		t.Error("a second actor with a UniqueID in use was written")
	}
}

func TestUnknownMetadataIsRefused(t *testing.T) {
	src := makeWorld(t, merge(chunkRecords(here, "old"), map[string]string{rec(here, tagMetaHash): "12345678"}))
	dst := makeWorld(t, map[string]string{"k": "v"})
	if _, err := planFor(src, dst, reviewed(t, dst, "0 1 1 fill")); err == nil || !strings.Contains(err.Error(), "dictionary") {
		t.Errorf("not refused: %v", err)
	}
}

func TestUndoAfterEntitiesMoved(t *testing.T) {
	records := map[string]string{
		actorPrefix + a1: actor(t, 1), actorPrefix + a2: actor(t, 2), actorPrefix + a3: actor(t, 3, wolf),
	}
	// Before: here holds a1 (a mob) and a2; a1 and a2 stay through the repair.
	src := makeWorld(t, merge(chunkRecords(here, "old"), listing(here, a1, a5),
		map[string]string{actorPrefix + a1: actor(t, 1), actorPrefix + a5: actor(t, 5, map[string]any{"identifier": "minecraft:villager_v2"})}))
	dst := makeWorld(t, merge(chunkRecords(here, "hole"), listing(here, a1, a2), listing(away, a3), records))
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 repair"))
	if _, err := apply(dst, p, true); err != nil {
		t.Fatal(err)
	}
	// a1 walks out, a2 dies, the tamed a3 walks in, a4 spawns.
	server(t, dst, merge(listing(here, a3, a4, a5), listing(away, a1), map[string]string{actorPrefix + a4: actor(t, 4)}), actorPrefix+a2)
	_, report, err := undo(dst, p, true)
	if err != nil {
		t.Fatal(err)
	}
	got := contents(t, dst)
	sound(t, got)
	// a3 is a pet and a5 a villager the restore added but the server has not
	// touched, so only a3 stays.
	if got[string(here.digestKey())] != a3 {
		t.Errorf("listed %q, want only the pet", got[string(here.digestKey())])
	}
	if got[string(away.digestKey())] != a1 || got[actorPrefix+a1] == "" || got[actorPrefix+a3] == "" {
		t.Error("an entity that walked was deleted or moved back")
	}
	for _, id := range []string{a2, a4, a5} {
		if _, ok := got[actorPrefix+id]; ok {
			t.Errorf("record %s left or brought back", id)
		}
	}
	if got[rec(here, tagSubchunk, 0)] != "hole" {
		t.Error("blocks not put back")
	}
	for _, k := range []string{"actors left in the chunk they moved to", "actors gone since, not brought back", "protected entities left where they are"} {
		if report[k] != 1 {
			t.Errorf("report[%q] = %d in %v", k, report[k], report)
		}
	}
}

func TestUndoKeepsProtectedEntityTheRestoreAddedOnceItChanged(t *testing.T) {
	villager := map[string]any{"identifier": "minecraft:villager_v2"}
	src := makeWorld(t, merge(chunkRecords(here, "old"), listing(here, a1), map[string]string{actorPrefix + a1: actor(t, 1, villager)}))
	dst := makeWorld(t, map[string]string{"k": "v"})
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 fill"))
	if _, err := apply(dst, p, true); err != nil {
		t.Fatal(err)
	}
	server(t, dst, map[string]string{actorPrefix + a1: actor(t, 1, villager, named)})
	if _, _, err := undo(dst, p, true); err != nil {
		t.Fatal(err)
	}
	got := contents(t, dst)
	sound(t, got)
	if got[actorPrefix+a1] == "" || got[string(here.digestKey())] != a1 {
		t.Error("a villager named since the restore was deleted")
	}
}

func TestUndoRestoresRemovedMob(t *testing.T) {
	src := makeWorld(t, chunkRecords(here, "old"))
	dst := makeWorld(t, merge(chunkRecords(here, "new"), listing(here, a1), map[string]string{actorPrefix + a1: actor(t, 1)}))
	orig := contents(t, dst)
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 replace"))
	if _, err := apply(dst, p, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := undo(dst, p, true); err != nil {
		t.Fatal(err)
	}
	got := contents(t, dst)
	if len(got) != len(orig) || got[actorPrefix+a1] != orig[actorPrefix+a1] || got[string(here.digestKey())] != a1 {
		t.Errorf("not put back: %q", got)
	}
}

func TestVerifyCounts(t *testing.T) {
	src := makeWorld(t, chunkRecords(here, "old"))
	dst := makeWorld(t, merge(listing(away, a1), map[string]string{actorPrefix + a1: actor(t, 1), "k": "v"}))
	before := clone(t, dst)
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 fill"))
	if _, err := apply(dst, p, true); err != nil {
		t.Fatal(err)
	}
	server(t, dst, map[string]string{"k": "changed"})
	d, _, err := verify(before, dst, p)
	if err != nil || d.Unplanned != 1 || d.Dangling != 0 {
		t.Errorf("unplanned change: %+v %v", d, err)
	}
	server(t, dst, nil, actorPrefix+a1)
	if d, _, err = verify(before, dst, p); err != nil || d.Dangling != 1 {
		t.Errorf("listed without a record: %+v %v", d, err)
	}
}

// writeLog writes one log whose records are batches at the given sequences.
func writeLog(t *testing.T, path string, seqs ...uint64) []int64 {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	jw := journal.NewWriter(f)
	var ends []int64
	for _, seq := range seqs {
		var b leveldb.Batch
		b.Put(binary.BigEndian.AppendUint64([]byte("k"), seq), []byte("v"))
		b.Put(binary.BigEndian.AppendUint64([]byte("l"), seq), []byte("v"))
		w, err := jw.Next()
		if err != nil {
			t.Fatal(err)
		}
		head := binary.LittleEndian.AppendUint64(nil, seq)
		head = binary.LittleEndian.AppendUint32(head, uint32(b.Len()))
		if _, err := w.Write(append(head, b.Dump()...)); err != nil {
			t.Fatal(err)
		}
		if err := jw.Flush(); err != nil {
			t.Fatal(err)
		}
		st, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		ends = append(ends, st.Size())
	}
	if err := jw.Close(); err != nil {
		t.Fatal(err)
	}
	return ends
}

func firstSequence(t *testing.T, path string) uint64 {
	t.Helper()
	var seq []uint64
	if err := readRecords(path, func(b []byte) error {
		seq = append(seq, binary.LittleEndian.Uint64(b))
		return nil
	}); err != nil || len(seq) != 1 {
		t.Fatalf("%s: %v %v", path, seq, err)
	}
	return seq[0]
}

// The new log's sequence must be past everything the server will replay, or
// older values win over the restore.
func TestNewLogSequenceAndNumber(t *testing.T) {
	dir := makeWorld(t, map[string]string{"a": "1", "b": "2"})
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	var b leveldb.Batch
	b.Put([]byte("c"), []byte("3"))
	first, err := appendLog(dir, &b)
	if err != nil {
		t.Fatal(err)
	}
	if got := firstSequence(t, first); got != m.lastSeq+1 {
		t.Errorf("first log at sequence %d, manifest ends at %d", got, m.lastSeq)
	}
	high := m.lastSeq + 1000
	writeLog(t, filepath.Join(dir, "999000.log"), high, 1)
	next, err := appendLog(dir, &b)
	if err != nil {
		t.Fatal(err)
	}
	if got := firstSequence(t, next); got != high+3 {
		t.Errorf("new log at sequence %d, want %d", got, high+3)
	}
	if filepath.Base(next) != "999001.log" {
		t.Errorf("new log %s is not after the existing ones", filepath.Base(next))
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestDamagedLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "000001.log")
	ends := writeLog(t, path, 1, 3, 5)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	flip := func(at int64) []byte {
		out := slices.Clone(good)
		out[at] ^= 0xff
		return out
	}
	for name, c := range map[string]struct {
		data []byte
		want int // records read; -1 means refused
	}{
		"whole":                 {good, 3},
		"torn payload":          {good[:len(good)-3], 2},
		"torn header":           {good[:ends[1]+3], 2},
		"zeros after the end":   {append(slices.Clone(good), make([]byte, 100)...), 3},
		"last checksum wrong":   {flip(ends[2] - 1), 2},
		"middle checksum wrong": {flip(ends[1] - 1), -1},
		"middle length wrong":   {flip(ends[0] + 5), -1},
		"middle zeroed":         {append(append(slices.Clone(good[:ends[0]]), make([]byte, ends[1]-ends[0])...), good[ends[1]:]...), -1},
	} {
		if err := os.WriteFile(path, c.data, 0o644); err != nil {
			t.Fatal(err)
		}
		n := 0
		err := readRecords(path, func([]byte) error { n++; return nil })
		if c.want < 0 && err == nil || c.want >= 0 && (err != nil || n != c.want) {
			t.Errorf("%s: read %d, %v; want %d", name, n, err, c.want)
		}
	}
}

// TestHold is the other process of TestWritingNeedsAStoppedServer.
func TestHold(t *testing.T) {
	path := os.Getenv("CHUNKFILL_HOLD")
	if path == "" {
		t.Skip("helper process")
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("CHUNKFILL_LOCK") != "" {
		if err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &syscall.Flock_t{Type: syscall.F_WRLCK}); err != nil {
			t.Fatal(err)
		}
	}
	os.Stdout.WriteString("held\n")
	io.Copy(io.Discard, os.Stdin)
}

func hold(t *testing.T, path, lock string) (release func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHold$")
	cmd.Env = append(os.Environ(), "CHUNKFILL_HOLD="+path, "CHUNKFILL_LOCK="+lock)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "held\n" {
		t.Fatalf("helper said %q, %v", line, err)
	}
	return func() { in.Close(); cmd.Wait() }
}

func TestWritingNeedsAStoppedServer(t *testing.T) {
	src := makeWorld(t, chunkRecords(here, "old"))
	dst := makeWorld(t, map[string]string{"k": "v"})
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 fill"))
	refused := func(why, want string, stopped bool) {
		t.Helper()
		if _, err := apply(dst, p, stopped); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("apply %s: %v", why, err)
		}
		if _, _, err := undo(dst, p, stopped); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("undo %s: %v", why, err)
		}
	}
	// A running server need not have a LOCK file at all.
	if err := os.Remove(filepath.Join(dst, "LOCK")); err != nil {
		t.Fatal(err)
	}
	refused("without the flag", "-server-stopped", false)
	tables, err := filepath.Glob(filepath.Join(dst, "*.ldb"))
	if err != nil || len(tables) == 0 {
		t.Fatal("no table", err)
	}
	release := hold(t, tables[0], "")
	refused("while a process has a table open", "open: stop the server", true)
	release()
	lock := filepath.Join(dst, "LOCK")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	release = hold(t, lock, "yes")
	refused("while the lock is held", "holds the lock", true)
	release()
	if _, err := apply(dst, p, true); err != nil {
		t.Errorf("apply to a closed world: %v", err)
	}
}

// A record nothing lists any more may still be a pet the server is moving.
func TestUndoKeepsUnlistedProtectedRecord(t *testing.T) {
	villager := map[string]any{"identifier": "minecraft:villager_v2"}
	src := makeWorld(t, merge(chunkRecords(here, "old"), listing(here, a1), map[string]string{actorPrefix + a1: actor(t, 1, villager)}))
	dst := makeWorld(t, map[string]string{"k": "v"})
	p := mustPlan(t, src, dst, reviewed(t, dst, "0 1 1 fill"))
	if _, err := apply(dst, p, true); err != nil {
		t.Fatal(err)
	}
	server(t, dst, map[string]string{actorPrefix + a1: actor(t, 1, villager, named)}, string(here.digestKey()))
	if _, _, err := undo(dst, p, true); err != nil {
		t.Fatal(err)
	}
	if contents(t, dst)[actorPrefix+a1] == "" {
		t.Error("a changed villager's record was deleted")
	}
}

// A mob that picked something up is neither destroyed nor a reason to refuse,
// and its wandering does not make the reviewed list stale.
func TestReplaceKeepsCarryingMob(t *testing.T) {
	loot := func(pos int64) string {
		return actor(t, 1, map[string]any{"Mainhand": []any{map[string]any{"Name": "minecraft:white_wool", "Count": uint8(1)}}, "moved": pos})
	}
	// The source lists the same mob in the other replaced chunk.
	src := makeWorld(t, merge(chunkRecords(here, "old"), chunkRecords(there, "old"), listing(there, a1), map[string]string{actorPrefix + a1: loot(0)}))
	dst := makeWorld(t, merge(chunkRecords(here, "new"), chunkRecords(there, "new"), listing(here, a1), map[string]string{actorPrefix + a1: loot(1)}))
	list := reviewed(t, dst, "0 1 1 replace\n0 2 1 replace")
	server(t, dst, map[string]string{actorPrefix + a1: loot(2)})
	p := mustPlan(t, src, dst, list)
	if _, err := apply(dst, p, true); err != nil {
		t.Fatal(err)
	}
	got := contents(t, dst)
	sound(t, got)
	if got[actorPrefix+a1] != loot(2) || got[string(here.digestKey())] != a1 {
		t.Errorf("the mob is not where it was: %q", got[string(here.digestKey())])
	}
}
