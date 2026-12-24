#!/usr/bin/env python3
"""Stages the wildlife animals in front of a person who is recording their own client.

Every step is announced on screen and written to timeline.jsonl, so cut.py can
split the recording afterwards. Lab and proving grounds only.
"""
import argparse
import json
import shlex
import subprocess
import sys
import time
from datetime import datetime
from pathlib import Path

RELEASES = {"lab": "jdwillmsen-crew-lab-prd", "pg": "jdwillmsen-proving-grounds-prd"}
NAMESPACE = "jdwillmsen-prd"
ANIMALS = ("tiger", "cheetah", "lion", "black_leopard", "brown_bear", "hyena")
TAG = "gameops_evidence"
# Marks the frame cut.py is aligned on, so it has to stand out in the video.
SYNC_TEXT = "SYNC"
COUNTDOWN_S = 3


def steps(animal: str, player: str) -> list:
    """(caption, commands, seconds to hold) for one animal, at the player's position."""
    mine = f"@e[type=gameops:{animal},tag={TAG}]"
    at = f'execute at "{player}" run'
    name = animal.replace("_", " ")
    return [
        (f"{name}: wild", [f"{at} summon gameops:{animal} ^ ^ ^5", f"{at} tag @e[type=gameops:{animal},r=8] add {TAG}"], 8),
        (f"{name}: tamed", [f'execute as "{player}" at "{player}" run scriptevent gameops:tame'], 6),
        (f"{name}: sitting", [f"event entity {mine} gameops:on_sit"], 8),
        (f"{name}: standing, walk a few steps", [f"event entity {mine} gameops:on_stand"], 12),
        (f"{name}: attack", [f"{at} summon zombie ^ ^ ^7", f'damage "{player}" 1 entity_attack entity @e[type=zombie,c=1]'], 12),
    ]


def cleanup(player: str) -> list:
    # Tagged animals only: a pet the lab already had is left alone.
    return [f"kill @e[tag={TAG}]", f'execute at "{player}" run kill @e[type=zombie,r=24]']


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
                for command in cleanup(self.player):
                    self.send(command)
        self.say("Done, stop recording")
        self.event("", "done", "done")


def console(world: str, override: str):
    """A function that sends one console command."""
    if override:
        prefix = shlex.split(override)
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
    ap.add_argument("--world", choices=sorted(RELEASES), default="lab")
    ap.add_argument("--only", help="comma-separated animals; default all six")
    ap.add_argument("--out", help="run directory; default ~/evidence/wildlife/<time>-session")
    ap.add_argument("--console", help="command that takes one console command as its last argument "
                                      "(for a local preview); replaces kubectl")
    ap.add_argument("--dry-run", action="store_true", help="print the commands and touch nothing")
    args = ap.parse_args(argv)
    animals = args.only.split(",") if args.only else list(ANIMALS)
    unknown = [a for a in animals if a not in ANIMALS]
    if unknown:
        ap.error(f"unknown animal: {', '.join(unknown)}; choose from {', '.join(ANIMALS)}")
    if not args.player.replace(" ", "").replace("_", "").isalnum():
        ap.error("player name may hold letters, digits, spaces and underscores")
    out = Path(args.out or Path.home() / "evidence/wildlife" / f"{datetime.now():%Y%m%d-%H%M%S}-session")
    out.mkdir(parents=True, exist_ok=True)
    send = (lambda c: print(c)) if args.dry_run else console(args.world, args.console)
    with open(out / "timeline.jsonl", "w") as timeline:
        session = Session(send, timeline, args.player, sleep=(lambda _: None) if args.dry_run else time.sleep)
        try:
            session.run(animals)
        except (RuntimeError, subprocess.TimeoutExpired) as e:
            print(f"error: {e}")
            return 1
        except KeyboardInterrupt:
            print("error: interrupted")
            return 130
    print(f"timeline: {out / 'timeline.jsonl'}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
