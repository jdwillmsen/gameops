#!/usr/bin/env bash
# Drives each redstone blueprint standing in the gallery field and reports one
# pass or fail line per check. Exits non-zero when any check fails.
#
# usage: redstone-check.sh [--plan <file>] <lab> [name-glob]
#   <lab> is the local lab's compose service (lab), or the crew lab's or the
#   proving grounds' server pod. The checks write blocks and empty containers,
#   so every other server is refused.
#
# Build the field first with `courses.sh <lab> gallery` from the same version:
# nothing is written unless the gallery's layout marker matches the checks.
# --plan feeds prebuilt `labcourses gallery-checks` output, for hosts with no Go
# toolchain.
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

case $lab in
  lab | k8s:jdwillmsen-prd/jdwillmsen-crew-lab-prd-minecraft-bedrock-0 | \
    k8s:jdwillmsen-prd/jdwillmsen-proving-grounds-prd-minecraft-bedrock-0) ;;
  *)
    echo "redstone-check.sh: refusing $lab: only the crew lab and proving grounds" >&2
    exit 2
    ;;
esac

if [[ $lab == k8s:*/* ]]; then
  target=${lab#k8s:}
  ns=${target%%/*}
  pod=${target#*/}
  exec_prefix=(kubectl -n "$ns" exec "$pod" --)
  server_logs() { kubectl -n "$ns" logs "$pod" --since-time="$1"; }
else
  compose=(docker compose -f "$here/compose.yaml")
  exec_prefix=("${compose[@]}" exec -T "$lab")
  server_logs() { "${compose[@]}" logs --no-log-prefix --since "$1" "$lab"; }
fi

cmd() { "${exec_prefix[@]}" send-command "$@" >/dev/null 2>&1; }

# holds <testforblock command>: 0 when the server found the block, 1 when it
# said the block is not there, 2 when no answer could be read. The command's own
# coordinates pick its reply out of a busy console.
holds() {
  local at started reply err=
  read -r _ x y z _ <<<"$1"
  at="$x,$y,$z"
  # Whole seconds: BusyBox date has no fractions and kubectl drops them. An
  # answer from earlier in the same second can only cost another round, since
  # a circuit in its expected state is always given a second to leave it.
  started=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  # shellcheck disable=SC2086 # the command is split into its arguments
  cmd $1
  for _ in 1 2 3 4 5 6; do
    sleep 0.5
    if ! err=$(server_logs "$started" 2>&1 >"$plan.log"); then continue; fi
    err=
    reply=$(grep -a -e "found the block at $at\." -e "The block at $at is " "$plan.log" | head -1 || true)
    if [[ -n $reply ]]; then
      [[ $reply == *"found the block at $at."* ]]
      return
    fi
  done
  [[ -z $err ]] || echo "redstone-check.sh: cannot read the server log since $started: $err" >&2
  return 2
}

plan=$(mktemp)
trap 'rm -f "$plan" "$plan.log"' EXIT
if [[ -n $prebuilt ]]; then
  cp "$prebuilt" "$plan"
else
  (cd "$here/../../.." && go run ./minecraft/crew/cmd/labcourses gallery-checks) >"$plan"
fi

areas=()
requires=()
while read -r kind rest; do
  case $kind in
    area) areas+=("$rest") ;;
    require) requires+=("$rest") ;;
  esac
done <"$plan"
if ((${#areas[@]} == 0 || ${#requires[@]} == 0)); then
  echo "redstone-check.sh: the plan names no area or required blocks; regenerate it" >&2
  exit 2
fi

# A log that cannot be read looks just like a gallery that is not there.
started=$(date -u +%Y-%m-%dT%H:%M:%SZ)
for try in 1 2 3; do
  if err=$(server_logs "$started" 2>&1 >/dev/null); then break; fi
  if ((try == 3)); then
    echo "redstone-check.sh: cannot read the server log since $started: $err" >&2
    exit 1
  fi
  sleep 2
done

cleanup() {
  for i in "${!areas[@]}"; do cmd tickingarea remove "crew-redstone-$i" || true; done
  rm -f "$plan" "$plan.log"
}
trap cleanup EXIT

# Nothing ticks, or even answers, in chunks no player is near.
for i in "${!areas[@]}"; do
  read -r x0 z0 x1 z1 <<<"${areas[$i]}"
  cmd tickingarea add "$x0" 0 "$z0" "$x1" 0 "$z1" "crew-redstone-$i"
done
for a in "${areas[@]}"; do
  read -r x0 z0 x1 z1 <<<"$a"
  for corner in "$x0 $z0" "$x1 $z0" "$x0 $z1" "$x1 $z1"; do
    read -r x z <<<"$corner"
    deadline=$((SECONDS + timeout * 4))
    until holds "testforblock $x 319 $z air"; do
      if ((SECONDS >= deadline)); then
        echo "redstone-check.sh: chunks at $x,$z never loaded" >&2
        exit 1
      fi
    done
  done
done
for r in "${requires[@]}"; do
  # No answer is asked for again: one slow reply says nothing about the gallery.
  deadline=$((SECONDS + timeout))
  while true; do
    seen=0
    holds "$r" || seen=$?
    ((seen == 2)) || break
    if ((SECONDS >= deadline)); then
      echo "redstone-check.sh: the server gave no answer for $r, so the gallery could not be checked; try again" >&2
      exit 1
    fi
    sleep 1
  done
  if ((seen != 0)); then
    echo "redstone-check.sh: the gallery is missing or was built by another version ($r failed); build it again with courses.sh from the same version as these checks" >&2
    exit 1
  fi
done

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
  while true; do
    local seen=0
    holds "$expect" || seen=$?
    # Only an answer in another state lets a later match count as a change.
    ((seen != 1)) || break
    # No answer is retried too: one slow reply must not fail a healthy circuit.
    if ((SECONDS >= settle)); then
      result="FAIL already in the expected state before the check"
      ((seen == 0)) || result="FAIL got no answer to the first look"
      break
    fi
    sleep 1
  done
  if [[ -z $result ]]; then
    for c in "${loads[@]}"; do
      # shellcheck disable=SC2086
      cmd $c
    done
    local deadline=$((SECONDS + timeout))
    result=PASS
    until holds "$expect"; do
      if ((SECONDS >= deadline)); then
        result="FAIL never reached the expected state"
        break
      fi
    done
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
    area | require) ;;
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
