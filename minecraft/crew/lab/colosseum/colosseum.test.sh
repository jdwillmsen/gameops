#!/usr/bin/env bash
# Generates the Colosseum and checks what the rest of the lab depends on: the
# layout the director reads matches the checked-in copy, every fill fits the
# build box and the server's per-command limit, and the plan arena.sh feeds
# starts with ticking areas small enough to load.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
fail() { echo "colosseum.test.sh: $*" >&2; exit 1; }

python3 -c 'import numpy' 2>/dev/null || { echo "skip: numpy is not installed"; exit 0; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
python3 "$here/colosseum.py" "$tmp" >/dev/null || fail "generator failed (a pen may not be sealed)"

diff -q "$tmp/layout.json" "$here/layout.json" >/dev/null ||
  fail "layout.json is stale: cp the generator's layout.json over colosseum/layout.json"

python3 - "$tmp" "$here/../../" <<'PY' || fail "build output is out of bounds"
import json, os, re, sys

work = sys.argv[1]
layout = json.load(open(f"{work}/layout.json"))
cx, cz = layout["center"]["x"], layout["center"]["z"]
assert len(layout["pens"]) == 12
for p in layout["pens"]:
    g = p["gate"]
    assert sorted([g["x1"] - g["x0"] + 1, g["z1"] - g["z0"] + 1]) == [1, 3], p["id"]
    assert g["y1"] - g["y0"] + 1 == 3 and p["open"].endswith(" air"), p["id"]

pat = re.compile(r"fill (-?\d+) (-?\d+) (-?\d+) (-?\d+) (-?\d+) (-?\d+) (\S+)")
for name in ("clear.cmds", "build.cmds"):
    for line in open(f"{work}/{name}"):
        m = pat.match(line)
        assert m, line
        x0, y0, z0, x1, y1, z1 = map(int, m.groups()[:6])
        assert cx - 120 <= x0 <= x1 <= cx + 119 and cz - 106 <= z0 <= z1 <= cz + 105 and 36 <= y0 <= y1 <= 122, line
        assert (x1 - x0 + 1) * (y1 - y0 + 1) * (z1 - z0 + 1) <= 32768, line
        assert not m.group(7).startswith("__"), line

waves = open(os.path.join(sys.argv[2], "internal/arena/waves.yaml")).read()
used = {int(n) for n in re.findall(r"pen: (\d+)", waves)}
have = {p["id"] for p in layout["pens"]}
assert used - {0} <= have, f"default wave book uses pens the layout lacks: {sorted(used - {0} - have)}"

# a repair can only hold a floor whose support the plan also states
top = {}
for line in open(f"{work}/build.cmds"):
    m = pat.match(line)
    x0, y0, z0, x1, y1, z1 = map(int, m.groups()[:6])
    for x in range(x0, x1 + 1):
        for y in range(max(y0, 62), min(y1, 63) + 1):
            for z in range(z0, z1 + 1):
                top[x, y, z] = m.group(7)
loose = [k for k, b in top.items() if k[1] == 63 and b in ("sand", "red_sand") and top.get((k[0], 62, k[2])) is None]
assert not loose, f"{len(loose)} floor sand cells rest on nothing the plan states, first {loose[0]}"

areas = [l.split() for l in open(f"{work}/plan.txt") if l.startswith("# area")]
assert len(areas) == 4
for _, _, x0, z0, x1, z1 in areas:
    chunks = ((int(x1) >> 4) - (int(x0) >> 4) + 1) * ((int(z1) >> 4) - (int(z0) >> 4) + 1)
    assert chunks <= 100, chunks

# the director summons and fills only inside these areas
def inside(x, z):
    return any(a["x0"] <= x <= a["x1"] and a["z0"] <= z <= a["z1"] for a in layout["areas"])
for a in layout["areas"]:
    assert ((a["x1"] >> 4) - (a["x0"] >> 4) + 1) * ((a["z1"] >> 4) - (a["z0"] >> 4) + 1) <= 100
for p in layout["pens"]:
    g = p["gate"]
    assert inside(p["spawn"]["x"], p["spawn"]["z"]) and inside(g["x0"], g["z0"]) and inside(g["x1"], g["z1"]), p["id"]
g = layout["start_gate"]["gate"]
assert inside(g["x0"], g["z0"]) and inside(g["x1"], g["z1"]), "start gate"
PY
echo ok
