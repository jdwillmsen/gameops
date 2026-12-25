#!/usr/bin/env bash
# Checks the mechanism generator without a server.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)

PYTHONDONTWRITEBYTECODE=1 python3 - "$here" <<'PY'
import sys
sys.path.insert(0, sys.argv[1])
import mechanisms

boxes = []
for name, make in mechanisms.ALL.items():
    m = make()
    origin = (mechanisms.offset(name), 0, 0)
    inside = lambda c: all(lo <= v <= hi for v, lo, hi in zip(c, m.lo, m.hi))
    steps = m.power + m.on + m.off
    written = [c for commands, _ in steps for _, c, _ in commands]
    for cell in [*m.cells(), *m.on_state, *m.off_state, *written]:
        assert inside(cell), (name, "cell outside its box", cell)
    assert m.on and m.off and m.on_state and m.off_state, (name, "nothing to check")
    assert m.on_state != m.off_state, (name, "both states read the same")
    lines = mechanisms.build_commands(m, origin)
    assert lines[0].startswith("fill ") and lines[0].endswith(" air"), (name, lines[0])
    boxes.append((origin[0] + m.lo[0], origin[0] + m.hi[0], name))

for (_, end, a), (start, _, b) in zip(boxes, boxes[1:]):
    assert end < start, ("boxes overlap", a, b)
assert len(mechanisms.ALL) == 6
PY

# only the crew lab and proving grounds are accepted, and the lab is never restarted
for args in "k8s:jdwillmsen-prd/jdwillmsen-minecraft-fwb-prd-minecraft-bedrock-0 build" \
  "k8s:jdwillmsen-prd/jdwillmsen-fwb-seed-prd-minecraft-bedrock-0 on" \
  "k8s:jdwillmsen-prd/jdwillmsen-crew-lab-prd-minecraft-bedrock-0 test"; do
  # shellcheck disable=SC2086 # split into the target and action
  if PYTHONDONTWRITEBYTECODE=1 python3 "$here/run.py" $args 2>/dev/null; then
    echo "redstone.test.sh: run.py accepted: $args" >&2
    exit 1
  fi
done
echo "redstone.test.sh: pass"
