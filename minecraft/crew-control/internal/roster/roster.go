// Package roster is the fixed list of Crew units the console fronts.
package roster

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"unicode/utf8"
)

const (
	maxUnits   = 26
	maxNameLen = 16
	// DefaultWorld is the world a unit belongs to when the roster names none:
	// today's whole fleet is the one lab.
	DefaultWorld = "crew-lab"
)

var (
	idPattern = regexp.MustCompile(`^crew-[0-9]{2,}$`)
	// playerPattern is the id the game's save and scripts name a player
	// by: the player's UniqueID, written as a signed decimal. Both readings
	// of the 64 bits are accepted, as the map's own lookup does.
	playerPattern = regexp.MustCompile(`^-?[0-9]{1,20}$`)
	// worldPattern keeps a world slug safe as a metric label value and a
	// public sentence fragment: lowercase, short, no punctuation but a dash.
	worldPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,23}$`)
)

// Unit is one worker the console can show.
type Unit struct {
	ID, Name string
	URL      *url.URL
	// Player is the unit's player id in the world save, set by hand; empty
	// when the unit's own report of it is to be used.
	Player string
	// World is the slug of the world the unit plays in. The roster's slugs
	// are the whole vocabulary of the world label, so a unit cannot make up
	// a new one.
	World string
	// Role, Squad and SquadRole are the declaration's, empty from a source
	// that does not carry them.
	Role, Squad, SquadRole string
	// Retire marks a unit the declaration wants taken out of service.
	Retire bool
	// Stopped marks a unit that is declared but deliberately not running, so
	// it is neither polled nor counted as lost.
	Stopped bool
}

// View is what the rest of the service reads a roster through, so a registry
// that reloads can stand where a fixed list did.
type View interface {
	Units() []Unit
	Has(id string) bool
	Get(id string) (Unit, bool)
	NameOf(id string) (string, bool)
	Resolve(key string) (Unit, bool)
	Worlds() []string
}

// Roster keeps units in the order they were configured.
type Roster struct {
	units []Unit
	byID  map[string]int
}

func (r Roster) Units() []Unit {
	return append([]Unit(nil), r.units...)
}

// ValidWorld reports whether s has the shape of a world slug, which is what
// a reader of stored events checks before it lets a world into a sentence.
func ValidWorld(s string) bool { return worldPattern.MatchString(s) }

// Worlds lists the distinct world slugs in the order each first appears.
func (r Roster) Worlds() []string {
	var out []string
	for _, u := range r.units {
		if !slices.Contains(out, u.World) {
			out = append(out, u.World)
		}
	}
	return out
}

// Has reports whether id names a unit on the roster, as the squad routes
// ask, which only need membership and not the unit itself.
func (r Roster) Has(id string) bool {
	_, ok := r.byID[id]
	return ok
}

// NameOf is the in-game name a unit plays under, which is how a duel names
// the units it sets against each other.
func (r Roster) NameOf(id string) (string, bool) {
	u, ok := r.Get(id)
	return u.Name, ok
}

func (r Roster) Get(id string) (Unit, bool) {
	i, ok := r.byID[id]
	if !ok {
		return Unit{}, false
	}
	return r.units[i], true
}

// Resolve finds a unit by its id or, failing that, by its in-game name. An id
// always wins, and a name two units share names neither, so a name can never
// reach a different unit than the operator meant.
func (r Roster) Resolve(key string) (Unit, bool) {
	if u, ok := r.Get(key); ok {
		return u, true
	}
	var found Unit
	n := 0
	for _, u := range r.units {
		if u.Name == key {
			found = u
			n++
		}
	}
	if n != 1 {
		return Unit{}, false
	}
	return found, true
}

type rawUnit struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
	// Player is the unit's id in the world save, and is optional: without
	// it the id the unit reports for itself is used.
	Player string `json:"player"`
	// World is optional and defaults to DefaultWorld.
	World string `json:"world"`
}

// Parse reads the CREW_UNITS JSON. The roster is operator-supplied, but the
// proxy dials whatever URL it holds, so it is checked rather than trusted.
func Parse(raw string) (Roster, error) {
	var in []rawUnit
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return Roster{}, fmt.Errorf("roster is not valid JSON: %w", err)
	}
	if len(in) == 0 {
		return Roster{}, errors.New("roster is empty")
	}
	if len(in) > maxUnits {
		return Roster{}, fmt.Errorf("roster has %d units, at most %d", len(in), maxUnits)
	}
	units := make([]Unit, 0, len(in))
	for _, ru := range in {
		u, err := NewUnit(ru.ID, ru.Name, ru.URL, ru.Player, ru.World)
		if err != nil {
			return Roster{}, err
		}
		units = append(units, u)
	}
	return New(units)
}

// NewUnit checks one declared unit. An empty world is the default world.
func NewUnit(id, name, rawURL, player, world string) (Unit, error) {
	if !idPattern.MatchString(id) {
		return Unit{}, fmt.Errorf("unit id %q must match %s", id, idPattern)
	}
	if n := utf8.RuneCountInString(name); n == 0 || n > maxNameLen {
		return Unit{}, fmt.Errorf("unit %s name must be 1 to %d characters", id, maxNameLen)
	}
	// A name shaped like an id would name another unit's id to anyone
	// reading a URL or a log; that unit stays addressable by its id only.
	if idPattern.MatchString(name) {
		return Unit{}, fmt.Errorf("unit %s name %q looks like a unit id", id, name)
	}
	u, err := parseURL(rawURL)
	if err != nil {
		return Unit{}, fmt.Errorf("unit %s: %w", id, err)
	}
	if player != "" && !playerPattern.MatchString(player) {
		return Unit{}, fmt.Errorf("unit %s player %q must match %s", id, player, playerPattern)
	}
	if world == "" {
		world = DefaultWorld
	}
	if !worldPattern.MatchString(world) {
		return Unit{}, fmt.Errorf("unit %s world %q must match %s", id, world, worldPattern)
	}
	return Unit{ID: id, Name: name, URL: u, Player: player, World: world}, nil
}

// New builds a roster from checked units, keeping their order.
func New(units []Unit) (Roster, error) {
	if len(units) > maxUnits {
		return Roster{}, fmt.Errorf("roster has %d units, at most %d", len(units), maxUnits)
	}
	r := Roster{byID: make(map[string]int, len(units))}
	for _, u := range units {
		if _, dup := r.byID[u.ID]; dup {
			return Roster{}, fmt.Errorf("duplicate unit id %q", u.ID)
		}
		r.byID[u.ID] = len(r.units)
		r.units = append(r.units, u)
	}
	return r, nil
}

func parseURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("bad url: %w", err)
	}
	switch {
	case u.Scheme != "http":
		return nil, errors.New("url must be http")
	case u.Host == "" || u.Hostname() == "":
		return nil, errors.New("url has no host")
	case u.User != nil:
		return nil, errors.New("url must not carry userinfo")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return nil, errors.New("url must not carry a query or fragment")
	case u.Path != "" && u.Path != "/":
		return nil, errors.New("url must not carry a path")
	}
	return u, nil
}
