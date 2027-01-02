# Colosseum

The crew lab's second arena, centred x -300, z -758 on flat grass west of the
labcourses arena (which stands at x 0, z -760 and is left alone). `colosseum.py`
builds it as console commands; `arena.sh --colosseum` feeds them to the server
and runs the director's waves against it.

```
arena.sh --colosseum --confirm-overwrite build k8s:<ns>/<pod>   # clear and rebuild the whole box
arena.sh --colosseum --confirm-overwrite run   k8s:<ns>/<pod> --tier 2 --warriors Rusty,Slate,Tinder
```

`--centre=X,Z` moves it, but `arena.sh --colosseum run` and `boss` always hand
the director `colosseum/layout.json`, which has the default centre: do not run them on an
arena built elsewhere (regenerate and check in the layout first). The build replaces everything in x -420..-181,
z -864..-653, y 36..122 and takes about 30 minutes: the console runs about 20
commands a second. Before a rebuild save the box as 48-block `structure save`
tiles so it can be put back.
`colosseum.py OUT --against=OLD.npy --save=NEW.npy` writes only `build.cmds` with
what differs from an earlier `--save` (matched by material name, so adding a
material is safe), for patching a built arena in place: feed that file alone,
not `plan.txt`, and expect a full build to clear and re-dress the armour stands.

## What is there

| Part | Notes |
|---|---|
| Sand floor | 124 across, a circle, with ring bands and a gold medallion |
| Stands | four tiers, aisles every fourth bay, lanterns on the aisles |
| Outer wall | four arcaded storeys and an attic, 80 bays, banners, masts |
| Gates | four, on the axes; each is a portcullis of iron bars. The north one is the squad's start gate (the director opens it with `fill ... air` and puts the bars back when the run ends, fails or is interrupted). The other three have a double iron door set in the bars, built shut |
| Spawn pens | twelve, under the stands, each a straight 3 x 3 gate of iron bars the director opens and shuts. The generator refuses to write a build in which a pen could reach the arena with its gate shut |
| Royal box | gold-trimmed canopy over the south stands, a throne, and a fanfare of noteblocks on one button |
| Wall-top lights | a runway of redstone lamps along the top of the wall, always lit, a repeater every ten cells. Four ladders up the inside of the wall reach it |
| Plaza | paving, lamp posts, four fountains, colonnaded avenues |

Underground, floor y 49:

| Part | Notes |
|---|---|
| Hall of champions | round, 82 across, columns, chandeliers, a centre fountain, a stand of every gear tier on a plinth, four lamp arms, always lit |
| Water lifts | four glass tanks with a soul-sand base carry a mob up to an iron hatch in the arena floor; the server opens the hatches |
| Ring corridor | round the hall, arches in |
| Sixteen chambers | forge, armoury, gear selection, library, barracks, infirmary, trophy hall, treasury (iron door), operations room, baths, kitchen, shrine, beast cages, cells, storage, lounge. Each has a chequered floor, wainscot and frieze, a stepped cove with ribs, pilasters, lit wall niches, corner lamps and chandeliers, in its own materials, plus props of its own (a lava-free grate hearth in the forge, a sunken pool in the baths, bar-fronted stalls and cells). Chests are stocked and armour stands dressed by `decor.cmds` |
| Four tunnels | from the ring out under the avenues, climbing a stair to the plaza |
| Secret closets | one off each tunnel, behind a two-high stone plug held shut by two sticky pistons, which the server releases from inside the wall. Each closet holds a trophy chest |
| Side galleries | eight, two off each gate tunnel under the stands (y 64-66). A sandstone panel in the tunnel wall, indistinguishable from the wall, slides along it (same piston door as the closets). Each holds a chest: armoury, infirmary, gear, library, barracks, storage, lounge, trophy |

## Doors

There are no levers. From the console tooling, on the crew lab or the proving grounds (`--origin x,y,z` where the arena stands elsewhere):

```
arenadirector doors --lab k8s:<ns>/<pod> --open <name|group|all>     # or --close
arenadirector stop --lab k8s:<ns>/<pod>                             # end a show, put every door back as built
```

Groups: `gates`, `hatches`, `closets`, `panels`, all built shut. Names are in `layout.json`. Lamps have no switch: the hall arms and wall-top ring are built lit, the gate arcs and operations banks unlit. Before changing anything the command reads every door cell it will touch and refuses if one is neither open nor shut. It shares the show's lock.

## Boss entrance

A light show round the floor, then a 3 x 3 lift in the centre that brings the boss up and shows it off. Both are off unless asked for: `arenadirector run|boss ... --show --lift`. The show alone, to watch:

```
go run ./minecraft/crew/cmd/arenadirector show --lab k8s:<ns>/<pod> --layout minecraft/crew/lab/colosseum/layout.json   # add --lift to run the lift empty
```

Nothing is changed unless the arena is there: solid floor under the lift and lights, open air above.

Where the arena stands elsewhere, give `--origin x,y,z` (the floor block in its centre) instead of `--layout`. `show` takes the crew lab and the proving grounds; fights take the crew lab only; FWB is refused.

| | |
|---|---|
| Timing | about 12 s of show (the arena goes dark, the ring lights, goes out and comes back, a burst at the centre), then about 3 s of lift. Over `kubectl` it may run longer |
| Lights | 24 floor cells 52 out become sea lanterns for the length of the show |
| Lift | the darkness is lifted, then the centre's 3 x 3 floor opens three deep inside invisible barriers (walls and roof). The platform climbs a layer a second to two above the floor, where the boss stands lit for four seconds with a growl and its name on screen, then comes down. Closed, it is the floor. A column of end rods stands over it meanwhile. Name, sounds and effects reach the whole arena (121 blocks). Do not use the lift with a spell-caster: an evoker casts through the barriers |
| Rides the lift | the mobs in `liftCarries` (`internal/arena/entrance.go`): ravager, iron golem, the illagers and the other walkers no wider than the shaft |
| Appear on the floor instead | warden (it digs its own way out), wither (its arrival explodes), ender dragon, ghast, and any mob not listed |
| Putting back | every changed block is first saved in the world (`structure save`), the world is written to disk, and after the show the blocks are loaded back. The saves stay in the world, to be overwritten by the next run: the server writes blocks to disk late, so a crash in the seconds after a run can bring its lights back, and then its lock comes back with them. A scoreboard objective `gameops_show` names the run that holds the arena: the server runs that run's changes only while it still does. A second start does nothing, and `arenarepair` refuses while it is there |
| A director that was killed | `arenadirector show --lab ... --restore`, with the same `--layout` or `--origin`, once the lock is two minutes of game time old; `--force` sooner, only when no director is running. A later start does this by itself after the two minutes |

## Making changes

- Mobs and warriors use `layout.json`, which `colosseum.test.sh` keeps equal to
  the generator's output. After a change run the generator and copy its
  `layout.json` here.
- Bedrock facts the generator relies on, checked on the lab server: piston
  `facing_direction` 0 down, 1 up, 2 +z, 3 -z, 4 +x, 5 -x; a repeater's
  `cardinal_direction` names its input side; `/fill` ... `redstone_wire` needs a
  block below it, so attachables and fluids are placed after every solid block.
  Stairs ascend toward the direction `ASC` maps; set `COLO_FLIP_STAIRS=1` if a
  build shows them reversed.

## Repairing damage

`cmd/arenarepair` restores only what a fight changed (design: `docs/specs/2026-10-27-crew-colosseum-repair-bot-design.md`). It reads blocks from the world database, never the console, so scanning changes no block. Run it from the repo root after `arena.sh run` has returned.

```
go run ./minecraft/crew/cmd/arenarepair plan  --lab k8s:<ns>/<pod>                 # damage report, nothing sent
go run ./minecraft/crew/cmd/arenarepair plan  --lab k8s:<ns>/<pod> --commands      # plus the fills it would send
go run ./minecraft/crew/cmd/arenarepair apply --lab k8s:<ns>/<pod>                 # still a dry run
go run ./minecraft/crew/cmd/arenarepair apply --lab k8s:<ns>/<pod> --execute       # sends the repair
go run ./minecraft/crew/cmd/arenarepair snapshot --lab k8s:<ns>/<pod> --out DIR    # keep a copy of the db
go run ./minecraft/crew/cmd/arenarepair plan  --world DIR                          # re-plan from a copy
```

### A copy lags the running world

A copy of the database can miss blocks the server already has, even though it was
taken with `save hold`, `save query` and `save resume`. Measured on the lab:
copies started 1 s and 32 s after an arena run showed 234 gate blocks missing
that the live server had; copies from 61 s on were right. Forcing a save does not
help, and neither does comparing copies: two quick ones agreed and were both
wrong.

So `plan`, `apply` and `snapshot` with `--lab` wait until 90 s have passed since
the arena was last used, and each rescan of `apply --execute` also waits 90 s
after its own last block change. Saving is not held while they wait, and Ctrl-C
stops them. 90 s is a margin over those measurements, not a proven limit.
`--settle` changes it. `--world` and `--scan` never wait, so a copy you bring
yourself is only as good as when it was taken.

The same commands also refuse, exiting 2 without waiting, while `tickingarea
list` shows a director run's `crew-arena-run-<n>` areas. Either a run is under
way or one was killed and left them: if nothing is running, remove each with
`tickingarea remove <name>`. A list that cannot be read is an error. A rescan
refused this way leaves the repair in place, unchecked. `--settle 0` turns off
both the wait and this check.

The last use is read from the server log (`kubectl logs`, or `docker compose
logs`): a ticking area added or removed, which a director run, a repair and a
rebuild all do. If the log cannot be read, the tool waits the full time and says
so. Neither the log nor the list shows:

- blocks changed without a ticking area, such as console fills, players or
  explosions.

The log also misses an `arena.sh build` that added its areas more than 90 s ago,
and lines lost to a server container restart or log rotation.

`blocks filled` lines are not used, because the unit kit refills the work yards
every minute.

### Results and safety

`apply --execute` scans again when it is done and exits 1 if anything is still damaged. Extended secret-door piston heads and furnaces that have gone out are counted as expected to vary and left alone.

`--lab` must be the crew lab pod (or the compose service `lab`); any other target needs `--confirm-lab <same target>`. It runs `save hold`, waits for `save query` to list the file lengths, tars `/data/worlds/crew-lab/db` out of the container, cuts each file to its listed length and runs `save resume` (also on Ctrl-C). If another job already has saving paused, it copies nothing, sends no `save resume` and exits 2; run it again once that job has finished. `--keep`/`--out` directories get their `db/` replaced. `apply --execute` accepts only `--lab` as the source and prints how old the copy is. The desired state comes from running `colosseum.py` (or `--plan-dir` pointing at a generator output). `--scan FILE` reads a hand-made scan of fill/setblock lines instead. `apply --execute` refuses while tagged mobs live or a non-crew player is online. Not compared: chest contents, signs, entities, water in a second layer. Levers, doors and buttons in a different position are ignored.
