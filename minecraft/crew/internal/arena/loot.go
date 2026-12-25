package arena

import (
	"regexp"
	"strings"
)

// Wave mobs drop the armour and swords they are handed, the warriors pick them
// up, and neither keep_on_death nor item_lock stops it. Turning mob loot off
// for the fight is what does. The objective marks a rule the director turned
// off, so one that was killed before putting it back is repaired by the next
// fight or reset.
const lootMarker = "arenalootoff"

var mobLootRule = regexp.MustCompile(`(?i)\bdomobloot\s*=\s*(true|false)`)

func (d *Director) stopMobLoot() error {
	if d.KeepMobLoot {
		return nil
	}
	out, err := d.exec("gamerule domobloot")
	if err != nil {
		return err
	}
	m := mobLootRule.FindStringSubmatch(out)
	if m == nil {
		// Spare gear is a nuisance, not a reason to refuse the fight.
		d.logf("arena: cannot read gamerule domobloot (reply %q); wave mobs may drop gear", strings.TrimSpace(out))
		return nil
	}
	// A rule someone else turned off carries no marker and is left off.
	if strings.EqualFold(m[1], "false") {
		return nil
	}
	if _, err := d.exec("scoreboard objectives add " + lootMarker + " dummy"); err != nil {
		return err
	}
	_, err = d.exec("gamerule domobloot false")
	return err
}

// restoreMobLoot goes past an interrupt, as the rest of a fight's cleanup does.
func (d *Director) restoreMobLoot() error {
	out, err := d.Console.Exec("scoreboard objectives list")
	if err != nil || !strings.Contains(out, lootMarker) {
		return err
	}
	if _, err := d.Console.Exec("gamerule domobloot true"); err != nil {
		return err
	}
	_, err = d.Console.Exec("scoreboard objectives remove " + lootMarker)
	return err
}
