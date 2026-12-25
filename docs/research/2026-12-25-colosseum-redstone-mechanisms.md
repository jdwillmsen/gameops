# Six redstone mechanisms for the Colosseum

2026-12-25, ticket JDW-245. Builds on
[2026-10-27-bedrock-redstone-colosseum.md](2026-10-27-bedrock-redstone-colosseum.md)
and [REDSTONE.md](../../minecraft/crew/lab/colosseum/REDSTONE.md). The designs
are in `minecraft/crew/lab/redstone/` (`mechanisms.py` has every block).

## What Bedrock changes

| Point | Effect on a design | Source |
|---|---|---|
| No quasi-connectivity: a piston only takes power from something touching it | Java flush-door layouts do not port; every piston here has its power beside it | [Piston uses], [2026-10-27 research](2026-10-27-bedrock-redstone-colosseum.md) |
| A sticky piston pulls only the block on its head (slime and honey apart), not the others it pushed | A sliding leaf is one block thick, so one piston per side gives a 2-wide door at most | [Sticky piston] |
| A retracted piston can itself be pushed by another | Two stacked pistons driven in order give a two-block stroke (the dais) | this work (the dais tests) |
| An observer fires on any block update | A console `setblock` is a trigger, no player needed (tested below) | [Observer] |
| A copper bulb toggles on a redstone pulse and stays that way | A bulb remembers on or off with no wiring to hold it | [Copper bulb] |
| A sculk sensor cools down after firing, so its own piston does not retrigger it | A sensor can drive a piston directly | [Sculk sensor] |
| Placing and removing parts is a vibration | A sensor circuit has to be reset after it is built (found in testing) | this work |
| Summoning a standing armour stand, pig or item did not set a sensor off; a thrown snowball, arrow, falling sand and lightning did, and so did a pig once it walked | Test a sensor with a projectile or a walking mob | this work |

Video and blog guides for Bedrock 2x2 flush doors exist ([example][jeb]), but
none was opened and built here, so none is offered. A flush 2x2 stays an open
idea; the split gate is the doorway that is proven.

## Results

Run on a private Bedrock Dedicated Server 1.26.60.6 (flat world, no players)
with `run.py <container> --cycles 20 test`. Each mechanism is built, checked at
rest, toggled 20 times with every listed cell read by `testforblock`, then left
in each of its states while its chunks are unloaded and reloaded and while the
server restarts, and toggled 3 more times after each. The test also fails if
the triggered state already reads as true at rest. A chunk counts as unloaded
only when the server answers that it is outside the world, and a restart only
when the log shows a new start.

Three things are checked beyond the two resting states:

- the dais's level position, on the way up and on the way down, every toggle;
- the timed door's own button, pressed once by a summoned arrow and released by
  removing the arrow;
- the lamp order, once: with the repeater after bulb k taken out, only the first
  k bulbs answer, so each bulb is fed through the one before it. The wipe itself
  is too quick to watch from the console.

| # | Mechanism | Built | 20 toggles | Chunk reload | Restart |
|---|---|---|---|---|---|
| 1 | Split gate | pass | pass | pass | pass |
| 2 | Timed door | pass | pass | pass | pass |
| 3 | Boss dais | pass | pass | pass | pass |
| 4 | Sliding stair | pass | pass | pass | pass |
| 5 | Lighting wipe | pass | pass | pass | pass |
| 6 | Boss intro trip | pass | pass | pass | pass |

"Pass" means the blocks read as expected. It does not cover how it looks, or a
player or mob using it.

One miss before the pass: the trip first built already sprung, because placing
its own parts set the sensor off; the build now resets it.

## The six

Sizes are width x height x depth of what has to be kept clear or solid.
"Console" triggers are plain `setblock` commands, so the fight director or an
agent can send them; `run.py <target> --at X Y Z on|off <name>` sends them.

### 1. Split gate (`gate`)

- 8 x 6 x 3, opening 2 wide and 4 high. Eight sticky pistons hide inside a
  3-thick wall; each leaf slides into its pier.
- Trigger: console. Power blocks in a column behind each piston shut it; stone
  there opens it. It rests shut. A lever could drive the same columns but is not
  wired or tested.
- Breaks if: a power column is dug out or blown up (that side opens); anything
  immovable (chest, obsidian) sits where a leaf slides.

### 2. Timed door (`timed-door`)

- 1 x 2 doorway; the circuit runs beside the wall: 22 x 4 x 5 in all.
- Trigger: player, a wooden button on the block at the end of the delay line.
  Console: a redstone block in that block's place for 1.5 s, which is what was
  tested. Seven repeater taps hold the door open a few seconds past the pulse,
  then a torch puts the power back. No memory, so a reload cannot leave it
  stuck in a half-run cycle.
- Breaks if: the torch burns out from rapid repeated presses; water or an
  explosion takes dust or a repeater (the door then stays shut); only the held
  shut state was left across a reload and restart, not a cycle in mid-flight.

### 3. Boss dais (`dais`)

- 2 x 2 platform, 6 x 6 x 6 with its machinery. Sunk one block, level with the
  floor, or raised one above it.
- Trigger: console, in order. Up: power under the lower pistons, then beside the
  upper ones. Down: upper off, lower off, then power the upper once more so it
  reaches down and takes hold of the platform again.
- Breaks if: the commands are sent without a pause between them or out of
  order; a mob pen or chest overlaps the hidden power cells.

### 4. Sliding stair (`stair`)

- 4 steps out of a flat wall, 6 x 6 x 5 with the pistons behind it.
- Trigger: console, one power block per step, bottom step first. Folding back
  removes them top first. Retracted, the wall is flush.
- Breaks if: something immovable is placed against a step's face; a player
  stands where a step comes out (they are pushed).

### 5. Lighting wipe (`lights`)

- 5 copper bulbs 2 blocks apart, 13 x 2 x 4. Lights and goes out bulb by bulb.
- Trigger: console, any change to the one block the observer watches. Each
  change flips every bulb, so lit and unlit alternate.
- Breaks if: the watched block is changed by something else (a repair, an
  explosion), which flips the phase; a director that cares should read a bulb
  first.

### 6. Boss intro trip (`arm`) and sequence

- 7 x 2 x 5. A sculk sensor fires a piston that knocks a redstone block one
  place along; the block's position is the memory.
- Trigger: player or mob walking within 8 blocks. The test uses a thrown
  snowball; a walking pig was seen to trip it twice (not counted toward the 20).
  No player has walked it.
- Reset: console, clear the moved block and put it back.
- Breaks if: anything else makes a vibration nearby (fights, pistons, doors),
  so arm it only when the arena is quiet. Wool between the sensor and the
  walker hides them.
- `run.py <target> --at X Y Z intro` puts the gate, lights, dais and trip back to their
  start, refuses if one will not reset, waits for it, shuts the gate, wipes
  the lights, raises the dais in two strokes with sound and particles, and shows
  a title. On the same server it ran three times in a row, each ending gate shut, bulbs lit, dais raised.
  A pig standing on the dais was carried down, flush, raised and down again
  (one run).

## Placing it later

Not built in the crew lab: it is running a memory test until about 16:10 UTC on
27 December.

One command builds all six as a showroom just south of the Colosseum, on top of
the grass, outside the Colosseum's box (z -864..-653):

```
python3 minecraft/crew/lab/redstone/run.py \
  k8s:jdwillmsen-prd/jdwillmsen-crew-lab-prd-minecraft-bedrock-0 --confirm-lab --at -420 64 -628 build
```

It clears the six boxes between x -423 and -254, y 64..71, z -632..-623, and
stops, listing what is there, if a box holds anything but air or its own parts
(`--overwrite` clears it anyway). That check reads every cell
of every box, so allow some minutes for it in the lab. `remove` in place of `build` clears them again
(to air; the grass at y 63 is not touched). `on`, `off` and `intro` write only
where the mechanism is found built. Ticking areas are removed on the way out,
and `clean` removes any a killed run left behind. It cannot tell those from the
areas of a run still going, so it lists them and stops unless `--any-run` is
given.

Where each would go inside the arena, once the showroom is accepted. None of
these is drawn into `colosseum.py` yet, and each needs checking against the
blocks already there:

| Mechanism | Colosseum spot |
|---|---|
| Split gate | the east sally port, in place of its iron double door |
| Timed door | the treasury's entrance |
| Boss dais | arena centre; its machinery reaches 4 below the sand, into the space over the hall of champions |
| Sliding stair | a wall of the hall of champions |
| Lighting wipe | the front of the royal box |
| Trip | under the floor just inside the start gate |

## Walkthrough (closes the ticket)

Run `build` above, `/tp @s -420 66 -640`, then walk east. An agent sends the
console steps when asked (the same command, with the words in the table in place
of `build`); only the door has a button.

| Stop | x | Do | Look for |
|---|---|---|---|
| Timed door | -420 | press the button on the delay line | opens, then shuts itself |
| Sliding stair | -388 | `on stair`, `off stair` | steps come out in turn, wall is flush after |
| Split gate | -356 | `on gate`, `off gate` | leaves vanish into the piers |
| Lighting wipe | -324 | `on lights`, `off lights` | bulbs run on, then off |
| Boss dais | -292 | `on dais`, `off dais` | pit, floor, podium |
| Intro | -260 | start `intro`, step near the sensor | gate shuts, lights run, dais rises |

## Not tested

A real player (button, walking, being pushed); a player on the dais; anything on the stair
while it moves; explosion or fight damage; a chunk unload or restart in
the middle of a movement; Bedrock versions other than 1.26.60.6; anything inside
the Colosseum.

[Piston]: https://minecraft.wiki/w/Piston
[Piston uses]: https://minecraft.wiki/w/Tutorial:Piston_uses
[Observer]: https://minecraft.wiki/w/Observer
[Copper bulb]: https://minecraft.wiki/w/Copper_Bulb
[Sticky piston]: https://minecraft.wiki/w/Sticky_Piston
[Sculk sensor]: https://minecraft.wiki/w/Sculk_Sensor
[jeb]: https://www.youtube.com/watch?v=Q6aCAFLHpWM
