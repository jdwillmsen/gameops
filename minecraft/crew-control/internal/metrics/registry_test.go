package metrics

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTheRegistryGaugesFollowWhatTheyWatch(t *testing.T) {
	f := New(nil)
	valid, read := true, false
	f.WatchRegistry(func() bool { return valid })
	f.WatchHistory(func() bool { return read })
	scrape := func(wants ...string) {
		t.Helper()
		w := httptest.NewRecorder()
		f.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
		for _, want := range wants {
			if !strings.Contains(w.Body.String(), "\n"+want+"\n") {
				t.Errorf("scrape lacks %q", want)
			}
		}
	}
	scrape("crew_registry_valid 1", "crew_registry_history_read 0")
	valid, read = false, true
	scrape("crew_registry_valid 0", "crew_registry_history_read 1")
}
