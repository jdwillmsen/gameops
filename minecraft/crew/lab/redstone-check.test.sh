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
    # A circuit reads as off until the check has set it going.
    if [[ $block == "${MISSING:-}" ]] || { [[ $block == lit_redstone_lamp ]] && ! grep -q '^setblock' "$COMMANDS"; }; then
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
    if [[ ${LOSE_LOGS:-} == true && -s $COMMANDS ]]; then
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
check sample#1
expect testforblock 160 64 -850 lit_redstone_lamp
set setblock 158 64 -850 redstone_block
reset setblock 158 64 -850 air
PLAN

lab=k8s:jdwillmsen-prd/jdwillmsen-crew-lab-prd-minecraft-bedrock-0

# run <target> [missing block]. With no time to wait, every state is looked at
# once, so what was seen decides the result and not when the clock ticked.
run() {
  : >"$work/server.log"
  : >"$work/commands"
  env PATH="$work/bin:$PATH" SERVER_LOG="$work/server.log" COMMANDS="$work/commands" MISSING="${2:-}" \
    CHECK_TIMEOUT_S=0 bash "$here/redstone-check.sh" --plan "$work/checks" "$1" >"$work/out" 2>&1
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

# No gallery: nothing is written, and the ticking area still goes.
if run "$lab" grass_path; then fail 'ran without a gallery'; fi
if grep -E '^(setblock|replaceitem)' "$work/commands" >/dev/null; then fail 'wrote without a gallery'; fi
grep -Fx 'tickingarea remove crew-redstone-0' "$work/commands" >/dev/null || fail 'ticking area left behind on failure'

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
