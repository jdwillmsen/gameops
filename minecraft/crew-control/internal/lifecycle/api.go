package lifecycle

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/anon"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/events"
)

type unitView struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	World      string    `json:"world"`
	Role       string    `json:"role,omitempty"`
	Squad      string    `json:"squad,omitempty"`
	State      State     `json:"state,omitempty"`
	ReasonCode string    `json:"reason_code,omitempty"`
	Since      time.Time `json:"since,omitzero"`
	Parked     bool      `json:"parked,omitempty"`
	// Degraded is the kit failure a working unit is working with.
	Degraded string `json:"degraded,omitempty"`
	// Unit is what the unit last said of itself, which history holds only when
	// its state changed afterwards.
	Unit *Facts `json:"unit,omitempty"`
}

// public is the facts without the player id, which is not for an anonymous
// reader.
func public(f *Facts) *Facts {
	if f == nil {
		return nil
	}
	c := *f
	c.PlayerID = ""
	return &c
}

type transitionView struct {
	At         time.Time `json:"at"`
	From       State     `json:"from,omitempty"`
	To         State     `json:"to"`
	ReasonCode string    `json:"reason_code,omitempty"`
	SessionID  string    `json:"session_id,omitempty"`
	// Unit is what the unit said of itself at this change.
	Unit *Facts `json:"unit,omitempty"`
}

// pageSize is the history page a caller gets unasked, and the only one a
// visitor gets.
const pageSize = 50

// historyRow is a transition before a request's visibility has been applied,
// so that a cached one is judged afresh for every reader.
type historyRow struct {
	World string         `json:"world,omitempty"`
	View  transitionView `json:"view"`
}

// API serves the lifecycle reads. They are public and carry no coordinate.
//
// A history read queries the event log on the pool the units' work uses, so
// visitors share a short cache of each unit's newest page; signed-in operators
// page through the whole of it, uncached.
type API struct {
	Tracker *Tracker
	History func(context.Context, events.Query) (events.Page, error)
	// Visible reports whether this request may see units of a world.
	Visible func(r *http.Request, world string) bool

	gate  anon.Gate
	cache *anon.Cache
}

func (a *API) Mount(mux *http.ServeMux, g anon.Gate) {
	a.gate, a.cache = g, anon.NewCache()
	mux.HandleFunc("GET /v1/units", a.units)
	mux.HandleFunc("GET /v1/units/{id}/lifecycle", a.lifecycle)
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// started answers for a tracker still waiting on its history, whose empty
// list would otherwise read as no units.
func (a *API) started(w http.ResponseWriter) bool {
	if a.Tracker.Started() {
		return true
	}
	reply(w, http.StatusServiceUnavailable, map[string]string{"error": "lifecycle not ready"})
	return false
}

func (a *API) units(w http.ResponseWriter, r *http.Request) {
	if !a.started(w) {
		return
	}
	q := r.URL.Query()
	world, state := q.Get("world"), State(q.Get("state"))
	if state != none && state != Stopped && !slices.Contains(States, state) {
		reply(w, http.StatusBadRequest, map[string]string{"error": "unknown state"})
		return
	}
	retired := false
	if s := q.Get("include_retired"); s != "" {
		var err error
		if retired, err = strconv.ParseBool(s); err != nil {
			reply(w, http.StatusBadRequest, map[string]string{"error": "include_retired must be true or false"})
			return
		}
	}
	out := []unitView{}
	for _, rec := range a.Tracker.List(retired || state == Retired) {
		if !rec.stoppedAt.IsZero() {
			rec.State, rec.Reason, rec.Since, rec.Parked, rec.Degraded = Stopped, "", rec.stoppedAt, false, ""
		}
		if world != "" && rec.World != world || state != none && rec.State != state || !a.Visible(r, rec.World) {
			continue
		}
		out = append(out, unitView{ID: rec.ID, Name: rec.Name, World: rec.World, Role: rec.Role, Squad: rec.Squad,
			State: rec.State, ReasonCode: rec.Reason, Since: rec.Since, Parked: rec.Parked, Degraded: rec.Degraded, Unit: public(rec.facts)})
	}
	reply(w, http.StatusOK, out)
}

func (a *API) lifecycle(w http.ResponseWriter, r *http.Request) {
	if !a.started(w) {
		return
	}
	id := r.PathValue("id")
	rec, ok := a.Tracker.Get(id)
	if !ok || !a.Visible(r, rec.World) {
		reply(w, http.StatusNotFound, map[string]string{"error": "no such unit"})
		return
	}
	q := events.Query{Unit: id, Kind: Kind, Limit: pageSize}
	if s := r.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 200 {
			reply(w, http.StatusBadRequest, map[string]string{"error": "bad limit"})
			return
		}
		q.Limit = n
	}
	if s := r.URL.Query().Get("cursor"); s != "" {
		c, err := events.DecodeCursor(s)
		if err != nil {
			reply(w, http.StatusBadRequest, map[string]string{"error": "bad cursor"})
			return
		}
		q.Cursor = c
	}
	signed := anon.Signed(a.gate, r)
	if !signed {
		// A caller picks the cursor and the limit, and either would give it a
		// cache key of its own.
		if q.Cursor != (events.Cursor{}) {
			reply(w, http.StatusBadRequest, map[string]string{"error": "older history is for signed-in operators"})
			return
		}
		q.Limit = pageSize
	}
	read := func() (anon.Reply, bool) { return a.read(r.Context(), q) }
	var answer anon.Reply
	if signed {
		answer, _ = read()
	} else {
		answer = a.cache.Do(id, read)
	}
	var page historyPage
	if answer.Status != http.StatusOK || json.Unmarshal(answer.Body, &page) != nil {
		reply(w, http.StatusServiceUnavailable, map[string]string{"error": "history unavailable"})
		return
	}
	out := struct {
		Transitions []transitionView `json:"transitions"`
		Next        string           `json:"next,omitempty"`
	}{Transitions: []transitionView{}}
	for _, row := range page.Rows {
		// A unit that moved world keeps its history, and the old world may be
		// one this request cannot see.
		if row.World == "" || row.World == rec.World || a.Visible(r, row.World) {
			out.Transitions = append(out.Transitions, row.View)
		}
	}
	if signed {
		out.Next = page.Next
	}
	reply(w, http.StatusOK, out)
}

type historyPage struct {
	Rows []historyRow `json:"rows"`
	Next string       `json:"next,omitempty"`
}

// read fetches one page of history. The second result says the answer may be
// kept for other callers.
func (a *API) read(ctx context.Context, q events.Query) (anon.Reply, bool) {
	page, err := a.History(ctx, q)
	if err != nil {
		return anon.Reply{Status: http.StatusServiceUnavailable}, false
	}
	var out historyPage
	for _, e := range page.Events {
		if c, ok := changeOf(e); ok {
			v := transitionView{At: c.At, From: c.From, To: c.To, ReasonCode: c.Reason, SessionID: c.SessionID}
			v.Unit = public(c.Facts)
			out.Rows = append(out.Rows, historyRow{World: c.World, View: v})
		}
	}
	if page.Next != nil {
		out.Next = events.EncodeCursor(*page.Next)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return anon.Reply{Status: http.StatusServiceUnavailable}, false
	}
	return anon.Reply{Status: http.StatusOK, Body: b}, true
}
