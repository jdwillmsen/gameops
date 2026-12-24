"""Run as: python3 tools/evidence-session/test_session.py"""
import io
import json
import unittest

import cut
import session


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
        # Nothing may remove animals the session did not summon.
        self.assertFalse(any(c.startswith("kill") and session.TAG not in c for c in sent))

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
