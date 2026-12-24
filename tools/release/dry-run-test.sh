#!/usr/bin/env bash
# Dry-runs the release glue against a scratch history built from this tree, so
# a change to it is tested without tagging anything real.
set -euo pipefail
# shellcheck source=tools/release/fixture.sh
source "$(dirname "$0")/fixture.sh"

fail=0
expect() {
  local component=$1 want=$2 out
  out="$(RELEASE_COMPONENT=$component "$sr" --dry-run --no-ci --branches main \
    --repository-url "file://$work/remote.git" --tag-format "$component-v\${version}" \
    --plugins ./tools/release/component-filter.mjs 2>&1)" || { echo "$out"; fail=1; return; }
  if grep -q "The next release version is $want" <<<"$out"; then
    echo "ok   $component -> $want"
  else
    echo "FAIL $component: want $want"; grep -E "next release|no relevant|commits affect|triggered|branch" <<<"$out" || tail -5 <<<"$out"; fail=1
  fi
}
# agent: feat (own dir) + deps -> minor. bridge: fix + deps -> patch.
# afkbot: only deps -> patch; the root-only feat must not reach it.
expect agent 1.1.0
expect bridge 1.0.1
expect afkbot 1.0.1

# A first release lists the whole history, which must still fit on GitHub.
if node --input-type=module -e '
  const { capNotes } = await import("./tools/release/component-filter.mjs");
  const short = "* one\n";
  const long = capNotes("* a commit line\n".repeat(20000));
  if (capNotes(short) !== short) throw new Error("short notes changed");
  if (long.length > 125000 || !long.includes("left out")) throw new Error(`not capped: ${long.length}`);
  if (!long.includes("* a commit line\n\n_Older")) throw new Error("cut inside a line");
'; then
  echo "ok   release notes are capped"
else
  echo "FAIL release notes are not capped"; fail=1
fi
exit $fail
