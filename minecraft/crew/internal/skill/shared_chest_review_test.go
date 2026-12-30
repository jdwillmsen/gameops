package skill

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

// loses serves the routes, doing what is asked but losing the reply to the
// nth report.
func loses(t *testing.T, store chestclaim.Store, nth int32) *url.URL {
	t.Helper()
	mux := routes(store, func(string) bool { return true })
	var ends atomic.Int32
	return serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/end") && ends.Add(1) == nth {
			mux.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
		mux.ServeHTTP(w, r)
	}))
}

// settles waits for the claims on the chest to reach want, then makes sure a
// report still on its way does not move them again.
func settles(t *testing.T, claims chestclaim.Store, want int) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if floorOf(t, claims)["cobblestone"] == want {
			break
		}
	}
	// Past the client's pause between tries.
	time.Sleep(1500 * time.Millisecond)
	if got := floorOf(t, claims)["cobblestone"]; got != want {
		t.Fatalf("claimed %d, want %d", got, want)
	}
}

func TestALostReplyToATakeIsAppliedOnce(t *testing.T) {
	claims := chestclaim.NewMemory()
	a := sharing(t, loses(t, claims, 2), "miner-a", map[string]int{"cobblestone": 16}, new([27]slotStack))
	a.give(1, idCobblestone, 16)
	store(t, a, "cobblestone", 16)
	take(t, a, "cobblestone", 6)
	settles(t, claims, 10)
}

func TestALostReplyToAStoreIsAppliedOnce(t *testing.T) {
	claims := chestclaim.NewMemory()
	a := sharing(t, loses(t, claims, 1), "miner-a", map[string]int{"cobblestone": 16}, new([27]slotStack))
	a.give(1, idCobblestone, 6)
	a.chest[5] = slotStack{idCobblestone, 30, 7}
	store(t, a, "cobblestone", 6)
	settles(t, claims, 6)
}

// An unknown unit is not the same as a controller with no such route.
func TestAUnitTheControllerDoesNotKnowTakesNothing(t *testing.T) {
	claims := chestclaim.NewMemory()
	at := serve(t, routes(claims, func(unit string) bool { return unit != "stranger" }))
	chest := new([27]slotStack)
	a := sharing(t, at, "miner-a", map[string]int{"cobblestone": 16}, chest)
	b := sharing(t, at, "stranger", nil, chest)
	a.give(1, idCobblestone, 16)
	store(t, a, "cobblestone", 16)
	st, _ := runSharing(t, b, NewWithdrawChest(b.world, b.self, chestPos, map[string]int{"cobblestone": 8}))
	if st != Failed || inChest(chest, idCobblestone) != 16 {
		t.Fatalf("status %v, chest holds %d, want a failure and 16", st, inChest(chest, idCobblestone))
	}
}

func TestStockRemovedByOthersShrinksClaimsToWhatIsLeft(t *testing.T) {
	claims := chestclaim.NewMemory()
	at := control(t, claims)
	chest := new([27]slotStack)
	a := sharing(t, at, "miner-a", map[string]int{"cobblestone": 16}, chest)
	b := sharing(t, at, "miner-b", map[string]int{"cobblestone": 16}, chest)
	a.give(1, idCobblestone, 16)
	b.give(1, idCobblestone, 16)
	store(t, a, "cobblestone", 16)
	store(t, b, "cobblestone", 16)
	// A player takes half of it.
	*chest = [27]slotStack{{idCobblestone, 16, 5}}

	take(t, a, "cobblestone", 8)
	if got := take(t, a, "cobblestone", 8); got != 8 {
		t.Errorf("a took %d of its share, want 8", got)
	}
	if got := take(t, b, "cobblestone", 8); got != 8 {
		t.Errorf("b took %d of its share, want 8", got)
	}
}

func TestAChestThatIsGoneClearsItsClaims(t *testing.T) {
	claims := chestclaim.NewMemory()
	at := control(t, claims)
	a := sharing(t, at, "miner-a", map[string]int{"cobblestone": 16}, new([27]slotStack))
	b := sharing(t, at, "miner-b", nil, new([27]slotStack))
	a.give(1, idCobblestone, 16)
	store(t, a, "cobblestone", 16)
	b.world = simWorld{}
	for p, name := range a.world {
		b.world[p] = name
	}
	b.world[chestPos] = "dirt"
	st, _ := runSharing(t, b, NewWithdrawChest(b.world, b.self, chestPos, map[string]int{"cobblestone": 8}))
	if st != Failed {
		t.Fatalf("status %v", st)
	}
	settles(t, claims, 0)
}

func TestALoweredProtectionReleasesTheDifference(t *testing.T) {
	claims := chestclaim.NewMemory()
	at := control(t, claims)
	chest := new([27]slotStack)
	a := sharing(t, at, "miner-a", map[string]int{"cobblestone": 16}, chest)
	a.give(1, idCobblestone, 16)
	store(t, a, "cobblestone", 16)
	// Visiting again from a new client before the first report is in would
	// have that report refused.
	floorOf(t, claims)
	lowered := sharing(t, at, "miner-a", map[string]int{"cobblestone": 4}, chest)
	take(t, lowered, "cobblestone", 0)
	settles(t, claims, 4)
}

// Free stock goes first: the claim shrinks only when what is left no longer
// covers it.
func TestAUnitSpendsFreeStockBeforeItsClaim(t *testing.T) {
	claims := chestclaim.NewMemory()
	a := sharing(t, control(t, claims), "miner-a", map[string]int{"cobblestone": 16}, new([27]slotStack))
	a.give(1, idCobblestone, 64)
	store(t, a, "cobblestone", 64)
	take(t, a, "cobblestone", 16)
	settles(t, claims, 16)
	take(t, a, "cobblestone", 40)
	settles(t, claims, 8)
}
