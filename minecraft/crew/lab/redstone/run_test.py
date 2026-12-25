"""run.py against a console that lives in memory."""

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
            at = ",".join(words[1:4])
            self.lines.append(f"[t] Successfully found the block at {at}." if there == words[4]
                              else f"[t] The block at {at} is {there} (expected: {words[4]}).")
        else:
            reply = self.answers.get(words[0])
            if reply:
                self.lines.extend(reply.splitlines())

    def logs(self, since):
        return "\n".join(self.lines)


ORIGIN = (0, 100, 0)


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
        server.clean()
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

    def test_intro_refuses_a_trip_that_stays_tripped(self):
        with mock.patch.object(run, "load"), mock.patch.object(run, "require_built"), \
                mock.patch.object(run, "wrong", return_value={"moved": 1}):
            server = Console()
            with self.assertRaisesRegex(RuntimeError, "would not reset"):
                run.intro(server, ORIGIN)
        self.assertFalse([s for s in server.sent if s.startswith("title")])


if __name__ == "__main__":
    unittest.main()
