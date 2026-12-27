package live

import (
	"fmt"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/roster"
)

var playerDimensions = []string{"overworld", "nether", "end"}

func playerRecord(gen int64, dimension string, part, parts int, ids ...string) string {
	items := ""
	for i, id := range ids {
		if i > 0 {
			items += ","
		}
		items += fmt.Sprintf(`{"i":%q,"n":%q,"x":0,"y":64,"z":0}`, id, id)
	}
	return fmt.Sprintf(`{"gen":%d,"kind":"players","dim":%q,"part":%d,"parts":%d,"more":0,"items":[%s]}`, gen, dimension, part, parts, items)
}

func completePlayerSample(l *Layer, gen int64, at time.Time, idsByDimension map[string][]string) {
	for _, dimension := range playerDimensions {
		l.Ingest(raw(gen, at, playerRecord(gen, dimension, 0, 1, idsByDimension[dimension]...)), at)
	}
}

type sightings []string

func (s *sightings) Seen(id, name string, _ time.Time) { *s = append(*s, id+"="+name) }

func TestLayerTellsTheRosterOfEachPlayerInASample(t *testing.T) {
	l := New(10*time.Second, 1000, nil)
	var seen sightings
	l.Roster = &seen
	l.Ingest(raw(1, t0, `{"gen":1,"kind":"players","dim":"overworld","part":0,"parts":1,"more":0,"items":[`+
		`{"i":"-1","n":"Alpha","x":0,"y":64,"z":0},{"i":"2","n":"Beta","x":1,"y":64,"z":1}]}`), t0)
	l.Ingest(raw(2, t0, surfaced), t0)
	if len(seen) != 2 || seen[0] != "-1=Alpha" || seen[1] != "2=Beta" {
		t.Fatalf("roster was told %v", seen)
	}
}

func TestLayerCountsAReconnectInsideTheRosterJoinGap(t *testing.T) {
	l := New(10*time.Second, 1000, nil)
	seen := &roster.Roster{}
	l.Roster = seen
	completePlayerSample(l, 1, t0, map[string][]string{"overworld": {"-1"}})
	completePlayerSample(l, 2, t0.Add(5*time.Second), nil)
	back := t0.Add(6 * time.Second)
	completePlayerSample(l, 3, back, map[string][]string{"overworld": {"-1"}})

	if got := l.LastPlayerJoin(); !got.Equal(back) {
		t.Fatalf("last player join = %v, want %v", got, back)
	}
	if got := seen.LastJoin(); !got.Equal(t0) {
		t.Fatalf("roster join = %v, want original join %v", got, t0)
	}
}

func TestLayerComparesWholePlayerSamplesAcrossDimensions(t *testing.T) {
	l := New(10*time.Second, 1000, nil)
	completePlayerSample(l, 1, t0, map[string][]string{"overworld": {"a"}, "nether": {"b"}})
	completePlayerSample(l, 2, t0.Add(time.Second), map[string][]string{"overworld": {"a"}, "nether": {"b"}})
	completePlayerSample(l, 3, t0.Add(2*time.Second), map[string][]string{"overworld": {"a"}, "nether": {"b"}})
	if got := l.LastPlayerJoin(); !got.Equal(t0) {
		t.Fatalf("unchanged multi-dimension samples last join = %v, want initial sample %v", got, t0)
	}
}

func TestLayerDoesNotCountDimensionChangesAsJoins(t *testing.T) {
	l := New(10*time.Second, 1000, nil)
	completePlayerSample(l, 1, t0, map[string][]string{"overworld": {"a"}})
	completePlayerSample(l, 2, t0.Add(time.Second), map[string][]string{"nether": {"a"}})
	if got := l.LastPlayerJoin(); !got.Equal(t0) {
		t.Fatalf("dimension change changed last join: got %v, want %v", got, t0)
	}
}

func TestLayerIgnoresIncompletePlayerSamples(t *testing.T) {
	l := New(10*time.Second, 1000, nil)
	completePlayerSample(l, 1, t0, map[string][]string{"overworld": {"a"}})
	if got := l.LastPlayerJoin(); !got.Equal(t0) {
		t.Fatalf("initial complete sample join = %v, want %v", got, t0)
	}
	missing := t0.Add(time.Second)
	l.Ingest(raw(10, missing, playerRecord(2, "overworld", 0, 1, "b")), missing)
	l.Ingest(raw(11, missing, playerRecord(2, "nether", 0, 1)), missing)
	if got := l.LastPlayerJoin(); !got.Equal(t0) {
		t.Fatalf("incomplete sample changed last join: got %v, want %v", got, t0)
	}
	completePlayerSample(l, 3, t0.Add(2*time.Second), map[string][]string{"overworld": {"a"}})
	if got := l.LastPlayerJoin(); !got.Equal(t0) {
		t.Fatalf("incomplete sample changed baseline; next complete sample changed last join to %v", got)
	}
}

func TestLayerWaitsForEveryPartOfAPlayerList(t *testing.T) {
	l := New(10*time.Second, 1000, nil)
	completePlayerSample(l, 1, t0, map[string][]string{"overworld": {"a"}})
	at := t0.Add(time.Second)
	l.Ingest(raw(10, at, playerRecord(2, "overworld", 0, 2, "b")), at)
	for _, dimension := range playerDimensions[1:] {
		l.Ingest(raw(11, at, playerRecord(2, dimension, 0, 1)), at)
	}
	if got := l.LastPlayerJoin(); !got.Equal(t0) {
		t.Fatalf("sample missing a part changed last join: got %v, want %v", got, t0)
	}
	completePlayerSample(l, 3, t0.Add(2*time.Second), map[string][]string{"overworld": {"a"}})
	if got := l.LastPlayerJoin(); !got.Equal(t0) {
		t.Fatalf("sample missing a part changed baseline; last join = %v", got)
	}
}

func TestLayerCountsPlayersAfterServerRestart(t *testing.T) {
	l := New(10*time.Second, 1000, nil)
	completePlayerSample(l, 10, t0, map[string][]string{"overworld": {"a"}})
	restarted := t0.Add(time.Second)
	completePlayerSample(l, 1, restarted, map[string][]string{"overworld": {"a"}})
	if got := l.LastPlayerJoin(); !got.Equal(restarted) {
		t.Fatalf("restart join = %v, want %v", got, restarted)
	}
}

func TestLayerReadyWaitsForACompletePlayerSample(t *testing.T) {
	l := New(10*time.Second, 1000, nil)
	l.Ingest(raw(1, t0, `{"gen":1,"kind":"tick","dim":"","part":0,"parts":1,"more":0,"items":[],"scan":1,"interval":1000}`), t0)
	l.Ingest(raw(2, t0, `{"gen":1,"kind":"mobs","dim":"overworld","part":0,"parts":1,"more":0,"items":[]}`), t0)
	if l.Ready() {
		t.Fatal("tick or mobs record marked player sample ready")
	}
	completePlayerSample(l, 1, t0, nil)
	if !l.Ready() {
		t.Fatal("complete player sample did not mark layer ready")
	}
}
