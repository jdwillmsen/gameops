[![License](https://img.shields.io/badge/License-PolyForm%20NonCommercial%201.0-blue)](https://polyformproject.org/licenses/noncommercial/1.0.0/)

# minecraft-afk-bot

A headless Minecraft Bedrock client that holds a player slot so the chunks
around it keep ticking, and mob farms with them.

Mob farms need a *player* present in the dimension. Ticking areas keep chunks
loaded but never spawn mobs, so something has to stand there. This bot signs in
as a real Microsoft account, connects, asks for a chunk radius, and stays.

That is the whole job. It does not read chat, answer questions, run commands or
persist anything — [`minecraft-server-agent`][agent] does those. The process the
farms depend on is kept with as little in it as possible to go wrong.

[agent]: https://github.com/jdwillmsen/gameops/tree/main/minecraft/agent

## Transports

Bedrock 1.26.60 servers speak NetherNet only; older ones speak RakNet. The bot
picks by `MC_HOST`: a value starting `http://` or `https://` is the NetherNet
signaling URL (TCP, plus the server's UDP range for ICE), anything else is a
RakNet hostname joined with `MC_PORT`. For a URL, `MC_PORT` fills in a missing
port (`MC_HOST=http://192.168.1.87` + `MC_PORT=31134`); a port in the URL wins,
with one warning at startup if `MC_PORT` is also set and differs. This is the
agent's rule too.
Moving a bot between them is an address change, not a flag. NetherNet needs a
signed-in account, which the token cache already provides.

## Configuration

| Variable | Required | Default | Range | Meaning |
|---|---|---|---|---|
| `MC_HOST` | yes | — | non-empty | RakNet: server hostname. NetherNet: the signaling URL, `http(s)://host[:port]` (no path; a port here beats `MC_PORT`) ([transports](#transports)) |
| `MC_USERNAME` | yes | — | non-empty | Key the auth token caches under, **not** the gamertag the server shows |
| `MC_PORT` | no | `19132` | 1–65535 | Server port; for a URL it fills in a missing port only |
| `MC_VIEW_DISTANCE` | no | `12` | 1–64 | Chunk radius to request. The default is Bedrock's maximum tick-distance; the server grants what is asked for, so a smaller value holds proportionally less world ([why][radius]) |
| `SKIN_THEME` | no | `neon` | `dotablaze`, `neon`, `sheriff` | Generated look the bot joins with; each bot's colours and face mark come from `MC_USERNAME`. FWB uses `dotablaze` (its second bot `sheriff`), every other server `neon` |
| `SKIN_DIR` | no | unset | directory | A 64x64 `<MC_USERNAME>.png` here replaces the generated look on the next join. Make a starting point with `go run ./minecraft/crew/cmd/crewskin export -name <name> -theme neon -o <name>.png` |
| `FACING` | no | unset | `north`, `south`, `east`, `west` or degrees | The direction the bot holds after spawning, restated every 5s from the position the server last gave the bot. Unset keeps the rotation the server restored. Degrees are Bedrock yaw: 0 south, 90 west, 180 north, 270 east. |
| `STOW` | no | `false` | `true` or `false` | After spawn, selects the lowest empty hotbar slot so the bot holds nothing, and again (at most every 10s) if the server selects a non-empty slot. With no empty hotbar slot it logs `stow_no_empty_slot` and changes nothing; it never drops or moves items. |
| `SEAT` | no | unset | `x,y,z` | After spawn, mounts the nearest `minecraft:cushion` within 1.5 blocks of this point by interacting with it, as a client does. Tries at most 6 times, 10s apart, until the server seats the bot. Logs `seat_found`, `seat_mount_sent` or `seat_missing`. Never teleports or runs commands. Implies `STOW`. |
| `AUTH_CACHE_DIR` | no | `/data/auth` | — | Where the Xbox Live token cache lives |
| `RECONNECT_MIN_MS` | no | `5000` | 1–3600000 | Backoff floor |
| `RECONNECT_MAX_MS` | no | `300000` | 1–3600000, ≥ `RECONNECT_MIN_MS` | Backoff ceiling |
| `LOG_LEVEL` | no | `info` | — | `debug` adds debug lines; anything else is info |
| `PRESENCE_URL` | no | — | http(s) URL | The agent's address. Unset: parking is off and no other `PRESENCE_*` variable is read ([parking][parking]) |
| `PRESENCE_TOKEN` | with `PRESENCE_URL` | — | non-empty | Bearer token for the agent's presence API |
| `PRESENCE_ACTOR_ID` | with `PRESENCE_URL` | — | `^[a-z0-9][a-z0-9-]{0,62}$` | This bot's actor id |
| `PRESENCE_DEFAULT` | with `PRESENCE_URL` | — | `present`, `parked` | Acted on until the agent first answers |
| `PRESENCE_POLL_MS` | no | `10000` | 1–600000 | How often the agent is asked |

Every value is validated at startup. A missing host or an out-of-range number
fails immediately rather than surfacing later, further from the cause.

[radius]: docs/decisions.md#2026-09-08-chunk-radius-defaults-to-the-maximum
[parking]: docs/operations.md#parking

## Running it

The bot needs a Microsoft account that owns Minecraft, separate from any
account a human plays on, and a one-time device-code login by hand. See
[docs/operations.md](docs/operations.md).

## Output

One JSON line per event on stdout, errors on stderr:

```json
{"event":"chunk_radius_granted","level":"info","radius":12,"timestamp":"2026-09-08T05:22:58.584243833Z"}
```

| Event | Level | Meaning |
|---|---|---|
| `spawned` | info | Connected and placed in the world |
| `chunk_radius_granted` | info | The server's answer to the radius request — the only evidence the bot loads what it asked for |
| `died` | info | Death seen; a respawn was requested |
| `respawned` | info | Back in the world, radius re-requested |
| `protocol_spoofed` | warn | Announcing the server's protocol number instead of the compiled-in one ([why][drift]) |
| `reconnecting` | info | Backing off before the next attempt |
| `session_ended` | info | Connection closed without an error |
| `session_error` | error | Connection failed or dropped. An error reading `connected, awaiting spawn` means the server answered and then did not place the bot in the world in time, which is not the same as a server that is down |
| `library_log` | warn, error | A network library complained: `source` (`raknet`, `gophertunnel`, `nethernet` or `library`), `message` and sometimes `error`, with payloads, tokens, addresses, account ids and quoted text redacted. At most 20 a minute per session; `suppressed` counts the rest |
| `session_parked` | info | The agent parked this bot; the session was closed and the loop is waiting |
| `presence_enabled` | info | Parking is on; names the actor, URL, default and poll interval |
| `presence_changed` | info | The desired state moved (`from`, `to`) |
| `presence_fetch_unreachable` | warn | The agent could not be asked; the bot holds its last answer |
| `presence_fetch_rejected` | error | The agent refused the token or does not know the actor |
| `presence_fetch_invalid` | error | The agent's answer could not be acted on |
| `presence_fetch_recovered` | info | Asking the agent works again |
| `presence_report_unreachable`, `presence_report_rejected`, `presence_report_recovered` | warn, error, info | The same, for the status report |
| `respawn_failed` | error | The respawn handshake could not be completed |
| `config_invalid` | error | Startup validation failed; the process exits |
| `auth_failed` | error | Device-code login or token refresh failed; the process exits |

A killed player keeps its session: the connection stays open, the server keeps
listing it, and the pod stays Ready while the bot sits on a death screen
holding nothing. The bot completes the respawn handshake itself and re-requests
its chunk radius afterwards, since that is per-session state the server drops.

[drift]: docs/protocol-drift.md

## Development

```bash
go build ./...
go test ./...
docker build -t minecraft-afk-bot:dev .
```

The image is distroless and runs as nonroot, so there is no shell in it —
`kubectl exec` into a running bot will not work. Read the logs instead.

`internal/mcauth`, `internal/liveness`, `internal/logging`, `internal/mcdial`
and `internal/mcproto` are copies of packages from [`minecraft-server-agent`][agent]'s
`pkg/`, each carrying a header saying so. **Fix bugs upstream first, then port
them here** ([why copied][copies]). `mcauth` is the exception: it is a fork, and
upstream changes reach it only when they fix token handling both share.

[copies]: docs/decisions.md#shared-packages-are-copied-not-imported

## Publishing

Releases are cut by
[`semantic-release.yml`](../../.github/workflows/semantic-release.yml), not by
hand. After CI passes on a push to `main`, it reads the
[Conventional Commits](https://www.conventionalcommits.org/) since this
component's last tag that touch this component (its directory, a path in
`depends` in its `component.yaml`, or `go.mod`/`go.sum`): `feat` cuts a minor
version; `fix`, `perf`, `build` and `chore(deps)` a patch (so dependency
security fixes ship); `ci`, `docs`, `test` and other `chore` commits cut
nothing. A breaking change cuts a major. When it cuts a version it tags
`afkbot-v<version>`, writes the GitHub release, and runs
[`release.yml`](../../.github/workflows/release.yml); pushing an
`afkbot-v<version>` tag by hand still runs `release.yml` directly. A tag of `afkbot-v0.3.0` publishes `0.3.0`
and `sha-<commit>`, never `latest`. The image is
built once, pushed to `ghcr.io/jdwillmsen/minecraft-afk-bot`, then copied
registry-to-registry to `docker.io/jdwillmsen/minecraft-afk-bot`, so both tags
have identical digests. The cluster pulls from GHCR; Docker Hub is a public
mirror, and a failure there never blocks the GHCR publish.

Each image carries OCI labels and annotations, a max-mode provenance
attestation and an SBOM:

```bash
docker buildx imagetools inspect ghcr.io/jdwillmsen/minecraft-afk-bot:<version> --format '{{ json .Provenance }}'
docker buildx imagetools inspect ghcr.io/jdwillmsen/minecraft-afk-bot:<version> --format '{{ json .SBOM }}'
```

The Docker Hub copy is skipped until two one-time settings exist: a
`DOCKERHUB_USERNAME` repository variable (`jdwillmsen`) and a `DOCKERHUB_TOKEN`
secret holding a Docker Hub personal access token with Read, Write, Delete
scope — the last is what lets the job update the Hub overview from
[`README.docker.md`](README.docker.md). A human sets the token with
`gh secret set DOCKERHUB_TOKEN` in a terminal outside any agent session, so it
never lands in a transcript.

## Documentation

- [docs/operations.md](docs/operations.md) — first run, allowlist, auth cache, parking
- [docs/protocol-drift.md](docs/protocol-drift.md) — staying connectable across Bedrock releases
- [docs/decisions.md](docs/decisions.md) — why the bot is shaped this way
