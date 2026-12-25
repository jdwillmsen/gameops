#!/usr/bin/env bash
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin"

# The stub plays the server: a testforblock probe logs the loaded-column
# reply, and writing the plan to the server's stdin logs $DURING (the build's
# own replies and anything else the server says meanwhile), then the end
# marker's reply, then $AFTER.
cat >"$work/bin/kubectl" <<'EOF'
#!/usr/bin/env bash
ts='[2026-11-27 08:15:00:000'
case " $* " in
  *" send-command testforblock "*)
    args="$*"
    read -r x y z _ <<<"${args##*testforblock }"
    printf '%s INFO] Successfully found the block at %s,%s,%s.\n' "$ts" "$x" "$y" "$z" >>"$SERVER_LOG"
    ;;
  *" send-command "*) ;;
  *" cp "*) ;;
  *" sh -c "*)
    echo built >>"$SERVER_LOG.plans"
    if [[ -n $DURING ]]; then printf '%s\n' "$DURING" >>"$SERVER_LOG"; fi
    printf '%s INFO] Successfully found the block at 16,318,-800.\n' "$ts" >>"$SERVER_LOG"
    if [[ -n $AFTER ]]; then printf '%s\n' "$AFTER" >>"$SERVER_LOG"; fi
    ;;
  *" logs "*)
    if [[ ${REFUSE_LOGS:-} == true || ! "$*" =~ --since-time=[0-9-]+T[0-9:]+(\.[0-9]+)?Z ]]; then
      echo 'error: invalid argument for --since-time' >&2
      exit 1
    fi
    # The read after the one that shows the end marker is the error count.
    if [[ ${LOSE_LOGS:-} == true && -e $SERVER_LOG.marker ]]; then
      echo 'error: connection refused' >&2
      exit 1
    fi
    if grep -q 'at 16,318,-800\.' "$SERVER_LOG"; then touch "$SERVER_LOG.marker"; fi
    cat "$SERVER_LOG"
    ;;
  *) exit 1 ;;
esac
EOF
cat >"$work/bin/sleep" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
# BusyBox date: no %N, and the format ends there.
cat >"$work/bin/date" <<'STUB'
#!/usr/bin/env bash
exec "$REAL_DATE" "${@%\%N*}"
STUB
REAL_DATE=$(command -v date)
export REAL_DATE
chmod +x "$work/bin/kubectl" "$work/bin/sleep" "$work/bin/date"
printf '# area 16 -800 31 -785\nfill 16 0 -800 31 0 -785 stone\n' >"$work/grounds.plan"

# <during> and <after> are server log lines, newline-separated.
run() {
  : >"$work/server.log"
  rm -f "$work/server.log.marker"
  env PATH="$work/bin:$PATH" SERVER_LOG="$work/server.log" DURING="$1" AFTER="$2" \
    timeout 20 bash "$here/courses.sh" --confirm-overwrite --plan "$work/grounds.plan" k8s:lab/server grounds
}

# A unit kit script error mid-build is the server's business, not the field's.
run '[2026-11-27 08:15:01:000 ERROR] [Scripting] InvalidEntityError: Failed to get property of entity
[2026-11-27 08:15:01:000 INFO] Successfully filled 256 blocks' '' >"$work/scripting.out"
grep -Fx 'courses.sh: built grounds (2 commands, 0 errors)' "$work/scripting.out"

# Errors after the end marker belong to whatever ran next.
run '' '[2026-11-27 08:16:00:000 ERROR] Syntax error: Unexpected "items": at "xecute if >>items<< block 600"' >"$work/after.out"
grep -Fx 'courses.sh: built grounds (2 commands, 0 errors)' "$work/after.out"

# The known-harmless replies stay harmless.
run '[2026-11-27 08:15:01:000 ERROR] 0 blocks filled
[2026-11-27 08:15:01:000 ERROR] Feature could not be placed at this location.' '' >"$work/allowed.out"
grep -Fx 'courses.sh: built grounds (2 commands, 0 errors)' "$work/allowed.out"

# The console tools mark their replies by removing areas nobody added, and one
# may be running while a build is.
run '[2026-11-27 08:15:01:000 ERROR] No ticking areas named crew-reply-1798179337000000000-1-open exist in the current dimension.
[2026-11-27 08:15:01:000 ERROR] No ticking areas named crew-reply-1798179337000000000-1-done exist in the current dimension.
[2026-11-27 08:15:01:000 ERROR] No ticking areas named arenarepair-probe-1798179337000000000 exist in the current dimension.' '' >"$work/markers.out"
grep -Fx 'courses.sh: built grounds (2 commands, 0 errors)' "$work/markers.out"

# Any other missing area is still an error.
if run '[2026-11-27 08:15:01:000 ERROR] No ticking areas named crew-course-9 exist in the current dimension.' '' >"$work/area.out"; then
  echo 'a missing area passed the build' >&2
  exit 1
fi
grep -Fx 'courses.sh: built grounds (2 commands, 1 errors)' "$work/area.out"

# One of the plan's own commands failing fails the build.
if run '[2026-11-27 08:15:01:000 ERROR] Cannot place blocks outside of the selected area' '' >"$work/own.out"; then
  echo 'a failed plan command passed the build' >&2
  exit 1
fi
grep -Fx 'courses.sh: built grounds (2 commands, 1 errors)' "$work/own.out"

# A column that never loaded leaves a hole in the field.
if run '[2026-11-27 08:15:01:000 ERROR] Cannot place blocks outside of the world' '' >"$work/unloaded.out"; then
  echo 'an unloaded column passed the build' >&2
  exit 1
fi
grep -Fx 'courses.sh: built grounds (2 commands, 1 errors)' "$work/unloaded.out"

# A log that cannot be read stops the build before it touches the field.
rm -f "$work/server.log.plans"
if REFUSE_LOGS=true run '' '' >"$work/refused.out" 2>&1; then
  echo 'a build passed without a readable log' >&2
  exit 1
fi
grep -F 'courses.sh: cannot read the server log since ' "$work/refused.out"
[[ ! -e $work/server.log.plans ]] || {
  echo 'a plan was sent without a readable log' >&2
  exit 1
}

# Losing the log between the end marker and the error count is not a clean
# build.
if LOSE_LOGS=true run '[2026-11-27 08:15:01:000 ERROR] Cannot place blocks outside of the world' '' >"$work/lost.out" 2>&1; then
  echo 'a build passed without its error count' >&2
  exit 1
fi
grep -F 'courses.sh: cannot read the server log since ' "$work/lost.out"

echo 'PASS: courses build error count and log time'
