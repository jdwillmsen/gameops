package main

import (
	"bytes"
	"fmt"
	"maps"
	"slices"

	"github.com/df-mc/goleveldb/leveldb"
)

func same(a, b []byte) bool { return (a == nil) == (b == nil) && bytes.Equal(a, b) }

// apply writes the plan, only if every key is still as the plan found it.
func apply(dir string, p plan) (string, error) {
	w, err := openWorld(dir)
	if err != nil {
		return "", err
	}
	var batch leveldb.Batch
	for _, o := range p.Ops {
		cur, err := w.get(o.Key)
		if err != nil {
			w.close()
			return "", err
		}
		if !same(cur, o.Old) {
			w.close()
			return "", fmt.Errorf("key %x changed since the plan was made; make a new plan", o.Key)
		}
		if o.New == nil {
			batch.Delete(o.Key)
		} else {
			batch.Put(o.Key, o.New)
		}
	}
	w.close()
	return appendLog(dir, &batch)
}

// undo puts the listed chunks back as they were before the plan, whatever the
// server has done inside them since. Nothing outside those chunks is touched.
func undo(dir string, p plan) (string, map[string]int, error) {
	report := map[string]int{}
	w, err := openWorld(dir)
	if err != nil {
		return "", nil, err
	}
	defer w.close()
	listed := map[chunk]bool{}
	for _, e := range p.Entries {
		listed[e.Chunk] = true
	}
	before := map[string][]byte{}
	for _, r := range p.Before {
		before[string(r.Key)] = r.Value
	}
	var batch leveldb.Batch
	set := func(k []byte, v []byte) error {
		cur, err := w.get(k)
		if err != nil || same(cur, v) {
			return err
		}
		if v == nil {
			batch.Delete(k)
			report["keys removed"]++
		} else {
			batch.Put(k, v)
			report["keys put back"]++
		}
		return nil
	}
	now, err := load(w, listed)
	if err != nil {
		return "", nil, err
	}
	idx, err := indexActors(w)
	if err != nil {
		return "", nil, err
	}
	for _, e := range p.Entries {
		c := e.Chunk
		// Records the chunk has gained since have no earlier value.
		for _, k := range sortedKeys(now[c]) {
			if before[k] == nil {
				if err := set([]byte(k), nil); err != nil {
					return "", nil, err
				}
			}
		}
		key := c.digestKey()
		cur, err := w.get(key)
		if err != nil {
			return "", nil, err
		}
		keep := splitIDs(before[string(key)])
		for _, id := range splitIDs(cur) {
			if !slices.Contains(keep, id) && idx.owner[id] == c {
				if err := set([]byte(actorPrefix+id), nil); err != nil {
					return "", nil, err
				}
			}
		}
		if err := set(key, before[string(key)]); err != nil {
			return "", nil, err
		}
	}
	for _, r := range p.Before {
		if _, digest := parseDigestKey(r.Key); !digest {
			if err := set(r.Key, r.Value); err != nil {
				return "", nil, err
			}
		}
	}
	for _, o := range p.Ops {
		if !bytes.HasPrefix(o.Key, []byte(actorPrefix)) {
			continue
		}
		// An added actor that has since walked elsewhere keeps its record.
		owner, ok := idx.owner[string(o.Key[len(actorPrefix):])]
		if o.Old == nil && ok && !listed[owner] {
			report["actors left in the chunk they moved to"]++
			continue
		}
		if err := set(o.Key, o.Old); err != nil {
			return "", nil, err
		}
	}
	if batch.Len() == 0 {
		return "", report, nil
	}
	path, err := appendLog(dir, &batch)
	return path, report, err
}

type difference struct{ Planned, Unplanned, Wrong int }

// verify compares every key and value of the world before and after.
func verify(beforeDir, afterDir string, p plan) (difference, []string, error) {
	var d difference
	var notes []string
	a, err := openWorld(beforeDir)
	if err != nil {
		return d, nil, err
	}
	defer a.close()
	b, err := openWorld(afterDir)
	if err != nil {
		return d, nil, err
	}
	defer b.close()
	want := map[string]op{}
	for _, o := range p.Ops {
		want[string(o.Key)] = o
	}
	seen := map[string]bool{}
	ca, cb := a.cursor(), b.cursor()
	oa, ob := ca.next(), cb.next()
	for oa || ob {
		order := 0
		switch {
		case !oa:
			order = 1
		case !ob:
			order = -1
		default:
			order = bytes.Compare(ca.key, cb.key)
		}
		var key, va, vb []byte
		if order <= 0 {
			key, va = ca.key, append([]byte{}, ca.value...)
		}
		if order >= 0 {
			key, vb = cb.key, append([]byte{}, cb.value...)
		}
		if o, ok := want[string(key)]; ok {
			seen[string(key)] = true
			if same(va, o.Old) && same(vb, o.New) {
				d.Planned++
			} else {
				d.Wrong++
				notes = append(notes, fmt.Sprintf("planned key %x is not as planned", key))
			}
		} else if !same(va, vb) {
			d.Unplanned++
			notes = append(notes, fmt.Sprintf("unplanned change to %x", key))
		}
		if order <= 0 {
			oa = ca.next()
		}
		if order >= 0 {
			ob = cb.next()
		}
	}
	for k, o := range want {
		if !seen[k] && (o.Old != nil || o.New != nil) {
			d.Wrong++
			notes = append(notes, fmt.Sprintf("planned key %x is in neither world", k))
		}
	}
	if err := ca.done(); err != nil {
		return d, nil, err
	}
	return d, notes, cb.done()
}

type comparison struct{ Identical, SameBlocks, Differ, Absent int }

// compare reports how the listed chunks of two worlds differ.
func compare(srcDir, dstDir string, list []entry) (n comparison, err error) {
	src, err := openWorld(srcDir)
	if err != nil {
		return
	}
	defer src.close()
	dst, err := openWorld(dstDir)
	if err != nil {
		return
	}
	defer dst.close()
	want := map[chunk]bool{}
	for _, e := range list {
		want[e.Chunk] = true
	}
	s, err := load(src, want)
	if err != nil {
		return
	}
	d, err := load(dst, want)
	if err != nil {
		return
	}
	for c := range want {
		switch {
		case len(d[c]) == 0:
			n.Absent++
		case maps.EqualFunc(s[c], d[c], bytes.Equal):
			n.Identical++
		case fingerprint(c, s[c]) == fingerprint(c, d[c]):
			n.SameBlocks++
		default:
			n.Differ++
		}
	}
	return
}
