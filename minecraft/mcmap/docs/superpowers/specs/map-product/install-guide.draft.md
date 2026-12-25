# Standalone map: install guide (draft)

Runs a Bedrock Dedicated Server with a live web map beside it, from
[compose.draft.yaml](compose.draft.yaml). No account for the map itself, and
no game account for the server or the map.

Tried once from empty volumes on a private Linux test server, with no player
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
2. In the same folder, create `.env`. Set `SERVER_ADDRESS` to the IPv4
   address your players connect to (your LAN address, or your public one), and
   set `EULA=TRUE` only if you accept the EULA.

   ```sh
   (umask 077; cat > .env <<EOF
   EULA=TRUE
   SERVER_ADDRESS=192.168.1.10
   CONSOLE_PASSWORD=$(openssl rand -hex 24)
   BRIDGE_TOKEN=$(openssl rand -hex 32)
   EOF
   )
   ```

3. Start it. A new world needs all three commands: the map's script pack can
   only be added to a world that exists, and the server reads it as it starts.

   ```sh
   docker compose up -d --wait bds   # creates the world
   docker compose stop bds
   docker compose up -d              # adds the pack and starts everything
   ```

   The last one takes a little over a minute, because the server waits for its
   port to be free.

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
one that holds `level.dat`. Do this instead of step 3, on empty volumes:

```sh
docker compose run --rm --no-deps -T -v "/path/to/your/world:/import:ro" prepare-volumes \
  sh -c 'mkdir -p /world/worlds && cp -r /import /world/worlds/world && chown -R 1000:1000 /world'
docker compose up -d
```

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
docker compose run --rm --no-deps -T prepare-volumes \
  tar -C / -czf - world data history > map-backup.tar.gz
docker compose up -d
```

This holds the world, the map's data and its history. Keep `compose.yaml` and
`.env` with it.

To restore, onto empty volumes:

```sh
docker compose down -v            # deletes the world and map that are there now
docker compose run --rm --no-deps -T prepare-volumes tar -C / -xzf - < map-backup.tar.gz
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

  A plain `docker compose up -d` puts the pack back. To keep the server without
  the map, also delete the `install-pack`, `bridge` and `map` services from
  `compose.yaml`, and the `depends_on` of `bds`.
- **Delete everything, the world included:** `docker compose down -v`.

## Known limits

- **No player has joined this setup.** The server answered its signalling port
  through Docker, but a game client connecting over the UDP range is untested.
  Internet players also need both ports forwarded on your router.
- **The server does not appear in the game's LAN list**, because discovery does
  not cross Docker's network. Add it by address.
- **No login.** Anyone who can open the page sees every base. Publishing it
  needs HTTPS and a sign-in that this file does not set up.
- **The map is drawn by the service's own renderer**, with simpler colours and
  shading. The default renderer cannot be installed on a new system at present:
  its download no longer matches the version the map was verified against.
- **Only terrain the server has saved is drawn**, so patches can be missing.
- **Not tried:** a large world, several players, a host reboot, running for
  days, or a host that is not x86-64.
- **Art.** Mob, block and item pictures and names come from Mojang and are
  fetched at run time. `ICONS_ENABLED: "false"` on `map` turns that off.
- **Licence.** The map and bridge are published under
  [PolyForm Noncommercial 1.0.0](../../../../../../LICENSE.md). Commercial use
  is not covered.
- Anyone with access to Docker on the host can read the tokens in `.env`.
