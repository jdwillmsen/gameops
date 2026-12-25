#!/usr/bin/env bash
# Checks the field-test case table and argument handling without a cluster.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
fail() { echo "fieldtest.test.sh: $*" >&2; exit 1; }

# shellcheck source=fieldtest.sh
FIELDTEST_LIB=1 source "$here/fieldtest.sh"

in_field() {
  local x=$1 z=$2
  if ((x >= -444 && x <= -301)); then ((z >= -500 && z <= -357))
  elif ((x >= -294 && x <= -151)); then ((z >= -500 && z <= -357))
  elif ((x >= 150 && x <= 293)); then ((z >= -500 && z <= -357 || z >= -200 && z <= -57))
  else return 1; fi
}

((${#case_names[@]} >= 20)) || fail "only ${#case_names[@]} cases"
declare -A seen
for n in "${case_names[@]}"; do
  [[ -z ${seen[$n]:-} ]] || fail "duplicate case $n"
  seen[$n]=1
  [[ $n =~ ^[a-z0-9-]+$ ]] || fail "case name '$n' must be lowercase words and dashes"
  [[ ${case_expect[$n]} == "done" || ${case_expect[$n]} == failed ]] || fail "$n: expect must be done or failed"
  body=$(task_body "${case_task[$n]}")
  jq -e . >/dev/null <<<"$body" || fail "$n: task is not JSON"
  # A unit refuses a goto outside the lab square, so no case may ask for one.
  if [[ -n $(goto_target "${case_task[$n]}") ]]; then
    read -r x _ z <<<"$(goto_target "${case_task[$n]}")"
    inside_lab "$x" "$z" || fail "$n: $x,$z is outside the lab square"
  fi
  if [[ -n ${case_pre[$n]} ]]; then
    read -r x _ z <<<"${case_pre[$n]}"
    inside_lab "$x" "$z" || fail "$n: $x,$z is outside the lab square"
    [[ ${case_pre[$n]} =~ ^-?[0-9]+\ -?[0-9]+\ -?[0-9]+$ ]] || fail "$n: pre must be 'x y z'"
  fi
  # Every coordinate must be inside one of the four fields.
  jq -r '[.. | objects | select(has("x") and has("z")) | "\(.x) \(.z)"] | .[]' <<<"$body" |
    while read -r x z; do
      in_field "$x" "$z" || fail "$n: $x,$z is outside all four fields"
    done
  jq -e 'if .template == "gather_and_deposit" and .area then
           ([.area.max.x - .area.min.x, .area.max.y - .area.min.y, .area.max.z - .area.min.z] | all(. < 64))
         else true end' >/dev/null <<<"$body" || fail "$n: area spans more than 64"
done

[[ $(task_body "goto 1 2 3") == '{"template":"goto","to":{"x":1,"y":2,"z":3}}' ]] || fail "goto shorthand"
[[ $(goto_target "goto 1 2 3") == "1 2 3" ]] || fail "goto_target"
[[ -z $(goto_target '{"template":"haul"}') ]] || fail "goto_target on a non-goto"
[[ $(select_cases 'pad-*' | wc -l) -eq 3 ]] || fail "pad-* should match 3 cases"
[[ -z $(select_cases 'nothing-*') ]] || fail "unmatched glob should select nothing"

[[ $(nearest_road_z grounds -300) == -360 && $(nearest_road_z courses -430) == -452 && $(nearest_road_z trees -600) == -498 ]] || fail "nearest_road_z south"
[[ $(nearest_road_z works -190) == -198 && $(nearest_road_z works -100) == -106 && $(nearest_road_z works -50) == -60 ]] || fail "nearest_road_z works"
[[ $(side_of -420 -480) == trees && $(side_of -200 -480) == courses && $(side_of 0 -480) == hub &&
   $(side_of 220 -480) == grounds && $(side_of 220 -140) == works ]] || fail "side_of"
[[ -z $(route 220 -470 230 -480) ]] || fail "a destination in reach needs no route"
[[ $(route 300 -493 -277 -437 | tr '\n' ';') == "300 -498;152 -498;152 -438;-154 -438;-154 -452;-277 -452;" ]] || fail "east to west route: $(route 300 -493 -277 -437 | tr '\n' ';')"
[[ $(route 0 -400 221 -460 | tr '\n' ';') == "0 -438;152 -438;152 -452;221 -452;" ]] || fail "hub to grounds route"
[[ $(route -277 -437 -420 -480 | tr '\n' ';') == "-277 -452;-291 -452;-291 -438;-303 -438;-303 -498;-420 -498;" ]] || fail "courses to trees route: $(route -277 -437 -420 -480 | tr '\n' ';')"
[[ $(route 220 -460 253 -140 | tr '\n' ';') == "220 -452;201 -452;201 -198;201 -152;253 -152;" ]] || fail "grounds to works route: $(route 220 -460 253 -140 | tr '\n' ';')"

# The unit kit pulls a working unit home from within 200 blocks of the hub, so
# no leg of a walk from a yard to works may come that close.
for dest in "253 -140" "211 -142" "161 -142"; do
  read -r dx dz <<<"$dest"
  route 305 -494 "$dx" "$dz" | awk -v px=305 -v pz=-494 '{
    for (k = 0; k <= 100; k++) {
      x = px + ($1 - px) * k / 100; z = pz + ($2 - pz) * k / 100
      if (x * x + (z + 400) * (z + 400) <= 200 * 200) exit 1
    }
    px = $1; pz = $2 }' || fail "the route from a yard to $dest passes the hub"
done

others='pod/a-minecraft-fwb-prd-minecraft-bedrock-0
pod/a-proving-grounds-prd-minecraft-bedrock-0'
[[ -z $(lab_pod <<<"$others") ]] || fail "a server that is not the crew lab was picked: $(lab_pod <<<"$others")"
[[ $(lab_pod <<<"$others
pod/z-crew-lab-prd-minecraft-bedrock-0") == "z-crew-lab-prd-minecraft-bedrock-0" ]] || fail "crew lab pod not picked"

script="$here/fieldtest.sh"
code=0; "$script" --bogus >/dev/null 2>&1 || code=$?
((code == 2)) || fail "unknown option exits $code, want 2"
code=0; "$script" compose >/dev/null 2>&1 || code=$?
((code == 2)) || fail "non-k8s target exits $code, want 2"
code=0; "$script" --reset courses k8s:x >/dev/null 2>&1 || code=$?
((code == 2)) || fail "--reset without --confirm-overwrite exits $code, want 2"
code=0; "$script" --reset moon --confirm-overwrite k8s:x >/dev/null 2>&1 || code=$?
((code == 2)) || fail "--reset of an unknown field exits $code, want 2"
code=0; "$script" --borrow k8s:x >/dev/null 2>&1 || code=$?
((code == 2)) || fail "--borrow without --confirm-overwrite exits $code, want 2"
code=0; "$script" k8s:x '*' 0 >/dev/null 2>&1 || code=$?
((code == 2)) || fail "zero timeout exits $code, want 2"
[[ $("$script" --list 'pad-1*') == "pad-13" ]] || fail "--list glob"
# A whole run against stand-ins for kubectl and curl: a warrior, a unit
# standing outside the lab square and one inside it, which must get the case.
stub=$(mktemp -d)
trap 'rm -rf "$stub"' EXIT
cat >"$stub/kubectl" <<'STUB'
#!/usr/bin/env bash
case "$*" in
  *"get secret"*) printf dG9r ;;
  *"get pods -o name"*) echo pod/x-crew-lab-prd-minecraft-bedrock-0 ;;
  *"get pod "*) echo server ;;
  *"get deploy"*)
    printf '{"items":['
    for u in 1 2 3; do
      role=miner
      [[ $u == 1 ]] && role=warrior
      printf '{"metadata":{"name":"crew-0%s"},"spec":{"template":{"spec":{"containers":[{"env":[{"name":"MC_USERNAME","value":"U%s"},{"name":"CREW_UNIT_ROLE","value":"%s"}]}]}}}}' "$u" "$u" "$role"
      [[ $u == 3 ]] || printf ,
    done
    echo ']}' ;;
  *port-forward*) exec sleep 60 ;;
  *send-command*) a="$*"; echo "${a##*name=}" >"$STUB/asked" ;;
  *logs*)
    z=0; [[ $(<"$STUB/asked") == U2* ]] && z=-750
    printf 'Target data: [\n{"position":{"x":-277,"y":65.62,"z":%s}}\n]\n' "$([[ $z == 0 ]] && echo -437 || echo $z)" ;;
esac
STUB
cat >"$stub/curl" <<'STUB'
#!/usr/bin/env bash
# The token arrives on stdin; left unread, the script's printf takes SIGPIPE.
[[ $* == *@-* ]] && cat >/dev/null
case "$*" in
  *healthz*) printf 200 ;;
  *" -d "*) echo '{"id":"t1"}' ;;
  *) [[ -e $STUB/asked ]] && echo '[{"id":"t1","state":"done","updated":"2000-01-01T00:00:00Z"}]' || echo '[]' ;;
esac
STUB
chmod +x "$stub/kubectl" "$stub/curl"
out=$(STUB=$stub PATH="$stub:$PATH" "$script" k8s:x pad-13 5 2>&1) || true
grep -q 'crew-02 stands outside the lab square' <<<"$out" || fail "a unit outside the lab was kept: $out"
grep -q '^pad-13 crew-03 ' <<<"$out" || fail "the case did not move to the other unit: $out"
grep -q 'crew-01' <<<"$out" && fail "a warrior was used: $out"

# One unit, standing by pad 13, and a server stand-in that answers only while
# its port-forward is alive. $MODE says what becomes of the task.
cat >"$stub/kubectl" <<'STUB'
#!/usr/bin/env bash
case "$*" in
  *"get secret"*) printf dG9r ;;
  *"get pods -o name"*) echo pod/x-crew-lab-prd-minecraft-bedrock-0 ;;
  *"get pod "*) echo server ;;
  *"get deploy"*) echo '{"items":[{"metadata":{"name":"crew-97"},"spec":{"template":{"spec":{"containers":[{"env":[{"name":"MC_USERNAME","value":"U97"}]}]}}}}]}' ;;
  *port-forward*) echo $$ >"$STUB/forward"; exec sleep 60 ;;
  *send-command*) echo "$*" >>"$STUB/console" ;;
  *logs*) printf 'Target data: [\n{"position":{"x":-277,"y":65.62,"z":-437}}\n]\n' ;;
esac
STUB
cat >"$stub/curl" <<'STUB'
#!/usr/bin/env bash
[[ $* == *@-* ]] && cat >/dev/null
case "$*" in
  *healthz*) printf 200 ;;
  */cancel*) kill -0 "$(<"$STUB/forward")" 2>/dev/null && echo >"$STUB/cancelled" ;;
  *" -d "*) [[ $MODE == refused ]] && exit 22; echo >"$STUB/submitted"; echo '{"id":"t1"}' ;;
  *) [[ -e $STUB/submitted ]] || { echo '[]'; exit; }
    case $MODE in
      notool) echo '[{"id":"t1","state":"failed","reason":"no axe in inventory","updated":"2000-01-01T00:00:00Z"}]' ;;
      *) echo '[{"id":"t1","state":"running","updated":"2000-01-01T00:00:00Z"}]' ;;
    esac ;;
esac
STUB
run() { rm -f "$stub"/{forward,console,cancelled,submitted}; code=0; out=$(MODE=$1 STUB=$stub PATH="$stub:$PATH" "$script" k8s:x "$2" 5 2>&1) || code=$?; }

run refused pad-13
grep -q '^pad-13 crew-97 fail submit_rejected' <<<"$out" || fail "refused submit: $out"
grep -q ' tp ' "$stub/console" && fail "a unit that refused the task was teleported"

run notool pad-13
grep -q '^pad-13 crew-97 could-not-run no_axe_in_inventory' <<<"$out" || fail "a missing tool is not a skip: $out"
grep -q '^summary pass=0 fail=0 could-not-run=1 ' <<<"$out" || fail "could-not-run not counted apart: $out"
((code == 3)) || fail "a run with only could-not-run cases exits $code, want 3"

for signal in TERM INT; do
  rm -f "$stub"/{forward,console,cancelled,submitted}
  env --default-signal=INT MODE=running STUB="$stub" PATH="$stub:$PATH" setsid "$script" k8s:x pad-13 30 >/dev/null 2>&1 &
  run_pid=$!
  for _ in $(seq 100); do [[ -e $stub/submitted ]] && break; sleep 0.2; done
  sleep 0.5
  if [[ $signal == INT ]]; then kill -INT -- "-$run_pid"; else kill -TERM "$run_pid"; fi
  wait "$run_pid" 2>/dev/null || true
  [[ -e $stub/cancelled ]] || fail "SIG$signal left the task running"
done

# Borrowing the builder, against a stand-in world kept in files: the game mode,
# what the unit carries and the console log. $MODE says what goes wrong.
cat >"$stub/kubectl" <<'STUB'
#!/usr/bin/env bash
case "$*" in
  *"get secret"*) printf dG9r ;;
  *"get pods -o name"*) echo pod/x-crew-lab-prd-minecraft-bedrock-0 ;;
  *"get pod "*) echo server ;;
  *"get deploy"*)
    plan=
    [[ $MODE == planned ]] && plan=',{"name":"WORK_PLAN","value":"[]"}'
    printf '{"items":[{"metadata":{"name":"crew-98"},"spec":{"template":{"spec":{"containers":[{"env":[{"name":"MC_USERNAME","value":"U98"},{"name":"CREW_UNIT_ROLE","value":"builder"}%s]}]}}}}]}\n' "$plan" ;;
  *port-forward*) exec sleep 60 ;;
  *send-command*)
    all="$*"
    line=${all##*send-command }
    echo "$line" >>"$STUB/console"
    read -r verb a b _ <<<"$line"
    case "$verb $a $b" in
      "gamemode survival U98") [[ $MODE == tagless ]] || echo false >"$STUB/creative" ;;
      "gamemode creative U98") echo true >"$STUB/creative" ;;
      "give U98 "*) echo "$b ${line##* }" >>"$STUB/items" ;;
      "clear U98 "*) [[ $MODE == stuck ]] || sed -i "/^$b /d" "$STUB/items" ;;
    esac ;;
  *logs*) printf 'Target data: [\n{"position":{"x":-430,"y":65.62,"z":-498}}\n]\n' ;;
esac
STUB
cat >"$stub/curl" <<'STUB'
#!/usr/bin/env bash
[[ $* == *@-* ]] && cat >/dev/null
case "$*" in
  *healthz*) printf 200 ;;
  */v1/state*)
    jq -Rn --argjson creative "$(<"$STUB/creative")" '[inputs | split(" ")] as $i
      | {session_id: "s1", state: {spawned: true, creative: $creative, position: [2, 65.62, -402],
         inventory: [$i | to_entries[] | {slot: .key, name: .value[0], count: (.value[1] | tonumber)}]}}' <"$STUB/items" ;;
  */cancel*) echo >"$STUB/cancelled" ;;
  *" -d "*)
    body="$*"
    echo >"$STUB/submitted"
    [[ $body == *gather_and_deposit* ]] && echo >"$STUB/gathering"
    echo '{"id":"t1"}' ;;
  *) state=done reason=
    if [[ -e $STUB/gathering && ! -e $STUB/cancelled ]]; then
      [[ $MODE == running ]] && state=running
      [[ $MODE == failing ]] && state=failed reason="no path"
    fi
    [[ $MODE == busy ]] && state=running
    updated=2000-01-01T00:00:00Z id=t1
    [[ $MODE == busy ]] && id=other
    # Somebody's task that has ended, a moment ago.
    [[ $MODE == recent && ! -e $STUB/submitted ]] && id=other updated=$(<"$STUB/born")
    printf '[{"id":"%s","state":"%s","reason":"%s","item":"oak_log","progress":4,"updated":"%s"}]\n' \
      "$id" "$state" "$reason" "$updated" ;;
esac
STUB
cat >"$stub/courses.sh" <<'STUB'
#!/usr/bin/env bash
echo "$*" >>"$STUB/rebuilt"
[[ $MODE != unbuilt ]]
STUB
chmod +x "$stub/courses.sh"

world() {
  rm -f "$stub"/{console,cancelled,gathering,submitted,rebuilt}
  echo true >"$stub/creative"
  date -u +%Y-%m-%dT%H:%M:%SZ >"$stub/born"
  printf 'iron_sword 1\nbread 8\negg 1\n' >"$stub/items"
}
# A background job starts with SIGINT ignored, which bash cannot then trap.
lending=(env --default-signal=INT "STUB=$stub" "PATH=$stub:$PATH" FIELDTEST_KIT_WAIT_S=0 "FIELDTEST_COURSES=$stub/courses.sh")
borrow() {
  world
  code=0
  out=$("${lending[@]}" MODE="$1" "$script" --borrow --confirm-overwrite k8s:x "${2:-fell-oak-1}" 5 2>&1) || code=$?
}
given_back() {
  [[ $(<"$stub/creative") == true ]] || fail "$1: left in survival"
  [[ $(<"$stub/items") == $'iron_sword 1\nbread 8\negg 1' ]] || fail "$1: left holding $(<"$stub/items")"
  grep -q '^tag U98 remove kit_survival' "$stub/console" || fail "$1: the tag was not removed"
}

borrow ok
grep -q '^fell-oak-1 crew-98 pass done,collected=4 ' <<<"$out" || fail "borrowed case: $out"
grep -q '^note: gather and fell cases ran on crew-98' <<<"$out" || fail "no word on what a pass means: $out"
((code == 0)) || fail "a passing borrowed run exits $code: $out"
(($(wc -l <"$stub/rebuilt") == 2)) || fail "the field must be rebuilt before and after"
grep -q -- '--confirm-overwrite k8s:x/x-crew-lab-prd-minecraft-bedrock-0 fixtures' "$stub/rebuilt" || fail "wrong rebuild: $(<"$stub/rebuilt")"
given_back ok

borrow failing
grep -q '^fell-oak-1 crew-98 fail task_failed:no_path,collected=4 ' <<<"$out" || fail "failing case: $out"
((code == 1)) || fail "a failing borrowed run exits $code"
given_back failing

for mode in tagless:kit_survival_tag_had_no_effect busy:borrow_unit_busy planned:borrow_unit_has_a_work_plan unbuilt:field_rebuild_failed; do
  borrow "${mode%:*}"
  grep -q "^fell-oak-1 - could-not-run ${mode#*:} 0" <<<"$out" || fail "${mode%:*}: $out"
  grep -q '^summary pass=0 fail=0 could-not-run=1 ' <<<"$out" || fail "${mode%:*}: counted as run: $out"
  [[ $(<"$stub/creative") == true ]] || fail "${mode%:*}: left in survival"
  grep -q '^give ' "$stub/console" 2>/dev/null && fail "${mode%:*}: gave tools"
done

FIELDTEST_QUIET_S=3 borrow recent
grep -q 'waiting for crew-98 to have been quiet' <<<"$out" || fail "a run right after another did not wait: $out"
grep -q '^fell-oak-1 crew-98 pass ' <<<"$out" || fail "a run right after another: $out"

# A tool the unit already had is not the script's to clear.
world
echo 'iron_axe 1' >>"$stub/items"
"${lending[@]}" MODE=ok "$script" --borrow --confirm-overwrite k8s:x fell-oak-1 5 >/dev/null 2>&1 || fail "run with an axe of its own"
grep -q '^iron_axe 1' "$stub/items" || fail "its own axe was cleared"
grep -qE '^(iron_pickaxe|dirt)' "$stub/items" && fail "something given was left"

borrow stuck
grep -q 'COULD NOT RESTORE crew-98 (U98): still holds the given iron_pickaxe' <<<"$out" || fail "a failed restore must be loud: $out"
((code == 4)) || fail "a failed restore exits $code, want 4"

for signal in TERM INT HUP; do
  world
  "${lending[@]}" MODE=running setsid "$script" --borrow --confirm-overwrite k8s:x 'fell-oak-[12]' 30 >"$stub/out" 2>&1 &
  run_pid=$!
  for _ in $(seq 150); do [[ -e $stub/gathering ]] && break; sleep 0.2; done
  [[ $(<"$stub/creative") == false ]] || fail "SIG$signal: never borrowed: $(<"$stub/out")"
  sleep 0.5
  if [[ $signal == INT ]]; then kill -INT -- "-$run_pid"; else kill -"$signal" "$run_pid"; fi
  wait "$run_pid" 2>/dev/null || true
  [[ -e $stub/cancelled ]] || fail "SIG$signal left the borrowed task running"
  given_back "SIG$signal"
  grep -q '^summary pass=0 fail=0 could-not-run=2 ' "$stub/out" || fail "SIG$signal: unfinished cases unreported: $(<"$stub/out")"
done
echo ok
