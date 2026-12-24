#!/usr/bin/env python3
"""Stages the wildlife animals in front of a person who is recording their own client.

Every step is announced on screen and written to timeline.jsonl, so cut.py can
split the recording afterwards. Lab and proving grounds only.
"""
import argparse
import io
import json
import subprocess
import sys
import time
from datetime import datetime
from pathlib import Path

RELEASES = {"lab": "jdwillmsen-crew-lab-prd", "pg": "jdwillmsen-proving-grounds-prd"}
NAMESPACE = "jdwillmsen-prd"
ANIMALS = ("tiger", "cheetah", "lion", "black_leopard", "brown_bear", "hyena")
TAG = "gameops_evidence"
# Held only across one summon, to tell what was already there from the new mob.
PRESENT = "gameops_present"
LAB_PREVIEW = Path(__file__).resolve().parents[1] / "lab-preview"
# Marks the frame cut.py is aligned on, so it has to stand out in the video.
SYNC_TEXT = "SYNC"
COUNTDOWN_S = 3


def summon(entity: str, distance: int, player: str) -> list:
    """Summons one mob ahead of the player and tags that mob alone."""
    at = f'execute at "{player}" run'
    return [
        f"tag @e[type={entity}] add {PRESENT}",
        f"{at} summon {entity} ^ ^ ^{distance}",
        f"{at} tag @e[type={entity},tag=!{PRESENT},r=12] add {TAG}",
        f"tag @e[type={entity}] remove {PRESENT}",
    ]


def steps(animal: str, player: str) -> list:
    """(caption, commands, seconds to hold) for one animal, at the player's position."""
    mine = f"@e[type=gameops:{animal},tag={TAG}]"
    at = f'execute at "{player}" run'
    name = animal.replace("_", " ")
    return [
        (f"{name}: wild", summon(f"gameops:{animal}", 5, player), 8),
        (f"{name}: tamed", [f'execute as "{player}" at "{player}" run scriptevent gameops:tame'], 6),
        (f"{name}: sitting", [f"event entity {mine} gameops:on_sit"], 8),
        (f"{name}: standing, walk a few steps", [f"event entity {mine} gameops:on_stand"], 12),
        (f"{name}: attack",
         [*summon("zombie", 7, player), f'{at} damage "{player}" 1 entity_attack entity @e[type=zombie,tag={TAG},c=1]'], 12),
    ]


def cleanup() -> list:
    # Tagged mobs only: anything that was already there is left alone.
    return [f"kill @e[tag={TAG}]"]


class Session:
    def __init__(self, send, timeline, player: str, sleep=time.sleep, clock=time.monotonic):
        self.send, self.timeline, self.player = send, timeline, player
        self.sleep, self.clock = sleep, clock
        self.origin = None

    def event(self, scenario: str, event: str, text: str):
        line = {"t_ms": int((self.clock() - self.origin) * 1000), "source": "session", "scenario": scenario,
                "event": event, "text": text}
        self.timeline.write(json.dumps(line) + "\n")
        self.timeline.flush()

    def title(self, text: str):
        self.send(f'title "{self.player}" actionbar {text}')

    def say(self, text: str):
        self.send(f'title "{self.player}" title {text}')

    def run(self, animals):
        self.say("Start recording")
        for left in range(COUNTDOWN_S, 0, -1):
            self.title(str(left))
            self.sleep(1)
        self.origin = self.clock()
        self.say(SYNC_TEXT)
        self.event("", "sync", SYNC_TEXT)
        self.sleep(2)
        self.send("time set day")
        self.send("weather clear")
        for animal in animals:
            try:
                for caption, commands, hold in steps(animal, self.player):
                    self.title(caption)
                    self.event(animal, "step", caption)
                    for command in commands:
                        self.send(command)
                    # An actionbar fades after a few seconds, so it is repeated while the step lasts.
                    for _ in range(hold // 2):
                        self.sleep(2)
                        self.title(caption)
                self.event(animal, "end", animal)
            finally:
                for command in cleanup():
                    self.send(command)
        self.say("Done, stop recording")
        self.event("", "done", "done")


def console(world: str):
    """A function that sends one console command to one of the allowed worlds."""
    if world == "preview":
        prefix = [str(LAB_PREVIEW), "cmd"]
    else:
        release = RELEASES[world]
        pod = f"{release}-minecraft-bedrock-0"
        prefix = ["kubectl", "-n", NAMESPACE, "exec", pod, "-c", f"{release}-minecraft-bedrock", "--", "send-command"]

    def send(command: str):
        r = subprocess.run([*prefix, command], capture_output=True, text=True, timeout=30)
        if r.returncode != 0:
            raise RuntimeError(f"console command failed: {command}: {r.stderr.strip()[:200]}")

    return send


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--player", required=True, help="the recording player's in-game name")
    ap.add_argument("--world", choices=[*sorted(RELEASES), "preview"], default="lab",
                    help="preview is the local tools/lab-preview server")
    ap.add_argument("--only", help="comma-separated animals; default all six")
    ap.add_argument("--out", help="run directory; default ~/evidence/wildlife/<time>-session")
    ap.add_argument("--dry-run", action="store_true", help="print the commands; send and write nothing")
    args = ap.parse_args(argv)
    animals = args.only.split(",") if args.only else list(ANIMALS)
    unknown = [a for a in animals if a not in ANIMALS]
    if unknown:
        ap.error(f"unknown animal: {', '.join(unknown)}; choose from {', '.join(ANIMALS)}")
    if not args.player.replace(" ", "").replace("_", "").isalnum():
        ap.error("player name may hold letters, digits, spaces and underscores")
    out = Path(args.out or Path.home() / "evidence/wildlife" / f"{datetime.now():%Y%m%d-%H%M%S}-session")
    path = out / "timeline.jsonl"
    if args.dry_run:
        send, timeline, sleep = print, io.StringIO(), lambda _: None
    else:
        out.mkdir(parents=True, exist_ok=True)
        try:
            timeline = open(path, "x")
        except FileExistsError:
            ap.error(f"{path} already exists; choose another --out")
        send, sleep = console(args.world), time.sleep
    with timeline:
        try:
            Session(send, timeline, args.player, sleep=sleep).run(animals)
        except (RuntimeError, OSError, subprocess.TimeoutExpired) as e:
            print(f"error: {e}")
            return 1
        except KeyboardInterrupt:
            print("error: interrupted")
            return 130
    if args.dry_run:
        return 0
    print(f"timeline: {path}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
