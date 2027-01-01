#!/usr/bin/env bash
# Runs the test of every tool here, side by side. Tests are found by name, so a
# new one cannot be left out of CI. Folders with a component of their own, and
# tools/packs, are tested there. The model-preview test loads a third-party
# website, whose outage must not stop merges; run it by hand.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
logs=$(mktemp -d)
trap 'rm -rf "$logs"' EXIT

mapfile -t tests < <(find tools \( -name node_modules -o -path tools/components -o -path tools/model-preview -o -path tools/packs \
  -o -path tools/protocolcheck -o -path tools/release \) -prune -o -type f \
  \( -name '*.test.sh' -o -name '*.test.py' -o -name 'test_*.py' -o -name '*.test.mjs' \) -print | sort)
((${#tests[@]} > 0)) || { echo "no tests found" >&2; exit 1; }

pids=()
for t in "${tests[@]}"; do
  case $t in
    *.sh) run=(bash "$t") ;;
    *.py) run=(python3 "$t") ;;
    *) run=(node --test "$t") ;;
  esac
  "${run[@]}" </dev/null >"$logs/${t//\//_}" 2>&1 &
  pids+=($!)
done

failed=()
for i in "${!tests[@]}"; do
  t=${tests[$i]}
  wait "${pids[$i]}" || failed+=("$t")
  echo "== $t"
  cat "$logs/${t//\//_}"
  # A test that skips itself exits 0 and would read as a pass.
  ! grep -qE '^skip:|skipped=[1-9]|^(# |ℹ )skipped [1-9]' "$logs/${t//\//_}" || failed+=("$t (skipped)")
done
if ((${#failed[@]})); then
  printf 'FAIL %s\n' "${failed[@]}" >&2
  exit 1
fi
echo "ok (${#tests[@]} test files)"
