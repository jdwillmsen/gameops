#!/usr/bin/env bash
# Runs a go subcommand against the repo's go.mod with the versions in ./pins
# laid over it, so this variant follows every other dependency bump by itself.
# usage: go.sh <subcommand> [flags] [packages]
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../../.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
cp "$root/go.mod" "$work/pinned.mod"
cp "$root/go.sum" "$work/pinned.sum"

cd "$root"
while read -r pin; do
  go mod edit -require="$pin" "$work/pinned.mod"
done <"$here/pins"

# -mod=mod lets go add the older versions' checksums to the copy; the checksum
# database still verifies them.
export GOFLAGS="${GOFLAGS:-} -mod=mod -modfile=$work/pinned.mod"

# Another dependency that needs a newer version would silently win over the
# pin, and the build would then speak the wrong protocol.
while read -r pin; do
  got="$(go list -m -f '{{.Version}}' "${pin%@*}")"
  if [[ "$got" != "${pin#*@}" ]]; then
    echo "go.sh: ${pin%@*} resolved to $got, not the pinned ${pin#*@}" >&2
    exit 1
  fi
done <"$here/pins"

go "$@"
