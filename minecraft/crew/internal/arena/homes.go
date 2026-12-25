package arena

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// homesFile is where each unit still away stood before it was moved, kept on
// disk so a run that dies without cleaning up does not lose the way back.
type homesFile struct {
	Lab      string               `json:"lab"`
	Homes    map[string]UnitPlace `json:"homes"`
	// Leftover says the dragon may be one a run left wounded, whoever is
	// still away. It is nil in files written without it, where a unit still
	// away was the only sign.
	Leftover *bool                `json:"leftover_dragon,omitempty"`
}

// homes returns where every warrior belongs, and whether an earlier run may
// have left its dragon wounded. A unit such a run moved keeps its recorded
// place: where it stands now is in the End.
func (t *DragonTest) homes() (homesFile, bool, error) {
	h := homesFile{Lab: t.Lab, Homes: map[string]UnitPlace{}}
	left := false
	if t.StateFile != "" {
		data, err := os.ReadFile(t.StateFile)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return h, false, fmt.Errorf("arena: read the squad's homes: %w", err)
		default:
			if err := json.Unmarshal(data, &h); err != nil || h.Lab != t.Lab {
				return h, false, fmt.Errorf("arena: %s does not hold this lab's homes; move it away once the squad is where it belongs", t.StateFile)
			}
			left = len(h.Homes) > 0
			if h.Leftover != nil {
				left = *h.Leftover
			}
			if len(h.Homes) > 0 {
				t.logf("arena: reusing the homes an earlier run left in %s", t.StateFile)
			}
		}
	}
	for _, name := range t.Warriors {
		if _, ok := h.Homes[name]; ok {
			continue
		}
		p, err := t.locate(name)
		if err != nil {
			return h, false, err
		}
		if _, ok := dimensionNames[p.Dimension]; !ok {
			return h, false, fmt.Errorf("arena: %s is in an unknown dimension", name)
		}
		h.Homes[name] = p
	}
	// A run that dies from here on may leave a wounded dragon.
	mayLeave := true
	h.Leftover = &mayLeave
	return h, left, t.saveHomes(h)
}

// saveHomes writes the file whole or not at all, and removes it once nobody
// is left to bring back and no dragon to replace.
func (t *DragonTest) saveHomes(h homesFile) error {
	if t.StateFile == "" {
		return nil
	}
	if len(h.Homes) == 0 && (h.Leftover == nil || !*h.Leftover) {
		if err := os.Remove(t.StateFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("arena: forget the squad's homes: %w", err)
		}
		return nil
	}
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(t.StateFile), 0o700); err != nil {
		return fmt.Errorf("arena: keep the squad's homes: %w", err)
	}
	tmp := t.StateFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("arena: keep the squad's homes: %w", err)
	}
	if err := os.Rename(tmp, t.StateFile); err != nil {
		return fmt.Errorf("arena: keep the squad's homes: %w", err)
	}
	return nil
}
