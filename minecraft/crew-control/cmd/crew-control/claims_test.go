package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/agent/pkg/logging"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/lifecycle"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/registry"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
	"github.com/jdwillmsen/gameops/minecraft/internal/chestclaim"
	"github.com/jdwillmsen/gameops/minecraft/internal/squad"
)

func TestTendClaimsKeepsSeenUnitsAndFreesRetiredOnes(t *testing.T) {
	ctx := context.Background()
	s := chestclaim.NewMemory()
	chest := chestclaim.Pos{X: 1, Y: 64, Z: 1}
	t0 := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	claim := func(unit string) {
		err := s.End(ctx, chestclaim.Visit{World: "crew-lab", Chest: chest, Unit: unit}, t0, chestclaim.Delta{
			Stored: map[string]int{"coal_" + unit: 4}, Keep: map[string]int{"coal_" + unit: 4}})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []string{"online", "offline", "retired"} {
		claim(u)
	}
	seen := []unitSeen{{World: "crew-lab", ID: "online", Online: true}, {World: "crew-lab", ID: "offline"}}
	retired := []unitSeen{{World: "crew-lab", ID: "retired"}}
	floor := func(now time.Time) map[string]int {
		v := chestclaim.Visit{World: "crew-lab", Chest: chest, Unit: "other"}
		f, _, err := s.Begin(ctx, v, now, nil)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	for h := range 30 {
		if err := tendClaims(ctx, s, t0.Add(time.Duration(h)*time.Hour), seen, retired); err != nil {
			t.Fatal(err)
		}
		if h == 23 {
			if f := floor(t0.Add(23 * time.Hour)); f["coal_offline"] != 4 || f["coal_retired"] != 0 {
				t.Fatalf("after 23 h: %v", f)
			}
		}
	}
	if f := floor(t0.Add(29 * time.Hour)); f["coal_online"] != 4 || f["coal_offline"] != 0 {
		t.Fatalf("after 29 h: %v", f)
	}
}

type brokenClaims struct{ chestclaim.Store }

func (brokenClaims) Renew(context.Context, string, string, time.Time) error {
	return errors.New("down")
}

// A unit that could not be renewed must not then be swept for looking unseen.
func TestTendClaimsDoesNotSweepAfterAFailedRenewal(t *testing.T) {
	err := tendClaims(context.Background(), brokenClaims{}, time.Now(), []unitSeen{{World: "w", ID: "u", Online: true}}, nil)
	if err == nil {
		t.Fatal("no error")
	}
}

func TestChestRoutesAreBehindTheUnitAuth(t *testing.T) {
	log := logging.New("error")
	units, err := registry.Open("", `[{"id":"crew-01","name":"Agate","url":"http://crew-01:8080"}]`, log)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	api, _ := mountUnitRoutes(mux, work.NewMemory(), squad.NewStore(), units.Snapshot().Roster,
		unitAuthFor("shared-token", "", units.Snapshot().Roster, log), nil)
	claims := &claimStore{}
	mountClaims(api, claims, units.Snapshot().Roster, lifecycle.New(nil), log)
	begin := func(token string) int {
		r := httptest.NewRequest(http.MethodPost, "/v1/units/crew-01/chest/begin", strings.NewReader(`{"chest":{"x":1,"y":64,"z":1}}`))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code
	}
	if got := begin("wrong"); got != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", got)
	}
	if got := begin("shared-token"); got != http.StatusServiceUnavailable {
		t.Fatalf("before there is a store: %d", got)
	}
	claims.set(chestclaim.NewMemory())
	if got := begin("shared-token"); got != http.StatusOK {
		t.Fatalf("with a store: %d", got)
	}
}
