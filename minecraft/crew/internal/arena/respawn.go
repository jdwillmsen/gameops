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

	// orbRadius covers the rim and the orbs that would drift onto it.
	orbRadius    = 12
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
	silent := 0
	for y := rimHighest; y >= rimLowest; y-- {
		if err := t.d.interrupted(); err != nil {
			return 0, err
		}
		// An unheard height may be the rim, so it is waited for before the next.
		out, err := ExecPatiently(t.Console, inEnd(fmt.Sprintf("testforblock %d %d 0 bedrock", rimOut, y)))
		if errors.Is(err, ErrNoReply) {
			t.logf("%v", err)
			if silent++; silent == replyTries {
				return 0, err
			}
			continue
		}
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
		// A dead dragon's breath stays where it fell, on the portal.
		"kill @e[type=area_effect_cloud]",
	} {
		if _, err := t.d.exec(cmd); err != nil {
			return err
		}
	}
	// The unit is protected only while it places, so the fight is unchanged.
	defer func() {
		// Sent even when the run was interrupted.
		was := t.d.cleaning
		t.d.cleaning = true
		defer func() { t.d.cleaning = was }()
		for _, cmd := range []string{
			fmt.Sprintf("clear %s end_crystal", fighter(unit)),
			fmt.Sprintf("effect %s resistance 0", fighter(unit)),
		} {
			if _, e := t.d.exec(cmd); err == nil {
				err = e
			}
		}
	}()
	for _, side := range rimSides {
		body := fmt.Sprintf(`{"template":"place_crystal","block":{"x":%d,"y":%d,"z":%d}}`, side[0], y, side[1])
		var last error
		for range crystalTries {
			if err := t.d.interrupted(); err != nil {
				return err
			}
			// Both are lost to a death, so each try gets them again.
			for _, cmd := range []string{
				fmt.Sprintf("effect %s resistance %d 255 true", fighter(unit), int(taskWait.Seconds())),
				fmt.Sprintf("clear %s end_crystal", fighter(unit)),
				fmt.Sprintf("give %s end_crystal 1", fighter(unit)),
				// A killed dragon's experience lies round the portal, and a
				// crystal is refused where anything overlaps it.
				inEnd(fmt.Sprintf("kill @e[type=xp_orb,x=0,y=%d,z=0,r=%d]", y, orbRadius)),
			} {
				if _, err := t.d.exec(cmd); err != nil {
					return err
				}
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
