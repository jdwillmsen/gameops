package squad

import (
	"net/http"
	"strings"
	"testing"
)

func TestPublicReadsLeaveOutUnitsTheRequestMayNotSee(t *testing.T) {
	r := newRig(t, true)
	r.hello(t, "lab-alpha", "crew-18", "vanguard")
	r.hello(t, "lab-alpha", "crew-19", "striker")
	r.hello(t, "lab-beta", "crew-20", "vanguard")
	r.api.Visible = func(*http.Request) func(string) bool {
		return func(unit string) bool { return unit == "crew-19" }
	}
	for _, path := range []string{"/v1/squads", "/v1/squads/lab-alpha"} {
		body := readBody(t, r.do(t, "GET", path, "", nil))
		if !strings.Contains(body, "crew-19") || strings.Contains(body, "crew-18") || strings.Contains(body, "crew-20") || strings.Contains(body, "lab-beta") {
			t.Errorf("%s = %s", path, body)
		}
	}
	if code := r.do(t, "GET", "/v1/squads/lab-beta", "", nil).StatusCode; code != http.StatusNotFound {
		t.Errorf("a squad with no visible member = %d", code)
	}
	if got := openSquadStream(t, r).event(t); strings.Contains(got, "crew-18") || strings.Contains(got, "crew-20") {
		t.Errorf("stream = %s", got)
	}
}
