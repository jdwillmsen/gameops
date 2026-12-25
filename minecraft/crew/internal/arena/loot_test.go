package arena

import (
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
}

func (c *lootConsole) Exec(cmd string) (string, error) {
	c.cmds = append(c.cmds, cmd)
	switch cmd {
	case "gamerule domobloot":
		if c.loot {
			return "domobloot = true", nil
		}
		return "domobloot = false", nil
	case "gamerule domobloot true", "gamerule domobloot false":
		c.loot = strings.HasSuffix(cmd, "true")
		return "", nil
	case "scoreboard objectives add " + lootMarker + " dummy":
		c.marker = true
		return "", nil
	case "scoreboard objectives remove " + lootMarker:
		c.marker = false
		return "", nil
	case "scoreboard objectives list":
		if c.marker {
			return "- " + lootMarker + ": displays as '" + lootMarker + "'", nil
		}
		return "There are no objectives on the scoreboard", nil
	}
	if strings.Contains(cmd, " run summon ") {
		c.lootAtSpawn = append(c.lootAtSpawn, c.loot)
	}
	return c.sim.Exec(cmd)
}

func TestRunStopsMobLootForTheFightOnly(t *testing.T) {
	cases := []struct {
		name               string
		loot, marker, keep bool
		atSpawn, after     bool
	}{
		{name: "loot on", loot: true, atSpawn: false, after: true},
		{name: "kept by flag", loot: true, keep: true, atSpawn: true, after: true},
		{name: "off before the run", loot: false, atSpawn: false, after: false},
		{name: "left off by a killed run", marker: true, atSpawn: false, after: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &lootConsole{sim: newSim(), loot: tc.loot, marker: tc.marker}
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
