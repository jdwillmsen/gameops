package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/journal"
	"github.com/df-mc/goleveldb/leveldb/util"
	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

func rec(c chunk, tag byte, rest ...byte) string {
	return string(append(append(c.prefix(), tag), rest...))
}

// encoded keeps one encoding per actor: NBT writes a map's keys in any order.
var encoded = map[string]string{}

// actor is a wild mob unless extra says otherwise.
func actor(t *testing.T, uid int64, extra ...map[string]any) string {
	t.Helper()
	key := fmt.Sprint(uid, extra)
	if v, ok := encoded[key]; ok {
		return v
	}
	m := map[string]any{"UniqueID": uid, "identifier": "minecraft:zombie"}
	for _, e := range extra {
		for k, v := range e {
			m[k] = v
		}
	}
	b, err := nbt.MarshalEncoding(m, nbt.LittleEndian)
	if err != nil {
		t.Fatal(err)
	}
	encoded[key] = string(b)
	return encoded[key]
}

func makeWorld(t *testing.T, kv map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	db, err := leveldb.OpenFile(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	kv["LevelChunkMetaDataDictionary"] = "\x00\x00\x00\x00"
	for k, v := range kv {
		if err := db.Put([]byte(k), []byte(v), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.CompactRange(util.Range{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	w, err := openWorld(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	out := map[string]string{}
	if err := w.each(func(k, v []byte) error { out[string(k)] = string(v); return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

func clone(t *testing.T, dir string) string {
	t.Helper()
	out := t.TempDir()
	if err := os.CopyFS(out, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestParseChunkKey(t *testing.T) {
	for _, c := range []chunk{{0, -3, 7}, {1, 4, -9}, {2, 100, 100}} {
		for _, key := range []string{rec(c, tagVersion), rec(c, tagSubchunk, 0xfc), rec(c, 0x77)} {
			if got, ok := parseChunkKey([]byte(key)); !ok || got != c {
				t.Errorf("parse %x = %v, %v; want %v", key, got, ok, c)
			}
		}
	}
	for _, key := range []string{"Overworld", "mobevents", "BiomeData", "scoreboard", "schedulerWT", "digp12345678"} {
		if _, ok := parseChunkKey([]byte(key)); ok {
			t.Errorf("%q parsed as a chunk key", key)
		}
	}
}

// A batch below the manifest's last sequence is dropped by goleveldb and
// replayed by the server.
func TestLogBatchBelowManifestSequence(t *testing.T) {
	dir := makeWorld(t, map[string]string{"old": "1", "kept": "2"})
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "999999.log"))
	if err != nil {
		t.Fatal(err)
	}
	var b leveldb.Batch
	b.Put([]byte("new"), []byte("3"))
	b.Delete([]byte("old"))
	head := binary.LittleEndian.AppendUint64(nil, 1)
	head = binary.LittleEndian.AppendUint32(head, uint32(b.Len()))
	jw := journal.NewWriter(f)
	w, err := jw.Next()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(append(head, b.Dump()...)); err != nil {
		t.Fatal(err)
	}
	if err := jw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if m.lastSeq <= 1 {
		t.Fatalf("manifest sequence %d does not exercise the case", m.lastSeq)
	}
	got := contents(t, dir)
	if got["new"] != "3" || got["kept"] != "2" {
		t.Errorf("log batch not replayed: %v", got)
	}
	if _, ok := got["old"]; ok {
		t.Error("delete in the log not applied")
	}
}

func TestFillRepairReplaceAndUndo(t *testing.T) {
	gone, broken, whole, other := chunk{0, 1, 1}, chunk{0, 2, 1}, chunk{1, 3, 1}, chunk{0, 9, 9}
	ids := func(s ...string) string { return strings.Join(s, "") }
	pig, cow, bat, ant := "AAAAAAAA", "BBBBBBBB", "CCCCCCCC", "DDDDDDDD"
	src := makeWorld(t, map[string]string{
		rec(gone, tagVersion): "v", rec(gone, tagSubchunk, 0): "rails",
		string(gone.digestKey()): ids(pig), actorPrefix + pig: actor(t, 1),
		rec(broken, tagVersion): "v", rec(broken, tagSubchunk, 0): "full", rec(broken, tagSubchunk, 1): "top",
		rec(whole, tagVersion): "v", rec(whole, tagSubchunk, 0): "station",
		string(whole.digestKey()): ids(cow), actorPrefix + cow: actor(t, 2),
	})
	start := map[string]string{
		rec(broken, tagSubchunk, 0): "hole",
		rec(whole, tagVersion):      "v", rec(whole, tagSubchunk, 0): "fresh", rec(whole, tagSubchunk, 2): "extra",
		string(whole.digestKey()): ids(bat), actorPrefix + bat: actor(t, 3),
		string(gone.digestKey()): ids(ant), actorPrefix + ant: actor(t, 4),
		rec(other, tagVersion): "v", "portals": "p",
	}
	dst := makeWorld(t, start)
	before := clone(t, dst)
	list := reviewed(t, dst, "0 1 1 fill\n0 2 1 repair\n1 3 1 replace\n")
	s, err := openWorld(src)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	d, err := openWorld(dst)
	if err != nil {
		t.Fatal(err)
	}
	p, err := build(s, d, list)
	d.close()
	if err != nil {
		t.Fatal(err)
	}
	planFile := filepath.Join(t.TempDir(), "plan")
	if err := writePlan(planFile, p); err != nil {
		t.Fatal(err)
	}
	if p, err = readPlan(planFile); err != nil {
		t.Fatal(err)
	}
	if _, err := apply(dst, p, true); err != nil {
		t.Fatal(err)
	}
	got := contents(t, dst)
	for key, want := range map[string]string{
		rec(gone, tagSubchunk, 0): "rails", rec(broken, tagSubchunk, 0): "full",
		rec(broken, tagSubchunk, 1): "top", rec(whole, tagSubchunk, 0): "station",
		string(gone.digestKey()): ids(ant, pig), string(whole.digestKey()): ids(cow),
		rec(other, tagVersion): "v", "portals": "p",
	} {
		if got[key] != want {
			t.Errorf("%x = %q, want %q", key, got[key], want)
		}
	}
	for _, key := range []string{rec(whole, tagSubchunk, 2), actorPrefix + bat} {
		if _, ok := got[key]; ok {
			t.Errorf("%x survived a replace", key)
		}
	}
	diff, notes, err := verify(before, dst, p)
	if err != nil || diff.Wrong+diff.Unplanned != 0 || diff.Planned != len(p.Ops) {
		t.Fatalf("verify: %+v %v %v", diff, notes, err)
	}
	if _, err := apply(dst, p, true); err == nil {
		t.Error("applying twice was not refused")
	}

	// Play inside a restored chunk and elsewhere, then take the restore back.
	var b leveldb.Batch
	b.Put([]byte(rec(gone, tagSubchunk, 3)), []byte("built since"))
	b.Put([]byte(rec(other, tagSubchunk, 0)), []byte("elsewhere"))
	if _, err := appendLog(dst, &b); err != nil {
		t.Fatal(err)
	}
	if _, _, err := undo(dst, p, true); err != nil {
		t.Fatal(err)
	}
	after, orig := contents(t, dst), contents(t, before)
	orig[rec(other, tagSubchunk, 0)] = "elsewhere"
	if len(after) != len(orig) {
		t.Errorf("after undo %d keys, want %d", len(after), len(orig))
	}
	for k, v := range orig {
		if !bytes.Equal([]byte(after[k]), []byte(v)) {
			t.Errorf("after undo %x = %q, want %q", k, after[k], v)
		}
	}
}

func TestRefusals(t *testing.T) {
	c := chunk{0, 1, 1}
	src := makeWorld(t, map[string]string{rec(c, tagVersion): "v"})
	dst := makeWorld(t, map[string]string{rec(c, tagVersion): "v", rec(c, tagSubchunk, 0): "newer"})
	for name, line := range map[string]string{
		"fill over a chunk":       "0 1 1 fill",
		"blocks changed":          "0 1 1 replace 000000000000000000000000",
		"chunk not in the source": "0 5 5 fill",
		"replace unpinned":        "0 1 1 replace",
		"repair unpinned":         "0 1 1 repair",
	} {
		list, err := readList(strings.NewReader(line))
		if err != nil {
			t.Fatal(err)
		}
		s, err := openWorld(src)
		if err != nil {
			t.Fatal(err)
		}
		d, err := openWorld(dst)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := build(s, d, list); err == nil {
			t.Errorf("%s: not refused", name)
		}
		s.close()
		d.close()
	}
}
