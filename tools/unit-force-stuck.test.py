"""Run as: python3 -I tools/unit-force-stuck.test.py"""
import contextlib
import importlib.util
import os
import signal
import socket
import subprocess
import sys
import tempfile
import textwrap
import time
import unittest
from datetime import datetime, timezone
from importlib.machinery import SourceFileLoader
from pathlib import Path

TOOL = Path(__file__).with_name("unit-force-stuck")
loader = SourceFileLoader("stuck", str(TOOL))
stuck = importlib.util.module_from_spec(importlib.util.spec_from_loader("stuck", loader))
loader.exec_module(stuck)

AFTER = datetime(2026, 1, 1, 12, 0, 0, tzinfo=timezone.utc)


class Parsing(unittest.TestCase):
    def test_go_timestamps_with_nanoseconds_and_offsets(self):
        self.assertEqual(stuck.parse_time("2026-01-01T12:00:00.123456789Z").microsecond, 123456)
        self.assertEqual(stuck.parse_time("2026-01-01T07:00:00-05:00"), AFTER)
        with self.assertRaises(stuck.Failure):
            stuck.parse_time("yesterday")

    def test_sse_events(self):
        lines = ["event: units\n", "data: []\n", "\n", ": keepalive\n", "\n", "event: events\n", 'data: [1]\n', "\n"]
        self.assertEqual(list(stuck.sse_events(lines)), [("units", "[]"), ("events", "[1]")])

    def test_only_this_units_events_and_alerts_from_this_run_count(self):
        old = {"unit": "crew-04", "kind": "stuck", "at": "2026-01-01T11:00:00Z"}
        other = {"unit": "crew-05", "kind": "stuck", "at": "2026-01-01T12:01:00Z"}
        mine = {"unit": "crew-04", "kind": "stuck", "at": "2026-01-01T12:01:30Z"}
        self.assertIsNone(stuck.stuck_event([old, other], "crew-04", AFTER))
        self.assertEqual(stuck.stuck_event([old, other, mine], "crew-04", AFTER), mine)
        alert = {"id": "unit_stuck.crew-04", "state": "firing", "since": "2026-01-01T12:01:31Z"}
        self.assertEqual(stuck.stuck_alert({"alerts": [alert]}, "crew-04", AFTER), alert)
        for wrong in ({**alert, "state": "resolved"}, {**alert, "since": "2026-01-01T11:00:00Z"}):
            self.assertIsNone(stuck.stuck_alert({"alerts": [wrong]}, "crew-04", AFTER))

    def test_console_answers(self):
        self.assertEqual(stuck.gamerule_value("[INFO] dodaylightcycle = true", "dodaylightcycle"), "true")
        self.assertIsNone(stuck.gamerule_value("nothing", "dodaylightcycle"))
        self.assertEqual(stuck.daytime_value("[INFO] Daytime is 1000\n[INFO] Daytime is 2000"), 2000)

# Answers the kubectl calls the tool makes; port-forward serves the unit and crew-control.
FAKE_KUBECTL = """\
#!/usr/bin/env python3
import json, os, signal, sys, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
log = os.environ["FAKE_LOG"]
def note(line):
    with open(log, "a") as f:
        f.write(line + "\\n")
args = sys.argv[3:]
if args[:2] == ["get", "pods"]:
    print("pod/x-crew-lab-prd-minecraft-bedrock-0")
elif args[:2] == ["get", "pod"]:
    print("bedrock", end="")
elif args[:2] == ["get", "deploy"]:
    env = [{"name": "MC_USERNAME", "value": "Unit"}]
    print(json.dumps({"spec": {"template": {"spec": {"containers": [{"env": env}]}}}}))
elif args[:2] == ["get", "secret"]:
    print("dG9rZW4=", end="")
elif args[0] == "exec":
    time.sleep(float(os.environ.get("FAKE_SLOW", "0")))
    note("console " + " ".join(args[args.index("send-command") + 1:]))
elif args[0] == "logs":
    print("dodaylightcycle = true\\nDaytime is 4242")
elif args[0] == "port-forward":
    if os.environ.get("FAKE_NO_CONTROL") and "svc/crew-control" in args:
        sys.exit("unable to forward")
    class H(BaseHTTPRequestHandler):
        def handle(self):
            # As kubectl does: a line for each connection, and death by SIGPIPE
            # when nothing is left to read it.
            print("Handling connection for %s" % args[-1].split(":")[0], flush=True)
            super().handle()
        def reply(self, body):
            data = body if isinstance(body, bytes) else json.dumps(body).encode()
            self.send_response(200)
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
        def do_GET(self):
            if self.path == "/v1/units/stream":
                self.reply(b"event: events\\ndata: []\\n\\n")
            elif self.path == "/v1/alerts":
                self.reply({"alerts": []})
            else:
                running = os.path.exists(log + ".task") and not os.environ.get("FAKE_END_EARLY")
                current = {"id": "t1"} if running else None
                self.reply({"state": {"env": {"day_phase": "night"}, "position": [10.5, 65.62, -3.5],
                                      "position_known": True}, "tasks": {"current": current}})
        def do_POST(self):
            if self.path == "/v1/tasks":
                open(log + ".task", "w").close()
                note("submitted")
                self.reply({"id": "t1"})
            else:
                note("cancelled")
                self.reply({})
        def log_message(self, *_):
            pass
    port = int(args[-1].split(":")[0])
    ThreadingHTTPServer.allow_reuse_address = True
    server = ThreadingHTTPServer(("127.0.0.1", port), H)
    print("Forwarding from 127.0.0.1:%d" % port, flush=True)
    signal.signal(signal.SIGPIPE, signal.SIG_DFL)
    with open(log + ".forwards", "a") as f:
        f.write("%d\\n" % os.getpid())
    server.serve_forever()
"""


def reap(log: Path):
    """Ends any stand-in port-forward a run left behind; each has a session of its own."""
    pids = log.with_name(log.name + ".forwards")
    for pid in pids.read_text().split() if pids.exists() else []:
        try:
            os.kill(int(pid), signal.SIGKILL)
        except ProcessLookupError:
            pass


@contextlib.contextmanager
def stand_in():
    with tempfile.TemporaryDirectory() as tmp:
        kubectl, log = Path(tmp) / "kubectl", Path(tmp) / "log"
        kubectl.write_text(FAKE_KUBECTL)
        kubectl.chmod(0o755)
        log.touch()
        try:
            yield {**os.environ, "PATH": f"{tmp}:{os.environ['PATH']}", "FAKE_LOG": str(log)}, log
        finally:
            reap(log)


def start(env):
    return subprocess.Popen([sys.executable, "-u", str(TOOL), "crew-04"], env=env, start_new_session=True,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)


class Signals(unittest.TestCase):
    """Signals go to the tool's whole process group, as a terminal sends them."""

    RESTORED = ["cancelled", "console fill 9 63 -5 11 66 -3 air replace warped_planks",
                'console clear "Unit" warped_planks', "console time set 4242",
                "console gamerule dodaylightcycle true"]

    def interrupt(self, sig, again=False):
        with stand_in() as (env, log):
            p = start({**env, "FAKE_SLOW": "0.5" if again else "0"})
            try:
                deadline = time.time() + 30
                while "submitted" not in log.read_text():
                    self.assertIsNone(p.poll(), "the tool ended early")
                    self.assertLess(time.time(), deadline)
                    time.sleep(0.1)
                time.sleep(0.5)
                os.killpg(p.pid, sig)
                if again:
                    time.sleep(EXIT_AND_A_BIT)
                    os.killpg(p.pid, sig)
                out, _ = p.communicate(timeout=30)
            finally:
                if p.poll() is None:
                    os.killpg(p.pid, signal.SIGKILL)
            lines = log.read_text().splitlines()
            self.assertEqual(p.returncode, 130, out)
            self.assertNotIn("cleanup_error", out)
            self.assertEqual(lines[-len(self.RESTORED):], self.RESTORED, out)
            self.assertIn("send-command time set 4242", out)

    def test_ctrl_c_cancels_and_restores(self):
        self.interrupt(signal.SIGINT)

    def test_a_dropped_session_restores(self):
        self.interrupt(signal.SIGHUP)

    def test_termination_restores(self):
        self.interrupt(signal.SIGTERM)

    def test_a_second_ctrl_c_does_not_cut_the_restore_short(self):
        self.interrupt(signal.SIGINT, again=True)


EXIT_AND_A_BIT = stuck.EXIT_S + 0.2


class ExitPaths(unittest.TestCase):
    def run_tool(self, **fake):
        with stand_in() as (env, log):
            r = subprocess.run([sys.executable, str(TOOL), "crew-04"], env={**env, **fake}, capture_output=True,
                               text=True, timeout=60)
            return r, log.read_text().splitlines()

    def test_the_printed_cancel_command_works_after_the_tool_is_killed(self):
        with stand_in() as (env, log):
            p = start(env)
            try:
                command = None
                for line in p.stdout:
                    if "/cancel" in line:
                        command = line.strip()
                        break
                self.assertIsNotNone(command, "no cancel command was printed")
            finally:
                p.kill()
                p.wait(timeout=10)
                p.stdout.close()
            # Twice: the first connection is the one that finds a dead reader.
            for _ in range(2):
                r = subprocess.run(command, shell=True, env=env, capture_output=True, text=True, timeout=30)
                self.assertEqual(r.returncode, 0, r.stderr)
            self.assertEqual(log.read_text().splitlines().count("cancelled"), 2)

    def test_walls_are_removed_when_the_task_ends_early(self):
        r, lines = self.run_tool(FAKE_END_EARLY="1")
        self.assertEqual(r.returncode, 1, r.stdout)
        self.assertIn("ended before the unit went stuck", r.stdout)
        self.assertIn("console fill 9 63 -5 11 66 -3 air replace warped_planks", lines)
        self.assertNotIn("cancelled", lines)

    def test_the_first_port_forward_dies_when_the_second_fails(self):
        r, _ = self.run_tool(FAKE_NO_CONTROL="1")
        self.assertEqual(r.returncode, 1, r.stdout)
        with self.assertRaises(ConnectionRefusedError):
            socket.create_connection(("127.0.0.1", stuck.UNIT_PORT), timeout=2).close()

    def test_manual_recovery_is_printed(self):
        r, _ = self.run_tool(FAKE_END_EARLY="1")
        for wanted in ("send-command time set 4242", "send-command fill 9 63 -5 11 66 -3 air replace warped_planks",
                       "/v1/tasks/t1/cancel", "\n  kill "):
            self.assertIn(wanted, r.stdout)
        self.assertNotIn("Bearer token", r.stdout)


class Blocks(unittest.TestCase):
    def test_more_blocks_are_given_than_any_the_unit_holds(self):
        held = [{"name": "minecraft:dirt", "count": 20}, {"name": "dirt", "count": 5}, {"name": "bread", "count": 60}]
        self.assertEqual(stuck.blocks_to_give(held), 25 + stuck.SPARE_BLOCKS)

    def test_a_unit_already_holding_the_block_is_refused(self):
        with self.assertRaises(stuck.Failure):
            stuck.blocks_to_give([{"name": "warped_planks", "count": 1}])


if __name__ == "__main__":
    unittest.main()
