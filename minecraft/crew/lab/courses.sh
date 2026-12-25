#!/usr/bin/env bash
# Builds a crew test field on a lab from the commands labcourses prints:
#   grounds  work yards east of the spawn hub (x 150..293, z -500..-357)
#   courses  physics, shapes and numbered pads west of it (x -294..-151)
#   trees    fixed oaks, natural species, swamp, nursery beyond the courses
#            (x -444..-301, z -500..-357)
#   works    rails, boats, arena, gates, climbing, bridges south of the
#            grounds (x 150..293, z -200..-57)
#   fixtures only what fieldtest.sh's gather and fell cases use up: the grove
#            and quarry, the fixed and dense oaks, and the chests they fill
#   signs    name-tag labels at spawn, the hub's gates and the fields
#   gallery  every blueprint on a numbered pad east of the arenas
#            (x 304..439, z -860..-697), crew lab only
#
# usage: courses.sh [--confirm-overwrite] [--plan <file>] <lab> grounds|courses|trees|works|fixtures|signs|gallery|blueprint <args...>
#   <lab> is the compose service of the local lab, or k8s:<namespace>/<pod>
#   for the cluster lab's server pod.
#
# --plan feeds a prebuilt `labcourses <field>` output instead of running the
# generator from a checkout, for hosts that have no Go toolchain (the nightly
# rebuild job, see nightly.sh).
#
# A field replaces everything in its box from the floor up, so a k8s: target
# (a world real players build in) is refused without --confirm-overwrite.
#
# Thousands of commands go straight to the server's stdin: send-command per
# line would take an exec each. The server runs about one command per tick
# and buffers the rest, so the script waits for a logged end marker rather
# than for the write to return.
set -euo pipefail

confirm=false
prebuilt=
usage="usage: courses.sh [--confirm-overwrite] [--plan <file>] <lab> grounds|courses|trees|works|fixtures|signs|gallery|blueprint <args...>"
while [[ ${1:-} == --* ]]; do
  case $1 in
    --confirm-overwrite) confirm=true ;;
    --plan)
      prebuilt=${2:?$usage}
      shift
      ;;
    *)
      echo "$usage" >&2
      exit 2
      ;;
  esac
  shift
done

lab=${1:?$usage}
field=${2:?$usage}
shift 2
generator_args=("$field" "$@")
here=$(cd "$(dirname "$0")" && pwd)

# The gallery clears its box from the floor up and only the crew lab keeps that
# ground free for it.
if [[ $field == gallery && $lab != lab && $lab != k8s:jdwillmsen-prd/jdwillmsen-crew-lab-prd-minecraft-bedrock-0 ]]; then
  echo "courses.sh: the gallery is only built on the crew lab, not on $lab" >&2
  exit 2
fi

if [[ $lab == k8s:*/* ]]; then
  if ! $confirm; then
    echo "courses.sh: $lab is a shared world; building $field replaces everything in its box. Re-run with --confirm-overwrite to proceed." >&2
    exit 2
  fi
  target=${lab#k8s:}
  ns=${target%%/*}
  pod=${target#*/}
  exec_prefix=(kubectl -n "$ns" exec "$pod" --)
  copy_in() { kubectl -n "$ns" cp "$1" "$pod:$2"; }
  server_logs() { kubectl -n "$ns" logs "$pod" --since-time="$1"; }
else
  compose=(docker compose -f "$here/compose.yaml")
  exec_prefix=("${compose[@]}" exec -T "$lab")
  copy_in() { "${compose[@]}" cp "$1" "$lab:$2"; }
  server_logs() { "${compose[@]}" logs --no-log-prefix --since "$1" "$lab"; }
fi

cmd() { "${exec_prefix[@]}" send-command "$@" >/dev/null; }

# Reads the whole log rather than using grep -q: under pipefail an early exit
# kills the log reader with SIGPIPE, and the failed pipeline reads as no match
# whenever the server keeps logging after the line.
logged() { server_logs "$started" | grep -F "$1" >/dev/null; }

# Copies the log since $started to $plan.log. A log that cannot be read looks
# just like a server that never answers, or a build without errors, so that
# ends the script. The retries ride out a short API error.
require_log() {
  local err try
  for try in 1 2 3; do
    if err=$(server_logs "$started" 2>&1 >"$plan.log"); then return; fi
    if ((try < 3)); then sleep 2; fi
  done
  echo "courses.sh: cannot read the server log since $started: $err" >&2
  exit 1
}

plan=$(mktemp)
trap 'rm -f "$plan" "$plan.log"' EXIT
if [[ -n $prebuilt ]]; then
  cp "$prebuilt" "$plan"
else
  (cd "$here/../../.." && go run ./minecraft/crew/cmd/labcourses "${generator_args[@]}") >"$plan"
fi

mapfile -t areas < <(sed -n 's/^# area //p' "$plan")
started=$(date -u +%Y-%m-%dT%H:%M:%SZ)
require_log

for i in "${!areas[@]}"; do
  read -r x0 z0 x1 z1 <<<"${areas[$i]}"
  cmd tickingarea add "$x0" 0 "$z0" "$x1" 0 "$z1" "crew-course-$i"
done
cleanup_areas() {
  for i in "${!areas[@]}"; do cmd tickingarea remove "crew-course-$i" || true; done
}
trap 'cleanup_areas; rm -f "$plan" "$plan.log"' EXIT

# A loaded column answers testforblock with its coordinates; an unloaded one
# says "outside of the world".
for a in "${areas[@]}"; do
  read -r x0 z0 x1 z1 <<<"$a"
  # An area loads a few chunks at a time, so one corner says little about the
  # rest of it.
  for corner in "$x0 $z0" "$x1 $z0" "$x0 $z1" "$x1 $z1"; do
    read -r x z <<<"$corner"
    for try in $(seq 1 60); do
      cmd testforblock "$x" 319 "$z" air
      sleep 2
      if logged "at $x,319,$z"; then break; fi
      if ((try == 60)); then
        echo "courses.sh: chunks at $x,$z never loaded" >&2
        exit 1
      fi
    done
  done
done

# Entities load after their chunk's blocks; without this pause the pens'
# kill-before-summon misses the old animals and every rebuild adds more.
sleep 15

# The probes' own unloaded replies are behind us: from here on "outside of the
# world" means part of the plan was not built. Whole seconds: the pause has
# put those replies well behind, and BusyBox date has no fractions.
started=$(date -u +%Y-%m-%dT%H:%M:%SZ)
require_log

read -r mx mz _ _ <<<"${areas[0]}"
marker="testforblock $mx 318 $mz air"
{ grep -v '^#' "$plan"; echo "$marker"; } >"$plan.cmds"
lines=$(wc -l <"$plan.cmds")
copy_in "$plan.cmds" /tmp/crew-course.txt
rm -f "$plan.cmds"
# shellcheck disable=SC2016 # expands inside the server container, not here
"${exec_prefix[@]}" sh -c 'PID=$(find /proc -mindepth 2 -maxdepth 2 -name exe -lname "/data/bedrock_server-*" -printf "%h" -quit); cat /tmp/crew-course.txt > "$PID/fd/0"; rm /tmp/crew-course.txt'

# About 20 commands a second; allow a generous margin before giving up.
deadline=$((SECONDS + lines / 5 + 120))
until logged "at $mx,318,$mz"; do
  if ((SECONDS > deadline)); then
    echo "courses.sh: end marker not seen after $lines commands" >&2
    exit 1
  fi
  sleep 5
done

# Not failures: "0 blocks filled" (an air-on-air fill), "No targets matched"
# (a first build has no animals to kill), and a
# natural tree that grew too big for its spot (the game picks each tree's
# size at random, so now and then one does not fit).
# Only replies to this build count: lines up to its end marker, and only
# untagged ones. A console command's reply follows "ERROR]" directly, while
# packs and subsystems tag theirs ([Scripting], [Log], ...), and a script error
# in the unit kit says nothing about the field. The server never echoes a
# command, so an untagged reply to someone else's command in the same window
# still counts. The console tools mark their replies by removing areas nobody
# added, and those refusals are not the build's either.
require_log
errors=$(awk -v end="at $mx,318,$mz." '!done { print } index($0, end) { done = 1 }' "$plan.log" |
  grep -a 'ERROR\] [^[]' |
  grep -cv -e '] 0 blocks filled' -e 'already exists' -e 'No targets matched selector' -e 'Feature could not be placed' \
    -e 'No ticking areas named crew-reply-' -e 'No ticking areas named arenarepair-probe-' || true)
echo "courses.sh: built $field ($lines commands, $errors errors)"
((errors == 0))
