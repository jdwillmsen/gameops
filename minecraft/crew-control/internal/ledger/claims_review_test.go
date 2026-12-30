package ledger

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
)

// wire drives the routes as a unit does, on a clock the test sets.
type wire struct {
	t   *testing.T
	h   *chestclaim.Handler
	now time.Time
}

func newWire(t *testing.T) *wire {
	w := &wire{t: t, h: handlerFor(chestclaim.NewMemory()), now: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)}
	w.h.Now = func() time.Time { return w.now }
	return w
}

func (w *wire) begin(unit string, x int) (visit string, floor map[string]int) {
	w.t.Helper()
	res := post(w.h.Begin, unit, fmt.Sprintf(`{"chest":{"x":%d,"y":64,"z":1}}`, x))
	if res.Code != http.StatusOK {
		w.t.Fatalf("begin: %d", res.Code)
	}
	var out struct {
		Visit string         `json:"visit"`
		Floor map[string]int `json:"floor"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		w.t.Fatal(err)
	}
	return out.Visit, out.Floor
}

// report is an end for a visit that found an empty chest and stored n coal.
func (w *wire) report(unit, visit string, x, n int) {
	w.t.Helper()
	body := fmt.Sprintf(`{"chest":{"x":%d,"y":64,"z":1},"visit":%q,"found":{},"stored":{"coal":%d},"keep":{"coal":16}}`, x, visit, n)
	if res := post(w.h.End, unit, body); res.Code != http.StatusOK {
		w.t.Fatalf("end: %d", res.Code)
	}
}

func (w *wire) claim(unit string, x, n int) {
	w.t.Helper()
	visit, _ := w.begin(unit, x)
	w.report(unit, visit, x, n)
}

// floor is what unit is told to leave, giving the chest back untouched.
func (w *wire) floor(unit string, x int) int {
	w.t.Helper()
	visit, floor := w.begin(unit, x)
	post(w.h.End, unit, fmt.Sprintf(`{"chest":{"x":%d,"y":64,"z":1},"visit":%q}`, x, visit))
	return floor["coal"]
}

// The controller saw nothing for a day, which says nothing about the units.
func TestTimeTheControllerWasBlindDoesNotEndAClaim(t *testing.T) {
	w := newWire(t)
	w.claim("crew-01", 1, 10)
	w.now = w.now.Add(25 * time.Hour)
	if got := w.floor("crew-02", 1); got != 10 {
		t.Fatalf("floor = %d, want 10", got)
	}
}

func TestAReportWithNoVisitClaimsNothing(t *testing.T) {
	w := newWire(t)
	w.report("crew-01", "", 1, 10)
	w.report("crew-01", "made-up", 1, 10)
	if got := w.floor("crew-02", 1); got != 0 {
		t.Fatalf("floor = %d, want 0", got)
	}
}

func TestAReportAfterTheLeaseRanOutClaimsNothing(t *testing.T) {
	w := newWire(t)
	visit, _ := w.begin("crew-01", 1)
	w.now = w.now.Add(chestclaim.LeaseTTL)
	w.report("crew-01", visit, 1, 10)
	if got := w.floor("crew-02", 1); got != 0 {
		t.Fatalf("floor = %d, want 0", got)
	}
}

func TestAUnitsClaimsAreBounded(t *testing.T) {
	w := newWire(t)
	for x := range 300 {
		w.claim("crew-01", x, 1)
	}
	if got := w.floor("crew-02", 0); got != 1 {
		t.Fatalf("first chest floor = %d, want 1", got)
	}
	if got := w.floor("crew-02", 299); got != 0 {
		t.Fatalf("300th chest floor = %d, want 0", got)
	}
}

func TestAUnitAtItsClaimBoundIsReportedOnce(t *testing.T) {
	w := newWire(t)
	said := map[string]int{}
	w.h.Failed = func(unit string, _ error) { said[unit]++ }
	for x := range chestclaim.MaxUnitClaims + 20 {
		w.claim("crew-01", x, 1)
	}
	if said["crew-01"] != 1 {
		t.Fatalf("reported %d times, want once", said["crew-01"])
	}
}
