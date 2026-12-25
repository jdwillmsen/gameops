package arena

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// How the dragon of a run came to be alive.
const (
	DragonAlive     = "alive"
	DragonRespawned = "respawned"
	DragonSummoned  = "summoned"
)

const (
	// The exit portal's height follows the terrain; these bound the search
	// for its rim.
	rimLowest  = 30
	rimHighest = 90
	// rimOut is how far the rim is from the portal's centre.
	rimOut = 3

	crystalTries = 3
	// respawnWait bounds the ritual, which runs from the fourth crystal
	// until the dragon appears.
	respawnWait = 90 * time.Second
)

// rimSides are the four blocks of the rim that take a crystal.
var rimSides = [4][2]int{{rimOut, 0}, {0, rimOut}, {-rimOut, 0}, {0, -rimOut}}

// rim finds the height of the exit portal's rim.
func (t *DragonTest) rim() (int, error) {
	if t.rimY != 0 {
		return t.rimY, nil
	}
	for y := rimHighest; y >= rimLowest; y-- {
		out, err := t.d.exec(inEnd(fmt.Sprintf("testforblock %d %d 0 bedrock", rimOut, y)))
		if err != nil {
			return 0, err
		}
		if strings.Contains(out, "Successfully found the block") {
			t.rimY = y
			return y, nil
		}
	}
	return 0, errors.New("the exit portal's rim was not found")
}

// respawn brings the dragon back as a player does: a unit sets an end crystal
// on each side of the exit portal.
func (t *DragonTest) respawn(ctx context.Context) (err error) {
	if t.Tasks == nil {
		return errors.New("no unit task API to place the crystals with")
	}
	y, err := t.rim()
	if err != nil {
		return err
	}
	unit := t.Warriors[0]
	for _, cmd := range []string{
		"kill @e[type=ender_crystal]",
		// A destroyed crystal leaves fire, and no crystal goes into it.
		inEnd(fmt.Sprintf("fill %d %d %d %d %d %d air replace fire", -rimOut, y+1, -rimOut, rimOut, y+1, rimOut)),
		fmt.Sprintf("give %q end_crystal %d", unit, len(rimSides)),
	} {
		if _, err := t.d.exec(cmd); err != nil {
			return err
		}
	}
	defer func() {
		_, e := t.d.exec(fmt.Sprintf("clear %q end_crystal", unit))
		if err == nil {
			err = e
		}
	}()
	for _, side := range rimSides {
		body := fmt.Sprintf(`{"template":"place_crystal","block":{"x":%d,"y":%d,"z":%d}}`, side[0], y, side[1])
		var last error
		for range crystalTries {
			if err := t.d.interrupted(); err != nil {
				return err
			}
			if last = t.Tasks.Run(ctx, unit, []byte(body)); last == nil {
				break
			}
			t.logf("arena: %s could not place a crystal: %v", unit, last)
			// It may have died or been knocked away.
			if err := t.place(unit, 0); err != nil {
				return err
			}
		}
		if last != nil {
			return fmt.Errorf("%s could not place a crystal: %w", unit, last)
		}
	}
	for start := t.d.now(); t.d.now().Sub(start) < respawnWait; {
		t.d.sleep(5 * time.Second)
		n, err := t.dragons()
		if err != nil {
			return err
		}
		if n > 0 {
			t.d.sleep(t.Settle)
			return nil
		}
	}
	return fmt.Errorf("four crystals placed and no dragon after %s", respawnWait)
}
