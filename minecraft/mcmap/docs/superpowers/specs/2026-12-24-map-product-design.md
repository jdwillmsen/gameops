# The map as a product: packaging, modules and assets

Design only; nothing here is built. It answers JDW-306, JDW-309 and JDW-311.
Licensing, editions, reach and market are recorded on JDW-305, 307, 308 and 313.

## What a customer runs

```
                 +-------------- game server host ---------------+
 players ------->| Bedrock Dedicated Server (+ mcmap script pack) |
                 |    ^ websocket console, loopback only          |
                 |    |                 world volume (read-only)  |
                 |  console bridge <------------------------------|
                 +----|------------------------------------------+
                      | HTTP + BRIDGE_TOKEN: /snapshot, /script
                    mcmap ------> DATA_DIR volume
                      ^  |
        optional agent+  +--HTTPS (customer's proxy)--> browsers
        (!map login, waypoints)
```

| Part | Needed | Notes |
|---|---|---|
| Bedrock Dedicated Server | yes | the customer's own download and EULA acceptance; never shipped by us |
| Script pack | for the live layer | `mcmap install-pack`, needs console content log on |
| Console bridge | yes | shares a network namespace with the server, held by a third container; `BRIDGE_URL` is required |
| mcmap | yes | one static binary with the web UI embedded |
| Agent | no | only `!map` login and waypoints; it also needs a second Microsoft account that joins the server |

Without the agent the choices for login are `AUTH_DISABLED=true` (LAN only) or
Xbox sign-in with `XBOX_ALLOWLIST=true`, which needs an HTTPS host name and an
app registration per customer. That is the largest install cost, and worth
solving before any packaging polish.

A draft compose file is beside this document:
[map-product/compose.draft.yaml](map-product/compose.draft.yaml), with an
[install guide](map-product/install-guide.draft.md). It was run from empty
volumes on a private server on 2026-12-25, with no player joined. The run
showed what the first draft and this design had missed:

- A new volume is owned by root, so the world volume's owner has to be set
  before the server starts. In our cluster `fsGroup` does this.
- When the bridge borrows the server's network, a server restart leaves it
  cut off. A third container holds the network instead. The server then waits
  about a minute for its port on each restart.
- The script pack can only be installed into a world that exists, and is read
  as the server starts, so a new world takes three commands.
- The server now defaults to NetherNet: players need TCP 19132, a published
  UDP range and the host's address. A real client has not been tried.
- A new install cannot use the default renderer: the download no longer
  matches its pinned digest. An installed copy keeps working, so the cluster
  is affected only if its map volume is rebuilt. The draft sets
  `RENDERER=native`; moving the pin after reviewing the new build, or changing
  the default, is still open.
- No day of history is kept until all three dimensions have saved terrain.

Still specific to our cluster: Vault-backed secrets, the HTTPRoute and TLS, the
world-guard init step, the agent's Postgres and model settings, and `ICONS_REF`
and the image tags being moved by Renovate.

### Single binary

`mcmap` is already one binary, but it cannot reach the server's console by
itself. A single-binary edition would fold the bridge (same Go module) into an
`all-in-one` subcommand and keep compose as the default. Do compose first: it
reuses the two published images unchanged.

## Storage

Everything is files under `DATA_DIR`, with one writer.

| Data | Rebuildable | Back up |
|---|---|---|
| `mirror`, `maps` or `maps-native`, `layers`, `biomes`, `markers`, `players`, `structures`, `icons`, `tools` | yes, from the server | no |
| `history` (own volume) | no | yes |
| `auth` (session key, passkeys, known players), `chunks` ledger, `generations`, `counters`, `roster` | no | yes |

None of it needs a database. **Recommendation: add no storage interface now.**
Document which two groups to back up.

| Backend | Effort (estimate) | Breaking risk | Worth it when |
|---|---|---|---|
| local disk | none | none | self-hosted, the only product considered |
| S3-compatible for tiles and history | 2 to 3 PRs | medium: atomic renames and hard links are relied on | we host maps for others |
| SQLite for small state | 2 PRs | medium: migration of live files | several writers, which there are not |
| Postgres | 3 or more PRs | high | a multi-tenant service |

## Modules

Most seams exist already: `server.Server` and `worker.Worker` take an interface
per feature, a nil one is off, and its routes are not registered
(`internal/server/server.go`, `Handler`). Editions therefore differ by what
`cmd/mcmap/main.go` constructs. Do not add a plugin system or a registry.

| Seam | Today | Change |
|---|---|---|
| Renderer | `render.Renderer`; uNmINeD, or the opt-in `native` one | bring `native` up to uNmINeD |
| Data source | `worker.Syncer`; the bridge mirror | add a static source that reads a world directory |
| Assets | concrete `icons.Source`; `server.MobIcons`, `PlayerHeads`, `MarkerArt` | a `Source` implementation that reads a local art directory |
| Storage | paths under `DATA_DIR` | none (above) |
| Entitlement | `*_ENABLED` settings | `internal/license`, asked once in `main.go` before a feature is constructed |

Renderer contract: 256 px tiles; zoom 0 is one block to a pixel and each step
below halves it; a region is 512 blocks; `TilePath(out, format, zoom, x, y)`;
`Info` states extent and format; `out` is one directory per dimension and cut,
reused so unchanged areas are skipped.

Proposed layout:

```
internal/render/        unmined.go, native/ (new)
internal/source/        mirror (moved), static (new)
internal/assets/        fetched (from icons), packaged (new)
internal/license/       (new)
```

Migration, each step one PR that leaves production behaviour unchanged:

1. `render.Native` behind `RENDERER=native`, default `unmined`.
2. Static source, chosen when `WORLD_DIR` is set.
3. Art-directory provider behind `ASSETS_DIR`.
4. `internal/license`, with every feature allowed when no edition is built in.
5. Move packages only if a second implementation makes the move worth it.

Tests: each new implementation gets the same table tests as the one beside it;
a golden-tile test draws a `layerstest` world with the native renderer; the
existing Go-run JavaScript tests and the browser checks stay as they are.

## Assets for two editions

### Manifest

One checked-in file lists every picture the page can ask for:

```json
{"group": "item", "id": "diamond_sword", "tier": "common", "fallback": "item/unknown"}
```

`group` is one the picture route already serves, plus `mob` and `head`. `id` is
the game's id without `minecraft:`. Tiles are not listed: the renderer draws
them from its colour table. `tier: common` marks ids whose absence fails the
build.

### Workflow

A CI job builds the set from one source (`fetched` or `packaged`) into a
directory plus a `provenance.csv` (file, author, licence, how made, date), then
fails if a common id has no file or any packaged file has no provenance row.
The fetched set is built for the check only and is never uploaded as an
artifact or put in an image.

### Sources for our own art

| Option | Cost | Legal risk | Note |
|---|---|---|---|
| Flat icons drawn by our own code from the colour table | agent time | lowest | enough for blocks; weak for mobs |
| CC0 packs | free | low, per file | coverage of Minecraft's ids will be partial |
| Commissioned | money, unknown until quoted | low with an assignment of rights | best looking |
| Image-generated | small | unsettled: may copy the game's look, may not be ownable | not recommended |

Recommendation: coloured glyphs generated by code for blocks and items, a
letter-and-colour badge for mobs, and commission later only if the product
sells. Nothing may imitate the game's textures.

Fetching at run time is today's behaviour. We read it as the customer's own
server redistributing the game's art to its viewers, which the
[Minecraft EULA](https://www.minecraft.net/en-us/eula) appears not to allow
without permission: "Do not distribute or make commercial use of anything
we've made without our permission". The
[bedrock-samples licence](https://github.com/Mojang/bedrock-samples/blob/main/LICENSE.md),
where the art comes from, applies the same EULA, and we found nothing in the
[usage guidelines](https://www.minecraft.net/en-us/usage-guidelines) that
clearly covers this case. This is our reading, not legal advice. A commercial
product should therefore ship with it off and let the operator turn it on, and
a lawyer or Mojang should confirm that before launch.
