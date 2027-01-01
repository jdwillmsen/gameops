#!/usr/bin/env bash
# Builds the test database named by CREW_PG_TEST_DSN from the migrations on the
# platform repo's main branch.
set -euo pipefail
cd "$(dirname "$0")/../../../.."

file=$(mktemp)
trap 'rm -f "$file"' EXIT
head=
for attempt in 1 2 3 4 5; do
  head=$(git ls-remote --exit-code https://github.com/jdwlabs/platform refs/heads/main) && break
  sleep $((attempt * 3))
done
sha=${head%%[[:space:]]*}
[[ -n "$sha" ]] || { echo "::error::could not read jdwlabs/platform main"; exit 1; }
echo "jdwlabs/platform main is $sha"
path=tenants/jdwillmsen/services/jdwillmsen-schemas/postInstall/migrations-configmap.yaml
curl -fsSL --retry 5 --retry-all-errors --retry-delay 3 -o "$file" \
  "https://raw.githubusercontent.com/jdwlabs/platform/$sha/$path"
go run ./minecraft/crew-control/internal/pgschema -configmap "$file" -source "jdwlabs/platform@$sha:$path"
