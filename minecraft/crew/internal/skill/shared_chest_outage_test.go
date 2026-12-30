package skill

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/chestgate"
	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

// controller is the real routes behind a controller that can be replaced:
// while it is away no connection gets an answer.
type controller struct {
	mu     sync.Mutex
	outage time.Duration
	until  time.Time
	armed  bool
	ends   []string
}

// awayFromNextReport has the controller gone for d, starting when the next
// report is sent.
func (c *controller) awayFromNextReport(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.armed, c.outage = true, d
}

func (c *controller) reports() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.ends...)
}

func (c *controller) serve(t *testing.T, claims chestclaim.Store) *url.URL {
	t.Helper()
	mux := routes(claims, func(string) bool { return true })
	return serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		end := strings.HasSuffix(r.URL.Path, "/end")
		c.mu.Lock()
		if end && c.armed {
			c.armed, c.until = false, time.Now().Add(c.outage)
		}
		away := time.Now().Before(c.until)
		c.mu.Unlock()
		if away {
			panic(http.ErrAbortHandler)
		}
		if end {
			body, _ := io.ReadAll(r.Body)
			c.mu.Lock()
			c.ends = append(c.ends, string(body))
			c.mu.Unlock()
			r.Body = io.NopCloser(strings.NewReader(string(body)))
		}
		mux.ServeHTTP(w, r)
	}))
}

// Long enough for a controller to be replaced.
const rollout = 5 * time.Second

func TestAReportOfATakeOutlastsAControllerRollout(t *testing.T) {
	claims := chestclaim.NewMemory()
	ctl := &controller{}
	at := ctl.serve(t, claims)
	chest := new([27]slotStack)
	a := sharing(t, at, "miner-a", map[string]int{"cobblestone": 16}, chest)
	b := sharing(t, at, "miner-b", map[string]int{"cobblestone": 16}, chest)
	a.give(1, idCobblestone, 16)
	b.give(1, idCobblestone, 16)
	store(t, a, "cobblestone", 16)
	store(t, b, "cobblestone", 16)
	floorOf(t, claims)

	ctl.awayFromNextReport(rollout)
	take(t, a, "cobblestone", 16)
	time.Sleep(rollout + time.Second)

	// All that is left is b's.
	take(t, a, "cobblestone", 16)
	if got := take(t, a, "cobblestone", 16); got != 0 || inChest(chest, idCobblestone) != 16 {
		t.Errorf("a took %d more and left %d; want b's 16 untouched", got, inChest(chest, idCobblestone))
	}
}

func TestAReportOfADepositOutlastsAControllerRollout(t *testing.T) {
	claims := chestclaim.NewMemory()
	ctl := &controller{}
	chest := new([27]slotStack)
	a := sharing(t, ctl.serve(t, claims), "miner-a", map[string]int{"cobblestone": 16}, chest)
	a.give(1, idCobblestone, 16)
	ctl.awayFromNextReport(rollout)
	store(t, a, "cobblestone", 16)
	time.Sleep(rollout + 3*time.Second)
	if got := floorOf(t, claims)["cobblestone"]; got != 16 {
		t.Errorf("claimed %d of what was stored, want 16", got)
	}
}

// A second turn has not read the chest, and what the first read is out of date.
func TestATurnTakenWithTheChestOpenReportsNoContents(t *testing.T) {
	ctl := &controller{}
	chest := new([27]slotStack)
	r := sharing(t, ctl.serve(t, chestclaim.NewMemory()), "miner-a", map[string]int{"cobblestone": 100}, chest)
	turns := 0
	r.gate = once{r.gate, func() bool { return inChest(chest, idCobblestone) > 0 }, &turns}
	r.give(1, idCobblestone, 64)
	r.give(2, idCobblestone, 36)
	store(t, r, "cobblestone", 100)
	for end := time.Now().Add(3 * time.Second); len(ctl.reports()) < 2 && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	got := ctl.reports()
	if len(got) != 2 || !strings.Contains(got[1], `"found":null`) {
		t.Errorf("reports %v, want the second to have found nothing out", got)
	}
}

// stuckGate is a chest whose turn never comes.
type stuckGate struct{ lapsedGate }

func (stuckGate) Visit(chestclaim.Pos) chestgate.Visit { return stuckGate{} }
func (stuckGate) Poll() (chestgate.State, map[string]int, error) {
	return chestgate.Pending, nil, nil
}

// A unit does not eat while it is at its food or kit chest, so those visits
// must not wait out a turn.
func TestAHurriedVisitDoesNotWaitLongForItsTurn(t *testing.T) {
	r := sharingRig{withdrawRig(t), stuckGate{}}
	s := NewWithdrawChest(r.world, r.self, chestPos, map[string]int{"cobblestone": 8}, Hurried())
	for tick := 0; ; tick++ {
		st, err := s.Step(context.Background(), r)
		if st == Failed && errors.Is(err, chestgate.ErrUnknown) {
			return
		}
		if st != Running || tick > 2*waitTicks {
			t.Fatalf("after %d ticks: status %v, err %v", tick, st, err)
		}
	}
}

func TestAHurriedDepositDoesNotWaitLongForItsTurn(t *testing.T) {
	r := sharingRig{withdrawRig(t), stuckGate{}}
	r.give(1, idCobblestone, 8)
	r.gate = keeping{stuckGate{}}
	s := NewDepositChest(r.world, r.self, chestPos, "cobblestone", 8, Hurried())
	for tick := 0; ; tick++ {
		st, err := s.Step(context.Background(), r)
		if st == Failed && errors.Is(err, chestgate.ErrUnknown) {
			return
		}
		if st != Running || tick > 2*waitTicks {
			t.Fatalf("after %d ticks: status %v, err %v", tick, st, err)
		}
	}
}

type keeping struct{ stuckGate }

func (keeping) Keeps(string) bool { return true }
