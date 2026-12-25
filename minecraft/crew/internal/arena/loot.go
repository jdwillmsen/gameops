package arena

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Wave mobs drop the armour and swords they are handed, the warriors pick them
// up, and neither keep_on_death nor item_lock stops it. Turning mob loot off
// for the fight is what does. The objective marks a rule the director turned
// off, so one that was killed before putting it back is repaired by the next
// fight or reset.
const lootMarker = "arenalootoff"

// lootTries bounds how often a command is repeated while its reply is not seen.
const lootTries = 10

var mobLootRule = regexp.MustCompile(`(?i)\bdomobloot\s*=\s*(true|false)`)

// The replies are the server's own wording; each set covers every answer the
// command has, so a repeat that finds its work done still counts.
var (
	markerAdded   = []string{"Added new objective '" + lootMarker + "'", "An objective with the name '" + lootMarker + "' already exists"}
	markerMissing = "No objective was found by the name '" + lootMarker + "'"
	markerFound   = "Set [" + lootMarker + "]"
	markerRemoved = []string{"Removed objective '" + lootMarker + "'", markerMissing}
)

func mobLootSet(value string) string { return "Game rule domobloot has been updated to " + value }

// ask repeats a command until one of the wanted replies is in what the console
// returns. That window holds whatever the server logged first, so unrelated
// lines can stand where the reply should be.
func (d *Director) ask(exec func(string) (string, error), cmd string, recognised func(string) bool) (string, error) {
	var out string
	for range lootTries {
		var err error
		if out, err = exec(cmd); err != nil {
			return "", err
		}
		if recognised(out) {
			return out, nil
		}
	}
	return "", fmt.Errorf("%w to %q (last %q)", errNoReply, cmd, strings.TrimSpace(out))
}

var errNoReply = errors.New("no recognised reply")

func anyOf(wanted ...string) func(string) bool {
	return func(out string) bool {
		for _, w := range wanted {
			if strings.Contains(out, w) {
				return true
			}
		}
		return false
	}
}

func (d *Director) stopMobLoot() error {
	if d.KeepMobLoot {
		return nil
	}
	err := d.turnMobLootOff()
	// Spare gear is a nuisance, not a reason to refuse the fight.
	if errors.Is(err, errNoReply) {
		d.logf("arena: error: cannot stop mob loot, wave mobs may drop gear: %v", err)
		return nil
	}
	return err
}

func (d *Director) turnMobLootOff() error {
	out, err := d.ask(d.exec, "gamerule domobloot", mobLootRule.MatchString)
	if err != nil {
		return err
	}
	// A rule someone else turned off gets no marker and is left off.
	if strings.EqualFold(mobLootRule.FindStringSubmatch(out)[1], "false") {
		return nil
	}
	// Without the marker nothing would turn the rule back on, so it comes first.
	if _, err := d.ask(d.exec, "scoreboard objectives add "+lootMarker+" dummy", anyOf(markerAdded...)); err != nil {
		return err
	}
	_, err = d.ask(d.exec, "gamerule domobloot false", anyOf(mobLootSet("false")))
	return err
}

// restoreMobLoot goes past an interrupt, as the rest of a fight's cleanup does.
// Setting a score asks for the marker with a one-line answer either way, which
// listing the objectives does not give.
func (d *Director) restoreMobLoot() error {
	out, err := d.ask(d.Console.Exec, "scoreboard players set director "+lootMarker+" 1", anyOf(markerFound, markerMissing))
	if err != nil || strings.Contains(out, markerMissing) {
		return err
	}
	if _, err := d.ask(d.Console.Exec, "gamerule domobloot true", anyOf(mobLootSet("true"))); err != nil {
		return err
	}
	_, err = d.ask(d.Console.Exec, "scoreboard objectives remove "+lootMarker, anyOf(markerRemoved...))
	return err
}
