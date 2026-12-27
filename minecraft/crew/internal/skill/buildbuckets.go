package skill

import (
	"slices"
	"sync"
)

// bucketStack is one stack of empty buckets, by the number the server gives it.
type bucketStack struct {
	slot, count int
	id          int32
}

// buckets is what the last step of a build saw on its unit: its empty stacks,
// and how many of the buckets in them a build had emptied.
type buckets struct {
	owed   int
	stacks []bucketStack
}

// lastBuckets carries that from one build of a unit to its next, under the
// scaffold record they share (*scaffold.Journal to buckets). It goes with the
// process, after which every empty bucket carried is taken for the unit's own:
// one kept is better than one of the unit's put in a chest.
var lastBuckets sync.Map

func (b *Build) bucketStacks() []bucketStack {
	var out []bucketStack
	for _, it := range b.self().Inventory {
		if it.Name == "bucket" && it.Count > 0 {
			out = append(out, bucketStack{it.Slot, it.Count, it.StackNetworkID})
		}
	}
	return out
}

// countOwn says how many of the empty buckets carried are the unit's own. What
// a build emptied is owed only while every stack it saw is still as it was:
// after any change, one of the unit's own may stand where an emptied one did.
func (b *Build) countOwn() int {
	empty := count(b.self(), "bucket")
	v, ok := lastBuckets.Load(b.journal)
	if !ok {
		return empty
	}
	last, now := v.(buckets), b.bucketStacks()
	for _, st := range last.stacks {
		if !slices.Contains(now, st) {
			return empty
		}
	}
	return empty - last.owed
}

func (b *Build) noteBuckets() {
	if b.journal == nil || b.stage == bsPlan || !b.survival() {
		return
	}
	owed := max(0, count(b.self(), "bucket")-b.ownEmpties)
	lastBuckets.Store(b.journal, buckets{owed, b.bucketStacks()})
}
