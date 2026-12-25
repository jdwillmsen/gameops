package arena

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// homesFile is where the squad stood before it was moved, kept on disk so a
// run that dies without cleaning up does not lose the way back.
type homesFile struct {
	Lab   string               `json:"lab"`
	Homes map[string]UnitPlace `json:"homes"`
}

// homes returns where every warrior belongs, and whether any of it was left
// by an earlier run that never brought the squad back. A unit that run moved
// keeps its recorded place: where it stands now is in the End.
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
			t.logf("arena: reusing the homes an earlier run left in %s", t.StateFile)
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
	return h, left, t.saveHomes(h)
}

// saveHomes writes the file whole or not at all, and removes it once nobody
// is left to bring back.
func (t *DragonTest) saveHomes(h homesFile) error {
	if t.StateFile == "" {
		return nil
	}
	if len(h.Homes) == 0 {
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
