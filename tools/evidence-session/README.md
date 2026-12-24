# evidence-session

Real-client video of the wildlife animals. A person records their own Minecraft
client; this stages each animal in front of them, captions every step on screen
and cuts the recording afterwards. Lab or proving grounds only.

The person, about 20 minutes:

1. Join the server with cheats on, stand on flat open ground with no
   wild animals of the pack nearby, look level.
2. Say "ready". Press Start Recording (OBS, mkv) when "Start recording" appears,
   stop on "Done, stop recording". Do not turn around: animals appear ahead.
3. Copy the file to the devbox and note the second at which SYNC appears.

The agent:

```
tools/evidence-session/session.py --world lab --player "<name>"   # --only lion,tiger
tools/evidence-session/cut.py video.mkv <run>/timeline.jsonl --sync-at 4.2
```

The server needs the wildlife pack (the `gameops:tame` hook tames for the
player). `--dry-run` prints every command without sending or writing anything.
`--world preview` drives a local `tools/lab-preview` server instead.
