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

# A first release lists the whole history, which must still fit on GitHub. The
# commits share one real hash, so the component filter keeps every one of them.
if HASH="$(git log -1 --format=%H --grep '^feat: agent feature$')" RELEASE_COMPONENT=agent node --input-type=module -e '
  const { capNotes, generateNotes } = await import("./tools/release/component-filter.mjs");
  const commits = Array.from({ length: 2000 }, (_, i) => ({ hash: process.env.HASH, message: `feat: change number ${i}` }));
  const notes = await generateNotes({}, {
    cwd: process.cwd(), env: process.env, commits, logger: { log() {} },
    options: { repositoryUrl: "https://example.invalid/o/r" },
    lastRelease: {}, nextRelease: { version: "1.0.0", gitTag: "agent-v1.0.0" },
  });
  if (notes.length > 120000 || !notes.includes("left out")) throw new Error(`not capped: ${notes.length}`);
  if (!/\)\)\n\n_Some entries/.test(notes)) throw new Error("cut inside a line");
  const unbroken = capNotes("x".repeat(200000));
  if (unbroken.length !== 120000) throw new Error(`no newline to cut at: ${unbroken.length}`);
  if (capNotes("* one\n") !== "* one\n") throw new Error("short notes changed");
'; then
  echo "ok   release notes are capped"
else
  echo "FAIL release notes are not capped"; fail=1
fi
exit $fail
