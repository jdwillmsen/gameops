#!/usr/bin/env bash
# Runs a go subcommand against the repo's go.mod with the versions in ./pins
# laid over it, so this variant follows every other dependency bump by itself.
# go-raknet is built from a patched copy. Without go-raknet-wrap.patch a
# connection stops acknowledging once a 24-bit packet counter starts again at
# zero, and the server buffers for it until it runs out of memory. Without
# go-raknet-split.patch a resent fragment can stop a connection delivering
# anything, and the unit buffers until it runs out of memory.
# usage: go.sh <subcommand> [flags] [packages]
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
root="$(cd "$here/../../.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
cp "$root/go.mod" "$work/pinned.mod"
cp "$root/go.sum" "$work/pinned.sum"

cd "$root"
# A last line with no newline still counts; losing one must not lose its pin.
pins=()
while read -r pin || [[ -n "$pin" ]]; do
  [[ -n "$pin" ]] && pins+=("$pin")
done <"$here/pins"
if [[ " ${pins[*]-} " != *" github.com/sandertv/gophertunnel@"* ]]; then
  echo "go.sh: $here/pins does not pin github.com/sandertv/gophertunnel" >&2
  exit 1
fi
for pin in "${pins[@]}"; do
  go mod edit -require="$pin" "$work/pinned.mod"
done

# -mod=mod lets go add the older versions' checksums to the copy; the checksum
# database still verifies them.
export GOFLAGS="${GOFLAGS:-} -mod=mod -modfile=$work/pinned.mod"

# Another dependency that needs a newer version would silently win over the
# pin, and the build would then speak the wrong protocol.
for pin in "${pins[@]}"; do
  got="$(go list -m -f '{{.Version}}' "${pin%@*}")"
  if [[ "$got" != "${pin#*@}" ]]; then
    echo "go.sh: ${pin%@*} resolved to $got, not the pinned ${pin#*@}" >&2
    exit 1
  fi
done

raknet=github.com/sandertv/go-raknet
# A patch applies to shifted lines without a word, so a new release has to be
# looked at by hand: it may handle the wrap itself, or compare counters in a
# place the patch does not reach.
patched=v1.15.2
got="$(go list -m -f '{{.Version}}' "$raknet")"
if [[ "$got" != "$patched" ]]; then
  echo "go.sh: $raknet is $got, but the go-raknet patches were written for $patched. Check each against $got, then set patched in go.sh, or delete the ones the release makes unnecessary." >&2
  exit 1
fi
go mod download "$raknet"
cp -R "$(go list -m -f '{{.Dir}}' "$raknet")" "$work/go-raknet"
# The module cache is read-only, which would also stop the cleanup above.
chmod -R u+w "$work/go-raknet"
# Without the ceiling a temp dir inside some repository would make git apply
# skip every file and still succeed.
GIT_CEILING_DIRECTORIES="$work" git -C "$work/go-raknet" apply "$here/go-raknet-wrap.patch" "$here/go-raknet-split.patch"
cp "$here"/testdata/*_test.go "$work/go-raknet/"
go mod edit -replace="$raknet=$work/go-raknet" "$work/pinned.mod"

# The image exists to speak this protocol, whatever version number carries it.
protocol=2225
dir="$(go list -f '{{.Dir}}' github.com/sandertv/gophertunnel/minecraft/protocol)"
if ! grep -qE "CurrentProtocol[[:space:]]*=[[:space:]]*$protocol\b" "$dir/info.go"; then
  echo "go.sh: gophertunnel in $dir does not speak protocol $protocol" >&2
  exit 1
fi

go "$@"
