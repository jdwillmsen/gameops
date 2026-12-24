#!/usr/bin/env bash
# Puts the crew bot the harness drives at the path given. The bot has to speak
# the preview server's protocol, so it is built from a pinned commit rather than
# the checkout, whose protocol moves ahead of the lab's server.
# usage: build-crew.sh OUT
# env: WILDLIFE_E2E_CREW_BIN (use this binary), WILDLIFE_E2E_CREW_REF (commit to
# build; "checkout" builds the working tree)
set -euo pipefail
out=${1:?usage: build-crew.sh OUT}
repo=$(cd "$(dirname "$0")/../.." && pwd)
# The last commit on the lab's protocol whose status API lists entities.
ref=${WILDLIFE_E2E_CREW_REF:-16ee73a0e0c4ff5a4daaf0d4910bdaf31af1d614}

if [[ -n ${WILDLIFE_E2E_CREW_BIN:-} ]]; then
  cp "$WILDLIFE_E2E_CREW_BIN" "$out"
  exit 0
fi
src=$repo
if [[ $ref != checkout ]]; then
  git -C "$repo" cat-file -e "$ref^{commit}" 2>/dev/null || {
    echo "error: commit $ref is not in this clone; run git fetch, or set WILDLIFE_E2E_CREW_REF" >&2
    exit 2
  }
  src=$(mktemp -d)
  trap 'rm -rf "$src"' EXIT
  git -C "$repo" archive "$ref" | tar -x -C "$src"
fi
(cd "$src" && go build -o "$out" ./minecraft/crew/cmd/crew)
