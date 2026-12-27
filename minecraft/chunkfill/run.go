package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"

	"github.com/df-mc/goleveldb/leveldb"
)

func same(a, b []byte) bool { return (a == nil) == (b == nil) && bytes.Equal(a, b) }

// apply writes the plan, only if every key is still as the plan found it.
func apply(dir string, p plan, stopped bool) (string, error) {
	if err := requireStopped(dir, stopped); err != nil {
		return "", err
	}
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
	path, err := appendLog(dir, &batch)
	if path != "" {
		// A new apply may be undone again.
		if e := os.Remove(undoneMark(dir, p)); !errors.Is(e, fs.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	return path, err
}

type difference struct{ Planned, Unplanned, Wrong, Dangling int }

// dangling returns the actors a world lists without holding their record.
func dangling(w *world) (map[string]bool, error) {
	listed, held := map[string]bool{}, map[string]bool{}
	err := w.each(func(k, v []byte) error {
		if _, ok := parseDigestKey(k); ok {
			for _, id := range splitIDs(v) {
				listed[id] = true
			}
		} else if bytes.HasPrefix(k, []byte(actorPrefix)) {
			held[string(k[len(actorPrefix):])] = true
		}
		return nil
	})
	for id := range held {
		delete(listed, id)
	}
	return listed, err
}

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
	if err := errors.Join(ca.done(), cb.done()); err != nil {
		return d, nil, err
	}
	// Only those the change left behind: some worlds already hold a few.
	was, err := dangling(a)
	if err != nil {
		return d, nil, err
	}
	is, err := dangling(b)
	if err != nil {
		return d, nil, err
	}
	for id := range is {
		if !was[id] {
			d.Dangling++
			notes = append(notes, fmt.Sprintf("actor %x is listed without a record", id))
		}
	}
	return d, notes, nil
}

// chunkActors returns the record of every actor the chunk lists, by storage key.
func chunkActors(w *world, c chunk) (records, error) {
	v, err := w.get(c.digestKey())
	if err != nil {
		return nil, err
	}
	out := records{}
	for _, id := range splitIDs(v) {
		if out[id], err = w.get([]byte(actorPrefix + id)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ActorsOnly is kept apart from SameBlocks so that mobs, which differ all the
// time, cannot hide a biome or version that differs.
type comparison struct{ Identical, ActorsOnly, SameBlocks, Differ, Absent int }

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
		var sa, da records
		if sa, err = chunkActors(src, c); err != nil {
			return
		}
		if da, err = chunkActors(dst, c); err != nil {
			return
		}
		switch {
		case len(d[c]) == 0:
			n.Absent++
		case maps.EqualFunc(s[c], d[c], bytes.Equal) && maps.EqualFunc(sa, da, bytes.Equal):
			n.Identical++
		case maps.EqualFunc(s[c], d[c], bytes.Equal):
			n.ActorsOnly++
		case fingerprint(c, s[c]) == fingerprint(c, d[c]):
			n.SameBlocks++
		default:
			n.Differ++
		}
	}
	return
}
