#!/usr/bin/env bash
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin"

# The stub plays the server: every testforblock succeeds except for a block
# named in $MISSING, and each command is recorded.
cat >"$work/bin/kubectl" <<'STUB'
#!/usr/bin/env bash
ts='[2026-11-27 08:15:00:000 INFO]'
case " $* " in
  *" send-command testforblock "*)
    args="$*"
    read -r x y z block _ <<<"${args##*testforblock }"
    echo "testforblock $x $y $z $block" >>"$COMMANDS"
    # A probe of $SILENT gets no answer, and of $SILENT_ONCE none the first time.
    if [[ $block == "${SILENT:-}" ]] ||
      { [[ $block == "${SILENT_ONCE:-}" ]] && [[ $(grep -c " $block\$" "$COMMANDS") == 1 ]]; }; then
      exit 0
    fi
    if [[ ${SILENT_FIRST_LOOK:-} == true && $block == lit_redstone_lamp && $(grep -c lit_redstone_lamp "$COMMANDS") == 1 ]]; then
      exit 0
    fi
    # A circuit reads as off until the check has set it going, unless $LIT.
    if [[ $block == "${MISSING:-}" ]] || { [[ $block == lit_redstone_lamp && ${LIT:-} != true ]] && ! grep -q '^setblock' "$COMMANDS"; }; then
      echo "$ts The block at $x,$y,$z is Air (expected: $block)." >>"$SERVER_LOG"
    else
      echo "$ts Successfully found the block at $x,$y,$z." >>"$SERVER_LOG"
    fi
    ;;
  *" send-command "*)
    args="$*"
    echo "${args##*send-command }" >>"$COMMANDS"
    ;;
  # Only the newest reply: the stub does not honour --since-time.
  *" logs "*)
    if [[ ${REFUSE_LOGS:-} == true || ! "$*" =~ --since-time=[0-9-]+T[0-9:]+(\.[0-9]+)?Z ]]; then
      echo 'error: invalid argument for --since-time' >&2
      exit 1
    fi
    if [[ ${LOSE_LOGS:-} == true && -s $COMMANDS ]] ||
      { [[ ${LOSE_FIRST_LOOK:-} == true ]] && [[ $(grep -c lit_redstone_lamp "$COMMANDS") == 1 ]]; }; then
      echo 'error: connection refused' >&2
      exit 1
    fi
    tail -n 1 "$SERVER_LOG"
    ;;
  *) exit 1 ;;
esac
STUB
printf '#!/usr/bin/env bash\nexit 0\n' >"$work/bin/sleep"
# BusyBox date: no %N, and the format ends there.
cat >"$work/bin/date" <<'STUB'
#!/usr/bin/env bash
exec "$REAL_DATE" "${@%\%N*}"
STUB
REAL_DATE=$(command -v date)
export REAL_DATE
chmod +x "$work/bin/kubectl" "$work/bin/sleep" "$work/bin/date"

cat >"$work/checks" <<'PLAN'
area 150 -860 285 -725
require testforblock 174 63 -860 grass_path
require testforblock 150 63 -835 red_concrete
require testforblock 151 63 -835 lime_concrete
check sample#1
expect testforblock 160 64 -850 lit_redstone_lamp
set setblock 158 64 -850 redstone_block
reset setblock 158 64 -850 air
PLAN

lab=k8s:jdwillmsen-prd/jdwillmsen-crew-lab-prd-minecraft-bedrock-0

# run <target> [missing block]. With no time to wait, every state is looked at
# once, so what was seen decides the result and not when the clock ticked. A
# case that needs a second look sets $WAIT_S far beyond what it can take.
run() {
  : >"$work/server.log"
  : >"$work/commands"
  env PATH="$work/bin:$PATH" SERVER_LOG="$work/server.log" COMMANDS="$work/commands" MISSING="${2:-}" \
    CHECK_TIMEOUT_S="${WAIT_S:-0}" bash "$here/redstone-check.sh" --plan "$work/checks" "$1" >"$work/out" 2>&1
}

fail() {
  echo "$1" >&2
  cat "$work/out" "$work/commands" >&2
  exit 1
}

# Any other server is refused before a single command reaches it.
for other in k8s:jdwillmsen-prd/jdwillmsen-minecraft-fwb-prd-minecraft-bedrock-0 fwb; do
  if run "$other"; then fail "ran against $other"; fi
  [[ ! -s $work/commands ]] || fail "sent commands to $other"
done

run "$lab" || fail 'a passing circuit failed'
grep -Fx 'sample#1 PASS' "$work/out" >/dev/null || fail 'no PASS line'
grep -Fx 'tickingarea add 150 0 -860 285 0 -725 crew-redstone-0' "$work/commands" >/dev/null || fail 'no ticking area'
grep -Fx 'tickingarea remove crew-redstone-0' "$work/commands" >/dev/null || fail 'ticking area left behind'

# A log that cannot be read is named as such, before a command is sent.
if REFUSE_LOGS=true run "$lab"; then fail 'passed without a readable log'; fi
grep -F 'redstone-check.sh: cannot read the server log since ' "$work/out" >/dev/null || fail 'no clear message for an unreadable log'
[[ ! -s $work/commands ]] || fail 'sent commands without a readable log'

# Losing the log on the way is named too, not only blamed on the field.
if LOSE_LOGS=true run "$lab"; then fail 'passed after losing the log'; fi
grep -F 'connection refused' "$work/out" >/dev/null || fail 'a lost log was not named'

# A log lost during the first look says nothing about the circuit, so a lit one
# must not pass once the log is back.
if LIT=true LOSE_FIRST_LOOK=true run "$lab"; then fail 'passed a lit circuit after an unread first look'; fi
grep -Fx 'sample#1 FAIL got no answer to the first look' "$work/out" >/dev/null || fail 'no FAIL for an unread first look'
grep -F 'connection refused' "$work/out" >/dev/null || fail 'the unreadable log was not named'
if grep -Fx 'setblock 158 64 -850 redstone_block' "$work/commands" >/dev/null; then fail 'set a circuit going unseen'; fi
grep -Fx 'setblock 158 64 -850 air' "$work/commands" >/dev/null || fail 'no reset after an unread first look'
grep -Fx 'tickingarea remove crew-redstone-0' "$work/commands" >/dev/null || fail 'ticking area left behind after an unread first look'

# One reply that never shows is asked for again.
SILENT_FIRST_LOOK=true WAIT_S=600 run "$lab" || fail 'one missing reply failed a healthy circuit'
grep -Fx 'sample#1 PASS' "$work/out" >/dev/null || fail 'no PASS after one missing reply'

if LIT=true run "$lab"; then fail 'passed a circuit lit from the start'; fi
grep -Fx 'sample#1 FAIL already in the expected state before the check' "$work/out" >/dev/null || fail 'no FAIL for a lit circuit'
if grep -Fx 'setblock 158 64 -850 redstone_block' "$work/commands" >/dev/null; then fail 'set a lit circuit going'; fi

if run "$lab" lit_redstone_lamp; then fail 'passed a circuit that never lights'; fi
grep -Fx 'sample#1 FAIL never reached the expected state' "$work/out" >/dev/null || fail 'no FAIL for a dead circuit'

# No gallery: nothing is written, and the ticking area still goes.
if run "$lab" grass_path; then fail 'ran without a gallery'; fi
if grep -E '^(setblock|replaceitem)' "$work/commands" >/dev/null; then fail 'wrote without a gallery'; fi
grep -Fx 'tickingarea remove crew-redstone-0' "$work/commands" >/dev/null || fail 'ticking area left behind on failure'

# A gallery built by another version stands there with another marker, so the
# pads may hold other exhibits: nothing may be written to any of them.
if run "$lab" lime_concrete; then fail 'ran against a gallery with another marker'; fi
if grep -E '^(setblock|replaceitem|fill|summon|kill)' "$work/commands" >/dev/null; then fail 'wrote to a gallery with another marker'; fi
grep -F 'the gallery is missing or was built by another version (testforblock 151 63 -835 lime_concrete failed)' "$work/out" >/dev/null ||
  fail 'no clear refusal for another marker'
grep -F 'build it again with courses.sh from the same version' "$work/out" >/dev/null || fail 'the refusal does not say what to do'
grep -Fx 'tickingarea remove crew-redstone-0' "$work/commands" >/dev/null || fail 'ticking area left behind on refusal'

# One probe of the gallery going unanswered is asked again.
SILENT_ONCE=lime_concrete WAIT_S=600 run "$lab" || fail 'one missing reply refused a standing gallery'
grep -Fx 'sample#1 PASS' "$work/out" >/dev/null || fail 'no PASS after one missing reply to a probe'

# No answer at all says nothing about the gallery, so it is not blamed.
if SILENT=lime_concrete run "$lab"; then fail 'ran with a probe unanswered'; fi
grep -F 'the server gave no answer for testforblock 151 63 -835 lime_concrete' "$work/out" >/dev/null ||
  fail 'no clear message for an unanswered probe'
if grep -F 'built by another version' "$work/out" >/dev/null; then fail 'blamed the gallery for an unanswered probe'; fi
if grep -E '^(setblock|replaceitem|fill|summon|kill)' "$work/commands" >/dev/null; then fail 'wrote with a probe unanswered'; fi
grep -Fx 'tickingarea remove crew-redstone-0' "$work/commands" >/dev/null || fail 'ticking area left behind on an unanswered probe'

# The gallery target is the crew lab's alone.
printf '# area 16 -800 31 -785\nfill 16 0 -800 31 0 -785 stone\n' >"$work/gallery.plan"
: >"$work/commands"
for other in k8s:jdwillmsen-prd/jdwillmsen-proving-grounds-prd-minecraft-bedrock-0 k8s:jdwillmsen-prd/jdwillmsen-minecraft-fwb-prd-minecraft-bedrock-0; do
  if env PATH="$work/bin:$PATH" SERVER_LOG="$work/server.log" COMMANDS="$work/commands" \
    bash "$here/courses.sh" --confirm-overwrite --plan "$work/gallery.plan" "$other" gallery >"$work/out" 2>&1; then
    fail "gallery built on $other"
  fi
  [[ ! -s $work/commands ]] || fail "sent gallery commands to $other"
done

echo 'PASS: redstone check targets, gallery guard and ticking area'
