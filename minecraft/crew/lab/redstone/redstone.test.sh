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

# The server side of run.py, against stand-ins that only record their calls.
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
for tool in kubectl docker; do
  printf '#!/bin/sh\necho "%s $*" >>"%s/calls"\n' "$tool" "$work" >"$work/$tool"
  chmod +x "$work/$tool"
done

run() {
  rm -f "$work/calls"
  status=0
  PATH="$work:$PATH" PYTHONDONTWRITEBYTECODE=1 timeout 60 python3 "$here/run.py" "$@" >"$work/out" 2>&1 || status=$?
}

# refused <message> <args...>: stops with that message before any call to a server
refused() {
  local want=$1
  shift
  run "$@"
  if ((status == 0)) || ! grep -q -- "$want" "$work/out" || [[ -e $work/calls ]]; then
    echo "redstone.test.sh: not refused cleanly: $* (status $status)" >&2
    cat "$work/out" "$work/calls" >&2 2>/dev/null || true
    exit 1
  fi
}

prd=k8s:jdwillmsen-prd/jdwillmsen
fwb=$prd-minecraft-fwb-prd-minecraft-bedrock-0
seed=$prd-fwb-seed-prd-minecraft-bedrock-0
lab=$prd-crew-lab-prd-minecraft-bedrock-0
for action in build on off intro test remove clean; do
  refused "only the crew lab and proving grounds" "$fwb" "$action"
  refused "only the crew lab and proving grounds" "$seed" "$action"
  refused "without --confirm-lab" "$lab" "$action"
done
refused "test restarts the server" "$lab" --confirm-lab test

# the stand-ins are really what run.py would call
run "$lab" --confirm-lab clean
if ! grep -q '^kubectl .*tickingarea list' "$work/calls"; then
  echo "redstone.test.sh: the kubectl stand-in was not used" >&2
  exit 1
fi

PYTHONDONTWRITEBYTECODE=1 python3 "$here/run_test.py"
echo "redstone.test.sh: pass"
