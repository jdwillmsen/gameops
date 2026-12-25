#!/usr/bin/env bash
# Builds the Colosseum on a lab from the commands labcourses prints, prints
# the layout JSON the arena director reads (pens, iron-bar gates, arched gates
# and the squad start gate), or runs the director's waves against a lab.
#
# The Colosseum is centred x 0, z -760 on the already-lit flat square: a
# radius-45 fighting floor, twelve mob pens under the stands, three tiers and
# an outer wall of radius 70 with an arched gate on each side. Every area is
# a rebuilt box, so a k8s: target (a world real players build in) is refused
# without --confirm-overwrite.
#
# --colosseum selects the larger arena built by colosseum/colosseum.py instead
# of this one: its layout (colosseum/layout.json) goes to run and boss, and
# build feeds the generator's plan. It stands at its own site (colosseum/README.md),
# so the two arenas can both exist; without the flag nothing about this
# arena changes.
#
# usage: arena.sh [--confirm-overwrite] [--colosseum] [--plan <file>] build <lab>
#        arena.sh layout [--out <file>]
#        arena.sh run <lab> [--tier N] [--waves <file>] [--warriors <names>]
#                            [--timeout <duration>] [--max-live N] [--poll <d>]
#                            [--rally-after <d>] [--rally-every <d>]
#                            [--place-squad=false]
#        arena.sh boss <lab> --mob <id> [--name W] [--event <spawn event>] [--effects "cmd1,cmd2"]
#                            [--runs N] [--timeout <duration>] [--warriors <names>]
#                            [--log <path>] [--trace <path>] [--summary]
#        arena.sh dragon <lab> [--runs N] [--timeout <duration>] [--warriors <names>]
#                            [--tasks-url <name=url,...>] [--summon-fallback]
#                            [--state <path>] [--log <path>] [--status-url <url>]
#        arena.sh reset <lab>
#        arena.sh status <lab> [--warriors <names>]
#   <lab> is the compose service of the local lab, or k8s:<namespace>/<pod>
#   for the cluster lab's server pod.
#
# run drives minecraft/crew/cmd/arenadirector: it opens the squad gate, spawns
# each wave in its pens, counts survivors and stops on the boss, a squad wipe
# or a timeout. It prints one JSON result line (duration, waves cleared,
# warrior deaths, rallies). reset kills only the director's tagged mobs; status
# prints the live wave, boss and warrior counts. A k8s: run needs
# --confirm-overwrite because it puts buffed mobs into the shared world.
#
# boss summons one named mob 10 blocks from the squad, fights it --runs times
# and appends one JSON record per run (outcome killed|wipe|timeout, seconds,
# deaths per warrior) to the --log JSONL, default ~/.local/state/arena-runs.jsonl.
# --effects are effect, damage or event commands, comma separated, run right
# after the summon; each must target only the boss, as @e[name=W...].
# --summary prints runs and median seconds and deaths per boss and effect set
# from the log without fighting. It exits 2 and touches nothing while any
# player outside the crew is online, which is why a k8s: target needs no
# --confirm-overwrite here; one who joins mid-fight stops it, exit 2, with the
# boss killed and the run logged as aborted_player_online.
#
# dragon fights the End's own dragon --runs times and logs the same records as
# boss. It moves the squad to the End and back to where each unit stood, also
# when a run fails or is interrupted; the places are kept in --state until
# then, so the next run returns a squad a killed one left behind. When no dragon is alive the first warrior
# respawns it with end crystals through --tasks-url (token in TASKS_TOKEN); a
# failed respawn stops the series unless --summon-fallback. It removes the End
# crystals so nothing heals it, and clears the exit portal a
# dead dragon leaves lit. It refuses like boss while a non-crew player is on.
#
# Survivors are rallied (teleported to a ring around the first living warrior)
# rally_after seconds after a wave's first spawn, then every rally_every while
# the wave lives; the wave book defaults are 20s and 25s, and each value can be
# overridden with --rally-after/--rally-every. Rallies keep ranged mobs from
# parking at the floor edge outside the warriors' reach. --rally-after 0 turns
# them off; boss waves only rally when the wave sets `rally: true`.
#
# The director also owns the squad's position: before wave one it teleports
# each --warriors name to a start cell on the floor, and it returns a warrior
# that respawns or strays off the floor to that cell. --place-squad=false
# leaves the squad where it is. It also tags each --warriors name
# arena_warrior for the run (the add-on pack's brute hunts that tag) and
# removes the tag on every exit path; worlds without the pack ignore it.
#
# --plan feeds a prebuilt `labcourses arena` output to build instead of
# running the generator from a checkout, for hosts that have no Go toolchain.
#
# Thousands of commands go straight to the server's stdin: send-command per
# line would take an exec each. The server runs about one command per tick
# and buffers the rest, so the script waits for a logged end marker rather
# than for the write to return.
set -euo pipefail

confirm=false
colosseum=false
prebuilt=
out=
usage="usage: arena.sh [--confirm-overwrite] [--colosseum] [--plan <file>] build <lab> | arena.sh layout [--out <file>] | arena.sh run <lab> [--tier N] [--waves <file>] [--warriors <names>] [--timeout <duration>] [--max-live N] [--poll <d>] [--rally-after <d>] [--rally-every <d>] [--place-squad=false] | arena.sh boss <lab> --mob <id> [--name W] [--event <spawn event>] [--effects \"cmd1,cmd2\"] [--runs N] [--timeout <duration>] [--warriors <names>] [--log <path>] [--trace <path>] [--summary] | arena.sh dragon <lab> [--runs N] [--timeout <duration>] [--warriors <names>] [--tasks-url <name=url,...>] [--summon-fallback] [--state <path>] [--log <path>] [--status-url <url>] | arena.sh reset <lab> | arena.sh status <lab> [--warriors <names>]"
while [[ ${1:-} == --* ]]; do
  case $1 in
    --confirm-overwrite) confirm=true ;;
    --colosseum) colosseum=true ;;
    --plan)
      prebuilt=${2:?$usage}
      shift
      ;;
    --out)
      out=${2:?$usage}
      shift
      ;;
    *)
      echo "$usage" >&2
      exit 2
      ;;
  esac
  shift
done

action=${1:?$usage}
shift || true
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../../.." && pwd)
caller_pwd=$(pwd)
go_run() { (cd "$repo" && go run "$@"); }

# go_run changes into the module root, so resolve --waves against the
# directory the operator typed the path in before that happens.
absolutise() {
  if [[ $1 == /* ]]; then printf '%s\n' "$1"; else printf '%s/%s\n' "$caller_pwd" "$1"; fi
}

colosseum_layout="$here/colosseum/layout.json"
if $colosseum && [[ ! -f $colosseum_layout ]]; then
  echo "arena.sh: $colosseum_layout is missing; --colosseum needs a checkout (the job images ship the script without colosseum/)" >&2
  exit 1
fi

# arena_layout prints the layout JSON of the selected arena.
arena_layout() {
  if $colosseum; then cat "$colosseum_layout"; else go_run ./minecraft/crew/cmd/labcourses arena-layout; fi
}

if [[ $action == layout ]]; then
  if [[ -n $out ]]; then
    arena_layout >"$out"
  else
    arena_layout
  fi
  exit 0
fi

case $action in
  run | boss | dragon | reset | status) ;;
  build) ;;
  *)
    echo "$usage" >&2
    exit 2
    ;;
esac

lab=${1:?$usage}
shift || true

if [[ $action != build ]]; then
  case $action in
    run)
      if [[ $lab == k8s:*/* && $confirm != true ]]; then
        echo "arena.sh: $lab is a shared world; a run summons buffed mobs into it. Re-run with --confirm-overwrite to proceed." >&2
        exit 2
      fi
      run_args=()
      while (($#)); do
        case $1 in
          --waves)
            run_args+=(--waves "$(absolutise "${2:?$usage}")")
            shift 2
            ;;
          --waves=*)
            run_args+=("--waves=$(absolutise "${1#--waves=}")")
            shift
            ;;
          *)
            run_args+=("$1")
            shift
            ;;
        esac
      done
      layout=$(mktemp)
      trap 'rm -f "$layout"' EXIT
      arena_layout >"$layout"
      go_run ./minecraft/crew/cmd/arenadirector run --lab "$lab" --layout "$layout" --compose "$here/compose.yaml" "${run_args[@]}"
      ;;
    boss)
      boss_args=()
      while (($#)); do
        case $1 in
          --log)
            boss_args+=(--log "$(absolutise "${2:?$usage}")")
            shift 2
            ;;
          --log=*)
            boss_args+=("--log=$(absolutise "${1#--log=}")")
            shift
            ;;
          --trace)
            boss_args+=(--trace "$(absolutise "${2:?$usage}")")
            shift 2
            ;;
          --trace=*)
            boss_args+=("--trace=$(absolutise "${1#--trace=}")")
            shift
            ;;
          *)
            boss_args+=("$1")
            shift
            ;;
        esac
      done
      layout=$(mktemp)
      trap 'rm -f "$layout"' EXIT
      arena_layout >"$layout"
      go_run ./minecraft/crew/cmd/arenadirector boss --lab "$lab" --layout "$layout" --compose "$here/compose.yaml" "${boss_args[@]}"
      ;;
    dragon)
      dragon_args=()
      while (($#)); do
        case $1 in
          --log)
            dragon_args+=(--log "$(absolutise "${2:?$usage}")")
            shift 2
            ;;
          --state)
            dragon_args+=(--state "$(absolutise "${2:?$usage}")")
            shift 2
            ;;
          --state=*)
            dragon_args+=("--state=$(absolutise "${1#--state=}")")
            shift
            ;;
          --log=*)
            dragon_args+=("--log=$(absolutise "${1#--log=}")")
            shift
            ;;
          *)
            dragon_args+=("$1")
            shift
            ;;
        esac
      done
      go_run ./minecraft/crew/cmd/arenadirector dragon --lab "$lab" --compose "$here/compose.yaml" "${dragon_args[@]}"
      ;;
    reset)
      go_run ./minecraft/crew/cmd/arenadirector reset --lab "$lab" --compose "$here/compose.yaml" "$@"
      ;;
    status)
      go_run ./minecraft/crew/cmd/arenadirector status --lab "$lab" --compose "$here/compose.yaml" "$@"
      ;;
  esac
  exit 0
fi

if [[ $lab == k8s:*/* ]]; then
  if ! $confirm; then
    echo "arena.sh: $lab is a shared world; building the arena replaces everything in its boxes. Re-run with --confirm-overwrite to proceed." >&2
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

plan=$(mktemp)
trap 'rm -f "$plan"' EXIT
if [[ -n $prebuilt ]]; then
  cp "$prebuilt" "$plan"
elif $colosseum; then
  gen=$(mktemp -d)
  trap 'rm -rf "$gen" "$plan"' EXIT
  python3 "$here/colosseum/colosseum.py" "$gen" >/dev/null
  cp "$gen/plan.txt" "$plan"
else
  (cd "$here/../../.." && go run ./minecraft/crew/cmd/labcourses arena) >"$plan"
fi

mapfile -t areas < <(sed -n 's/^# area //p' "$plan")
started=$(date -u +%Y-%m-%dT%H:%M:%SZ)

for i in "${!areas[@]}"; do
  read -r x0 z0 x1 z1 <<<"${areas[$i]}"
  cmd tickingarea add "$x0" 0 "$z0" "$x1" 0 "$z1" "crew-arena-$i"
done
cleanup_areas() {
  for i in "${!areas[@]}"; do cmd tickingarea remove "crew-arena-$i" || true; done
}
trap 'cleanup_areas; rm -f "$plan"' EXIT

# A loaded column answers testforblock with its coordinates; an unloaded one
# says "outside of the world".
for a in "${areas[@]}"; do
  read -r x0 z0 _ _ <<<"$a"
  for try in $(seq 1 60); do
    cmd testforblock "$x0" 319 "$z0" air
    sleep 2
    if logged "at $x0,319,$z0"; then break; fi
    if ((try == 60)); then
      echo "arena.sh: chunks at $x0,$z0 never loaded" >&2
      exit 1
    fi
  done
done

# The pens are carved air spaces between fills; a pause lets any entity that
# was left in a previous arena settle before the rebuild overwrites its cell.
sleep 10

read -r mx mz _ _ <<<"${areas[0]}"
marker="testforblock $mx 318 $mz air"
{ grep -v '^#' "$plan"; echo "$marker"; } >"$plan.cmds"
lines=$(wc -l <"$plan.cmds")
copy_in "$plan.cmds" /tmp/crew-arena.txt
rm -f "$plan.cmds"
# shellcheck disable=SC2016 # expands inside the server container, not here
"${exec_prefix[@]}" sh -c 'PID=$(find /proc -mindepth 2 -maxdepth 2 -name exe -lname "/data/bedrock_server-*" -printf "%h" -quit); cat /tmp/crew-arena.txt > "$PID/fd/0"; rm /tmp/crew-arena.txt'

# About 20 commands a second; allow a generous margin before giving up.
deadline=$((SECONDS + lines / 5 + 120))
until logged "at $mx,318,$mz"; do
  if ((SECONDS > deadline)); then
    echo "arena.sh: end marker not seen after $lines commands" >&2
    exit 1
  fi
  sleep 5
done

# Not failures: "0 blocks filled" where a rebuild lays the same block twice,
# the probes' unloaded columns, and the areas nobody added that the console
# tools remove to mark their replies.
errors=$(server_logs "$started" | grep ERROR | grep -cv -e '] 0 blocks filled' -e 'outside of the world' -e 'already exists' \
  -e 'No ticking areas named crew-reply-' -e 'No ticking areas named arenarepair-probe-' || true)
echo "arena.sh: built arena ($lines commands, $errors errors)"
((errors == 0))
