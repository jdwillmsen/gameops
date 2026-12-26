// Package drain holds whether crew-control is taking a unit out of service.
// A draining unit starts no work of its own; a parked one has also left the
// world and does not go back. The controller is the authority: the unit only
// remembers what it last said, so that a restart of either side changes
// nothing.
package drain

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	// Header is what a poll answer carries. A controller that predates
	// draining sends none, which reads as not draining.
	Header = "X-Crew-Drain"

	// The values of Header. Any other, such as "unknown" from a controller
	// that has not read its records yet, changes nothing.
	Off   = "off"
	Drain = "drain"
	Leave = "leave"

	// PhaseDraining and PhaseParked are what Phase reports.
	PhaseDraining = "draining"
	PhaseParked   = "parked"
)

// Switch is safe for concurrent use. The nil Switch is never draining.
type Switch struct {
	path string
	log  func(error)

	mu   sync.Mutex
	mode string
	// changed is closed and replaced on every change of mode.
	changed chan struct{}
}

// Open reads what an earlier process was last told from path. A unit never
// drained has no file there, and none is written for it. A file that cannot be
// read or written is reported and the unit goes by the controller alone.
func Open(path string, log func(error)) *Switch {
	s := &Switch{path: path, log: log, mode: Off, changed: make(chan struct{})}
	if path == "" {
		return s
	}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		s.report(fmt.Errorf("read drain record: %w", err))
	default:
		if m := strings.TrimSpace(string(b)); m == Drain || m == Leave {
			s.mode = m
		} else {
			s.report(errors.New("drain record holds neither drain nor leave"))
		}
	}
	return s
}

// Apply takes the controller's word.
func (s *Switch) Apply(value string) {
	if s == nil || value != Off && value != Drain && value != Leave {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mode == value {
		return
	}
	s.mode = value
	s.save()
	close(s.changed)
	s.changed = make(chan struct{})
}

// save must be called with mu held.
func (s *Switch) save() {
	if s.path == "" {
		return
	}
	if s.mode == Off {
		if err := os.Remove(s.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.report(fmt.Errorf("remove drain record: %w", err))
		}
		return
	}
	if err := writeAtomic(s.path, s.mode); err != nil {
		s.report(fmt.Errorf("write drain record: %w", err))
	}
}

func writeAtomic(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".drain-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(content)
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

func (s *Switch) report(err error) {
	if s.log != nil {
		s.log(err)
	}
}

func (s *Switch) read() (string, <-chan struct{}) {
	if s == nil {
		return Off, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode, s.changed
}

// Draining says the unit is being taken out of service, parked or not.
func (s *Switch) Draining() bool {
	m, _ := s.read()
	return m != Off
}

// Parked says the unit is to stay out of the world.
func (s *Switch) Parked() bool {
	m, _ := s.read()
	return m == Leave
}

// Phase is what the unit says of itself, empty when it is in service.
func (s *Switch) Phase() string {
	switch m, _ := s.read(); m {
	case Drain:
		return PhaseDraining
	case Leave:
		return PhaseParked
	}
	return ""
}

// Admit holds a parked unit out of the world, and ends its session when it is
// parked. It is a presence.Gate.
func (s *Switch) Admit(ctx context.Context) (context.Context, context.CancelFunc, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		mode, changed := s.read()
		if mode != Leave {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	sess, cancel := context.WithCancel(ctx)
	go func() {
		for {
			mode, changed := s.read()
			if mode == Leave {
				cancel()
				return
			}
			select {
			case <-changed:
			case <-sess.Done():
				return
			}
		}
	}()
	return sess, cancel, nil
}

// Connected is part of presence.Gate; the switch keeps no connection state.
func (s *Switch) Connected(bool) {}
