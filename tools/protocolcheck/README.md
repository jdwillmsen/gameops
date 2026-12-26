# Protocol drift

A server that tracks Mojang's `LATEST` upgrades itself on restart, so the
protocol number it speaks moves without anyone deciding it should. Bedrock
point releases regularly bump that number without changing a single packet —
and the server still hard-kicks any client announcing the older one
(`play_status: failed_client`, before login even starts).

## What the clients do

Before each session the agent and crew ping the server and announce whatever
protocol number the pong advertises, while still speaking the packet schema
they were built against (`minecraft/agent/pkg/mcproto`). A substitution is
logged as `protocol_spoofed`.

On a release that genuinely changes the schema, this trades a clean pre-login
kick for a parse failure mid-join — the same reconnect loop either way, with
the cause named in the log rather than inferred.

Over NetherNet there is no unconnected ping; the client does `GET /v1/join` on the
signaling URL instead, which reports the same protocol number and version.

A ping failure is not fatal: the client falls back to its compiled-in number,
which is what it would have used anyway. The ping is bounded at 5 seconds, so
a server that is mid-restart costs one timeout rather than a hung connect.

## Keeping the compiled-in version current

This tool answers the related question out of band — whether the
version this binary speaks still matches production, and whether a gophertunnel
release exists that would close the gap.

The `jdw-deployments` version-check CronJob can dispatch it, being the only
thing with a network path to the LAN-only server. That CronJob is switched off
(`versionCheck.enabled: false` in the FWB chart), so the check runs only when
someone dispatches `protocol-check.yml` by hand.

Announcing the server's number keeps the fleet connectable through a
number-only bump; it does nothing for a real schema change. Upgrading
gophertunnel is the actual fix, and the check, when run, says when one is due.

## Incidents

| Date | Release | Detail |
|---|---|---|
| 2026-08 | 1.26.45 | Shipped as protocol 2169 over unchanged packets. Every bot went offline at once and stayed down until the client library caught up days later. The ping-and-announce behaviour above was the response. |
| 2026-09 | — | gophertunnel v1.62.0 bumped the compiled-in schema to protocol 2193. |
