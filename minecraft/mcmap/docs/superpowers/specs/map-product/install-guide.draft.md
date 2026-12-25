# Standalone map: install guide (draft)

Runs a Bedrock Dedicated Server with a live web map beside it, from
[compose.draft.yaml](compose.draft.yaml). No account for the map itself, and
no game account for the server or the map.

Tried from empty volumes on a private Linux test server, with no player
joined. Read [Known limits](#known-limits) before relying on it.

> **Every folder with this `compose.yaml` works on the same world.** The file
> fixes the project name, `bedrock-map`, so Docker uses the same containers and
> volumes from any folder on the host. The world then follows you when you move
> the folder or update from a new one. It also means that `docker compose down -v`
> or a restore in a spare folder **deletes your real world**. To try anything
> beside it, make a [second copy](#run-a-second-copy) with its own name first.

## What you need

- A Linux x86-64 host with Docker and the Compose plugin (tried with Docker
  29.7.2 and Compose 5.4.0).
- Disk: about 400 MB of images, and 350 MB of volumes for a new world. Both
  grow with the world and with the map's daily history.
- Memory: a nearly empty test world used about 350 MB in total while idle. A
  played world with players needs more; that was not measured.
- Outbound internet: the server downloads Bedrock from Mojang and signs in to
  Microsoft's services, and the map downloads mob pictures from Mojang's
  `bedrock-samples` repository.
- Inbound from your players: TCP 19132 and UDP 19140-19155.
- Acceptance of the [Minecraft EULA](https://www.minecraft.net/en-us/eula).

## Install

1. Make a folder, and copy `compose.draft.yaml` into it as `compose.yaml`.
2. In the same folder, create `.env`:

   ```sh
   (umask 077; cat > .env <<EOF
   EULA=
   SERVER_ADDRESS=
   CONSOLE_PASSWORD=$(openssl rand -hex 24)
   BRIDGE_TOKEN=$(openssl rand -hex 32)
   EOF
   )
   ```

   Then open it and fill in the two empty lines. Nothing starts until both are
   set.

   - `EULA=TRUE`, only once you have read the
     [Minecraft EULA](https://www.minecraft.net/en-us/eula) and accept it.
   - `SERVER_ADDRESS=` the IPv4 address your players connect to: your LAN
     address, such as `192.168.1.10`, or your public one.

3. Start it. A new world needs all three commands: the map's script pack can
   only be added to a world that exists, and the server reads it as it starts.

   ```sh
   docker compose up -d --wait bds   # creates the world
   docker compose stop bds
   docker compose up -d --wait       # adds the pack and starts everything
   ```

   The last one can take a minute or two, while the server waits for its port
   to be free. It returns once everything is healthy. Let it return before
   step 4: until the server has started, that command fails with
   `unable to find bedrock server process`. `docker compose ps bds` shows
   `healthy` when the server is ready.

4. Let yourself in. The server starts with an empty allowlist, which refuses
   everybody. The `-u` part is required; without it the command cannot find the
   server.

   ```sh
   docker compose exec -u 1000:1000 bds send-command "allowlist add YourGamertag"
   ```

5. In the game, add a server with your `SERVER_ADDRESS` and port 19132.

The map is at `http://127.0.0.1:8080` on the host. It has no login, so it is
bound to the host alone. From another computer, use a tunnel:
`ssh -L 8080:127.0.0.1:8080 you@host`.

## Check that it works

| Check | Good |
|---|---|
| `docker compose ps -a` | `bds`, `bridge` and `map` healthy, `server-net` up, `prepare-volumes` and `install-pack` exited with 0 |
| `docker compose logs install-pack` | ends with `pack installed` or `pack already installed`. `pack step skipped` means there was no world yet: repeat step 3 |
| `curl http://SERVER_ADDRESS:19132/v1/join`, from another computer | the server's name and version as JSON |
| The map page, bottom bar | `Live positions` a second or so old |

The map takes its first copy of the world about three minutes after the last
start command, and then every 15 minutes. To copy and draw now:

```sh
docker compose restart map
```

A new world draws as empty until somebody has been somewhere: the map shows
only terrain the server has saved. The daily history starts only once the
overworld, the Nether and the End have all been visited; until then the log
says `map history not kept`.

## Run a second copy

A second server on the same host needs its own name and its own ports. Set both
in its folder before you run any `docker compose` command there.

1. Do steps 1 and 2 of [Install](#install) in the new folder, then add this line
   to its `.env`:

   ```ini
   COMPOSE_PROJECT_NAME=bedrock-map-2
   ```

2. In its `compose.yaml`, change the ports. Under `server-net`:

   ```yaml
       ports:
         - "19232:19132/tcp"
         - "19240-19255:19240-19255/udp"
   ```

   Under `bds`, the same UDP range:

   ```yaml
         SERVER_UDP_PORTS: "${SERVER_ADDRESS:?set SERVER_ADDRESS to the IP address players connect to}:19240-19255:19240-19255"
   ```

   Under `map`:

   ```yaml
       ports:
         - "127.0.0.1:8081:8080"
   ```

3. Check the name before you start it:

   ```sh
   docker compose config | grep '^name:'     # must print: name: bedrock-map-2
   ```

Then carry on from step 3 of Install. Players add it with port 19232, and its map
is at `http://127.0.0.1:8081`. The line in `.env` covers every command run in
that folder, unless your shell exports a `COMPOSE_PROJECT_NAME` of its own, which
wins over it. `docker compose -p bedrock-map-2 ...` does the same for one command,
and forgetting it once on `down -v` deletes the first world.

## Bring a world you already have

Stop your old server first. Point the path below at the world's own folder, the
one that holds `level.dat`. Do this instead of step 3, then go on to step 4:

```sh
docker compose run --rm --no-deps -T -v "/path/to/your/world:/import:ro" prepare-volumes sh -c '
  [ -f /import/level.dat ] || { echo "no level.dat at that path: nothing copied"; exit 1; }
  [ -z "$(ls -A /world)" ] || { echo "the world volume is not empty: nothing copied"; exit 1; }
  mkdir -p /world/worlds && cp -r /import /world/worlds/world && chown -R 1000:1000 /world' &&
docker compose up -d --wait
```

It copies only into an empty volume. If you have started this setup before,
`docker compose down -v` empties it, **and deletes the world that is in it and
the map's history**: take a backup first.

One start is enough here, because the world already exists. Only the world
folder is copied: your old server's settings, allowlist, permissions and any
add-on packs stay behind. This was tried only with a world this setup had
made.

## Update

Take a backup first. Players are disconnected while the server restarts.

```sh
# edit the image tags in compose.yaml, then:
docker compose pull
docker compose up -d
docker compose stop bds
docker compose up -d
```

The last two load a new version of the script pack. The server image
downloads the newest Bedrock each time the server starts, so a restart can
change the game's version. To hold one, set the image's `VERSION` variable on
`bds` (not tried here).

After a server restart the bridge can take a minute to reconnect. It does so by
itself.

## Back up and restore

The server must be stopped, or the copy of the world can be broken.

```sh
docker compose stop
(umask 077; file="map-backup-$(date +%Y%m%d-%H%M%S).tar.gz"
 docker compose run --rm --no-deps -T prepare-volumes \
   tar -C / -czf - world data history > "$file.part" &&
   mv "$file.part" "$file" && echo "saved $file" ||
   { rm -f "$file.part"; echo "backup FAILED"; })
docker compose up -d
```

Each run that says `saved` leaves a new file that only you can read. It holds
the world, the map's history and its data, any login data included. Keep
`compose.yaml` and `.env` with it.

To restore one, name it in the first line. **This deletes the world and map that
are there now**, under this folder's project name: `bedrock-map`, whichever
folder you are in, unless its `.env` [names another](#run-a-second-copy). Before
anything is deleted, the archive is read through and must hold a world, so a
wrong name, a cut file or some other archive stops there.

```sh
file=map-backup-YYYYMMDD-HHMMSS.tar.gz
tar -tzf "$file" > /dev/null &&
  tar -tzf "$file" | grep '^world/worlds/' > /dev/null &&
  docker compose down -v &&
  docker compose run --rm --no-deps -T prepare-volumes tar -C / -xzf - < "$file" &&
  docker compose up -d
```

## Uninstall

- **Stop, keeping everything:** `docker compose down`.
- **Remove the script pack from the world:**

  ```sh
  docker compose stop bds
  docker compose run --rm --no-deps -T install-pack uninstall-pack
  docker compose up -d --no-deps bds
  ```

  A plain `docker compose up -d` puts the pack back.
- **Keep the server without the map:** remove the pack as above. Then, in
  `compose.yaml`, delete the `install-pack`, `bridge` and `map` services, and
  make the `depends_on` of `bds` read:

  ```yaml
      depends_on:
        prepare-volumes:
          condition: service_completed_successfully
  ```

  Then run:

  ```sh
  docker compose up -d --remove-orphans
  ```

  Without `--remove-orphans` the map and the bridge keep running, and the map,
  which has no login, stays open on port 8080.
- **Delete everything, the world included:** `docker compose down -v`. It
  deletes by project name, not by folder: run from a spare folder that has no
  name of its own, it deletes your real world. Check which one you are about to
  delete first:

  ```sh
  docker compose config | grep '^name:'
  ```

## Known limits

- **No player has joined this setup.** The server answered its signalling port
  through Docker, but a game client connecting over the UDP range is untested.
  Internet players also need both ports forwarded on your router.
- **The server does not appear in the game's LAN list**, because discovery does
  not cross Docker's network. Add it by address.
- **Anyone who can reach TCP 19132 can ask the server about itself.** It answers
  with its name, version, world name and player count, whether or not they are
  on the allowlist.
- **No login.** Anyone who can open the page sees every base. Publishing it
  needs HTTPS and a sign-in that this file does not set up.
- **The map is drawn by the service's own renderer**, with simpler colours and
  shading. The default renderer cannot be installed on a new system at present:
  its download no longer matches the version the map was verified against.
  `mcmap backfill`, which draws history from older copies of a world, is not
  available with the built-in renderer.
- **Only terrain the server has saved is drawn**, so patches can be missing.
- **Not tried:** a large world, several players, a host reboot, running for
  days, or a host that is not x86-64.
- **Art.** Mob, block and item pictures and names come from Mojang and are
  fetched at run time. `ICONS_ENABLED: "false"` on `map` turns that off.
- **Licence.** The map and bridge are published under
  [PolyForm Noncommercial 1.0.0](../../../../../../LICENSE.md). Commercial use
  is not covered.
- Anyone with access to Docker on the host can read the tokens in `.env`.
