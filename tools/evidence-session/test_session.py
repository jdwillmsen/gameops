"""Run as: python3 tools/evidence-session/test_session.py"""
import contextlib
import io
import json
import tempfile
import unittest
from pathlib import Path

import cut
import session


class CommandLine(unittest.TestCase):
    def main(self, *args):
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            return session.main(["--player", "P", *args])

    def test_no_other_world_or_console_can_be_named(self):
        for args in (["--world", "fwb"], ["--world", "seed"], ["--console", "tools/mc fwb cmd"]):
            with self.assertRaises(SystemExit):
                self.main("--dry-run", *args)

    def test_dry_run_writes_nothing(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp) / "run"
            self.assertEqual(self.main("--dry-run", "--out", str(out)), 0)
            self.assertFalse(out.exists())

    def test_an_existing_timeline_is_never_overwritten(self):
        with tempfile.TemporaryDirectory() as tmp:
            timeline = Path(tmp) / "timeline.jsonl"
            timeline.write_text("kept")
            with self.assertRaises(SystemExit):
                self.main("--out", tmp)
            self.assertEqual(timeline.read_text(), "kept")


class Timeline(unittest.TestCase):
    def run_session(self, animals):
        sent, out, now = [], io.StringIO(), [0.0]

        def sleep(seconds):
            now[0] += seconds

        session.Session(sent.append, out, "Some Player", sleep=sleep, clock=lambda: now[0]).run(animals)
        return sent, [json.loads(line) for line in out.getvalue().splitlines()]

    def test_every_animal_is_staged_and_removed(self):
        sent, events = self.run_session(["lion", "hyena"])
        for animal in ("lion", "hyena"):
            self.assertTrue(any(f"summon gameops:{animal} " in c for c in sent))
            self.assertIn(animal, [e["scenario"] for e in events if e["event"] == "end"])
        self.assertEqual(sum(c.startswith(f"kill @e[tag={session.TAG}]") for c in sent), 2)
        # Nothing may remove mobs the session did not summon.
        self.assertFalse([c for c in sent if "kill " in c and f"tag={session.TAG}" not in c])

    def test_only_summoned_mobs_are_tagged(self):
        sent, _ = self.run_session(["lion"])
        tagging = [c for c in sent if f"add {session.TAG}" in c]
        self.assertEqual(len(tagging), 2)
        for command in tagging:
            self.assertIn(f"tag=!{session.PRESENT}", command)
        for entity in ("gameops:lion", "zombie"):
            mark = sent.index(f"tag @e[type={entity}] add {session.PRESENT}")
            made = next(i for i, c in enumerate(sent) if f"summon {entity} " in c)
            self.assertLess(mark, made)

    def test_cleanup_runs_when_a_step_fails(self):
        sent = []

        def send(command):
            sent.append(command)
            if "scriptevent" in command:
                raise RuntimeError("console down")

        with self.assertRaises(RuntimeError):
            session.Session(send, io.StringIO(), "P", sleep=lambda _: None, clock=lambda: 0).run(["tiger"])
        self.assertIn(f"kill @e[tag={session.TAG}]", sent)

    def test_clips_follow_the_sync_point(self):
        _, events = self.run_session(["tiger", "cheetah"])
        parts = cut.clips(events, sync_at=10.0)
        self.assertEqual([p[0] for p in parts], ["tiger", "cheetah"])
        (_, start, end), (_, next_start, _) = parts
        self.assertEqual(start, 12.0)
        self.assertGreater(end, start + 40)
        self.assertGreaterEqual(next_start, end)

    def test_no_sync_is_an_error(self):
        with self.assertRaises(ValueError):
            cut.clips([], 0)


if __name__ == "__main__":
    unittest.main()
