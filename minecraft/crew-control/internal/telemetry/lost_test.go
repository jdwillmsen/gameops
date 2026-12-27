package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

func TestAUnitThatNeverAnsweredIsLostOnceItCountsAsOffline(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	defer down.Close()
	units, err := roster.Parse(`[{"id":"crew-01","name":"Agate","url":"` + down.URL + `"}]`)
	if err != nil {
		t.Fatal(err)
	}
	p := NewPoller(units, &http.Client{}, time.Second)
	for i := 1; i <= offlineAfter; i++ {
		p.tick(context.Background())
		if got := p.Snapshot()[0].Lost; got != (i == offlineAfter) {
			t.Fatalf("after %d failed polls lost = %v", i, got)
		}
	}
}
