package skill

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/chestgate"
	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

type sharingRig struct {
	*rig
	gate chestgate.Gate
}

func (s sharingRig) ChestGate() chestgate.Gate { return s.gate }

// routes is the real claim routes over an in-memory store. declared says which
// units the controller knows.
func routes(store chestclaim.Store, declared func(string) bool) *http.ServeMux {
	h := &chestclaim.Handler{
		Store: func() chestclaim.Store { return store },
		World: func(unit string) (string, bool) { return "crew-lab", declared(unit) },
		Gone:  func(string) []string { return nil },
		Now:   time.Now,
	}
	mux := http.NewServeMux()
	for leaf, f := range map[string]func(http.ResponseWriter, *http.Request, string){"begin": h.Begin, "end": h.End, "keep": h.Keep} {
		mux.HandleFunc("POST /v1/units/{id}/chest/"+leaf, func(w http.ResponseWriter, r *http.Request) { f(w, r, r.PathValue("id")) })
	}
	return mux
}

func serve(t *testing.T, h http.Handler) *url.URL {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func control(t *testing.T, store chestclaim.Store) *url.URL {
	t.Helper()
	return serve(t, routes(store, func(string) bool { return true }))
}

// rigs keeps each rig's stack ids apart.
var rigs int32

type gateLog struct{}

func (gateLog) Info(string, map[string]any)  {}
func (gateLog) Error(string, map[string]any) {}

// The controller is real and the rig's ticks are not, so a tick here takes a
// little time for an answer to arrive in.
func runSharing(t *testing.T, r sharingRig, s Skill) (Status, error) {
	t.Helper()
	for range 12_000 {
		st, err := s.Step(context.Background(), r)
		if st != Running {
			return st, err
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("%s still running", s.Name())
	return Running, nil
}

func sharing(t *testing.T, at *url.URL, unit string, keep map[string]int, chest *[27]slotStack) sharingRig {
	t.Helper()
	r := newRig(t, chestWorld(), feetAt(6, 1, 5))
	r.chest = chest
	// One server numbers every stack, so two rigs sharing a chest must not
	// hand out the same numbers.
	rigs++
	r.nextID = rigs * 10_000
	return sharingRig{r, chestgate.New(at, unit, "token", keep, gateLog{})}
}

func store(t *testing.T, r sharingRig, item string, n int) {
	t.Helper()
	st, err := runSharing(t, r, NewDepositChest(r.world, r.self, chestPos, item, n))
	if st != Done || err != nil {
		t.Fatalf("deposit: %v %v", st, err)
	}
}

func take(t *testing.T, r sharingRig, item string, n int) int {
	t.Helper()
	before := r.have(item)
	st, err := runSharing(t, r, NewWithdrawChest(r.world, r.self, chestPos, map[string]int{item: n}))
	if st != Done || err != nil {
		t.Fatalf("withdraw: %v %v", st, err)
	}
	return r.have(item) - before
}

func inChest(chest *[27]slotStack, item int32) (n int) {
	for _, s := range chest {
		if s.item == item {
			n += s.count
		}
	}
	return n
}

// Two units of one role put cobblestone by in one chest, each keeping some.
func TestUnitsSharingAChestLeaveEachOthersProtectedStock(t *testing.T) {
	at := control(t, chestclaim.NewMemory())
	chest := new([27]slotStack)
	a := sharing(t, at, "miner-a", map[string]int{"cobblestone": 10}, chest)
	b := sharing(t, at, "miner-b", map[string]int{"cobblestone": 6}, chest)
	a.give(1, idCobblestone, 30)
	b.give(1, idCobblestone, 12)
	store(t, a, "cobblestone", 30)
	store(t, b, "cobblestone", 12)

	// 42 in the chest: a keeps 10 and b keeps 6.
	if got := take(t, a, "cobblestone", 64); got != 36 {
		t.Errorf("a took %d, want all but b's 6", got)
	}
	if n := inChest(chest, idCobblestone); n != 6 {
		t.Errorf("chest holds %d, want b's 6", n)
	}
	if got := take(t, b, "cobblestone", 64); got != 6 {
		t.Errorf("b took %d, want its own 6", got)
	}
}

func TestAUnitFindsNothingToTakeButAnothersStock(t *testing.T) {
	at := control(t, chestclaim.NewMemory())
	chest := new([27]slotStack)
	a := sharing(t, at, "miner-a", map[string]int{"cobblestone": 10}, chest)
	b := sharing(t, at, "miner-b", nil, chest)
	a.give(1, idCobblestone, 10)
	store(t, a, "cobblestone", 10)
	if got := take(t, b, "cobblestone", 8); got != 0 {
		t.Errorf("b took %d of a's protected stock", got)
	}
}

// Nothing may be taken on an error, and storing still works.
func TestAUnitThatCannotReadTheClaimsTakesNothing(t *testing.T) {
	down, _ := url.Parse("http://127.0.0.1:1")
	chest := new([27]slotStack)
	r := sharing(t, down, "miner-a", map[string]int{"cobblestone": 10}, chest)
	r.give(1, idCobblestone, 12)
	store(t, r, "cobblestone", 12)
	st, err := runSharing(t, r, NewWithdrawChest(r.world, r.self, chestPos, map[string]int{"cobblestone": 8}))
	if st != Failed || !errors.Is(err, chestgate.ErrUnknown) {
		t.Fatalf("status %v, err %v", st, err)
	}
	if n := inChest(chest, idCobblestone); n != 12 {
		t.Errorf("chest holds %d, want all 12", n)
	}
}

// A crew-control without the routes, or without the tables, changes nothing.
func TestAUnitWorksAChestAsEverWithoutProtection(t *testing.T) {
	old := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(old.Close)
	u, _ := url.Parse(old.URL)
	chest := new([27]slotStack)
	r := sharing(t, u, "miner-a", map[string]int{"cobblestone": 10}, chest)
	r.give(1, idCobblestone, 12)
	store(t, r, "cobblestone", 12)
	if got := take(t, r, "cobblestone", 8); got != 8 {
		t.Errorf("took %d, want 8", got)
	}
}

func floorOf(t *testing.T, s chestclaim.Store) map[string]int {
	t.Helper()
	v := chestclaim.Visit{World: "crew-lab", Chest: chestAt(chestPos), Unit: "onlooker"}
	// A report may still be on its way, holding the chest.
	for range 500 {
		g, err := s.Begin(context.Background(), v, time.Now(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if !g.Busy {
			if err := s.End(context.Background(), v, time.Now(), nil, chestclaim.Report{Visit: g.Visit}); err != nil {
				t.Fatal(err)
			}
			return g.Floor
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the chest was never given up")
	return nil
}

func TestTakingItsOwnStockSpendsAUnitsClaim(t *testing.T) {
	claims := chestclaim.NewMemory()
	at := control(t, claims)
	r := sharing(t, at, "miner-a", map[string]int{"cobblestone": 10}, new([27]slotStack))
	r.give(1, idCobblestone, 10)
	store(t, r, "cobblestone", 10)
	if got := floorOf(t, claims)["cobblestone"]; got != 10 {
		t.Fatalf("claimed %d, want 10", got)
	}
	take(t, r, "cobblestone", 4)
	for range 100 {
		if floorOf(t, claims)["cobblestone"] == 6 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("claim = %v, want 6", floorOf(t, claims))
}

// Both after everything at once, ticked in turn, with a third unit's stock in
// the chest.
func TestTwoUnitsAtOneChestAtOnceLeaveAThirdsStock(t *testing.T) {
	claims := chestclaim.NewMemory()
	at := control(t, claims)
	chest := new([27]slotStack)
	owner := sharing(t, at, "miner-c", map[string]int{"cobblestone": 5}, chest)
	owner.give(1, idCobblestone, 30)
	store(t, owner, "cobblestone", 30)

	units := []sharingRig{sharing(t, at, "miner-a", nil, chest), sharing(t, at, "miner-b", nil, chest)}
	skills := make([]Skill, len(units))
	for i, u := range units {
		skills[i] = NewWithdrawChest(u.world, u.self, chestPos, map[string]int{"cobblestone": 64})
	}
	done := 0
	for tick := 0; done < len(units); tick++ {
		if tick > 10_000 {
			t.Fatal("still running")
		}
		for i, u := range units {
			if skills[i] == nil {
				continue
			}
			st, err := skills[i].Step(context.Background(), u)
			if st == Failed {
				t.Fatal(err)
			}
			if st == Done {
				skills[i], done = nil, done+1
			}
		}
		time.Sleep(time.Millisecond)
	}
	if got := units[0].have("cobblestone") + units[1].have("cobblestone"); got != 25 || inChest(chest, idCobblestone) != 5 {
		t.Errorf("taken %d, left %d; want 25 and c's 5", got, inChest(chest, idCobblestone))
	}
}

// A better item that is all another's does not stop a worse one being taken.
func TestAProtectedItemIsNotPreferred(t *testing.T) {
	at := control(t, chestclaim.NewMemory())
	chest := new([27]slotStack)
	a := sharing(t, at, "miner-a", map[string]int{"cobblestone": 8}, chest)
	b := sharing(t, at, "miner-b", nil, chest)
	a.give(1, idCobblestone, 8)
	a.give(2, idDirt, 8)
	store(t, a, "cobblestone", 8)
	store(t, a, "dirt", 8)
	st, err := runSharing(t, b, NewWithdrawChest(b.world, b.self, chestPos, nil, OneOf(4, "cobblestone", "dirt")))
	if st != Done || err != nil {
		t.Fatalf("withdraw: %v %v", st, err)
	}
	if b.have("cobblestone") != 0 || b.have("dirt") != 4 {
		t.Errorf("took %d cobblestone and %d dirt, want 4 dirt", b.have("cobblestone"), b.have("dirt"))
	}
}

type lapsedGate struct{}

func (lapsedGate) Visit(chestclaim.Pos) chestgate.Visit { return lapsedGate{} }
func (lapsedGate) Keeps(string) bool                    { return false }
func (lapsedGate) Poll() (chestgate.State, map[string]int, error) {
	return chestgate.Granted, nil, nil
}
func (lapsedGate) Lapsed() bool        { return true }
func (lapsedGate) End(chestgate.Usage) {}
func (lapsedGate) Gone(chestclaim.Pos) {}

func TestNothingIsTakenOnATurnThatRanOut(t *testing.T) {
	r := sharingRig{withdrawRig(t), lapsedGate{}}
	r.chest[0] = slotStack{idCobblestone, 8, 900}
	st, err := runSharing(t, r, NewWithdrawChest(r.world, r.self, chestPos, map[string]int{"cobblestone": 8}))
	if st != Failed || !errors.Is(err, chestgate.ErrUnknown) || r.have("cobblestone") != 0 {
		t.Fatalf("status %v, err %v, took %d", st, err, r.have("cobblestone"))
	}
}

// A farm softens its steps, which must not hide that the unit shares chests.
func TestASoftenedActuatorStillSharesChests(t *testing.T) {
	r := sharingRig{withdrawRig(t), lapsedGate{}}
	if gateOf(softStep{Actuator: r, world: r.world}) == nil {
		t.Fatal("the gate was lost")
	}
}

// once wraps a gate so that its first turn runs out as soon as something has
// moved, and counts the turns taken.
type once struct {
	chestgate.Gate
	moved func() bool
	turns *int
}

func (o once) Visit(p chestclaim.Pos) chestgate.Visit {
	*o.turns++
	v := o.Gate.Visit(p)
	if *o.turns > 1 {
		return v
	}
	return runsOut{v, o.moved}
}

type runsOut struct {
	chestgate.Visit
	moved func() bool
}

func (r runsOut) Lapsed() bool { return r.moved() }

// The second turn must not take the chest for what it was on opening, which
// would shrink the claim on what the first turn stored.
func TestADepositThatOutlivesItsTurnClaimsAllItStored(t *testing.T) {
	claims := chestclaim.NewMemory()
	chest := new([27]slotStack)
	r := sharing(t, control(t, claims), "miner-a", map[string]int{"cobblestone": 100}, chest)
	turns := 0
	r.gate = once{r.gate, func() bool { return inChest(chest, idCobblestone) > 0 }, &turns}
	r.give(1, idCobblestone, 64)
	r.give(2, idCobblestone, 36)
	store(t, r, "cobblestone", 100)
	if turns != 2 {
		t.Fatalf("%d turns, want 2", turns)
	}
	settles(t, claims, 100)
}
