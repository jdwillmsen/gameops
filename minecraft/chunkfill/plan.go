package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/sandertv/gophertunnel/minecraft/nbt"
)

// Modes say what the target is expected to hold for a listed chunk.
const (
	modeFill    = "fill"    // no terrain in the target: put the source's chunk back
	modeRepair  = "repair"  // damaged in the target: source records, both actor lists
	modeReplace = "replace" // whole in the target: source records and actors instead
)

type entry struct {
	Chunk chunk
	Mode  string
	// Want pins the target's blocks as reviewed; empty skips the check.
	Want string
}

func readList(r io.Reader) ([]entry, error) {
	var out []entry
	seen := map[chunk]bool{}
	s := bufio.NewScanner(r)
	for line := 1; s.Scan(); line++ {
		f := strings.Fields(s.Text())
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		if len(f) != 4 && len(f) != 5 {
			return nil, fmt.Errorf("list line %d: want \"dim x z mode [fingerprint]\"", line)
		}
		var v [3]int32
		for i := range v {
			n, err := strconv.ParseInt(f[i], 10, 32)
			if err != nil {
				return nil, fmt.Errorf("list line %d: %w", line, err)
			}
			v[i] = int32(n)
		}
		e := entry{Chunk: chunk{v[0], v[1], v[2]}, Mode: f[3]}
		if len(f) == 5 {
			e.Want = f[4]
		}
		if e.Mode != modeFill && e.Mode != modeRepair && e.Mode != modeReplace {
			return nil, fmt.Errorf("list line %d: unknown mode %q", line, e.Mode)
		}
		if seen[e.Chunk] {
			return nil, fmt.Errorf("list line %d: chunk listed twice", line)
		}
		seen[e.Chunk] = true
		out = append(out, e)
	}
	return out, s.Err()
}

type records map[string][]byte

// load collects the per-chunk records of the wanted chunks in one pass.
func load(w *world, want map[chunk]bool) (map[chunk]records, error) {
	out := map[chunk]records{}
	err := w.each(func(k, v []byte) error {
		c, ok := parseChunkKey(k)
		if !ok || !want[c] {
			return nil
		}
		if out[c] == nil {
			out[c] = records{}
		}
		out[c][string(k)] = bytes.Clone(v)
		return nil
	})
	return out, err
}

func (r records) has(c chunk, tags ...byte) bool {
	for k := range r {
		if slices.Contains(tags, c.tag([]byte(k))) {
			return true
		}
	}
	return false
}

// fingerprint covers blocks, block entities and whatever else is passed in.
func fingerprint(c chunk, r records, actors ...string) string {
	var keys []string
	for k := range r {
		if t := c.tag([]byte(k)); t == tagSubchunk || t == tagBlockEntity {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	h := sha256.New()
	for _, k := range keys {
		fmt.Fprintf(h, "%x %d\n", k, len(r[k]))
		h.Write(r[k])
	}
	for _, a := range actors {
		io.WriteString(h, a)
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

// op is one key's change. A nil Old or New means the key is absent.
type op struct {
	Key      []byte
	Old, New []byte
	// gob cannot tell an empty value from an absent one.
	HadOld, HasNew bool
}

type kv struct{ Key, Value []byte }

type plan struct {
	Entries []entry
	Ops     []op
	// Before holds every record and actor digest of the listed chunks as the
	// target had them, which is what undo returns them to.
	Before []kv
	Report map[string]int
}

type actorIndex struct {
	owner  map[string][]chunk // actor storage key -> chunks whose digests list it
	unique map[int64][]string // UniqueID -> storage keys
}

func uniqueID(v []byte) (int64, bool, error) {
	var m map[string]any
	if err := nbt.NewDecoderWithEncoding(bytes.NewReader(v), nbt.LittleEndian).Decode(&m); err != nil {
		return 0, false, err
	}
	id, ok := m["UniqueID"].(int64)
	return id, ok, nil
}

func parseDigestKey(k []byte) (chunk, bool) {
	var c chunk
	if len(k) != 12 && len(k) != 16 || string(k[:4]) != "digp" {
		return c, false
	}
	c.X = int32(binary.LittleEndian.Uint32(k[4:]))
	c.Z = int32(binary.LittleEndian.Uint32(k[8:]))
	if len(k) == 16 {
		c.Dim = int32(binary.LittleEndian.Uint32(k[12:]))
	}
	return c, true
}

const actorPrefix = "actorprefix"

func indexActors(w *world) (actorIndex, error) {
	idx := actorIndex{owner: map[string][]chunk{}, unique: map[int64][]string{}}
	err := w.each(func(k, v []byte) error {
		if c, ok := parseDigestKey(k); ok {
			for i := 0; i+8 <= len(v); i += 8 {
				id := string(v[i : i+8])
				idx.owner[id] = append(idx.owner[id], c)
			}
		} else if bytes.HasPrefix(k, []byte(actorPrefix)) {
			id, ok, err := uniqueID(v)
			if err != nil {
				return fmt.Errorf("actor %x: %w", k, err)
			}
			if ok {
				idx.unique[id] = append(idx.unique[id], string(k[len(actorPrefix):]))
			}
		}
		return nil
	})
	return idx, err
}

func splitIDs(v []byte) (out []string) {
	for i := 0; i+8 <= len(v); i += 8 {
		out = append(out, string(v[i:i+8]))
	}
	return
}

func checkMeta(src, dst *world, chunks map[chunk]records) error {
	v, err := dst.get([]byte("LevelChunkMetaDataDictionary"))
	if err != nil {
		return err
	}
	if len(v) < 4 {
		return errors.New("target has no chunk metadata dictionary")
	}
	known := map[uint64]bool{}
	r := bytes.NewReader(v[4:])
	for range binary.LittleEndian.Uint32(v) {
		var h uint64
		if err := binary.Read(r, binary.LittleEndian, &h); err != nil {
			return err
		}
		var m map[string]any
		if err := nbt.NewDecoderWithEncoding(r, nbt.LittleEndian).Decode(&m); err != nil {
			return err
		}
		known[h] = true
	}
	for c, rec := range chunks {
		if h := rec[string(append(c.prefix(), tagMetaHash))]; len(h) == 8 && !known[binary.LittleEndian.Uint64(h)] {
			return fmt.Errorf("chunk %v needs a metadata dictionary entry the target lacks; this tool does not merge dictionaries", c)
		}
	}
	return nil
}

func newOp(key, old, new []byte) op {
	return op{Key: key, Old: old, New: new, HadOld: old != nil, HasNew: new != nil}
}

// build computes the changes that make each listed chunk what the source holds.
func build(src, dst *world, list []entry) (plan, error) {
	p := plan{Entries: list, Report: map[string]int{}}
	want := map[chunk]bool{}
	for _, e := range list {
		want[e.Chunk] = true
	}
	have, err := load(dst, want)
	if err != nil {
		return p, err
	}
	from, err := load(src, want)
	if err != nil {
		return p, err
	}
	if err := checkMeta(src, dst, from); err != nil {
		return p, err
	}
	idx, err := indexActors(dst)
	if err != nil {
		return p, err
	}
	var problems []string
	listed := map[chunk]bool{}
	for c := range want {
		listed[c] = true
	}
	// Actors a chunk outside the plan lists stay where they are.
	elsewhere := map[string]bool{}
	for id, owners := range idx.owner {
		if slices.ContainsFunc(owners, func(c chunk) bool { return !listed[c] }) {
			elsewhere[id] = true
		}
	}
	// Actors leaving replaced chunks free their storage keys and UniqueIDs.
	dropped := map[string]bool{}
	for _, e := range list {
		c, s, d := e.Chunk, from[e.Chunk], have[e.Chunk]
		exists := d.has(c, tagVersion, tagLegacyVersion) || d.has(c, tagSubchunk)
		switch {
		case len(s) == 0, e.Mode != modeFill && !s.has(c, tagVersion, tagLegacyVersion):
			// fill also carries the source's part-generated chunks: block
			// entities a neighbour placed before the terrain existed.
			problems = append(problems, fmt.Sprintf("%v: the source has no such chunk", c))
		case e.Mode == modeFill && exists:
			problems = append(problems, fmt.Sprintf("%v: fill, but the target already has this chunk", c))
		case e.Mode != modeFill && !exists:
			problems = append(problems, fmt.Sprintf("%v: %s, but the target has no such chunk", c, e.Mode))
		case e.Mode != modeFill && e.Want == "":
			problems = append(problems, fmt.Sprintf("%v: %s needs the fingerprint of the reviewed target", c, e.Mode))
		case e.Want != "":
			got, err := pin(dst, c, d)
			if err != nil {
				return p, err
			}
			if got != e.Want {
				problems = append(problems, fmt.Sprintf("%v: the target changed since it was reviewed", c))
			}
		}
		if e.Mode == modeReplace {
			v, err := dst.get(c.digestKey())
			if err != nil {
				return p, err
			}
			for _, id := range splitIDs(v) {
				if !elsewhere[id] {
					dropped[id] = true
				}
			}
		}
	}
	if len(problems) > 0 {
		return p, refusal(problems)
	}
	// listedAfter holds every actor some listed chunk lists once applied.
	listedAfter := map[string]bool{}
	// A carrying mob of a replaced chunk stays in it, with its record.
	stays := map[chunk][]string{}
	for _, e := range list {
		if e.Mode != modeReplace {
			continue
		}
		v, err := dst.get(e.Chunk.digestKey())
		if err != nil {
			return p, err
		}
		for _, id := range splitIDs(v) {
			cur, err := dst.get([]byte(actorPrefix + id))
			if err != nil {
				return p, err
			}
			if cur != nil && classify(cur) == classCarrying && !elsewhere[id] && !listedAfter[id] {
				listedAfter[id] = true
				// It stays, so its UniqueID is still taken.
				delete(dropped, id)
				stays[e.Chunk] = append(stays[e.Chunk], id)
				p.Report["mobs carrying items, kept"]++
			}
		}
	}
	// A fill or repair keeps the record the target holds under a key the source
	// lists, so its UniqueID stays taken although a replaced chunk lets it go.
	kept := map[string]bool{}
	for _, e := range list {
		if e.Mode == modeReplace {
			continue
		}
		v, err := src.get(e.Chunk.digestKey())
		if err != nil {
			return p, err
		}
		for _, id := range splitIDs(v) {
			kept[id] = true
		}
	}
	for _, e := range list {
		c, s, d := e.Chunk, from[e.Chunk], have[e.Chunk]
		for _, k := range sortedKeys(s) {
			if old := d[k]; old == nil || !bytes.Equal(old, s[k]) {
				p.Ops = append(p.Ops, newOp([]byte(k), old, s[k]))
				p.Report["chunk records written"]++
			}
		}
		for _, k := range sortedKeys(d) {
			if s[k] == nil {
				p.Ops = append(p.Ops, newOp([]byte(k), d[k], nil))
				p.Report["chunk records removed"]++
			}
		}
		p.Report["chunks "+e.Mode]++
		for _, k := range sortedKeys(d) {
			p.Before = append(p.Before, kv{[]byte(k), d[k]})
		}

		key := c.digestKey()
		oldDigest, err := dst.get(key)
		if err != nil {
			return p, err
		}
		if oldDigest != nil {
			p.Before = append(p.Before, kv{key, oldDigest})
		}
		srcDigest, err := src.get(key)
		if err != nil {
			return p, err
		}
		ids := stays[c]
		if e.Mode != modeReplace {
			ids = splitIDs(oldDigest)
			p.Report["actors already in the chunk, kept"] += len(ids)
		}
		incoming := map[string]bool{}
		for _, id := range splitIDs(srcDigest) {
			incoming[id] = true
			if listedAfter[id] {
				continue
			}
			if slices.Contains(ids, id) {
				// Listed by the target already; bring back its record only if lost.
				cur, err := dst.get([]byte(actorPrefix + id))
				if err != nil {
					return p, err
				}
				if cur != nil {
					continue
				}
			} else if !dropped[id] && slices.ContainsFunc(idx.owner[id], func(o chunk) bool { return o != c }) {
				p.Report["actors skipped: now in another chunk"]++
				continue
			}
			v, err := src.get([]byte(actorPrefix + id))
			if err != nil {
				return p, err
			}
			if v == nil {
				p.Report["actors skipped: source record missing"]++
				continue
			}
			cur, err := dst.get([]byte(actorPrefix + id))
			if err != nil {
				return p, err
			}
			uid, hasUID, err := uniqueID(v)
			if err != nil {
				return p, err
			}
			// The protection check below reads only listed actors, so a record no
			// chunk lists is judged here before the source's replaces it.
			unlisted := false
			if _, ok := idx.owner[id]; !ok && cur != nil && e.Mode == modeReplace && !bytes.Equal(cur, v) {
				switch classify(cur) {
				case classOwned:
					problems = append(problems, fmt.Sprintf("%v: replacing it would overwrite %s", c, describe(cur)))
					continue
				case classCarrying:
					unlisted = true
				}
			}
			switch {
			case cur != nil && (e.Mode != modeReplace || unlisted):
				// Stored but unlisted: relink it as it is now.
				p.Report["actors relinked"]++
			case hasUID && slices.ContainsFunc(idx.unique[uid], func(o string) bool { return o != id && (!dropped[o] || kept[o]) }):
				p.Report["actors skipped: UniqueID in use"]++
				continue
			case cur == nil || !bytes.Equal(cur, v):
				p.Ops = append(p.Ops, newOp([]byte(actorPrefix+id), cur, v))
				p.Report["actors written"]++
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
			idx.owner[id] = append(idx.owner[id], c)
		}
		newDigest := []byte(strings.Join(ids, ""))
		if len(ids) == 0 && oldDigest == nil {
			newDigest = nil
		}
		if (newDigest == nil) != (oldDigest == nil) || !bytes.Equal(newDigest, oldDigest) {
			p.Ops = append(p.Ops, newOp(key, oldDigest, newDigest))
			p.Report["actor digests written"]++
		}
		for _, id := range ids {
			listedAfter[id] = true
		}
	}
	// Only now is it known which actors of the replaced chunks no chunk lists:
	// one that moved between two of them must keep its record.
	written := map[string][]byte{}
	for _, o := range p.Ops {
		if bytes.HasPrefix(o.Key, []byte(actorPrefix)) {
			written[string(o.Key[len(actorPrefix):])] = o.New
		}
	}
	for _, e := range list {
		if e.Mode != modeReplace {
			continue
		}
		v, err := dst.get(e.Chunk.digestKey())
		if err != nil {
			return p, err
		}
		for _, id := range splitIDs(v) {
			cur, err := dst.get([]byte(actorPrefix + id))
			if err != nil {
				return p, err
			}
			if cur == nil || elsewhere[id] {
				continue
			}
			_, changed := written[id]
			if classify(cur) == classOwned && (!listedAfter[id] || changed) {
				problems = append(problems, fmt.Sprintf("%v: replacing it would remove or overwrite %s", e.Chunk, describe(cur)))
			}
			if !listedAfter[id] {
				listedAfter[id] = true
				p.Ops = append(p.Ops, newOp([]byte(actorPrefix+id), cur, nil))
				p.Report["actors removed with a replaced chunk"]++
			}
		}
	}
	if len(problems) > 0 {
		return plan{}, refusal(problems)
	}
	return p, nil
}

func refusal(problems []string) error {
	return fmt.Errorf("refusing %d chunk problems:\n%s", len(problems), strings.Join(problems, "\n"))
}

func describe(v []byte) string {
	var m map[string]any
	if err := nbt.NewDecoderWithEncoding(bytes.NewReader(v), nbt.LittleEndian).Decode(&m); err != nil {
		return "an unreadable entity"
	}
	id, _ := m["identifier"].(string)
	return "a protected entity (" + id + ")"
}

func sortedKeys(r records) []string {
	out := make([]string, 0, len(r))
	for k := range r {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func writePlan(path string, p plan) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return savePlan(f, p)
}

type planFile interface {
	io.WriteCloser
	Sync() error
}

func savePlan(f planFile, p plan) error {
	if err := gob.NewEncoder(f).Encode(p); err != nil {
		return errors.Join(err, f.Close())
	}
	return errors.Join(f.Sync(), f.Close())
}

func readPlan(path string) (plan, error) {
	var p plan
	f, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	if err := gob.NewDecoder(f).Decode(&p); err != nil {
		return p, err
	}
	for i := range p.Before {
		if p.Before[i].Value == nil {
			p.Before[i].Value = []byte{}
		}
	}
	for i := range p.Ops {
		o := &p.Ops[i]
		if o.HadOld && o.Old == nil {
			o.Old = []byte{}
		}
		if o.HasNew && o.New == nil {
			o.New = []byte{}
		}
	}
	return p, nil
}
