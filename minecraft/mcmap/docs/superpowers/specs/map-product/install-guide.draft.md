# Standalone map: install guide (draft)

Runs a Bedrock Dedicated Server with a live web map beside it, from
[compose.draft.yaml](compose.draft.yaml). No account for the map itself, and
no game account for the server or the map.

Tried from empty volumes on a private Linux test server, with no player
joined. Read [Known limits](#known-limits) before relying on it.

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
are there now.** The archive is read through first, so a wrong name or a cut
file stops before anything is deleted.

```sh
file=map-backup-YYYYMMDD-HHMMSS.tar.gz
tar -tzf "$file" > /dev/null &&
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
- **Delete everything, the world included:** `docker compose down -v`.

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
