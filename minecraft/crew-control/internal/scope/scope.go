// Package scope says which worlds and units one request may read: a world kept
// for operators is left out for anyone else, and world= narrows the rest.
package scope

import (
	"net/http"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

type World struct {
	ID string
	// Private worlds are for signed-in operators.
	Private bool
}

// Source is read afresh for every answer, so a registry reload or a lapsed
// session takes effect on streams already open.
type Source struct {
	Worlds func() []World
	// UnitWorld is the world a unit plays in, or last played in.
	UnitWorld func(id string) (string, bool)
	Signed    func(*http.Request) bool
}

// Scope is one request's view. The zero value shows everything.
type Scope struct {
	want string
	// public is the worlds an anonymous reader may see, nil for an operator.
	// It lists what may be shown, not what may not, so that a world taken out
	// of the registry stays hidden with its history.
	public    map[string]bool
	visible   int
	unitWorld func(string) (string, bool)
	// partial is true when some declared world is closed to this reader, so a
	// unit whose world nothing knows may have been in one of those.
	partial bool
}

func (s *Source) Of(r *http.Request) Scope {
	// A world= with no value names no world, and narrows nothing.
	out := Scope{want: r.URL.Query().Get("world"), unitWorld: s.UnitWorld}
	signed := s.Signed != nil && s.Signed(r)
	if !signed {
		out.public = map[string]bool{}
	}
	for _, w := range s.Worlds() {
		if !signed {
			if w.Private {
				out.partial = true
				continue
			}
			out.public[w.ID] = true
		}
		out.visible++
	}
	return out
}

// Func gives a route its scope. A nil one filters nothing.
type Func func(*http.Request) Scope

func (f Func) Of(r *http.Request) Scope {
	if f == nil {
		return Scope{}
	}
	return f(r)
}

// All reports that nothing is filtered out.
func (s Scope) All() bool { return s.want == "" && s.public == nil }

// Asked is the world the request named, empty when it named none.
func (s Scope) Asked() string { return s.want }

// Mixed reports that more than one world is visible and none was picked, when
// positions would be mixed.
func (s Scope) Mixed() bool { return s.want == "" && s.visible > 1 }

func (s Scope) World(w string) bool {
	return (s.public == nil || s.public[w]) && (s.want == "" || w == s.want)
}

// Unit is whether a unit is in scope. One whose world nothing knows is taken
// to be in the default world when no declared world is closed to the reader,
// which is where everything recorded before there were worlds happened. When
// one is closed, that unit may have been in it and stays hidden.
func (s Scope) Unit(id string) bool {
	if s.All() {
		return true
	}
	if s.unitWorld != nil {
		if known, ok := s.unitWorld(id); ok {
			return s.World(known)
		}
	}
	// A unit nothing knows the world of may have been in a world this
	// reader may not see.
	if s.partial {
		return false
	}
	return s.World(roster.DefaultWorld)
}

// Row is whether something recorded about a unit is in scope, by the world it
// was recorded in when it says.
func (s Scope) Row(unit, world string) bool {
	if world != "" {
		return s.World(world)
	}
	return s.Unit(unit)
}
