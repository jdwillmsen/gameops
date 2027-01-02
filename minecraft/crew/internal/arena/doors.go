package arena

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Door is something the server opens and shuts by setting blocks, so that
// nobody needs a lever for it.
type Door struct {
	Name  string `json:"name"`
	Group string `json:"group"`
	// Default is "open" for a door the built arena leaves open.
	Default string     `json:"default,omitempty"`
	Cells   []DoorCell `json:"cells"`
}

// DoorCell is one block, from the floor block in the arena's centre, and what
// it is when the door is open and shut.
type DoorCell struct {
	DX     int    `json:"dx"`
	DY     int    `json:"dy"`
	DZ     int    `json:"dz"`
	Open   string `json:"open"`
	Closed string `json:"closed"`
}

const (
	doorArea = "gameops_doors"
	// doorReach covers the farthest door, and doorHalf is one of the four
	// ticking areas that cover it: one area takes 100 chunks at most.
	doorReach = 96
	doorTries = 10
)

// Doors opens or shuts what is named: a door, a group or "all".
func (e *Entrance) Doors(doors []Door, name string, open bool) error {
	var picked []Door
	for _, d := range doors {
		if name == "all" || d.Name == name || d.Group == name {
			picked = append(picked, d)
		}
	}
	if len(picked) == 0 {
		var names []string
		for _, d := range doors {
			names = append(names, d.Name)
		}
		return fmt.Errorf("arena: there is no door %q; there are all, the groups and %s", name, strings.Join(names, ", "))
	}
	return e.move(picked, func(Door) bool { return open })
}

// Stop ends whatever show is running or was cut short, puts its blocks back and
// leaves every door as the arena is built.
func (e *Entrance) Stop(doors []Door) error {
	r := *e
	r.Force = true
	if err := r.Restore(); err != nil {
		return err
	}
	return e.move(doors, func(d Door) bool { return d.Default == "open" })
}

func (e *Entrance) move(doors []Door, open func(Door) bool) (err error) {
	if e.Console == nil {
		return fmt.Errorf("arena: no console")
	}
	if len(doors) == 0 {
		return nil
	}
	e.fresh()
	if err := e.acquire(); err != nil {
		return err
	}
	defer func() {
		if rerr := e.restore(); rerr != nil {
			err = errors.Join(err, rerr)
		}
	}()
	var load, unload []string
	o := e.Origin
	for i, c := range [][4]int{{-doorReach, -doorReach, -1, -1}, {0, -doorReach, doorReach, -1}, {-doorReach, 0, -1, doorReach}, {0, 0, doorReach, doorReach}} {
		load = append(load, fmt.Sprintf("tickingarea add %d 0 %d %d 0 %d %s%d", o.X+c[0], o.Z+c[1], o.X+c[2], o.Z+c[3], doorArea, i))
		unload = append(unload, fmt.Sprintf("tickingarea remove %s%d", doorArea, i))
	}
	if _, err := e.send(load...); err != nil {
		return err
	}
	defer func() {
		if _, uerr := e.send(unload...); uerr != nil {
			err = errors.Join(err, uerr)
		}
	}()
	// Every cell must be one of the two things the door can be, or this is not
	// the arena, and nothing is changed.
	for _, d := range doors {
		for _, c := range d.Cells {
			if err := e.isDoor(c); err != nil {
				return fmt.Errorf("arena: %s is not there, so nothing was changed: %w", d.Name, err)
			}
		}
	}
	var cmds []string
	for _, d := range doors {
		for _, c := range d.Cells {
			want := c.Closed
			if open(d) {
				want = c.Open
			}
			cmds = append(cmds, e.guard(fmt.Sprintf("setblock %s %s", e.at(c.DX, c.DY, c.DZ), want)))
		}
	}
	if _, err := e.send(cmds...); err != nil {
		return err
	}
	for _, d := range doors {
		for _, c := range d.Cells {
			want := c.Closed
			if open(d) {
				want = c.Open
			}
			if !e.holds(c, want) {
				return fmt.Errorf("arena: %s did not move", d.Name)
			}
		}
	}
	return e.saveWorld()
}

func (e *Entrance) holds(c DoorCell, block string) bool {
	out, err := e.send(fmt.Sprintf("testforblock %s %s", e.at(c.DX, c.DY, c.DZ), block))
	return err == nil && strings.Contains(out, "Successfully found the block")
}

// isDoor waits for the cell's chunk to load before believing it is not there.
func (e *Entrance) isDoor(c DoorCell) error {
	for try := range doorTries {
		if try > 0 {
			e.sleep(time.Second)
		}
		if err := e.stopped(); err != nil {
			return err
		}
		if e.holds(c, c.Open) || e.holds(c, c.Closed) {
			return nil
		}
	}
	return fmt.Errorf("the block at %s is neither open nor shut", e.at(c.DX, c.DY, c.DZ))
}
