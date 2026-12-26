# jdwillmsen/minecraft-crew-raknet

[`minecraft-crew`](https://hub.docker.com/r/jdwillmsen/minecraft-crew) built
from the same source for a Bedrock **1.26.60** server (protocol 2225).

Bedrock 1.26.71 dropped the RakNet transport, which is the only one a unit
without a Microsoft account can use, so a server that runs offline units stays
on 1.26.60. `minecraft-crew` speaks the newer protocol and cannot join it.

## Pull

```bash
docker pull ghcr.io/jdwillmsen/minecraft-crew-raknet:<version>
```

## Tags

`<version>` and `sha-<commit>`; there is no `latest`. Versions count on their
own and do not line up with `minecraft-crew`'s: compare the
`org.opencontainers.image.revision` labels.

## Configuration

The same as `minecraft-crew`.

## How it is built

`pins` in this directory lists the only versions that differ from the repo's
`go.mod`; `go.sh` lays them over it for every build and test. To work on it:

```bash
minecraft/crew/raknet/go.sh test ./minecraft/crew/...
```

`go.sh` also builds `go-raknet` from a patched copy, and refuses any version
other than the one the patches were written for:

- `go-raknet-wrap.patch`: the library numbers packets with 24 bits and stops
  working when a counter starts again at zero, about 42 hours into a busy
  connection.
- `go-raknet-split.patch`: the library keeps a resent fragment of a large
  message it already delivered. When the server gives that split ID to a new
  message, hours later, the message never completes, nothing after it is
  delivered and the unit's memory grows until it is killed. A stale fragment
  can also corrupt the new message, or raise "split index out of range", which a
  zero `raknet.Dialer{}` never logs.

`testdata/` is copied into the library to test both. Delete a patch and its test
once a released `go-raknet` handles the case.

If a dependency bump needs a newer library than a pin allows, CI fails here.
Pin that dependency back too, or delete this directory once no server is left
on 1.26.60.
