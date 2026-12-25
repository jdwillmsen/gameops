# Colosseum repair bot

**Status:** phase 2 (CLI and world-db scan) built; phase 1 library merged
**Date:** 2026-10-27
**Ticket:** JDW-247
**Builds on:** [crew squads and arena](2026-10-23-crew-squads-and-arena-design.md), `lab/colosseum/` (generator, `layout.json`), `internal/arena`

## Why

Fights damage the Colosseum: creepers and boss effects blow holes, mobs and warriors leave debris, a gate is left open. Today the only fix is a full rebuild (about 30 minutes of console time). A repair bot restores only what changed.

## Decisions

- **Plan, not memory.** The desired state is the generator's `clear.cmds` then `build.cmds` (fill lines, later overrides earlier). `internal/repair` parses them (`ParseOps`) and paints a dense grid per 16-layer slab. `layout.json` has no blocks, so it supplies the footprint, pen and gate boxes and the report zones only.
- **Live state through a `Reader`.** Bedrock's console cannot dump blocks. Phase 1 ships `OpsReader`, which reads a scan written as the same fill/setblock lines. Phase 2 adds a reader over a mender unit's loaded subchunks (the crew client already holds them) so the bot scans without the console. A cell the scan cannot vouch for is `Unknown`: counted as unscanned, never repaired. The same goes for a cell the plan never mentions.
- **Diff, then merge.** Differing cells become runs, then rectangles (rows merged across z, layers across y), each one block, so a collapsed wall is a few fills. Plain `fill` is exact because a rectangle holds only cells that differ.
- **Order.** Planned-air fills first (clears intruders and debris), then solids bottom-up, then attachables and fluids bottom-up (`IsLate`, a name heuristic mirroring the generator's `late` materials). Fills are split under 32768 blocks.
- **Idempotent.** Every command is an absolute block state, so a second run, or a run on an intact arena, changes nothing. The tests apply the plan to a simulated world twice and re-diff to zero.
- **Strictly the footprint.** `Footprint(layout)` is the generator build box (centre -120..+119 x, -106..+105 z, y 36..122; the layout does not carry it, so it is restated and tested against the layout's areas and gates). A plan op or repair outside it is an error, not a clip. Ticking areas (`crew-repair-N`, 10 x 10 chunks) are added for the damaged tiles only and removed afterwards, even after a failure.
- **Dry run.** `Options.DryRun` sends nothing; the report still lists commands, damage by kind (missing, intruder, replaced), by zone (floor, stands-and-wall, plaza, underground, pen-gate-N, start-gate) and the top block changes.
- **Ticking areas.** Stale `crew-repair-N` areas are removed before the adds, a rejected add (including "already exists") aborts the run, and the bot waits `LoadWait` (5 s) after adding before the first fill. The 10-area server cap is not checked against areas other tools hold; a rejected add aborts. `Report.Status` (`dry_run`, `applied`, `aborted`, `refused`) and `Error` record how a run ended.
- **Out of scope.** Entities and container contents (armour stands, chests): `decor.cmds` owns them. Bulk loss (a rebuild is cheaper) falls back to `structure load` of the 48-block tiles saved before a build; not implemented.

## Build permission on the lab

Repair commands go through the same `arena.Console` the director uses (`send-command` in the lab container), which runs as the server console: no player op, no gamemode, no cheats flag. The bot needs no in-game permission and no new credential, only the kubectl or docker access `arena.sh` already uses. Lab only; `Apply` is never pointed at FWB. A later mender unit that reads blocks as a client still sends its writes through this console path, so the unit needs no operator rights either.

## Phase 2: scan source and CLI

Decided: read the world's LevelDB, not the console and not `structure save`.

- **Console scan is out.** The box is about 4.4M cells and the console runs about 20 commands a second: `testforblock` per cell would take over 60 hours.
- **`structure save` is not needed.** A disk-saved structure is kept by the server inside the world database, not as a loose `.mcstructure` under `/data/worlds/crew-lab` (the only `.mcstructure` files on disk are the vanilla behaviour pack's). Decoding it would mean reading that same LevelDB, so the chunks are read directly and nothing is written to the world.
- **What ships.** `repair.Snapshotter` runs the server's backup protocol: `save hold` (flushes pending chunk writes, though not every recent block change: see Limits), `save query` until it reports the files ready and lists each file's valid length, a tar of `/data/worlds/crew-lab/db` streamed out of the container, every copied file cut back to its listed length (a listed file that is missing or short fails the copy), and `save resume` (always, even after a failed copy or a SIGINT/SIGTERM, which also cancels the poll and the tar; a resume failure is joined to the error that caused the stop). A `--keep` or `--out` directory has its `db/` replaced first. `repair.WorldReader` opens the copy read-only with goleveldb and decodes version 8/9 sub-chunks (first layer: bit-packed indexes plus an NBT palette). The db is about 26 MB and a full footprint pass takes under a second, so the `Reader` is local and cheap.
- **Matching.** A scanned block carries every state; the plan names only some. A scanned block is spelled as the plan spells it when the plan's states are a subset, so `lantern ["hanging"=true]` matches. Lit, powered and flowing twins (`lit_redstone_lamp`, `powered_repeater`, `bubble_column`, `iron_chain`; `flowing_water` and `flowing_lava` are deliberately not folded, since the plan's fountains are still `water` and a flowing block there is real damage) fold into the planned name, and `open_bit`, pressed buttons and redstone signal strength are ignored, so a toggled door or a rippling lamp ring is not damage. A block that differs in any other state (a stair facing the wrong way) is "replaced".
- **Expected to vary.** Counted apart, never repaired, and only these: an extended sticky-piston head in the cell the plan leaves as air in front of that piston (the built state of a powered secret door; filling it breaks the piston), and a lit furnace, smoker or blast furnace found unlit (the game puts it out when there is nothing to smelt). The list is `repair.ExpectedReasons`.
- **Floods.** Water sources side by side refill one another, so each connected body in planned-air cells is emptied by one `fill ... replace water` over its bounds, and planned water inside those bounds is put back.
- **Checked repair.** `apply --execute` saves before it releases its ticking areas, scans again, and repeats up to `--passes` times while cells are still damaged. An accepted command is not proof the block stayed.
- **Cells.** A chunk never generated is `Unknown` (unscanned). A generated chunk with no slice at a height is air.
- **CLI.** `cmd/arenarepair`: `plan` (report only), `apply` (dry run unless `--execute`; fight, player and ticking-area guards from phase 1), `snapshot` (just fetch the db). It refuses any layout not centred -300,-758. `--lab` must be the crew lab pod (`k8s:jdwillmsen-prd/jdwillmsen-crew-lab-prd-minecraft-bedrock-0`) or the compose service `lab`; anything else needs `--confirm-lab` repeating the same target, so the FWB server cannot be save-held or repaired by a typo. `apply --execute` takes `--lab` as its only source (a `--world` or `--scan` copy may be stale, so they are for `plan` and dry runs) and prints the age of the copy it repaired from.
- **Limits.** The scan can lag the running world, and `save hold` does not close the gap. Measured on the lab, copies started 1 s and 32 s after an arena run showed 234 gate blocks missing that the live server had, and copies from 61 s on were right; two quick copies agreed and were both wrong. With `--lab`, a copy that is compared or kept waits until 90 s (`--settle`) after the arena's last ticking area change in the server log, and each rescan 90 s after the tool's own last block change; it is refused while a director run's `crew-arena-run-<n>` areas are listed, since a long run leaves nothing recent in the log. The copy `apply` takes before releasing its own areas does neither, on purpose: it is there only to make the server save them. That is a margin, not a proven limit; `lab/colosseum/README.md` lists what the log does not show. Block entities (chest contents, sign text), the second (water-log) layer, entities and the dimensions other than the overworld are not compared. A lever or button left in the wrong position is not restored. A secret door left open shows its moved plug as damage until the lever is flipped back.

## Not repairing during a fight

The director tags its mobs `arena_wave` and `arena_boss` (`arena.FightCommands`). `Apply`:

1. refuses when any non-crew player is online (`arena.CheckAlone`);
2. counts tagged mobs, waits `Quiet` (default 30 s, several wave pauses, since the count is zero between waves), counts again;
3. re-checks players and tagged mobs every `Batch` (100) commands and stops (`ErrFightActive` for a mob) as soon as either fails, removing its ticking areas;
4. treats an unreadable reply as a refusal.

The double sample is probabilistic until an `arena_active` marker exists. Zero tagged mobs does not prove the director is finished (a wave book with long `pause` values, or the first spawn still to come). Procedure: run the bot after `arena.sh run` returns its result line, never concurrently. Phase 2 should have the director hold an `arena_active` marker (a tag on a fixed marker entity) for the whole run, which makes step 2 exact.

## Open questions

- Should the director publish `arena_active`? It is a small change to `internal/arena`, which another thread is working near.
- Gate state: a pen gate left open is damage by this diff (the plan says iron bars). Confirm that is wanted before a wave run is over, or the bot would close gates mid-run (the fight guard prevents it).
- Is the `IsLate` heuristic acceptable, or should the generator emit a stage per fill?

## Phases

| # | Output |
|---|--------|
| 1 | `internal/repair`: parse, diff, plan, report, guarded apply; unit tests (this change) |
| 2 | World-db reader and snapshotter, `cmd/arenarepair` (this change). Still open: `arena.sh repair`, a mender role, the `arena_active` marker |
| 3 | Live trial on the lab after a boss run, with the owner watching |
