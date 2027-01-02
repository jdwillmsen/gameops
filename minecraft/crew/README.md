# crew

A programmable worker unit for Bedrock. Today it joins a server, tracks what
it believes about itself and serves that over a local status API. Design and
standing rules: `docs/specs/2026-10-14-crew-design.md`.

## Configuration

| Variable | Default | Meaning |
| --- | --- | --- |
| `MC_HOST`, `MC_USERNAME` | required | Server, and the Microsoft account name (the display name when `MC_OFFLINE` is true). `MC_HOST` is a hostname for a RakNet server, or `http://host` / `https://host` for a NetherNet server's signaling port (see NetherNet servers) |
| `MC_OFFLINE` | `false` | Lab only: skip Microsoft sign-in and join with `MC_USERNAME` as a bare display name. Refused at start against a NetherNet `MC_HOST` |
| `MC_PORT` | `19132` | RakNet port, or the signaling TCP port for NetherNet (ignored when `MC_HOST` already carries one) |
| `AUTH_CACHE_DIR` | `/data/auth` | Where the unit's Microsoft token is cached; put it on the data volume. Unused with `MC_OFFLINE` |
| `CREW_MODE` | `work` | `work` is crew as it runs on the lab; `idle` holds a player slot where an AFK bot used to (see Idle mode). Anything else is refused |
| `MC_VIEW_DISTANCE` | `8`, `12` idle | Chunk radius requested (1 to 32) |
| `STATUS_ADDR` | `127.0.0.1:8080` | Status API and camera listen address |
| `TASKS_TOKEN` | unset | Bearer token for the task endpoints; unset leaves them out entirely (404) |
| `CONTROL_URL`, `CONTROL_TOKEN` | unset | crew-control's base URL and its `WORK_TOKEN`; set the URL with a token or neither. `CONTROL_UNIT_TOKEN`, the unit's [own token](../crew-control/README.md#unit-tokens), is used instead when set. When set, the unit long-polls crew-control for tasks, stop and per-task `cancel_task` commands and reports their progress, with the contents of the last chest the task closed (dropped and resent once without them if crew-control answers 400 or 413). Unset, it takes tasks only from the Task API |
| `CREW_KIT_REV`, `CREW_WORLD` | unset | The revision of the kit pack the unit was deployed with, and the slug of its world. Both are only reported in the [hello](#registering-with-crew-control); crew-control refuses a world that is not the one it declares the unit on |
| `DRAIN_FILE` | `/data/drain/<unit id>` | Where a unit under `CONTROL_URL` remembers that it is draining or parked, so a restart keeps to it (see Draining) |
| `TASK_TIMEOUT_S` | `900` | Longest a task may run before it fails with `timed out` (30 to 3600) |
| `IDLE_WANDER` | `true` | A unit with no task looks about and takes short walks. `false` leaves it standing, though it still sends an input every tick |
| `DNS_EVICT_DIR` | unset | Off when unset. A size-limited `emptyDir` (e.g. `sizeLimit: 1Mi`) used for nothing else. If no name lookup has been answered for 5 minutes since the process started, the unit overfills it so the kubelet evicts the pod and its controller makes a new one. The startup probe must allow more than 5 minutes |
| `DNS_EVICT_RECORD` | `/data/dns-eviction-<unit>` | When the unit last had itself evicted; on a volume that outlives the pod. At most one eviction an hour, and none if it cannot be written |
| `CREW_HARNESS` | `false` | Test harness only, for a throwaway preview server: opens the `interact_entity`, `attack_entity` and `equip_item` task templates and lists every known entity (position, tamed, sitting, owner, target) in `/v1/state`. Never set it on the lab |
| `IDLE_RADIUS` | `8` | How far from where it went idle a wander may stray, in blocks (1 to 32) |
| `DEFEND` | `true` | Fight hostile mobs, retreat at low health and from creepers, and step back from a player's blow |
| `COMBAT_BASELINE` | `true` | A unit with no warrior role fights by the combat baseline (see Combat baseline); `false` leaves the plain reactive defence. The other `COMBAT_*` settings are read either way and ignored when it is off |
| `COMBAT_FLEE_HEALTH` | `6` | Health (half-hearts, 1 to 18) at or under which the unit walks away from a fight; `RETREAT_HEALTH` replaces it when higher |
| `COMBAT_NIGHT_FLEE_HEALTH` | `8` | The same bar at dusk and night for an under-geared unit; at least `COMBAT_FLEE_HEALTH` |
| `COMBAT_RESUME_HEALTH` | `12` | Health (2 to 18) a unit that fled must regain before it fights again; above the night bar and `RETREAT_HEALTH` |
| `COMBAT_MIN_ARMOUR` | `8` | Armour rating (0 to 30; full leather 7, iron 15, diamond 20) under which, or with no sword or axe on the hotbar, the unit counts as under-geared |
| `COMBAT_AVOID_NIGHT` | `true` | An under-geared unit gives ground at dusk and night instead of going out to meet a mob |
| `COMBAT_SHIELD` | `true` | Raise a shield from the hotbar against arrows |
| `EAT` | `true` | Eat food from the hotbar when hungry and not fighting (see Eating and rearming) |
| `RETREAT_HEALTH` | `6` | Health (out of 20) at or below which the reactive defence walks away from a threat instead of fighting (1 to 20; see Health and food) |
| `EMERGENCY_HEALTH` | `4` | Health at or below which a golden apple is eaten whatever the hunger, in a fight too; the only time one is (0 to 20, `0` never; `0` for a warrior role) |
| `REST_BELOW` | `10` | Health under which a unit with no hostile mob near stands still to heal, pausing a running task (0 to 20, `0` never pauses a task; `0` for a warrior role) |
| `TASK_MIN_HEALTH` | `12` | Health a unit needs before it starts a task; under it, it rests first (0 to 20, `0` starts at any health) |
| `TASK_MIN_FOOD` | `16` | Food a unit tops up to, from the hotbar, before it starts a task (0 to 19, `0` adds no such meal; `0` for a warrior role) |
| `CREW_ROLE` | unset | The unit's role: a warrior (`vanguard`, `striker`, `ranger`; see Squads and warriors) or a builder (`mender`, `builder`; see Mender and builder roles); anything else is refused, unset leaves the reactive defence in charge |
| `CREW_LAB` | `false` | Must be `true` for a `mender` or `builder`, which refuse to start without it; the lab chart or compose sets it, the live server's never does |
| `CREW_SQUAD` | `alpha` with a warrior role | The id of the squad a warrior joins through crew-control, lowercase like `alpha` or `bravo_2`; read but unused without one |
| `CREW_UNIT_ROLE` | unset | The unit's job, which picks its skin outfit: `miner`, `chopper` (the lumberjack), `hauler`, `shaft`, `mender` or `builder`. Case-insensitive; unset or unknown keeps the plain name-coloured skin. A warrior's outfit follows `CREW_ROLE` instead. Same name and role always give the same skin; see `docs/crew-skins.md` |
| `SKIN_THEME` | unset | A deployment look, `dotablaze`, `neon` or `sheriff`, worn instead of the `CREW_UNIT_ROLE` or warrior outfit so a unit taking over from an AFK bot looks the same. Case-insensitive; anything else is refused. A `SKIN_DIR` file still wins. Unset keeps the outfit |
| `SKIN_DIR` | unset | Directory of hand-painted 64x64 PNG skins named `<MC_USERNAME>.png`; a valid file there replaces the generated outfit on the unit's next join, an invalid one is logged and ignored. Unset turns overrides off |
| `KIT_CHEST` | unset | `x,y,z` of a chest to rearm from; unset leaves rearming off |
| `KIT_FOOD` | `8` | Most food items one visit to the kit chest takes (1 to 64) |
| `KIT_REACH` | `96` | How far from the kit chest, in blocks, a unit still sets out for it (8 to 1000). Raise it only where the chest's chunks stay loaded the whole way |
| `TOOL_UPKEEP` | `false` | While gathering, the unit replaces its own worn or broken pickaxe or axe ([Tool upkeep](#tool-upkeep)). For a unit nothing else hands tools to |
| `CREW_SHARED_CHESTS` | `false` | The unit takes turns at chests and leaves what other units protect there; needs `CONTROL_URL`. While the claims cannot be read it takes nothing from a chest. Set it on every unit sharing a chest, as one without it ignores claims. It does not limit which chests a role uses ([Shared chests](../crew-control/README.md#shared-chests)) |
| `CREW_PROTECT` | unset | With `CREW_SHARED_CHESTS`, how much of each item the unit protects out of what it stores in a chest, as `coal=16,bread=8` |
| `KIT_GEAR` | `false` | A kit visit also takes armour, put on from the unit's own inventory screen once the chest is shut, and a pickaxe and an axe the unit lacks |
| `RECOVER_DROPS` | `false` | A unit that died walks back to the death point and picks up what it dropped (see Recovering drops) |
| `INV_MANAGE` | `false` | Keep the pack in order: drop junk and surplus filler, and store surplus in a chest before the pack fills (see Inventory manager) |
| `INV_CHEST` | `KIT_CHEST` | `x,y,z` of the chest surplus goes to; unset falls back to `KIT_CHEST`, and with neither the unit only drops |
| `FOOD_CHEST` | unset | `x,y,z` of a chest a hungry unit with no food walks to for bread, up to 4 at a time, interrupting its task. It must be within 96 blocks. With no bread there the unit logs `food_chest_empty` once, with a full pack `food_no_room`, and tries again every three minutes. For a unit nothing else feeds |
| `INV_FULL_SLOTS` | `4` | A trip to the chest starts when this many slots or fewer are free (1 to 16) |
| `INV_KEEP_FOOD` | `24` | Food items kept, richest first (0 to 256) |
| `INV_KEEP_BLOCKS` | `128` | Of each building block (planks, logs, stone, bricks, glass, sand) kept (0 to 1024) |
| `INV_KEEP_FILLER` | `64` | Of each filler block (dirt, cobblestone, gravel, andesite, diorite, granite, tuff, netherrack) kept; the rest is dropped (0 to 1024) |
| `INV_SPARE_TOOLS` | `1` | Tools of a kind kept beyond the best one (0 to 4) |
| `INV_REACH` | `96` | How far from the chest, in blocks, a unit still sets out for it (8 to 160) |
| `NIGHT_SHELTER` | `false` | From dusk the unit spends the night safely and carries on at dawn: in its bed when it has one, else walled in where it stands (see Nights and home) |
| `HOME_POS` | unset | `x,y,z` of the unit's base. After a join or a death puts it at the world spawn it walks there on its own before it resumes its work (see Nights and home); unset leaves it where it is |
| `SCAFFOLD_FILE` | `/data/scaffold/<CREW_ID>.json` | Record of the temporary blocks the unit has placed. Keep it on a disk that outlives the process |
| `MEMORY_FILE` | unset | Record of where the unit last died and the bed it respawns at (see Memory). Unset keeps nothing across a restart. Keep it on a disk that outlives the process, and give every unit its own file, even on a shared volume. Refused in idle mode |
| `WORK_PLAN` | unset | Standing work: a JSON array of 1 to 8 task bodies, as the Task API takes them, run in rotation whenever the unit has nothing queued or running. A step with a `hold` is a goal instead, run only while the unit is short of an item (see Standing goals). A failed step is skipped and the next one waits 30 s. Work from the Task API or crew-control cancels a running plan task and goes first. Stopping a plan task (a crew-control stop or a Task API cancel) pauses the plan for 10 minutes. A `mine_shaft` or `mine_ore` run that opens no cell is left alone while the other steps run: for an hour, or until the unit restarts, when only lava, water, magma, the area or a deep drop is in the way (its `task_finished` line carries `spent`), and for 5 minutes when anything else cut a heading short or left ore behind (`stalled`) |
| `JOIN_DELAY_S` | `0` | Seconds to wait before the first connect (0 to 600), so a rollout of many units staggers its logins |
| `FACING` | unset | Idle mode only: the yaw held every tick, `north`, `south`, `east`, `west` or degrees in [0, 360) (0 south, 90 west). Unset keeps the rotation the server gave the unit |
| `STOW` | `false` | Idle mode only: select an empty hotbar slot, never moving an item, and again whenever the server puts something in hand |
| `SEAT` | unset | Idle mode only: `x,y,z` of a cushion to sit on, the nearest `minecraft:cushion` within 1.5 blocks. Implies `STOW` |
| `PRESENCE_URL` | unset | Idle mode only: the server agent's base URL. Set, the unit joins only while the agent says it is present, and `PRESENCE_ACTOR_ID`, `PRESENCE_TOKEN` and `PRESENCE_DEFAULT` (`present` or `parked`, acted on until the agent first answers) are required |
| `PRESENCE_POLL_MS` | `10000` | Idle mode only: how often the agent is asked (1000 to 600000) |
| `CAMERA_ENABLED` | `false` | Serve the rendered camera |
| `CAMERA_MAX_VIEWERS` | `4` | Concurrent camera viewers (1 to 64) |
| `CAMERA_PACK_DIR` | unset | A resource pack's directory (the one holding `entity/`, `models/`, `render_controllers/`, `animations/` and `textures/`) whose own entities, such as `gameops:tiger`, the camera draws as their real models, textures by variant and animations included, instead of stand-in boxes. Read once at start; nothing is downloaded |
| `CAMERA_ATLAS_DIR` | `/data/atlas` | Where the built texture atlas is cached; put it on the data volume. Units can share one directory: the first builds, the rest wait for it. The resource pack it is built from is fetched into `/tmp` and removed after the build |

## Registering with crew-control

With `CONTROL_URL` set, a unit that is in the world says hello
(`POST /v1/units/{id}/hello`): its name, `CREW_UNIT_ROLE`, `CREW_SQUAD`, build,
`CREW_KIT_REV`, the server's version and protocol, its player id and what the
build can do. It reports `kitting` until its kit is settled and then `ready`,
and puts its phase and session id on every work poll as a heartbeat. The same
on NetherNet and RakNet.

The kit is settled when there is no kit chest, the unit lacks nothing, or what
it lacks cannot be had: the chest had no more, it is out of reach, or the hotbar
is full. A unit kept from checking for two minutes (a task, a fight, the night)
is `ready` anyway, unless its last visit failed.

A failed visit keeps a unit that has never been in service `kitting`. One that
has (in this process, or as the hello's `was_ready` says) goes back to work
after the two minutes, reporting the failure so that crew-control shows it
degraded and alerts, until a later visit succeeds. Warriors and units with
`KIT_GEAR` stay `kitting` instead: the chest is what arms the first and the only
source of the second's tools.

`WORK_PLAN` starts nothing until the unit is `ready`, and pauses again from a
lost session until the next `ready`. A crew-control without these routes, or one
that refuses the hello, holds nothing back.

## NetherNet servers

crew speaks RakNet or NetherNet and picks by `MC_HOST`, by the same rule as the
agent. A bare hostname dials RakNet at `MC_HOST:MC_PORT`, as it always has. A
value starting with `http://` or `https://` dials NetherNet through that URL's
signaling port: `MC_HOST=http://192.168.1.87` with `MC_PORT=31134`, or
`MC_HOST=http://192.168.1.87:31134`. Anything else after the scheme (a path,
a query, credentials) is refused at start.

A NetherNet server admits only a player it can identify at the transport, and
turns an anonymous one away with error 37 before any packet is exchanged. So a
NetherNet unit must be signed in, and `MC_OFFLINE=true` with a NetherNet
`MC_HOST` is refused at start with a message saying so. A unit that cannot
sign in stays on a RakNet server or stays off.

Sign-in is one Microsoft device-code login per unit. The owner runs it in
their own terminal, never through an agent session: start the unit with an
empty `AUTH_CACHE_DIR`, open the printed URL, enter the code, and the token is
cached in a file per `MC_USERNAME` under `AUTH_CACHE_DIR` (on the unit's data
volume) and refreshed from there afterwards. The code is printed once, to standard output.

What a unit needs from its chart for NetherNet:

- `MC_HOST` as `http://<lan-ip>` with `MC_PORT` set to the server's signaling
  port, or the full `http://<lan-ip>:<signaling-port>`. Either works; use one
  form per chart so the two do not disagree.
- `MC_OFFLINE` unset or `false`, and a persistent `AUTH_CACHE_DIR` holding the
  unit's token.
- Egress from the unit to the signaling TCP port and to the server's NetherNet
  UDP range: signaling only exchanges the connection offer, and the game traffic
  then flows over ICE/DTLS on UDP, which a TCP-only egress rule would block.
- A connect budget of 45 s rather than 30 s (60 s in idle mode) is applied automatically: signaling,
  ICE, DTLS and SCTP all finish before a NetherNet connection is handed over.

The camera's atlas version, the protocol the unit announces and the connect all
follow the same address. NetherNet has no unconnected ping, so the server's
version and protocol are read from its signaling status instead.

## Draining

Draining takes a unit out of service without losing anything it carries.
crew-control says which state a unit is in on every work poll, in the
`X-Crew-Drain` response header of both a 200 and a 204:

| Value | The unit |
|---|---|
| `off`, or no header | is in service. A crew-control without draining sends none |
| `drain` | starts no standing work (`WORK_PLAN`), fetches no kit or food, tends no inventory and does not wander. It still finishes the tasks it is given, and still eats, rests and shelters. It starts no new fight and breaks off the current one by moving away, still defending itself when something hits it or blocks its way at close range; if it cannot get away it falls back to fighting |
| `leave` | disconnects and stays out. The process stays up and its status API answers; `/readyz` is 200 once it is out of the world |

Any other value keeps what the unit had, and so does an answer that is neither
200 nor 204.

The same poll carries the work. A `return_inventory` task empties the unit (see
Task API), and the command `leave`, which the unit acknowledges with a `done`
event, parks it just as the header does. Only a unit whose hello lists the
`drain` capability understands either.

A draining unit needs no kit to be handed a task, even one whose kit visit
failed.

While draining, the unit plays the built-in waving emote every two seconds. An
add-on that hands units their kit can watch for it (`playerEmote` in the script
API) and leave that unit alone; the return waits five seconds before it moves
anything, to give it time. No command or operator rights are involved.

`return_inventory` is `done` only once the server has sent the inventory,
armour and offhand again, all empty, after a chest was opened. It fails with
`return incomplete` and the reason when the chests will not take something,
when something is left in a crafting grid, or when something it put away comes
back, so that a server which keeps handing kit out cannot fill the chests. A
smaller amount of something it put away is taken for a pickup and put away
too, until as much again as it started with has turned up. A filled armour or
offhand slot it had emptied fails at once.

The server keeps what a craft left in a crafting table's grid after the table is
closed: the items are not returned or dropped, and only opening a crafting table
again gets them back. A return that knows of some opens a table within reach,
or walks to one near a chest, takes them out, and fails if there is none. They are
destroyed if the unit disconnects first, so abandoning or restarting a unit that
reported them loses them.

crew-control, not the unit, counts the two attempts. Two limits follow from the
record living in `DRAIN_FILE`: a unit that loses `/data` while crew-control is
unreachable goes back to work until the next poll is answered, and a replayed
`leave` command parks a unit returned to service until that poll.

The state is kept in `DRAIN_FILE`, so a restart while draining stays draining
and a parked unit never joins to find out: it keeps polling, with
`X-Crew-Phase: parked`, and rejoins when the header says `off` or `drain`. A
parked warrior also stops reporting to its squad. A unit that was never drained
writes no file.

## Idle mode

`CREW_MODE=idle` turns a unit into what an FWB AFK bot was: it joins, holds
its chunks at a radius of 12, and otherwise only sits and faces where it is
told. Every behaviour of its own is off whatever its setting, a setting that
would give it work or turn a behaviour on is refused at start, and its reflex
cannot fight, swim or tend. With `PRESENCE_URL` it asks the server agent
whether to be in the world, so players can `!park` it; a park leaves at once
and the unit rejoins without a backoff on `!unpark`. It logs `ride_link`,
`seat_link` and `chunk_radius_granted`. Design and cutover:
`docs/idle-mode.md`.

## Idle life and defence

A unit never stands silent. With no task it sends one input per 50 ms tick
like a real client, so the server's knockback and corrections reach its
predicted pose. With `IDLE_WANDER` it also glances around every second or two
and, after a pause of 2 to 8 s, walks 2 to 6 blocks to a random spot within
`IDLE_RADIUS` of where it went idle. Walks use the pathfinder over known,
loaded blocks, keep the whole route inside the radius on safe floor (never
water, lava, ice or a ledge) within 2 blocks of the starting height, and never
break or place anything. A walk knocked outside those bounds stops, and a unit
pushed out of them takes its new spot as the centre. A task
submitted while idle cancels the walk at once.

With `DEFEND` the unit watches the entities the server announces:

- A hostile mob within 6 blocks (zombie, husk, drowned, skeleton, spider and
  so on), or one that just hurt the unit, is faced, approached and hit about
  every 10 ticks with the best hotbar weapon (sword, then axe, then a tool,
  then a fist). Neutral mobs such as an enderman are fought only after they
  hurt the unit.
- At 6 health (3 hearts) or less (`COMBAT_FLEE_HEALTH`), and from a creeper within 5 blocks, the unit
  walks away instead. A retreat that cannot shake the threat for 10 s, or has
  nowhere to go, turns into a fight.
- A shooter (skeleton, pillager, witch, blaze and so on) that has not hit the
  unit, and that it has got clear of three times, is left standing: otherwise
  the unit's own walk carries it back into range for ever. It is fought again
  within a blow, and a hit from it makes it a threat again and starts the count
  over. Creepers and melee mobs are not treated this way, and nor are drowned:
  most are melee, and the unit cannot see which hold a trident.
- A unit low on health waits, eating from its hotbar, when a fight ends with
  such a shooter within 8 blocks, instead of walking back past it. It waits
  only then: with the shooter farther off as the fight ends, or a unit that is
  hurt later with no fight, it walks on past. Nor does it wait while a night
  visit (bed or shelter) is under way: after a fight it goes back to it.
- A wait ends when the unit heals or the shooter goes past 8 blocks. It is
  taken up again while the unit is hurt (still, or again after healing) once
  the shooter is back within 6 blocks. After 3 minutes in all on that shooter,
  the unit walks on past it. Logged as `defend_wait_started` and
  `defend_wait_ended`.
- A mob, other than a creeper, that three fights have failed to get to (behind
  a wall, or down a drop with no way back) is left alone: logged once as
  `defend_left`, with `no_way`, or `walk_failed` where a plan to it exists. It
  is fought again at once within reach, and any blow to the unit takes up every
  such mob again. The unit also searches for a way to each one within 6 blocks,
  one mob at a time and a few nodes a tick, and a way that appears takes it up
  too (`defend_left_ended`): a wall that came down, or a mob that went away or
  moved 2 blocks and can now be got to. One that opens and still cannot be
  walked is not believed again for 30 s, doubling each time to 10 minutes. One
  mob is logged as left at most once a minute. Warriors are unchanged.
- Known limits: a hit blamed on a nearer player or mob leaves the shooter
  ignored; creepers can still loop, as can a mob that keeps hurting a unit that
  cannot get to it, or whose fight ends some other way; a way longer than a
  short search is not seen until the mob comes within reach; and a waiting unit
  holds off going to bed or to shelter, fetching food from a chest or moving it
  to its hotbar, rest, the walk home, recovery, kit visits, inventory upkeep and
  the next queued task, and the wait does not count toward `TASK_TIMEOUT_S`.
- Except for a warrior, a chase never steps down where the unit could not walk
  back up, such as into a trench three deep, or where no way back is found
  within a short search; the mob is left for 10 s, and after three such it
  is left alone as above. A unit overhanging an edge
  gets past this check, as does a goal one block below reached through a deeper
  drop, and a retreat can still step down into a pit.
- A player is never attacked, and neither are passive mobs. A player's blow
  makes the unit face the player and step back.
- It does this during a task too: the running skill is stopped (closing a
  chest, aborting a break), the unit fights, and the skill then resumes from
  its start with its progress kept, planning its walk again from where the
  unit then stands. Fight time does not count toward `TASK_TIMEOUT_S`.

### Combat baseline

With `COMBAT_BASELINE` (on by default) a unit with no warrior role runs the
rules below on top of `DEFEND`; a warrior keeps its own engine. They live in
`internal/life/combat_baseline*.go`: `decide` is a pure function of a
situation, so every row is a table test.

- **Weapon and armour.** The best hotbar weapon is used as before. The unit is
  *under-geared* when it holds no sword or axe, or its worn armour rates under
  `COMBAT_MIN_ARMOUR` (defence points per piece, pieces under 15% durability
  not counted).
- **Flee and heal.** The unit walks away at `COMBAT_FLEE_HEALTH` or less (or
  `RETREAT_HEALTH` when that is higher; the baseline and the reflex share the
  one bar), and the flight is latched until health is back to
  `COMBAT_RESUME_HEALTH`, so it does not turn round at the first heart. The
  resume bar is capped at 18, a health regeneration reaches once the eat
  reflex has fed a hurt unit (it eats from food 17, regeneration needs 18); a
  unit that cannot regenerate at all is let go after three minutes, at a health
  over the flee bar. A unit that cannot outrun the threat for 10 s, has
  nowhere to go, or has a mob already within a blow, fights anyway. Logged as `combat_flee` and `combat_resume`.
- **Night.** At dusk and night in the overworld an under-geared unit flees
  from `COMBAT_NIGHT_FLEE_HEALTH` and gives ground to any mob it has not yet
  come to blows with (an archer by breaking its line of sight). Cornered, or
  with the mob already in reach, it fights.
- **Creepers.** A creeper is backed away from, never meleed once its fuse is
  lit or it is charged. The fuse is read from the actor flags, else from the
  creeper standing still inside 3.5 blocks. A lit creeper outranks a nearer
  mob as the target; a charged one is watched from 12.5 blocks and a lit one
  from 7.5, not 5. Cornered, an unlit creeper in reach takes one blow and then
  counts as lit; a cornered unit at or under the flee bar, or facing a lit or
  charged creeper, holds still facing it.
- **Skeletons, strays and bogged.** The unit closes on one that has shot it
  along a zigzag (40 degrees off the bearing, swapping side every 8 ticks,
  straight inside 3 blocks), raising a shield from the hotbar while an arrow
  closes or the archer's head is on it, and swings with the shield down. A
  weave that stops closing hands the walk to the pathing layer. A fleeing or
  night-avoiding unit walks to the nearest reachable cell out of the archer's
  line instead. Wither skeletons are melee mobs.

Logs carry only events and types (`defend_started`, `hurt_by`,
`defend_ended`), never positions, save for the dragon's on a `perch` line. `defend_ended` carries `ticks` and a
`reason`: `gone` (the mob left range or died), `no_stand_cell` (no standable
cell near it), `no_path` (the chase failed, or had no way back) or `fight_limit`.
A drain that breaks off a fight logs `drain_broke_off` once, and
`drain_fight_fallback` once if the retreat cannot open a gap.

A warrior also logs `hit_landed` (the swung-at target's type and the fight's
running hit count), `damage_taken` (the attacker's type as the unit could
tell it, the amount from the health attribute when one arrived, and the
health left) and `warrior_died` (the last attacker and the fight's length in
ticks). Its `defend_ended` adds `swings`, `hits`, `damage_taken` and
`deaths` for the fight. The totals are `crew_swings_total`,
`crew_hits_landed_total`, `crew_damage_taken_total` and
`crew_deaths_total{killer}`, and `/v1/state` carries them as `tasks.fight`.
A hit is the target's hurt animation, or its death, within a few ticks of a
swing, or while an arrow flies. The packets name no attacker: the attacker is
the nearest mob the unit would blame, and a teammate's blow in that window
counts as the unit's own hit, so with several warriors on one target the hit
count and rate are an upper bound.

A warrior that watches the dragon also logs one `perch` line as each perch
ends. A perch is the dragon standing still for a second or more; a move of
under half a block, or leaving and settling back within two seconds, does not
end it. The line holds `start` (unix seconds), `seconds` it sat,
`reach_seconds` until the unit was within strike range (absent when it never
was), `breath_seconds` spent in dragon breath, all counted from when the dragon
stopped, `swings` and `hits` at the dragon (a teammate's blow can be credited
as a hit), the dragon's `dx` and `dz` from the End's origin, its `height` above
the exit portal's bedrock when that is known, `portal` (whether it was on the
portal) and `ended`: `moved`, `gone` (no longer tracked, a kill included) or
`closed` (the unit's session or life ended). `tasks.fight` counts portal
perches as `perches_seen`, `perches_reached` and `perches_hit`, the dragon
hanging still elsewhere as `perches_elsewhere`, and lists the latest under
`perches`, one still open included. A dying dragon over the portal counts as a
perch, and a warrior that is away or dead may see none.

## Squads and warriors

With `CREW_ROLE` set the unit fights as a warrior of that role — `vanguard`
(holds the front behind its shield, leads the squad), `striker` (flanks and
lands critical hits mid-fall) or `ranger` (bows from distance and kites) —
and never as anything else: players are never targeted. The engine shares
one focus target across the squad by rule, not by message: every unit
commits to the lowest-health threat within 12 blocks of the leader, ties
broken by entity id, and only a creeper about to blast or a player it must
give way to overrides it. A hurt warrior eats a golden apple behind the
line, regroups on its leader when pressed, calls out (`low_health`,
`need_heal`, `target_down`) for the squad's benefit, and an operator's
standing order (`focus|hold|advance|regroup|retreat`) steers all of them.
Design: [`docs/crew-squads/docs/specs/2026-10-23-crew-squads-and-arena-design.md`](../../docs/crew-squads/docs/specs/2026-10-23-crew-squads-and-arena-design.md).

`CREW_SQUAD` names the squad the warrior joins, `alpha` by default. Joining
goes through crew-control over the same `CONTROL_URL` and `CONTROL_TOKEN`
as the work client (no separate URL exists): the unit hellos its claim,
reports its `hp`, `food`, held item and feet position from belief every
couple of seconds, and long-polls the standing order and the leader. The
chain of command leads through the fittest member — Vanguard, then Striker,
then Ranger — and a leader that dies or goes silent for 8 s hands over. A
warrior without `CONTROL_URL` still fights, but leads itself and hears no
orders, and says so in one `squad_off` log line.

## Mender and builder roles

`mender` and `builder` are not warriors: they take no warrior engine, say no
squad hello and ignore `CREW_SQUAD`, and for now live the ordinary idle,
defence and eating life. They work in creative mode, which is applied from
the lab console, not by the unit, so they are lab-only: with either role the
unit refuses to start unless `CREW_LAB=true`. The lab's chart or compose sets
it; the live server's never does. Nothing is probed on the network, the
variable is the whole guard.

The role reaches crew-control and the console through the status API, not a
squad hello (the squad API refuses builder roles): `/v1/state` carries
`unit.role`, and crew-control's poller keeps it only if it is one of
`vanguard`, `striker`, `ranger`, `mender` or `builder`.

## Water

Water is not solid to the unit's body, but planned paths still never enter or
cross it. The body follows the server's swimming rules, measured on the lab:
weak steering (0.02 per tick), a fifth of the speed lost each tick, a sink of
0.005 per tick, and swim-up of 0.04 per tick while jump is held, which only
works with more than 0.4 blocks of water over the feet. The surface stands
8/9 of a block up, so a unit at the top bobs in and out of the water. A
unit pushing on a block edge not more than 0.6 above its feet is kicked up
0.3 per tick onto it.

In water the unit swims out before it does anything else, even in a fight or a
task, which resumes afterwards. It finds the nearest shore it can stand on
level with the surface (a bank a block higher is out of reach: the body is
kicked up only 0.6 over its feet, and the lab showed the server does not lift a
swimming unit onto one either), rises until it would coast to rest under the
surface and swims along the water to it. A unit that gets no closer to its
shore for 2 s gives that shore up and takes another. Logs carry
`swim_started`, `swim_ended` (with `ticks`) and `swim_stuck`, which carries
`reason` (`no_shore`, or `stalled` for a shore given up), `ticks` and the
unit's block position `x`, `y`, `z`. With no shore at all the unit keeps
treading water and `swim_stuck` is logged once.

Known limits:

- Breath is not modelled. A unit that cannot get out drowns on the server;
  `swim_stuck` is the only sign of it.
- `flowing_water` is taken as a full block of still water. Flow depth and the
  push of a current are ignored, so rivers and waterfalls rely on the server's
  corrections.
- Waterlogged blocks are not seen as water: they live on the block store's
  second layer, which it does not read.
- Entering water from a slow fall can be corrected once; the surface, where
  the server's rules differ most, is avoided by riding just under it.

## Eating and rearming

A unit that died fights barehanded and never heals: on normal difficulty
health only regenerates while food is at 18 of 20 or more. With `EAT` a unit
that is not in a fight and holds food on its hotbar selects it, uses it for
the 32 ticks a meal takes and lets go. It eats from 17 food when hurt and from
14 when not, choosing the food that fits its hunger best (see Health and food); rotten flesh, raw meat and anything that poisons or teleports are
never eaten, and neither is food outside the hotbar. The running skill is
stopped for the meal and resumed after it, and meal time does not count toward
`TASK_TIMEOUT_S`. A fight cuts a meal short. Logs carry `eat` and `eat_failed`
with the food and hunger only; a meal that does not land is not retried for a
minute. See Health and food for which food is chosen and the other thresholds.

### Health and food

The reflex keeps a unit alive between fights. Everything below applies only
outside a fight, except the emergency golden apple, and is deterministic. A
warrior role starts with `EMERGENCY_HEALTH`, `REST_BELOW`, `TASK_MIN_HEALTH` and
`TASK_MIN_FOOD` at `0` (off), since it fights and recovers by its profile; set
one to turn it on. The thresholds are the variables
`RETREAT_HEALTH`, `EMERGENCY_HEALTH`, `REST_BELOW`, `TASK_MIN_HEALTH` and
`TASK_MIN_FOOD` in the configuration table.

- **Which food.** Of the food on the hotbar the unit eats the one that wastes
  the fewest points for its hunger (a carrot for a gap of 3, steak for a gap of
  8), then the one with the most saturation, then the larger, then the lower
  slot. Rotten flesh, raw meat and golden apples are never picked this way.
- **Eating to heal.** Natural regeneration needs 18 food, so a hurt unit eats
  from 17. With no saturation left to burn the first point healed would drop
  food under 18 at once, so it eats from 18. A unit about to start a task, with
  nothing running, tops up to `TASK_MIN_FOOD` first.
- **Golden apples** are eaten only at `EMERGENCY_HEALTH` or lower, whatever the
  hunger, and not twice within seven seconds, so the regeneration of the first
  has time to show. The apple is eaten in a fight too, standing still for the
  two seconds it takes, and a meal that was cut short earlier does not hold it
  back (a failed apple does, for a minute). A unit at full food starts no other
  meal, since the server would refuse it.
- **Resting.** A unit hurt under `REST_BELOW` (under `TASK_MIN_HEALTH` before a
  task starts) with no hostile mob within 16 blocks and food of 18 or more stands
  still until health is 18, pausing a running task and not charging the wait to
  `TASK_TIMEOUT_S`. It stops early when a hostile mob comes into view
  (resuming five seconds after it is gone), food falls under 18 or its health
  drops (fire, a cactus, a bush: it moves on and does not rest again for a
  minute), and gives up
  after 90 seconds, after which it does not rest again for a minute, so a unit
  that cannot heal never stalls its work. Meals come before rest. A unit that is
  in creative mode or whose position is unknown does not rest.
- **Retreat.** At `RETREAT_HEALTH` or lower the reactive defence walks away from
  a threat. A warrior's own retreat rules are in its profile.
- **Starting work.** A queued task waits while the unit rests or eats before
  it, so it does not begin a long job hurt or hungry.

Logs carry `rest` (with `health`, `hunger` and whether a task was `working`)
and `rest_done` (with a `reason` of `healed`, `hungry`, `threat`, `hurt` or `timeout`,
the `ticks` and the `health`), never positions. A zero value for
`EMERGENCY_HEALTH`, `REST_BELOW`, `TASK_MIN_HEALTH` or `TASK_MIN_FOOD` turns that
rule off.

With `KIT_CHEST` set, a unit that has had no sword or axe, or no food, on its
hotbar for five seconds, and is not running a task or fighting, walks to that
chest and takes the best sword it holds and up to `KIT_FOOD` food. This is how
a unit that died gets its sword and bread back. A chest that cannot make the
unit whole is logged as `kit_empty` (with what was `missing`, never a
position) and left alone for three minutes. A failed visit (`kit_failed`)
backs off for two, inside crew-control's three-minute kit limit, except one
that is tried again within seconds, up to six times in a row first: the chest's
chunk not yet loaded or its open click answered with no window, as on a cold
join (after five seconds), and a stack the server rejected because another unit
sharing the chest took from it first (after five to fifteen seconds, at random,
so they do not all come back together). Each further failure in a row doubles
the back-off, up to 15 minutes, and a visit
that completes starts it over. A unit more than 96 blocks from the chest does
not set out at all: the walk leaves the loaded chunks and outlasts the visit
limit. A timed-out open logs `chest_open_clicks` with `dist` (blocks from the
unit to the chest) and `above` (the block over it). A visit only fills empty hotbar slots, so a tool is never
displaced, and a unit whose hotbar is full does not go; a visit that fills
the hotbar before taking everything it needed logs `kit_no_room` instead of
`kit_empty`. The task queue waits while a visit is under way.

With `KIT_GEAR=true` a visit also takes, for each empty armour slot, the best
piece the chest holds (netherite down to leather), and a pickaxe and an axe when
the unit carries none. It then closes the chest, opens its own inventory, which
is the only screen the server takes armour on, and puts the pieces on. Each try
logs `kit_wear_sent`, then `kit_wear_accepted` or `kit_wear_rejected` with the
server's status. Armour
and tools may land off the hotbar. A unit that lacks only gear sets out as
well, even with a full hotbar. A piece left carried by a visit that failed part
way is put on at the next visit, when something else sends the unit back. `KIT_REACH` replaces the 96 block limit above.

### Inventory manager

With `INV_MANAGE=true` a unit keeps its pack in order by fixed rules, so a
long task is not stopped by a full inventory. Every stack falls in one class:

| Class | Items | Rule |
|---|---|---|
| Junk | rotten flesh, spider eye, poisonous potato, pufferfish | all dropped |
| Filler | dirt, cobblestone, cobbled deepslate, gravel, andesite, diorite, granite, tuff, netherrack | `INV_KEEP_FILLER` of each kept, the rest dropped |
| Building blocks | planks, logs, stone, stone bricks, glass, sand, sandstone, bricks | `INV_KEEP_BLOCKS` of each kept, the rest stored |
| Food | everything the unit eats | `INV_KEEP_FOOD` kept; the poorest is stored, from the main inventory only (a unit eats from its hotbar) |
| Tools | pickaxe, axe, shovel, hoe, sword | the best of each kind (material, then durability) plus `INV_SPARE_TOOLS`; the rest stored, but never a hotbar stack, and a name with a stack that stays (two iron axes, one kept) is not stored |
| Armour carried | helmet, chestplate, leggings, boots | the best of each piece kept; worn pieces are never touched |
| Protected | saplings, torches, beds, crafting table, chest, furnace, shield, bow, arrows, buckets, shears, flint and steel, fishing rod, ender pearls, totem, elytra | never stored or dropped |
| Anything else | ores, ingots, gems, raw meat, ... | stored |

Dropping is one stack request at a time; the server's answer updates the pack.
While a task runs only junk is dropped and a trip waits for a full pack, since
the task may be collecting the very filler or loot the rules would shed. Dropped stacks can be
picked up again by a unit that stands on them. An item dropped again within
a minute of an earlier cycle is spaced out by a back-off that doubles,
and after two such repeats it goes to the chest at the front of the next trip,
or, with no chest, is left in the pack. A drop the server refuses, or an actuator that
cannot drop, stops dropping that item for the back-off period (`inv_drop_failed`).

A trip starts when `INV_FULL_SLOTS` or fewer slots are free, there is surplus
to store and the chest is within `INV_REACH`. It interrupts a running task,
which resumes afterwards, since a full pack would stop it anyway. The trip
deposits up to six items, those freeing the most slots first, and stops once
`INV_FULL_SLOTS` plus eight slots are free. A fight cuts a trip short and it
starts again after ten seconds; a failed trip, or one whose deposits could not start at all, as in the Nether (`inv_trip_failed`), backs off for
three minutes, doubling per failure in a row up to 15 minutes; a trip that leaves the pack
still full logs `inv_still_full` and waits one minute (the chest is probably
full). A meal waits while a trip has the chest open. Other logs are
`inv_drop` and `inv_deposit`, carrying the item and count only.

Picking the tool for a job: `inventory.ToolFor(block)` names the tool kind
that breaks a block fastest and `inventory.BestTool` the best stack of a kind.
The mining, felling and shelter skills now take the best hotbar tool, not the
first. The manager does not move a better tool from the main inventory onto
the hotbar; skills can only hold hotbar stacks, so a kit visit or the player
puts tools there.

### Recovering drops

With `RECOVER_DROPS=true`, a unit that dies on a survival server remembers
where (in memory only, so a restart forgets it) and, once it has respawned and
before its next queued task, walks back to within 1.5 blocks of that point and
sweeps 6 blocks around it for up to 20 seconds so its dropped items are
picked up. It stops early once the inventory holds as many items as were lost
or no dropped item is in view for three seconds, and leaves an item it cannot
reach after five seconds. A fight pauses the trip, and the walk plans again
afterwards. One trip is made per death, and none when the unit lost nothing,
the death point is more than 96 blocks away, its chunk is not loaded, it was
in another dimension, it was in lava, fire or below y -60, or five minutes of
game time have passed. Logs carry `recover_started` (with `lost`),
`recover_done`, `recover_failed` and `recover_skipped` (with a `reason`), never
a position.

To use it, set the same two variables on every unit in the deployment's
environment, for example in the Helm values that carry `DEFEND`:

```
KIT_CHEST=-3,100,-3
KIT_FOOD=8
```

`parallel-scene.sh` builds and stocks a chest at the position in
`lab/parallel-layout.sh` (`KIT_CHEST`, six stone swords and 64 bread), which is
what to set `KIT_CHEST` to on the lab's units. The scene empties the units'
inventories, so with the kit on they walk to the chest once idle for five
seconds; a task submitted sooner runs first, barehanded.

## Tool upkeep

With `TOOL_UPKEEP=true`, a `gather_and_deposit`, `mine_shaft`, `mine_ore` or `bootstrap` task keeps
the unit in tools. A shaft uses its own chest and is left between steps. A bootstrap covers the
pickaxe it mines stone with, using its table and its chest, if it has one. When its pickaxe or axe
has 10% of its wear left, or is gone, it makes a new one from what it carries, else looks in the
task's deposit chest for a ready tool or for sticks, planks, logs and cobblestone. It crafts at a
crafting table within 6 blocks of the chest, and places one beside it if none stands there.

- A tool that lands outside the hotbar, the only place it can be used from, is moved onto it when
  the hotbar has none with wear to spare. A sound pickaxe of a tier the ores need is also moved up
  past a lesser one, but only into an empty hotbar slot or in place of a pickaxe. When anything
  else would have to make way, it stays where it is until the lesser one is worn. Of several stored
  copies of a tool a plain one moves before a named or enchanted one, then the least damaged, and
  the upgrade waits while that copy is worn.
- A unit digs with the most worn copy of the tool it holds, so worn ones are used up instead of
  collecting on the hotbar. A named or enchanted tool is dug with only when no plain one on the
  hotbar can do the job. When one breaks the next on the hotbar is taken up, upkeep or not. Without
  upkeep and with no other pickaxe to take up, a unit whose pickaxe broke stands for up to 200 ticks
  (10 s) for one to be handed to it before the task fails. A unit that began without one fails at
  once, or after 30 s in `mine_shaft`, which waits for its kit. When the hotbar is full and nothing can be put away, the new tool changes places with a worn
  copy of itself, or with another stack (a sword, food or another tool
  only if there is nothing else). Nothing is dropped.
- With no pickaxe and no way to make or fetch one, the task stays running and reports
  `needs a tool` (`waiting` in the unit's state). That time does not count toward the task timeout,
  crew-control reads the unit as `stuck`, and the chest is looked in again once a minute. Once
  another task is queued behind it, the wait does count, so it times out and the next one starts.
- Without an axe the unit fells by hand, and makes an axe once it holds the logs for one.
- A miner's sticks need wood, which no miner gathers, so it needs logs, planks or sticks in its
  deposit chest.

## Movement and block shapes

The unit predicts its own movement and sends the result with every input; the
server accepts it or corrects it, and `crew_movement_corrections_total` counts
the corrections, and `/v1/state` carries the same running count as
`movement.corrections` (it survives a reconnect and restarts from zero with the
process) so the controller can raise `rubberbanding` when it climbs fast. Each
correction is also logged as `movement_corrected`, at
most one line per unit per 10 s with a `suppressed` count, carrying the skill,
movement state and block names around the feet but no positions; the query
that groups them is in
[`docs/notes/2026-10-21-crew-corrections.md`](../../docs/notes/2026-10-21-crew-corrections.md).
**Clipping.** A unit whose predicted body sits more than 2 cm inside a block
shape, or whose predicted tick the server corrects, is counted in
`crew_movement_clips_total{reason}` and logged as `movement_clip` (names of the
blocks at the feet, never positions; one line per reason per 10 s with a
`suppressed` count). The reason is a closed code:

| Reason | Meaning |
| --- | --- |
| `predicted_inside_block` | a tick's predicted body ended inside a block; a stay inside counts once |
| `corrected_inside_block` | the server corrected a tick whose predicted body was inside a block: the prediction ran through something solid |
| `corrected_in_free_space` | the server corrected a tick whose body was clear of every block: a shape, speed or entity mismatch, not a clip |

The two reasons that put the body inside a block are also posted to
crew-control, so the console shows them: at most one per reason per 10 minutes,
reading `feet <block> on <block>; <skill> <depth in blocks>`, with `+N` for the
clips of that reason no post has carried since the last one.
`corrected_in_free_space` is not posted: it is nearly every correction, and a
climbing count already raises `rubberbanding`.

`internal/act/conformance_test.go` holds the collision table, a swept-box
reference written independently of the sweep, and seeded random worlds; a
change to the collision code runs against all three.

The prediction collides with each block's real shape, which
comes from the block's name and states (`internal/world/shape`), not from a
full cube per solid block:

| Block | Collision |
| --- | --- |
| Slab | half a block, bottom or top; a double slab is a cube |
| Stairs | the half slab plus the step, by facing, half and corner state |
| Fence, wall, fence gate | 1.5 high, so nothing jumps them; fences and walls follow their `connection` states, a gate is 0.25 thick across its facing and has no collision when open |
| Carpet | 1/16 high |
| Snow layer | `height / 8` high, so a single layer has no collision |
| Door, trapdoor | a panel 0.1825 thick on the side its facing and open state (and a door's hinge) give |
| Ladder | a panel 3/16 thick; a unit that presses into it, or holds jump with its feet in its cell, climbs 0.2 a tick (a vine the same), and one that does neither slides down at most 0.2. The sideways step is held to 0.15 from the second tick in the cell |

Door and trapdoor thickness, the snow rule and the ladder rates were measured
on the lab; the other boxes match the block table (a test checks them against
every state it knows). A block the unit has not been told about, or one that is
not in `shape`, is a full cube unless the binary's block table knows it: any
other block takes its boxes from dragonfly's block models (chests are 0.95
high, a path 0.9375, an enchanting table 0.75, plants and signs have none),
except liquids and blocks that hurt, and a block whose model needs its
neighbours stays a cube. Where the table is wrong, `shape` has the height the
lab measured (soul sand and mud 0.875, a daylight detector 0.375, a trapped
chest 0.95, the floors of a cauldron, composter and hopper).

A grounded unit that is blocked retries from 0.6 higher and keeps that if it
carries it further, which is how it steps onto a slab, a stair or a carpet
without a jump. The step tick reports the standing vertical delta: the server
reads the delta as velocity and corrects one that carries the rise.

A held jump waits one tick after a landing on a higher ledge, or after a hop
something overhead cut short: the server ignores one sent at once. Soul sand
slows a walk to 2.35 m/s, honey to 1.19 and its jump to 0.6 of the height, and
a cobweb to 0.49 with no momentum; a cobweb has no collision for the body and
stays a wall to the pathfinder, which also never
takes one for a floor. A held jump on soul sand or honey is still
corrected now and then.

The pathfinder walks the same shapes. It slides the unit's footprint across
each move in eighths of a block, so a half block or a stair is a walk, a block
and a half is a wall and a full block takes a jump, and `NeedsJump` tells the
navigator which waypoints to jump for. A replan starts from where the unit
really stands, not its cell's centre, so a unit that brushed a fence post or a
gate can plan its way out; a diagonal move needs both cells beside it open.
A walk expands at most 512 cells of its search in one tick, so a long or
hopeless plan takes a few ticks with the unit standing, up to 16 for a search
that fails twice over. A unit in a hazard or a cobweb plans at once. One moved
while it plans starts again from where it is, and after twice plans at once. A
chase or follow leaves a slow plan in place, and walks it a while, unless its
target gets more than 8 blocks from where the plan leads. The checks that only
ask whether a spot can be reached are not spread out this way.
Ladders are collided with and climbed
when the unit walks into one, but the planner does not route up them.

Descending a flight of stairs is the known weak spot: the unit falls half a
block at a time, and the server's landing and take-off ticks differ slightly
from the prediction, which costs about one small correction per flight.

## Status API

`/healthz`, `/readyz` and `/v1/state`. `/readyz` is 200 while the unit is alive
in the world, or parked and out of it. The state carries `position`,
`position_known`, `yaw` and `pitch`, which follow the unit's own walking as
well as the server's corrections and teleports. Until `position_known` is
true the position is the server's placeholder, not a real one. It also carries
`health`, `hunger`, the 36-slot `inventory`, `held_slot` (only meaningful when
`held_known`), `armour` (each worn piece with its `slot`: helmet, chest, legs or
boots), `spawn_point` (valid when `spawn_known`: where the server says the
unit respawns) and `sleeping`, and `effects`: the status effects the server has put on the
unit and not taken back, each with `id`, `name`, `amplifier` and `duration`
in ticks (negative means it does not expire; a logout forgets them all), and
`unique_id`, the signed decimal id the server gave the unit's player, which
is the one its record in the world save is filed under. An inventory or
armour item that can wear out carries `durability_pct`, 0 to 100 of its wear
left; it is absent for an item that cannot wear out and for a stack whose
damage the unit cannot read, so absent means unknown, not full. `env` is what
the server told the unit of the world: `day_phase` (dawn from tick 22200,
day from 0, dusk from 12000, night from 13800; absent until the server has sent
the time, and read from the clock as it runs between packets, frozen at the lock
time while the day cycle is off), `biome` (a fixed list of names, else `other`;
absent until the unit's column and the server's biome table are both known) and
`raining`. Once the unit
knows where it is, `threat` counts the `hostiles` (a fixed table of mob types)
and `players` within 16 blocks, each capped at 9; it is counts alone, never a
name, type or position, and other crew units count as players. It
also carries a read-only `tasks` object: `current` (the running task or
null) and `recent` (the last five others, newest first), each with id,
template, state, skill, item, qty, progress, reason and timestamps. It never
carries the task token, and the task routes below stay token-guarded.

While draining the state has `phase`, `draining` or `parked`; in service it is
absent. `offhand` is the offhand stack when it holds one, and
`inventory_unknown` is true until the server has sent the inventory, so an empty
`inventory` counts only without it, on a unit that is in the world. `grid_held`
says whether a craft left something in a crafting grid, which `inventory` does
not list and the server destroys if the unit leaves; it is absent from a unit
that cannot say. A placement that got no answer counts as held until a crafting
table opens, when the server lists every cell of both grids. A death does not
empty either grid: on Bedrock 1.26.60.6 their items are neither dropped nor
destroyed, and the unit can take them back after it respawns.

## Task API

Off unless `TASKS_TOKEN` is set. Every request needs
`Authorization: Bearer <TASKS_TOKEN>`; a missing or wrong token gets 401.

- `POST /v1/tasks` queues a task and returns 202 with its record.
- `GET /v1/tasks` lists queued, running and the last 50 finished tasks.
- `POST /v1/tasks/{id}/cancel` cancels a queued or running task (404 unknown, 409 already finished).

These templates exist; any other template, item or field is a 400. Each field
is required unless marked optional.

`gather_and_deposit` mines an item and puts it in one chest. The deposit at
the end stores `qty`, and with it anything earlier runs left in the pack beyond
the reserve (`INV_KEEP_FILLER` for cobblestone, `INV_KEEP_BLOCKS` for logs and
saplings, whether or not `INV_MANAGE` is on). A unit whose pack has no room for
`qty` stores down to the reserve before it starts. If there is still no room
the task fails with `inventory is full`, and a chest that takes no more fails
it with `chest is full`; the work plan then leaves the step alone for 5 minutes.
Their reason codes are `inventory_full` and `chest_full`. A queued `deposit`
task that names more than the reserve can find it already stored by a gather
that ran first, and then fails with `have 64 oak_log, need 200`.

```json
{"template": "gather_and_deposit", "item": "cobblestone", "qty": 16,
 "chest": {"x": 0, "y": 0, "z": 0}}
```

`qty` is 1 to 256 and `item` is `cobblestone` (mined with a pickaxe) or
`oak_log` (chopped with an axe the unit must carry). Oak logs are felled whole
trees at a time: for logs above its reach the unit pillars up beside the trunk
with dirt (or cobblestone, with a pickaxe) from its hotbar, cuts, climbs down
and takes the pillar apart. It waits under each cut log for its drop. If it is
still short of logs it then walks to matching items lying within six blocks
sideways of those logs, whoever dropped them, visiting each spot once. It only
goes where the item is within one block in height of the pillar's foot and the
way there needs no leap and no drop of more than one block. If the logs run out
with a cut one's drop still missing, the task fails with `no pickup for 1 cut
oak_log, left behind` rather than saying there is no log to reach, and
`mine_no_source` reads `why` `drop_lost` with the number `left`. That failure is
`no_pickup`, so it does not count towards walking home. The pillar needs one hotbar stack holding at least
as many blocks as the pillar is tall; without one, the unit only takes logs it
can reach from the ground.

Once the logs are cut the unit replants: for every trunk it felled it sets a
sapling (`oak_sapling` for `oak_log`) from its inventory on the grass or dirt
where the trunk stood, so the grove regrows. It steps off the cell first, since
the server refuses a block placed into the placer's own body. A trunk whose
ground is not grass or dirt, or that has no room above it, is skipped, and a
unit carrying no sapling skips the step. The step is its own skill, `replant`,
between the gather and the deposit; its `progress` and result text
(`replanted N oak_sapling`) count the saplings put back. Leaves are not
cleared: they decay once the logs are gone.

`area` is optional: an inclusive box `{"min": {x,y,z}, "max": {x,y,z}}` with
min at most max on each axis and at most 64 blocks on an axis. When set, the
unit only ever breaks blocks inside it and fails with `no reachable <block> in
the area` if none is left. Without it, the unit may break any matching block
within 24 blocks, so set it wherever other blocks of that kind matter.

A unit that gathers blocks and can reach none from where it stands walks back to
the work before failing. It goes first to where it last broke one, while a block
is still in reach there. Otherwise, with an `area`, it looks for a cell it can
work a block in the area from (for a chopper, also the foot of a pillar), passing
over blocks buried too deep; with no area it goes back to the last spot, if that
is more than 12 blocks off. This covers a unit carried off by a retreat, and also
needs no fight at all: a unit walks to a far part of its area once the near part
is used up. The search is spread over ticks, so a unit can still fight during it;
a very large area takes up to half a minute. The walk goes no more than 96 blocks,
has a minute in all, and is not repeated until a block breaks or a fight
interrupts; one walk tries at most three cells, and each later fight before a
block breaks allows one more. It also sets off again if what it walked to had
gone by the time it arrived. A chopper with logs within 12 blocks deals with them
from where it is, and a chancy item with `search` set (saplings, sticks) never
walks back, as it explores instead. Logged once as `mine_walk_back`; a gather
that then gives up logs `mine_no_source` with `why`: `too_far`, `none_left`,
`no_way`, `not_loaded` or, for felled logs, `drop_lost`.

`search` is optional and makes the unit find the block itself when none is
loaded near it. It is a wider box in the same shape as `area`, up to 400 blocks
on an axis and wholly inside the lab square (x and z -500 to 499). Before it
gathers, the unit reads the loaded blocks around it; if the block is not there
it walks an expanding ring of waypoints about 32 blocks apart, clipped to the
box, reading again at each and skipping any it cannot stand on or reach, until
it sees one and walks to within 12 blocks. Then the gather runs as usual. If
the ring covers the box without a sighting the task fails with `no <block>
found in search area`. With `search` set `area` stays optional; when both are
given `area` must lie inside `search`, and only sightings inside `area` count.
A unit more than 32 blocks from the box first hops toward it over loaded
ground, failing with `cannot reach the search area` if those hops stall.

`oak_sapling` is also a gather item: the unit breaks `oak_leaves` by hand (no
tool) for the sapling that drops about one time in twenty. It tolerates 120
empty breaks in a row, where every other item gives up after 3, and waits only
about a second for a drop after each leaf. A sapling that lands in the
inventory any other way, as when leaves decay beside a felled tree and the unit
walks over the drop, counts toward `qty` like one it broke a leaf for.

With `search` set, a unit that finds no leaf it can stand beside within 24
blocks does not give up: it searches the box as a log gather does, leaving out
the leaves it already found out of reach (canopy with nowhere to stand), and
carries on from the leaves it finds. A sighting only counts if a standable cell
reaches it, so the hand-off to mining is to leaves it can break. It makes up to
four such searches in a row without a break between them, then fails with `no
oak_leaves found in search area`. Without `search` it fails with `no reachable
oak_leaves within 24 blocks` once no leaf is within reach.

`plant_trees` sets saplings out on a grid:

```json
{"template": "plant_trees", "item": "oak_sapling", "qty": 8, "spacing": 4,
 "area": {"min": {"x": 0, "y": 60, "z": 0}, "max": {"x": 31, "y": 72, "z": 31}}}
```

`item` is `oak_sapling`, `qty` (1 to 64) the most to plant, `spacing` (3 to 16,
default 4) the distance between saplings in x and z, and `area` the grove, at
most 64 blocks on an axis and inside the lab square. The unit must carry
saplings; without any the task fails with `no oak_sapling in inventory`. It
walks the grid and, for each cell whose top block in the box is grass or dirt
with four clear blocks above it, places a sapling on top. Cells holding a
sapling, log or leaves, or with something over the ground, are skipped. It
ends done at `qty` planted, when it runs out of saplings, or when no cell is
left to plant; it fails only if every placement it tried failed. `progress`
counts saplings planted. Bone meal is not used: trees grow on their own, and
speeding them up is a follow-up.

`place_crystal` sets an end crystal on a block of the End's exit portal; a
dragon that is dead comes back once one stands on each of the portal's four
sides:

```json
{"template": "place_crystal", "block": {"x": 3, "y": 64, "z": 0}}
```

It runs only in the End and needs `end_crystal` in the inventory. The unit
stands two blocks off, since a crystal overlapping any entity is refused, and
is done once the server takes the crystal from its stack. It fails when the
block is not clear above (a destroyed crystal leaves fire there).

A unit keeps out of the End's exit portal and gateways, planned or steered. If
one carries it off anyway and the server shows the credits, the unit answers
the screen and logs `credits_closed`; without that the server ignores its
movement until it reconnects.

`tend_animals` breeds the farm animals in a pen and culls the surplus. It is
off unless a task asks for it:

```json
{"template": "tend_animals", "animal": "cow", "pairs": 1, "cull": 2, "keep": 4,
 "area": {"min": {"x": 0, "y": 0, "z": 0}, "max": {"x": 12, "y": 0, "z": 12}},
 "chest": {"x": -2, "y": 0, "z": -2}}
```

`animal` is `cow`, `sheep`, `pig` or `chicken`. Ask for `pairs` (0 to 4) to
feed, `cull` (0 to 8) adults to kill at most, or both. `area` is the pen, at
most 32 blocks on x and z. A cull is refused without it; a task that only feeds
may leave it out, and the unit then takes 12 blocks each way around its
`HOME_POS`, refusing the task if it has none or if that reaches outside the
allowed area. Only animals inside the pen are counted or touched, and a pen
more than 64 blocks away is refused.

Feed is taken from the hotbar (wheat for cows and sheep; a carrot, potato or
beetroot for pigs; seeds for chickens): the unit fetches none. A unit with no
feed skips breeding, and fails a task that asked for nothing else. A saddled
animal is not fed, since using the item on it may mount it.

A cull leaves at least `keep` adults (default 4, never under 2), counting again
before every hit. It never hits a young or just-fed animal, one with a name
tag, a tamed, leashed or saddled one, or one the server has sent no flags for.
The unit hits with a hotbar sword or axe, else a bare hand from an empty hotbar
slot, and with a full hotbar whatever is in the first slot. It collects what
falls, and puts what the cull gained into `chest` when one is given, along with
any of the herd's loot, cooked food excepted, held beyond `INV_KEEP_BLOCKS`. An
animal counts as culled only when it is seen to die; one that drops out of view
under the unit's blows is reported as lost sight of, and still counts against
`cull`.

A hit animal runs in a panic. Keep anything it can step up onto, a chest
included, away from the inside of the fence: animals climb from a chest to the
fence top and out.

The run ends on its own: each animal gets a bounded chase and a bounded number
of hits or feeds, and the whole run at most three minutes. Run one unit per
pen; two counting at once could each take what they see as spare. The result
reads like `fed 2, culled 1`, with why it stopped short when it did.
`tend_animals` is not yet in crew-control's template list, so it cannot be
queued from there and its tasks show as `other` in that service's metrics and
logs.

`use_bed` makes a bed the unit's respawn point, so a death returns it to its
base rather than to the world spawn:

```json
{"template": "use_bed", "block": {"x": 12, "y": 64, "z": -30}}
```

`block` is the bed (either half), inside the lab square. The operator builds
the bed; the unit does not craft one. The unit walks up beside the bed (the
server answers a tap on a bed only from within about 2.6 blocks of it,
measured on the ground plane, and says nothing at all from farther, so the
unit taps from 2.2 or closer and not from the 4.5 blocks a chest or a
placement allows), taps it and is done once the server sets the respawn
point, at any hour. At night
the server also puts the unit to sleep and it stays in bed until dawn wakes it,
or until a fight takes it out. With monsters nearby the server refuses sleep
but still sets the point, so the visit ends done. It fails with `the bed's
chunk is not loaded`, a no-path or no-standing-spot error when it cannot get
near, and `the server did not set the respawn point` when its tap goes
unanswered. `progress` is 1 once
the point is set. The unit's state reports `spawn_point`, `spawn_known` and
`sleeping`.

A plan that repeats after a death meets a bed that is not there to be found
yet (the world is sent again) or was rebuilt a block off. When the target is
not a bed the visit looks for one within three blocks sideways and two up,
re-scanning for about two seconds. It uses the bed it finds; if there is none
it ends done, not failed, with the result `no bed at the target; skipped` and
`progress` 0, and sets no respawn point, so the plan goes on. `the bed's chunk
is not loaded` still fails.

`shelter` makes the unit safe until morning without a bed:

```json
{"template": "shelter", "until": "dawn", "max_ticks": 12000}
```

`until` is `dawn` (the only value, and the default); `max_ticks` (100 to
24000, default 12000, one night at 20 inputs a second) is the most the unit
waits inside before it leaves whatever the clock says. The unit stands in a
cell with a solid floor and open feet and head space, and closes the four
side cells at feet height, the four at head height, and the cell over its
head, using blocks it carries (`dirt`, `cobblestone`, `stone`, deepslate,
andesite, diorite, granite, tuff, netherrack or any `*_planks`; the largest
stack first). The roof cell has nothing to click from inside, so one block
goes on top of a head-height wall first and the roof is placed against it,
which costs one extra block. A wall the terrain already has costs nothing, so
a hillside takes fewer blocks than open ground. If its own cell will not do
(water or lava at a side, a side with no floor to place on, or too many
blocks missing) it walks to the cheapest cell within 16 blocks of loaded
ground. Light is not needed.

Once sealed it sends idle inputs until the clock reads dawn or day, then
breaks the head and feet cell of one wall column, with a shovel, axe or
pickaxe from the hotbar when it has one, and ends done. A wall cell that
stops being solid while it waits (a creeper, a player, a mob that digs)
fails the task with `the shelter was breached`. It fails with `not enough
blocks to shelter (need N)` when no cell within reach can be closed with what
it carries, `no standing spot to shelter within 16 blocks` when none is safe,
and is refused up front, by day, with `it is already day`. `progress` counts
blocks placed. The leaving column must have open air behind it, else the task
fails with `no safe exit from the shelter`. The unit stands on the middle of
its cell before it builds (within 0.12 blocks): its body is 0.6 wide, and the
server refuses a block placed where the body is, so from 0.2 off the middle
the wall on that side never goes up.

### Nights and home

`NIGHT_SHELTER=true` turns the shelter and the bed into something the unit
does by itself. From dusk (tick 12000) to dawn, in the overworld and not in
creative, the unit takes the tick ahead of its queued task or work plan:

- With a bed it goes to the bed and sleeps (`use_bed`). The bed is found from
  the respawn point the server reports, which is where the unit stood when it
  last tapped a bed, by looking within 4 blocks of it; a bed more than 64
  blocks away or no longer there counts as none. The server refuses sleep
  until about tick 12542, so a visit that ends with the unit still awake is
  repeated every 5 seconds, up to 16 times a night, and only then does the
  unit dig in instead. A bed visit that fails (no spot to stand beside the
  bed, say) sends it to dig in after 5 seconds.
- With no bed it walls itself in where it stands (`shelter`) and digs out at
  dawn. It needs blocks in its inventory; with too few, `night_failed` is
  logged and the next try is a minute later.

The task that was running resumes when the unit is free again; the time spent
does not count against its timeout. A fight takes the unit out of the bed or
the room and the visit resumes after it, the same as any task it interrupts. A
meal waits while the unit is in bed. Logs carry `night_started` (`kind` `bed`
or `shelter`, and the `phase`), `night_done`, `night_failed` and
`night_skipped`, never a position. Time comes from the clock the server
announces; a unit that has not been told the time does nothing.

`HOME_POS=x,y,z` names the unit's base. A unit that has just joined or just
died comes back at the world spawn, often hundreds of blocks from its work,
and a walk cannot be planned through chunks that are not loaded. So it walks
home in hops of up to 32 blocks over the ground it has loaded, waits up to 20
seconds for ground ahead when there is none yet, tries a shorter hop when a
long one fails, and stops within 2 blocks of the cell. The trip comes after
the corpse run (`RECOVER_DROPS`) and before the kit chest, the queue and the
work plan; a meal under way is not cut short by it, and a fight pauses it. A trip that fails is retried 10
seconds later, up to four times in a row, and none lasts longer than five
minutes. A unit already within 4 blocks of home does not move, and a task that
takes the unit away from home on purpose is never called back: only a join or
a death starts a trip. Logs carry `home_started`, `home_done`, `home_failed`
(with the `error`) and `home_skipped`.

A unit with a home also walks back to it when two tasks fail with
`no_reachable_target`, with no successful task between them, while it stands more
than 16 blocks away (`home_stray`): a unit that has drifted out of reach of its
work would otherwise fail every retry. After three such walks with no successful task in
between it stops (`home_stray_gave_up`) and stays where it is. Idle wandering
keeps its centre across task attempts, so failing work does not move it
further off each time.

A self-sustaining wood loop is one `WORK_PLAN`: gather saplings, plant them,
then fell what has grown, searching when no tree is loaded, and craft:

```json
[
 {"template": "gather_and_deposit", "item": "oak_sapling", "qty": 8,
  "chest": {"x": 0, "y": 64, "z": 0},
  "search": {"min": {"x": -200, "y": 60, "z": -200}, "max": {"x": 199, "y": 90, "z": 199}}},
 {"template": "withdraw", "chest": {"x": 0, "y": 64, "z": 0}, "items": {"oak_sapling": 8}},
 {"template": "plant_trees", "item": "oak_sapling", "qty": 8,
  "area": {"min": {"x": 10, "y": 60, "z": 10}, "max": {"x": 41, "y": 72, "z": 41}}},
 {"template": "gather_and_deposit", "item": "oak_log", "qty": 32,
  "chest": {"x": 0, "y": 64, "z": 0},
  "search": {"min": {"x": -200, "y": 60, "z": -200}, "max": {"x": 199, "y": 90, "z": 199}}},
 {"template": "craft", "item": "oak_planks", "count": 16}
]
```

A step that fails is skipped and the plan goes on to the next, so a full grove
or an empty forest costs one turn, not the loop.

#### Standing goals

A step may add `"hold": {"item": "bread", "count": 4}`, which makes it a goal:
it runs only while the unit carries fewer than `count` of `item` (1 to 256).
Before each task the first unmet goal in the plan's order goes first; with
every goal met, the steps without a `hold` rotate as usual, and a plan of goals
alone leaves the unit idle.

```json
[
 {"template": "withdraw", "chest": {"x": 0, "y": 64, "z": 0}, "items": {"bread": 8},
  "hold": {"item": "bread", "count": 4}},
 {"template": "craft", "item": "torch", "count": 16, "hold": {"item": "torch", "count": 8}},
 {"template": "farm", "chest": {"x": 0, "y": 64, "z": 0},
  "area": {"min": {"x": 10, "y": 63, "z": 10}, "max": {"x": 18, "y": 65, "z": 18}}}
]
```

`hold` counts what the unit carries, not what a chest holds, so it suits a step
that leaves the item in the unit's inventory, such as `withdraw` or `craft`.
Worn armor and the offhand are not counted, and no goal is judged until the unit
is in the world and its inventory has arrived. A goal whose task fails, or
finishes without the count going up, is left alone for 5 minutes and the steps
after it get their turn. A goal does not interrupt a task already running.

An image from before goals refuses a `WORK_PLAN` with a `hold`, so revert the
plan and the image together.

A unit never jumps beside farmland, since landing on it turns it back to dirt.
Beds a block above the ground, as in `farm_plot`, are worked from the ground
beside them, up to three deep from the nearest side. Ripe crops it could not get
to stay standing: the task still stores what it cut, and its result says how many
it left, why, and where the first six are. A harvest that reached nothing fails.
What drops on the beds further in is out of the unit's reach and is not picked
up. Round a field the unit keeps off the tops of fences, which it can slip off.

Each cell is sown again from what the unit carries, seed it has just cut
included. If that leaves cells empty, the unit goes to the task's `chest` once,
takes only the seed still missing and sows them. A bed that has turned back to
dirt is hoed first when the unit carries a hoe; none is taken from the chest.
The result says why cells stay bare: the inventory and chest have no more seed,
the chest could not be used, the inventory has no room, a bed is dirt and there
is no hoe or the hoe did not till it, or the unit could not reach it. A cell
whose seed the server refused is counted with no reason. A
cell of unknown crop is left alone unless the task names `crop`.

A farm task with `"till": true` makes a new field instead of harvesting: the
unit hoes the grass or dirt under the area (a built `farm_plot`, or flat
ground) and plants `crop`, which it then has to name, with a hoe and seed from
`chest`. It breaks only the short grass over a bed. A later farm task with the
same area and chest harvests the field. It pours no water, so a plot with none
within four blocks stays dry and grows slowly. The result names up to six of
the cells left unplanted, and why.

```json
{"template": "farm", "till": true, "crop": "wheat",
 "chest": {"x": 0, "y": 64, "z": 0},
 "area": {"min": {"x": 10, "y": 64, "z": 10}, "max": {"x": 14, "y": 64, "z": 14}}}
```

`bootstrap` takes a unit that holds nothing, or only logs, to a table, a chest,
wooden and stone tools and a furnace, in one task:

```json
{"template": "bootstrap",
 "table": {"x": 10, "y": 64, "z": 10}, "chest": {"x": 12, "y": 64, "z": 10},
 "search": {"min": {"x": -200, "y": 60, "z": -200}, "max": {"x": 199, "y": 90, "z": 199}}}
```

`table` is required, `chest` and `search` are optional, and both cells must be
free. The chain it runs, with what each step costs (an item the unit already
holds is skipped, and logs and cobblestone it holds are not gathered again):

1. Fell oak logs (bare-handed unless it holds an axe on the hotbar), searching
   first when `search` is set. Seven logs cover everything below; the count is
   worked out when the task starts from `DemandFor`.
2. Craft planks and 10 sticks: five for the wooden tools, five for the stone
   ones. Planks are crafted per wood, from the logs it will hold (the felled
   oak ones, and any other wood it already carries), so a stray birch log is
   used and does not turn the plan into one the recipe book refuses.
3. Craft a crafting table (4 planks) and place it at `table`.
4. Stand beside the table, craft the chest (8 planks) and the wooden pickaxe,
   axe and sword (3, 3 and 2 planks), then place the chest at `chest`.
5. Mine 16 cobblestone with the new pickaxe (searching for stone first when
   `search` is set), walk back beside the table, craft the stone pickaxe, axe
   and sword (3, 3 and 2 cobblestone) and a furnace (8 cobblestone). The
   furnace is carried, not placed. The pickaxe must be on the hotbar, and the
   task stops before the walk if it is not: a crafted tool lands in the first
   empty slot, hotbar first, so this only happens to a unit whose hotbar is
   full.

A table or chest already standing at its cell is used, not crafted again. The
chain is planned when the task starts, from what the unit holds and the blocks
standing then, not when it is queued, so queueing it twice (or behind other
work) gathers and crafts only what is still missing, and a repeat on a unit
that has everything does nothing. The task fails where a step does (no stone
within reach, a cell that is not free, no pickaxe on the hotbar).
`bootstrap` is not yet in crew-control's template list, so its tasks show as
`other` in that service's metrics and logs.

The tool ladder is a pure helper in `internal/task`: `BestCraftable(snapshot,
kind)` is the best wooden, stone or iron tool of a kind (`pickaxe`, `axe`,
`sword`) the unit holds or could craft from what it carries, and
`NextUpgrade(snapshot, kind)` is that tool only when it beats the best one held
(`""` when there is nothing to gain). Both count logs and planks as one pool and
ignore whether a table is in reach. `DemandFor(targets, inventory)` prices any
target set of chain items in planks, sticks, logs, cobblestone and iron ingots.

`haul` empties source chests into one destination chest, waiting for items to
arrive and making as many trips as the inventory needs. It ends when every
item has been moved the requested number of times:

```json
{"template": "haul", "items": {"cobblestone": 16, "oak_log": 16},
 "from": [{"x": 0, "y": 0, "z": 0}], "to": {"x": 0, "y": 0, "z": 0}}
```

`items` lists 1 to 8 items from the same set, each 1 to 256. `from` lists 1 to
4 chests. A haul only takes into empty inventory slots or onto stacks of the
same item, so tools stay put, and it fails after three attempts in a row that
move nothing. Cargo held beyond the reserve (`INV_KEEP_FILLER`,
`INV_KEEP_BLOCKS`, 16 seeds, none of other loot; all of any tool, armour or
food) is taken as left by an earlier haul: it goes to the destination as well,
without counting toward what was asked. A haul that moved what was asked
succeeds even if these do not all fit. A full pack with nothing spare in it
fails with `inventory is full`. Its `progress` is the total moved and its `qty` the total asked
for. The destination must not also be a source and a source may be listed once.

`withdraw` moves items out of one chest into the unit's inventory and `deposit`
moves them back in, each for an exact count of named items. Unlike haul they
take any server item name, not just the craftable set, so a unit can be sent to
fetch a tool:

```json
{"template": "withdraw", "chest": {"x": 0, "y": 0, "z": 0},
 "items": {"cobblestone": 16, "oak_log": 16}}
```

`items` lists 1 to 8 items, each 1 to 256, and `chest` has the same bounds as
`goto`'s `to`. A withdraw only fills empty inventory slots or onto stacks of the
same item, so tools stay put, and takes up to each count: a chest short of an
item ends the visit with what it had. A deposit fails naming the item when the
inventory holds less than asked.

A chest set against a bed or a wall may have standable cells in reach that
cannot be walked to (the other side of the wall). Withdraw and deposit plan a
path to each candidate cell, nearest the unit first, and walk to the first that
has one; a walk that fails part-way rules out that cell and tries another. When
no candidate can be reached, as while the chunk beside the chest is still
loading, the visit waits about two seconds and tries again, up to five times,
then fails with `getting to the chest: ... no path`. A chest with nothing
standable within reach at all still fails at once with `no standing spot within
reach of the chest`.

`return_inventory` puts everything the unit holds into chests: the pack, the
armour it wears and its offhand, weapons last. `chests` lists 1 to 8 chests
within `goto`'s bounds, filled in order; a chest that is full, broken or out of
reach is passed over for the next.

```json
{"template": "return_inventory", "chests": [{"x": 0, "y": 0, "z": 0}]}
```

Nothing is dropped. What no chest will take stays on the unit and the task fails
`return incomplete: <why>` (reason code `return_incomplete`). It is done only
once a chest has been opened again after the last move and the server's own
inventory is empty. Running it again takes up where it stopped.

`mine_shaft` digs a staircase down from an entrance, tunnels branches off its
bottom, climbs out and deposits everything it gained in one chest, along with
filler held beyond `INV_KEEP_FILLER`. It needs a
pickaxe on the hotbar and is lab-only by construction:

```json
{"template": "mine_shaft", "entrance": {"x": 0, "y": 0, "z": 0}, "facing": "north",
 "depth": 12, "branches": 2, "branch_length": 8,
 "area": {"min": {"x": 0, "y": 0, "z": 0}, "max": {"x": 0, "y": 0, "z": 0}},
 "to": {"x": 0, "y": 0, "z": 0}}
```

A unit knocked somewhere with no walking path out jumps and places cobblestone
under itself, up to 8 blocks, and stops at the first height with a walking path
on. When no height would give one, as with the ground gone from round the
entrance, it places nothing and fails with `no walking path from here or from
any height up to 8 blocks above`. The blocks are recorded as temporary, so a
scaffold cleanup (below) takes them down, including from under a unit left on
top of them. Under a roof two blocks above its feet it cannot
rise far enough: the climb then fails with `no headroom to jump and place a
block`, and the `climb_place_failed` event carries the roof's block name as
`above`. Digging up through the roof is not done yet.

`entrance` is the open ground cell the unit stands in; `facing` is north
(negative z), south, east or west; `depth` is 1 to 32 steps down, one block per
block forward. `branches` is 0 to 3 tunnels off the bottom (ahead, left, right)
of `branch_length` 1 to 32, and is absent when there are none. `area` and `to`
are required, and a plan with any cell outside `area` is rejected when
submitted. A cell is left closed when lava, water, magma, an unloaded block or
no floor is next to it: the heading is dropped, logged as `mine_hazard`, and the
unit carries on with the next. A shaft blocked at its first step fails the
task. `mine_shaft` does not light its tunnels; `mine_ore` does.

### Memory

With `MEMORY_FILE` set, a unit keeps two facts across restarts, apart for each
world it has been in:

- Where it last died. A unit restarted within five minutes of the death still
  makes the trip back for its drops (needs `RECOVER_DROPS`). The death is
  forgotten once a trip ends, so a restart mid-walk sets out again. A join
  that first stands the unit more than 96 blocks away keeps the death until
  the unit is near enough or the drops are gone. For 20 seconds after the
  first spawn the unit stands still; after that it walks home, rearms and
  takes tasks as usual, and sets out if it comes within 96 blocks.
- The bed it respawns at, seen when the server sets the respawn point beside it.
  With `HOME_POS` unset that bed is the unit's home, so it walks back to it as
  in Nights and home. A bed seen to be gone is forgotten. `HOME_POS` always
  outranks it, and tasks that need a home still read only `HOME_POS`.

Each unit needs its own `MEMORY_FILE`: units that share a volume and a path
overwrite each other's record.

A record that does not parse, or is empty, is moved to `<MEMORY_FILE>.corrupt`
and started afresh (`memory_set_aside`). One that cannot be read is left as it
is and the unit runs without it (`memory_unreadable`). A write that fails is
tried again at the next change.

### Safe mining and progression

These templates take a unit from stone tools to iron tools, with a long-range
goal of an enchanting table. Each is deterministic and covered by simulator
tests; the furnace window is not yet confirmed against a live server (see
below).

**The dive.** `mine_ore` is `mine_shaft` plus ore targeting, torches and an
early stop. It never digs straight down: the stair goes one block down per block
forward, every cell is checked before it is opened, and the skill refuses to
break the block under its own feet. A cell stays closed when a face of it
touches lava, water, magma or an unloaded block, or when a column
of gravel or sand over it ends at a liquid (the existing `mine_hazard` events).
A missing floor is bridged with cobblestone if the unit has some. Over open air, where
the floor has nothing to be placed against, the unit first hangs a block under the step
behind (or, from below, stands one under the floor), so a stair is built out across a
cave two blocks to a step. Before building out, the unit looks down the columns under and
beside the new step: lava there (`lava`), an unloaded cell (`unknown`) or nothing to land on
within 64 blocks (`deep`) ends the heading instead.

```json
{"template": "mine_ore", "entrance": {"x": 0, "y": 64, "z": 0}, "facing": "east",
 "depth": 24, "branches": 2, "branch_length": 16,
 "area": {"min": {"x": 0, "y": 30, "z": -10}, "max": {"x": 99, "y": 70, "z": 40}},
 "to": {"x": 0, "y": 64, "z": 0},
 "ores": ["coal", "iron"], "torches": true, "goal": {"raw_iron": 8}}
```

It takes the `mine_shaft` fields, with depth up to 64, `branch_length` up to 48
and an area up to 160 blocks on an axis, so a dive can reach diamond depth.
`ores` lists 1 to 3 of `coal`, `iron` and `diamond`. `torches` lights the way.
`goal` maps a dropped item (`coal`, `raw_iron`, `diamond`) to an amount; once
every item has been gained since the task began, the unit stops digging, climbs
out and deposits as usual. What the unit came with does not count. The task is
`done` only if the goal was met: a dive that ends short deposits what it found
and fails with `the dive found <n> of <m> <item>` (`no_progress`; a dive cut
short by a full pack ends `: inventory is full` and is `inventory_full`), so a
controller walking the ladder does not resubmit a `done` that gained nothing.

- **Torches.** The skill models block light: torches, lava, lanterns and the
  like light the open cells around them, losing one level per cell and stopping
  at stone (`blockLight`). Where the modelled light at a stand is under 8 and the
  stand is at least three below the entrance, it places a torch on the stand it
  just left, so a stair gets about one torch per three steps. The model reads
  block names, not the server's light values, and treats unloaded cells as dark,
  so it errs toward too many torches. A unit with no torch logs `mine_dark` once
  and digs on; a failed placement logs `mine_torch_failed` and does the same.
  Torches come from `craft` (one coal and one stick make four).
- **Ore.** At each stand the unit looks for wanted ore within 4 cells that is
  exposed to open air, within reach, and takes it. It leaves ore the best
  pickaxe on its hotbar cannot harvest (coal needs any pickaxe, iron stone or
  better, diamond iron or better; logged `mine_ore_skipped`), ore sealed in
  stone, ore that is a floor of its own stair, ore whose break would admit lava
  or water, and ore whose drop it could not walk to. The drop falls up to eight
  cells and the unit then walks beside it, and the path planner does not avoid
  lava (a cell above it counts as standable), so ore is also left if any liquid
  lies in the drop's fall, in the cell it comes to rest in, in the cells around
  that or in the two below it, or if a gravel or sand block sits over the ore
  (`mine_ore_skipped`, `why` `lava`, `water`, `magma` or `falling`). Veins
  that run into the wall are therefore only partly taken. It always holds its
  best pickaxe, and `mine_block` does too.
- **No plain ore gathering.** `coal`, `raw_iron` and `diamond` are not items of
  `gather_and_deposit` or `haul`: the plain mining skill walks to a block with
  no lava, water or fall checks, so ore comes only from `mine_ore` and
  `iron_age`, whose shaft makes them.

**Smelting.** `smelt` cooks an item in the furnace at a cell:

```json
{"template": "smelt", "item": "raw_iron", "qty": 8, "block": {"x": 14, "y": 64, "z": 10}}
```

`item` is one of `raw_iron`, `raw_copper`, `raw_gold`, `cobblestone`, `sand`,
`clay_ball`, `oak_log` (charcoal), the raw meats, `potato`, `cod`, `salmon` and
`kelp`; `qty` is 1 to 64. A furnace standing at `block` is used; an empty cell
gets the furnace the unit carries, set down with `place_block`. The unit then
opens the furnace, loads the ingredient and the cheapest fuel that covers what
is left to smelt (charcoal, then coal, then planks, logs or sticks; a stack too
small is passed over, never mixed), closes the window so it cooks, idles for
200 ticks per item plus slack, and opens it again to take the result. Fuel
already in the slot is topped up with more of the same kind, and a fuel that
cannot be topped up far enough fails the task before anything is loaded. A fire
that goes out with the ingredient still in is lit again from the unit's fuel. A
result slot still empty gets two more waits before the task fails with
`the furnace made no <item>`; one that holds fewer than were asked for is
taken and the unit waits for the rest. A result slot holding another item is
left alone and the task fails with `the furnace's result slot holds something
else`; results are told apart by item type only. The server answers every
furnace request with the new counts and stack IDs and sends no slot update, so
the actuator folds each answer into its copy of the open window; a second take
then quotes the stack the first one left. A run resumed after a fight adds only
what is missing from the furnace. Fuel and furnace are the unit's own. Where
the furnace has still to be placed, a missing item fails before anything moves
with `no <item> in inventory`, `no fuel in inventory` or `no furnace in
inventory`. A standing furnace shows what it holds only once open, so a
shortfall is reported there, after the unit has taken any result of its own.

**The iron age.** `iron_age` chains the whole way from a stone pickaxe and a
carried furnace to an iron pickaxe, axe and sword:

```json
{"template": "iron_age", "table": {"x": 10, "y": 64, "z": 12},
 "furnace": {"x": 14, "y": 64, "z": 10}, "chest": {"x": 8, "y": 64, "z": 10},
 "entrance": {"x": 10, "y": 64, "z": 10}, "facing": "east", "depth": 24,
 "branches": 2, "branch_length": 16,
 "area": {"min": {"x": 0, "y": 30, "z": -10}, "max": {"x": 99, "y": 70, "z": 40}}}
```

with an optional `search` box, as for `bootstrap`. The steps, with every
quantity worked out when the task starts, not when it is submitted (a task
queued behind others, or submitted before the unit spawned, is priced from what
the unit holds when its turn comes; the chain is a `skill.Lazy` that expands on
first start). An item the unit has skips its step, a unit with all three tools
fails at the start with nothing to do, and one whose best pickaxe cannot do the
dives (iron ore needs a stone pickaxe, coal any) fails with `no stone_pickaxe
or better in inventory` before the first dive:

1. Stop at once if neither a standing nor a carried crafting table and furnace
   exist; place a carried table.
2. Fell the logs the sticks need (8 iron ingots' worth of tools take 5 sticks,
   torches one each per craft), searching first, and craft planks and sticks.
3. Dive for the coal that the smelt (one per 8 ingots) and the torches (one per
   craft) need, unlit, into the chest; withdraw it.
4. Craft the torches the dive needs: about depth/3 + branches x length/6 + 2.
5. Dive again down the same stair for raw iron, with torches, to a goal of the
   ingots still missing; withdraw it.
6. Smelt the ingots. With the coal short the smelt falls back on wood, but
   never burns the sticks the iron tools still need.
7. Stand beside the table and craft the iron tools that are missing.

`enchanting_table` is the ladder's long-range goal:

```json
{"template": "enchanting_table", "table": {"x": 10, "y": 64, "z": 12}, "at": {"x": 16, "y": 64, "z": 12}}
```

Like `iron_age`, it decides at the start of the task whether the table is
already held. It fails before walking, naming the first missing item, unless the unit holds 4
`obsidian`, 2 `diamond` and a `book`; then it stands beside the crafting table,
crafts an `enchanting_table` and, if `at` is given, places it there. Fetching
obsidian (a diamond pickaxe and water or lava) and a book (paper and leather)
is not done yet.

`task.Ladder` lists the stages in order (`stone_tools`, `coal`, `iron_tools`,
`diamonds`, `obsidian`, `book`, `enchanting_table`) with the template that
advances each, and `task.NextStage(snapshot)` names the first one the unit has
not finished, for the goal ledger. Like `bootstrap`, the new templates are not
yet in crew-control's template list, so their tasks show as `other` there.

**Not live-checked.** The furnace window: `act.FurnaceLoad` and `FurnaceTake`
send item stack requests naming `ContainerFurnaceIngredient`, `Fuel` and
`Result` with slots 0, 1 and 2 (the window's content order), and the skill
expects the three slots in an `InventoryContent` for the window. If the server
numbers them differently, only the table in `internal/act/furnace.go` changes.
Also unchecked: torch placement against real light levels, the cook time on a
loaded server, and diamond-depth dives (lava lakes are common there).

`goto` walks the unit to within a block and a half of a cell.
It works in the Overworld and the End; every task that changes the world stays
Overworld only, and the camera still draws only the Overworld.
`to` names a place in the dimension the unit is in when it accepts the task. A
`goto` that starts in another one, or changes on the way, fails as
`dimension_changed`. A unit that is dead or not in the world when it accepts
takes the dimension the walk starts in.
`to` is bounded to the lab's flat square: x and z -500 to 499, y -64 to 320:

```json
{"template": "goto", "to": {"x": 0, "y": 0, "z": 0}}
```

`inspect` walks within reach of one chest, opens it, records what it holds and
closes it, taking nothing. `chest` has the same bounds as `goto`'s `to`:

```json
{"template": "inspect", "chest": {"x": 0, "y": 0, "z": 0}}
```

`observe_blocks` walks the unit to a spot it can stand on with the whole box
within four chunks, and reports every block in it from its own world view, so a
finished build can be checked against its plan. Any view distance of 4 or more
streams the box; one longer than about 128 blocks fails as too big to read
whole. `box` corners have the same bounds as `goto`'s `to`, min is
at most max on each axis, and the box holds at most 4096 cells:

```json
{"template": "observe_blocks",
 "box": {"min": {"x": 0, "y": 64, "z": 0}, "max": {"x": 4, "y": 67, "z": 4}}}
```

Unreadable cells — a sub-chunk the server never sent, or a block the unit's
table does not name — are reported as `unknown`. The report travels as one
control event on the task's terminal state: cells are run-length coded against
a palette of block names, and a box whose report cannot fit fails with
`observation too large`, so observe one layer or a smaller box instead. The
observation goes only to the controller, never to the public task record.

`come` and `follow` walk to a player by name, and `return_home` walks to the
unit's `HOME_POS`.

```json
{"template": "follow", "player": "Alex", "max_distance": 32, "max_seconds": 120}
```

A unit knows a player only from its own entity view, so both fail as soon as
the player leaves it, changes dimension or gets farther than `max_distance`
(default 32, at most 64). `come` is done beside the player and fails after
`max_seconds`; `follow` keeps beside them and is done when that time is up
(default 120, at most 600). There is no line-of-sight check: a player behind a
wall is still in view. A unit with no `HOME_POS` refuses `return_home`, which
takes no place of its own.

The walk home, after `return_home` or a respawn, ends on the home cell. Where
that cell has lost its floor, it ends on ground within 8 blocks, preferring
home's height and never more than a block below it, and fails saying so if none
can be reached. Where nothing on the straight line home can be stood on, as over
a lake, it steps to one side, though not within the last 32 blocks, where a lake
across the line still fails the walk. A stand-in ignores yard plots, which the
unit does not know, so it may be on a neighbour's.

When `return_home` can walk no further and the unit is shut in a pit, it pillars
up to 8 blocks with blocks it carries (cobblestone, for one), from its own column
or one nearby, and walks on; it builds at most two pillars a trip. A pit is a
hollow the unit cannot get 16 blocks away from, whose sides are all ground (stone,
dirt, sand and the like) with nothing built on them, and where the land carries on
for 4 blocks beyond each side, dropping no faster than one block a block. So it
does not climb over a fence, over a wall of anything else, or over a wall of
ground up to 4 blocks thick on flat land. It can be fooled by a wall of ground
blocks 5 or more thick, or one banked or stepped down on the far side, which look
like land. A hollow wider than that, or a pit within 4 blocks of a sheer drop, is
refused too. The blocks are recorded, and left until the unit is near them again
(see Scaffold cleanup). With fewer than 8 places left for them it does not climb.
The walk home after a respawn does not climb.

A walk about to give up, and not climbing out of a pit, first searches for a
long way round, such as past the end of a long wall. It stands still while it
does, for up to 7 seconds a search, then follows that way in short hops. A
search covers 32768 standing spots, enough on flat ground to get round a
straight wall reaching 60 blocks to each side from 110 blocks away, and sees
loaded ground only. With home loaded it searches for home, twice a trip at most.
With home not loaded it searches for the loaded ground farthest toward home,
trying 45 degrees to either side if there is no way to that, and walks on in
ordinary hops from there. It searches so again only once it is 32 blocks closer
to home, or has died on the way and come back far behind, and 8 times a trip at
most. A walk that needs more than this fails; where a search found no way, it
says there is no way round.

A visit to a chest (deposit, withdraw, inspect, and the walk for a replacement
tool) does the same once its retries are spent and the unit is in such a pit,
climbing toward a cell by the chest, then tries the chest again. If it cannot
climb, the task fails with `shut in a pit`. A deposit of the block the pillar is
built from can come up short by what went into it. Mining and felling walks do
not climb, nor do the chest visits of `mine_shaft`, a build or the background
behaviours.

A unit whose head is inside a block cannot jump free, so `mine_shaft`,
`return_home` and a chest visit break that block before climbing, and one right
over it if the climb then needs the room. They break only the land itself,
leaves and the blocks units build with, never beside water, lava, a plant that
grows in water or an unloaded cell, and only with air or another such block on
top. Water inside a waterlogged neighbour is not seen and does not stop them. A
block of those kinds that a player put at a unit's head is broken too, and
`mine_shaft` does this even outside its area. After a climb fails, the next one from the same spot waits 30 s, doubling
to 5 minutes, with the task shown as waiting and `trap_backoff` logged once. A
different block at the head, or a way to walk out, ends the wait.

Flowers and saplings are walked through, but no block can be placed into their
cell. A unit that has to climb while standing in one walks to a clear cell and
pillars from there, leaving the plant as it is, and fails if it can reach none.
Felling starts no pillar in such a cell, and planting, shaft torches and stair
supports are not put into one.

`build_blueprint` stamps an embedded blueprint (see Crew blueprints) the way a
builder would: it walks within reach of each cell in build order, breaks a wrong
block, and places the right one from the creative inventory. Only a unit whose
`CREW_ROLE` is `builder` takes it; any other gets 409. The unit must be in
creative mode or be given a `materials` chest (below), or the task fails (a
`dry_run` needs neither):

```json
{"template": "build_blueprint", "blueprint": "small_house",
 "at": {"x": 0, "y": 64, "z": 0}, "rotation": 90, "dry_run": false}
```

The chest holds items, which are not always named as the block: a blueprint's
`materials` list names the items to put in it.

A `builder` that is not in creative mode builds from a chest instead: add
`"materials": {"x": 0, "y": 64, "z": 0}`, a chest outside the footprint. The
unit takes only what the cells still need, goes back for more when a load runs
out, and fails with `the materials chest has no <block>` when the chest is
short. It fails before touching anything when the stamp needs more kinds of
block than its inventory has room for. The unit's
own task API and crew-control both take it.

#### Scaffold cleanup

A stamp reaches cells that are too high from the ground by jumping a pillar of
netherrack (or sandstone, when the blueprint uses netherrack) up to 16 blocks
tall, one at a time, and digging it out before it moves on. For a cell no pillar
reaches by itself, such as the middle of a wide roof, the unit steps from the
pillar's top onto the stamp and back. A unit outside creative mode takes the
scaffold blocks from the materials chest and uses them up (by hand they drop
nothing); the tallest library blueprints need well over 64, so put 256 in.

A cleanup in which nothing comes down and the unit does not move for a minute
fails as stalled and logs `scaffold_stalled`.

Temporary blocks are recorded in `SCAFFOLD_FILE`, with their world and
dimension, before they are placed; at most 32 stand at once. While any are
recorded and no task is running, the unit starts a `remove_scaffold` task of its
own, ahead of the queue, so a cancel, a death or a restart is cleaned up once
the unit is back. A block is broken only while the world still shows what was
recorded there; one left too high to reach from the ground is climbed back to,
with blocks the unit carries or takes from the materials chest the pillar was
stocked from (a creative unit needs neither). A cleanup that fails, times out or is
cancelled counts against it, as do three cut off by the unit dying; the next
waits 30 seconds, and after three counts the unit stops trying. A stamp then builds around what is left and reports
it as `scaffold_left`, and `/v1/state` shows `scaffold` while anything stands.
Submit `{"template": "remove_scaffold"}` to try again, or add `"forget": true`
to drop the record and leave the blocks. An idle unit never starts a cleanup.

The blocks `mine_shaft` climbed on are cleaned up the same way, with the
pickaxe in hand. One below the unit's feet that it cannot get to, as at the
bottom of a hole, is dropped from the record and left there.

A `return_home` pillar is left behind: the unit starts a cleanup for it only when
it is within 8 blocks, and walks back to where it was afterwards. `remove_scaffold`
takes it down from anywhere. At most 32 such blocks are kept,
apart from the 32 above, and none is forgotten to make room. Blocks of it that cannot be reached from below the
unit's feet are dropped from the record, whatever they are made of.

A cleanup breaks what it can from the rim of a hole, and goes down to a block
only where it could get out again, back to where it was or 16 blocks away.

`blueprint` is a file name in `blueprints/` without `.json`. `at` is the
minimum corner of the footprint after rotation. `rotation` is 0, 90, 180 or 270
clockwise and optional, as is `dry_run`. Both corners of the footprint must lie
inside `goto`'s bounds and no axis may exceed 64 blocks. A cell that already
holds its block is left alone, so running a stamp again places nothing. Air
cells are not cleared. `qty` is the blocks to stamp and `progress` those the
world shows right.

A block asked for in a particular state (stair facing, log axis, slab half) is
placed with the click the placement table recorded for it (`internal/place`,
built against server 1.26.60.6): the unit faces and sneaks as recorded, clicks
that face of that neighbour, and reads the state back, breaking the block again
if it came out otherwise. It is left out and counted under `skipped_state` in the
task record's `build`, by block name, when the table has no click for the state,
the click needs the unit above or below the cell, the neighbour to click is
never there, or the world cannot read states back.

A creative unit also makes what no single click lays: it places the block and
clicks it until it matches (repeater delay, comparator subtract, an open door,
trapdoor, gate or lever, more snow layers, candles, sea pickles and turtle eggs,
a double slab), and removes and reports it if the server will not. A bed's head
is judged once its foot is in, and whatever stands where a second half goes is
cleared. See [Placement conformance](#placement-conformance).
A block with no item of its own name is counted under `skipped_item`, as is
`reeds`. `water` is poured from a bucket after all the other blocks but the
crops, doors first. A unit in survival fetches one `water_bucket` a cell from
the materials chest, takes each emptied bucket back there on its next trip and
when the build ends (a bucket it already carried stays with it; a chest that is
full or gone leaves the empties on the unit, and so does a build stopped before
that trip, until its next build takes them back; it does so only while every
bucket stack the last build saw is unchanged, a further stack being taken for
the unit's own, and keeps them all after a restart or a rejoin), and counts the cell under `skipped_item` when the chest has none. A cell is poured only when the block below it and beside it,
and below and beside every planned water cell it reaches, stands and keeps
water in (stone, planks, logs, dirt, farmland, glass and the like), so a
stamp whose walls were left out stays dry and counts its water under
`uncontained`, leaving whatever the cell already holds. Scaffolding does not
count as a wall. It is done once the cell holds a source, not flowing water.
The unit pours from dry ground, its body clear of every water cell of the plan,
so the water does not run over it; where no dry spot reaches a cell or can be
walked to and back from, as in the middle of a wide pool, it pours from the
water. A pool with islands in it, or raised above the ground, can still fail with
`no path`. A `dry_run` counts water under `to_place` without judging its walls.
`build`
also holds `total`, `placed`, `already_correct`, `cleared` and, for a `dry_run`,
`to_place`; it names blocks and counts, never cells. Outside creative mode,
`unbreakable` counts what stands in the stamp's cells that cannot be broken
(bedrock, barrier and light blocks among them), and a stamp that finds any fails
before placing anything. Cells in chunks the unit has not loaded are not
checked until it reaches them. The report is on the task
record only, not in crew-control's events. A cell with no solid neighbour yet is
tried again after the others, then fails the task naming only the block.

The server ignores a block for a cell something stands in, usually an animal.
The unit puts such a cell behind the others, then waits and asks again, for about
half a minute a cell and five minutes a build, before the task fails saying so.

A creative unit lays farmland from its inventory, except where the bed has
turned to `dirt` or `grass_block` with the plan's water already beside it: it
hoes that one where it stands, as taking it up would let the water out, and down
into any hollow under the bed. A unit in survival makes every bed:
it puts `dirt` in the cell with the other blocks, or keeps the `dirt` or
`grass_block` already there, and once the water is in it hoes each bed and plants
that bed's crop before going on to the next. A blueprint's `materials` lists
`wooden_hoe` for this (any hoe does, and another is fetched when one breaks), the
dirt and the seeds. A block standing where a bed goes is replaced only while the
hoes carried, or one more from the chest, have a use left to till it. A farm cell whose hoe, dirt, seed or bucket the chest cannot
supply is left as it is, and the stamp builds the rest: the report counts it
under `skipped_state` (`skipped_item` for water) and, by what was missing, under
`lacking`. Beds left out wall no channel, so their water may count under
`uncontained`. The list has no spares, so stock a few extra seeds: one can be
lost to a trampled crop, and a hungry unit eats the carrots it carries for
planting.

Farmland's `moisturized_amount` and a crop's `growth` are set by the game, so
they are neither asked of a click nor judged: farmland goes in dry and wets
beside water, a seed is clicked onto the top of the farmland and grows, and a
crop at any stage is left standing. Crops are planted after the water. Dry
farmland turns back to dirt within a few minutes, and a fall tramples bed and
crop, so the build looks at both again before a seed goes in and whenever it runs
out of cells, the last time at its end. What was lost is laid again, at most
three times a cell; after that it is counted under `skipped_state`. Dirt under a
`pumpkin` or `melon_block` where farmland is planned counts as right, as a fruit
turns the soil it grows on to dirt.

`repair_build` is for a `mender` unit in creative mode (any other role gets
409). It diffs an area of the larger Colosseum against the generator's plan
from the blocks the unit has loaded, then restores it: it breaks what should be
air and places the planned block, in the console planner's order. `area` is an
inclusive box, at most 64 blocks on each axis, wholly inside the Colosseum's
build box (the lab square `goto` uses stops short of it, so that box is the
bound); `plan` is `colosseum`; `dry_run` is optional and only reports:

```json
{"template": "repair_build", "plan": "colosseum", "dry_run": true,
 "area": {"min": {"x": -320, "y": 60, "z": -770}, "max": {"x": -300, "y": 70, "z": -750}}}
```

The result is one line on the finished task's `reason`: damaged cells by kind
(`missing`, `intruder`, `replaced`) and by zone, worst first, then the top
changes; a real run leads with what it repaired and ends with what is still
wrong. Cells the unit has no chunk for are never touched. Redstone wire,
repeaters and comparators are placed with their items; water, and other blocks
whose item has another name, are left. A block that is right
except for a state the placement table can set is broken and put back only if it
is a stair, slab, log or pillar, lantern, end rod, ladder, lever, repeater,
trapdoor or piston. Everything else is left and counted, as are blocks with no
item, so doors, beds, containers and crops are never broken for a state. A
missing door is put back facing as planned, with the hinge the server picks. If the
second placement fails, the cell stays empty until a later run. A stair or slab with
nothing under it is built against a neighbour, and one judged before its
neighbour was back is mended by running the task again. A task fails, naming
`arenarepair`, when the
damage is over 1000 cells,
and while a hostile mob or a player outside the crew names is within 32 blocks.
The mender must start within walking distance, on loaded chunks.

Crew runs one task at a time. A session end or death fails the running task
(`session ended`, `unit died`) and queued tasks wait for the next spawn.
Bodies are capped at 4096 bytes (413) and at most 16 tasks may wait (429).
Task logs carry the id, template, state and reason, never the request.

**Failure reason codes.** A failed task also carries `reason_code`, a closed
code for the free-text `reason`, which stays as it was. Numbers inside a
reason (`status 6`, `after 3 breaks`) do not change the code, so failures group
and chain without parsing strings. It is on the `task_finished` log line, in the
task record, and on the report to the controller; a controller that rejects
unknown fields gets the report again without it. `kit_failed` carries the same
field. `session_id` (random per connection) is on `task_finished`,
`kit_failed`, `died`, `respawned`, `session_error` and `session_ended`.
`kit_failed` and `session_error` are also posted to the controller's
`/v1/units/{id}/unit-events`, best effort (a few retries, then dropped; a
controller without the route is not retried), so the history can link a later
failed task to them. `/v1/state` carries `session_id` for the same reason.

**A haul's log lines.** A standing plan can haul every couple of seconds, so a
haul logs no `task_submitted`, `task_started` or `chest_contents`. Its one
`task_finished` line, written however it ended, adds `moved` (items put into the
destination) and `last_chest` (what the last chest it closed held). A haul still
running after 10 seconds logs `task_started` then, once.

**A missed drop.** When a broken block brings nothing, the unit writes
`pickup_missed`: `block`, `target` (the block broken), `started` (false when the
block went before the unit began on it), `feet`, `rest` (the cell the drop was
expected in), `miss` (1 to 3), `free_slots` and `drops`, the item entities
within 6 blocks: `id` (the entity, the same in every unit's log), `item` (the
server's network id), `count`, `pos`, `new` (not lying there before the break,
left out when `started` is false) and `gone` (seen, then taken or removed). An empty
`drops` means the server reported no item there. Sapling gathering, where most
breaks bring nothing, writes none.

**Why a session dropped.** A read that fails writes `session_closed`: `cause`
(why the connection closed), `disconnect_received` and `disconnect_reason`,
`ms_since_last_packet`, `packets_read`, `sub_chunk_requests` and
`last_library_error`. A bare `use of closed network connection` means the unit's
own client closed it, and `last_library_error` says why. The network libraries'
warnings and errors are logged as `library_log`, at most 20 a minute per
session (`suppressed` counts the rest, with one last line at the session's end
if any are still uncounted), truncated, with payloads, tokens,
addresses, account ids and quoted text redacted. `source` is `raknet`,
`gophertunnel`, `nethernet` or `library`. The agent writes the same event with
the same fields.

**A server that goes silent.** A connection can stay up while nothing is
delivered over it, and the unit would then work against a frozen world. After 2
minutes with no packet processed, counted from the spawn, the unit logs
`server_silent` (`quiet_s`), counts it in `crew_silent_sessions_total`, drops the
connection and reconnects. Until then the unit may still report tasks done. A
server sends an idle unit a packet every few seconds. The transport drops a
frozen server process first, but not a hung world whose network thread still
answers; this catches that too. `quiet_s` is the time since the last packet,
which the checks can leave up to 10 seconds past the limit. Silent sessions in
a row double the wait before the next attempt, from `RECONNECT_MIN_MS` up to 10
minutes; a session that lasted 30 minutes, or one that got into the world and
ended any other way, starts the count over. An attempt that never spawned
resets neither the count nor the wait, however long it took to fail.

| Code | Meaning | Example reason | Raised by |
| --- | --- | --- | --- |
| `missing_tool` | the tool or material a skill needs is not held | `no axe in inventory`, `not enough blocks to shelter (need 10)` | mining skills, shelter |
| `kit_chunk_not_loaded` | kit chest's chunk not loaded yet | `the chest's chunk is not loaded` | kit visit |
| `kit_no_path` | no way to the kit chest | `getting to the chest: walking to the goal: no path` | kit visit |
| `kit_chest_timeout` | chest never opened | `chest did not open within 300 ticks` | kit visit, chest skills |
| `kit_visit_timeout` | the whole visit overran | `visit took too long` | kit visit |
| `session_lost` | connection ended mid-task | `session ended`, `wire down` | runner |
| `deposit_rejected` | server refused a chest transfer | `server rejected the deposit with status 6` | deposit, withdraw |
| `inventory_full` | no slot or part-filled stack for what the unit is after | `inventory is full` | mining skills, haul, gather |
| `chest_full` | no slot of the chest takes the item | `chest is full` | chest skills |
| `no_pickup` | breaks yielded no item | `no pickup after 3 breaks`, `no pickup for 1 cut oak_log, left behind` | mining skills |
| `no_reachable_target` | nowhere to stand within reach, or nothing of the kind to reach | `no standing spot within reach of the chest`, `no reachable stone in the area`, `no oak_log found in search area` | chest, place, observe, explore |
| `trap_climb_failed` | could not climb out of a trap | `climbing out of a trap: ...` | climb |
| `inventory_desync` | inventory never showed the transfer | `inventory did not show the deposit within 40 ticks` | deposit, withdraw |
| `chunk_not_loaded` | target chunk not loaded | `the chest's chunk is not loaded` | chest skills |
| `no_path` | the pathfinder found no route | `haul gave up after repeated failures: ...: no path` | any walking skill |
| `placement_failed` | a block could not be put where the plan needs it | `bridging a missing stair floor: no solid neighbour to place against` | shaft, place |
| `no_progress` | an action ran and changed nothing | `block did not break`, `no progress after 5 replans` | mining, climb, shaft |
| `unit_died` | the unit died with the task running | `unit died` | runner |
| `unsafe_nearby` | the task stood down for a hostile mob or a stranger, or a mob broke in | `a hostile mob is nearby`, `the shelter was breached` | repair, shelter |
| `dimension_changed` | the unit left the dimension the walk's goal was in | `the unit changed dimension` | goto, come, follow |
| `movement_corrected` | the server keeps pulling the unit back | none: never a task's reason | crew-control's `rubberbanding` event, from `movement.corrections` |
| `declared`, `retired`, `retry` | a unit was declared, retired, or a failed step restarted | none: never a task's reason | crew-control's `lifecycle` events |
| `pod_unreachable`, `heartbeat_lost` | crew-control never heard the unit, or lost it | none | crew-control's `lifecycle` events |
| `token_rejected`, `world_mismatch`, `declaration_mismatch`, `name_collision` | the unit is not who it was declared as | none | crew-control's `lifecycle` events |
| `auth_failed`, `protocol_mismatch`, `spawn_timeout`, `join_failed` | the unit did not get into the world | none | crew-control's `lifecycle` events |
| `operator_drain`, `declared_retire`, `drain_timeout`, `unit_draining`, `return_incomplete`, `release_incomplete` | a unit is being taken out of service | none | crew-control's `lifecycle` events |
| `other` | anything not listed | `something nobody wrote a rule for` | the fallback |

A walk with no path from a space walled in on every side ends `no path (in a
hole)` when the goal is more than one block higher up, and `no path (shut in)`
otherwise. A pit with a stretch of water on its floor gets neither.

A reason that matches no rule is `other`; the rules are one table in
`internal/task/reason.go`, checked by a test.

```
curl -H "Authorization: Bearer $TASKS_TOKEN" \
  -d '{"template":"gather_and_deposit","item":"oak_log","qty":16,"chest":{"x":-4,"y":100,"z":0}}' \
  localhost:8081/v1/tasks
curl -H "Authorization: Bearer $TASKS_TOKEN" localhost:8081/v1/tasks
```

## Rendered camera

With `CAMERA_ENABLED=true`, crew streams the chunks, entities and its own look
direction it already receives to a browser page that draws the view with
three.js:

- `/camera`: the page
- `/v1/camera/ws`: the websocket the page reads
- `/v1/camera/stats`: counts only
- `/v1/camera/atlas.png` and `/v1/camera/atlas.json`: the texture atlas and its block table, 404 until built
- `/v1/camera/mesher.js`: the page's meshing worker
- `/v1/camera/blockent.js`: the page's sign text, banner patterns and head art
- `/v1/camera/items.png` and `/v1/camera/items.json`: one item icon sprite sheet and its name lookup, 404 until built

The stream is a position channel and has **no authentication**, so the unit
gets no ingress of its own; crew-control proxies an allow-list of these routes
publicly. Reach a unit directly from your machine with a port-forward and open
`http://127.0.0.1:8080/camera`:

```
kubectl -n <namespace> port-forward deploy/<crew deployment> 8080:8080
```

This works with the default `STATUS_ADDR` because a port-forward connects
inside the pod's network namespace. A viewer beyond `CAMERA_MAX_VIEWERS` is
refused with 503, and one that cannot keep up is disconnected and reconnects.
A plain GET of `/v1/camera/ws` attaches nothing and answers 503 when the cap
is reached and 426 otherwise; the page uses it to tell a refusal from an
outage. The page loads three.js from a CDN, so the browser needs internet
access.

The page uses relative URLs, so it also works under a path prefix such as
crew-control's `/units/{id}/camera`. `?mode=first|third|orbit|top` picks the
camera (first person by default; in orbit, drag turns and the wheel zooms),
and outside first person the unit's own body is drawn. `?hud=0` hides the
overlay and debug text and skips the state poll, for wall tiles. A
same-origin `postMessage({type: 'crew-camera', mode})` switches mode without
reconnecting.

A new viewer is replayed the sub-chunks within 4 chunks of the unit, nearest
first, pulled as it reads; orbit and top-down ask for 6 instead. `?r=N` on
the page picks another radius for every mode and `]`
widens it (up to 32). Sub-chunks travel as a material palette plus bit-packed
indices and moving entities as one batch per 50 ms tick; the byte layout is
documented in `internal/camera/wire.go`. `/v1/camera/stats` also reports bytes
sent, sub-chunks sent, viewers dropped for lagging and viewers refused.

### Block ids and wire versions

Every distinct block name a unit streams, a stair or slab shape variant
included, gets a two-byte id for the life of the process, so no block shares a
texture with another. Wire version 4 carries those ids; a sub-chunk palette may
list up to 4096 of them. A materials frame defines only the ids it lists, so
the table grows by what is new rather than being resent whole (1500 materials
cost about 45 KB on the wire instead of about 30 MB). The page keeps each
sub-chunk's cells as 16-bit values, 8 KiB instead of 4 KiB.

The page asks for version 4 with `?wire=4` on the websocket. A page loaded
before an upgrade asks for nothing and is sent version 3: the server rewrites
each frame on that connection, ids above 255 all draw as id 255 (the old
behaviour), and the whole table is rebuilt for each materials frame. A new
page that reads a hello of 3 (a server that predates 4) decodes one-byte ids.
Roll the server first: tabs open across the rollout reconnect at version 3
until reloaded, and nothing breaks in either direction.

The mesher worker is told only the ids that are new and re-meshes a sub-chunk
only if a cell already named an id that was not yet defined. Frustum culling
and the worker's message shapes for meshes are unchanged.

## Lab

`lab/compose.yaml` is a throwaway Bedrock server with cheats on and online
mode off (`ONLINE_MODE: "false"`, `ALLOW_LIST: "false"`), so crew can join it
with `MC_OFFLINE=true` and no Microsoft account.

Offline mode is lab-only. FWB runs online mode, which verifies every client
against Xbox Live and rejects an offline one outright, so an offline unit can
never join it; a FWB unit needs a real account and `MC_OFFLINE` unset. Offline
mode skips the auth cache entirely and logs one `auth_offline` line at start so
such a unit is never mistaken for a signed-in one.

The compose file also runs three units from the real image, `crew-01` Agate,
`crew-02` Basalt and `crew-03` Cobble, with the camera on and their status
ports published on `127.0.0.1:8081` to `8083` only:

```
export TASKS_TOKEN=$(openssl rand -hex 16)   # compose passes it to every unit
docker compose -f minecraft/crew/lab/compose.yaml up -d --build --remove-orphans
curl -s localhost:8081/readyz
```

A unit's number (`CREW_ID`, `crew-NN`) is fixed and its name (`MC_USERNAME`,
16 characters at most) is what players see. They are never renamed or reused.

### Proven kills

A `testfor` that matches nothing does not show a death: it misses a living mob
in an unloaded chunk, and an unnamed warden that dug away. So the arena director
puts every boss and wave mob on the scoreboard objective `crew_arena` or
`crew_boss`, where the entry stays until the mob dies. A count that reaches zero
with an entry left is `unknown` (a boss test or wave run) or `aborted` (a
scenario fight), and scores nothing.

The Overworld turns a piglin or brute into a zombified piglin, and a hoglin into
a zoglin, about 15 seconds after the summon, and the new mob has no tag and no
entry. Every poll the fight sends those mobs `stop_zombification_event`, which
restarts the countdown, so they stay as summoned. If one changes anyway, the
fight scores nothing however it ended, and its cleanup kills changed mobs by
type.

Scorecards carry the version of the fight rules in `rules`. A `brute-boars` card
with none that ran 15 seconds or more was fought against mobs that had changed,
so `trainreport` and the campaign summaries leave it out and count it.

### Dragon fight

`lab/arena.sh dragon <lab> --runs 10 --tasks-url <name=url,...> --status-url <url>`
fights the End's own dragon and appends one record per run to
`~/.local/state/arena-runs.jsonl`, the log `boss` writes, so kill times and
deaths compare with the other bosses (`boss <lab> --summary`). `--tasks-url`
names each unit's task API, its token taken from `TASKS_TOKEN`.
With `--status-url`, a record's `perches` holds each warrior's `seen`,
`reached`, `hit` and `elsewhere` for that fight, and `squad_perches` matches
them across the squad: `seen`, `nobody_reached` (perches no warrior came within
range of) and `elsewhere`. `squad_perches` is absent unless every warrior's
perches were read.

- The warriors must be online. Each one's dimension and position are read
  first, and it is put back there on every way out, an interrupt included.
- The places are also kept on disk (`--state`, beside the run log) until every
  unit is back, so a run after a killed one still returns them home, and
  replaces the dragon it left.
- The squad enters the End before anything is counted, so an End nobody has
  visited spawns its own dragon rather than getting a second one.
- Before each fight exactly one dragon must be alive. None alive gets one
  respawned the way a player does it: the first warrior sets an end crystal on
  each side of the exit portal (the `place_crystal` task), protected by
  resistance for as long as it is placing. A console cannot do
  it, as crystals it places start no respawn. A respawn that fails stops the
  series; `--summon-fallback` summons a dragon instead. Each record's `dragon`
  says `alive`, `respawned` or `summoned`. A dragon the squad did not kill is
  replaced, so every run starts against a whole one.
- **End crystals are removed** before each fight, or they would heal the dragon
  and the warriors cannot reach them. A respawn puts the pillar crystals back,
  and the next fight removes them again.
- The exit portal lit by the last kill is cleared before the next fight, or it
  would carry a warrior under the perch home.
- A warrior that dies respawns in the Overworld and is sent back.
- The dragon flies far from the island, so 320 by 320 blocks around it are kept
  loaded by four ticking areas, `crew-dragon-0` to `3`. A server that does not
  take all four stops the test.
- Each fought dragon, summoned ones included, is put on the scoreboard
  objective `crew_dragon`. Its entry stays while the dragon is unloaded and
  over a server restart, and goes when it dies, so a run is `killed` only when
  `testfor` finds no dragon and the entry has gone, which takes up to about 15
  seconds. A server killed without saving can lose a dragon along with its
  entry, so each fight also writes its own number on `crew_dragon_run`, after
  the entry, and a kill counts only if that number is still there. If the entry
  is still there after 30, either objective is gone or the number is, the run is
  `unknown` and the log says why. `--summary` counts those apart, in `unknown`,
  and they score nothing. `seconds` ends when the dragon is gone, not when its
  entry is. A wipe or timeout looks once more a few seconds later, for a dragon
  that died as the fight ended, and stays what it was if that look fails.
- The exit portal is not read: it stays dark after a kill with nobody in the
  End, and lights whatever became of a summoned dragon.
- A `kill` that leaves the entry gets the End loaded again and a second try. If
  it is still there the run fails, and no later run fights until it is gone. It
  may be outside the loaded areas, so have somebody in the End near it, load the
  area, deal with the dragon, remove any ticking area added to find it, then
  `scoreboard objectives remove crew_dragon` and
  `scoreboard objectives remove crew_dragon_run`.
- A dragon the last fight left alive is killed on the way out. A fight that
  fails partway is logged as `aborted`; a warrior that cannot be sent back
  counts as down and is sent again.
- A `k8s:` lab needs kubectl on the lab's context, and `--tasks-url` takes only
  this host or a lab unit's service.

### Console replies

The Go tools that drive a lab console share it with every other session, and a
reply carries no request id. So each command is sent between
two `tickingarea remove crew-reply-…` lines, and only what the server logs
between their two answers is read as its reply. The markers change nothing.
Their `No ticking areas named crew-reply-…` errors in the server log are
expected, and `arena.sh build` and `courses.sh` do not count them.

The three lines are sent together, but `send-command` writes them one at a
time, so another session's command can still land between them. The window is
very small. A second `testfor` answer that disagrees is caught; a stray reply
to any other command is not.

A command whose closing marker is not logged within 10 s has no reply, which is
not the same as an empty one or a count of zero. The director asks a count
again and lets other commands pass; the player list and `save query` are asked
again, the latter for about 90 s at most; `save resume`, duel setup and tag
commands are waited for without being sent twice, except the mid-round
elimination tag, which gets one wait. A check that still has no answer refuses.

The mob loot commands are sent again, up to ten times, since each can be
repeated. In the dragon fight a silent console is never read as a warrior's
death, and never gets a dragon summoned; the list of ticking areas and the
search for the portal's rim wait for late answers.

### Creative for menders and builders

`mender` and `builder` units work in creative, and only the server console can
set that: `lab/creative.sh <lab> Dusty[,Name...]` runs `gamemode creative` for
each named unit that is online, and again whenever one rejoins, because an
offline lab unit is a fresh survival player on every login. It polls the
console's `list` every 3 s and always stops: `--max-duration` (default 30m,
at most 12h), `--max-commands` (default 100) or Ctrl-C; `--once` makes one
pass and exits 3 if a named unit was not online. A rejoin faster than the poll
is missed, so poll no slower than a unit's reconnect. Targets other than the
crew lab need `--confirm-lab`, and FWB is refused. The unit itself must have
`CREW_LAB=true` and `CREW_ROLE=mender` or `builder`. `lab/compose.yaml` has
a commented `crew-04` example (not run by default) and a commented
`VIEW_DISTANCE: "6"`: at the image's default of 32 about half of one spike's
joins were closed by a first-join burst over the client's 16 MiB batch limit.

A creative take goes into an empty hotbar slot. With none empty it replaces
the least recently used slot that an earlier take filled, destroying that stack
in the same request, so a task may use more block types than the hotbar has
slots; the unit's own tools and food are never replaced. A hotbar full of
anything else fails the take with `no empty hotbar slot for the item`. Block
types are taken as the work reaches them, so a task that alternates among more
than nine types pays a take each time one comes round again.

### Gather-and-deposit scene

`lab/scene.sh <lab> [unit]` builds a stone-free platform, a quarry
and a chest, then puts the unit on the platform with a wooden pickaxe:

```
minecraft/crew/lab/scene.sh lab Agate
```

On the cluster lab, name the server pod instead of a compose service. The
scene erases a 17x8x17 area, so a `k8s:` target needs `--confirm-overwrite`:

```
minecraft/crew/lab/scene.sh --confirm-overwrite k8s:<namespace>/<lab-server-pod>
```

The cluster lab is joinable by real players (details in the deployment repo),
so lab commands target the unit by name and never `@a`: the script's second
argument is the unit's username. `scene.sh` defaults it to `crew-1`, the name
from the single-unit lab; the compose lab now runs Agate, Basalt and Cobble, so
pass a name there or use `parallel-scene.sh`. `send-command` exits
0 even when the server rejects a command, so check the server log. The scene
needs cheats, so it only ever runs against a lab; crew itself sends no command.

### Three units in parallel

`lab/parallel-scene.sh [--confirm-overwrite] <lab> [agate] [basalt] [cobble]`
clears 25x8x25 around the origin and builds a quarry, a grove of ten oak
trunks, two outbox chests and a store chest (the layout lives in
`lab/parallel-layout.sh`), then places and equips the three units by name.
`lab/parallel-demo.sh <compose|k8s:<ns>> [timeout-s]` submits one task each:
Agate mines 16 cobblestone into outbox A, Basalt fells 16 oak logs into outbox
B, and Cobble hauls both into the store. It prints
`<id> <name> <state> <reason> <seconds>` per unit and exits non-zero unless
all three are `done`. The units share nothing but the chests.

```
minecraft/crew/lab/parallel-scene.sh lab
minecraft/crew/lab/parallel-demo.sh compose 600
```

The `k8s:<ns>` form port-forwards `deploy/crew-01` to `crew-03` on 18081 to
18083 and reads the token from Secret `crew-tasks`; it needs
`--confirm-overwrite` on the scene like the single-unit one. It waits for each
forward to answer `/healthz` before sending the token and refuses a local port
that is already in use. A timeout, error or interrupt cancels every task still
running. The gatherers get the scene's cleared box as their `area`.

### Twenty units with standing work

The cluster lab runs `crew-01` to `crew-20` at once, each with a `WORK_PLAN`
(see Configuration) in a 32x32-block plot of its own, so none shares a block or
a chest with another. The deployment chart derives plot and plan from the
unit's number and `role`, and a behaviour pack on the server keeps each plot
supplied once a minute:

| Role | Plan, in rotation |
|---|---|
| `miner` | gather 16 cobblestone from the plot's quarry into its chest |
| `chopper` | fell 8 oak logs from the plot's grove into its chest |
| `hauler` | move 64 cobblestone from one chest to the other, then back |
| `shaft` | `mine_shaft` from two entrances in the plot's south strip, into the chest |

Because the pack runs `tp`, a unit that joins or respawns at the hub is sent to
its plot; it also gives the unit its pickaxe or axe and bread. `JOIN_DELAY_S`
spaces the first logins. A plan task yields to anything submitted through the
Task API or crew-control, so an operator's job starts at once.

### Test fields

`lab/courses.sh [--confirm-overwrite] [--plan <file>] <lab> grounds|courses|trees|works|signs`
builds one of four fixed test fields on the lab's flat ground (grass at y 63)
around the spawn hub at x -61..51, z -519..-323. Each is a 3x3 grid of 40x40
cells with roads between, joined to the hub's gates or to the next field by
paths:

| Field | Box | Cells (north row first, west to east) |
|---|---|---|
| `grounds` | x 150..293, z -500..-357 | tree grove (9 woods), ore quarry, liquids and hazards / chests and workstations, beacon plaza with a block gallery, redstone / farm, animal pens, pathfinding course |
| `courses` | x -294..-151, z -500..-357 | drops 1-4, trenches 1-4, jump steps, gaps / pit, low ceilings, water pool, lava behind glass / slabs, stairs, fences, ladders, doors, thin blocks; pads 1-12 (16x16) and 13-15 (38x38) |
| `trees` | x -444..-301, z -500..-357 (west of `courses`) | nine fixed oaks, numbered 1-9 by difficulty, natural trees of 16 species, two-by-two giants / dense oak wood, terraces with fixed oaks, mangrove swamp / sapling nursery, lumber yard with deposit chests, huge nether fungi |
| `works` | x 150..293, z -200..-57 (south of `grounds`) | powered rail loop with a minecart, boat ring with a blue ice lane, fenced arena with armoured dummies / iron doors worked by buttons and levers and a trapdoor hatch, five climbs to a landing (bubble column, ladder, scaffolding, vines, spiral stair) and a magma column down, trench bridges 3/2/1 wide and stepping stones / 30-block surface lanes, clutter, a roofed tunnel maze |

A unit's gather `area` can be one cell: the grove, the quarry and the chest
rows are the work yards. The fixed oaks in `trees` are the same blocks on
every rebuild, so a felling test can count logs; oak 1 has a 4-log trunk,
oak 3 a 12-log trunk that needs a pillar, oak 5 a 2x2 trunk. The other trees
there are the game's own tree features and grow differently every rebuild,
and the field clears 48 blocks up because the giants outgrow 32. Pads are blank on purpose; a test may clear one
(air from y 64 up) and build on it each run. Every number is drawn on its pad.

`cmd/labcourses` generates the commands; the script loads the chunks with
ticking areas, streams the commands to the server's stdin, waits for a logged
end marker and counts real errors. A rebuild replaces the field, including
its stocked chests and its animals, and reports zero errors when everything
placed. `--plan` feeds a saved `labcourses <field>` output instead of running
the generator, for hosts without Go. A `k8s:` target needs `--confirm-overwrite`:

```
minecraft/crew/lab/courses.sh --confirm-overwrite k8s:<namespace>/<lab-server-pod> courses
```

`works` sits inside x and z -500..499, outside which a unit refuses to walk,
and more than 200 blocks from the hub, within which the unit kit pulls a
working unit back to its yard. `fixtures` is not a field of its own: it puts
back only what the field test's gather and fell cases use up (the grove, the
quarry, the fixed and dense oaks) and empties the chests they fill.

`signs` places the hub's labels: a credit for the hub's author at spawn, a
direction label inside each east and west gate, and a name at each field's
end of the gate paths. They are name-tagged armor stands, because the console
cannot write sign text and the server ignores block placement from a bot. A
rebuild replaces each stand rather than adding one.

#### Nightly rebuild

The lab chart can rebuild fields every night so a test starts clean
(`labRebuild` in `charts/crew-lab`). The crew image carries `/labcourses`; an
init container runs `labcourses -o <dir> grounds courses trees works`, which writes
`<field>.plan` files and the two lab scripts into a shared volume, and a
kubectl container runs `nightly.sh` from there. `nightly.sh` is the only
extra logic: for each field it checks `list` and `tickingarea list`, then
calls `courses.sh --confirm-overwrite --plan <field>.plan`, the same feed as
a manual run. It skips (exit 0, one log line) while a human is online, and
waits up to `STALE_AFTER` seconds for another rebuild's `crew-course-*`
ticking areas to go away before removing them as stale and carrying on. It
exits 1 if a field reports errors or the server's state cannot be read.

A player is human unless `NON_HUMAN` names them or their latest `Player
connected:` line in the server log has an empty `xuid`: people sign in with
an Xbox ID, offline-auth bots such as test bots never do. A player without a
connect line counts as human, since a rebuild destroys the field under them.

```
LAB=k8s:<ns>/<pod> FIELDS="grounds courses trees works" PLANS=<dir> \
  NON_HUMAN="Agate Basalt load-*" STALE_AFTER=900 \
  nightly.sh
```

#### Field tests

`lab/fieldtest.sh k8s:<namespace> [case-glob] [timeout-s]` drives idle units
(only those that join the lab's own server, and never a mender, whose home is
outside the lab square) through the fields and prints one line per case as it
finishes, then a summary:

```
drops-ledge-1 crew-07 pass done,server_pos=-283.5,64.0,-487.5 41
summary pass=1 fail=0 could-not-run=0 units=1 seconds=44
```

It exits 0 only when every selected case passed, 1 when one failed, 3 when some
could not run, 4 when a borrowed unit could not be restored and 2 for bad
arguments. A `could-not-run` line says why; it is never counted as a pass. The
cases cover goto onto each ledge, across each trench and up
each jump step (the planner refuses steps 5 and 6, where a miss would hurt),
into the shapes cell and onto pads 1, 7 and 13, plus a
cobblestone gather in the quarry, an oak gather in the grove and a haul between
two storage chests. In the tree field they fell fixed oaks 1, 2 and 3 (each
confined to one trunk's box) and the dense wood, depositing into a lumber-yard
chest; in the works field they cross the 3-, 2- and 1-wide bridges, climb to
the landing at y 77 and pass through a gates-cell iron door. `--list` prints
the names; `--units crew-04,crew-05` limits the units (a unit whose `MC_HOST` is
an IP address, as on NetherNet, does not count as joining the lab); `--reset
grounds|courses|trees|works --confirm-overwrite` rebuilds a field first (the
gather and haul cases deplete stocked chests, fell oaks and fell the grove).

- The gather and fell cases need a pickaxe or an axe, and every gatherer on the
  lab is on a work plan. `--borrow --confirm-overwrite` runs them on the idle
  builder, after the other cases: it rebuilds `fixtures`, holds the builder in
  survival with the unit kit's `kit_survival` tag, gives it the tools it lacks
  and tops its dirt up to 16. On a normal exit, an error or Ctrl-C it removes
  the tag, takes back what it gave (no more dirt than it gave, if the builder
  had some), checks the builder is in creative with its other items and sends
  it back where it stood. **A pass there does not check a gatherer's own kit or
  work plan.** The rebuild replaces blocks, so it can fill blocks around any
  other unit standing in the grove or quarry.
- A borrowed run leaves some things behind. The builder keeps what it
  collected. An interrupted run does not rebuild `fixtures`, so the grove,
  quarry and oaks stay as they were cut, with any dirt pillars, and the deposit
  chests keep their logs; the next `--borrow` run rebuilds them first, or
  `courses.sh ... fixtures` does. A builder retired because something else
  gave it work gets the tag and tools taken off under that work, is not
  teleported, and `fixtures` is not rebuilt. A run killed with SIGKILL restores
  nothing; the next one reports `borrow_unit_is_already_in_survival` instead of
  borrowing the builder, and on the console `tag <name> remove kit_survival`,
  clearing the given tools and `gamemode creative <name>` put it right.
- A unit is used only when nothing is queued or running on it and nobody but
  this run has touched it for 120 seconds (`FIELDTEST_QUIET_S`), so a load test
  or a crew-control job keeps its units. Each unit runs one case at a time;
  tasks the run did not start are never cancelled, and tasks it did start are
  cancelled on a timeout, an error or Ctrl-C.
- A unit knows only the terrain near it, so a goto hundreds of blocks away
  has no path. The script first walks the unit along the roads between cells,
  in hops of at most 64 blocks, until the target is in reach.
- A goto is also checked on the server: `querytarget` must place the unit
  within 2.5 blocks across and 2 up or down of the cell. The answer names
  nobody, so one that is not the only answer since the query is not trusted.
  The task result is all there is for a chest, since the console cannot read
  one.
- A new case is one line in `cases_table`: `name|pre|task|expect`, where `pre`
  is an optional `x y z` to goto first, `task` is `goto x y z` or a template
  JSON object, and `expect` is `done` or `failed`. A `failed` case passes only
  when the planner refuses it with `no path`, shown as `refused_as_expected`
  and counted in `pass`, with a note of how many; a timeout, a death, a lost
  session or an arrival fails it. Steps 5 and 6 start on top of step 4, but a
  missing or blocked step 5 or 6 still looks like a refusal.
  `lab/fieldtest.test.sh`
  checks the table (unique names, valid JSON, coordinates inside a field, area
  spans) and the argument handling without a cluster.

CI runs every `lab/**/*.test.sh` on a crew change, and the tests of the
nightly rebuild's scripts again in its `alpine/k8s` image, whose BusyBox tools
differ from GNU's.

### Crew blueprints

Blueprint JSON lives in `blueprints/<name>.json`. Each file has a `name`, a
`kind` (`house`, `redstone`, `farm` or `infrastructure`), an `x/y/z` size,
palette entries containing Bedrock block names and optional `states`, and one
compact `layers` string per Y level. A layer stores X fastest, then Z; each
character indexes the palette through
`0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz-_`. Layers
are bottom-up. `build_order` is optional: absent, the placement order is
derived layer by layer bottom-up, solid blocks before blocks that need
support (torches, lanterns, doors, ladders, redstone_wire, repeaters,
comparators, levers, buttons, pressure plates, rails, carpets, signs, vines,
trapdoors, plants, snow layers, flower pots), and the validator's support check runs against that derived
order. An explicit `build_order` overrides it — every `{x,y,z}` cell exactly
once, bottom-up — and is validated the same way. `materials` is checked
against the blocks (air is omitted and a two-part door counts once; farmland
counts as `dirt` and adds one `wooden_hoe`, a crop as its seed, and a water
cell as a `water_bucket`). Sizes
are limited to 48 blocks per axis and the compact palette to 64 entries.

`internal/blueprint/library_test.go` holds every file in `blueprints/` to more
than that, so a new one is checked without being listed: nothing a survival
player cannot place or carry and, in every rotation, a torch, door, plant or
other attached block has its support when its turn comes, and the build gets
through the queue the way a unit works it, putting a cell with nothing to click
back once. Pillars are not played. Cells a unit leaves out, and the
blueprints where a build gives up or strands a block, are declared there; a blueprint with
no entry has to build whole.

The library:

| Kind | Blueprints |
|---|---|
| farm | `animal_pen`, `carrot_field`, `farm_plot`, `pumpkin_melon`, `stable`, `sugar_cane`, `wheat_field` |
| house | `cottage`, `longhouse`, `small_house`, `starter_hut`, `storage_shed`, `two_storey_house`, `villa_garden`, `watchtower` |
| infrastructure | `bridge`, `lighthouse`, `market_stall`, `mine_entrance`, `road_lamps`, `wall_gate`, `well` |
| redstone | `auto_crop_farm`, `auto_smelter`, `hidden_staircase`, `item_sorter`, `lamp_clock`, `piston_door`, `redstone_sample` |

For example, the sample redstone check uses this shape:

```json
{
  "name": "redstone_sample",
  "kind": "redstone",
  "size": {"x": 5, "y": 2, "z": 3},
  "palette": [
    {"name": "air"},
    {"name": "stone"},
    {"name": "lever", "states": {"lever_direction": "up_east_west", "open_bit": false}},
    {"name": "unpowered_repeater", "states": {"direction": 3, "repeater_delay": 0}},
    {"name": "redstone_lamp"},
    {"name": "redstone_wire"}
  ],
  "layers": ["..."],
  "materials": [{"item": "stone", "count": 5}],
  "checks": [{
    "set": {"x": 1, "y": 1, "z": 1},
    "block": {"name": "lever", "states": {"lever_direction": "up_east_west", "open_bit": true}},
    "expect": {"x": 3, "y": 1, "z": 1},
    "expected": {"name": "lit_redstone_lamp"}
  }]
}
```

The abbreviated arrays above are illustrative; the complete checked-in
blueprints include every layer cell. Import a Bedrock little-endian
`.mcstructure` from the repository root with:

```
go run ./minecraft/crew/cmd/labcourses blueprint-import house.mcstructure house infrastructure
```

The importer reads `size`, the first `structure.block_indices` layer and
`structure.palette.default.block_palette`, then writes the normalized JSON
(no `build_order` — it is derived on load) under `minecraft/crew/blueprints/`
by default; `-o <dir>` writes elsewhere. The default directory must already
exist, so running the importer from somewhere else fails clearly instead of
sprouting a stray `minecraft/` tree. The checked-in blueprints are also
embedded in the binary through `blueprints/embed.go`, so stamping needs no
checkout — the nightly job's image ships the binary alone. Stamp a named
blueprint at X/Z, optionally rotated in quarter turns, using the same guarded
lab runner as the fields:

```
minecraft/crew/lab/courses.sh --confirm-overwrite k8s:<namespace>/<lab-server-pod> blueprint small_house 0 -800 90
```

Stamp plans include the same `# area` headers as other fields. Rotation
updates the common Bedrock facing, direction, lever, rail, cardinal and pillar
axis states, in both their string and numeric encodings — Bedrock's
`rail_direction`, for one, is an int 0-9.

On the BDS 1.26 lab there is no console-only way to place a working repeater;
every candidate was tried live and left the lamp unlit while an identical
lever-wire-lamp control lit:

- `unpowered_repeater` next to a lever switched on, in any orientation;
- `powered_repeater` placed directly: it reads back as powered but emits
  nothing (even a freshly re-placed lamp beside it stays dark) and it decays
  back to `unpowered_repeater` on its own;
- a block update forced under it (dirt swapped for stone) and a neighbour
  block placed and removed;
- a powered wire (signal 15) feeding its input;
- `structure save` + `structure load` of a lever-on circuit, a load of a
  lever-off circuit followed by switching the loaded lever on, and `/clone`
  of the live circuit.

A lever plus adjacent `redstone_wire` does light a lamp, so the redstone
sample's check follows that proven path while keeping two repeaters as placed
examples for the day a server update fixes console placement. The validator
warns whenever a palette contains a repeater.

#### Library and gallery

| Kind | Blueprints |
|---|---|
| house | `small_house`, `starter_hut`, `cottage`, `two_storey_house`, `villa_garden`, `watchtower`, `longhouse`, `storage_shed` |
| redstone | `piston_door`, `hidden_staircase`, `auto_crop_farm`, `item_sorter`, `lamp_clock`, `auto_smelter`, `redstone_sample` |
| farm | `wheat_field`, `carrot_field`, `sugar_cane`, `pumpkin_melon`, `animal_pen`, `farm_plot`, `stable` |
| infrastructure | `bridge`, `wall_gate`, `road_lamps`, `lighthouse`, `well`, `market_stall`, `mine_entrance` |

A unit can place every cell of `starter_hut`, `wall_gate` and `farm_plot`
(the plot is fenced dirt), and a creative one every cell of `wheat_field`,
`carrot_field`, `pumpkin_melon` and `auto_crop_farm`. The dispenser of
`auto_crop_farm` pours through a glass pane, which gives it something to be
clicked against at every turn, and the water under the pane keeps the farthest
bed wet. `well` is a dry
shaft one block deep, since a unit pours no water.

`lab/courses.sh <lab> gallery` stamps them all east of both arenas,
x 304..439, z -860..-697, one numbered pad each in name order; only the crew
lab takes it. `lab/redstone-check.sh <lab>` (the crew lab or proving grounds)
then drives each redstone circuit and exits non-zero when one fails. It writes
nothing unless the gallery carries the marker of the same layout, a row of
concrete blocks in the first road derived from every exhibit and check: the
build clears it first and writes it last, so a build cut short has none. A build
in which single commands failed still gets it; `courses.sh` reports those errors
and exits non-zero, so build again before checking, as after any change to the
gallery. Run it against a freshly built gallery: a check leaves
items in the chests. `stock` in a blueprint is what a circuit holds from the
start, and `items` in a check is what the check feeds it.

### Placement conformance

`internal/quirks` holds one cell or pair for each kind of block with a state or
a placement rule. It is test support, not a library blueprint. The builder
stamps it against a simulated server in CI:

```sh
go test ./minecraft/crew/internal/skill -run 'Quirks|CannotSet|SecondHalf'
```

The simulator is a model; only a real server settles what a click does. To check
one, run from the repository root against a private lab (a compose service named
`lab` with `ONLINE_MODE: "false"`, `ALLOW_CHEATS` on, on a loopback port):

```sh
minecraft/crew/raknet/go.sh run ./minecraft/crew/cmd/placecal --lab lab \
  --compose <compose.yaml> --addr 127.0.0.1:<port> --units Quirk \
  --conform conformance.md
```

A builder stamps the set, the server is asked about every cell with its states,
and the file holds a table by kind. The command fails if a cell is wrong and the
build did not report it. It writes blocks and ticking areas, so point it at
nothing anyone plays on.

### Operator overlay

The page draws a game-style overlay from `/v1/state`, polled once a second:
hearts, a nine-slot hotbar (the selected slot is outlined once crew has chosen
one or the server has moved it), a crosshair, the full inventory, the current
task with a progress bar and the last five, and connection, alive or dead,
position and dimension. It needs no task token. The debug text is in its own
box, visible by default; F3 hides it. Item icons come from the item sheet; an
item the pack has no picture for is drawn as a grey placeholder.

### Textures

Once the camera knows the server version it builds a texture atlas in the
background from Mojang's `bedrock-samples` pack, fetched at runtime; only the
built atlas is cached, under `CAMERA_ATLAS_DIR`. The item sheet is built
from the same pack's item textures, with block items drawn as a block face.
Nothing from the pack is
committed or shipped in the image. When the atlas is ready the stream sends an
atlas frame and the page loads every tile as a layer of one array texture with
mipmaps (crisp up close, smooth at distance; leaves keep their holes), tints
grass, foliage and water, and draws slabs, stairs, cross-plants and torches as
simple shapes. Faces carry Bedrock-style shading (top brightest, bottom
darkest) and soft ambient occlusion at corners; water is translucent with its
surface two sixteenths below the block's edge, and glass and ice are blended. The
sky follows the world time (below) and its horizon colour is the fog colour, and fog closes at the
requested radius so the edge of the loaded terrain fades out. The canvas is
antialiased at up to 2x pixel ratio. The page cannot see block states, so
stairs, top slabs, doors, trapdoors and snow layers carry their boxes in the
block name, from the same shape table the unit's pathing uses; past a budget of
shape variants a block falls back to its default shape.
A grass block's side is an overlay mask in the pack (opaque fringe, transparent
dirt), so the build bakes it into a tile of its own with the dirt filled in and
the fringe coloured for that one climate; drawn raw it was a hole. Chests, beds,
soul sand, the enchanting table, cacti and a few other blocks the table calls
cubes are drawn at their real, smaller size, cave vines and eyeblossoms as
crossed planes, and chains, lanterns, trip wire and the piston helper blocks
are not drawn as cubes. Hoppers, cauldrons, composters, anvils, lecterns, cakes
and scaffolding have their own shapes, each in one pose: block state is not on
the wire. `docs/research/2026-10-27-crew-camera-fidelity-audit.md`
lists what still differs from the game. `loadtest/shots.mjs` screenshots a
unit's camera, optionally with a locally built atlas and mesher served over the
live scene, for before/after comparisons.
If the fetch fails, the camera is offline at first start or the page cannot
load the atlas, the view stays flat-coloured. A build that fails, or can only
serve an older cached atlas, is retried on its own after 5 to 10 minutes; the
delay doubles with each failure in a row up to an hour, and is jittered so
units started together do not all ask GitHub's rate-limited API at once.

Units may share one `CAMERA_ATLAS_DIR` (a ReadWriteMany volume). The atlas
depends only on the server version, so the first unit to need it takes a
`.build.lock` directory in the cache, builds, and releases it; the others wait
and then read the result, and a start that finds the cache filled makes no
network request. The holder refreshes the lock while it works; one left by a
crashed unit is taken over after five minutes without a refresh. An unwritable
cache directory fails at once instead of after the download.

### Lighting, sky and biome tint

The server sends blocks, not light, so the page works light out itself. The
mesher worker computes sky light (full where nothing is above, falling one
level through leaves and water, shut out by solid blocks) and block light
(torches, lava, glowstone, lanterns and the other emitters, by name), spreads
both one level per block, and bakes the result into each mesh as smooth
per-vertex light. The vertex shader applies the game's light curve, so the
time of day changes a uniform, never a mesh: night takes up to 11 levels off
the sky, with a dim blue moonlight floor where the sky is open, and block light
warms as it dims. A cave is near black but not pure black. The light reaches
8 blocks past a sub-chunk's edge, so a torch lights its own surroundings
exactly but a far one is missed across a chunk boundary; stairs and slabs
shut light out from half a block of volume, and block state is not on the
wire, so a campfire or lamp counts as lit only when the server names the lit
form. Entities are dimmed by the time of day only, not by the light where they
stand. Weather does not darken the sky.

The unit sends the world time (a time frame, from the start-game data, set
time packets and the day-cycle rule); the page runs it on at 20 ticks a second
unless the cycle is stopped, and `?time=<ticks>` pins it (tick 0 is sunrise,
6000 noon, 18000 midnight). The sky has the game's colour curves, a glow at
sunrise and sunset, square sun and moon, and stars at night. `l` toggles light
(fully lit when off); the debug box shows the hour.

Biomes come from the chunk payload: the surface biome of each column goes to
the page with the first sub-chunk replayed in it, and a table gives each
biome's grass, foliage and water colour (the atlas colour maps sampled at the
climate in the server's biome definitions) and water opacity (from the pack's
biome file). Each block averages the biomes within two blocks, so a border
fades. A server that sends no biome definitions, or a column whose biomes did
not parse, is tinted as plains. Seen from under water the view is the biome's
water colour, closing in within 24 blocks.

Cost: the extra work is in the worker (about 2.7 ms against 0.9 ms to mesh a
typical sub-chunk, so a first view settles later) and one byte pair per vertex.
The page frame is unchanged: one tile at radius 4 on software GL measured 18.8
fps with 0.7 ms of frame work, against 17.7 to 18.9 fps for main in the table
below.

### Entities

The atlas build also compiles the pack's mob models. It reads each client
entity definition (the newest one where the pack keeps a legacy copy), the
geometry it names (both file layouts, inheritance, mirrored boxes, per-face
or box-unfolded UVs, bind poses) and its default texture, under the same size
and count limits mcmap applies to the models it reads. The textures are
packed into one sheet. The camera serves `/v1/camera/entities.json` and
`/v1/camera/entities.png` and announces them with a models frame; the table
holds a few hundred KB. A cached atlas without them, or with an entity table
from before armour, is served as it is and rebuilt, which downloads the pack
again: the entity step adds about 650 files
(definitions, models and only the textures the definitions name, roughly 1.5
MB) to the several thousand the atlas already reads.

The page (`web/entities.js`) builds a bone tree per entity from that table,
nearest-filtered and lit like a Lambert surface, in the pack's own
coordinates (a model faces north and is drawn mirrored in z so a yaw of zero
faces +z). Legs and arms swing with ground speed, the head follows the
entity's head yaw and pitch, zombies hold their arms out, spiders hold their
default leg pose, and positions are interpolated between the 50 ms ticks. Baby
entities use the pack's baby model where it has one and half size otherwise; a
sheep is drawn as its bare skin with the wool model over it, tinted by its dye
colour, and shows the skin alone once sheared. Dropped items are drawn as a
spinning, bobbing icon from the item sheet. Where a mob's texture follows its
entity data (a villager's clothes, a horse's coat and markings, a cat's or
tamed wolf's skin, and the variants of rabbits, parrots, llamas, mooshrooms,
foxes and axolotls), the table lists the choices, the unit sends the numbers in
an entity traits frame, and the page paints the parts into one texture per
distinct look. Babies keep their one baby texture. Names are drawn above an entity on
a dark translucent plate. Until the table loads, and for any type it lacks,
the old stand-in boxes (sized to the Bedrock hit boxes, coloured per type)
are drawn.

The pack leaves some posing to animations and render controllers that are not
read. The build covers the common cases (quadruped torsos lie down, spider
legs splay) and shows one fixed look per entity: its default texture, no
saddles, villager professions, horse markings or glowing eyes.

Players, the unit's own body included, wear their skins: crew relays each
listed skin as a PNG in skin frames, with slim arms, legacy 64x32 skins
converted, and the pack's Steve for a skin it cannot draw. Worn armour, from
`MobArmourEquipment` and the unit's own armour window, travels in an armour
frame and is drawn from the pack's `_1`/`_2` armour textures, which the atlas
build packs into the entity sheet (leather in its undyed brown).

Appearance that is not pose travels in an entity data frame: baby, sheared,
the sheep dye index and a dropped item's name, taken from `AddActor`,
`AddItemActor` and `SetActorData`. Entity records on the wire carry the feet
position and a head yaw byte. Players reported by `MovePlayer` are shifted
down by the 1.62 eye height; the other position packets are taken to report
the feet. The frame layouts are documented in `internal/camera/wire.go`.

## Camera wall load test

`loadtest/run.sh` starts M crew units against a lab server with distinct
usernames and status ports, opens N headless Chrome viewers spread across them
(`loadtest/viewers.mjs`, playwright-core), and appends one row per run to a
markdown file. Crew CPU and RSS come from `/proc`, bytes from
`/v1/camera/stats`, and frame cost from the page's `window.__stats`.

```
minecraft/crew/loadtest/run.sh -b <crew binary> -c <chrome> -w <dir holding node_modules/playwright-core> \
  -a <atlas cache dir> -m <units> -n <viewers> [-r radius] [-k viewer cap] [-d window seconds] \
  [-g swiftshader|gpu] -o results.md
```

`-g gpu` renders on a real GPU through Vulkan instead of software GL; the
renderer Chrome actually used goes to stderr, since headless Chrome falls back
to software when it cannot use the GPU. In a container, an NVIDIA GPU needs
graphics capability as well as compute, e.g. with podman and CDI:
`--device nvidia.com/gpu=all -e NVIDIA_DRIVER_CAPABILITIES=all`.

Units are named `load-1`, `load-2`, ... (`-u` changes the prefix) on status
ports from 18100 up (`-p`). The lab must already be running. Crew CPU and
bytes cover the steady window after every page has meshed; "Replay" is the one
off cost of the viewers' first connect.

Results, 8-core Linux host shared with other work, lab world, view distance 8,
software GL (no GPU), 60 s steady window, one viewer per unit where N equals M.
Frame work is time inside the page's frame callback; the software renderer's
cost lands outside it, so the page frame rate is the figure to read. The max
includes the replay burst. These rows predate worker meshing and culling.

| Units | Viewers | Radius | Crew CPU mean / max | Crew RSS max (MB) | Steady KB/s per unit | Steady KB/s per viewer | Replay MB (all units) | Settle (s) | Frame work avg (ms) | Frame work max (ms) | Page fps |
|---|---|---|---|---|---|---|---|---|---|---|---|
| 1 | 1 | 4 | 1.1% / 1.1% | 116 | 3.9 | 3.9 | 0.6 | 0.4 | 0.6 | 72 | 60.0 |
| 2 | 3 | 4 | 1.1% / 1.2% | 111 | 6.3 | 4.2 | 1.7 | 0.7 | 0.8 | 349 | 34.3 |
| 4 | 4 | 4 | 0.9% / 1.0% | 129 | 3.8 | 3.8 | 2.2 | 0.8 | 0.9 | 597 | 25.5 |
| 4 | 4 | 8 | 1.0% / 1.0% | 112 | 4.3 | 4.3 | 15.5 | 1.4 | 2.7 | 947 | 8.4 |
| 1 | 8 | 4 | 2.3% / 2.3% | 109 | 30.0 | 3.8 | 4.6 | 1.6 | 0.8 | 1024 | 13.1 |

The last two rows are beyond the required (1,1), (2,3), (4,4) runs: radius 8
for comparison, and eight viewers on one unit with `CAMERA_MAX_VIEWERS=8`.

Chosen defaults: **tile radius 4 and viewer cap 4, unchanged.** Crew is not
the limit: a unit stays near 1 to 2% of a core and about 4 KB/s per viewer
however many units run, and even eight viewers on one unit cost 2.3% CPU. The
browser is: doubling the radius to 8 sends 7 times the replay data and drops
four tiles from 25 to 8 fps on software GL, while radius 4 settles in under a
second. The cap stays 4 because the cost it guards is the viewers' rendering
and the single unit's fan-out has no measured cliff below it; raise it per
deployment if a wall needs more than four viewers on one unit. Re-measure on
real GPUs.

### Worker meshing and culling

The page meshes sub-chunks in a Web Worker (`web/mesher.js`, buffers
transferred back) and culls each mesh by hand: a three.js `Frustum` against the
tight box the worker measures, plus a cut at the fog's far plane by view depth,
where everything is already the sky colour. About 36% of meshes are drawn at
radius 4 and 31% at radius 8 (looking along one axis). three.js already tested
a loose bounding sphere per mesh, so the gain is the tighter box and the fog
cut, not culling as such.

These rows are not from `run.sh`, which needs a lab server. They use a
synthetic hills world served by a throwaway hub (no bots, 1 unit), four
headless Chrome viewers on software GL, `loadtest/viewers.mjs`, a 15 s window,
three alternating before/after runs each. The host was busy (load average
5 to 10), so absolute numbers are lower and noisier than the table above.

| Viewers | Radius | Page fps before (runs) | Page fps after (runs) |
|---|---|---|---|
| 4 | 4 | 42.1, 43.1, 43.9 | 38.8, 43.4, 44.9 |
| 4 | 8 | 17.2, 18.1, 18.8 | 20.8, 20.8, 21.1 |

Radius 4 is unchanged within noise: it was already past 30 fps in this world,
so the rows above, not this one, show the render-bound case. Radius 8 gains
about 16%.

The `run.sh` re-run on the lab, three builds (`crew-v1.10.0` before worker
meshing and culling, `crew-v1.10.1` with them, and main, which adds the
mipmapped array, AO, sky and mob models), interleaved, three runs per cell, 60 s
window, software GL, the lab world with its three standing units. Each run
started once the host's 1-minute load average was below 1.5 (1.27 to 1.48,
the floor is the previous run's decay; the host was otherwise idle).

| Units | Viewers | Radius | 1.10.0 page fps (runs) | 1.10.1 page fps (runs) | main page fps (runs) | main vs 1.10.1 |
|---|---|---|---|---|---|---|
| 1 | 1 | 4 | 41.3, 49.1, 47.5 | 48.3, 46.6, 48.0 | 17.7, 18.7, 18.9 | 61% slower |
| 4 | 4 | 4 | 11.5, 11.8, 11.5 | 11.5, 11.6, 11.2 | 4.5, 4.5, 4.5 | 61% slower |
| 4 | 4 | 8 | 7.2, 6.9, 6.7 | 7.8, 7.6, 8.1 | 2.5, 2.1, 2.4 | 71% slower |

Four tiles at radius 4 do not reach 30 fps on any build here: about 11.5 on
1.10.0 and 1.10.1, 4.5 on main. Culling shows nowhere at radius 4 and about
13% at radius 8 (6.9 to 7.8). Main runs at under half the 1.10.1 rate in every
row; the camera overhaul (1.12 onward) is the likely cause, which these runs do
not isolate. Its units also send about twice the bytes (4 tiles at radius 4:
5.7 to 7.7 KB/s per unit against 2.7 to 3.4). Crew CPU stays under 2.2% of a
core. An earlier run on a busy host showed the same ordering. Software GL on
one host is not a GPU measurement; re-measure on real GPUs.

The same runs on a real GPU: an RTX 5090 passed through to an 8-vCPU VM, Chrome
in a container rendering through Vulkan (`-g gpu`, renderer checked on every
run), the same three builds interleaved, three runs per cell, 60 s window. The
lab had changed since the rows above: view distance 16 and 20 standing units.
Main on software GL in the same VM is the control.

| Units | Viewers | Radius | 1.10.0 GPU fps | 1.10.1 GPU fps | main GPU fps | main software GL fps (same VM) |
|---|---|---|---|---|---|---|
| 1 | 1 | 4 | 60.0, 60.0, 60.0 | 60.0, 60.0, 60.0 | 60.0, 60.0, 60.0 | 13.4, 17.5, 18.2 |
| 4 | 4 | 4 | 59.9, 60.0, 60.0 | 60.0, 60.0, 60.0 | 60.0, 60.0, 60.0 | 3.3, 4.2, 4.4 |
| 4 | 4 | 8 | 60.0, 60.0, 60.0 | 60.0, 60.0, 60.0 | 59.9, 59.9, 60.0 | 1.7, 2.4, 2.5 |

On a GPU every build holds Chrome's 60 fps frame cap in every cell, four tiles
at radius 8 included, so the 30 fps target is met with room to spare and the
software-GL slowdown of main does not show. 60 is a ceiling, not a measurement
of headroom; frame work inside the callback stays at 0.5 to 4 ms on all three
builds. The software control matches the earlier host (about 18, 4.5 and
2.4 fps), so the slowdown is a cost of software rendering only.
