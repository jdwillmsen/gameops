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

// fingerprint covers what a player can change: blocks and block entities.
func fingerprint(c chunk, r records) string {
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
	owner  map[string]chunk // actor storage key -> chunk whose digest lists it
	unique map[int64]string // UniqueID -> storage key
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
	idx := actorIndex{owner: map[string]chunk{}, unique: map[int64]string{}}
	err := w.each(func(k, v []byte) error {
		if c, ok := parseDigestKey(k); ok {
			for i := 0; i+8 <= len(v); i += 8 {
				idx.owner[string(v[i:i+8])] = c
			}
		} else if bytes.HasPrefix(k, []byte(actorPrefix)) {
			id, ok, err := uniqueID(v)
			if err != nil {
				return fmt.Errorf("actor %x: %w", k, err)
			}
			if ok {
				idx.unique[id] = string(k[len(actorPrefix):])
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
		case e.Want != "" && e.Want != fingerprint(c, d):
			problems = append(problems, fmt.Sprintf("%v: the target changed since it was reviewed", c))
		}
		if e.Mode == modeReplace {
			v, err := dst.get(c.digestKey())
			if err != nil {
				return p, err
			}
			for _, id := range splitIDs(v) {
				dropped[id] = true
			}
		}
	}
	if len(problems) > 0 {
		return p, fmt.Errorf("refusing, %d chunks do not match the list:\n%s", len(problems), strings.Join(problems, "\n"))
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
		var ids []string
		if e.Mode != modeReplace {
			ids = splitIDs(oldDigest)
			p.Report["actors already in the chunk, kept"] += len(ids)
		}
		incoming := map[string]bool{}
		for _, id := range splitIDs(srcDigest) {
			incoming[id] = true
			if slices.Contains(ids, id) {
				// Listed by the target already; bring back its record only if lost.
				cur, err := dst.get([]byte(actorPrefix + id))
				if err != nil {
					return p, err
				}
				if cur != nil {
					continue
				}
			} else if owner, ok := idx.owner[id]; ok && owner != c && !dropped[id] {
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
			switch {
			case cur != nil && e.Mode != modeReplace:
				// Stored but unlisted: relink it as it is now.
				p.Report["actors relinked"]++
			case hasUID && idx.unique[uid] != "" && idx.unique[uid] != id && !dropped[idx.unique[uid]]:
				p.Report["actors skipped: UniqueID in use"]++
				continue
			case cur == nil || !bytes.Equal(cur, v):
				p.Ops = append(p.Ops, newOp([]byte(actorPrefix+id), cur, v))
				p.Report["actors written"]++
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
			idx.owner[id] = c
		}
		if e.Mode == modeReplace {
			for _, id := range splitIDs(oldDigest) {
				if incoming[id] {
					continue
				}
				cur, err := dst.get([]byte(actorPrefix + id))
				if err != nil {
					return p, err
				}
				if cur != nil {
					p.Ops = append(p.Ops, newOp([]byte(actorPrefix+id), cur, nil))
					p.Report["actors removed with a replaced chunk"]++
				}
			}
		}
		newDigest := []byte(strings.Join(ids, ""))
		if len(ids) == 0 && oldDigest == nil {
			newDigest = nil
		}
		if (newDigest == nil) != (oldDigest == nil) || !bytes.Equal(newDigest, oldDigest) {
			p.Ops = append(p.Ops, newOp(key, oldDigest, newDigest))
			p.Report["actor digests written"]++
		}
	}
	return p, nil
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
	if err := gob.NewEncoder(f).Encode(p); err != nil {
		f.Close()
		return err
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
