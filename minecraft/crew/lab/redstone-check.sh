#!/usr/bin/env bash
# Drives each redstone blueprint standing in the gallery field and reports one
# pass or fail line per check. Exits non-zero when any check fails.
#
# usage: redstone-check.sh [--plan <file>] <lab> [name-glob]
#   <lab> is the compose service of the local lab, or k8s:<namespace>/<pod>.
#
# Build the field first with `courses.sh <lab> gallery`. --plan feeds prebuilt
# `labcourses gallery-checks` output, for hosts with no Go toolchain.
set -euo pipefail

usage="usage: redstone-check.sh [--plan <file>] <lab> [name-glob]"
prebuilt=
if [[ ${1:-} == --plan ]]; then
  prebuilt=${2:?$usage}
  shift 2
fi
lab=${1:?$usage}
glob=${2:-*}
here=$(cd "$(dirname "$0")" && pwd)
# Seconds a circuit has to reach its expected state.
timeout=${CHECK_TIMEOUT_S:-30}

if [[ $lab == k8s:*/* ]]; then
  target=${lab#k8s:}
  ns=${target%%/*}
  pod=${target#*/}
  exec_prefix=(kubectl -n "$ns" exec "$pod" --)
  server_logs() { kubectl -n "$ns" logs "$pod" --since-time="$1" 2>/dev/null; }
else
  compose=(docker compose -f "$here/compose.yaml")
  exec_prefix=("${compose[@]}" exec -T "$lab")
  server_logs() { "${compose[@]}" logs --no-log-prefix --since "$1" "$lab"; }
fi

cmd() { "${exec_prefix[@]}" send-command "$@" >/dev/null 2>&1; }

# holds <testforblock command>: whether the server found the block. The
# command's own coordinates pick its reply out of a busy console.
holds() {
  local at started reply
  read -r _ x y z _ <<<"$1"
  at="$x,$y,$z"
  started=$(date -u +%Y-%m-%dT%H:%M:%S.%NZ)
  # shellcheck disable=SC2086 # the command is split into its arguments
  cmd $1
  for _ in 1 2 3 4 5 6; do
    sleep 0.5
    reply=$(server_logs "$started" | grep -a -e "found the block at $at\." -e "The block at $at is " | head -1 || true)
    if [[ -n $reply ]]; then
      [[ $reply == *"found the block at $at."* ]]
      return
    fi
  done
  return 1
}

plan=$(mktemp)
trap 'rm -f "$plan"' EXIT
if [[ -n $prebuilt ]]; then
  cp "$prebuilt" "$plan"
else
  (cd "$here/../../.." && go run ./minecraft/crew/cmd/labcourses gallery-checks) >"$plan"
fi

failed=0
ran=0
name=
expect=
loads=()
resets=()

run_check() {
  [[ -n $name ]] || return 0
  # shellcheck disable=SC2053 # the right side is a glob on purpose
  [[ $name == $glob || ${name%#*} == $glob ]] || return 0
  ran=$((ran + 1))
  local c result=
  # A circuit the last check moved may still be moving back.
  local settle=$((SECONDS + timeout))
  while holds "$expect" && ((SECONDS < settle)); do sleep 1; done
  if ((SECONDS >= settle)); then
    result="FAIL already in the expected state before the check"
  else
    for c in "${loads[@]}"; do
      # shellcheck disable=SC2086
      cmd $c
    done
    local deadline=$((SECONDS + timeout))
    while ((SECONDS < deadline)); do
      if holds "$expect"; then
        result=PASS
        break
      fi
    done
    : "${result:=FAIL never reached the expected state}"
  fi
  for c in "${resets[@]}"; do
    # shellcheck disable=SC2086
    cmd $c
  done
  [[ $result == PASS ]] || failed=$((failed + 1))
  echo "$name $result"
}

while read -r kind rest; do
  case $kind in
    check)
      run_check </dev/null
      name=$rest expect='' loads=() resets=()
      ;;
    expect) expect=$rest ;;
    load | set) loads+=("$rest") ;;
    reset) resets+=("$rest") ;;
    *)
      echo "redstone-check.sh: unknown line in plan: $kind" >&2
      exit 2
      ;;
  esac
done <"$plan"
run_check </dev/null

echo "redstone-check.sh: $ran checks, $failed failed"
((ran > 0 && failed == 0))
