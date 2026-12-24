package auth

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// signOutOnRead signs c out when the handler starts reading the body, which
// is after it has checked the session.
type signOutOnRead struct {
	t    *testing.T
	c    *client
	body io.Reader
	done bool
}

func (s *signOutOnRead) Read(p []byte) (int, error) {
	if !s.done {
		s.done = true
		other := &client{e: s.c.e, cookies: map[string]*http.Cookie{}}
		for k, v := range s.c.cookies {
			other.cookies[k] = v
		}
		mustOK(s.t, other.post("/auth/logout", map[string]string{}), "sign out")
	}
	return s.body.Read(p)
}

func inFlight(t *testing.T, c *client, h http.Handler, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, &signOutOnRead{t: t, c: c, body: strings.NewReader(body)})
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(requestHeader, "1")
	for _, k := range c.cookies {
		req.AddCookie(k)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSignOutStopsAnInviteInFlight(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	rec := inFlight(t, c, e.mux, "/auth/invites", `{"operator":"owner"}`)
	refusedWith(t, http.StatusUnauthorized, "signed_out", rec.Code, rec.Body.String())
}

func TestSignOutStopsACommandInFlight(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	ran := false
	h := e.a.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		ran = true
	}))
	rec := inFlight(t, c, h, "/v1/work/crew-01/stop", `{}`)
	refusedWith(t, http.StatusUnauthorized, "signed_out", rec.Code, rec.Body.String())
	if ran {
		t.Fatal("the command ran after sign-out")
	}
}
