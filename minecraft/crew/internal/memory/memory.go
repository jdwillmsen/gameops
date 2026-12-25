// Package memory keeps the few things a unit should still know after its
// process restarts, on disk and apart for each world it has been in.
package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Death is where the unit last died.
type Death struct {
	Pos  [3]float32 `json:"pos"`
	Dim  int32      `json:"dim"`
	Lost int        `json:"lost"`
	At   time.Time  `json:"at"`
}

// Bed is the bed the unit respawns at: the cell it stands in to use it and the
// cell the bed was seen in, which is how a broken bed is noticed.
type Bed struct {
	Stand [3]int32 `json:"stand"`
	Bed   [3]int32 `json:"bed"`
}

type facts struct {
	Death *Death `json:"death,omitempty"`
	Bed   *Bed   `json:"bed,omitempty"`
}

// Store is the record, safe for concurrent use. It keeps and recalls nothing
// until SetWorld has said which world the unit is in.
type Store struct {
	mu     sync.Mutex
	path   string
	world  string
	worlds map[string]facts
	now    func() time.Time
	// unwritten is set while the disk is behind what is believed.
	unwritten bool
	aside     string
}

// Open reads the record at path, which need not exist yet. A record that does
// not parse is moved aside (see SetAside) and the store starts empty, so one bad
// file costs what it held and nothing after. A record that cannot be read at all
// is an error and is left as it is.
func Open(path string) (*Store, error) {
	s := &Store{path: path, worlds: map[string]facts{}, now: time.Now}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, fmt.Errorf("memory: %w", err)
	}
	if err := json.Unmarshal(raw, &s.worlds); err != nil {
		aside := path + ".corrupt"
		if rerr := os.Rename(path, aside); rerr != nil {
			return nil, fmt.Errorf("memory: %w", errors.Join(err, rerr))
		}
		s.aside, s.worlds = aside, nil
	}
	if s.worlds == nil {
		s.worlds = map[string]facts{}
	}
	return s, nil
}

// SetAside is where Open moved a record that did not parse, or empty.
func (s *Store) SetAside() string { return s.aside }

// SetWorld names the world the unit is in. It must not carry anything secret:
// it is written to disk.
func (s *Store) SetWorld(world string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.world = world
}

func (s *Store) RememberDeath(pos [3]float32, dim int32, lost int) error {
	return s.change(func(f *facts) bool {
		f.Death = &Death{Pos: pos, Dim: dim, Lost: lost, At: s.now()}
		return true
	})
}

func (s *Store) ForgetDeath() error {
	return s.change(func(f *facts) bool {
		had := f.Death != nil
		f.Death = nil
		return had
	})
}

// RecalledDeath is the remembered death and how long ago it was.
func (s *Store) RecalledDeath() (Death, time.Duration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.worlds[s.world].Death
	if s.world == "" || d == nil {
		return Death{}, 0, false
	}
	// A clock set back must not make an old death look like one still to come.
	return *d, max(s.now().Sub(d.At), 0), true
}

func (s *Store) RememberBed(b Bed) error {
	return s.change(func(f *facts) bool {
		if f.Bed != nil && *f.Bed == b {
			return false
		}
		f.Bed = &b
		return true
	})
}

func (s *Store) ForgetBed() error {
	return s.change(func(f *facts) bool {
		had := f.Bed != nil
		f.Bed = nil
		return had
	})
}

func (s *Store) RecalledBed() (Bed, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.worlds[s.world].Bed
	if s.world == "" || b == nil {
		return Bed{}, false
	}
	return *b, true
}

// change edits this world's facts and writes the record when edit says it
// changed them. The new facts are believed even when the write fails, and the
// next change writes them again, so a bad disk costs what a restart would forget
// and nothing else.
func (s *Store) change(edit func(*facts) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.world == "" {
		return errors.New("memory: the world is not known yet")
	}
	f := s.worlds[s.world]
	if edit(&f) {
		s.worlds[s.world] = f
	} else if !s.unwritten {
		return nil
	}
	err := write(s.path, s.worlds)
	s.unwritten = err != nil
	if err != nil {
		return fmt.Errorf("memory: %w", err)
	}
	return nil
}

// write replaces the record whole, so a crash leaves the old one or the new.
func write(path string, worlds map[string]facts) error {
	raw, err := json.Marshal(worlds)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".memory-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
