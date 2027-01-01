#!/usr/bin/env bash
# Renders every shipped add-on model with each of its textures and checks each
# sheet has real content. A texture is its model's name, or that and a suffix.
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
n=0
for geo in "$here"/../packs/*/resource_pack/models/entity/*.geo.json; do
  name=$(basename "$geo" .geo.json)
  found=0
  for tex in "$(dirname "$geo")/../../textures/entity/$name"{,_*}.png; do
    [[ -f $tex ]] || continue
    skin=$(basename "$tex" .png)
    # The tiger's own name also starts the names of its armor's textures.
    [[ $name == *_armor || $skin != "${name}_armor_"* ]] || continue
    found=1
    python3 -I "$here/render-geo.py" "$geo" "$tex" "$tmp/$skin.png" --scale 2 >/dev/null
    python3 -I - "$tmp/$skin.png" <<'PY'
import sys
from PIL import Image
im = Image.open(sys.argv[1]).convert("RGBA")
bg = im.getpixel((0, 0))
# The canvas is sized for the largest model, so a cat fills little of it. Every
# view is checked by itself: one that came out empty must not hide in the rest.
views = 4
w = im.width // views
for v in range(views):
    px = list(im.crop((v * w, 0, (v + 1) * w, im.height)).getdata())
    ratio = sum(1 for p in px if p != bg) / len(px)
    assert ratio > 0.005, f"{sys.argv[1]}: only {ratio:.1%} of view {v + 1} is model"
PY
    n=$((n + 1))
  done
  ((found)) || { echo "$name has no texture" >&2; exit 1; }
done
((n > 0)) || { echo "nothing rendered" >&2; exit 1; }
echo "ok ($n skins)"
