#!/usr/bin/env bash
# Checks arena.sh argument handling without a server: a relative --waves path
# must survive the cd into the module root.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
fail() { echo "arena.test.sh: $*" >&2; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin" "$tmp/run"
cat >"$tmp/bin/go" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$@" >>"$CALL_LOG"
prev=
for a in "$@"; do
  if [[ $prev == --layout ]]; then cp "$a" "$CALL_LOG.layout"; fi
  prev=$a
done
if [[ ${2:-} == ./minecraft/crew/cmd/labcourses ]]; then
  echo '{"layout":true}'
fi
EOF
chmod +x "$tmp/bin/go"
: >"$tmp/waves.yaml"

(cd "$tmp" && CALL_LOG="$tmp/calls" PATH="$tmp/bin:$PATH" "$here/arena.sh" run testlab --waves waves.yaml >/dev/null)

grep -Fxq -- "$tmp/waves.yaml" "$tmp/calls" ||
  fail "relative --waves was not made absolute against the caller's cwd"
grep -Fxq -- "run" "$tmp/calls" || fail "the director never ran"

: >"$tmp/calls"
(cd "$tmp" && CALL_LOG="$tmp/calls" PATH="$tmp/bin:$PATH" "$here/arena.sh" boss k8s:ns/pod --mob warden --log runs/log.jsonl >/dev/null)
grep -Fxq -- "$tmp/runs/log.jsonl" "$tmp/calls" ||
  fail "relative --log was not made absolute against the caller's cwd"
grep -Fxq -- "boss" "$tmp/calls" || fail "boss never reached the director"

(cd "$tmp" && CALL_LOG="$tmp/calls" PATH="$tmp/bin:$PATH" "$here/arena.sh" dragon k8s:ns/pod --log runs/dragon.jsonl >/dev/null)
grep -Fxq -- "$tmp/runs/dragon.jsonl" "$tmp/calls" ||
  fail "relative dragon --log was not made absolute against the caller's cwd"
grep -Fxq -- "dragon" "$tmp/calls" || fail "dragon never reached the director"

rm -f "$tmp/calls.layout"
(cd "$tmp" && CALL_LOG="$tmp/calls" PATH="$tmp/bin:$PATH" "$here/arena.sh" run testlab >/dev/null)
grep -Fxq '{"layout":true}' "$tmp/calls.layout" || fail "without --colosseum the director must get the labcourses layout"

: >"$tmp/calls"
rm -f "$tmp/calls.layout"
(cd "$tmp" && CALL_LOG="$tmp/calls" PATH="$tmp/bin:$PATH" "$here/arena.sh" --colosseum run testlab >/dev/null)
cmp -s "$tmp/calls.layout" "$here/colosseum/layout.json" || fail "--colosseum must hand the director colosseum/layout.json"
if grep -Fxq arena-layout "$tmp/calls"; then fail "--colosseum must not ask labcourses for a layout"; fi

"$here/arena.sh" --colosseum layout | cmp -s - "$here/colosseum/layout.json" || fail "--colosseum layout must print colosseum/layout.json"
"$here/arena.sh" --colosseum --out "$tmp/out.json" layout
cmp -s "$tmp/out.json" "$here/colosseum/layout.json" || fail "--out must receive the colosseum layout"

# The build's error count. The stub plays the server: a probe logs the loaded
# column, and writing the plan logs $DURING, then the end marker's reply.
cat >"$tmp/bin/kubectl" <<'EOF'
#!/usr/bin/env bash
ts='[2026-11-27 08:15:00:000'
case " $* " in
  *" send-command testforblock "*)
    args="$*"
    read -r x y z _ <<<"${args##*testforblock }"
    printf '%s INFO] Successfully found the block at %s,%s,%s.\n' "$ts" "$x" "$y" "$z" >>"$SERVER_LOG"
    ;;
  *" sh -c "*)
    printf '%s\n' "$DURING" >>"$SERVER_LOG"
    printf '%s INFO] Successfully found the block at 16,318,-800.\n' "$ts" >>"$SERVER_LOG"
    ;;
  *" logs "*) cat "$SERVER_LOG" ;;
esac
EOF
printf '#!/usr/bin/env bash\nexit 0\n' >"$tmp/bin/sleep"
chmod +x "$tmp/bin/kubectl" "$tmp/bin/sleep"
printf '# area 16 -800 31 -785\nfill 16 0 -800 31 0 -785 stone\n' >"$tmp/arena.plan"

build() {
  : >"$tmp/server.log"
  PATH="$tmp/bin:$PATH" SERVER_LOG="$tmp/server.log" DURING="$1" \
    "$here/arena.sh" --confirm-overwrite --plan "$tmp/arena.plan" build k8s:lab/server
}

# The console tools mark their replies by removing areas nobody added, and one
# may be running while a build is.
build '[2026-11-27 08:15:01:000 ERROR] No ticking areas named crew-reply-1798179337000000000-1-open exist in the current dimension.
[2026-11-27 08:15:01:000 ERROR] No ticking areas named arenarepair-probe-1798179337000000000 exist in the current dimension.' >"$tmp/markers.out" ||
  fail "reply markers failed the build: $(cat "$tmp/markers.out")"
grep -Fxq 'arena.sh: built arena (2 commands, 0 errors)' "$tmp/markers.out" || fail "reply markers were counted"

if build '[2026-11-27 08:15:01:000 ERROR] No ticking areas named crew-arena-9 exist in the current dimension.' >"$tmp/area.out"; then
  fail "a missing area passed the build"
fi
grep -Fxq 'arena.sh: built arena (2 commands, 1 errors)' "$tmp/area.out" || fail "a missing area was not counted"

echo ok
