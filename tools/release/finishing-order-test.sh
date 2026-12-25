#!/usr/bin/env bash
# CI runs for close merges finish in any order, so release runs do too. A run
# for a commit main has moved past must tag nothing, the run for the tip must
# release everything, and the workflow must never drop that run from its queue.
# Runs real releases (not dry runs) into the fixture's local remote.
set -euo pipefail
# shellcheck source=tools/release/fixture.sh
source "$(dirname "$0")/fixture.sh"

fail=0
# The default queue cancels all but one pending run, whichever commit it is for.
if grep -qx '  queue: max' "$repo/.github/workflows/semantic-release.yml"; then
  echo "ok   release runs queue instead of replacing each other"
else
  echo "FAIL semantic-release.yml can cancel the pending run for the tip of main"; fail=1
fi

jq '.plugins |= map(select(type != "array" or .[0] != "@semantic-release/github"))' \
  .releaserc.json > releaserc.test.json
mv releaserc.test.json .releaserc.json
git add -A && git commit -qm "chore: release without github"
change minecraft/agent/README.md "feat: earlier merge"
older="$(git rev-parse HEAD)"
change minecraft/agent/README.md "fix: later merge"
tip="$(git rev-parse HEAD)"
git push -q origin main

# What the workflow's job does for the commit whose CI run triggered it.
released="$work/released"
release_run() {
  git checkout -q -B main "$1"
  : > "$released"
  RELEASE_COMPONENT=agent RELEASED_FILE="$released" "$sr" --no-ci --branches main \
    --repository-url "file://$work/remote.git" --tag-format 'agent-v${version}' >"$work/log" 2>&1 ||
    { echo "FAIL release run errored"; tail -20 "$work/log"; fail=1; }
}
tagged() { git ls-remote --tags "$work/remote.git" 'refs/tags/agent-v*' | grep -v 'agent-v1\.0\.0' || true; }
skips() {
  release_run "$older"
  if [[ ! -s "$released" ]] && grep -q 'is behind the remote one' "$work/log"; then
    echo "ok   $1: the older commit's run releases nothing"
  else
    echo "FAIL $1: the older commit's run did not skip"; tail -20 "$work/log"; fail=1
  fi
}

skips "older finishes first"
[[ -z "$(tagged)" ]] || { echo "FAIL the older commit's run pushed a tag"; fail=1; }
release_run "$tip"
if grep -qx 'agent agent-v1.1.0' "$released" &&
  [[ "$(git ls-remote "$work/remote.git" 'refs/tags/agent-v1.1.0' | cut -f1)" == "$tip" ]]; then
  echo "ok   the tip's run tags agent-v1.1.0 on the tip"
else
  echo "FAIL the tip was not released"; tail -20 "$work/log"; fail=1
fi
before="$(tagged)"
skips "older finishes last"
[[ "$(tagged)" == "$before" ]] || { echo "FAIL the late older run changed the tags"; fail=1; }
exit $fail
