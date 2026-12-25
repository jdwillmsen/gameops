#!/usr/bin/env python3
"""Builds, triggers and tests the Colosseum mechanisms through a server console.

usage: run.py <target> [options] build|on|off|intro|test|remove|clean [name...]

<target> is a Docker container or k8s:<namespace>/<pod>. The crew lab and the
proving grounds are the only pods accepted, and the lab only with
--confirm-lab. test restarts the server, so it is refused on the crew lab.

build and remove fill each mechanism's box with air, so they refuse a box
holding other blocks unless --overwrite is given. Ticking areas are removed on
the way out. clean removes those a killed run left, but it cannot tell them from
a live run's, so it lists them and stops unless --any-run is given.
"""

import argparse
import re
import signal
import subprocess
import sys
import time
from datetime import datetime, timedelta, timezone

import mechanisms

LAB = "k8s:jdwillmsen-prd/jdwillmsen-crew-lab-prd-minecraft-bedrock-0"
PROVING = "k8s:jdwillmsen-prd/jdwillmsen-proving-grounds-prd-minecraft-bedrock-0"
# every ticking area this makes starts with this, and clean removes no other
AREA = "mech-"
BLOCK_AT = re.compile(r"block at (-?\d+),(-?\d+),(-?\d+)(?!\d)")
UNLOADED = "outside of the world"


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
            if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*", target):
                sys.exit(f"run.py: refusing {target}: not a container name")
            self.exec = ["docker", "exec", target]
            self.log = ["docker", "logs", target]
            self.since = "--since="
        self.target = target
        self.areas = set()

    def send(self, line):
        subprocess.run(self.exec + ["send-command", *line.split(" ")], check=True, capture_output=True)

    def logs(self, since):
        stamp = since.strftime("%Y-%m-%dT%H:%M:%SZ")
        done = subprocess.run(self.log + [self.since + stamp], check=True, capture_output=True)
        return (done.stdout + done.stderr).decode("utf-8", "replace")

    def ask(self, line, *needles, tries=20):
        """Sends a command and returns the first new log line holding a needle."""
        start = datetime.now(timezone.utc) - timedelta(seconds=1)
        skip = len(self.logs(start).splitlines())
        self.send(line)
        for _ in range(tries):
            time.sleep(0.25)
            for reply in self.logs(start).splitlines()[skip:]:
                if any(n in reply for n in needles):
                    return reply
        return None

    def read(self, state, tries=20):
        """Asks for every cell at once and maps each to the server's reply.

        Gives up once tries polls in a row have brought nothing new."""
        start = datetime.now(timezone.utc) - timedelta(seconds=1)
        skip = len(self.logs(start).splitlines())
        for (x, y, z), block in state.items():
            self.send(f"testforblock {x} {y} {z} {block}")
        replies, idle = {}, 0
        while idle < tries:
            time.sleep(0.25)
            had = len(replies)
            for line in self.logs(start).splitlines()[skip:]:
                found = BLOCK_AT.search(line)
                cell = found and tuple(int(v) for v in found.groups())
                if cell in state:
                    replies[cell] = line.split("] ", 1)[-1].strip()
            if len(replies) == len(state):
                return replies
            idle = 0 if len(replies) > had else idle + 1
        missing = [c for c in state if c not in replies]
        raise RuntimeError(f"no answer for testforblock at {missing[:5]}")

    def is_block(self, cell, block):
        return self.read({cell: block})[cell].startswith("Successfully")

    def players(self):
        reply = self.ask("list", "players online")
        found = reply and re.search(r"There are (\d+)/", reply)
        if not found:
            raise RuntimeError("cannot read who is online")
        return int(found[1])

    def add_area(self, name, corners):
        self.areas.add(name)
        # a removal's reply can arrive late, so only answers to an add count
        reply = self.ask(f"tickingarea add {corners} {name}",
                         "Added ticking area", "already exists", "cannot be created", "Cannot add")
        if reply is None or "Added ticking area" not in reply:
            if reply is not None:
                self.areas.discard(name)
            raise RuntimeError(f"ticking area {name} was not added: {reply} (after a killed run, use clean --any-run)")

    def remove_area(self, name):
        self.send(f"tickingarea remove {name}")
        self.areas.discard(name)

    def release(self):
        """Removes every ticking area this run still holds."""
        for name in sorted(self.areas):
            try:
                self.remove_area(name)
            except (OSError, subprocess.CalledProcessError):
                print(f"run.py: could not remove ticking area {name}; run clean --any-run", file=sys.stderr)

    def clean(self, any_run):
        """Removes the mech- ticking areas of every run, one still going included:
        a killed run cannot be told from a live one, so it takes any_run."""
        start = datetime.now(timezone.utc) - timedelta(seconds=1)
        skip = len(self.logs(start).splitlines())
        self.send("tickingarea list all-dimensions")
        for _ in range(20):
            time.sleep(0.5)
            fresh = self.logs(start).splitlines()[skip:]
            text = "\n".join(fresh)
            if "ticking areas in use" in text or "No ticking areas exist" in text:
                break
        else:
            raise RuntimeError("cannot read the ticking area list")
        names = re.findall(rf"- ({AREA}[\w-]+):", text)
        if names and not any_run:
            raise RuntimeError(f"{', '.join(names)} may belong to a run still going; "
                               "pass --any-run to remove them")
        for name in names:
            self.remove_area(name)
        print(f"clean: removed {len(names)} ticking areas{': ' if names else ''}{', '.join(names)}")


def run_steps(server, steps, origin):
    for commands, wait in steps:
        for step in commands:
            server.send(mechanisms.command(step, origin))
        time.sleep(wait)


def shifted(state, origin):
    return {tuple(a + b for a, b in zip(origin, c)): block for c, block in state.items()}


def wrong(server, state, origin, grace=4.0):
    """The cells that are still not as expected once the grace period is over."""
    pending = shifted(state, origin)
    deadline = time.monotonic() + grace
    while True:
        replies = server.read(pending)
        misses = {c: (b, replies[c]) for c, b in pending.items() if not replies[c].startswith("Successfully")}
        if not misses or time.monotonic() > deadline:
            return misses
        pending = {c: b for c, (b, _) in misses.items()}
        time.sleep(0.5)


def corners(origin, m):
    (x0, y0, z0), (x1, _, z1) = m.lo, m.hi
    return [(origin[0] + x, origin[1] + y0, origin[2] + z) for x in (x0, x1) for z in (z0, z1)]


def load(server, origin, m):
    (x0, _, z0), (x1, _, z1) = m.lo, m.hi
    server.add_area(AREA + m.name, f"{origin[0] + x0} 0 {origin[2] + z0} {origin[0] + x1} 0 {origin[2] + z1}")
    wait_loaded(server, origin, m, True)


def unload(server, m):
    server.remove_area(AREA + m.name)


def wait_loaded(server, origin, m, loaded, timeout=120):
    """Waits until the server says so for every corner. Silence proves neither."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        for x, y, z in corners(origin, m):
            here = f"at {x},{y},{z}"
            reply = server.ask(f"testforblock {x} {y} {z} air", here, UNLOADED)
            if reply is None or (here if loaded else UNLOADED) not in reply:
                break
        else:
            return
        time.sleep(1)
    raise RuntimeError(f"{m.name}: chunks did not {'load' if loaded else 'unload'} in {timeout}s")


def foreign(server, origin, m):
    """Blocks in the mechanism's box that are neither air nor part of it."""
    (x0, y0, z0), (x1, y1, z1) = m.lo, m.hi
    box = [(x, y, z) for x in range(x0, x1 + 1) for y in range(y0, y1 + 1) for z in range(z0, z1 + 1)]
    allowed = {c: sorted(names - {"air"}) for c, names in shifted(m.allowed(), origin).items()}
    world = list(shifted(dict.fromkeys(box, "air"), origin))
    there = {}
    for i in range(0, len(world), 100):
        for cell, reply in server.read(dict.fromkeys(world[i:i + 100], "air")).items():
            if not reply.startswith("Successfully"):
                there[cell] = reply
    pending = {c: list(allowed.get(c, ())) for c in there}
    while any(pending.values()):
        asked = {c: names.pop() for c, names in pending.items() if names}
        for cell, reply in server.read(asked).items():
            if reply.startswith("Successfully"):
                del pending[cell]
    return {c: re.sub(r".* is (.*) \(expected.*", r"\1", there[c]) for c in sorted(pending)}


def require_clear(server, origin, m, overwrite):
    """Stops before a fill with air takes something that is not the mechanism."""
    if overwrite:
        return
    found = foreign(server, origin, m)
    if found:
        listed = "".join(f"\n  {c}: {what}" for c, what in list(found.items())[:20])
        raise RuntimeError(f"{m.name}: {len(found)} blocks in its box are not its own; "
                           f"pass --overwrite to clear them anyway{listed}")


def require_built(server, origin, m):
    if wrong(server, m.marks(), origin, 0):
        raise RuntimeError(f"{m.name}: not built at {origin}; nothing written")


def build(server, origin, m, overwrite=False):
    load(server, origin, m)
    require_clear(server, origin, m, overwrite)
    for line in mechanisms.build_commands(m, origin):
        server.send(line)
    time.sleep(1)
    run_steps(server, m.power, origin)
    time.sleep(1)


def toggle(server, origin, m, word, label):
    """Runs one direction, checking the level it passes on the way."""
    steps, state = (m.on, m.on_state) if word == "on" else (m.off, m.off_state)
    failures, done = [], 0
    if word in m.midway:
        index, level = m.midway[word]
        done = index + 1
        run_steps(server, steps[:done], origin)
        failures += [f"{label} {word} midway: {c} wanted {b}: {r}"
                     for c, (b, r) in wrong(server, level, origin).items()]
    run_steps(server, steps[done:], origin)
    # the timed door is only open for a few seconds, so it is read at once
    grace = 1.0 if (m.name, word) == ("timed-door", "on") else 4.0
    failures += [f"{label} {word}: {c} wanted {b}: {r}"
                 for c, (b, r) in wrong(server, state, origin, grace).items()]
    return failures


def cycle(server, origin, m, count, label):
    """Toggles the mechanism count times and returns the failures seen."""
    failures = []
    for n in range(1, count + 1):
        for word in ("on", "off"):
            failures += toggle(server, origin, m, word, f"{label} cycle {n}")
        if failures:
            break
    return failures


def extras(server, origin, m):
    failures = []
    for label, pairs in m.extras:
        for steps, state in pairs:
            run_steps(server, steps, origin)
            failures += [f"{label}: {c} wanted {b}: {r}" for c, (b, r) in wrong(server, state, origin).items()]
    return failures


def reload(server, origin, m):
    unload(server, m)
    wait_loaded(server, origin, m, False)
    load(server, origin, m)


def restart(server, timeout=240):
    """Restarts an empty server and waits for its log to say it started again."""
    online = server.players()
    if online:
        raise RuntimeError(f"{online} players online; not restarting")
    mark = datetime.now(timezone.utc) - timedelta(seconds=1)
    if server.target.startswith("k8s:"):
        server.send("stop")
    else:
        subprocess.run(["docker", "restart", server.target], check=True, capture_output=True)
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        time.sleep(3)
        try:
            if "Server started" in server.logs(mark) and server.players() == 0:
                return
        except (subprocess.CalledProcessError, RuntimeError):
            pass
    raise RuntimeError("the log shows no new start; check the server")


def test(server, origin, name, count, overwrite):
    m = mechanisms.ALL[name]()
    build(server, origin, m, overwrite)
    results = {}
    results["built"] = [f"built: {c} {b}: {r}" for c, (b, r) in wrong(server, m.off_state, origin).items()]
    if not wrong(server, m.on_state, origin, 0):
        results["built"].append("built: the triggered state already reads as true, so the check proves nothing")
    results["toggles"] = cycle(server, origin, m, count, "toggles")
    if m.extras:
        results["extras"] = extras(server, origin, m)

    # Reload and restart with the mechanism left in the state it holds: the one
    # that has to survive is the one a player walks away from.
    held = ["off"]
    if name != "timed-door":
        held.append("on")
    for what in ("reload", "restart"):
        failures = []
        for word in held:
            if word == "on":
                failures += toggle(server, origin, m, "on", f"before {what}")
            if what == "reload":
                reload(server, origin, m)
            else:
                restart(server)
                wait_loaded(server, origin, m, True)
            time.sleep(2)
            state = m.on_state if word == "on" else m.off_state
            failures += [f"{what} held {word}: {c} {b}: {r}"
                         for c, (b, r) in wrong(server, state, origin).items()]
            if word == "on":
                failures += toggle(server, origin, m, "off", f"after {what}")
        failures += cycle(server, origin, m, 3, f"after {what}")
        results[what] = failures
    left = foreign(server, origin, m)
    results["own-blocks"] = [f"{c}: {what} would block remove" for c, what in left.items()]
    unload(server, m)
    return results


def reset(server, at, parts):
    """Puts everything the intro moves back to where it starts from."""
    def reads(name, state):
        return not wrong(server, state, at[name], 0)

    run_steps(server, parts["gate"].on, at["gate"])          # open, so it can shut
    dais, lights, arm = parts["dais"], parts["lights"], parts["arm"]
    # lowering a dais that is already down would still make it hop
    if not reads("dais", dais.off_state):
        run_steps(server, dais.off, at["dais"])
    # any change to the watched block flips the bulbs, and either of these two
    # commands is a change unless the block is already what it writes
    for steps in (lights.off, lights.on):
        if reads("lights", lights.off_state):
            break
        run_steps(server, steps, at["lights"])
    run_steps(server, arm.off, at["arm"])
    for name, state in (("gate", parts["gate"].on_state), ("dais", dais.off_state),
                        ("lights", lights.off_state), ("arm", arm.off_state)):
        if wrong(server, state, at[name]):
            raise RuntimeError(f"{name} would not reset; see what is disturbing it, or: build {name}")


def stand_down(server, at, parts):
    """Shuts the gate and disarms the trip after an intro that will not run,
    and says how everything it moves was left."""
    def read(name, **states):
        for word, state in states.items():
            if not wrong(server, state, at[name], 0):
                return f"{name} {word}"
        return f"{name} part way"

    gate, dais, lights, arm = (parts[n] for n in ("gate", "dais", "lights", "arm"))
    try:
        run_steps(server, gate.off, at["gate"])
        run_steps(server, arm.disarm, at["arm"])
        return ", ".join((read("gate", shut=gate.off_state, open=gate.on_state),
                          read("dais", down=dais.off_state, raised=dais.on_state),
                          read("lights", unlit=lights.off_state, lit=lights.on_state),
                          read("arm", disarmed=arm.on_state, armed=arm.off_state)))
    except (OSError, RuntimeError, subprocess.CalledProcessError):
        return "state unknown, the server stopped answering"


def intro(server, origin, timeout=600):
    """The boss entrance: wait for the trip, shut the gate, wipe the lights,
    raise the dais in two strokes."""
    at = {n: (origin[0] + mechanisms.offset(n), origin[1], origin[2]) for n in mechanisms.ALL}
    parts = {n: f() for n, f in mechanisms.ALL.items()}
    for n in ("gate", "lights", "dais", "arm"):
        load(server, at[n], parts[n])
        require_built(server, at[n], parts[n])
    try:
        reset(server, at, parts)
        print("armed: waiting for the sculk sensor", flush=True)
        ax, ay, az = at["arm"]
        deadline = time.monotonic() + timeout
        while not server.is_block((ax + 4, ay + 1, az), "redstone_block"):
            if time.monotonic() > deadline:
                raise RuntimeError(f"nothing tripped the sensor in {timeout}s")
            time.sleep(1)
    except BaseException:
        print(f"run.py: intro stopped, left with: {stand_down(server, at, parts)}", file=sys.stderr)
        raise
    dx, dy, dz = at["dais"]
    run_steps(server, parts["gate"].off, at["gate"])
    server.send(f"playsound mob.wither.spawn @a {dx} {dy + 4} {dz} 1 0.6")
    # the lamps answer a change, and the reset may have left either block there
    lx, ly, lz = at["lights"]
    lamps = parts["lights"]
    steps = lamps.on if server.is_block((lx - 1, ly + 1, lz), mechanisms.WALL) else lamps.off
    run_steps(server, steps, at["lights"])
    for commands, wait in parts["dais"].on:
        run_steps(server, [(commands, wait)], at["dais"])
        server.send(f"particle minecraft:huge_explosion_emitter {dx} {dy + 6} {dz}")
        server.send(f"playsound random.anvil_land @a {dx} {dy + 4} {dz} 1 0.5")
    server.send(f"summon lightning_bolt {dx + 8} {dy + 1} {dz}")
    server.send("title @a title The challenger rises")


def act(server, args):
    origin = tuple(args.at)
    if args.action == "clean":
        server.clean(args.any_run)
        return 0
    if args.action == "intro":
        intro(server, origin)
        return 0
    if args.action == "test":
        online = server.players()
        if online:
            raise RuntimeError(f"{online} players online; test restarts the server")
    failed = False
    for name in args.names or list(mechanisms.ALL):
        here = (origin[0] + mechanisms.offset(name), origin[1], origin[2])
        m = mechanisms.ALL[name]()
        if args.action == "test":
            start = time.monotonic()
            results = test(server, here, name, args.cycles, args.overwrite)
            verdict = " ".join(f"{k}={'FAIL' if v else 'pass'}" for k, v in results.items())
            print(f"{name}: {verdict} ({args.cycles} cycles, {time.monotonic() - start:.0f}s)", flush=True)
            for failures in results.values():
                failed |= bool(failures)
                for line in failures[:8]:
                    print(f"  {line}", flush=True)
            continue
        if args.action == "build":
            build(server, here, m, args.overwrite)
        else:
            load(server, here, m)
            if args.action == "remove":
                require_clear(server, here, m, args.overwrite)
                server.send(mechanisms.build_commands(m, here)[0])
            else:
                require_built(server, here, m)
                run_steps(server, getattr(m, args.action), here)
        unload(server, m)
    return 1 if failed else 0


def stop(signum, _):
    raise SystemExit(128 + signum)


def main():
    p = argparse.ArgumentParser()
    p.add_argument("target")
    p.add_argument("--at", nargs=3, type=int, default=(2000, 100, 2000), metavar=("X", "Y", "Z"))
    p.add_argument("--cycles", type=int, default=20)
    p.add_argument("--confirm-lab", action="store_true", help="needed for any action on the crew lab")
    p.add_argument("--overwrite", action="store_true", help="let build, remove and test clear other blocks")
    p.add_argument("--any-run", action="store_true",
                   help="let clean remove ticking areas that another run may still be using")
    p.add_argument("action", choices=("build", "on", "off", "intro", "test", "remove", "clean"))
    p.add_argument("names", nargs="*")
    args = p.parse_args()
    unknown = [n for n in args.names if n not in mechanisms.ALL]
    if unknown:
        p.error(f"unknown mechanism {unknown[0]}; one of {', '.join(mechanisms.ALL)}")
    server = Server(args.target)
    if args.target == LAB and not args.confirm_lab:
        sys.exit("run.py: refusing the crew lab without --confirm-lab")
    if args.action == "test" and args.target == LAB:
        sys.exit("run.py: test restarts the server; run it on a private server or the proving grounds")
    for signum in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(signum, stop)
    try:
        sys.exit(act(server, args))
    except RuntimeError as failure:
        sys.exit(f"run.py: {failure}")
    finally:
        for signum in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            signal.signal(signum, signal.SIG_IGN)
        server.release()


if __name__ == "__main__":
    main()
