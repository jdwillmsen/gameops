package ledger

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPlacesNarrowByWorld(t *testing.T) {
	rg := newRouteRig(t, true)
	rg.led.WorldOf = func(u string) string {
		if u == "crew-02" {
			return "beta"
		}
		return "crew-lab"
	}
	ctx := context.Background()
	for u, x := range map[string]int{"crew-01": 1, "crew-02": 2} {
		if err := rg.led.Observe(ctx, u, time.Now(), Pos{X: x, Y: 64, Z: x}, map[string]int{"cobblestone": 1}, false); err != nil {
			t.Fatal(err)
		}
	}
	code, body := rg.do(t, http.MethodGet, "/v1/places?world=beta", "", map[string]string{"X-Test-Op": "o"})
	if code != 200 || !strings.Contains(body, "chest-2-64-2") || strings.Contains(body, "chest-1-64-1") {
		t.Errorf("%d %s", code, body)
	}
}
