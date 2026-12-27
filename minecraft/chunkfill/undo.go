package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/df-mc/goleveldb/leveldb"
)

// undoneMark records, beside the database, that a plan's undo has run. The
// server ignores the file, and a copy or rollback of the world carries it along.
func undoneMark(dir string, p plan) string {
	h := sha256.New()
	for _, o := range p.Ops {
		fmt.Fprintf(h, "%x %t %d %t %d\n", o.Key, o.HadOld, len(o.Old), o.HasNew, len(o.New))
		h.Write(o.Old)
		h.Write(o.New)
	}
	return filepath.Join(dir, "chunkfill-undone-"+hex.EncodeToString(h.Sum(nil)[:12]))
}

// undo puts the listed chunks' records back as they were before the plan,
// whatever the server has done inside them since. Actors are not forced back:
// no protected entity is deleted, none is listed by two chunks, none is listed
// without a record, and what is left alone is reported.
func undo(dir string, p plan, stopped bool) (string, map[string]int, error) {
	report := map[string]int{}
	if err := requireStopped(dir, stopped); err != nil {
		return "", nil, err
	}
	// A second run would take a mob that died since the first for one the
	// restore removed, and revive it.
	mark := undoneMark(dir, p)
	if _, err := os.Stat(mark); err == nil {
		return "", nil, fmt.Errorf("this plan was already undone; if that log was deleted before the server read it, remove %s", mark)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", nil, err
	}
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
	restored := map[string]op{}
	for _, o := range p.Ops {
		if bytes.HasPrefix(o.Key, []byte(actorPrefix)) {
			restored[string(o.Key[len(actorPrefix):])] = o
		}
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
	nowList, beforeList := map[chunk][]string{}, map[chunk][]string{}
	records := map[string][]byte{}
	read := func(id string) error {
		if _, ok := records[id]; ok {
			return nil
		}
		v, err := w.get([]byte(actorPrefix + id))
		records[id] = v
		return err
	}
	for _, e := range p.Entries {
		c := e.Chunk
		v, err := w.get(c.digestKey())
		if err != nil {
			return "", nil, err
		}
		nowList[c], beforeList[c] = splitIDs(v), splitIDs(before[string(c.digestKey())])
		for _, id := range slices.Concat(nowList[c], beforeList[c]) {
			if err := read(id); err != nil {
				return "", nil, err
			}
		}
	}
	for id := range restored {
		if err := read(id); err != nil {
			return "", nil, err
		}
	}
	elsewhere := map[string]bool{}
	for id, owners := range idx.owner {
		if slices.ContainsFunc(owners, func(c chunk) bool { return !listed[c] }) {
			elsewhere[id] = true
		}
	}
	// ours is a record the restore added and nothing has touched since.
	ours := func(id string) bool {
		o, ok := restored[id]
		return ok && o.Old == nil && same(records[id], o.New)
	}
	existed := map[string]bool{}
	for _, ids := range beforeList {
		for _, id := range ids {
			existed[id] = true
		}
	}
	// afterList is what the plan itself left each chunk listing.
	afterList := maps.Clone(beforeList)
	for _, o := range p.Ops {
		if c, ok := parseDigestKey(o.Key); ok {
			afterList[c] = splitIDs(o.New)
		}
	}
	// A protected entity stays in the chunk it is in now, and so does a mob from
	// before the plan that has since walked into it.
	place := map[string]chunk{}
	for _, e := range p.Entries {
		c := e.Chunk
		for _, id := range nowList[c] {
			walked := existed[id] && !slices.Contains(afterList[c], id)
			if v := records[id]; v != nil && (protected(v) || walked) && !ours(id) && !elsewhere[id] {
				if _, taken := place[id]; !taken {
					place[id] = c
					if protected(v) && !slices.Contains(beforeList[c], id) {
						report["protected entities left where they are"]++
					}
				}
			}
		}
	}
	for _, e := range p.Entries {
		c := e.Chunk
		for _, id := range beforeList[c] {
			if _, taken := place[id]; taken {
				continue
			}
			o, planned := restored[id]
			switch {
			case elsewhere[id]:
				report["actors left in the chunk they moved to"]++
			case records[id] == nil && (!planned || o.New != nil):
				report["actors gone since, not brought back"]++
			default:
				place[id] = c
			}
		}
	}
	current := map[string]bool{}
	for _, ids := range nowList {
		for _, id := range ids {
			current[id] = true
		}
	}
	// removes reports a record this undo deletes.
	removes := func(id string) bool {
		if _, ok := place[id]; ok || records[id] == nil || elsewhere[id] {
			return false
		}
		o, planned := restored[id]
		return ours(id) || !protected(records[id]) && (current[id] || planned && o.Old == nil)
	}
	// A record the restore removed must not come back beside another actor that
	// has since taken its UniqueID.
	for id, o := range restored {
		if _, ok := place[id]; !ok || o.Old == nil || records[id] != nil {
			continue
		}
		uid, ok, err := uniqueID(o.Old)
		if err != nil {
			return "", nil, err
		}
		if ok && slices.ContainsFunc(idx.unique[uid], func(x string) bool {
			other, planned := restored[x]
			// One going back to its own earlier value makes no new pair.
			reverts := planned && other.Old != nil && same(records[x], other.New)
			return x != id && !removes(x) && !reverts
		}) {
			delete(place, id)
			report["actors not brought back: UniqueID in use"]++
		}
	}
	for _, e := range p.Entries {
		c := e.Chunk
		var ids []string
		for _, id := range slices.Concat(beforeList[c], nowList[c]) {
			if at, ok := place[id]; ok && at == c && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		// Records the chunk has gained since have no earlier value.
		for _, k := range sortedKeys(now[c]) {
			if before[k] == nil {
				if err := set([]byte(k), nil); err != nil {
					return "", nil, err
				}
			}
		}
		key := c.digestKey()
		var digest []byte
		if len(ids) > 0 || before[string(key)] != nil {
			digest = []byte(strings.Join(ids, ""))
		}
		if err := set(key, digest); err != nil {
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
	for id, v := range records {
		o, planned := restored[id]
		key := []byte(actorPrefix + id)
		if _, ok := place[id]; ok {
			// Put back what the restore removed, or overwrote and nothing changed.
			if planned && o.Old != nil && (v == nil || same(v, o.New)) {
				if err := set(key, o.Old); err != nil {
					return "", nil, err
				}
			}
			continue
		}
		if removes(id) {
			if err := set(key, nil); err != nil {
				return "", nil, err
			}
		}
	}
	if batch.Len() == 0 {
		return "", report, nil
	}
	// Marked first: a mark without a log only asks the operator to look.
	if err := os.WriteFile(mark, nil, 0o644); err != nil {
		return "", nil, err
	}
	path, err := appendLog(dir, &batch)
	if path == "" {
		err = errors.Join(err, os.Remove(mark))
	}
	return path, report, err
}
