// Package appearance keeps each operator's choice of how the console looks,
// so that it follows them from one browser to another.
package appearance

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// Settings is one operator's choice. The names and values are the console's
// own, listed in web/kit/theme-boot.js.
type Settings struct {
	Theme    string `json:"theme"`
	Accent   string `json:"accent"`
	Size     string `json:"size"`
	Motion   string `json:"motion"`
	Patterns string `json:"patterns"`
}

// choices lists what each setting may be, its default first.
var choices = struct{ theme, accent, size, motion, patterns []string }{
	theme:    []string{"system", "dark", "light", "contrast"},
	accent:   []string{"blue", "green", "amber", "violet", "pink"},
	size:     []string{"default", "small", "large"},
	motion:   []string{"system", "reduce"},
	patterns: []string{"off", "on"},
}

func (s Settings) valid() bool {
	return slices.Contains(choices.theme, s.Theme) && slices.Contains(choices.accent, s.Accent) &&
		slices.Contains(choices.size, s.Size) && slices.Contains(choices.motion, s.Motion) &&
		slices.Contains(choices.patterns, s.Patterns)
}

// Store is one JSON file of settings by operator id. Operators are a handful,
// so it is read and written whole.
type Store struct {
	path string
	mu   sync.Mutex
}

// NewStore keeps the settings in appearance.json under dir.
func NewStore(dir string) *Store { return &Store{path: filepath.Join(dir, "appearance.json")} }

func (s *Store) load() (map[string]Settings, error) {
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]Settings{}, nil
	}
	if err != nil {
		return nil, err
	}
	all := map[string]Settings{}
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, fmt.Errorf("%s: %w", s.path, err)
	}
	return all, nil
}

// Get returns the operator's saved choice, and false when there is none.
func (s *Store) Get(operator string) (Settings, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load()
	if err != nil {
		return Settings{}, false, err
	}
	v, ok := all[operator]
	// A value this version no longer offers is as good as none.
	return v, ok && v.valid(), nil
}

// Put replaces the operator's choice.
func (s *Store) Put(operator string, v Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A file that cannot be read is left alone rather than overwritten.
	all, err := s.load()
	if err != nil {
		return err
	}
	all[operator] = v
	raw, err := json.Marshal(all)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".appearance-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}
