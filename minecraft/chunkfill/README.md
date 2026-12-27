# chunkfill

Copies listed chunks from one copy of a Bedrock world into another, offline, for
putting back chunks a world lost without rolling back the rest of it.

```text
chunkfill fingerprint -dst DB -list FILE
chunkfill plan        -src DB -dst DB -list FILE -out PLAN
chunkfill apply       -dst DB -plan PLAN
chunkfill verify      -before DB -dst DB -plan PLAN
chunkfill compare     -src DB -dst DB -list FILE
chunkfill undo        -dst DB -plan PLAN
```

`DB` is a world's `db` directory. `FILE` holds one chunk per line:
`dim chunkX chunkZ mode [fingerprint]`.

| mode | the target must | the chunk's actors become |
|---|---|---|
| `fill` | have no terrain for the chunk | its own, plus the source's |
| `repair` | have the chunk, damaged | its own, plus the source's |
| `replace` | have the chunk | the source's |

A fingerprint (blocks and block entities) makes `plan` refuse a chunk that
changed since it was reviewed. `apply` refuses if any key it would change no
longer holds what `plan` saw.

## What it writes

`apply` adds one new log file to the database and opens nothing else for
writing. The server replays it on its next start. Before that start, deleting
the new file undoes the change. After it, `undo` puts the listed chunks back as
they were and leaves every other key alone.

Stop the server first. Run `plan`, `apply` and `verify` against the same stopped
world, with a copy taken in between for `verify`.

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
