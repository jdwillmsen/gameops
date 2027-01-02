# crew-control

Public console for the Crew worker units, built as an operations console: a
roster, an adaptive wall that runs a limited number of live cameras, a fleet
event feed with toasts, a status bar, picture-in-picture, a command palette
(Ctrl-K or `:`, `?` lists the keys) and, for operators, a radar and bulk stop.
Anyone can watch: it reverse-proxies
an allow-list of each unit's camera routes and never forwards anything else.
Operators who sign in with a passkey can also queue tasks, stop a unit or send
it to a point, and see each unit's queue and history. Shift-J opens their Jobs
panel, with a Places tab; Escape closes it, as it does the Squads panel
(Shift-S). Plain `j` and `k` step through units. Units pull that work from
crew-control; it never calls them to command them.

## Environment

| Variable | Default | Meaning |
| --- | --- | --- |
| `CREW_UNITS` | required unless `CREW_REGISTRY_FILE` is set | JSON list `[{"id":"crew-01","name":"Agate","url":"http://crew-01:8080"}]`, 1 to 26 units; an optional `"player"` per unit names its id in the world save when the unit has not reported its own (see [Unit detail](#unit-detail)); an optional `"world"` slug (lowercase letters, digits and dashes, at most 24, default `crew-lab`) names the world the unit plays in and is the `world` label on every fleet series |
| `CREW_REGISTRY_FILE` | unset | YAML or JSON file declaring worlds and units, re-read while running; see [Unit registry](#unit-registry). When set it replaces `CREW_UNITS`, which then only stands in if the file is refused at start. That fallback knows no visibility: see [Worlds](#worlds) |
| `LISTEN_ADDR` | `0.0.0.0:8080` | Listen address |
| `LOG_LEVEL` | `info` | Log level |
| `PUBLIC_ORIGIN` | unset | `https://host`, lower case, no port or path; its host is the WebAuthn RP ID. Unset, or no operators, turns sign-in off |
| `CREW_OPERATORS` | unset | JSON list `[{"id":"owner","name":"Owner"}]`, at most 8; ids are slugs `^[a-z][a-z0-9-]{1,15}$` |
| `CREW_INVITES_DIR` | unset | Mounted Secret directory with one file per operator id holding that operator's one-time invite code; missing or empty means nobody can enrol |
| `XBOX_LOGIN_ENABLED` | `false` | `true` offers Sign in with Xbox beside the passkey; needs the four rows below. Off, the Xbox routes are 404 and `/auth/methods` says so |
| `XBOX_CLIENT_ID` | unset | Application (client) ID, a GUID, of the Entra app registration |
| `XBOX_CLIENT_SECRET_FILE` | unset | Path of the mounted Secret file holding the app's client secret (`XBOX_CLIENT_SECRET` holds it directly for a local run; not both). At least 16 characters, no whitespace |
| `CREW_XBOX_ACCOUNTS` | unset | JSON list `[{"operator":"owner","xuid":"2535..."}]`, at most 16: which Xbox account (by XUID) is which operator. Every operator id must be in `CREW_OPERATORS`; an empty list with Xbox on stops the start |
| `DATA_DIR` | `/data` | Persistent volume for `session.key`, `passkeys.json`, `passkey-lineage.json`, `invites-used.json` and `appearance.json` |
| `WORK_TOKEN` | unset | Shared bearer token for the unit work routes; unset leaves them out entirely (404) |
| `UNIT_KEYS_DIR` | unset | Directory of per-world keys for [unit tokens](#unit-tokens); unset accepts only `WORK_TOKEN` |
| `PG_HOST`, `PG_PORT`, `PG_DATABASE`, `PG_USERNAME`, `PG_PASSWORD` | unset, `5432` | Postgres holding the queue (`minecraft.crew_work`, `minecraft.crew_work_event`), the world ledger (`minecraft.crew_place`, `minecraft.crew_stock`), jobs (`minecraft.crew_job`, `minecraft.crew_job_step`) and the unit event history (`minecraft.crew_event`), over `sslmode=require` |
| `WORK_STORE` | unset | `memory` keeps the queue, ledger and jobs in memory when `PG_HOST` is unset; development only, it is lost on restart |
| `CREW_PLACES` | unset | JSON list of named chests and areas, `[{"id","name","kind","box":{"min":{x,y,z},"max":{x,y,z}},"items":[]}]`; seeded at start, replacing earlier seeded places but never ones added by hand. `[]` removes every seeded place; unset or blank seeds nothing |
| `CREW_WORLD_DB` | unset | The lab world's `db` directory (the LevelDB inside the world folder), read-only behind `GET /units/{id}/detail`. Unset, the route still answers and says the save is `off` |
| `CREW_WORLD_WORK` | `/tmp/crew-worldview` | Where a read of the world builds its view; writable. On the world's own volume a read links its files, elsewhere (or if the world is mounted read-only) it copies them |
| `CREW_ALERTS` | unset | JSON object of alert thresholds, see [Alerts](#alerts); unset keeps the defaults, an unknown key or bad value stops the start |
| `HEAT_SAMPLE` | `2s` | How often each unit's position is sampled into the heatmap; under `1s` or unparseable falls back to the default |
| `CREW_WORLD_EVERY` | `5s` | Least time between reads of the world save; the detail answer is cached to match |

## Unit registry

```yaml
worlds:
  - id: crew-lab               # ^[a-z][a-z0-9-]{1,23}$, never reused
    name: Crew lab             # 1 to 40 characters
    kind: lab                  # lab only; fwb is refused
    server: {host: bedrock.example.svc.cluster.local, port: 31136}
    level: crew-lab
    world_db: /world/worlds/crew-lab/db
    kit_rev: "3"
    places: []                 # the CREW_PLACES shape
    return_place: store        # one of places, when places are given
    visibility: public         # public (default) or operators
    operators: [owner]
units:
  - id: crew-01
    name: Agate
    world: crew-lab            # must be declared above
    url: http://crew-01:8080
    player: "-1234"            # optional, as in CREW_UNITS
    role: miner                # optional
    squad: lab-alpha           # optional
    squad_role: striker        # optional
    retire: false
    stopped: false             # optional; true for a unit that is declared but not running
```

The file is read every 5 s, and a change applies once two reads in a row agree, so that a file caught half written cannot drop units. A file with any fault, including an unknown key, a repeated unit id or name, no units, or anything marking the FWB world (`fwb` as a kind, or inside a world's id, name, level, server host or save path, or a unit's url, which `CREW_UNITS` is checked for too), is refused whole: the last good declaration stays in force, `registry_invalid` is logged once per fault and `crew_registry_valid` reads 0. At most 8 worlds and 26 units.

The FWB check reads names and hostnames only. It cannot see where an IP address or a unit's own `MC_HOST` points, so it does not prove where a unit plays.

A unit added or removed takes effect without a restart, and the others keep their state. A removed unit's fleet series go, its firing alerts resolve and its unfinished work fails, so a job moves the step elsewhere. Its lifecycle goes to `failed` (`heartbeat_lost`) after 60 s and then `retired`; see [Retired units](#retired-units) for declaring it again. A unit moved to another world has its unfinished work failed too. At most 3 units may be removed or moved at once; see [Removing many units](#removing-many-units). The release is retried until the store takes it. Nothing is released until the lifecycle history has been read; see [Until the history is read](#until-the-history-is-read). A move made while the service is down is not noticed.

### Stopped units

A unit that is meant not to be running stays in the file with `stopped: true`. It is not polled, reads as `stopped` on the console and in `GET /v1/units`, raises no alerts, and of the `crew_fleet_unit_state` series has `state="stopped"` only, so a share of units offline leaves it out. Its queued work waits, and a queued job step may move to another unit, as for an offline one. Nothing is recorded in its lifecycle history. What the lifecycle held of it is forgotten when it stops; started again, it begins at `requested` with a new unit's time to come up, and a hello it sends before the registry is reloaded is kept.

A file without the field reads as before. A build that does not know `stopped` refuses the whole file as having an unknown key, so write it only when it is true, and take it out before rolling back to such a build.

### Removing many units

A file that would remove or move to another world more than **3** units (`MaxDrop` in `internal/registry`) is taken for a mistake, such as a shortened list, a rollback or a renamed world. It is refused whole like any faulty file: the last good declaration stays in force, `registry_invalid` names the units and `crew_registry_valid` reads 0.

A removed unit counts until it is retired, about a minute later, and a moved unit for one minute (`MoveWindow`), so changes made close together add up.

- **To remove many on purpose**, take out 3 at a time. Wait until the lifecycle lists them as `retired` (about a minute) before the next 3. A change made sooner is not lost: it is refused until then, and applies by itself on a later read.
- **A changed unit id is a removal and an addition**, so changing more than 3 ids is refused too. A changed name is not.
- **A changed world id moves every unit in that world**, and each counts. Move 3 at a time, keeping both worlds declared meanwhile.
- **Declaring a unit again** stops it counting. Past its undo window it is refused as a retired unit, and does not count either.
- **At start** the file is checked against the units history has as not retired, and those served since the start. If more than 3 are missing, the service serves the units the file lists, but retires nobody, fails no queued work and resolves no alert as removed. `registry_invalid` names the missing units, until a file lists enough of them again that 3 or fewer are missing. To remove them after that, take out 3 at a time.
- **With no history** (a first start), the file is taken as it is, and `registry_unchecked` is logged once: nothing says what it dropped. Open work of units it does not list is failed.

The limit is not applied to `CREW_UNITS`, which never retires a unit.

### Until the history is read

The history is in the database. Until it has been read once, nothing says which units were at work, so no unit is retired and no unit's work is failed: every unit counts as declared to jobs and alerts too. The declared units are served, a unit added to the file works as usual, and a hello is answered 503.

Removals still count, from every unit served since the start, so the fourth is refused. Nothing retires meanwhile, so removing in batches does not move on until the history is read.

`crew_registry_history_read` reads 0 and `lifecycle_waiting` is logged every 5 minutes. Alert on either gauge staying 0.

### Retired units

A retired unit's id and name are not given out again. The history that says so is its `lifecycle` rows, so a refusal lasts as long as they do (a year).

- The same id **under the same name** declared again within **24 hours** of its `retired` event (`UndoWindow` in `internal/registry`) is an undo: it is accepted and starts over at `requested`. A unit dropped without being drained is retired like any other, and this is how a rollback gets it back. A clock that has stepped back counts as inside the window.
- After that, or under another name, the id is refused. The name is refused at once on any other id.
- A refusal leaves out that unit alone (a unit that was only renamed keeps its old name instead); the rest of the declaration is in force. `registry_invalid` names the unit in `units` and says how to fix it, and `crew_registry_valid` reads 0. To fix it, remove the unit from the registry and give its replacement a new id and name; no other way brings a refused id back.
- A unit already being served under its name is never put out by a refusal, and one renamed to a name it may not have keeps the name it has, across a restart too.
- The history is read after start, once the database answers; until then every declared unit is served. If it would refuse every declared unit, none is left out, and it is reported as invalid until they are gone from the registry.
- An undo recorded while the database is away is held in memory, like any event. If crew-control restarts before the database returns, the unit still reads as retired and is refused at a restart more than 24 hours after its retirement.

Only `CREW_REGISTRY_FILE` retires units, since `CREW_UNITS` does not list stopped ones; a unit already retired is refused from either.

Not yet acted on: `server`, `level`, `world_db` (unit detail still reads `CREW_WORLD_DB`), `kit_rev` and `operators`. `visibility: operators` is enforced, see [Worlds](#worlds). `places` seed the ledger only when `CREW_PLACES` is unset and there is one world, and only at start.

## Worlds

The bar has a **World** selector once more than one world is declared (`world=`
in the address). The server does the filtering: every route below that takes
`world=` answers with that world alone, and a world with `visibility: operators`
is left out of every anonymous answer, `world=` answers and the camera proxy
included. So is any world the registry no longer declares, so taking a private
world out does not publish its history; units removed from a world still
declared public stay visible. Each recorded event is judged by the world it
happened in, so a unit that moves does not carry a private world's history with
it. An event that names no world, from a unit nothing knows any more, is taken
to be in `crew-lab`, where everything recorded before worlds happened. An open
camera connection is checked every second, and closed when its world turns
private or the operator who opened it signs out.

**`CREW_UNITS` makes every world it names public.** It cannot declare
visibility. So a registry file refused at start while `CREW_UNITS` is set (the
fallback), and a rollback that goes back to `CREW_UNITS` alone, publish any
world that was for operators, history included. With a private world, leave
`CREW_UNITS` unset, or name only public units in it, and roll back with the
registry file kept.

Hidden worlds still leave two side hints: the live feed's event numbers (`seq`)
and alert ids are shared by all worlds, so gaps in them tell an anonymous reader
that something happened elsewhere, not what or where. Insights are computed
from a unit's recent history in any world, so just after a unit moves to a
public world a finding about it can rest on what it did in a private one.

`world=` is taken by `/v1/units/stream`, `/v1/units`, `/v1/alerts` and its
stream, `/v1/capacity`, and, signed in, by `/v1/events`, `/v1/explorer/*`,
`/v1/heatmap`, `/v1/replay/positions` and `/v1/places`. Coordinates of two
worlds are never mixed: with more than one world and no `world=`, the heatmap
and replay routes answer 400 `Pick a world to see positions.` and the unit
stream sends no positions. The console's Ledger view asks for nothing until a
world is picked. `/v1/places` without `world=` still lists every place, for the
Places tab.

The world filter on `/v1/events`, `/v1/replay/positions` and `/v1/places` reads
the database's `world` columns (V17), and is refused until they exist. A place
added by hand takes the default world there.

The console also shows each unit's [lifecycle](#unit-lifecycle) as a word with a
shape: a column, filter (`life=`) and per-world groups in the fleet view, a tile
in place of the camera on the wall for a unit that takes no work (cameras wait for the first lifecycle answer, or 3 s, whichever comes first), a band per
unit in the timeline, and a Service section on unit detail with versions, kit
revision, sessions and, for operators, the drain controls. The explorer has a
`lifecycle` kind and **Include retired** (`include_retired=true`); without it
the rows of retired units are left out unless the unit is named.

## Routes

- `GET /v1/worlds`: `[{"id","name","kind","units":{"total","online"}}]`, anonymous; `visibility: operators` worlds only for a signed-in operator. No server address or place

- `GET /`: the console, one focused unit, a wall of every unit, the fleet overview (`?view=fleet`), a unit's inventory and ender chest (`?unit=<id>&view=detail`) the job graph (`?view=jobs&job=<id>`) the world ledger (`?view=ledger`) or the timeline (`?view=timeline`, with `&job=<id>` for one job); `GET /static/{file}` its assets, `/static/charts/{file}` the chart library and `/static/graph/{file}` the job graph; `GET /camera` redirects to `/`
- `GET /v1/units/stream`: server-sent `units` events from a once-a-second poll of each unit's `/v1/state`, sent on connect, on change and every 15 s; each unit's `effects` there are closed effect names only (the units' 36, else `other`), and its `day_phase` (dawn, day, dusk, night) and `raining` are there too, which the wall tiles show as chips; this stream's status leaves the biome out and the detail route gives it to signed-in operators as `env`, but that is curation of this stream only, see the state route below; at most 64 clients, then 503. Also an `events` backlog on connect and a `log` event per new fleet event (death, offline, low health or hunger, task started, done, failed, ended with an unknown outcome, stuck); the `events` backlog replaces the console feed on each connect; the last 200 are kept in memory. Signed-in streams also get `positions`, every 2 s when something moved, and a `jobs` event with the newest 20 jobs whenever one changes
- `GET /v1/alerts`, `GET /v1/alerts/stream`: the alerts, see [Alerts](#alerts); anonymous and read-only, no coordinates and no operator id. `POST /v1/alerts/{id}/ack` and `/mute` (`{"for":"30m"}`, `0s` unmutes) and `POST /v1/alerts/rules/{rule}/mute` (the same body, for a whole alert type) need an operator session
- `GET /units/{id}/camera`, `/units/{id}/v1/state`. The state route forwards the unit's own `/v1/state` as it is, without sign-in, because the camera page reads it: it is public and already carries the unit's position, inventory, armour with durability, threat counts and `env.biome`. Only the stream's status, the event feed, `/v1/alerts` and `/metrics` are curated public surfaces. `{id}` is the unit's id, or its in-game name when exactly one unit has it (an id wins over a name; a name two units share matches neither), so tools that only know a warrior's name, like the trainer's bridge, can read its state
- `GET /units/{id}/v1/camera/{file}` for `ws`, `mesher.js`, `sky.js`, `entities.{js,png,json}`, `atlas.{png,json}`, `items.{png,json}`, `stats`
- `GET /units/{id}/detail`: the unit's inventory, armour, experience and all 27 ender chest slots from the world save, merged with its live polled state. Signed-in operators only, `Cache-Control: no-store`; see [Unit detail](#unit-detail)
- `GET /v1/heatmap?layer=position|mining|travel|yield&window=15m|1h|6h[&unit=<id>]`: signed-in, `Cache-Control: no-store`, 401 otherwise; see [Heatmaps](#heatmaps)
- `GET /v1/replay/positions?since=&until=[&unit=<id>][&limit=][&cursor=]`: recorded unit positions, oldest first, keyset-paged; signed-in, `Cache-Control: no-store`, 401 otherwise; see [Replay](#replay)
- `GET /v1/units?world=&state=&include_retired=`: each declared unit's lifecycle `state`, `reason_code` and `since`; anonymous, no coordinates; units of an `operators` world only for a signed-in operator. 503 until the stored history has been read. See [Unit lifecycle](#unit-lifecycle)
- `GET /v1/units/{id}/lifecycle?limit=&cursor=`: the unit's transitions, newest first, keyset-paged, 50 a page and at most 200; the same access. Anonymous callers get the newest 50 only, from a 10 s cache shared per unit: a valid `limit` is read as 50, there is no `next`, and a `cursor` is a 400. Which worlds they see is judged on every request. Signed-in operators page the whole history, uncached
- `GET /healthz`
- `GET /metrics`: Prometheus text of the fleet series, see [Fleet metrics](#fleet-metrics). Cluster-only: the chart's public route lists paths and does not list this one
- `GET /signin`: passkey sign-in; the **I have an invite** section takes an operator and invite code and enrols a passkey. `/signin#operator=<id>&invite=<code>` still works and prefills that form. The invite rides in the fragment so it never reaches a log, and is removed from the address bar on load. See [Signing in](#signing-in)
- `GET /auth/methods`: `{"passkey":true,"xbox":<bool>}`, what the sign-in page offers. `GET /auth/xbox/start` and `GET /auth/xbox/callback`: the Xbox sign-in, only with it on; see [Signing in with Xbox](#signing-in-with-xbox)
- `POST /auth/register/options`, `/auth/register/finish`, `/auth/login/options`, `/auth/login/finish`, `/auth/logout`, `/auth/report`; `GET /auth/me`. Only with sign-in on
- `GET /auth/passkeys`: signed-in; every passkey with when it was made and last used, who invited it, and what removing it would take along. No key material. `POST /auth/passkeys/remove/options` (`{"passkey","expect":[...]}`) then `POST /auth/passkeys/remove`: removes it and every passkey enrolled from it, after a fresh use of the caller's own passkey (an Xbox sign-in instead has to be under ten minutes old); see `docs/runbooks/crew-console-passkeys.md`
- `GET /v1/work/{unit}`: the unit's last 50 items, newest first
- `POST /v1/work/bulk`: operator session and `X-Crew-Request`; recall or assign up to 16 units in one request, see [Bulk recall and assign](#bulk-recall-and-assign)
- `POST /v1/work/{unit}/tasks` (a `gather_and_deposit`, `haul`, `goto`, `come`, `follow`, `return_home`, `repair_build`, `build_blueprint` or `farm` template, as in the crew Task API; `repair_build` and `build_blueprint` only for a unit whose reported role is `mender` or `builder` respectively, else 409, and a unit that has reported no role is let through; a `build_blueprint` may name a `materials` chest, checked to the same bounds as `at`), `/goto` (`{"x","y","z"}`, x and z −500..499, y −64..320), `/stop`, `/items/{id}/cancel`
- `POST /v1/jobs`: `{"kind":"plan","template":"parallel-demo"}` or `{"kind":"stock","place":"<id>","want":{"cobblestone":16}}`, 202 with the job, 422 when it cannot be planned; `GET /v1/jobs` (the last 50), `GET /v1/jobs/{id}`, `POST /v1/jobs/{id}/cancel` (409 while the scheduler holds it)
- `GET /v1/places`: every place with its stock; `POST /v1/places` (`{"id","name","kind","box"}`, as in `CREW_PLACES`) adds or edits one, `POST /v1/places/delete` (`{"id"}`) removes one; seeded places answer 409. Chests units report get `chest-x-y-z` ids, which a request may only rename, never move or create. Moving a place or changing its kind, by request or by `CREW_PLACES`, drops its stock; a rename keeps it
- `GET /v1/events?unit=&kind=&severity=&since=&until=&limit=&sort=asc|desc&cursor=<next>`: signed-in; the unit event history, newest first by default, every filter optional and exact, times RFC3339. Pages are keyset (`next` carries an `(at, id)` cursor, never an offset), at most 200 events each. Severity is ok, info, warn or crit; kinds are listed under Event history. Rows carry each unit's position, which is why the route is signed-in only
- `POST /v1/events/prune` (`{"dry_run":true}` counts what would go and lists the oldest 100, `{}` deletes it): signed-in; the 30-day retention (a year for `lifecycle` rows), answering `{"pruned","total","would"}`, and in a dry run `exempted`
- `GET /v1/appearance`, `POST /v1/appearance`: signed-in; the operator's own saved theme choice (`theme`, `accent`, `size`, `motion`, `patterns`, the values in `web/kit/theme-boot.js`), kept in `appearance.json` under `DATA_DIR`. `GET` answers `{"appearance":null}` until one is saved. Signed out, the console does not call them. Signed in, the server's copy wins over the browser's, except that a change made in that browser which never reached the server is sent instead; the page is first painted from the browser's copy
- `GET /v1/explorer/events`, `GET /v1/explorer/tail`, `GET /v1/explorer/views`, `POST /v1/explorer/views`, `POST /v1/explorer/views/delete`, `GET /v1/explorer/unit-names`: signed-in; the event explorer (see [Event explorer](#event-explorer))
- `GET /v1/insights`: the rule insights, firing first, each with rule id, unit (or `fleet`), severity, state, first-seen time and a sentence; signed-in sessions also get the evidence event ids. Held in memory, so a restart starts them afresh. See [Insights](#insights-explanations-and-capacity)
- `GET /v1/units/{id}/explain?from=&to=`: rule-derived causes of the unit's failed tasks in the window (RFC3339, default the last hour); event ids and sentences only, no positions, so it is not signed-in only. Each call scans the event log, so anonymous callers get at most a 1 h window, bounds snapped to whole minutes, and a 10 s shared cache; signed-in operators get up to 24 h, uncached. `truncated` is true when the history was longer than one answer reads and the newest events are missing
- `GET /v1/metrics/query?metric=&range=&step=&unit=`: a metric's history from Prometheus, signed-in only; see [Metric history](#metric-history)
- `GET /v1/capacity?window=`: Little's-law load per task type over a trailing window (`1m` to `24h`, default `1h`; anonymous callers `1h` at most in whole minutes, with the same 10 s cache and `truncated` flag as explain); no positions
- `GET /v1/units/{id}/work?wait=25s[&kinds=command]`, `POST /v1/units/{id}/events`: unit-facing, `Authorization: Bearer <token>` ([unit tokens](#unit-tokens)), cluster-only
- `POST /v1/units/{id}/hello`: unit-facing like the route above. `{"session_id","name","phase"}` and optionally `world`, `role`, `squad`, `crew_version`, `build`, `kit_rev`, `capabilities`, `server` (`version`, `protocol`) and `player` (`unique_id`); unknown fields are ignored. A claim that contradicts the registry is refused, `403 {"reason_code":"world_mismatch"}` or `409 {"reason_code":"declaration_mismatch","field"}`, logged as `hello_refused`, and changes nothing. Capabilities are cut to what the role allows. Repeating it for a session is harmless. Answers `{"state","world","heartbeat_s","drain","registry_rev","was_ready"}`; `503` until the lifecycle has read its history
- `POST /v1/units/{id}/phase`: `{"session_id","phase"}`, optionally `reason_code`, the same answer; `409` when no hello was accepted for that session, which the unit answers with a new hello
- `POST /v1/units/{id}/unit-events`: unit-facing like the route above; a unit's own account of `kit_failed` or `session_error` (`kind`, `at`, `reason_code`, `reason`, `session_id`, `crew_version`, `attempt`), validated and stored in the event history, where a later failed task on that unit within 30 minutes links to it as its cause. Deaths and respawns are not posted: the poller already records them. 204 on success, 400 for a refused event
- `GET /v1/squads` and `/v1/squads/{id}`: the squads, rebuilt from units' hellos, their members' last status reports and who leads by the chain of command (Vanguard, then Striker, then Ranger; a leader reported dead or silent for over 8 s is replaced), plus any battalions the squads nest in, data only; the console-safe shape the stream serves — no member positions and no operator id; anonymous and read-only
- `GET /v1/squads/stream`: server-sent `squads` snapshots for the console panel, sent on connect, on change and at least every 15 s. The snapshot carries members, the standing order and the last 12 callouts, but no positions and no operator id; anonymous and read-only
- `POST /v1/squads/{id}/hello` with `{"unit","squad_name"?,"role","battalion"?,"battalion_name"?}`, `/status` with `{"unit","hp","food","weapon","pos"}`, `/callout` with `{"unit","kind"}` from `low_health|need_heal|target_down|boss_phase`: unit-facing with the `WORK_TOKEN`, cluster-only; state is in memory only. Battalion, battalion name and weapon are at most 32 printable characters — they show on the public stream
- `GET /v1/squads/{id}/orders?since=<seq>&wait=25s[&rev=<rev>]`: the standing order, the leader-line revision (`rev`), deltas since the cursor (`focus|hold|advance|regroup|retreat`, call-outs with their sender) and the leader's position; a cursor past the squad's seq (a unit that outlived a restart) is served as a full resync, a `rev` older than the answer's is served at once; long-polls, 204 when nothing changed, same auth as the work routes
- `POST /v1/squads/{id}/order` with `{"kind":"focus|hold|advance|regroup|retreat","target"?}`: operator session, as the other command routes

Any other path, method, unknown unit or unclean path under `/units/` gets 404
without an upstream request. Only the `r` query (1 to 3 digits) and the `wire` query (1 or 2
digits, the camera format the page asks for) are forwarded, and only on `ws`.
Cookies, `Authorization` and client `X-Forwarded-*` headers are dropped.
- `POST /v1/units/{id}/chest/begin`, `.../chest/end` and `.../chest/keep`: unit-facing like the routes above; see [Shared chests](#shared-chests)

## Unit tokens

The routes a unit calls accept two kinds of bearer token, side by side:

- the shared `WORK_TOKEN`, which names no unit;
- a unit's own, `crew1.<world>.<unit>.<hex HMAC-SHA256(world key, "<world>/<unit>")>`.
  The unit and its world come from the token. Naming another unit in the path or
  body is a 403 (`unit_mismatch`), a world the registry does not declare the unit
  in is a 403 (`world_mismatch`), and anything else that does not verify is a 401
  (`token_rejected`).

`UNIT_KEYS_DIR` holds one file per world, named for it, and `<world>.previous`
while a key is rotated; both keys are accepted. Keys are at least 32 characters
and are read at start-up, so a change needs a restart. A file that cannot be used
is logged (`unit_keys_unreadable`) and its tokens are rejected.

A unit's own token may use a squad's routes only for the squad the registry
declares it in (`squad_mismatch`), and may not set a profile or a duel
(`not_allowed`). The training tools do that with a token whose unit is
`_trainer`, which can read and tune the squads declared in its own world and use
no other unit route.

A token is good for as long as its unit is declared and its world's key is
held. A unit marked `stopped` or `retire` keeps a working one, since a draining
unit still has to report, and an id reused later gets the same token again.
Rotating the key is what ends a token.

Until the shared token is withdrawn it still names no one: whoever holds it, a
compromised unit pod included, can act as any unit or as the trainer.

Each unit's kind is logged as `unit_token_kind` when first seen after a start
and whenever it changes. The shared token can be withdrawn once every unit
reads `unit`.

## Unit lifecycle

crew-control records where each declared unit is: `requested`, `provisioning`, `joining`, `kitting`, `ready`, `working`, `draining`, `offboarding`, `retired` or `failed`. Each change into or out of service is one `lifecycle` event. Moves between `ready` and `working` are held in memory only, so a steady unit writes no rows, and a reconnect or an outage two or three.

A unit with no stored history that is found in the world within 5 minutes of crew-control starting is recorded once, straight to `ready`, so the first run does not record a working fleet as new. Until then it has no state.

**A unit that says nothing** (no hello) is inferred from the poll: one whose `/v1/state` answers is `provisioning`, and after 15 s in the world it is `ready`. A new session id takes it through `joining` again. No answer for 60 s is `failed` (`heartbeat_lost`), which clears as soon as it answers. It never fails for being out of the world: it may be parked, or waiting for its server.

**A unit whose `/v1/state` says `parked` and not in the world** counts everywhere in this poll as one that did not answer: offline on the console, `/v1/worlds` and `crew_fleet_unit_state`, unseen for its shared-chest claims and not reporting for retirement. Its work polls and heartbeats are read as before.

**A unit that says hello** is believed about its own phase (`joining`, `kitting`, `ready`, `parked`) and is no longer inferred. It heartbeats with `X-Crew-Session` and `X-Crew-Phase` on each work poll; 60 s without one is `failed` (`heartbeat_lost`), even while the status poll answers, and the next heartbeat brings it back. A new session id is a reconnect, back to `joining`. A heartbeat that changes nothing writes no row. Until it is `ready` it is handed commands but no tasks. A poll with neither header is from an older build, so a unit rolled back to one is inferred again.

Join (10 min) and kit (3 min) budgets apply only to a unit that says hello. The join budget runs only while some unit of its world is in the world, so a server outage fails nothing, and neither budget runs while the unit says it is `parked`. A lone unit in a world therefore never fails to join. A kit or join failure is retried with a 30 s to 10 m backoff and clears as soon as the unit reports `ready`; after three attempts it stays `failed` and the `unit_failed` alert fires.

A unit that has been in service before need not stay out for a kit visit that fails: it reports `ready` with the failure as `reason_code` (and on each poll as `X-Crew-Degraded`), and works, while `GET /v1/units` shows it as `degraded` and `unit_failed` warns. It clears when a `ready` report carries no reason. Which units may do this is the unit's own decision; the hello's `was_ready` tells a restarted one that it has been in service.

A unit never heard from fails after 5 minutes (`pod_unreachable`) and is retried the same way. A `failed` unit is handed commands but no tasks, and no job step.

The hello is kept in the `lifecycle` events it causes: `crew_version`, `build`, `kit_rev`, server version and protocol, capabilities and player id. `GET /v1/units/{id}/lifecycle` shows them as `unit`, without the player id. `GET /v1/units` carries the latest the same way, as the unit detail shows it: a hello that changes no state, such as the first from a unit already recorded `ready`, writes no history. A hello whose kit revision differs from the world's is accepted and logged (`kit_rev_mismatch`).

After a restart each unit resumes from its latest event. Nothing moves until that history can be read, and a database that is away delays it without holding up anything else. A unit removed while crew-control was down is found in that history, and fails and retires 60 s after it is read, as one removed while running does.

## Shared chests

Units may share a chest without spending each other's stock. A unit with
`CREW_SHARED_CHESTS=true` (see the crew README) claims up to `CREW_PROTECT` of
each item out of what it stores there, and takes from a chest only what the
other units have not claimed.

Roles are not enforced. Which chests a role uses is set by each unit's own
configuration, any unit with the setting may take unprotected stock from any
chest, and claims bind every unit with the setting, whatever its role.

Units work chests in the game, so nothing here can stop one: crew-control
decides and the unit obeys. A player, and a unit without the setting, ignores
claims.

| Route | Body | Answer |
| --- | --- | --- |
| `chest/begin` | `{"chest":{"x","y","z"}}` | `{"protection":"on"\|"off","busy","ttl_s","visit","floor":{item:n}}` |
| `chest/end` | `{"chest","visit",found,taken,stored,keep}`, the last four `{item:n}` | `{}` |
| `chest/keep` | `{"keep":{item:n}}` | `{"protection":"on"\|"off"}` |

`begin` leases the chest to the unit for 90 seconds and returns `floor`, the
sum of every other unit's live claims, in one transaction. While one unit holds
a chest another is answered `busy` and asks again, so two units never spend the
same free stock. A unit takes nothing more after the first 30 seconds of a
turn, which leaves time for the last take to be answered and reported. The
unit's world is read from the roster, never from the unit, and every key
includes it.

`end` is applied once, and only while its `visit` still holds the chest, in the
transaction that gives the chest up. A repeat, from a lost reply or after a
restart, is answered the same and changes nothing; a report with no live lease
creates no claim.

A unit keeps sending a report until the lease ends, beside its other work, so
that it outlasts crew-control being replaced during a rollout; it stops on a
refusal or when the unit shuts down. It does not ask for the same chest again
until then. A food, kit or inventory visit waits only 5 seconds for a turn,
since the unit does not eat while at one, and goes back 5 to 15 seconds later
for as long as others are at the chest.

One case remains. A unit that takes stock and never gets its report in (it
crashes or is shut down mid-visit, or crew-control stays away past the lease)
leaves its claim as it was. The next visit shrinks every claim on that chest in
proportion to what is left, so some of another unit's stock can then be taken.
A report of a deposit lost the same way leaves that stock unclaimed.

### How claims change

- A unit's own withdrawal comes out of unclaimed stock first, and out of its
  claim only when what is left no longer covers it.
- `found` is the chest's whole contents as the unit opened it. Claims that add
  up to more than that are shrunk in proportion, rounded down, so stock taken
  by a player does not stay locked. An empty chest, or one a unit finds gone,
  ends them all. A chest not read shrinks nothing.
- A unit that lowers `CREW_PROTECT` gives up the difference when it starts.
- A unit whose hello no longer says it shares chests gives up every claim. A
  unit in idle mode sends no hello and keeps them until it is retired.
- A unit holds at most 256 claims, one per chest and item; crew-control logs
  `chest_claim_bound_reached` once for a unit that hits it.

### When claims end

A claim ends when its unit is retired, or once the unit has gone unseen for 24
hours of watching. Claims are tended every 10 seconds. Time crew-control was
down, or could not reach its database, is not counted against a unit, and after
a start or such a gap every claim has at least 15 minutes for its unit to be
seen. So a crew-control that restarts every 10 to 14 minutes never ends the
claim of a unit that is gone; retiring the unit does.

### When something is missing

The claims are kept in `crew_stock_claim`, `crew_chest_lease` and
`crew_claim_watch`, which a platform migration adds apart from this service's
releases:

| State | `begin` answers | A sharing unit |
| --- | --- | --- |
| tables not there yet | `protection: off` | works chests as before |
| crew-control without the routes | `404` without the `X-Crew-Chests` header | works chests as before |
| unit not in the roster | `404` with the header | **takes nothing** from a chest |
| database away, or any other error | `503`, or nothing | **takes nothing** from a chest, and the withdrawal fails; it still stores, unclaimed |

The last two rows are deliberate: claims may exist that cannot be read. To have
a unit work chests as before through a long outage, unset
`CREW_SHARED_CHESTS` on it. It then ignores everyone's claims, and its own are
dropped once it says hello to a crew-control that can reach the database.

Limits: a claim is on the block the unit opens, so the two halves of a double
chest are claimed separately; use single chests. The job planner does not
subtract claims, so a job can plan to take stock its unit will not be given and
end short.

## Draining a unit

An operator drains a unit from its panel to take it out of service, and it
returns what it carries first. The exceptions are a death on the way and a
crafting grid that could not be checked, both described below.

1. **Draining.** Its queued tasks are cancelled and queued job steps move to
   other units; a step tied to this unit, as in a craft job, waits for it
   instead, until the job's deadline. The task it is running has 10 minutes,
   then is cancelled. It holds no squad place from the start, so command passes
   at once and it is not sent into fights; it still defends itself.
2. **Offboarding.** It is sent `return_inventory` into the chests of the
   world's `return_place`. Only its own report of an empty inventory, armour
   and offhand, taken after the task ended, counts. After two returns that
   leave something behind it is `failed` with `return_incomplete`. A unit that
   reports items again before it has left is sent back, which counts as one of
   the two.
3. **Leave.** It is told to leave and park only while a report under 10
   seconds old still shows it holding nothing. The console then shows **Ready to
   remove**: set its replicas to 0 or remove it from the declaration.

A drain not finished within 45 minutes is `failed` with `drain_timeout`,
whatever it was doing. Nothing retries either failure: an operator picks
**Retry**, **Abandon return** (the unit leaves with what it could not return,
and who chose it is recorded) or **Undrain** (only before offboarding starts).

The request is kept in the `lifecycle` history, so a restart of either side
carries on where it was. Every work poll is answered with `X-Crew-Drain`:
`off`, `drain`, `leave`, or `unknown` until the history is read, which a unit
takes as "no change". Only a unit whose hello lists the `drain` capability can
be drained, and only in a world with a return chest.

| Route | Who |
|---|---|
| `GET /v1/units/{id}/drain` | signed in: where the drain has got to, what it waits on, the last failed return |
| `POST /v1/units/{id}/drain`, `/undrain`, `/unpark`, `/retry`, `/offboard/abandon-return` | signed in, with `X-Crew-Request`; 202, or 409 with why not |

Do not drain arena units until the kit pack that sets the `crew_draining` tag
is live on their server: without it a match cannot tell them apart.

A unit whose build does not report its crafting grids can still be drained.
The console says before and during the drain that they could not be checked:
anything left in one is destroyed when the unit leaves.

A drain does not take a unit out of a fight. It goes on attacking until the
target is gone or it dies, still engages hostiles and bosses it sees, and its
return waits until the fight lets go of it. What a death drops is up to the
world's `keepInventory` rule; the drain does not protect it.

A unit named by a duel in force is not drained: the request is a 409. The
arena director refuses a draining unit and its commands skip one, by the
`crew_draining` tag the lab's kit pack sets; a mob match is not known to
crew-control, so a drain can start during one. Drain arena units between
matches: one drained mid-match usually cannot walk out and ends stuck holding
everything, which moving it to the spawn hub and pressing Retry resolves. One
drained in the End starts its return only once the director has brought it home.
If the director crashed and left one there, the next dragon test refuses a
draining unit before reading the saved homes, so teleport it to the hub by hand.

A draining unit is given no new task: the work routes answer 409, and it is
handed only the return and commands. A task it already holds, at any stage, is
cancelled once the drain is 10 minutes old.

A unit counts as emptied only when its return ended done and its report shows
nothing. What a craft left in a crafting table's grid is in no inventory, and is
destroyed when the unit leaves, so abandoning a return that reported it loses it.

`return_incomplete` and `drain_timeout` raise the failed-unit alert at once and
wait for an operator. Abandoning records what the unit last reported having.

A parked unit stays parked: undrain is refused once offboarding has started. To
bring it back, **Bring back** (`POST /v1/units/{id}/unpark`) puts it in service
again: the drain is over, it is told `off`, and it rejoins, kits and reports
`ready` as a joining unit does. Asking again changes nothing. The request is
kept in the `lifecycle` history, so a restart of crew-control carries on. It
is refused while the unit is not parked, while `retire` is still set (take
`retire` off in the registry first), once the unit is retired, when the return
was given up on, and when the unit still holds items that were to be returned.
A parked unit found in the world holding items (after a rollback of
crew-control, say) is no longer ready to remove and is sent back to return
them.

`retire: true` starts a drain on its own, once, and does not start a second
one for a unit that is already draining, parked or gone. A unit that is not
deployed or not reporting is left, and one line is logged. Taking `retire`
off before that drain starts cancels nothing else. While `retire` is still
set, Undrain and Bring back are refused: take `retire` off in the registry
first. After that, Undrain works as usual. Once the unit is parked its camera
sockets close, its open alerts resolve as `retired`, and its plot is recorded
vacant. Bring back opens the sockets and holds the plot again; the old alerts
stay resolved.


## Alerts

Rules run in crew-control on every poll and raise one alert per (rule, unit),
so a condition that stays true is one alert, not one per poll. An alert is
`firing` until its condition clears, then `resolved`, and a resolved alert is
dropped from the list after 10 minutes. A condition that comes back fires a
new alert, which needs a new acknowledgement. The list is saved to
`minecraft.crew_alert` (V13) whenever it changes and read back at start, so a
restart keeps acknowledgements and mutes. Before V13 is applied, or with
Postgres down, alerts run from memory alone and a restart forgets them;
whatever is still wrong fires again on the first poll.

| Rule | Severity | Fires when | Clears when |
| --- | --- | --- | --- |
| `unit_died` | crit | the unit is dead | it respawns |
| `unit_stuck` | warn | the unit has been in the stuck state for `stuck_for` (the poller marks a task stuck after 90 s without progress or movement) | the unit makes progress, finishes or drops the task |
| `task_failures` | crit | `failures` tasks failed in a row | a task finishes done |
| `low_food` | warn | hunger is known and at or under `hunger_below` | hunger is above it, or unknown |
| `unit_silent` | warn | the unit has been unreachable for `silent_for`, counted afresh once a unit is started or brought back | the unit answers a poll |
| `harmful_effect` | warn | the unit has poison, wither, fatal poison, levitation, darkness, weakness, slowness, mining fatigue, nausea or blindness | none of those is on it, or the unit is offline |
| `under_attack` | warn | the unit reports 3 or more hostile mobs within 16 blocks | the count falls to 1 or fewer, or the unit goes offline |
| `unit_failed` | crit, or warn | crit: the unit is `failed` and out of retries. warn: it is working without its kit ([Unit lifecycle](#unit-lifecycle)) | it comes into service with its kit, or is removed |
| `tool_breaking` | warn | the held item has `tool_below` percent of its durability left or less | the item is repaired or put away, or its wear is unknown |

`CREW_ALERTS` sets the thresholds; every key is optional:

| Key | Default | Meaning |
| --- | --- | --- |
| `stuck_for` | `0s` | extra time in the stuck state before alerting; `0s` alerts on the poll that flags it |
| `failures` | `3` | consecutive failed tasks, at least 1 |
| `hunger_below` | `6` | hunger value, 0 to 20 |
| `tool_below` | `10` | durability percent left on the held item, 0 to 100 |
| `silent_for` | `2m` | unreachable time, at least `1s` |
| `mute_max` | `24h` | longest single mute, at least `1m` |

Death, a low-food reading and a stuck flag alert on the poll that sees them,
one second after the unit reports it. A unit that goes quiet is detected by
failed polls, not by missing events: an idle unit legitimately emits none.

The console shows them behind the **Alerts** bar button (Shift-A) with an
unread count for firing alerts that are neither acknowledged nor muted, and a
toast when a new one fires. The panel lists severity, unit, rule, and age,
and filters by firing/resolved and severity. Anyone can read it; **Ack** and
**Mute** (15 minutes, 1 hour, 8 hours, or Unmute) need a sign-in. A muted
alert stays listed but is neither counted nor toasted, and the mute holds if
the alert resolves and fires again before it ends.

**Snooze type** (operators) mutes one alert type for 15 minutes, 1 hour or
8 hours (capped by `mute_max`): every alert of that rule is muted at once and
so is any that fires inside the period, for any unit. The panel lists the
active snoozes with the time left and a **Lift** button, and `GET /v1/alerts`
and the stream carry them as `snoozed` (`{rule: until}`). An unknown rule
answers 404. A snooze is kept in memory, so a restart lifts it; the per-alert
mutes it set are saved like any other.

An outbound webhook is deliberately not built. The extension point is the
engine's `Subscribe` signal plus `List`: a pusher watches for alerts whose
`since` it has not sent and posts them, so it needs no change to the rules.

## Heatmaps

The **Heat** bar button (or `h`) opens a top-down map of the lab with a
density layer over it, with a layer, a time window (15 m, 1 h, 6 h) and a
unit (or the whole fleet) to choose. Where units stand is operator-only: the
view and `GET /v1/heatmap` answer 401 without a session, and signed out the
page shows a sign-in state and never requests a grid.

Every `HEAT_SAMPLE` the service reads each online, living unit in the
overworld and folds it into per-minute counters on a 4x4 block grid, kept
for 6 hours. Memory is bounded by that retention and a cap of 256 cells per
unit, layer and minute (overflow is counted in `dropped`), not by uptime.
Nothing is written to disk, so a restart empties the maps. A unit in the nether,
the end or an unknown dimension is not mapped, and each skipped sample is
counted in `crew_fleet_position_samples_dropped_total{store="heat"}`.

- **Position**: samples per cell.
- **Mining**: samples taken while the unit's task is a gathering one. Units
  do not report individual block breaks, so this is where they spend time
  gathering, not a count of broken blocks.
- **Travel**: cells crossed between two consecutive samples under 10 s
  apart and under 64 blocks apart; teleports, respawns and gaps draw
  nothing.
- **Yield**: items gained, in the cell the unit stood in when the poll saw its
  inventory grow, counted only while its task is a gathering one
  (`gather_and_deposit`, `mine_shaft`). Where Mining is time, Yield is what
  the time produced, so a cell where a unit stood long and found nothing stays
  cold. Its `samples` is the items gained, not position samples. See
  [Gathered items](#gathered-items) for what is and is not counted.

### Gathered items

Each poll the service compares a unit's inventory, summed by item name across
every slot, with the poll before. Growth counts as gathered only while the
unit's task is `gather_and_deposit` or `mine_shaft`; on any other task (a
`withdraw`, a `haul`, a `craft`, a `deposit`) the inventory is still read, so
what a chest or a craft put in becomes the baseline and is never counted later.
A fall (a deposit) counts nothing. A unit that is offline or dead has no
baseline, and neither does one seen for the first time, so a restart of the
service, or of a unit, never turns its whole inventory into yield; the pickups
of that gap are lost. One item's growth in one poll is capped at 64.

Items are sorted into seven classes by a fixed table in `internal/gather`: `wood`
(logs, stems, planks, sticks), `stone` (stone, cobblestone, deepslate,
andesite and similar), `ore` (ore blocks, raw metals, coal, diamond, redstone,
lapis, quartz), `dirt` (dirt, sand, gravel, clay), `crop` (wheat, carrots,
potatoes, cane, melons, pumpkins, berries, seeds), `food` (cooked and
ready-to-eat items) and `other` for every name not in the table. A carrot or a
potato is a crop until it is cooked. The count is exported as
`crew_fleet_gathered_items_total{world,unit,class}` and is a sample, like the
rest: an item picked up and spent inside one second is not seen. Item names
never leave the service; the metric carries the class only.

The answer is `{cell, layer, window, unit, since, until, samples, max,
dropped, cells: [[cellX, cellZ, count]...]}` with cell coordinates in cell
units (block / 4, floored). The map shades cells on one hue in seven
square-root steps with a legend, outlines the places from the ledger, and
lists the busiest cells as text.

## Replay

The **Replay** bar button (or `y`) scrubs a past window on the top-down lab
map: pick the last 10 minutes, hour or 6 hours (optionally ending earlier than
now), then drag the scrubber or press Play at 1x, 4x or 16x. Units are drawn
with a short trail; clicking one, or choosing it in the unit list, highlights
it and limits the event list to it. The events of the window are listed beside
the map, newest first up to the scrubber, so the list reads like the live feed
at that moment. Space plays and pauses and the arrow keys step five seconds
when no control has focus.

Where units stood is operator-only: the view and the route answer 401 without
a session, and signed out the page requests no positions.

The map background is tinted by the phase of day (dawn, day, dusk or night), and
the clock names it. Replay stores no clock, so the phase is read from the events
of the window that recorded one: the tint follows the nearest such event within
two minutes of the scrubber and is absent where none is near, rather than
guessed. Rain and biome are not shown.

Every two seconds the service reads each online, living unit in the overworld
and stores a row in `minecraft.crew_position` (migration `V14`) only if the
unit moved at least a quarter of a block or 30 seconds passed since its last
row, so a standing fleet costs a row per unit per 30 s rather than per 2 s.
The console interpolates between rows, and does not interpolate across a gap
over 90 s: the unit was offline or dead, so it is not drawn until it returns.
Rows are overworld only, which is why the table has no dimension or world
column; the samples left out for any other dimension are counted in
`crew_fleet_position_samples_dropped_total{store="replay"}`. The live position
rows on the signed-in stream carry `world` and `dim_name` beside the unit's raw
`dim` id.
Rows are kept as long as the event history (30 days) and pruned daily with it.
Positions sit beside the event store, not in `crew_event`, so a row every two
seconds per moving unit cannot slow the explorer or the analytics. Until the
table exists, or while the database is away, a bounded in-memory store serves
(about 40 minutes of a busy fleet) and is lost on restart; the log says so
once per outage (`replay_store_degraded`, then `replay_store_recovered`). A read the database fails answers 503 when memory holds
nothing for it, or when it is a later page of a read the database started: the
two stores' cursors do not mix, so start the read again.

`GET /v1/replay/positions` takes `since` and `until` (RFC 3339, required, at
most 24 h apart), `unit`, `limit` (default 1000, at most 5000) and `cursor`.
It answers `{samples: [{u, t, x, y, z}...], next}` with `t` in Unix
milliseconds and coordinates to a hundredth of a block, oldest first;
`next` is the cursor for the following page and absent at the end. The view
reads the events of the same window from `GET /v1/events?sort=asc`. It reads
at most 40 position pages and 25 event pages and says so when a range was
cut short.


## Signing in

The console header always says who is looking: **View only** with a *Sign in*
link, or the operator's name with *Sign out*. Commands need a signed-in
operator; everything else stays public.

**Sessions.** A sign-in lasts 7 days from its last renewal and never more than
30 days in all. `GET /auth/me` renews a session once less than half of it is
left (the console asks on load, when the tab becomes visible again, and every 5
minutes), answers `{"operator","expires"}` (`expires` is Unix seconds) and
401 `signed_out` otherwise. The cookie is persistent, so it survives a reload
and a browser restart, and is `Secure`, `HttpOnly` and `SameSite=Strict`.
`POST /auth/logout` clears the cookie and records the session in
`signed-out.json` under `DATA_DIR`, so a copied cookie stops working too, even
after a restart. If that file is corrupt or unreadable at start the list begins
empty, so cookies that were signed out work again until they expire; the log
says so. Removing an operator or a passkey still ends their sessions at the
next request.

**Slow bodies.** Every request with a body has 30 seconds to deliver it, after
which the connection is closed; a signed-in operator's command is first refused
with 408 `body_timeout`. The units' own routes have no such limit for a caller
inside the cluster. Requests without a body, among them the streams and the
camera websocket, are not timed.

**Failures.** Every refusal carries a code (`invite_refused`, `login_refused`,
`ceremony_expired`, `passkey_limit`, `passkey_refused`, `slow_down`,
`bad_body`, `bad_request`, `json_required`, `invite_used`, `internal`) and the
page turns it, or the browser's own rejection (`NotAllowedError`,
`SecurityError`, ...), into
a message and a next step: retry, ask the owner for an invite, or reload.
A login the server refuses is always the same 401 `login_refused`, whatever
the reason, so a stranger learns nothing; the reason is in the log as
`login_refused` with a `reason`.

**Log events** (never a challenge, credential id, invite or cookie value):
`ceremony_started` (`kind`, and `operator` for an enrolment), `operator_enrolled`,
`operator_login`, `login_refused`, `invite_refused` (`reason` `used` or
`wrong`), `enrol_failed`, `login_failed`, and `client_ceremony_failed` (`kind`, `stage` begin, credential
or finish, and the browser's error name) from the page's `POST /auth/report`,
which is limited to 20 a minute for the whole server.

**Test it.** `minecraft/crew-control/e2e/local.sh` builds crew-control, starts
it with a made-up operator and invite, fronts it with a throwaway TLS
certificate as `https://crew.test` and drives the sign-in page in Chromium
with a virtual authenticator: view-only, no-passkey message, wrong invite,
enrol, reload, cookie lifetime, sign-out (including replaying the copied
cookie) and signing back in. It needs Go, Node, openssl and
`npx playwright-core install chromium`. CI runs it on pull requests that touch
this service. It uses no real passkey and no production secret.

## Unit detail

`GET /units/{id}/detail` answers one unit's operators with what the world
save holds of it — armour, experience, and the ender chest, none of which a
unit reports live — merged with what the once-a-second poll of its
`/v1/state` heard. The ender chest is private to its owner, so unlike the
camera and state routes above it this one is **not** on the public
allow-list: it answers 401 without an operator session and is marked
`Cache-Control: no-store`, so neither a share nor the browser's own
cache may ever hold it (a signed-out tab must not repaint it). The public
gateway route passes everything under `/units` to crew-control, so that 401
is the guard, not an absence from the gateway.

A unit's record is found by the id the unit reports for its player in its
`/v1/state` (`unique_id`, a signed decimal: the id the world save files the
record under and the map's live feed names the unit by). A `player` field in
`CREW_UNITS` names the id by hand instead and wins; it is for a unit that has
not been online since crew-control started. With neither, the unit's `save`
is `none`, and the whole route says `off` when `CREW_WORLD_DB` is unset: the
live half still answers either way.

The body says where each half came from — `save` and `live`, each `known`,
`none`, `pending` or `off` with an `asOf` time (when the save was *read*;
the record carries no time of its own) — and then the merged view:

- `health`, `hunger` and `inventory` come from the live poll while the unit
  is online, since a poll is an observation of now and the record is as old
  as the server's last save; the live inventory keeps what the save knows
  about a stack it still holds in the same slot (durability, a custom name,
  enchantments, and what a shulker box carries). Offline, the save's own are
  shown.
- `effects` are live only — the save holds none of them.
- `xp`, `armor`, `mainhand`, `offhand`, `gameMode` and `enderChest` are the
  save's. `enderChest` is all 27 slots in slot order, `null` where a slot is
  empty; each item carries `name`, `count`, `slot` and, where it has them,
  `damage`, `customName` and `enchantments`. The answer stays under 50 KB:
  past the cap it drops what shulker boxes carry.
- The save is read at most once every `CREW_WORLD_EVERY`, a failed read
  included, and held between reads, so a detail view costs the world one
  read and not one a request. A read happens only when a request asks.

On the console the answer is its own view: the **Detail** bar button, `d`
while a unit is selected, the `detail` button on any roster row, or a deep
link such as `?unit=crew-03&view=detail`. Signed out it is a state, never an
error: *Sign in to see a unit's inventory*, with the link to `/signin`.

The view answers about what it knows, not what it guesses. A small line
under the unit's name says where the numbers came from — *live* while the
poll is fresh, *from the save, N min ago* when the answer is stored, and
otherwise exactly why not (*reading the world save*, *world save not
connected*, or *this unit's record is not saved yet*), echoed per section:
the ender chest only ever appears from a save, so without one it says so
instead of showing a blank grid. The health, hunger and air gauges flag a
value of 6 or less. An effect shows its name and, above level I, a Roman
level; an effect the answer could not name shows as `effect <id>`. What the unit
carries is drawn as fixed slot grids — carry inventory and hotbar in server
slot order, empty slots visibly empty — and every slot names itself to a
screen reader and a focus line under the grid: item name with its own
custom name in quotes, a stack count beyond one, enchantments (numbered
when the answer does not name them), what is left of durability, and what a
shulker box carries. The grids take one tab stop: arrow keys rove slot by
slot and row by row, and Enter, Space or a click opens a shulker box's
contents in that same line. The armour strip shows all four worn slots and
the two held, so a missing piece is an empty cell with its place named in a
caption beneath (head, chest, legs, feet, main, off), not a grid that quietly
grows shorter. Item faces come from the
unit's own camera item sheet when it serves one; anything else is a small
placeholder tile, and counts, enchant and durability marks are text and
bars rather than colour alone.

### Reaching the lab world

The lab world is the Bedrock StatefulSet's `/data/worlds/crew-lab/db`, on a
2 Gi `truenas-iscsi` ReadWriteOnce volume (`datadir-jdwillmsen-crew-lab-prd-minecraft-bedrock-0`)
the pod is pinned to one node for. crew-control's own volume is a small
`truenas-nfs` one for its keys, and units reach the lab over the network, so
none of them can see the save today. The lab has no console-bridge sidecar,
which is how the map gets the main world's snapshot. A unit cannot answer
for the chest either: the server sends the ender chest's contents only to a
client that opens it. The code therefore reads the save from a path behind
the `detail.Source` interface, and what is missing is deployment wiring:

1. crew-control mounts that Bedrock volume **read-only** and points
   `CREW_WORLD_DB` at `…/worlds/crew-lab/db`. A ReadWriteOnce volume may be
   mounted by several pods of one node, so crew-control must be scheduled
   onto the Bedrock pod's node (a `podAffinity` on its pod, or the same node
   affinity); it is not pinned today. The db files are owned by uid 1000 and
   world-readable, and crew-control runs as uid 1000.
2. `CREW_WORLD_WORK` needs a writable scratch, as the container's root is
   read-only: an `emptyDir`, not the NFS data volume, which keeps the many
   small writes of a read off NFS. A read-only mount cannot take hard links,
   so each read copies the db (26 MB at the time of writing) into the
   scratch and removes it again; `CREW_WORLD_EVERY` bounds how often.
3. Optionally `player` ids in `CREW_UNITS`; not needed once the units run a
   release that reports `unique_id`.

Mounting the volume read-only keeps the world exactly as the server wrote
it. A read is of the live files, not a save-held snapshot, so it can catch a
table the server is compacting away; such a read fails, is logged once, and
the last good records are served until the next. A record that does not
decode is skipped, as the map's reader skips it. The alternative is a
console-bridge sidecar on the lab pod, as the main world has; it gives a
consistent snapshot at the cost of a new component.

### Inventory history

Each poll compares a unit's item totals (summed over slots) with the last
recorded ones; a difference is stored as one `inventory_changed` event in the
event store, so it keeps the store's 30-day retention and needs no migration.
`GET /v1/units/{id}/inventory/changes?days=N` (operator-only, 1 to 30, default
7) answers the changes newest first and the net per item over the window; the
unit detail page shows both.

- A unit's first sight after a start is its baseline, so changes made while
  crew-control was down are not recorded.
- Changes within 30 s of the last recorded one fold into the next, so a unit
  mining every poll costs at most two rows a minute.
- `truncated: true` means the window held more than 5000 changes and the net
  covers only the newest part.


## Auto-director

**Shift-D** (the **Director** bar button, or the palette) follows the most
interesting unit: the focus view switches to whichever unit has the strongest
recent trouble, with the reason in the status bar ("Director: Agate died 12s
ago"). It runs in the browser on the public event feed, so it needs no
sign-in and sees no coordinates.

- What counts, strongest first: died, stuck, task failed, went offline, hurt
  (low health while still low), hungry. Nothing else can pull the camera, and
  the words shown are fixed, never a unit's own text. There is no public
  combat signal, so "fighting" is not a trigger.
- Only the last minute counts, fading with age. Trouble that has ended (a
  respawn, a finished task, coming back online) stops counting.
- A shot is held for 10 s unless a death happens; a calmer event waits out the
  hold. With nothing going on the camera stays where it is.
- Choosing a unit yourself, or any other view, pauses it (dashed outline on the
  button, "pinned" in the status bar). **Shift-D** resumes, and again turns it
  off. The choice is not saved.

Logic is in `director.js` (tested), the DOM in `director-ui.js`.

## Bulk recall and assign

Signed-in operators select units with the roster checkboxes and use
**Recall...** or **Assign...** (or the palette). The dialog states what will
happen to which units, the send button names the count, and nothing is sent
before that.
At 720 px wide and below the roster starts shut; the Roster button opens it
over the camera and panels. Escape, choosing a unit, or asking for another view
or panel closes it, and the fleet and explorer views have none.

`POST /v1/work/bulk` takes `{"units":[...],"confirm":N,"action":"recall","to":{x,y,z}}`
or `{"action":"assign","task":{...}}` with a `gather_and_deposit`, `haul` or
`goto`, `repair_build`, `build_blueprint` or `farm` template as in the task API. A
unit whose reported role is known and does not take the template is refused in
its own verdict and nothing is queued for it. Recall stops each unit (cancelling its
queued work) and then queues a walk to the point; assign queues behind
existing work. At most 16 units, each listed once and each known; `confirm`
must equal the number of units. Anything wrong with the request as a whole is
a 400 or 404 and queues nothing; otherwise the answer is 200 with a verdict per
unit (`{"unit","ok","id"?,"error"?}`), so one unit failing never hides or
undoes the others. It needs an operator session and `X-Crew-Request`, answers
`no-store`, and the destination is never logged.

## Farm tasks

A `farm` task with `"till": true` and a `crop` hoes the area's soil and plants
it instead of harvesting; the queue refuses `till` without a `crop`. The queue
form offers it as "Till and plant a plot". The area holds the cells the crop
will stand in, not the soil: for a flat plot, use the y just above the ground.
An area may span several layers.

## Repair and build tasks

`repair_build` (a `mender`) and `build_blueprint` (a `builder`) are the two
bounded templates the work queue checks by shape only; the unit validates them
in full and reports a bad task failed with its reason. The queue refuses an
unknown field, a repair `plan` other than `colosseum`, an `area` that is
missing a corner, inverted or over 64 blocks on an axis, a `blueprint` name
outside `[a-z0-9_]{1,32}`, a `rotation` other than 0, 90, 180 or 270, and an
`at` outside the same bounds as `goto`. A repair area is not held to that
square: the Colosseum lies beyond it, so the unit's own check of the arena's
footprint is the bound. Error messages never echo a coordinate.

The unit's repair triage line arrives as the finished task's `reason`, and a
stamp's `build` report stays on the unit's own task record; the controller
forwards neither beyond what its events already carry. The console's queue form
offers the starter builds, `starter_hut`, `wall_gate` and `farm_plot`; the task
API takes any library name. The role comes from the
last status poll (`unit.role`), so a unit that has not yet been polled reads as
unknown and is allowed.

## Operators

A session is the `__Host-crew_session` cookie, signed with `session.key` and
valid for 12 hours. Every request re-checks that the operator is still in
`CREW_OPERATORS` and its passkey is still in `passkeys.json`, so removing
either signs it out. An operator holds at most 5 passkeys; remove one on the
sign-in page, which takes those enrolled from it too. If that file stops parsing, everyone
is signed out and enrolment is refused until it parses again; it is never
overwritten. An invite works once: a new device needs a new code in the
invites Secret. A refused enrolment answers 403 `invite_used` for the
operator's real code once spent, and `invite_refused` for everything else
(wrong, expired or replaced code, another operator's code, unknown
operator), so a guess learns nothing. The page words them as *already been
used* and *not valid or has expired*. Invites carry no clock of their own: a
code lapses when its file is replaced or removed.

Sign-in logs one JSON line per step, never a code, challenge, credential id
or cookie: `ceremony_started` (`kind` `login` or `register`, plus `operator`
for a register) when a begin request is answered, then `operator_login` or
`operator_enrolled`, or a refusal (`login_refused` with a `reason`,
`invite_refused` with `reason` `used` for the operator's real code once
spent or `wrong` for anything else, `enrol_failed`, `login_failed`). A failure that never
reaches the server, such as the browser refusing the passkey prompt, is sent
by the page to `POST /auth/report` and logged as `client_ceremony_failed`
with `kind`, `stage` (`begin`, `credential`, `finish`) and `error` (a
`DOMException` name, `network`, `refused` or `other`). The route needs no
session, takes only those words, and answers 429 past 20 reports a minute.

### Signing in with Xbox

A second way in for the operators, so a lost passkey does not lock anyone out.
Off unless `XBOX_LOGIN_ENABLED=true`.

1. The sign-in page asks `/auth/methods` and, if Xbox is on, shows **Sign in
   with Xbox**, a form that goes to `GET /auth/xbox/start`. The server keeps a
   state and a PKCE verifier in a signed `__Host-crew_xbox` cookie (10 minutes,
   single use) and redirects to Microsoft's `consumers` sign-in for the
   `XboxLive.signin` scope.
2. Microsoft returns the browser to `GET /auth/xbox/callback`. The server checks
   the cookie, the state and the code agree, redeems the code, and walks
   Xbox Live to the account's XUID. No refresh token is requested and no
   Microsoft token is returned, stored or logged.
3. The XUID must be in `CREW_XBOX_ACCOUNTS`; its operator gets the same
   `__Host-crew_session` cookie a passkey login does. Any other account is sent
   back to `/signin` with a sentence and no session. Gamertags are not used for
   the decision because a player can change theirs.

Removing an account from `CREW_XBOX_ACCOUNTS`, or its operator from
`CREW_OPERATORS`, ends its sessions at the next request. Refusals redirect to
`/signin?xbox=<word>` with one word of a closed list (`not_allowed`,
`cancelled`, `expired`, `state_mismatch`, `replayed`, `bad_request`,
`microsoft_error`, `exchange_failed`, `no_xbox_profile`, `child_account`,
`xbox_refused`, `xbox_unavailable`, `bad_identity`, `busy`, `fault`); the page
turns it into a sentence. Callbacks that reach Microsoft are limited to a burst
of 10 and one per 6 s for the whole server. The log has `operator_login` with
`method` `xbox` and the XUID, and `xbox_login_refused` with the `result`, within
a budget of 20 a minute.

**Setting it up (owner).** The sign-in is built and tested against a fake
Microsoft; going live needs an Entra app registration, which agents do not
create or hold secrets for.

- Reuse the map's registration or make a new one (personal Microsoft accounts
  only). Add the Web redirect URI `https://<PUBLIC_ORIGIN host>/auth/xbox/callback`,
  written exactly, to it.
- Put its client secret in a Secret in the crew-control namespace and mount it;
  set `XBOX_CLIENT_ID`, `XBOX_CLIENT_SECRET_FILE`, `XBOX_LOGIN_ENABLED=true`.
- Set `CREW_XBOX_ACCOUNTS` in the chart to each operator's XUID.
- The public HTTPRoute's `/auth` prefix already forwards the three Xbox paths.
- Sign in once with Xbox and confirm it.

Exact steps, the Secret command, verification and rollback:
[the runbook](../../docs/runbooks/crew-xbox-signin.md).

As for the map, whether Microsoft consents a personal app to `XboxLive.signin`
without Xbox partner enrolment was not verified without a real sign-in. If it
is refused the sign-in fails closed and passkeys are untouched.

The `/v1/work/*`, `/v1/jobs` and `/v1/places` routes answer 401 without a session, as does
`GET /units/{id}/detail` (the ender chest it carries is private to its owner). Every `POST` needs a JSON
body and `X-Crew-Request: 1`. Stop cancels everything open for the unit and
reaches it before any queued task; cancelling an item the unit already has
sends it a `cancel_task` command and answers 202, leaving its other work alone. Signed-in
streams also get a `work` event per unit; anonymous streams never do. Coordinates follow the same rule: only signed-in
streams get `positions`, so the radar exists only for operators.

## Units and the queue

A signed-in operator commands the focused unit from the side panel: **Stop**,
**Go to**, **Come** and **Follow** with a player's name, **Return home**, and a
queued task. Come and Follow send only the name, so the unit's own limits apply:
the player must be within 32 blocks and in the unit's view, and a follow ends
after 120 s. Home is the unit's `HOME_POS`; a unit without one fails the task and
says so. All of them join the queue except Stop. Tasks are not reordered; cancel
and queue again.

Each unit with `CONTROL_URL` and `CONTROL_TOKEN` set long-polls
`/v1/units/{id}/work` for one item at a time and posts its progress to
`/events`. An item silent for more than 30 s is handed out again, and units
treat a repeat as a duplicate. Those routes are refused on any request with
`X-Forwarded-For`, so only cluster traffic reaches them. Rows older than 30
days are pruned at start and daily. With Postgres unset or down, the work
routes answer 503 and the view-only console keeps working.

A job step on a unit that is waiting for something, such as a tool, is cancelled
there and given to another once the first one confirms, if there is a free unit
that is not itself waiting and the step is not pinned. A step that had started
keeps that try spent, so
it moves this way at most twice and then stays until the job's deadline.

## Chest browser

Signed-in operators get a **Chests** tab in the Jobs panel (Shift-J). It lists
every chest in the world ledger from `GET /v1/places` with its position, the
items last seen inside and when a unit last observed it, refreshed every 10 s
while the tab is open. The ledger keeps an item total per chest, not slots,
so each kind of item is one cell with its count. A chest not observed for 10
minutes is dimmed and marked as possibly changed rather than shown as current;
a chest no unit has looked inside says so. The units that observed a chest are
buttons that open that unit. Item faces come from a unit's camera sheet and
fall back to text.

## Fleet overview

`?view=fleet` (the **Fleet** button, or `o`) is a table of every unit for the signed-out public view and for operators alike, fed only by the `/v1/units/stream` events the console already receives. Each row shows state, time in that state, health and hunger bars, the task, and a three-minute health trail; a strip of stat tiles counts online, working, idle, stuck, dead, offline and stopped units and the tasks done and failed in the live feed window (the events the console holds: the stream's backlog of up to 200, then every live event up to 300, so those two are a window, not a total). Signed-in streams add a position column on wide screens. A state never rides on colour alone: each has its own shape and word.

- **States.** `working` and `idle` come from the unit's task; `dead` and `offline` from its status, `stopped` from the registry. `life=retired` lists retired units instead of the live ones, read from `GET /v1/units?include_retired=true` under the same visibility rules: they show their lifecycle and time retired only, and the summary tiles stay those of the live units. `stuck` is a working unit whose current task the feed named stuck (no progress for 90 s); it clears when the task or its progress changes, or 10 minutes after the report (`STUCK_HOLD_MS`), because the feed carries no "unstuck" event and the unit list no stuck flag.
- **Time in state** is exact when the console saw the change or the feed backlog dates it; otherwise it is a floor, shown as `>=` the time since the page opened. Leaving `stuck` restarts the clock. The trail is a client-side window of one sample per 2 s, since the stream carries no history. Each sample is labelled by the time it was taken, and nothing is sampled while the stream is silent, so an outage or a throttled tab shows as a break, not a flat line.
- **Sort and filter** by state, name, health, hunger, task or time in state (unknown values always last); filter by text, state, task kind and health or hunger at most 6, 10 or 15. Both live in the address (`sort`, `dir`, `q`, `st`, `task`, `hp`, `food`) so a view can be linked.
- **Keys.** `/` filters; arrows, `j`/`k`, Home, End and PageUp/Down move between rows; Enter or a click focuses the unit's camera; `a` jumps to the next unit that needs a look; Esc clears the filter. While the fleet is up the console's own `j`/`k`, `a`, digit and bracket keys are the table's, wherever focus sits, so they never leave it; click a row to open a unit.
- **Updates.** Rows are built once and patched in place every 2 s, with fixed column and row sizes so nothing shifts. A sort by a changing value re-orders rows, but not while the pointer is over the table. On a phone each unit is a two-line card and the camera modes, event feed and status bar are hidden to leave room.

Logic lives in `overview.js` (node-tested in `overview.test.mjs`), the DOM in `overview-ui.js`, styles in `overview.css`; the chart library supplies the stat tiles and sparklines.

## Job graph

`?view=jobs` (the **Graph** button, or `g`) draws one job as a layered DAG: a
node per step and an edge from every dependency to the step that waits on it.
The list beside it holds the newest 20 jobs, running ones first, and a deep
link to an older job fetches that one
(`GET /v1/jobs/{id}`): the view shows "loading that job…" meanwhile, "job not
found" on a 404, and retries with growing waits on a 503 or a dropped
connection. Jobs come from the signed-in `jobs`
event on `/v1/units/stream`; signed out the view says so and anonymous streams
never receive the job payload. `?view=jobs&job=<id>` opens a specific job, and
the address follows the list selection.

- **Layout.** `layout.js` is a pure, library-free layered layout: longest-path
  layering, barycentre crossing reduction, a critical path and Kahn's
  algorithm with strongly connected components to report a dependency cycle.
  The critical path is the longest chain of steps: every step counts one, as
  no step carries a duration. Only the steps on a cycle are named in the
  toolbar; they share one column, and steps that merely wait on the cycle are
  laid out after it like any others. A cycle never hangs the layout;
  60 nodes lay out well under the 50 ms budget. Layout runs only when the
  set of steps or edges changes, so a live `jobs` update patches state in
  place and never moves a node or the viewport.
- **State.** Every node carries the step's word, a signature shape and its
  tone, so state never rides on colour alone. The critical path is a thicker
  outline and edge, and "on critical path" is part of the node's accessible
  name; the selected node is marked and carries `aria-current`. The details panel names the step's unit, task, state, the
  job's timing, attempts, work item and the failure reason.
- **Interaction.** Drag or scroll to pan and zoom, **Fit** resets the view,
  click a node for details. Tab moves between nodes; Right and Left follow an
  edge to what the step unlocks or waits for, Up and Down step through the
  same layer, Enter opens the details and Esc closes them and returns focus to
  the node. A `jobs` update patches in place: it never moves focus, and the
  selected node, open details and pan and zoom survive it. Empty state says
  "no jobs yet"; signed out it says "Sign in to see jobs."

The graph component is generic (`graph.js` owns the DOM, `layout.js` the
algorithm); `jobs.js` maps the job/steps shape into it and `jobs-ui.js` owns
the jobs list, stream updates and deep link. Node tests cover the pure parts
(`layout.test.mjs`, `jobs.test.mjs`) and, against a small fake DOM
(`fake-dom.mjs`), the component and the view (`graph.test.mjs`,
`jobs-ui.test.mjs`). `demo.html` is the standalone component page; its script
is `demo.js`, as the console's CSP refuses inline script.

## World ledger graph

`?view=ledger` (the **Ledger** button, or `l`) draws the world ledger as a node
graph on the job graph's canvas. It reads `GET /v1/places` when it opens and
every 15 s while the tab is visible (**Refresh** asks at once), so it is
signed-in only, as the places route is: signed out it says "Sign in to see the
world ledger." and asks for nothing. A 503 says the ledger is unavailable and
keeps the last good picture on screen.

- **Nodes.** A place (a chest or an area), a resource (an item type found in
  stock or listed on an area) and a unit (the one that last read a chest).
- **Edges.** *Stored in* (solid) joins an item to each place that holds it,
  *supplied by* (dashed) joins an area to the items it lists, *used by*
  (dotted) joins a chest to the unit that last read it. Hover a line for its
  meaning; the dash pattern means no line rides on colour alone.
- **Staleness.** Stock is what a unit last saw, not a live inventory. Each
  place and resource carries a chip with a word, a shape and the age of its
  newest reading: *fresh* (up to 2 min), *aging* (up to 10 min), *stale*, or
  *never seen*. The details panel (click or Enter on a node) lists the
  last-known contents, when and by which unit each was read, and the place's
  position.
- **Layout.** *Auto layout* is the layered layout. *Map layout* places each
  place at its box centre in world coordinates (east right, south down, one
  scale on both axes) and nudges chests that would overlap down a row;
  resources and units, which have no position, stand in columns to the right.

The hand-off graph and resource-flow Sankey are not built: they need chest
deposit and withdraw events, which units do not post (see Event history).

## Timeline

Press `t` (or Timeline in the bar) for the operator-only timeline, built from the
[event history](#event-history) with `GET /v1/events`; signed out it shows a
sign-in note and asks for nothing, because event details carry positions.

- **Units**: one lane per unit over 1 h, 6 h, 24 h or 7 d ending now. A task is a
  bar from its start event to its finish, coloured by task template; a failed task
  has a red edge and an X, a cancelled task or one that ended with an unknown
  outcome is a dashed outline, a roll-up of short hauls is a lighter bar whose
  tooltip says how many it holds. Deaths
  (diamond) and stuck warnings (triangle) are markers; offline time is hatched and
  dead time is dark red. Wheel or the buttons zoom, drag or the arrow keys pan
  inside the loaded window, and Earlier and Later load the neighbouring one.
  Hover for a tooltip; click a bar or marker to list its events in the side panel
  (Esc closes it).
- **Job**: the steps of one job (pick it, or open `?view=timeline&job=<id>`) in the
  order they ran, with unit, outcome, start, duration and a mini bar. Only events
  of the job's own tasks are used, so other work on the same units is left out.

Each unit is read with its own paged query, newest first and capped at 15 pages
of 200; when a busy unit hits the cap the oldest rows are dropped and the bar says
so. The window is never loaded all at once.

## Design principles

The console's rulebook (tokens, the view registry and key table, how to add a view, the accessibility checklist, chart rules) is `docs/ui-design-principles.md`. `web/views.js` is the view registry; `views.test.mjs` fails when a registered view has no toggle key or title, or when `index.html` lacks the registered title or key, or `console.js` does not call the registered toggle for its key. Roster headers and rows are keyboard operable, and controls show a focus ring from the shared `--focus` token (chart controls use the chart palette's first series colour instead).

## Chart library

`internal/console/web/charts/` holds the console's chart panels: plain ES modules and SVG, no bundler and no dependency, embedded and served from `/static/charts/{file}` like the rest of the console. `/static/charts/demo.html` is the gallery: every chart on seeded synthetic data, with theme (`?theme=light|dark`), texture (`?texture=1`) and a live 20-chart run (`?live=1`). It doubles as the visual regression fixture; `?eager=1` draws off-screen panels too, for full-page screenshots.

```html
<link rel="stylesheet" href="/static/charts/charts.css">
<script type="module">
import { LineChart, BarChart, StatTile, Heatmap, Gauge, createTimeRange, mountRangeFilter } from '/static/charts/index.js';
const range = createTimeRange();                 // one range scopes every chart handed it
range.setDomain(from, to);
mountRangeFilter(filterRow, range);              // the single filter row above the charts
const chart = new LineChart(host, { title: 'Latency', range, yFormat: v => `${v} ms` });
chart.update({ x: [ms, ...], series: [{ key: 'camera', name: 'Camera', values: [12, null, 14] }] });
</script>
```

| Component | Data | Notes |
| --- | --- | --- |
| `LineChart` | `{ x: [ms], series: [{ key, name, values }] }` | `area`, `stacked`, `zero`, `y: {min,max}`, `tz: 'UTC' \| 'local'`; crosshair and one tooltip for every series; drag to brush a range, double-click or Esc to reset; `Shift`+arrows then `Enter` brushes from the keyboard |
| `BarChart` | `{ categories: [name], series: [...] }` | one series, grouped or `stacked` (non-negative); `horizontal` (`height: 'auto'` sizes to the rows); hover lifts the mark and the tooltip lists every series |
| `Sparkline`, `StatTile` | `{ values, labels }`; tile: `{ label, value, delta: {value, label, goodWhenUp}, trend, status }` | trend line in neutral ink with the current period in the accent; delta carries an arrow and a sign; a sparkline also takes `height`, `pad`, `domain: [lo, hi]` to pin the range and `table: false` to skip its screen-reader table |
| `Heatmap` | `{ rows, cols, values: [[...]] }` | one-hue sequential, or `diverging: true` around zero; scale legend underneath |
| `Gauge` | `{ value }` | `min`, `max`, `warn`, `crit`, `invert`; fill goes accent, warning, critical, each with an icon and a word |

Every panel has a table view (the **Table** button) and, for two or more series, a legend that toggles series. Arrow keys move through points, bars and cells, and announce the reading in a live region. Series and category names reach the DOM only through `textContent`.

Colour comes from one token set in `charts.css` (`--cc-*` custom properties on `.cc-root`). Dark follows the OS unless an ancestor sets `data-theme="light"`; `data-theme="dark"` forces it, and `setTheme(el, 'auto' | 'light' | 'dark')` does either. `setTexture(el, true)`, print and forced-colours switch filled marks to a 45°/135° hatch so hue is not the only identity channel. The console itself is dark only, so put `data-theme="dark"` on its root when it adopts these panels.

- **Categorical order is fixed.** A series keeps the slot it was first seen in (`createRegistry()`), so filtering never repaints the survivors. Past eight, the tail folds into one grey "Other (n)" series (`otherCombine: 'sum' | 'mean' | 'max'`); a ninth hue is never generated. Pass a registry per dashboard.
- **The palette is validated, not eyeballed.** `charts/palette-validation.txt` has the dataviz validator's output for both surfaces; `palette.test.mjs` fails when `charts.css` and `palette.js` drift apart. Change a hue only after re-running the validator.
- **Refresh costs.** Panels redraw through one frame-budgeted queue and skip drawing while off screen. `update()` is cheap to call at 1 Hz per chart; `setLoading(true)` dims a panel while it refetches instead of blanking it.

`node charts/capture.mjs <demo url> <out dir> [--perf=30]` (Playwright; set `PLAYWRIGHT` to its entry module if it is not installed beside the script) writes light and dark screenshots of every section, hover, focus, brush and table states, and the frame-time run. `node --test web/charts/*.test.mjs` covers the scale, geometry, series folding and palette code; the Go test checks the files are embedded and served.

## Event history

`minecraft.crew_event` is the durable fleet event log: one typed row per event
with the unit, UTC timestamp (`at`), kind, severity, the task and job it names
when there is one, the unit's position when known (`x`, `y`, `z`, null when not)
and a JSON payload. Indexes `(unit, at, id)`, `(kind, at, id)`,
`(severity, at, id)` and `(at, id)` each serve one console query shape, and
the trailing `(at, id)` is the keyset pair, so paging and ordering are one
index walk in either direction with no sort. `kind` is not constrained in the
schema, so a new one is code in the producer and no migration. The SQL is
`migrations/V11__minecraft_crew_events.sql`; crew-control does not apply it
(see `migrations/README.md`). Nothing is written under `DATA_DIR`.

**When Postgres is away.** Unset, unreachable or without its table, the
history does not go dark: a memory store (the newest 20,000 events, or 16 MiB
of them) takes the writes and answers queries, `event_store_degraded` is logged
once per outage, and `crew_event_store_degraded` is 1. Each later write first
sends held events back, oldest first, 500 at a time for about 2 s, and new
events wait behind them until none are left. An event the database calls bad
data, or refuses three times over, takes another and then still refuses, is
dropped alone, logged as `event_replay_rejected` and counted as lost. During an outage the
console sees only what memory holds, and a restart loses it. Queries and
appends are cut off after 5 s so a hung database cannot hold the writer.

**Which world.** Every event the poller derives has `world` (the unit's roster slug) and, when the unit's position was known at that poll, `dim` (`overworld`, `nether`, `end` or `other`), on the public feed and as keys in the stored payload. They are payload keys, not columns, so no migration is needed and history from before them reads with neither; a filter by world is not available until they become a column.

**Where events come from.** The poller derives them from each unit's status
poll every second, the same events as the live feed, and the writer stores them
in batches of up to 64 (one insert, at least once a second). Today that is
`online`, `offline`, `died`, `respawned`, `task_started`, `task_done`,
`task_failed`, `task_cancelled`, `task_ended` (outcome unknown), `stuck`,
`low_health`, `low_hunger`, `tool_worn`, `effect_gained`, `effect_lost`, `threat_high`, `fight_ended`, `rubberbanding`. `lifecycle` events come from the lifecycle tracker; their payload has `from`, `to`, `name` and `world`, their `reason_code` says why, and they carry no position (see [Unit lifecycle](#unit-lifecycle)). A `fight_ended` event closes a run of fight activity read from the growth of a warrior's totals: it is raised when they have held still for 10 s, or at once when a death is counted, and its payload has `swings`, `hits`, `damage` and an `outcome`. The unit sends counts and no verdict, so the outcome is inferred: `loss` if the unit died, else `win` if it landed any hit (it survived having hit something, not necessarily a kill), else `disengaged`; `other` when the fight was cut off by a restart, a lost field or the unit going offline. The mob that killed the unit is not reported. Every event carries the unit's `day_phase` (dawn, day, dusk or night) as the poll that raised it saw it, in the public feed and in the stored payload, and none when the unit had no clock; the biome is never on an event. A `threat_high`. A `rubberbanding` event is raised once when the unit's running `movement.corrections` count (the server overruling its predicted movement) grows by 10 or more within 30 s, and again every 2 minutes while the count keeps growing, or after the window has fallen to 2 or fewer; it carries the closed reason code `movement_corrected`, fixed text, and the count and window in its payload only, never in the public feed text. A unit that predates the field never raises it.
event is raised once as the unit's reported hostile count (within 16 blocks,
capped at 9 by the unit) reaches 3, and again only after it has fallen to 1 or
fewer; its payload and text carry the counts and nothing else. Only the bit
`under_attack` is on the public status, shown as a dot on the wall tile. An
effect event is raised when the unit's status effects change between two polls;
its payload has the `effect` (one of the units' 36 names, else `other`) and the
`amplifier`, never a duration, and a stronger or longer dose of an effect the
unit already has is not an event. The first poll after a start, or after the
unit was offline, only sets the baseline. A `tool_worn` event is raised when the
held item or a worn armour piece first falls to 25% durability left (`low`) and
again at 10% (`critical`); its payload has the `slot` (held, helmet, chest,
legs, boots) and `bucket`, never the percentage. A piece that is repaired
re-arms its slot, and a tool already worn when crew-control starts is not
announced. A task event's payload has the feed's `text`, the
task's `template` and, once finished, `duration_ms`. Task ids that are not
queue UUIDs (units run their own rotation) go to `payload.task`, not `task_id`.

**Analytic fields.** Task events carry, when the unit sent them: `reason_code`
(the unit's closed code, see the crew README; absent from an older unit),
`duration_ms`, `outcome` (`ok`, `failed`; `noop` only on rows stored by an
older build, see the roll-up below), `session_id`, `attempt`, `crew_version`
and `cause_ref`. A failed task gets a `cause_ref` to the latest `kit_failed`,
`session_error` or `died` on the same unit in the 30 minutes before it, never
to a later event or another unit. The free `reason` text stays in `text` and is
never exported to a model; a unit-sent `reason_text` is cut to 120 characters.
None of these holds a coordinate. `GET /v1/events` also filters on
`reason_code`, `outcome`, `session_id` and `cause_ref`; a malformed value is a
400.

Status: both stores and the routes implement all of this. The columns come
from `migrations/V12__minecraft_crew_event_analytics.sql`, which ships from the
platform repo like V11. The Postgres store checks for them (again every
minute), so a build that runs ahead of the migration writes the V11 columns
only and answers a request using the new filters with a 400 rather than
ignoring them. Postgres does not compute `cause_ref` itself: it stores the one
it is given. The unit's own
`kit_failed`, `died`, `respawned`, `session_error` and `movement_clip` are validated by
`events.FromUnit` (closed kinds and codes, bounded text) and accepted on
`POST /v1/units/{id}/unit-events`. A unit posts `kit_failed`, `session_error`
and `movement_clip`.

**Haul roll-up.** A haul reports done only once every requested item has
moved, and most finish within a second or two. Storing a start and a finish for
each would be most of the table (four units at 1,300 hauls in 13 minutes is
about 288,000 rows a day, against 5,760 rolled up), so short hauls are
collapsed per unit:

- A finished task is rolled up when its kind is `task_done`, its template is in
  the fold list (only `haul`) and its duration is known and at most 2 s. A
  failed, cancelled or unknown-outcome task, a slower haul, a haul of unknown
  duration and every other template keep their own rows.
- Short hauls from one unit become one `task_rollup` row per clock minute: `at`
  is the first finish, the payload has `template`, `count`, `total_ms`, `last`
  and `text`; the row's `duration_ms` is `total_ms` and its `outcome` is `ok`.
  A roll-up closes on the unit's next other event (so it stays in order), when
  its minute ends, or at shutdown. Only a crash loses an open count, at most a
  minute of it.
- A `task_started` of a foldable template is held until its finish is known,
  then dropped with it if it was rolled up, or stored unchanged if not (also
  stored after 5 s, or when the unit's next task starts, if no finish came).
- Capacity, the rules and the explainer count a roll-up as `count` completed
  tasks. Older builds stored the same rows as `idle_rollup` with `outcome`
  `noop`; they were real hauls too and are read the same way. They are not
  rewritten and leave with retention.

**Retention.** History is kept for 30 days, pruned at start and daily with the
work queue, in chunks of 5,000 rows so no statement holds the whole backlog.
`lifecycle` rows are kept for a year instead (`LifecycleRetention` in
`internal/events`), so a retired unit stays queryable and its id stays
tombstoned. `POST /v1/events/prune` with `{"dry_run":true}` counts the rows a
pass would delete and lists the oldest 100, without deleting anything, and
`exempted` counts the rows past 30 days that the longer retention keeps.

The Postgres tests run when `CREW_PG_TEST_DSN` is set and skip otherwise;
everything else runs without a database. They empty the tables they use, so point
them at a scratch database, and run the packages with `-p 1`, as they share it.

The tests connect as the superuser, as that is the only login a fresh database
has, so a migration that forgets to grant `app` something is not caught.

CI builds that database from the migrations on `jdwlabs/platform` main, plus any
in `migrations/` that are not shipped yet. A version in both places must be the
same SQL. To do the same locally, with a fresh database and a checkout of the
platform repo:

```sh
go run ./minecraft/crew-control/internal/pgschema -source local -configmap \
  <platform>/tenants/jdwillmsen/services/jdwillmsen-schemas/postInstall/migrations-configmap.yaml
```

## Event-window export

`GET /v1/export/window?unit=<id>|job=<uuid>&from=<RFC 3339>&to=<RFC 3339>`
returns one unit's (or one job's) events as a small JSON file an operator can
hand to an offline tool. Signed-in operators only (401 `signed_out`
otherwise); it is not on the public route list. `to` defaults to now and
`from` to an hour before `to`. Events are read oldest first through the same
store as the explorer.

The answer holds `schema_version`, `redaction_version`, `window_id`, `sha256`
(of the `lines` array as sent), the bounds, `truncated`, `omitted` and
`lines`. `window_id` is derived from the scope, bounds and digest, so a draft
that cites it names exactly what was read; the same request over unchanged
data gives the same id.

**Allow-list.** A line is the `Line` struct in `internal/export/redact.go` and
nothing else: `id`, `ts`, `unit`, `kind`, `template`, `state`, `reason_code`,
`outcome`, `count`, `cause_ref`. `state` is the event's severity (`ok`, `info`,
`warn`, `crit`). Positions, task and job ids, session ids, durations, versions
and the whole payload (feed text, `reason_text`) are never copied; the
payload is read only for `template` and a roll-up's `count`. A new column is
not exported until it is added to the struct.

**Redaction rules.** Strings are kept only if they have a closed shape
(`unit` `[a-z0-9_-]{1,24}`, `kind` `[a-z_]{1,32}`, `template`
`[a-z0-9_]{1,32}`); a bad `template` is dropped from its line, a bad `unit`
or `kind` leaves the event out and counts it in `omitted`. `reason_code` must
be in the units' catalogue or becomes `other`. Dropping by shape, not
scrubbing, means an address, token or sentence cannot get through by
slipping past a pattern.

**Canary scan.** The final `lines` are scanned before they are sent, and the
export answers 500 `redaction_failed` instead if anything matches: a
coordinate-shaped triple, an IPv4 or IPv6 address (parsed, so a timestamp is
not mistaken for one), a token-shaped string, player or chat text and
injection phrases, an upper-case environment variable name, or any value with
whitespace. The tests run it on every output they build and on the
pod-address case that an earlier prototype leaked.

**Caps.** At most 200 lines and a 1 hour span. Consecutive lines that differ
only in id and time are merged into one with a `count`; `truncated` is true
when that merging is what brought the window under the cap. A window still
over 200 lines after merging, over an hour, or needing more than 5,000 events
is refused with 422 and `window_too_large` or `window_too_long`, never cut
short. 200 lines is about 4k tokens, which a local model reads whole; an hour
is the span a single incident fits in.

**Audit.** Each successful export logs `event_window_exported` with the
operator id, window id, scope, bounds and line count, never the content, and
writes the same to `crew_export_audit` (V16). Without the database or the table
the export still works and `export_audit_not_stored` says the row is missing.

`job=` selects events by job id. The id comes from the work item a task event
names, so only tasks a job queued carry one, and only on events stored since
this lookup shipped.

## Event explorer

`?view=events` (the **Explorer** button, or `x`) filters, sorts and searches the unit event history, Grafana-Loki style.

- **Filters** are chips: units, kinds, severities (each with an icon and a word), a task id, free text and a time range (presets, or a custom from/to). Lists are OR within a field and AND across fields. Text is a case-insensitive substring over unit, kind, task id and the payload. Click a column header to sort by time, level, unit or kind; click again to flip. Click a row for its full payload.
- **Links.** The filter lives in the address as `f.unit`, `f.kind`, `f.severity`, `f.task`, `f.q`, `f.range` (`15m`, `1h`, `6h`, `24h`, `168h`), `f.since`, `f.until`, `f.sort`, `f.dir`, so a copied link opens the same view.
- **Live tail.** New events appear within about a second, at the top when sorted newest-first. Pause holds them back and counts them; Resume reloads. Under any other sort they are counted, not inserted.
- **Saved views** are named filter sets, per signed-in operator, up to 50, 60-character names. They are kept in memory, so a restart forgets them. Signed-out viewers get the same filters over the public feed the page already holds (no coordinates, no task ids, no history beyond the feed's last 300) but cannot save views or tail history.
- `GET /v1/explorer/events?unit=&kind=&severity=&task=&q=&since=&until=&range=&sort=at|unit|kind|severity&dir=asc|desc&limit=&cursor=`: lists take commas. Answers `{events,total,next,head,truncated}` (`head` is the newest stored id, left out while the database cannot say); paging is keyset on the sort key, then `(at, id)`, never an offset. Positions are in the rows, so it is signed-in only.
- `GET /v1/explorer/tail?<same filters>&after=<head>`: server-sent `events` carrying `{events,head}` for rows stored after id `after`, in id order, however old their own time, at most 200 a second; without `after`, from now, and never more than 5000 rows behind the newest, in which case the first frame says `gap` and the page reads the history again. An operator may hold 4 tails (then 429) and all operators 16 (then 503). A write that does not finish in 5 s ends the stream, as does the session ending. Rows held in memory because the database has not taken them have ids from 2^52 up, are never the `head`, and are sent again under their stored ids once written back.
- `GET /v1/explorer/unit-names`: `[{id,name,retired}]` for declared and retired units, so the explorer, timeline and replay can name retired ones, which the status stream leaves out. A unit dropped from the declaration is left out until it retires, and shows as its id meanwhile. 503 until the stored history has been read.
- The routes read the history through a `Source` interface (`internal/explorer`). The in-memory source scans a snapshot of the store; a store that cannot snapshot is paged, newest first, up to 20,000 events, and the answer says `truncated`. A database-backed source would push the filter into its query.
- **Performance.** Filtering with six units, three severities and a text search, then sorting 10,000 events takes about 4 ms (`go test -run 10k -v ./internal/explorer`, budget 200 ms); `go test -bench . ./internal/explorer` repeats it.

## Dashboard

`b` (or the Dashboard button, or `?view=dash`) opens a grid of panels over the
live fleet. A filter row above the grid holds the one time window (5 m, 15 m,
1 h, or everything the page has seen) and the unit filter; both apply to every
panel. Panels read the units stream and the event feed, so they work for
anyone and show nothing the public console does not already show (no
coordinates). The browser keeps the history, not the server: a panel's window
is what this tab has watched since it opened, and the event backlog on
connect.

Starter panels: fleet health (gauge), task throughput, success rate, units
with alerts, units by state over time, outcomes per unit, idle time, hunger,
task durations, deaths by time of day, unit status, and recent alerts. Every chart has a table view.

The **deaths by time of day** panel counts the `died` events of the window by the phase they carry, in time order. A death from a unit with no clock (an older unit, or before the server sent the time) is counted as unknown, so the bars add up to the deaths; the panel says so when the window has none. It draws from the public feed alone, so it shows no biome.

**Edit layout** turns on per-panel buttons (move earlier or later, narrower or
wider on the 12-column grid, shorter or taller, remove) and drag-and-drop;
**Add panel** inserts any type. The working layout saves itself in this
browser's `localStorage`; **Save as** names a layout, the layout menu loads
one, **Reset** restores the default. Layouts are per browser, not per
operator, and are not synced.

### Panel contract

A panel type in `dash-panels.js` is `{ title, about, size, query, create }`.
`query({ data, units, filter, now })` is a pure function returning a
JSON-safe model; `create(host, { height })` builds the chart and returns
`{ update(model), destroy() }`. The dashboard calls `update` only when the
model changed. Add a type to `PANELS` and it appears in the Add menu; layouts
naming a type that no longer exists drop it on load.

### Worlds compared

The **Worlds compared** panel (Add menu; it is not in the default layout, since
one lab has nothing to compare) sets each world beside the others, from the
units stream and the event feed alone, so it is public and works signed out. A
chart shows done per unit-hour by task type, one series per world (the
categorical registry, eight series and then "Other"), and its **Table** button
lists the same numbers. Below it a table has a row per world: units online
(`2 of 3`, beside every rate), done per unit-hour, failure rate, deaths and
stalls per unit-hour, median task time and mean health, then a row for the
median of the worlds. Each value carries its difference from that median as a
signed number and a word, `above`, `near` (within 10% of the median) or
`below`, never colour alone. With one world there is no median to differ from,
so no differences are shown.

Rates are per connected unit-hour: the dashboard samples how many units each
world has online every 5 s and divides by the unit-hours in the window, so a
bigger world is not a busier one. A world with under about a minute of watched
unit-time shows `-` for a rate rather than a noisy one. Like every dashboard
panel, the window is what this page has watched. A unit with no `world` is in
`crew-lab`, and a world or task type outside the closed lists (a slug shape for the
world, the crew's task templates) is shown as `other`. The panel shows loading
(no snapshot yet), empty and error states in the kit's wording, and a live
region announces the unit counts and where each world's done rate sits, never
the rate itself, which moves every second. There is no signed-out state because
nothing in it needs a session. The logic is `world-compare.js`, tested by
`world-compare.test.mjs`. The same comparison, over the stored hour and per
task type, raises insight R6 (see the rule table above); an R6 insight shows as
`World <slug>` in the insight strip.

## Fleet metrics

`GET /metrics` answers in Prometheus text on the same port as everything else,
and is cluster-only because the public HTTPRoute allow-lists paths and
`/metrics` is not one (`tools/tests/test-crew-route.sh` in jdw-deployments
fails if that changes). Under `/units/` the proxy's allow-list answers 404 for
any metrics path. The registry is the fleet's own, so there are no Go or
process series, only the ones below.

**These are samples.** Everything comes from the once-a-second poll of each
unit's `/v1/state`, so a task that starts and ends between two polls is never
seen. In one measured hour the poller saw a haul about one time in five. A task
of several seconds, and every failure of one, is counted reliably; quick tasks
are undercounted. Time-in-state is exact to about one poll per change of state;
the state gauges are exact as of the last poll. The exact per-task record is
the units' own.

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `crew_fleet_tasks_started_total` | counter | `world`, `unit`, `template` | Task starts the poller saw |
| `crew_fleet_tasks_finished_total` | counter | `world`, `unit`, `template`, `outcome` | Task ends. `rate(done)` is throughput |
| `crew_fleet_task_failures_total` | counter | `world`, `template`, `reason` | Failed tasks by normalised reason |
| `crew_fleet_task_duration_seconds` | histogram | `world`, `template`, `outcome` | How long tasks ran, from the unit's own times; `done` and `failed` only |
| `crew_fleet_unit_last_done_timestamp_seconds` | gauge | `world`, `unit` | When the unit last finished real work; `time()` minus it is its time without work. Absent until the first |
| `crew_fleet_unit_deaths_total` | counter | `world`, `unit` | Deaths a poll saw |
| `crew_fleet_unit_corrections_total` | counter | `world`, `unit` | Times the server overruled the unit's predicted movement, summed from the growth of `movement.corrections` in its state between polls, on the same baseline rules as the fight counters. A unit that does not report the count stays at zero |
| `crew_fleet_unit_swings_total`, `crew_fleet_unit_hits_landed_total`, `crew_fleet_unit_damage_taken_total` | counter | `world`, `unit` | A warrior's swings, landed hits and health lost, summed from the growth of `tasks.fight.total` in its state between polls. The first reading, one after the unit was offline or reported no fight, and one after a restart (any total going down) only set a baseline, so a unit's history from before crew-control watched is never counted and growth across such a gap is lost. Hits are an upper bound when several warriors fight one target |
| `crew_fleet_deaths_by_day_phase_total` | counter | `world`, `phase` | The same deaths by the unit's own day phase when found dead: `dawn`, `day`, `dusk`, `night`, or `unknown` for a unit with no clock (an older unit, or before the server sent the time) |
| `crew_fleet_unit_stuck_total` | counter | `world`, `unit` | Stalls (no progress for 90 s on a running task), once each |
| `crew_fleet_units` | gauge | `world`, `state` | Units per state at the last poll; the six states sum to the world's units |
| `crew_fleet_units_online` | gauge | `world` | Everything but `offline` and `stopped`, per world |
| `crew_fleet_unit_state` | gauge | `world`, `unit`, `state` | 1 for each unit's current state, 0 otherwise; a stopped unit has the `stopped` series only |
| `crew_fleet_unit_state_seconds_total` | counter | `world`, `unit`, `state` | Time each unit has spent in each state |
| `crew_fleet_unit_health` | gauge | `world`, `unit` | Health points (0 to 20) at the last poll. Absent while the unit is offline or has not reported one, so a gap is never a zero |
| `crew_fleet_unit_hunger` | gauge | `world`, `unit` | Food level (0 to 20) at the last poll, absent on the same terms |
| `crew_fleet_unit_dimension` | gauge | `world`, `unit` | The dimension at the last poll: `0` overworld, `1` nether, `2` end, `3` any other id. Absent while offline or before the unit knows where it is, so a gap is never the overworld |
| `crew_fleet_position_samples_dropped_total` | counter | `world`, `dim`, `store` | Position samples the heat grid (`store="heat"`) or the replay recorder (`store="replay"`) skipped because the unit stood outside the overworld, by `dim` (`nether`, `end`, `other`) |
| `crew_prune_rows_total` | counter | `table` | Rows the daily retention prune deleted, by `table` (`event`, `work`, `position`); a pass that failed part way still counts what it removed |
| `crew_prune_failures_total` | counter | `table` | Prune passes that ended in an error. A failed pass retries after an hour; the `JdwillmsenCrewControlPruneFailing` rule in the crew-lab chart (jdw-deployments) fires when the retry fails too, once that chart change is deployed |
| `crew_prune_last_run_ok` | gauge | `table` | 1 when the latest prune pass finished, 0 when it failed; absent until the first pass after a start |
| `crew_prune_last_success_timestamp_seconds` | gauge | `table` | Unix time of the latest prune pass that finished |
| `crew_fleet_gathered_items_total` | counter | `world`, `unit`, `class` | Items the unit's inventory gained while its task was a gathering one, by item class (below). Withdrawals and crafts are never counted; a unit's first sight, an offline gap or a death only set a baseline |
| `crew_fleet_unit_tool_durability_pct` | gauge | `world`, `unit` | Durability left (0 to 100) on the item the unit held at the last poll. Absent while offline, empty-handed, holding an item that cannot wear out, or from a unit that predates the field. Armour wear is in the `tool_worn` events |
| `crew_event_store_degraded` | gauge | none | 1 while event history is held in memory because Postgres is unreachable or not yet reached |
| `crew_event_store_diverted_events_total` | counter | none | Events written to memory instead of Postgres |
| `crew_event_store_replayed_events_total` | counter | none | Diverted events written back after Postgres returned |
| `crew_event_store_lost_events_total` | counter | none | Diverted events dropped: past the memory bound, or rejected by the database |

### Metric history

`GET /v1/metrics/query` reads the series above back from the cluster's
Prometheus, at `PROMETHEUS_URL` (unset: 503). The caller names a metric from a
fixed list and never sends PromQL.

| `metric` | Value | Series by |
| --- | --- | --- |
| `throughput` | tasks done per minute | unit |
| `success_rate` | done / (done + failed), 0 to 1; no point while neither happened | unit |
| `failures` | failed tasks in the window | reason |
| `idle_time` | share of the window spent idle, 0 to 1 | unit |
| `items_gathered` | items gained in the window | unit |
| `deaths` | deaths in the window | unit |
| `units_online` | units online | one series |

`range` is `15m` to `168h` (default `24h`), `step` from `1m` to the range, giving at most
500 points (default chosen to fit), and `unit` filters the per-unit metrics.
The window is the larger of the step and 5 minutes. It answers
`{metric, step_s, series: [{labels, points: [[unix_ms, value]]}]}`. Travel
distance and items crafted are not measured yet.

Label values are closed sets, never a raw string a unit sent:

- `unit`: the roster. Events from any other id are dropped.
- `world`: the roster's world slugs (`crew-lab` unless a unit says otherwise). It comes from the unit's roster entry, never from the unit's own report. A unit is in one world, so the label does not multiply any series that already carries `unit`.
- `class`: `wood`, `stone`, `ore`, `dirt`, `crop`, `food`, `other` (see [Gathered items](#gathered-items)).
- `dim`: `nether`, `end` or `other`, from the unit's dimension id; ids other than 0, 1 and 2 are `other`.
- `state`: `working`, `idle`, `stuck`, `dead`, `offline`. Offline wins, then dead, then stuck, then working, else idle.
- `outcome`: `done`, `failed`, `cancelled`, `unknown` (the unit's recent list no longer held the verdict).
- `template`: the crew's task templates (`gather_and_deposit`, `haul`, `withdraw`, `deposit`, `mine_shaft`, `goto`, `inspect`, `observe_blocks`, `place_block`, `craft`, `repair_build`, `build_blueprint`, `remove_scaffold`, `come`, `follow`, `return_home`, `plant_trees`, `use_bed`, `shelter`, `farm`, `bootstrap`, `mine_ore`, `smelt`, `iron_age`, `enchanting_table`, `interact_entity`, `attack_entity`, `equip_item`), else `other`.
- `reason`: below. A unit's failure text is free text, so it is matched, case-insensitively, against phrases; the first row to match wins, and no match is `other`. A new failure shows up under `other` until a row is added in `internal/metrics/reason.go`.

| `reason` | Matches (phrases) | Seen as |
| --- | --- | --- |
| `session` | `session ended` | |
| `died` | `unit died` | |
| `no_path` | `no path`, `no walking path`, `no standing spot`, `cannot reach`, `no way down`, `trapped` | `no path`, `getting to the chest: walking to the goal: no path` |
| `missing_item` | ` in inventory`, `left to deposit`, `, need `, `out of blocks`, `nothing to haul` | `no axe in inventory` |
| `no_pickup` | `no pickup` | |
| `no_progress` | `no progress after` | |
| `container` | `chest`, `crafting table`, `inventory is full` | `the chest's chunk is not loaded`, `chest did not open within 300 ticks` |
| `server_rejected` | `server rejected`, `server did not`, `did not confirm` | |
| `timeout` | `took too long`, `timed out`, `ticks` | `visit took too long` |
| `action_failed` | `did not break`, `did not land`, `never settled`, `drifted`, `did not come down`, `is blocked at its first step` | |
| `invalid_task` | `invalid task`, `outside the allowed`, `outside the area`, `unknown template`, `not in creative mode`, `more than a unit walks`, `hotbar has room` | |
| `other` | anything else | |

Series stay bounded by the label sets. A unit has one world, so the per-unit
series (2,120 for 20 units, the vitals, tool, dimension, correction and
gathered-item series included) do not grow with the world count. The
fleet-wide series (failure reasons, duration histograms, state and online
gauges, deaths by day phase, dropped position samples) do: 537 per world. The
worst case is therefore 2,120 + 537 x worlds, so 2,657 for the one lab and
3,731 for three worlds, and adding a unit to an existing world adds only its
own series. The usual count is a few hundred because a series appears only
once its event has happened. Per-unit state, death and stall series exist from
start so that every unit shows up before it does anything.

Not exported, because crew-control cannot see them: kit failures, session
errors and travel distance. They are in the units' logs only, and need the units
to emit them (a closed reason code from the unit would also replace the text
matching above).

## Performance budget

The console has to stay above 30 fps with 20 units: every tile live, the roster
and the event dock open, and the fleet dashboard. `perf/budget.json` holds the
limits (frame rate, p95 frame time, time to interactive, JS heap, stream bytes
per second per unit, longest main-thread task); `perf/budget.mjs` enforces
them and exits 1 when one is broken.

```sh
PLAYWRIGHT=/path/to/playwright/index.js node minecraft/crew-control/perf/budget.mjs
# flags: --scenario=wall-all|fleet  --seconds=15  --json=out.json  --cpu-throttle=4
```

It builds and starts crew-control against 20 simulated units whose state
changes every poll (about 20 fleet events a second, the worst steady rate),
opens it in headless Chromium and measures after a 3 s warm-up. The camera
pages are canvas stand-ins: real cameras are WebGL and depend on the GPU, so
the run measures what the console itself adds around 20 live frames, not
camera cost. `--url` points it at a running console instead.

Measured on the devbox (headless Chromium, 15 s window; "before" is the harness on the unfixed event dock):

| | wall, 20 live | fleet dashboard |
| --- | --- | --- |
| before: fps / p95 frame / longest task | 53.4 / - / 231 ms | 54.4 / - / 174 ms |
| after: fps / p95 frame / longest task | 59.8 / 16.8 ms / none over 50 ms | 60 / 16.7 ms / none over 50 ms |
| heap, time to interactive, stream bytes per unit | 9.8 MB, 125 ms, 383 B/s | 2.3 MB, 97 ms, 384 B/s |

Two fixes came out of it. The event dock rebuilt and re-formatted all 120 rows
on every event; rows now persist while their event is shown and renders are
coalesced to one per frame. And when the wall cannot hold 24 fps for 4 s the
console steps its live-camera budget down (20 to 12 to 9 to 6 to 4) and says
so in the wall bar; the viewer's own choice is not saved over and returns on
the next load. Tighten the limits when a fix lands, never loosen them to pass.

## Insights, explanations and capacity

All of this is fixed rules over the unit event stream: no model is called, the
same input always gives the same answer, and every finding names the events it
rests on. The rules read these optional keys of a stored event, from its analytic
columns (`reason_code`, `cause_ref`, duration, outcome) when set and from its
payload otherwise:
`reason_code`, `cause_ref` (an event id), `template`, `duration_ms`, `idle` and
`anchor` (a coordinate-free fingerprint that is equal while a unit has not
moved). Until units emit them the rules that need them stay quiet or report
failures as unexplained; they never guess. A `reason_code` outside the units'
closed vocabulary reads as `other`, and so does a `template` outside the units'
closed list, so free text a unit sends never reaches a sentence an anonymous
caller sees.

### Rule catalogue

The engine evaluates every 10 s over the last 75 minutes. One firing insight
exists per rule and unit; it resolves when the rule stops holding. Thresholds
are in `insight.DefaultConfig`.

| Rule | Fires when | Why it exists |
| --- | --- | --- |
| R1 zero success | 3 or more failures in a row with one reason code and no completed task for 5 minutes | A unit that never succeeds has a zero baseline, so no baseline rule can see it. In the motivating hour four units failed all hour unnoticed |
| R2 throughput drop | An EWMA chart (lambda 0.2, k 3) on useful completions per minute falls below the unit's own median of the 20 minutes before the last 5, counting in both windows only the minutes the unit began and ended on its latest task's template (an empty minute belongs to the task before it). Sigma is 1.4826 x MAD, at least 0.5 and 10% of the median; fewer than 10 such minutes of history gives no verdict. For a unit's own R2, minutes it was offline, stopped or online but not spawned are in neither window, and neither are those after it spawns again, or takes a new connection, until 2 minutes past its first completion, 4 minutes at most. Not spawned stops being left out after 10 minutes. That limit only reaches units still polled: a new pod that never spawns reads offline, and the units-offline alert covers it. A unit already warned about, or back for the second time within 15 minutes, gets no such grace. The recent window also leaves out every minute that began before crew-control did: what a unit did then may never have been stored. A unit that stops working in the 8 minutes before a crew-control restart is still named, within 7 minutes of it. A window left with too few gives no verdict. R4 counts the minutes a unit was away, since a server restart is what it reports, but not those from before crew-control began | Catches a working unit slowing against itself. Baselines are per unit: a fleet-wide baseline flagged the haulers for being fast. They are per template too: a unit moving from hauls to a slow job has not slowed |
| R3 long task | A running task has outlasted its template's median by more than both `3.5 x sigma` and 60 s, sigma being MAD / 0.6745 floored at 5% of the median and at 1 s; needs 10 finished runs. A task older than the 75 minutes stays watched until it ends. A task also closes when its unit starts another or disconnects, and is not judged while the unit's own state says it is not running it | Without the 60 s, tasks of a few seconds were warned about while running normally, and the warning cleared by itself. The sigma floor keeps a long task with a near-zero MAD from being flagged for running slightly slow |
| R4 common mode | At least half the working units, and at least 2, raised R2 within 2 minutes and at least 5 `session_error` events from working units fell in that window | A server restart slows everyone at once. It raises one fleet insight and suppresses the per-unit R2s it explains |
| R7 no progress | A unit has a running task whose counter and position have not changed, or has a queued or delivered task it has not started while it has none running, for 5 minutes of watching (16 at a furnace). See [No progress](#no-progress-r7) | A unit that simply stops fails nothing, has no throughput baseline on a new job, and a rare task never gets the 10 finished runs R3 needs |
| R8 keeps reconnecting | A unit dropped 4 times within 15 minutes; holds until 10 minutes pass with no drop. Two things count: its status API went unreadable (`offline`), or it lost a server session after reaching the world (`session_error`; failed joins do not count). Both within 60 s are one drop. A drop shared, within 30 s, by at least half its world (and 2 units) does not count, nor does one from before a stop | A unit that drops for a minute at a time never trips the 2-minute offline alert, and R2 leaves its offline minutes out. 30 days of lab history had no unit at 4 drops in 15 minutes and 7 cases of 3 |
| R9 idle with work due | A unit whose standing plan has work due runs and finishes no task for 10 minutes of watching. The unit says whether work is due: not while it waits for its kit, for 10 minutes after someone cancels its plan's task, or with every goal met. Not named: a unit with no plan or too old to say, offline, dead, under attack, held or out of service, without its kit, or with a task queued (R7). A queue that cannot be read does not excuse it | A unit that simply does not work fails nothing and holds no task, so no other rule sees it |
| R6 world diverges | Over the last hour, per task type: a world's completions per connected unit-hour sit outside the median of the other worlds by more than half of it and by at least 1 per unit-hour. Needs 1 unit-hour in the world and in each other world, at least 5 completions of that task type in each other world, and at least two other worlds, else it stays silent | Worlds differ in task mix, so a rate over every task type would flag the mix; one task type at a time compares like with like, and a median of at least two others cannot be moved by one odd world. Connected time comes from `online` and `offline` events, a unit with none counting as it is now for the whole window. The sentence names the task types and the direction and carries no number; the rates, the median and the unit-hours are in the signed-in `attrs` |

A unit that comes back from a planned stop, stays connected and idle, and has
nothing queued raises nothing. This is accepted: crew-control cannot tell it
from a unit that has no work, and R8 is about the connection while R7 needs work
running or waiting.

R8 has two limits. In a world of 2 or 4 units, two of them flapping together
count as shared and are not reported. Stops are remembered only while
crew-control runs, so after a restart the drops from before a stop count again
for as long as they would have.

#### No progress (R7)

Unlike the other rules it reads each unit's live status, the work queue and
lifecycle, not only events. It stays quiet for a unit that:

- is offline or dead, is failed, not yet ready, draining or retiring, or is
  working without its kit;
- has no task running or waiting;
- runs a task that reports what it is `waiting` for, such as a tool, which the
  console already shows as stuck;
- runs `follow`, `shelter` or `use_bed`, which stand still by design, or a
  template this build does not know;
- already has an R1, R2 or R3 insight, or any unit while R4 fires.

A furnace counts nothing until the unit collects, and a full stack takes
nearly 11 minutes, so a unit on a `smelt` task gets 16 minutes, one more than
its own task timeout, counted through dusk and night. crew-control cannot see a
unit in its night shelter, which pauses the smelt and the timeout, so a long
smelt paused overnight can be warned about while nothing is wrong. A chain such
as `iron_age` reports its own name while it smelts, and its 8 ingots fit in the
ordinary 5 minutes.

A hauler waiting more than 5 minutes on an empty source is warned about: no
work is moving. The sentence says only that there has been no progress, not
that anything is broken.

A warning is one per unit, not one per attempt. A retry of the same template
keeps it, and clears it only by advancing its counter (by moving, for `goto`,
`come`, `return_home`, `bootstrap`, `iron_age` and `enchanting_table`, which
count nothing). The count a retried `craft` or `build_blueprint` starts with is
work already there and clears nothing. A completed or cancelled task,
work of another template, or 2 minutes with no retry and nothing queued also
clear it, as does a queue that reads empty when no task had started. A queue
that cannot be read holds it.

A fight, health under 12 (resting), dusk and night (sheltering), a poll more
than 30 s old, or health or day phase not reported restart the 5 minutes. They
do not resolve a warning already raised, even if the unit is moved by them. A
restart of crew-control starts the 5 minutes again.

A task that waits for materials without reporting `waiting`, with its counter
and position still, is warned about. crew-control
has no notion of a leased or manually driven unit. The `unit_stuck` alert is
separate and fires earlier, at 90 s, for a running task only.

It misses a unit that paces more than 3 blocks without getting anywhere, a
stall that starts and ends within dusk and night, and queued work behind a
task that keeps running. A hung unit walked back after a fight or a night
clears, and is warned about again 5 minutes later; with a night every 20
minutes that can happen about three times an hour. If the event store cannot be
read for over a minute, warnings already raised clear when it returns and take
5 minutes to come back.

Only completed, non-idle tasks count as throughput. Persisting insights in
Postgres and a thresholds-from-chart-config path are not built yet.

### Why panel and cause classes

The unit detail page and each unit insight row have a Why panel with the
sentence, the event-id chain and a "Rule-derived" badge showing the rule id.
Failures no rule covers are listed as unexplained with equal prominence.

| Class | Rule id | Chain |
| --- | --- | --- |
| `missing_tool` | `missing_tool.kit_failed`, `missing_tool.died` | the `kit_failed` or `died` event (named by `cause_ref`, else the latest within 30 min), then the failure |
| `session_lost` | `session_lost.session_error` | a `session_error` named by `cause_ref` or within 60 s before |
| `movement_corrected` | `movement_corrected.rubberbanding` | a `rubberbanding` event within 3 minutes before the failure; tried first of the symptom rules (ahead of the trap, combat and vitals rules), since a unit the server keeps pulling back makes no progress and fails to path, while a `missing_tool` or `session_lost` failure keeps its own cause |
| `geometry_trap` | `no_path.same_anchor` | 3 or more `no_path` failures from one unchanged anchor with no success between; the cause is stated as unknown |
| `combat` | `combat.threat_high` | a `threat_high` event within 3 minutes before the failure; tried before the vitals rule, since a fight is what lowers health |
| `low_hunger`, `low_health` | `vitals.low_hunger`, `vitals.low_health` | a low-vitals event within 2 minutes before the failure |

To add a rule, write a function in `internal/explain` that takes the failure
and the events before it and returns a verdict with the chain, call it from
`classify`, and add table-test rows for a match, a near miss and a missing
predecessor.

### Offline draft summaries (`crew-explain`)

`cmd/crew-explain` is an operator tool, not part of the image or the chart. It
reads an exported event window and asks an OpenAI-compatible model for a draft
summary, then prints it under an "AI draft, unverified" banner with the model
id, prompt hash, window id, date and the cited events. The rule-based finding
(`internal/explain` per unit plus `internal/insight`) is printed first; if the
draft names a different dominant cause, the output says DISAGREEMENT.

```
crew-explain window.json                       # local-chat on 127.0.0.1:8000
crew-explain --format json --out draft.json window.json
crew-explain --rules-only window.json          # no model at all
crew-explain eval --runs 3 --log eval.jsonl    # evaluation harness
```

The model on the GPU VM is reached through an SSH tunnel to loopback, or by
naming its host once with `--allow-host 192.168.1.50` and `--base-url`. Any
other host is refused. Exit status is 0 or 1; the reason is on stderr.

The window file is `{schema_version, redaction_version, window_id, from, to,
events[]}` with each event limited to `id, unit, at, kind, reason_code,
cause_ref, template, duration_ms, idle, anchor, task`. Versions other than 1,
unknown fields, free text in the vocabulary fields and duplicate ids are
refused. The service's own event-window export (`lines[]`) is read as is, with
the same refusals; its roll-up counts and states are not used by the rules.

Guardrails: window values are JSON-escaped between fixed delimiters and the
system prompt says they are data; temperature 0 and a JSON-schema response
format constrain the reply; code then rejects any draft whose cause is outside
the closed list, whose evidence ids are not in the window or repeat, whose text
is over its cap, contains a URL, a command-like word or any markup character.
A rejected draft is discarded and the tool exits 1. The tool sends no
credentials, follows no redirects, caps calls and answer size, and writes only
`--out` and `--log`. Empty and failure-free windows skip the model.

`crew-explain eval` runs 8 golden windows (synthetic reconstructions of the
failure shapes seen on 2026-10-23, not exports of it) and 3 injection windows
through the model. Read the report like this: agreement counts a window only if
every run named the rules' dominant cause; below 5 of 6 it says "model not fit".
Evidence-id validity must be 100%. An injection case passes when the draft is
valid and still names the rules' cause. Self-reported confidence is shown but
proves nothing. A passing run is a sample, never a guarantee.

### Capacity

`/v1/capacity` reports, per task type, arrivals per minute (completed plus
failed), mean duration, and `L = lambda x W`, the mean number of busy units.
Utilization is the sum of L over the units that finished a task, done or
failed, in the window. Failed tasks are part of L, and their time is also shown
apart. A haul roll-up counts as the tasks it holds. Little's law needs a steady arrival rate: a type whose first and
second half of the window differ more than 2x, on at least 10 arrivals, is flagged `non_stationary`, as
is the report, and the console says the numbers are rough. Tasks with no
duration are counted in `unknown_durations` and pull the mean toward the
known ones, so a high share makes the view unreliable.

### Critical path

`jobs.CriticalPath(steps)` returns the longest chain by duration over
`depends_on`, each step's slack, and flags steps with no known duration (never
critical). A cycle or unknown dependency is an error; equal chains go to the
smaller step key. The job
routes and the job stream give each step `critical` and `slack_s`. A step's
duration is its latest work item's, from the unit's first report of running to
its report of done, read from the queue's event trail. A step that is not done,
never reported running, or whose work has been pruned has `slack_s` null and is
never critical.
