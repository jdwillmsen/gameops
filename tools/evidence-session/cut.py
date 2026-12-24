#!/usr/bin/env python3
"""Splits a session recording into one clip per animal, using the session's timeline."""
import argparse
import json
import subprocess
import sys
from pathlib import Path


def clips(events: list, sync_at: float) -> list:
    """(animal, start, end) in seconds of video, given the second the sync title appears at."""
    zero = next((e["t_ms"] for e in events if e["event"] == "sync"), None)
    if zero is None:
        raise ValueError("the timeline has no sync event")
    starts, out = {}, []
    for e in events:
        at = sync_at + (e["t_ms"] - zero) / 1000
        if e["event"] == "step":
            starts.setdefault(e["scenario"], at)
        elif e["event"] == "end" and e["scenario"] in starts:
            out.append((e["scenario"], starts.pop(e["scenario"]), at))
    return out


def ffmpeg_args(video: str, start: float, end: float, target: str) -> list:
    # Re-encoded: a stream copy can only cut on keyframes, seconds away from the step.
    return ["ffmpeg", "-y", "-loglevel", "error", "-ss", f"{start:.3f}", "-i", video, "-t", f"{end - start:.3f}",
            "-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-pix_fmt", "yuv420p", "-c:a", "aac", target]


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("video", help="the recording, any container ffmpeg reads")
    ap.add_argument("timeline", help="timeline.jsonl written by session.py")
    ap.add_argument("--sync-at", type=float, required=True, help="seconds into the video where SYNC appears")
    ap.add_argument("--out", help="directory for the clips; default videos/ beside the timeline")
    args = ap.parse_args(argv)
    timeline = Path(args.timeline)
    try:
        events = [json.loads(line) for line in timeline.read_text().splitlines() if line.strip()]
        parts = clips(events, args.sync_at)
    except (OSError, ValueError, KeyError) as e:
        print(f"error: {e}")
        return 1
    if not parts:
        print("error: the timeline holds no finished animal")
        return 1
    out = Path(args.out) if args.out else timeline.parent / "videos"
    out.mkdir(parents=True, exist_ok=True)
    for animal, start, end in parts:
        target = out / f"{animal}.mp4"
        if subprocess.run(ffmpeg_args(args.video, start, end, str(target))).returncode != 0:
            print(f"error: ffmpeg failed on {animal}")
            return 1
        print(f"{animal}: {start:.1f}s-{end:.1f}s -> {target}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
