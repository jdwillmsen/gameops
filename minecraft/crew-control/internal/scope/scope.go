// Package scope says which worlds and units one request may read: a world kept
// for operators is left out for anyone else, and world= narrows the rest.
package scope

import "net/http"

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
	asked     bool
	want      string
	hidden    map[string]bool
	visible   int
	unitWorld func(string) (string, bool)
}

func (s *Source) Of(r *http.Request) Scope {
	q := r.URL.Query()
	out := Scope{asked: q.Has("world"), want: q.Get("world"), unitWorld: s.UnitWorld}
	signed := s.Signed != nil && s.Signed(r)
	for _, w := range s.Worlds() {
		if w.Private && !signed {
			if out.hidden == nil {
				out.hidden = map[string]bool{}
			}
			out.hidden[w.ID] = true
			continue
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
func (s Scope) All() bool { return !s.asked && len(s.hidden) == 0 }

// Asked is the world the request named, empty when it named none.
func (s Scope) Asked() string { return s.want }

// Mixed reports that more than one world is visible and none was picked, when
// positions would be mixed.
func (s Scope) Mixed() bool { return !s.asked && s.visible > 1 }

func (s Scope) World(w string) bool {
	return !s.hidden[w] && (!s.asked || w == s.want)
}

// Unit is whether a unit is in scope. One whose world nothing knows may have
// played in a private world.
func (s Scope) Unit(id string) bool {
	if s.All() {
		return true
	}
	if s.unitWorld != nil {
		if w, ok := s.unitWorld(id); ok {
			return s.World(w)
		}
	}
	return false
}

// Row is whether something recorded about a unit is in scope, by the world it
// was recorded in when it says.
func (s Scope) Row(unit, world string) bool {
	if world != "" {
		return s.World(world)
	}
	return s.Unit(unit)
}
