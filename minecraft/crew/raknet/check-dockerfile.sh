#!/usr/bin/env bash
# Fails when this Dockerfile and crew's own differ in anything but how go is
# run, so a binary or a runtime setting added to one cannot miss the other.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
normalise() {
  sed -e 's|minecraft/crew/raknet/go\.sh |go |' -e '/^#/d' -e '/^RUN go mod download$/d' -e '/^$/d' "$1"
}
diff <(normalise "$here/../Dockerfile") <(normalise "$here/Dockerfile")
