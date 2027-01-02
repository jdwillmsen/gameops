# minecraft/internal

Shared Go libraries for Minecraft components. Go's `internal` rule means only code under `minecraft/` may import these packages. Libraries that other trees may import live in [`../pkg/`](../pkg/).

| Package | What it does | Imported by |
| --- | --- | --- |
| `chestclaim` | Contract between crew-control and a unit for shared chests: each unit's protected stock, and a lease so one unit at a time spends the rest. | crew, crew-control |
| `squad` | Keeps Crew squad state in crew-control memory, rebuilt from unit hellos and status reports. There is no database. | crew-control; crew tests |
| `unitauth` | Says which unit, of which world, and by which kind of token is calling a unit route. | crew-control; the `squad` package |
