# chunkfill

Copies listed chunks from one copy of a Bedrock world into another, offline, for
putting back chunks a world lost without rolling back the rest of it.

```text
chunkfill fingerprint -dst DB -list FILE
chunkfill plan        -src DB -dst DB -list FILE -out PLAN
chunkfill apply       -dst DB -plan PLAN -server-stopped
chunkfill verify      -before DB -dst DB -plan PLAN
chunkfill compare     -src DB -dst DB -list FILE
chunkfill undo        -dst DB -plan PLAN -server-stopped
```

`DB` is a world's `db` directory. `FILE` holds one chunk per line:
`dim chunkX chunkZ mode [fingerprint]`.

| mode | the target must | fingerprint | the chunk's actors become |
|---|---|---|---|
| `fill` | have no terrain for the chunk | not needed | its own, plus the source's |
| `repair` | have the chunk, damaged | required | its own, plus the source's |
| `replace` | have the chunk | required | the source's |

`plan` refuses a chunk whose fingerprint no longer matches. `apply` refuses if
any key it would change no longer holds what `plan` saw.

## Entities

Every entity falls in one of three classes (`actors.go`):

- **Owned**: anything a player could own or have placed. That is everything not
  on a short list of wild mobs (so farm animals, villagers, dropped items, carts,
  boats, armour stands, unknown and add-on entities), and a listed mob that is
  named, tamed, saddled, chested, owned, leashed, ridden or carrying a container.
- **Carrying**: a listed wild mob that wears armour, holds something it does not
  spawn with, or holds any item with a custom name or an enchantment. Nothing
  owns it, but what it holds may have been a player's.
- **Wild**: the rest of the listed mobs.

`replace` removes wild mobs, keeps carrying ones where they are, with their
record untouched, and refuses the plan if it would remove or overwrite an owned
entity, whatever the fingerprint says: take that chunk off the list. A kept mob
can end up inside restored rock and drop what it holds there.

The fingerprint covers blocks, block entities and the chunk's owned entities in
full. Wild and carrying mobs are left out: they spawn and move all the time, and
pinning them would make every reviewed list stale within minutes. So a wild mob
that arrived after the review is removed without notice. `verify` fails if the
change leaves an actor listed without its record.

## What it writes

`apply` and `undo` add one new log file to the database and change no existing
file of it. The server replays the log on its next start. `undo` also adds a
`chunkfill-undone-<hash>` marker file in `db`, and a later `apply` of the same
plan removes it.

Before that start, deleting the new log takes the change back. For an `undo`
log that is not enough: delete its marker too, or `undo` keeps refusing. After
the start, `undo` puts the listed chunks' records
back as they were and leaves every other chunk alone. Entities are not forced
back: `undo` never deletes an owned or carrying entity (except a copy the restore added
and nothing has touched), never lists one twice or without its record, does not
revive one that has since died, and prints what it left alone. It runs once per
apply: a second run would take a mob that has died since the first for one the
restore removed.

## The server must be stopped

`apply` and `undo` need `-server-stopped`. They also refuse if another process
holds the `LOCK` file or has any file in the database open. Neither check proves
the server is stopped: a running server need not have a `LOCK` file, and the
process check only sees processes in its own container or pod. Confirm the stop
some other way first.

Run `plan`, `apply` and `verify` against the same stopped world, with a copy
taken in between for `verify`. Opening a database read-only, which every command
does, creates a `LOCK` file in it if there is none.

A record damaged in the middle of a log is refused. Only an unfinished write at
the very end of a file is left out.

## Reading a Bedrock database

Bedrock flushes its memtable while writes continue, so the live log can hold
batches with sequence numbers below the manifest's last sequence. Mojang's
LevelDB replays them. goleveldb treats them as corrupt and skips them, and a
goleveldb read-write open then deletes the log, losing those writes. This tool
replays every log itself and only ever opens a database read-only.

## Not copied

World-wide records (portal list, villages, maps, players, scoreboard) and the
chunk metadata dictionary. `plan` refuses a chunk that needs a dictionary entry
the target lacks.
