package arena

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// lootConsole keeps the gamerule and the marker objective the way a server
// would, on top of the run simulator.
type lootConsole struct {
	*sim
	loot, marker bool
	cmds         []string
	lootAtSpawn  []bool
	// noise is how many times each command is answered by other log lines.
	noise int
	seen  map[string]int
}

// Exec answers in the server's wording. While a command still has noise left,
// only unrelated lines are in the reply window.
func (c *lootConsole) Exec(cmd string) (string, error) {
	c.cmds = append(c.cmds, cmd)
	reply, mine := c.reply(cmd)
	if !mine {
		if strings.Contains(cmd, " run summon ") {
			c.lootAtSpawn = append(c.lootAtSpawn, c.loot)
		}
		return c.sim.Exec(cmd)
	}
	if c.seen == nil {
		c.seen = map[string]int{}
	}
	c.seen[cmd]++
	if c.seen[cmd] <= c.noise {
		return "[2026-12-25 06:00:00:000 INFO] Player Spawned: Rusty", nil
	}
	return reply, nil
}

func (c *lootConsole) reply(cmd string) (string, bool) {
	missing := "No objective was found by the name '" + lootMarker + "'"
	switch cmd {
	case "gamerule domobloot":
		return fmt.Sprintf("domobloot = %v", c.loot), true
	case "gamerule domobloot true", "gamerule domobloot false":
		c.loot = strings.HasSuffix(cmd, "true")
		return fmt.Sprintf("Game rule domobloot has been updated to %v", c.loot), true
	case "scoreboard objectives add " + lootMarker + " dummy":
		had := c.marker
		c.marker = true
		if had {
			return "An objective with the name '" + lootMarker + "' already exists", true
		}
		return "Added new objective '" + lootMarker + "' successfully", true
	case "scoreboard players set director " + lootMarker + " 1":
		if !c.marker {
			return missing, true
		}
		return "Set [" + lootMarker + "] for director to 1", true
	case "scoreboard objectives remove " + lootMarker:
		had := c.marker
		c.marker = false
		if !had {
			return missing, true
		}
		return "Removed objective '" + lootMarker + "' successfully", true
	}
	return "", false
}

func TestRunStopsMobLootForTheFightOnly(t *testing.T) {
	cases := []struct {
		name               string
		loot, marker, keep bool
		atSpawn, after     bool
		noise              int
	}{
		{name: "loot on", loot: true, atSpawn: false, after: true},
		{name: "kept by flag", loot: true, keep: true, atSpawn: true, after: true},
		{name: "off before the run", loot: false, atSpawn: false, after: false},
		{name: "left off by a killed run", marker: true, atSpawn: false, after: true},
		{name: "other lines before every reply", loot: true, noise: 3, atSpawn: false, after: true},
		{name: "other lines before a killed run's repair", marker: true, noise: 3, atSpawn: false, after: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &lootConsole{sim: newSim(), loot: tc.loot, marker: tc.marker, noise: tc.noise}
			d := newDirector(&FakeConsole{}, testBook(wave("one", "zombie", 2, 1, 1)), newFakeClock())
			d.Console, d.KeepMobLoot = c, tc.keep
			if _, err := d.Run(); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(c.lootAtSpawn) == 0 || slices.Contains(c.lootAtSpawn, !tc.atSpawn) {
				t.Errorf("mob loot at each spawn = %v, want %v", c.lootAtSpawn, tc.atSpawn)
			}
			if c.loot != tc.after || c.marker {
				t.Errorf("after the run: loot %v marker %v, want %v and false", c.loot, c.marker, tc.after)
			}
			kill := slices.Index(c.cmds, killWaveCommand())
			if on := slices.Index(c.cmds, "gamerule domobloot true"); on >= 0 && on < kill {
				t.Error("loot was turned on before the leftover mobs were killed")
			}
		})
	}
}

func TestResetTurnsMobLootBackOn(t *testing.T) {
	c := &lootConsole{sim: newSim(), marker: true}
	if err := (&Director{Console: c}).Reset(); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if !c.loot || c.marker {
		t.Errorf("loot %v marker %v after reset", c.loot, c.marker)
	}
}

func TestRestoreReportsAReplyItNeverSaw(t *testing.T) {
	c := &lootConsole{sim: newSim(), marker: true, noise: lootTries}
	err := (&Director{Console: c}).Reset()
	if err == nil || !strings.Contains(err.Error(), "no recognised reply") {
		t.Fatalf("Reset = %v, want the missing reply reported", err)
	}
}
