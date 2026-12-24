"""Run as: python3 -I tools/unit-force-stuck.test.py"""
import importlib.util
import unittest
from datetime import datetime, timezone
from importlib.machinery import SourceFileLoader
from pathlib import Path

loader = SourceFileLoader("stuck", str(Path(__file__).with_name("unit-force-stuck")))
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


if __name__ == "__main__":
    unittest.main()
