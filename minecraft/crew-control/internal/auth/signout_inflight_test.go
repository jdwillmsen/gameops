package auth

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/iotest"
)

// onFirstRead runs end when the handler starts reading the body, which is
// after it has checked the session.
type onFirstRead struct {
	end  func()
	body io.Reader
}

func (o *onFirstRead) Read(p []byte) (int, error) {
	if o.end != nil {
		o.end()
		o.end = nil
	}
	return o.body.Read(p)
}

// endings are the ways a session can end while a body is still arriving.
func endings(t *testing.T, c *client) map[string]func() {
	return map[string]func(){
		"signed out": func() {
			other := &client{e: c.e, cookies: map[string]*http.Cookie{}}
			for k, v := range c.cookies {
				other.cookies[k] = v
			}
			mustOK(t, other.post("/auth/logout", map[string]string{}), "sign out")
		},
		"expired": func() { c.e.clk.advance(sessionTTL) },
	}
}

func postWith(c *client, h http.Handler, path string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(requestHeader, "1")
	for _, k := range c.cookies {
		req.AddCookie(k)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestASessionEndingStopsAnInviteInFlight(t *testing.T) {
	for _, name := range []string{"signed out", "expired"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			c, _ := enrolled(t, e, "owner", "owner-code-0001")
			body := &onFirstRead{endings(t, c)[name], bytes.NewReader([]byte(`{"operator":"owner"}`))}
			rec := postWith(c, e.mux, "/auth/invites", body)
			refusedWith(t, http.StatusUnauthorized, "signed_out", rec.Code, rec.Body.String())
		})
	}
}

func TestASessionEndingStopsACommandInFlight(t *testing.T) {
	// Sizes either side of what Require takes in before its second look.
	for _, size := range []int{0, 2, maxBody - 1, maxBody, maxBody + 1} {
		for _, name := range []string{"signed out", "expired"} {
			e := newEnv(t)
			c, _ := enrolled(t, e, "owner", "owner-code-0001")
			h := e.a.Require(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				t.Errorf("%s, %d bytes: the command ran", name, size)
			}))
			body := &onFirstRead{endings(t, c)[name], bytes.NewReader(make([]byte, size))}
			rec := postWith(c, h, "/v1/work/crew-01/stop", body)
			refusedWith(t, http.StatusUnauthorized, "signed_out", rec.Code, rec.Body.String())
		}
	}
}

func TestRequireHandsTheBodyOnUnchanged(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	for _, size := range []int{0, maxBody - 1, maxBody, maxBody + 1, 3 * maxBody} {
		sent := bytes.Repeat([]byte("abcde"), size/5+1)[:size]
		var got []byte
		h := e.a.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got, _ = io.ReadAll(r.Body)
		}))
		postWith(c, h, "/", bytes.NewReader(sent))
		if !bytes.Equal(got, sent) {
			t.Errorf("%d bytes: the handler read %d", size, len(got))
		}
		// The handler's own limit still counts the whole body.
		var limited error
		h = e.a.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, limited = io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		}))
		postWith(c, h, "/", bytes.NewReader(sent))
		var tooBig *http.MaxBytesError
		if errors.As(limited, &tooBig) != (size > maxBody) {
			t.Errorf("%d bytes: limit answered %v", size, limited)
		}
	}
}

func TestRequireLeavesAReadErrorToTheHandler(t *testing.T) {
	e := newEnv(t)
	c, _ := enrolled(t, e, "owner", "owner-code-0001")
	broken := errors.New("connection lost")
	ran := false
	h := e.a.Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ran = true
		if got, err := io.ReadAll(r.Body); string(got) != "{" || !errors.Is(err, broken) {
			t.Errorf("read %q, %v", got, err)
		}
	}))
	postWith(c, h, "/", io.MultiReader(bytes.NewReader([]byte("{")), iotest.ErrReader(broken)))
	if !ran {
		t.Fatal("a handler that needs no body was not run")
	}
}

func TestRequireReadsNothingFromASignedOutCaller(t *testing.T) {
	e := newEnv(t)
	h := e.a.Require(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("handler ran") }))
	body := &onFirstRead{func() { t.Error("the body was read") }, bytes.NewReader([]byte("{}"))}
	rec := postWith(e.client(), h, "/", body)
	refusedWith(t, http.StatusUnauthorized, "signed_out", rec.Code, rec.Body.String())
}
