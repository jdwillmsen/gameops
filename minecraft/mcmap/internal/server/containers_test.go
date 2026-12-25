package server

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/auth"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/chunks"
	"github.com/jdwillmsen/gameops/minecraft/mcmap/internal/markers"
	"github.com/jdwillmsen/gameops/minecraft/pkg/playerdata"
)

// fakeContainers holds one full chest and one empty one, and counts how
// often it is read.
type fakeContainers struct {
	reads int
	err   error
}

func (f *fakeContainers) Open(_ context.Context, _ chunks.Dimension, x, _, _ int32) (markers.Contents, error) {
	f.reads++
	if f.err != nil {
		return markers.Contents{}, f.err
	}
	switch x {
	case 4321:
		return markers.Contents{Kind: "chest", Slots: 27, Items: []playerdata.Item{{Slot: 3, Name: "invented_gem", Count: 7}}}, nil
	case 4322:
		return markers.Contents{Kind: "chest", Slots: 27, Items: []playerdata.Item{}}, nil
	}
	return markers.Contents{}, markers.ErrNoContainer
}

const fullChest = `{"dimension":"overworld","x":4321,"y":64,"z":-8765}`

func withContainers(t *testing.T) (*Server, *fakeContainers, *bytes.Buffer) {
	t.Helper()
	s := withAdmin(t, fakeOperators{steve.XUID: true})
	held := &fakeContainers{}
	s.Containers = held
	var log bytes.Buffer
	// Without the time, whose digits can spell a coordinate the tests look for.
	s.Log = slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}}))
	return s, held, &log
}

func openContainer(s *Server, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return do(s.Handler(), "POST", "/api/admin/container", body, cookies, "Sec-Fetch-Site", "same-origin")
}

func TestContainer_AnAdminGetsTheContents(t *testing.T) {
	s, _, log := withContainers(t)
	rec := openContainer(s, fullChest, session(s, steve))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"invented_gem","count":7`) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("an admin = %d %s", rec.Code, rec.Body)
	}
	lines := log.String()
	if !strings.Contains(lines, `"msg":"map container opened","xuid":"`+steve.XUID+`"`) {
		t.Errorf("no access line: %s", lines)
	}
	for _, told := range []string{"4321", "8765", "invented_gem", "overworld"} {
		if strings.Contains(lines, told) {
			t.Errorf("the log tells %q: %s", told, lines)
		}
	}
}

// Whatever is asked about, someone who may not look gets the one answer, and
// the world is not read for them.
func TestContainer_EveryoneElseIsRefusedAlikeAndNothingIsRead(t *testing.T) {
	s, held, _ := withContainers(t)
	s.Sessions.ServiceKey = auth.ServiceKey(s.Sessions.Key, serviceSecret)
	s.Sessions.ServiceTTL = 10 * time.Minute
	s.Service = auth.NewExchange(serviceSecret, time.Now)

	now := time.Now()
	s.Sessions.Now = func() time.Time { return now }
	expired := session(s, steve)
	now = now.Add(s.Sessions.TTL + time.Minute)

	for name, who := range map[string]struct {
		cookies []*http.Cookie
		code    int
	}{
		"no session":               {nil, http.StatusUnauthorized},
		"a player":                 {[]*http.Cookie{session(s, alex)}, http.StatusForbidden},
		"a service session":        {[]*http.Cookie{serviceSession(t, s)}, http.StatusForbidden},
		"an expired admin session": {[]*http.Cookie{expired}, http.StatusUnauthorized},
	} {
		var first string
		for _, body := range []string{
			fullChest,
			`{"dimension":"overworld","x":4322,"y":64,"z":-8765}`,
			`{"dimension":"overworld","x":1,"y":64,"z":1}`,
			`not json`,
		} {
			rec := openContainer(s, body, who.cookies...)
			answer := rec.Body.String() + rec.Header().Get("Content-Type") + rec.Header().Get("Cache-Control")
			if first == "" {
				first = answer
			}
			if rec.Code != who.code || answer != first || strings.Contains(answer, "invented_gem") {
				t.Errorf("%s asking %s = %d %q, want %d as for any other", name, body, rec.Code, answer, who.code)
			}
		}
	}
	if held.reads != 0 {
		t.Errorf("the world was read %d times for those refused", held.reads)
	}
}

// The cookie goes with a request another site starts, so the request itself
// is turned away, before the world is read.
func TestContainer_ACrossSitePostIsRefused(t *testing.T) {
	s, held, _ := withContainers(t)
	admin := []*http.Cookie{session(s, steve)}
	for name, header := range map[string][]string{
		"another site":            {"Sec-Fetch-Site", "cross-site"},
		"a sibling domain":        {"Sec-Fetch-Site", "same-site"},
		"a browser with no fetch": {"Origin", "https://elsewhere.example"},
	} {
		rec := do(s.Handler(), "POST", "/api/admin/container", fullChest, admin, header...)
		if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "invented_gem") {
			t.Errorf("%s = %d %s", name, rec.Code, rec.Body)
		}
	}
	if held.reads != 0 {
		t.Errorf("the world was read %d times for them", held.reads)
	}
}

func TestContainer_ADemotionClosesItAtOnce(t *testing.T) {
	s, _, _ := withContainers(t)
	cookie := session(s, steve)
	s.Operators = fakeOperators{}
	if rec := openContainer(s, fullChest, cookie); rec.Code != http.StatusForbidden {
		t.Errorf("a demoted admin = %d", rec.Code)
	}
}

func TestContainer_WhatAnAdminIsToldWhenThereIsNothingToShow(t *testing.T) {
	s, held, log := withContainers(t)
	admin := session(s, steve)
	for name, body := range map[string]string{
		"not json": `nonsense`, "no such dimension": `{"dimension":"aether","x":1,"y":1,"z":1}`,
		"no height": `{"dimension":"overworld","x":1,"z":1}`, "out of range": `{"dimension":"overworld","x":3000000000,"y":1,"z":1}`,
		"oversized": `{"dimension":"` + strings.Repeat("o", 1000) + `"}`,
	} {
		if rec := openContainer(s, body, admin); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d", name, rec.Code)
		}
	}
	for want, err := range map[int]error{
		http.StatusNotFound: markers.ErrNoContainer, http.StatusUnprocessableEntity: markers.ErrUnreadable,
		http.StatusServiceUnavailable: context.DeadlineExceeded, http.StatusInternalServerError: context.Canceled,
	} {
		held.err = err
		if rec := openContainer(s, fullChest, admin); rec.Code != want {
			t.Errorf("%v = %d, want %d", err, rec.Code, want)
		}
	}
	if strings.Contains(log.String(), "4321") {
		t.Errorf("the log tells where: %s", log)
	}
}

func TestContainer_NoRouteWithAdminOff(t *testing.T) {
	s, held, _ := withContainers(t)
	admin := session(s, steve)
	s.Admin = false
	if rec := openContainer(s, fullChest, admin); rec.Code == http.StatusOK || held.reads != 0 {
		t.Errorf("with admin off = %d, %d reads", rec.Code, held.reads)
	}
}
