"""run.py against a console that lives in memory."""

import contextlib
import functools
import io
import os
import signal
import unittest
from unittest import mock

import mechanisms
import run


class Console(run.Server):
    """Answers testforblock from a dict of blocks; anything else from a script."""

    def __init__(self, blocks=None, answers=None):
        super().__init__("fake")
        self.blocks, self.answers = blocks or {}, answers or {}
        self.lines, self.sent = [], []

    def send(self, line):
        self.sent.append(line)
        words = line.split(" ")
        if words[0] == "testforblock" and "testforblock" not in self.answers:
            cell = tuple(int(v) for v in words[1:4])
            there = self.blocks.get(cell, "air")
            asked = " ".join(words[4:])
            if asked == there.split(" ")[0]:    # a query without states matches the block
                there = asked
            at = ",".join(words[1:4])
            self.lines.append(f"[t] Successfully found the block at {at}." if there == asked
                              else f"[t] The block at {at} is {there} (expected: {asked}).")
        else:
            reply = self.answers.get(words[0])
            if reply:
                self.lines.extend(reply.splitlines())

    def logs(self, since):
        return "\n".join(self.lines)


ORIGIN = (0, 100, 0)


AREA_ADDED = {"tickingarea": "[t] Added ticking area from 0 to 1."}
AT = (2000, 100, 2000)          # main's default --at


class Rig(Console):
    """A console where the last command of a trigger brings about its state."""

    def __init__(self, walker=True):
        super().__init__(answers=AREA_ADDED)
        self.walker = walker
        self.parts = {n: f() for n, f in mechanisms.ALL.items()}
        for name, m in self.parts.items():
            self.blocks.update(run.shifted(m.marks(), self.at(name)))
        x, y, z = self.at("lights")
        self.blocks[x - 1, y + 1, z] = mechanisms.WALL

    def at(self, name):
        return AT[0] + mechanisms.offset(name), AT[1], AT[2]

    def last(self, which):
        name, word = which
        return mechanisms.command(getattr(self.parts[name], word)[-1][0][-1], self.at(name))

    def put(self, name, word):
        state = getattr(self.parts[name], f"{word}_state")
        self.blocks.update(run.shifted(state, self.at(name)))

    def send(self, line):
        moved = self.at("arm")[0] + 4
        if self.walker and line.startswith(f"testforblock {moved} ") and line.endswith(mechanisms.POWER):
            self.put("arm", "on")               # someone walks past once it is armed
        super().send(line)
        # the lamps flip on a change to the block they watch, whichever way
        lights = [self.last(("lights", word)) for word in ("on", "off")]
        if line in lights:
            cell = tuple(int(v) for v in line.split(" ")[1:4])
            if self.blocks.get(cell, mechanisms.WALL) != line.split(" ")[4]:
                self.blocks[cell] = line.split(" ")[4]
                bulb = next(iter(run.shifted(self.parts["lights"].on_state, self.at("lights"))))
                lit = '["lit"=true]' in self.blocks.get(bulb, "")
                self.put("lights", "off" if lit else "on")
            return
        if line == mechanisms.command(self.parts["arm"].disarm[-1][0][-1], self.at("arm")):
            self.put("arm", "on")
        for name in ("gate", "dais", "arm"):
            for word in ("on", "off"):
                if line == self.last((name, word)) and (name, word) != ("arm", "on"):
                    self.put(name, word)


def main(server, *args):
    """Runs run.main against server; returns its exit status and message."""
    before = {n: signal.getsignal(n) for n in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
    # a signal main does not catch must not kill the tests
    for signum in before:
        signal.signal(signum, lambda *_: None)
    out = io.StringIO()
    try:
        # an intro that is never tripped must fail here in seconds, not minutes
        with mock.patch.object(run, "Server", lambda _: server), \
                mock.patch.object(run, "intro", functools.partial(run.intro, timeout=2)), \
                mock.patch("sys.argv", ["run.py", "fake", *args]), contextlib.redirect_stdout(out):
            run.main()
    except SystemExit as done:
        if isinstance(done.code, int):
            return done.code, out.getvalue()
        return 1, str(done.code)
    finally:
        for signum, handler in before.items():
            signal.signal(signum, handler)
    return 0, out.getvalue()


@mock.patch.object(run.time, "sleep", lambda _: None)
class RunTest(unittest.TestCase):
    def test_silence_is_not_unloaded(self):
        server = Console(answers={"testforblock": ""})
        with self.assertRaisesRegex(RuntimeError, "did not unload"):
            run.wait_loaded(server, ORIGIN, mechanisms.gate(), False, timeout=0.2)

    def test_the_server_saying_so_is_unloaded(self):
        server = Console(answers={"testforblock": "[t] Cannot test for block outside of the world"})
        run.wait_loaded(server, ORIGIN, mechanisms.gate(), False, timeout=1)

    def test_area_is_released_when_the_run_fails(self):
        server = Console(answers={"tickingarea": "[t] Added ticking area from 0 to 1."})
        with self.assertRaises(RuntimeError):
            try:
                run.load(server, ORIGIN, mechanisms.gate())
                raise RuntimeError("boom")
            finally:
                server.release()
        self.assertEqual(server.sent[-1], "tickingarea remove mech-gate")

    def test_a_late_removal_reply_is_not_the_add_reply(self):
        server = Console(answers={"tickingarea": "[t] Removed ticking area(s)\n[t] Added ticking area from 0 to 1."})
        server.add_area("mech-gate", "0 0 0 1 0 1")

    def test_clean_removes_only_its_own_areas(self):
        server = Console(answers={"tickingarea": "- mech-gate: 0 0 0 to 1 0 1\n- arena-run-3: 0 0 0 to 1 0 1\n"
                                                 "- crew-redstone-0: 0 0 0 to 1 0 1\n3/10 ticking areas in use."})
        server.clean(any_run=True)
        self.assertEqual([s for s in server.sent if " remove " in s], ["tickingarea remove mech-gate"])

    def test_another_block_in_the_box_is_listed_and_stops_the_fill(self):
        m = mechanisms.gate()
        own = {(x, 100 + y, z): mechanisms.name(b) for (x, y, z), b in m.cells().items()}
        self.assertEqual(run.foreign(Console(own), ORIGIN, m), {})
        server = Console({**own, (-4, 101, 2): "chest", (0, 101, 0): "chest"})
        self.assertEqual(run.foreign(server, ORIGIN, m), {(-4, 101, 2): "chest", (0, 101, 0): "chest"})
        with self.assertRaisesRegex(RuntimeError, "--overwrite"):
            run.require_clear(server, ORIGIN, m, False)

    def test_restart_refuses_with_players_online(self):
        server = Console(answers={"list": "[t] There are 2/10 players online:"})
        with self.assertRaisesRegex(RuntimeError, "not restarting"):
            run.restart(server)
        self.assertNotIn("stop", server.sent)

    def test_restart_needs_a_new_start_in_the_log(self):
        server = Console(answers={"list": "[t] There are 0/10 players online:"})
        server.target = run.PROVING
        with self.assertRaisesRegex(RuntimeError, "no new start"):
            run.restart(server, timeout=0.2)

    def test_clean_asks_before_taking_areas_that_may_be_in_use(self):
        server = Console(answers={"tickingarea": "- mech-gate: 0 0 0 to 1 0 1\n1/10 ticking areas in use."})
        status, message = main(server, "clean")
        self.assertIn("--any-run", message)
        self.assertFalse([s for s in server.sent if " remove " in s])
        self.assertEqual(main(server, "--any-run", "clean")[0], 0)
        self.assertIn("tickingarea remove mech-gate", server.sent)

    def test_main_releases_its_area_when_the_action_fails(self):
        server = Console(answers=AREA_ADDED)
        status, message = main(server, "on", "stair")
        self.assertIn("not built", message)
        self.assertEqual(server.sent[-1], "tickingarea remove mech-stair")

    def test_a_signal_stops_the_run_and_releases_its_area(self):
        for signum in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            server = Console(answers=AREA_ADDED)
            send = server.send

            def interrupted(line, signum=signum, send=send):
                send(line)
                if line.startswith("testforblock"):
                    server.send = send
                    os.kill(os.getpid(), signum)

            server.send = interrupted
            status, _ = main(server, "on", "stair")
            self.assertEqual(status, 128 + signum, signum)
            self.assertEqual(server.sent[-1], "tickingarea remove mech-stair")

    def test_build_and_remove_leave_a_box_with_other_blocks_alone(self):
        for action in ("build", "remove"):
            chest = {(2060, 101, 1998): "chest"}        # inside the gate's box
            server = Console(chest, AREA_ADDED)
            with mock.patch.object(mechanisms, "offset", lambda _: 64):
                status, message = main(server, action, "gate")
                self.assertIn("not its own", message, action)
                self.assertFalse([s for s in server.sent if s.startswith("fill ")], action)
                self.assertEqual(main(server, "--overwrite", action, "gate")[0], 0, action)
            self.assertTrue([s for s in server.sent if s.startswith("fill ")], action)

    def test_test_does_not_start_with_players_online(self):
        server = Console(answers={"list": "[t] There are 1/10 players online:", **AREA_ADDED})
        with mock.patch.object(run, "test", return_value={}) as ran:
            status, message = main(server, "test", "gate")
        self.assertIn("players online", message)
        ran.assert_not_called()

    def test_a_second_intro_starts_from_the_beginning(self):
        rig = Rig()
        for name in ("gate", "lights", "dais", "arm"):   # as an intro leaves them
            rig.put(name, "off" if name == "gate" else "on")
        status, message = main(rig, "intro")
        self.assertEqual(status, 0, message)
        for name in ("gate", "lights", "dais", "arm"):
            state = rig.parts[name].off_state if name == "gate" else rig.parts[name].on_state
            self.assertEqual(run.wrong(rig, state, rig.at(name), 0), {}, name)
        opened, shut = (rig.sent.index(rig.last(name)) for name in (("gate", "on"), ("gate", "off")))
        self.assertLess(opened, shut)

    def test_the_intro_lights_the_lamps_whichever_block_is_watched(self):
        for watched in (mechanisms.WALL, "cobblestone"):
            rig = Rig()
            for name in ("gate", "lights", "dais", "arm"):
                rig.put(name, "off")
            x, y, z = rig.at("lights")
            rig.blocks[x - 1, y + 1, z] = watched
            self.assertEqual(main(rig, "intro")[0], 0, watched)
            self.assertEqual(run.wrong(rig, rig.parts["lights"].on_state, rig.at("lights"), 0), {}, watched)

    def test_intro_refuses_a_trip_that_stays_tripped(self):
        with mock.patch.object(run, "load"), mock.patch.object(run, "require_built"), \
                mock.patch.object(run, "wrong", return_value={"moved": 1}):
            server = Console()
            with self.assertRaisesRegex(RuntimeError, "would not reset"):
                run.intro(server, ORIGIN, timeout=2)
        self.assertFalse([s for s in server.sent if s.startswith("title")])

    def test_an_intro_that_does_not_run_leaves_the_gate_shut_and_the_trip_disarmed(self):
        rig = Rig(walker=False)
        for name in ("gate", "lights", "dais", "arm"):
            rig.put(name, "off")
        with contextlib.redirect_stderr(io.StringIO()) as said:
            status, message = main(rig, "intro")
        self.assertIn("nothing tripped", message)
        self.assertIn("gate shut, dais down, lights unlit, arm disarmed", said.getvalue())
        self.assertEqual(run.wrong(rig, rig.parts["gate"].off_state, rig.at("gate"), 0), {})
        self.assertEqual(run.wrong(rig, rig.parts["arm"].on_state, rig.at("arm"), 0), {})


if __name__ == "__main__":
    unittest.main()
