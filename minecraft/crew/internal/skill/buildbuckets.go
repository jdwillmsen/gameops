package skill

import "sync"

// buckets is what the last step of a build saw on its unit: own is the empty
// ones that were the unit's, and all every bucket it held, full ones with them.
type buckets struct{ own, all int }

// lastBuckets carries that from one build of a unit to its next, under the
// scaffold record they share (*scaffold.Journal to buckets). It goes with the
// process, after which every empty bucket carried is taken for the unit's own:
// one kept is better than one of the unit's put in a chest.
var lastBuckets sync.Map

// countOwn says how many of the empty buckets carried are the unit's own.
func (b *Build) countOwn() int {
	s := b.self()
	empty := count(s, "bucket")
	v, ok := lastBuckets.Load(b.journal)
	if !ok {
		return empty
	}
	// Buckets gained since are the unit's. Of those gone, none is taken to
	// have been one of its own.
	last := v.(buckets)
	return min(empty, last.own+max(0, empty+count(s, "water_bucket")-last.all))
}

func (b *Build) noteBuckets() {
	if b.journal == nil || b.stage == bsPlan || !b.survival() {
		return
	}
	s := b.self()
	lastBuckets.Store(b.journal, buckets{b.ownEmpties, count(s, "bucket") + count(s, "water_bucket")})
}
