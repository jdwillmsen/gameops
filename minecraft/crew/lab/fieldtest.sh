#!/usr/bin/env bash
# Drives idle crew units through the lab's test fields and reports one line per
# case. Run it after the fields are built (courses.sh); --reset rebuilds one
# first.
#
# usage: fieldtest.sh [--list] [--units crew-04,crew-05]
#                      [--borrow --confirm-overwrite]
#                      [--reset grounds|courses|trees|works --confirm-overwrite]
#                      k8s:<namespace> [case-glob] [timeout-s]
#   case-glob  bash glob over case names, default '*' (for example 'drops-*')
#   timeout-s  how long each task may run before it is cancelled, default 300
#   --list     prints the case names matching the glob and exits, touching nothing
#
# Output, one line per case as it finishes:
#   <case> <unit> <pass|fail|could-not-run> <reason> <seconds>
# then "summary pass=N fail=M could-not-run=L units=K seconds=S". pass counts
# the cases that did what the table expects, refusals included, and a note says
# how many of them were refusals. A case that
# could not run was not tested, for the reason given: it lies outside the lab
# square, the unit lacks the tool, no unit was free or the run was stopped.
# Exit 0 only when every selected case passed, 1 when any failed, 3 when none
# failed but some could not run, 4 when a borrowed unit could not be restored,
# 2 for bad arguments. Reasons contain no spaces.
#
# The gather and fell cases need a pickaxe or an axe, and on the lab every
# gatherer is on a work plan. --borrow runs them on the idle builder instead,
# after the other cases: it rebuilds what they mine and fell, holds the builder
# in survival with the unit kit's kit_survival tag, gives it the tools it
# lacks (and dirt to pillar with), and on every way out removes the tag, clears those and checks
# the builder is back in creative with its own items. A pass there does not
# check a gatherer's own kit or work plan. A run killed with SIGKILL cannot
# restore the builder; the next run says so instead of borrowing it.
#
# Only units that join the lab server itself are considered.
# Warriors are left out unless --units names them: one breaks off a task to
# fight, so its result says nothing about the field. Menders are never used,
# even when named: their home is outside the lab square.
# Only idle units are used (nothing queued or running, and nobody else has
# touched them for FIELDTEST_QUIET_S seconds, default 120), one case at a time per
# unit; a unit that turns out busy is dropped and its case goes to another.
# --borrow waits out that window for its builder when nothing is queued on it.
# Tasks this script did not start are never cancelled. A goto is also checked
# on the server (querytarget), because "done" only says the unit believes it
# arrived. A unit standing outside the lab square cannot be walked anywhere, so
# its case goes to another. The token is held in a shell variable, never printed or written to
# disk. On a timeout, an error or INT/TERM, every task this run started that is
# still going is cancelled and the port-forwards are killed. A unit whose case
# fails or is refused as expected is teleported to the hub, so the next case does
# not start from where it was left.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)

# One case per line: name|pre|task|expect
#   pre     "x y z" to goto first (a case that needs the unit already at a
#           field, or on one side of an obstacle), or empty
#   task    "goto x y z" or a template JSON object
#   expect  done, or failed: the planner must refuse with "no path". Any other
#           failure, a timeout or a death included, still fails the case.
# A goto that is expected to be done is also verified on the server. Cells are
# standing positions: feet y, so one above the block's top surface.
# Fields: trees at x -444..-301, courses at x -294..-151, grounds at x
# 150..293 and works south of grounds at z -200..-57; cell (i,j) starts at
# x0+6+46i, z0+6+46j with z0 -200 for works and -500 for the rest.
cases_table() {
  cat <<'EOF'
# courses: drops cell (-288,-494)
drops-ledge-1||goto -284 65 -488|done
drops-ledge-2||goto -278 66 -488|done
drops-ledge-3||goto -272 67 -488|done
drops-ledge-4||goto -266 68 -488|done
drops-trench-1|-286 64 -477|goto -284 64 -477|done
drops-trench-2|-279 64 -477|goto -275 64 -477|done
drops-trench-3|-272 64 -477|goto -266 64 -477|done
drops-trench-4|-265 64 -477|goto -259 64 -477|done
drops-step-1||goto -285 65 -469|done
drops-step-2||goto -282 66 -469|done
drops-step-3||goto -279 67 -469|done
drops-step-4||goto -276 68 -469|done
# The planner refuses a jump where a miss would hurt the unit. Both start on top
# of step 4, so an unbuilt course or a boxed-in start is not taken for that.
drops-step-5|-276 68 -469|goto -273 69 -469|failed
drops-step-6|-276 68 -469|goto -270 70 -469|failed
# courses: shapes cell (-196,-494)
shapes-slab-bottom||goto -193 64 -490|done
shapes-slab-top||goto -191 65 -490|done
shapes-slab-ramp||goto -177 67 -490|done
shapes-stairs||goto -193 67 -482|done
shapes-door-closed||goto -192 64 -470|done
shapes-door-open||goto -176 64 -470|done
shapes-trapdoor||goto -192 64 -464|done
shapes-carpet||goto -193 64 -460|done
shapes-snow||goto -187 64 -460|done
# courses: numbered pads
pad-01||goto -277 64 -437|done
pad-07||goto -231 64 -419|done
pad-13||goto -268 64 -382|done
# grounds: work yards. The quarry's lower layers are deepslate, so its stone is
# out of reach from the ground: the case starts on the steps up its north face.
gather-cobble-quarry|214 69 -487|{"template":"gather_and_deposit","item":"cobblestone","qty":16,"area":{"min":{"x":210,"y":64,"z":-486},"max":{"x":233,"y":79,"z":-463}},"chest":{"x":160,"y":64,"z":-440}}|done
gather-oak-grove|153 64 -470|{"template":"gather_and_deposit","item":"oak_log","qty":12,"area":{"min":{"x":156,"y":64,"z":-494},"max":{"x":195,"y":76,"z":-455}},"chest":{"x":164,"y":64,"z":-440}}|done
haul-storage|158 64 -446|{"template":"haul","items":{"cobblestone":8,"oak_log":8},"from":[{"x":162,"y":64,"z":-444}],"to":{"x":168,"y":64,"z":-440}}|done
# trees: fixed oaks 1-3 in cell (0,0), each confined to its own trunk, into
# the lumber yard's first chest; then the dense wood in cell (0,1). Each oak is
# asked for one log fewer than its trunk holds: a drop can lodge in the canopy.
# The third is asked for 8, which takes the full 2-block pillar. A drop can
# lodge in the leaves and leave it one short, so repeat a miss before calling it
# a failure.
fell-oak-1|-430 64 -498|{"template":"gather_and_deposit","item":"oak_log","qty":3,"area":{"min":{"x":-435,"y":64,"z":-491},"max":{"x":-425,"y":70,"z":-481}},"chest":{"x":-388,"y":64,"z":-398}}|done
fell-oak-2|-418 64 -498|{"template":"gather_and_deposit","item":"oak_log","qty":5,"area":{"min":{"x":-423,"y":64,"z":-491},"max":{"x":-413,"y":72,"z":-481}},"chest":{"x":-388,"y":64,"z":-398}}|done
fell-oak-3|-406 64 -498|{"template":"gather_and_deposit","item":"oak_log","qty":8,"area":{"min":{"x":-411,"y":64,"z":-491},"max":{"x":-401,"y":80,"z":-481}},"chest":{"x":-388,"y":64,"z":-398}}|done
fell-dense-wood|-420 64 -452|{"template":"gather_and_deposit","item":"oak_log","qty":8,"area":{"min":{"x":-438,"y":64,"z":-448},"max":{"x":-399,"y":76,"z":-409}},"chest":{"x":-388,"y":64,"z":-398}}|done
# works: bridges cell (2,1), north to south over the 3-, 2- and 1-wide decks
bridge-3-wide|253 64 -140|goto 253 64 -117|done
bridge-2-wide|258 64 -140|goto 258 64 -117|done
bridge-1-wide|263 64 -140|goto 263 64 -117|done
# works: climbing cell (1,1), the landing at y 76 puts feet at 77
climb-landing||goto 211 77 -142|done
# works: gates cell (0,1), north to south through row 0's iron door
gate-door|161 64 -142|goto 161 64 -138|done
EOF
}

# The reason a unit gives when the planner will not take it there, as
# await_task spells it.
refusal=walking_to_the_goal:_no_path

case_names=()
declare -A case_pre case_task case_expect

load_cases() {
  local name pre task expect
  while IFS='|' read -r name pre task expect; do
    [[ -z $name || $name == \#* ]] && continue
    case_names+=("$name")
    case_pre[$name]=$pre
    case_task[$name]=$task
    case_expect[$name]=${expect:-done}
  done < <(cases_table)
}

# Prints the JSON body for a task spec: a "goto x y z" shorthand or raw JSON.
task_body() {
  local spec=$1 x y z
  if [[ $spec == goto\ * ]]; then
    read -r _ x y z <<<"$spec"
    printf '{"template":"goto","to":{"x":%s,"y":%s,"z":%s}}' "$x" "$y" "$z"
  else
    printf '%s' "$spec"
  fi
}

# Prints "x y z" for a goto spec and nothing for any other template.
goto_target() {
  [[ $1 == goto\ * ]] && echo "${1#goto }"
  return 0
}

# Echoes the names matching a glob, in table order.
select_cases() {
  local glob=$1 n
  for n in "${case_names[@]}"; do
    # shellcheck disable=SC2053 # the glob is the point
    [[ $n == $glob ]] && echo "$n"
  done
  return 0
}

# Reads "pod/<name>" lines and prints the crew lab's server pod. The namespace
# holds other worlds too, and this script runs console commands and field
# rebuilds, so nothing but the lab may match even when the lab pod is gone.
lab_pod() {
  sed -n 's|^pod/||; /crew-lab.*minecraft-bedrock-0$/p' | head -1
}

die() {
  echo "fieldtest.sh: $*" >&2
  exit 1
}

usage_exit() {
  echo "fieldtest.sh: $*" >&2
  echo "usage: fieldtest.sh [--list] [--units a,b] [--borrow --confirm-overwrite] [--reset grounds|courses|trees|works --confirm-overwrite] k8s:<namespace> [case-glob] [timeout-s]" >&2
  exit 2
}

parse_args() {
  list=false borrow=false reset="" confirm=false only_units="" mode="" glob='*' timeout=300
  local positional=()
  while (($#)); do
    case $1 in
      --list) list=true ;;
      --confirm-overwrite) confirm=true ;;
      --borrow) borrow=true ;;
      --reset)
        (($# >= 2)) || usage_exit "--reset needs grounds, courses, trees or works"
        reset=$2
        shift
        ;;
      --units)
        (($# >= 2)) || usage_exit "--units needs a comma-separated list"
        only_units=$2
        shift
        ;;
      -*) usage_exit "unknown option $1" ;;
      *) positional+=("$1") ;;
    esac
    shift
  done
  if [[ -n $reset && $reset != grounds && $reset != courses && $reset != trees && $reset != works ]]; then
    usage_exit "--reset wants grounds, courses, trees or works, got '$reset'"
  fi
  if [[ -n $reset ]] && ! $confirm; then
    usage_exit "--reset replaces a field in the shared world; add --confirm-overwrite"
  fi
  if $borrow && ! $confirm; then
    usage_exit "--borrow rebuilds the grove, quarry and oaks in the shared world; add --confirm-overwrite"
  fi
  if [[ -n $only_units && ! $only_units =~ ^crew-[0-9]+(,crew-[0-9]+)*$ ]]; then
    usage_exit "--units wants names like crew-04,crew-05"
  fi
  if $list; then
    glob=${positional[0]:-*}
    return 0
  fi
  ((${#positional[@]} >= 1 && ${#positional[@]} <= 3)) || usage_exit "want k8s:<namespace> [case-glob] [timeout-s]"
  mode=${positional[0]}
  [[ $mode == k8s:* ]] || usage_exit "want k8s:<namespace>, got '$mode'"
  ns=${mode#k8s:}
  [[ $ns =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ ]] || usage_exit "k8s:<namespace> needs a valid namespace, got '$ns'"
  glob=${positional[1]:-*}
  timeout=${positional[2]:-300}
  if [[ ! $timeout =~ ^[0-9]+$ ]] || ((timeout == 0)); then
    usage_exit "timeout-s must be a positive integer, got '$timeout'"
  fi
}

# Road geometry of the four fields. The three southern fields share their row
# spacing; works sits south of the grounds and has its own rows. Horizontal
# roads run between the cell rows, each field has a vertical road on its hub
# side, and everything on them is clear ground.
south_road_zs=(-498 -452 -406 -360)
works_road_zs=(-198 -152 -106 -60)
lane_z=-438
works_row_z=-198

# A unit's field, from its x and z: works is south of grounds and trees west
# of courses, so x alone cannot tell the east fields apart.
side_of() {
  local x=$1 z=$2
  if ((x >= 150)); then
    if ((z >= -279)); then echo works; else echo grounds; fi
  elif ((x <= -295)); then echo trees
  elif ((x <= -151)); then echo courses
  else echo hub
  fi
}

road_rows() {
  if [[ $1 == works ]]; then echo "${works_road_zs[*]}"; else echo "${south_road_zs[*]}"; fi
}

nearest_road_z() {
  local field=$1 z=$2 best r
  local -a rows
  read -ra rows <<<"$(road_rows "$field")"
  best=${rows[0]}
  for r in "${rows[@]}"; do
    if (($(abs $((z - r))) < $(abs $((z - best))))); then best=$r; fi
  done
  echo "$best"
}
abs() { echo "${1#-}"; }

# The fields form a chain: trees - courses - hub - grounds - works. A crossing
# leaves each field on this side's vertical road and enters the next on its
# own; grounds and works share the x 201 column of the road and path south,
# the first that stays 200 blocks clear of the hub all the way.
chain_index() {
  case $1 in
    trees) echo 0 ;;
    courses) echo 1 ;;
    hub) echo 2 ;;
    grounds) echo 3 ;;
    works) echo 4 ;;
  esac
}

chain_next() {
  case $1:$2 in
    trees:*) echo courses ;;
    courses:1) echo hub ;;
    courses:-1) echo trees ;;
    hub:1) echo grounds ;;
    hub:-1) echo courses ;;
    grounds:1) echo works ;;
    grounds:-1) echo hub ;;
    works:*) echo grounds ;;
  esac
}

# The vertical road a field leaves or enters on, for direction 1 (toward works)
# or -1 (toward trees).
port_x() {
  case $1:$2 in
    trees:*) echo -303 ;;
    courses:1) echo -154 ;;
    courses:-1) echo -291 ;;
    grounds:1) echo 201 ;;
    grounds:-1) echo 152 ;;
    works:*) echo 201 ;;
  esac
}

# The row a crossing between two fields runs along.
cross_z() {
  case $1:$2 in
    trees:courses | courses:trees) echo "$lane_z" ;;
    courses:hub | hub:courses | hub:grounds | grounds:hub) echo "$lane_z" ;;
    grounds:works | works:grounds) echo "$works_row_z" ;;
  esac
}

route_last=""
emit_point() {
  [[ $1 == "$route_last" ]] && return 0
  echo "$1"
  route_last=$1
}

# Prints the waypoints "x z" from the unit's position "px pz" to the road
# point beside the destination "dx dz", one per line. The destination itself
# is left to the task. A unit only knows the terrain near it and fields are full
# of solid blocks, so it travels along roads rather than in a straight line.
route() {
  local px=$1 pz=$2 dx=$3 dz=$4 ps ds dir f next bz ex row zrp zrd
  route_last=""
  ps=$(side_of "$px" "$pz")
  ds=$(side_of "$dx" "$dz")
  if [[ $ps == "$ds" && $ps != hub ]] &&
    (($(abs $((px - dx))) <= 64 && $(abs $((pz - dz))) <= 64)); then
    return 0
  fi
  if [[ $ps == "$ds" ]]; then
    if [[ $ps == hub ]]; then
      emit_point "$px $lane_z"
      return 0
    fi
    zrp=$(nearest_road_z "$ps" "$pz")
    zrd=$(nearest_road_z "$ps" "$dz")
    emit_point "$px $zrp"
    emit_point "$(port_x "$ps" 1) $zrp"
    emit_point "$(port_x "$ps" 1) $zrd"
    emit_point "$dx $zrd"
    return 0
  fi

  if (($(chain_index "$ps") < $(chain_index "$ds"))); then dir=1; else dir=-1; fi
  # Leave the source field: locally out to a road row, along it to the port,
  # then up or down the port to the crossing.
  if [[ $ps == hub ]]; then
    emit_point "$px $lane_z"
  else
    zrp=$(nearest_road_z "$ps" "$pz")
    emit_point "$px $zrp"
    emit_point "$(port_x "$ps" "$dir") $zrp"
  fi

  # Cross each field in turn. An intermediate field is crossed on the road row
  # nearest the destination, so most of the final approach is already behind it.
  f=$ps
  while [[ $f != "$ds" ]]; do
    next=$(chain_next "$f" "$dir")
    bz=$(cross_z "$f" "$next")
    if [[ $f != hub ]]; then
      emit_point "$(port_x "$f" "$dir") $bz"
    fi
    if [[ $next != hub ]]; then
      ex=$(port_x "$next" "$(( -dir ))")
      emit_point "$ex $bz"
      if [[ $next != "$ds" ]]; then
        row=$(nearest_road_z "$next" "$dz")
        emit_point "$ex $row"
        emit_point "$(port_x "$next" "$dir") $row"
      fi
    fi
    f=$next
  done

  if [[ $ds != hub ]]; then
    zrd=$(nearest_road_z "$ds" "$dz")
    emit_point "$(port_x "$ds" "$(( -dir ))") $zrd"
    emit_point "$dx $zrd"
  fi
}

# A unit refuses a goto outside the lab square, so one standing outside it
# cannot walk back by itself.
inside_lab() {
  (($1 >= -500 && $1 <= 499 && $2 >= -500 && $2 <= 499))
}

# A pause between polls, in seconds. Only the unit test sets FIELDTEST_POLL_S,
# to stop its stand-ins being waited on in real time.
nap() { sleep "${FIELDTEST_POLL_S:-$1}"; }

# Sourced by the unit test: stop before touching a cluster.
if [[ ${FIELDTEST_LIB:-} == 1 ]]; then
  load_cases
  # shellcheck disable=SC2317 # exit covers the script being run, not sourced
  return 0 2>/dev/null || exit 0
fi

load_cases
parse_args "$@"
mapfile -t selected < <(select_cases "$glob")
if $list; then
  ((${#selected[@]})) || { echo "fieldtest.sh: no case matches '$glob'" >&2; exit 1; }
  printf '%s\n' "${selected[@]}"
  exit 0
fi
((${#selected[@]})) || { echo "fieldtest.sh: no case matches '$glob'" >&2; exit 2; }

tmp=$(mktemp -d)
pids=()
declare -A port_of name_of plan_of
ran=false summarised=false npass=0 nfail=0 ncnr=0 nrefused=0 units_used=0
borrow_unit="" borrowed="" restore_failed=false
given=()
started=$SECONDS

# The header goes through stdin so the token is not in the process list.
api() {
  local port=$1 path=$2
  shift 2
  printf 'Authorization: Bearer %s' "$token" |
    curl -sS --fail-with-body --max-time 10 -H @- "$@" "http://127.0.0.1:$port$path"
}

declare -A job_pid=() job_case=()
pending=() tool_pending=()

# A case's result line, counted in the summary.
record() {
  echo "$1"
  [[ $1 != *" pass refused_as_expected "* ]] || nrefused=$((nrefused + 1))
  case $1 in
    *" pass "*) npass=$((npass + 1)) ;;
    *" could-not-run "*) ncnr=$((ncnr + 1)) ;;
    *) nfail=$((nfail + 1)) ;;
  esac
}

could_not_run() {
  local why=$1 c
  shift
  for c in "$@"; do record "$c - could-not-run $why 0"; done
}

summary() {
  summarised=true
  if [[ -n $borrow_unit ]] && $borrowed_any; then
    echo "note: gather and fell cases ran on $borrow_unit, a builder held in survival with given tools;" \
      "they do not check a gatherer's own kit or work plan"
  fi
  ((nrefused == 0)) || echo "note: $nrefused of the passes are refusals the case expects, not walks"
  echo "summary pass=$npass fail=$nfail could-not-run=$ncnr units=$units_used seconds=$((SECONDS - started))"
}
borrowed_any=false

# The server console. The answer is not readable from here, so anything that
# matters is checked against the unit's own report afterwards.
console() {
  kubectl -n "$ns" exec -c "$ctr" "$pod" -- send-command "$*" >/dev/null 2>&1
}

unit_state() { api "${port_of[$1]}" /v1/state 2>/dev/null; }

has_item() { jq -e --arg n "$2" 'any(.state.inventory[]; .name == $n)' >/dev/null <<<"$1"; }

# Whether a tool can be used: only the hotbar is in reach.
in_hotbar() { jq -e --arg n "$2" 'any(.state.inventory[]; .name == $n and .slot < 9)' >/dev/null <<<"$1"; }

# "name count" per item carried, one line each.
item_counts() {
  jq -r '.state.inventory | group_by(.name)[] | "\(.[0].name) \(map(.count) | add)"' <<<"$1"
}

session_of() { jq -r '.session_id // ""' <<<"$1"; }

# Seconds the unit kit is given to act on a tag: it runs every 2 s.
kit_wait=${FIELDTEST_KIT_WAIT_S:-6}

lend=(iron_pickaxe iron_axe)
# Dirt is what it pillars up with to reach the top of a tall trunk. It is used
# up as it works, so it is topped up to this many and not counted among the
# unit's own items.
pillar_dirt=16

count_of() { item_counts "$1" | awk -v n="$2" '$1 == n { c = $2 } END { print c + 0 }'; }

# Dirt handed out so far. A file, because a case tops up from its own subshell.
dirt_given() { awk '{ n += $1 } END { print n + 0 }' "$tmp/dirt"; }

# Puts the borrowed unit in survival with the given tools, again if it has
# reconnected and lost them. Sets hold_err.
hold_ready() {
  local unit=$1 name=${name_of[$1]} state tool try have
  state=$(unit_state "$unit") || { hold_err=borrow_unit_unreadable; return 1; }
  # Sent even when it reads as survival: just after a reconnect it can read so
  # while the tag is gone and the kit is about to put it back in creative.
  if ! console "tag $name add kit_survival" || ! console "gamemode survival $name"; then
    hold_err=console_command_failed
    return 1
  fi
  if [[ $(jq -r .state.creative <<<"$state") != false ]]; then
    sleep "$kit_wait"
    state=$(unit_state "$unit") || { hold_err=borrow_unit_unreadable; return 1; }
    [[ $(jq -r .state.creative <<<"$state") == false ]] ||
      { hold_err=kit_survival_tag_had_no_effect; return 1; }
  fi
  for tool in ${given[@]+"${given[@]}"}; do
    has_item "$state" "$tool" || console "give $name $tool 1" || { hold_err=console_command_failed; return 1; }
  done
  have=$(count_of "$state" dirt)
  if ((have < pillar_dirt)); then
    console "give $name dirt $((pillar_dirt - have))" || { hold_err=console_command_failed; return 1; }
    echo "$((pillar_dirt - have))" >>"$tmp/dirt"
  fi
  for ((try = 0; try < 10; try++)); do
    state=$(unit_state "$unit") || { hold_err=borrow_unit_unreadable; return 1; }
    if in_hotbar "$state" iron_pickaxe && in_hotbar "$state" iron_axe && in_hotbar "$state" dirt; then return 0; fi
    nap 1
  done
  hold_err=tools_not_in_hotbar
  return 1
}

# Takes the unit for the tool cases. Sets borrow_err; anything changed is
# undone by restore, which every way out calls.
borrow_start() {
  local unit=$1 name=${name_of[$1]} state tool
  [[ ${plan_of[$unit]} != true ]] || { borrow_err=borrow_unit_has_a_work_plan; return 1; }
  idle "${port_of[$unit]}" "$unit" || { borrow_err=borrow_unit_busy; return 1; }
  state=$(unit_state "$unit") || { borrow_err=borrow_unit_unreadable; return 1; }
  [[ $(jq -r .state.spawned <<<"$state") == true ]] || { borrow_err=borrow_unit_not_in_the_world; return 1; }
  # Survival before we touch it means an earlier run or a person holds it, and
  # what it carries is not safely its own.
  [[ $(jq -r .state.creative <<<"$state") == true ]] || { borrow_err=borrow_unit_is_already_in_survival; return 1; }
  jq -e '.state.position | .[0] >= -500 and .[0] < 500 and .[2] >= -500 and .[2] < 500' >/dev/null <<<"$state" ||
    { borrow_err=borrow_unit_stands_outside_the_lab_square; return 1; }
  item_counts "$state" >"$tmp/items"
  home=$(jq -r '.state.position | "\(.[0]) \(.[1] - 1.62) \(.[2])"' <<<"$state")
  home_session=$(session_of "$state")
  own_dirt=$(count_of "$state" dirt)
  : >"$tmp/dirt"
  given=()
  for tool in "${lend[@]}"; do
    has_item "$state" "$tool" || given+=("$tool")
  done
  borrowed=$unit
  echo "fieldtest.sh: borrowing $unit ($name)" >&2
  hold_ready "$unit" || { borrow_err=$hold_err; return 1; }
}

# Whether the unit is as it was borrowed. Prints what is not.
restored() {
  local unit=$1 state item count now tool
  state=$(unit_state "$unit") || { echo "its state cannot be read"; return 1; }
  [[ $(jq -r .state.creative <<<"$state") == true ]] || { echo "not in creative"; return 1; }
  for tool in ${given[@]+"${given[@]}"}; do
    ! has_item "$state" "$tool" || { echo "still holds the given $tool"; return 1; }
  done
  if ((own_dirt == 0 && $(dirt_given) > 0)) && has_item "$state" dirt; then
    echo "still holds the given dirt"
    return 1
  fi
  while read -r item count; do
    # It eats while it works.
    [[ $item != bread && $item != dirt ]] || continue
    now=$(count_of "$state" "$item")
    ((now >= count)) || {
      if [[ $(session_of "$state") != "$home_session" ]]; then
        echo "lost $item when it reconnected"
      else
        echo "has $now of its $count $item"
      fi
      return 1
    }
  done <"$tmp/items"
}

# With "stay" the unit is not teleported home: someone else has it working.
restore() {
  [[ -n $borrowed ]] || return 0
  local unit=$borrowed name=${name_of[$borrowed]} stay=${1:-} tool try why="" dirt clear_dirt="" untagged=false
  dirt=$(dirt_given)
  # Its own dirt cannot be told from the given, so no more than was given is
  # taken from a unit that had some.
  if ((dirt > 0)); then
    clear_dirt="clear $name dirt"
    ((own_dirt == 0)) || clear_dirt+=" -1 $dirt"
  fi
  for ((try = 0; try < 5; try++)); do
    # Nothing the unit reports shows the tag, so only a delivered command does.
    if console "tag $name remove kit_survival"; then untagged=true; fi
    for tool in ${given[@]+"${given[@]}"}; do
      console "clear $name $tool" || true
    done
    # A counted clear goes through once, or each retry would eat into its own.
    if [[ -n $clear_dirt ]] && console "$clear_dirt" && ((own_dirt > 0)); then clear_dirt=""; fi
    console "gamemode creative $name" || true
    [[ $stay == stay ]] || console "tp $name $home" || true
    nap 2
    why=$(restored "$unit") || continue
    if ! $untagged; then
      why="the kit_survival tag could not be removed"
      continue
    fi
    borrowed=""
    echo "fieldtest.sh: restored $unit ($name): creative, its own items, given tools cleared" >&2
    return 0
  done
  borrowed=""
  restore_failed=true
  cat >&2 <<EOF
!!! fieldtest.sh: COULD NOT RESTORE $unit ($name): $why
!!! Check it, and run on the lab console:
!!!   tag $name remove kit_survival
$(for tool in ${given[@]+"${given[@]}"}; do echo "!!!   clear $name $tool"; done)
$( ((dirt == 0)) || echo "!!!   clear $name dirt$( ((own_dirt == 0)) || echo " -1 $dirt")")
!!!   gamemode creative $name
EOF
  return 1
}

# Puts back what the gather and fell cases mine and fell.
rebuild_fixtures() {
  "${FIELDTEST_COURSES:-$here/courses.sh}" --confirm-overwrite "k8s:$ns/$pod" fixtures >&2
}

# Cancels every task this run started and has not seen finish, gives back a
# borrowed unit, then stops the children and the port-forwards. Invoked through
# the traps.
# shellcheck disable=SC2317
cleanup() {
  local status=$?
  # A second Ctrl-C must not stop the unit being given back.
  trap '' INT TERM HUP PIPE
  trap - EXIT
  set +e
  local f unit id
  # The cases first, so none submits behind the cancels. The port-forwards
  # stay up until the cancels have gone through them.
  local job
  for job in "${job_pid[@]}"; do
    kill "$job" 2>/dev/null
    wait "$job" 2>/dev/null
  done
  for f in "$tmp"/task.*; do
    [[ -s $f ]] || continue
    unit=${f##*/task.}
    id=$(<"$f")
    if [[ -n ${port_of[$unit]:-} ]]; then
      api "${port_of[$unit]}" "/v1/tasks/$id/cancel" -X POST >/dev/null 2>&1
    fi
  done
  restore
  if $ran && ! $summarised; then
    could_not_run run_stopped "${job_case[@]}" "${pending[@]}" "${tool_pending[@]}"
    summary
  fi
  if ((${#pids[@]})); then kill "${pids[@]}" 2>/dev/null; fi
  rm -rf "$tmp"
  if $restore_failed; then status=4; fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP

portbusy() { (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; }

awaitforward() {
  local port=$1 pid=$2 deadline=$((SECONDS + 20)) code
  while ((SECONDS < deadline)); do
    kill -0 "$pid" 2>/dev/null || return 1
    code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 "http://127.0.0.1:$port/healthz" || true)
    if [[ $code == 200 ]] && kill -0 "$pid" 2>/dev/null; then return 0; fi
    nap 0.5
  done
  return 1
}

token=$(kubectl -n "$ns" get secret crew-tasks -o jsonpath='{.data.token}' | base64 -d) ||
  die "could not read Secret crew-tasks in $ns"
[[ -n $token ]] || die "Secret crew-tasks in $ns has no token"

pod=$(kubectl -n "$ns" get pods -o name | lab_pod)
[[ -n $pod ]] || die "no crew lab server pod in $ns"
ctr=$(kubectl -n "$ns" get pod "$pod" -o jsonpath='{.spec.containers[0].name}')

if [[ -n $reset ]]; then
  "$here/courses.sh" --confirm-overwrite "k8s:$ns/$pod" "$reset" >&2 || die "reset of $reset failed"
fi

# crew-NN deployments and the in-game name each logs in as. Only units that
# join the lab's own server count: another world's unit can carry the same kind
# of name in this namespace.
mapfile -t found < <(kubectl -n "$ns" get deploy -o json | jq -r --arg server "${pod%-0}" '
  .items[] | select(.metadata.name | test("^crew-[0-9]+$"))
  | (.spec.template.spec.containers[0].env // [] | map({(.name): (.value // "")}) | add // {}) as $e
  | select(($e.MC_HOST // "" | split(".")[0]) == $server)
  | [.metadata.name, $e.MC_USERNAME // "-", $e.CREW_UNIT_ROLE // "-", ($e | has("WORK_PLAN"))]
  | @tsv')
candidates=()
for line in "${found[@]}"; do
  IFS=$'\t' read -r unit uname role plan <<<"$line"
  [[ $uname != - ]] || continue
  if [[ -n $only_units ]]; then
    [[ ,$only_units, == *,"$unit",* ]] || continue
  elif [[ $role == warrior ]]; then
    continue
  fi
  if [[ $role == mender ]]; then
    echo "fieldtest.sh: skipping $unit: a mender, whose home is outside the lab square" >&2
    continue
  fi
  name_of[$unit]=$uname
  plan_of[$unit]=$plan
  if $borrow && [[ $role == builder && -z $borrow_unit ]]; then borrow_unit=$unit; fi
  candidates+=("$unit")
done
((${#candidates[@]})) || die "no crew units found in $ns"

fwd_pid=()
for unit in "${candidates[@]}"; do
  port=$((19000 + 10#${unit#crew-}))
  if portbusy "$port"; then die "local port $port is already in use"; fi
  port_of[$unit]=$port
  # Its own session, or a Ctrl-C would take it down before the cancels.
  setsid kubectl -n "$ns" port-forward --address 127.0.0.1 "deploy/$unit" "$port:8080" >/dev/null 2>&1 &
  fwd_pid[${#fwd_pid[@]}]=$!
  pids+=($!)
done

# Seconds a unit must have been untouched by anyone else before it counts as
# idle: another session's loop can leave gaps of a few seconds between tasks.
quiet=${FIELDTEST_QUIET_S:-120}

# Succeeds when the unit has nothing queued or running and no task this run did
# not start was touched within the quiet window.
idle() {
  local port=$1 unit=${2:-} mine='[]'
  if [[ -n $unit && -s $tmp/mine.$unit ]]; then mine=$(jq -R . <"$tmp/mine.$unit" | jq -s .); fi
  api "$port" /v1/tasks 2>/dev/null |
    jq -e --argjson mine "$mine" --argjson q "$quiet" 'all(.[];
      (.state != "queued" and .state != "running") and
      (. as $t | ($mine | index($t.id)) != null or
        (now - (.updated | sub("\\.[0-9]+"; "") | fromdateiso8601)) > $q))' >/dev/null 2>&1
}

# A run just before this one leaves the unit to borrow recently used and
# nothing more, so that much is waited out.
await_quiet() {
  local port=$1 deadline=$((SECONDS + quiet + 10)) said=false
  while ! idle "$port"; do
    ((SECONDS < deadline)) || return 1
    api "$port" /v1/tasks 2>/dev/null |
      jq -e 'all(.[]; .state != "queued" and .state != "running")' >/dev/null 2>&1 || return 1
    $said || echo "fieldtest.sh: waiting for $2 to have been quiet for ${quiet}s" >&2
    said=true
    nap 2
  done
}

usable() {
  if $borrow && [[ $1 == "$borrow_unit" ]]; then
    await_quiet "${port_of[$1]}" "$1"
  else
    idle "${port_of[$1]}"
  fi
}

free=()
for i in "${!candidates[@]}"; do
  unit=${candidates[$i]}
  if awaitforward "${port_of[$unit]}" "${fwd_pid[$i]}" && usable "$unit"; then
    free+=("$unit")
  else
    kill "${fwd_pid[$i]}" 2>/dev/null || true
    echo "fieldtest.sh: skipping $unit (busy, used in the last ${quiet}s, or unreachable)" >&2
  fi
done
# Polls the unit's task until it ends or the timeout cancels it. Prints
# "<state> <reason>" with the reason's spaces replaced.
await_task() {
  local port=$1 id=$2 deadline=$((SECONDS + timeout)) fails=0 t st
  while ((SECONDS < deadline)); do
    if t=$(api "$port" /v1/tasks | jq -ce --arg id "$id" '.[] | select(.id == $id)'); then
      fails=0
      st=$(jq -r .state <<<"$t")
      case $st in
        done | failed | cancelled)
          echo "$st $(jq -r '.reason // "-"' <<<"$t" | tr ' ' '_')"
          return 0
          ;;
      esac
    else
      fails=$((fails + 1))
      if ((fails >= 5)); then
        echo "unreachable poll_failed_5_times"
        return 0
      fi
    fi
    nap 2
  done
  api "$port" "/v1/tasks/$id/cancel" -X POST >/dev/null 2>&1 || true
  echo "timeout ${timeout}s"
}

# Submits a task body and prints its id; records it for the cleanup trap.
submit() {
  local unit=$1 body=$2 answer id
  if ! answer=$(api "${port_of[$unit]}" /v1/tasks -d "$body"); then
    echo "fieldtest.sh: $unit refused a task: $answer" >&2
    return 1
  fi
  id=$(jq -er .id <<<"$answer") || return 1
  echo "$id" >"$tmp/task.$unit"
  echo "$id" >>"$tmp/mine.$unit"
  echo "$id"
}

server_log() { kubectl -n "$ns" logs -c "$ctr" "$pod" --timestamps "$@" 2>/dev/null; }

# The server's own view of where the unit stands (feet), "x y z". The answer
# carries no name, so it is taken as this unit's only when it is the one answer
# logged since the query went out and no selector matched nobody: another
# session's query in the same moment leaves two, and the position unread.
# Serialised so that this run's own queries do not do that to each other.
server_pos() {
  local uname=$1 block since
  (
    flock 9
    since=$(server_log --tail=1 | awk 'END { print $1 }')
    [[ -n $since ]] || exit 1
    kubectl -n "$ns" exec -c "$ctr" "$pod" -- send-command "querytarget @a[name=$uname]" >/dev/null 2>&1 || exit 1
    nap 1.5
    block=$(server_log --since-time="$since" | awk -v since="$since" '
      function at(t) { sub(/Z$/, "", t); if (!index(t, ".")) t = t "."; return substr(t "000000000", 1, 29) }
      at($1) <= at(since) { next }
      { sub(/^[^ ]+ /, "") }
      /No targets matched selector/ { nobody = 1 }
      /Target data: \[/ { buf = "["; inb = 1; n++; next }
      inb { buf = buf $0 }
      inb && /^\]/ { inb = 0 }
      END { if (n == 1 && !inb && !nobody) print buf }')
    [[ -n $block ]] || exit 1
    jq -er '.[0].position | "\(.x) \(.y - 1.62) \(.z)"' <<<"$block"
  ) 9>"$tmp/lock"
}

# Succeeds when the server places the unit within tolerance of x y z: 2.5
# blocks across, 2 up or down.
near() {
  awk -v p="$1" -v t="$2" 'BEGIN {
    split(p, a, " "); split(t, b, " ")
    dx = a[1] - b[1] - 0.5; dz = a[3] - b[3] - 0.5; dy = a[2] - b[2]
    if (dx < 0) dx = -dx
    if (dz < 0) dz = -dz
    if (dy < 0) dy = -dy
    exit !(dx <= 2.5 && dz <= 2.5 && dy <= 2)
  }'
}

# Puts a unit back on open ground in the hub. A case can leave it at the bottom
# of a drop it cannot walk out of, which would fail every case after it.
rescue() {
  kubectl -n "$ns" exec -c "$ctr" "$pod" -- send-command "tp @a[name=$1] 0 65 $lane_z" >/dev/null 2>&1 || true
  nap 2
}

# Walks the unit to the road point beside dest in hops of at most 64 blocks,
# each ending on a waypoint or a straight line to one. Sets approach_err.
approach() {
  local unit=$1 dest=$2 pos px pz dx dz wx wz next res id n
  read -r dx _ dz <<<"$dest"
  pos=$(server_pos "${name_of[$unit]}") || { approach_err=server_position_unreadable; return 1; }
  read -r px _ pz <<<"$pos"
  px=$(printf '%.0f' "$px")
  pz=$(printf '%.0f' "$pz")
  inside_lab "$px" "$pz" || return 2
  while read -r wx wz; do
    [[ -n $wx ]] || continue
    for ((n = 0; n < 20; n++)); do
      next=$(awk -v px="$px" -v pz="$pz" -v wx="$wx" -v wz="$wz" 'BEGIN {
        dx = wx - px; dz = wz - pz; d = sqrt(dx * dx + dz * dz)
        if (d == 0) exit
        if (d <= 64) printf "%d %d", wx, wz
        else printf "%.0f %.0f", px + dx * 64 / d, pz + dz * 64 / d
      }')
      [[ -n $next ]] || break
      read -r hx hz <<<"$next"
      id=$(submit "$unit" "$(task_body "goto $hx 64 $hz")") || { approach_err=hop_rejected; return 1; }
      res=$(await_task "${port_of[$unit]}" "$id")
      if [[ ${res%% *} != "done" ]]; then
        approach_err="hop_${hx},${hz}_${res%% *}:${res#* }"
        return 1
      fi
      px=$hx pz=$hz
    done
  done < <(route "$px" "$pz" "$dx" "$dz")
}

# Runs one case on one unit in a subshell and writes its result line to
# $tmp/res.<case>, or BUSY when the unit took other work meanwhile.
run_case() {
  local name=$1 unit=$2 begin=$SECONDS port
  port=${port_of[$unit]}
  local pre=${case_pre[$name]} spec=${case_task[$name]} want=${case_expect[$name]}
  local id res state reason target pos dest session="" got
  finish() {
    local verdict=$1 why=$2
    # A case the unit has no tool for says nothing about the field, and nor
    # does one whose borrowed unit reconnected and dropped what it was given.
    if [[ $why =~ ^task_failed:(no_.*_in_inventory)$ ]]; then
      verdict=could-not-run why=${BASH_REMATCH[1]}
    fi
    if [[ $unit == "$borrowed" && $verdict == fail && -n $session ]]; then
      local seen
      seen=$(session_of "$(unit_state "$unit")")
      if [[ -n $seen && $seen != "$session" ]]; then
        verdict=could-not-run why=borrow_unit_reconnected
      fi
    fi
    echo "$name $unit $verdict $why $((SECONDS - begin))" >"$tmp/res.$name"
    : >"$tmp/task.$unit"
    # A unit someone else is using stays where it is.
    # A refusal leaves it on top of step 4, which it has no way down from.
    if [[ ($verdict == fail && $why != *rejected) || $why == refused_as_expected ]] &&
      idle "$port" "$unit"; then
      rescue "${name_of[$unit]}"
    fi
  }

  if ! idle "$port" "$unit"; then
    echo BUSY >"$tmp/res.$name"
    return 0
  fi
  local point x z
  for point in "$pre" "$(goto_target "$spec")"; do
    [[ -n $point ]] || continue
    read -r x _ z <<<"$point"
    inside_lab "$x" "$z" || { finish could-not-run outside_the_lab_square; return 0; }
  done
  dest=${pre:-$(goto_target "$spec")}
  if [[ -n $dest ]]; then
    local rc=0
    approach "$unit" "$dest" || rc=$?
    if ((rc == 2)); then
      echo OUTSIDE >"$tmp/res.$name"
      return 0
    elif ((rc != 0)); then
      finish fail "approach_$approach_err"
      return 0
    fi
  fi
  if [[ -n $pre ]]; then
    id=$(submit "$unit" "$(task_body "goto $pre")") || { finish fail pre_submit_rejected; return 0; }
    res=$(await_task "$port" "$id")
    state=${res%% *}
    [[ $state == "done" ]] || { finish fail "pre_goto_$state:${res#* }"; return 0; }
  fi
  # Right before the task, so that a reconnect on the way costs no tools.
  if [[ $unit == "$borrowed" ]]; then
    hold_ready "$unit" || { finish could-not-run "$hold_err"; return 0; }
    session=$(session_of "$(unit_state "$unit")")
  fi
  id=$(submit "$unit" "$(task_body "$spec")") || { finish fail submit_rejected; return 0; }
  res=$(await_task "$port" "$id")
  state=${res%% *}
  reason=${res#* }
  got=$(api "$port" /v1/tasks 2>/dev/null | jq -r --arg id "$id" '.[] | select(.id == $id and .item != null) | .progress') || true
  if [[ $want == failed && $state == failed && $reason == "$refusal" ]]; then
    finish pass refused_as_expected
    return 0
  fi
  if [[ $want == failed || $state != "$want" ]]; then
    # How far a gather got tells a lost drop from a unit that collected nothing.
    ((${got:-0} == 0)) || reason+=",collected=$got"
    finish fail "task_$state:$reason"
    return 0
  fi
  target=$(goto_target "$spec")
  if [[ $want == "done" && -n $target ]]; then
    if ! pos=$(server_pos "${name_of[$unit]}"); then
      finish fail server_position_unreadable
    elif near "$pos" "$target"; then
      finish pass "done,server_pos=$(awk '{printf "%.1f,%.1f,%.1f", $1, $2, $3}' <<<"$pos")"
    else
      finish fail "server_pos=$(awk '{printf "%.1f,%.1f,%.1f", $1, $2, $3}' <<<"$pos"),want=${target// /,}"
    fi
    return 0
  fi
  finish pass "$state${got:+,collected=$got}"
}

# With --borrow the cases that need a tool wait for the borrowed unit.
needs_tool() { [[ ${case_task[$1]} == *gather_and_deposit* ]]; }
for c in "${selected[@]}"; do
  if $borrow && needs_tool "$c"; then tool_pending+=("$c"); else pending+=("$c"); fi
done
units_used=${#free[@]}
ran=true

# Takes a unit out of the free list, if it is in it.
take() {
  local i
  for i in "${!free[@]}"; do
    [[ ${free[$i]} == "$1" ]] || continue
    unset "free[$i]"
    free=(${free[@]+"${free[@]}"})
    return 0
  done
  return 1
}

start_case() {
  run_case "$1" "$2" &
  job_pid[$2]=$!
  job_case[$2]=$1
}

while :; do
  while ((${#pending[@]} && ${#free[@]})); do
    c=${pending[0]}
    pending=("${pending[@]:1}")
    u=${free[0]}
    free=("${free[@]:1}")
    start_case "$c" "$u"
  done
  # The tool cases go last and alone, so the unit is held for no longer than
  # they take and no other case sees the rebuild.
  if ((${#tool_pending[@]} && !${#pending[@]})); then
    if [[ -z $borrowed ]] && ((!${#job_pid[@]})); then
      why=""
      if [[ -z $borrow_unit ]]; then
        why=no_builder_to_borrow
      elif ! take "$borrow_unit"; then
        why=borrow_unit_busy
      elif ! rebuild_fixtures; then
        why=field_rebuild_failed
      elif ! borrow_start "$borrow_unit"; then
        why=$borrow_err
      fi
      if [[ -n $why ]]; then
        could_not_run "$why" "${tool_pending[@]}"
        tool_pending=()
        restore || true
      else
        borrowed_any=true
      fi
    fi
    if [[ -n $borrowed && -z ${job_pid[$borrowed]:-} ]] && ((${#tool_pending[@]})); then
      c=${tool_pending[0]}
      tool_pending=("${tool_pending[@]:1}")
      start_case "$c" "$borrowed"
    fi
  fi
  if ((!${#job_pid[@]})); then
    ((${#pending[@]} && !${#free[@]})) || break
    could_not_run no_idle_unit "${pending[@]}"
    pending=()
    continue
  fi
  nap 1
  for u in "${!job_pid[@]}"; do
    kill -0 "${job_pid[$u]}" 2>/dev/null && continue
    wait "${job_pid[$u]}" || true
    c=${job_case[$u]}
    unset "job_pid[$u]" "job_case[$u]"
    line=$(cat "$tmp/res.$c" 2>/dev/null || echo "$c $u fail case_crashed 0")
    rm -f "$tmp/res.$c"
    if [[ $line == BUSY || $line == OUTSIDE ]]; then
      why="took other work" cnr=borrow_unit_busy
      [[ $line == OUTSIDE ]] && why="stands outside the lab square" cnr=borrow_unit_stands_outside_the_lab_square
      echo "fieldtest.sh: $u $why; retiring it" >&2
      units_used=$((units_used - 1))
      if [[ $u == "$borrowed" ]]; then
        could_not_run "$cnr" "$c" ${tool_pending[@]+"${tool_pending[@]}"}
        tool_pending=()
        if [[ $cnr == borrow_unit_busy ]]; then restore stay || true; else restore || true; fi
      else
        pending=("$c" ${pending[@]+"${pending[@]}"})
      fi
      continue
    fi
    record "$line"
    free+=("$u")
  done
  # Given back as soon as its last case is over, and the field left as found.
  if [[ -n $borrowed ]] && ((!${#tool_pending[@]} && !${#job_pid[@]})); then
    restore || true
    rebuild_fixtures || rebuild_failed=true
  fi
done

summary
if ${rebuild_failed:-false}; then
  echo "fieldtest.sh: the grove, quarry and oaks were not put back" >&2
  exit 1
fi
((nfail == 0)) || exit 1
((ncnr == 0)) || exit 3
