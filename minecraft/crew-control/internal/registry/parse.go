package registry

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/ledger"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/roster"
)

const (
	KindLab = "lab"
	// kindFWB is the live world. It is refused here, in code, so that no edit
	// of the declaration alone can put a unit on it.
	kindFWB = "fwb"

	VisibilityPublic    = "public"
	VisibilityOperators = "operators"

	maxWorlds       = 8
	maxWorldNameLen = 40
)

var (
	worldIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)
	rolePattern    = regexp.MustCompile(`^[a-z][a-z_-]{0,15}$`)
	squadPattern   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`)
	placePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

// Server is where a world's game server listens. It is for units and the
// controller, never for a public answer.
type Server struct {
	Host string `yaml:"host"`
	Port int    `yaml:"port"`
}

// World is one declared world.
type World struct {
	ID, Name, Kind string
	Server         Server
	Level, WorldDB string
	KitRev         string
	Places         []ledger.Place
	ReturnPlace    string
	Visibility     string
	Operators      []string
}

// Snapshot is one declaration, read whole. It is never changed once built.
type Snapshot struct {
	Roster roster.Roster
	Worlds []World
	// Rev identifies the declaration's content.
	Rev string
	// Complete says every unit is listed, stopped ones included, which is
	// true of a registry file and not of CREW_UNITS.
	Complete bool
	// impliedWorld says the worlds came from CREW_UNITS, which is a guess, so
	// that leaving one is not a move.
	impliedWorld bool
}

// World returns the declared world with this id.
func (s *Snapshot) World(id string) (World, bool) {
	i := slices.IndexFunc(s.Worlds, func(w World) bool { return w.ID == id })
	if i < 0 {
		return World{}, false
	}
	return s.Worlds[i], true
}

type fileWorld struct {
	ID          string   `yaml:"id"`
	Name        string   `yaml:"name"`
	Kind        string   `yaml:"kind"`
	Server      Server   `yaml:"server"`
	Level       string   `yaml:"level"`
	WorldDB     string   `yaml:"world_db"`
	KitRev      string   `yaml:"kit_rev"`
	Places      []any    `yaml:"places"`
	ReturnPlace string   `yaml:"return_place"`
	Visibility  string   `yaml:"visibility"`
	Operators   []string `yaml:"operators"`
}

type fileUnit struct {
	ID        string `yaml:"id"`
	Name      string `yaml:"name"`
	World     string `yaml:"world"`
	URL       string `yaml:"url"`
	Player    string `yaml:"player"`
	Role      string `yaml:"role"`
	Squad     string `yaml:"squad"`
	SquadRole string `yaml:"squad_role"`
	Retire    bool   `yaml:"retire"`
	Stopped   bool   `yaml:"stopped"`
}

type file struct {
	Worlds []fileWorld `yaml:"worlds"`
	Units  []fileUnit  `yaml:"units"`
}

// Parse reads a whole registry file. Any fault refuses all of it: a partly
// applied declaration would retire the units it failed to read.
func Parse(raw []byte) (*Snapshot, error) {
	var in file
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	// A misspelt key would otherwise read as that setting being off.
	dec.KnownFields(true)
	if err := dec.Decode(&in); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("registry is empty")
		}
		return nil, fmt.Errorf("registry is not valid: %w", err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("registry has more than one document")
	}
	if len(in.Worlds) == 0 || len(in.Worlds) > maxWorlds {
		return nil, fmt.Errorf("registry needs 1 to %d worlds, has %d", maxWorlds, len(in.Worlds))
	}

	snap := &Snapshot{Rev: rev(raw), Complete: true}
	for _, fw := range in.Worlds {
		w, err := parseWorld(fw)
		if err != nil {
			return nil, err
		}
		if _, dup := snap.World(w.ID); dup {
			return nil, fmt.Errorf("duplicate world id %q", w.ID)
		}
		snap.Worlds = append(snap.Worlds, w)
	}

	// An empty list reads far more like a broken render than like every
	// unit retiring at once.
	if len(in.Units) == 0 {
		return nil, errors.New("registry declares no units")
	}
	units := make([]roster.Unit, 0, len(in.Units))
	names := map[string]string{}
	for _, fu := range in.Units {
		if _, ok := snap.World(fu.World); !ok {
			return nil, fmt.Errorf("unit %s: world %q is not declared", fu.ID, fu.World)
		}
		u, err := roster.NewUnit(fu.ID, fu.Name, fu.URL, fu.Player, fu.World)
		if err != nil {
			return nil, err
		}
		// The address is what is actually driven.
		if marksFWB(u.URL.Host) {
			return nil, fmt.Errorf("unit %s: a url on the fwb world is not allowed", u.ID)
		}
		// Player names match without regard to case on the server.
		key := strings.ToLower(u.Name)
		if other, dup := names[key]; dup {
			return nil, fmt.Errorf("units %s and %s share the name %q", other, u.ID, u.Name)
		}
		names[key] = u.ID
		for _, f := range []struct {
			field, value string
			shape        *regexp.Regexp
		}{{"role", fu.Role, rolePattern}, {"squad", fu.Squad, squadPattern}, {"squad_role", fu.SquadRole, rolePattern}} {
			if f.value != "" && !f.shape.MatchString(f.value) {
				return nil, fmt.Errorf("unit %s %s %q must match %s", u.ID, f.field, f.value, f.shape)
			}
		}
		u.Role, u.Squad, u.SquadRole, u.Retire, u.Stopped = fu.Role, fu.Squad, fu.SquadRole, fu.Retire, fu.Stopped
		units = append(units, u)
	}
	r, err := roster.New(units)
	if err != nil {
		return nil, err
	}
	snap.Roster = r
	return snap, nil
}

// marksFWB reports a field that names the live world, whatever kind the entry
// claims to be.
func marksFWB(fields ...string) bool {
	return slices.ContainsFunc(fields, func(f string) bool { return strings.Contains(strings.ToLower(f), kindFWB) })
}

func parseWorld(fw fileWorld) (World, error) {
	fail := func(format string, args ...any) (World, error) {
		return World{}, fmt.Errorf("world %q: "+format, append([]any{fw.ID}, args...)...)
	}
	if !worldIDPattern.MatchString(fw.ID) {
		return fail("id must match %s", worldIDPattern)
	}
	if n := utf8.RuneCountInString(fw.Name); n == 0 || n > maxWorldNameLen {
		return fail("name must be 1 to %d characters", maxWorldNameLen)
	}
	if marksFWB(fw.ID, fw.Name, fw.Level, fw.Server.Host, fw.WorldDB) {
		return fail("anything marking the fwb world is not allowed")
	}
	switch fw.Kind {
	case KindLab:
	case kindFWB:
		return fail("kind fwb is not allowed")
	default:
		return fail("kind must be %q", KindLab)
	}
	if fw.Visibility == "" {
		fw.Visibility = VisibilityPublic
	}
	if fw.Visibility != VisibilityPublic && fw.Visibility != VisibilityOperators {
		return fail("visibility must be %q or %q", VisibilityPublic, VisibilityOperators)
	}
	if fw.Server.Port < 0 || fw.Server.Port > 65535 {
		return fail("server port is out of range")
	}
	w := World{ID: fw.ID, Name: fw.Name, Kind: fw.Kind, Server: fw.Server, Level: fw.Level, WorldDB: fw.WorldDB,
		KitRev: fw.KitRev, ReturnPlace: fw.ReturnPlace, Visibility: fw.Visibility, Operators: fw.Operators}
	if len(fw.Places) > 0 {
		// The same shape and checks as CREW_PLACES, so one list serves both.
		j, err := json.Marshal(fw.Places)
		if err != nil {
			return fail("places: %v", err)
		}
		if w.Places, err = ledger.ParseSeed(string(j)); err != nil {
			return fail("places: %w", err)
		}
	}
	if w.ReturnPlace != "" {
		if !placePattern.MatchString(w.ReturnPlace) {
			return fail("return_place must match %s", placePattern)
		}
		if w.Places != nil && !slices.ContainsFunc(w.Places, func(p ledger.Place) bool { return p.ID == w.ReturnPlace }) {
			return fail("return_place %q is not one of its places", w.ReturnPlace)
		}
	}
	return w, nil
}
