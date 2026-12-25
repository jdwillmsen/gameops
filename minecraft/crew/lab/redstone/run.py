#!/usr/bin/env python3
"""Builds, triggers and tests the Colosseum mechanisms through a server console.

usage: run.py <target> [--at X Y Z] build|on|off|intro|test|remove [name...]

<target> is a Docker container or k8s:<namespace>/<pod>. The crew lab and the
proving grounds are the only pods accepted. test restarts the server, so it
is refused on the crew lab.
"""

import argparse
import subprocess
import sys
import time
from datetime import datetime, timedelta, timezone

import mechanisms

LAB = "k8s:jdwillmsen-prd/jdwillmsen-crew-lab-prd-minecraft-bedrock-0"
PROVING = "k8s:jdwillmsen-prd/jdwillmsen-proving-grounds-prd-minecraft-bedrock-0"


class Server:
    def __init__(self, target):
        if target.startswith("k8s:"):
            if target not in (LAB, PROVING):
                sys.exit(f"run.py: refusing {target}: only the crew lab and proving grounds")
            ns, pod = target[4:].split("/")
            self.exec = ["kubectl", "-n", ns, "exec", pod, "--"]
            self.log = ["kubectl", "-n", ns, "logs", pod]
            self.since = "--since-time="
        else:
            self.exec = ["docker", "exec", target]
            self.log = ["docker", "logs", target]
            self.since = "--since="
        self.target = target

    def send(self, line):
        subprocess.run(self.exec + ["send-command", *line.split(" ")], check=True, capture_output=True)

    def logs(self, since):
        stamp = since.strftime("%Y-%m-%dT%H:%M:%SZ")
        done = subprocess.run(self.log + [self.since + stamp], check=True, capture_output=True)
        return (done.stdout + done.stderr).decode("utf-8", "replace")

    def ask(self, line, *needles, tries=20):
        """Sends a command and returns the first new log line holding a needle."""
        start = datetime.now(timezone.utc) - timedelta(seconds=1)
        before = self.logs(start).splitlines()
        self.send(line)
        for _ in range(tries):
            time.sleep(0.25)
            now = self.logs(start).splitlines()
            fresh = now[len(before):]
            for reply in fresh:
                if any(n in reply for n in needles):
                    return reply
        return None

    def read(self, state, tries=20):
        """Asks for every cell at once and maps each to the server's reply."""
        start = datetime.now(timezone.utc) - timedelta(seconds=1)
        skip = len(self.logs(start).splitlines())
        for (x, y, z), block in state.items():
            self.send(f"testforblock {x} {y} {z} {block}")
        replies = {}
        for _ in range(tries):
            time.sleep(0.25)
            for line in self.logs(start).splitlines()[skip:]:
                for x, y, z in state:
                    if f"block at {x},{y},{z}" in line:
                        replies[x, y, z] = line.split("] ", 1)[-1].strip()
            if len(replies) == len(state):
                return replies
        missing = [c for c in state if c not in replies]
        raise RuntimeError(f"no answer for testforblock at {missing}")

    def is_block(self, cell, block):
        return self.read({cell: block})[cell].startswith("Successfully")


def run_steps(server, steps, origin):
    for commands, wait in steps:
        for step in commands:
            server.send(mechanisms.command(step, origin))
        time.sleep(wait)


def wrong(server, state, origin, grace=4.0):
    """The cells that are still not as expected once the grace period is over."""
    pending = {tuple(a + b for a, b in zip(origin, c)): block for c, block in state.items()}
    deadline = time.monotonic() + grace
    while True:
        replies = server.read(pending)
        misses = {c: (b, replies[c]) for c, b in pending.items() if not replies[c].startswith("Successfully")}
        if not misses or time.monotonic() > deadline:
            return misses
        pending = {c: b for c, (b, _) in misses.items()}
        time.sleep(0.5)


def area(origin, m):
    (x0, _, z0), (x1, _, z1) = m.lo, m.hi
    return f"{origin[0] + x0} 0 {origin[2] + z0} {origin[0] + x1} 0 {origin[2] + z1}"


def corners(origin, m):
    (x0, y0, z0), (x1, _, z1) = m.lo, m.hi
    return [(origin[0] + x, origin[1] + y0, origin[2] + z) for x in (x0, x1) for z in (z0, z1)]


def load(server, origin, m):
    server.send(f"tickingarea add {area(origin, m)} rs-{m.name}")
    wait_loaded(server, origin, m, True)


def wait_loaded(server, origin, m, loaded, timeout=120):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        states = []
        for x, y, z in corners(origin, m):
            reply = server.ask(f"testforblock {x} {y} {z} air", f"at {x},{y},{z}", "outside of the world")
            states.append(reply is not None and f"at {x},{y},{z}" in reply)
        if all(states) if loaded else not any(states):
            return
        time.sleep(1)
    raise RuntimeError(f"{m.name}: chunks did not {'load' if loaded else 'unload'} in {timeout}s")


def build(server, origin, m):
    load(server, origin, m)
    for line in mechanisms.build_commands(m, origin):
        server.send(line)
    time.sleep(1)
    run_steps(server, m.power, origin)
    time.sleep(1)


def cycle(server, origin, m, count, label):
    """Toggles the mechanism count times and returns the failures seen."""
    failures = []
    for n in range(1, count + 1):
        for word, steps, state in (("on", m.on, m.on_state), ("off", m.off, m.off_state)):
            run_steps(server, steps, origin)
            # the timed door is only open for a few seconds, so it is read at once
            misses = wrong(server, state, origin, 1.0 if (m.name, word) == ("timed-door", "on") else 4.0)
            for cell, (block, reply) in misses.items():
                failures.append(f"{label} cycle {n} {word}: {cell} wanted {block}: {reply}")
        if failures:
            break
    return failures


def reload(server, origin, m):
    server.send(f"tickingarea remove rs-{m.name}")
    wait_loaded(server, origin, m, False)
    load(server, origin, m)


def restart(server):
    if server.target.startswith("k8s:"):
        server.send("stop")
        time.sleep(20)
    else:
        subprocess.run(["docker", "restart", server.target], check=True, capture_output=True)
    deadline = time.monotonic() + 240
    while time.monotonic() < deadline:
        time.sleep(3)
        try:
            if server.ask("list", "players online", tries=8):
                return
        except subprocess.CalledProcessError:
            pass
    raise RuntimeError("server did not come back")


def test(server, origin, name, count):
    m = mechanisms.ALL[name]()
    build(server, origin, m)
    results = {}
    results["built"] = [f"built: {c} {b}: {r}" for c, (b, r) in wrong(server, m.off_state, origin).items()]
    if not wrong(server, m.on_state, origin, 0):
        results["built"].append("built: the triggered state already reads as true, so the check proves nothing")
    results["toggles"] = cycle(server, origin, m, count, "toggles")

    # Reload and restart with the mechanism left in the state it holds: the one
    # that has to survive is the one a player walks away from.
    held = [("off", m.off_state)]
    if name != "timed-door":
        held.append(("on", m.on_state))
    for what, action in (("reload", reload), ("restart", restart)):
        failures = []
        for word, state in held:
            run_steps(server, m.on if word == "on" else [], origin)
            if what == "reload":
                action(server, origin, m)
            else:
                action(server)
                wait_loaded(server, origin, m, True)
            time.sleep(2)
            failures += [f"{what} held {word}: {c} {b}: {r}"
                         for c, (b, r) in wrong(server, state, origin).items()]
            run_steps(server, m.off if word == "on" else [], origin)
        failures += cycle(server, origin, m, 3, f"after {what}")
        results[what] = failures
    server.send(f"tickingarea remove rs-{name}")
    return results


def intro(server, origin):
    """The boss entrance: wait for the trip, shut the gate, wipe the lights,
    raise the dais in two strokes."""
    at = {n: (origin[0] + mechanisms.offset(n), origin[1], origin[2]) for n in mechanisms.ALL}
    parts = {n: f() for n, f in mechanisms.ALL.items()}
    used = ("gate", "lights", "dais", "arm")
    for n in used:
        load(server, at[n], parts[n])
    ax, ay, az = at["arm"]
    print("waiting for the sculk sensor")
    while not server.is_block((ax + 4, ay + 1, az), "redstone_block"):
        time.sleep(1)
    dx, dy, dz = at["dais"]
    run_steps(server, parts["gate"].off, at["gate"])
    server.send(f"playsound mob.wither.spawn @a {dx} {dy + 4} {dz} 1 0.6")
    run_steps(server, parts["lights"].on, at["lights"])
    for commands, wait in parts["dais"].on:
        run_steps(server, [(commands, wait)], at["dais"])
        server.send(f"particle minecraft:huge_explosion_emitter {dx} {dy + 6} {dz}")
        server.send(f"playsound random.anvil_land @a {dx} {dy + 4} {dz} 1 0.5")
    server.send(f"summon lightning_bolt {dx + 8} {dy + 1} {dz}")
    server.send("title @a title The challenger rises")
    for n in used:
        server.send(f"tickingarea remove rs-{n}")


def main():
    p = argparse.ArgumentParser()
    p.add_argument("target")
    p.add_argument("--at", nargs=3, type=int, default=(2000, 100, 2000), metavar=("X", "Y", "Z"))
    p.add_argument("--cycles", type=int, default=20)
    p.add_argument("action", choices=("build", "on", "off", "intro", "test", "remove"))
    p.add_argument("names", nargs="*")
    args = p.parse_args()
    server = Server(args.target)
    if args.action == "test" and args.target == LAB:
        sys.exit("run.py: test restarts the server; run it on a private server or the proving grounds")
    names = args.names or list(mechanisms.ALL)
    origin = tuple(args.at)
    if args.action == "intro":
        intro(server, origin)
        return
    failed = False
    for name in names:
        here = (origin[0] + mechanisms.offset(name), origin[1], origin[2])
        m = mechanisms.ALL[name]()
        if args.action == "build":
            build(server, here, m)
            server.send(f"tickingarea remove rs-{name}")
        elif args.action == "remove":
            load(server, here, m)
            server.send(mechanisms.build_commands(m, here)[0])
            server.send(f"tickingarea remove rs-{name}")
        elif args.action in ("on", "off"):
            load(server, here, m)
            run_steps(server, getattr(m, args.action), here)
            server.send(f"tickingarea remove rs-{name}")
        else:
            start = time.monotonic()
            results = test(server, here, name, args.cycles)
            verdict = " ".join(f"{k}={'FAIL' if v else 'pass'}" for k, v in results.items())
            print(f"{name}: {verdict} ({args.cycles} cycles, {time.monotonic() - start:.0f}s)", flush=True)
            for failures in results.values():
                failed |= bool(failures)
                for line in failures[:8]:
                    print(f"  {line}", flush=True)
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
