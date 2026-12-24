# Crew mirror camera: spike findings

Question: can a real Bedrock client render a crew unit's view by joining a
gophertunnel proxy that replays the unit's server-to-client packets, with no
extra server account and no cheats?

This was a desk spike: the code and library were read, nothing was installed,
and no client was run. It builds on
[the real-client capture spike](../research/2026-11-01-real-client-capture-spike.md).

## Answer

**Not as specified.** The exit condition asks for a stable stream played
unattended, and there is nowhere to run the client unattended. The proxy half
looks possible but is unproven.

| | |
|---|---|
| Unattended client | Blocked. The capture spike found no Linux launcher build for 1.26.60 or later, no NetherNet join that works in it, and no GPU on the devbox for a Windows VM. Those findings date from 2026-10-31 and were not rechecked. |
| Proxy transport | Available in the library: gophertunnel v1.62.0 listens on NetherNet, and crew's own tests run an in-process server that way with anonymous clients allowed. Not tried with a retail client. |
| Client prediction fighting the replay | Untested. See below. |
| Frame rate, CPU, RAM, latency | Not measured: all need a running client. |

## Holding the client still

The old brief expected the client's own movement prediction to fight the
replayed position. The proxy is the client's server, so it has two tools that
need no cheats on the real world, both present in gophertunnel:

- `UpdateClientInputLocks` to lock the camera and movement input;
- `CameraInstruction` with a free camera preset, placed at the unit's eye each
  tick, which draws from that point wherever the client's player body is.

The second sidesteps prediction rather than fighting it. It would not show the
unit's hand or HUD exactly as the unit has them. Neither has been run.

## What it would take

1. A client that someone starts by hand (the owner's Windows PC), so the result
   could never be an unattended camera.
2. A proxy that replays a joining sequence (start game, resource packs, chunks
   already sent) to a late client; crew keeps no packet history today.
3. A LAN path from that PC to the proxy.

The capture spike's owner-assisted session already gives true-pixel video
with none of items 2 and 3, from the owner's own viewpoint.

The lab-only spectator camera, the fallback in the design, needs the same real
client and has the same blocker.

## Recommendation

Drop the mirror camera and keep the rendered camera as the unit's view. Use the
owner-assisted session when true pixels are wanted as evidence. Revisit only if
a Linux launcher joins a current NetherNet server, or a GPU host becomes
available for a Windows guest.

Decision owner: jdwillmsen. Follow-up tickets: none needed if dropped.
