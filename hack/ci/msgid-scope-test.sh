#!/usr/bin/env bash
# Offline test of hack/ci/msgid-scope.sh (no cluster, no network): a fake kubectl and a fake curl play the runtime in several modes.
#   old      the runtime answers a repeat with the first task (kagent 1.0.1)
#   new      the runtime refuses a repeat with another text: JSON-RPC -32600 "message ID was already used with a different request" (kagent 1.1)
#   other    some other error on the repeat (-32603)
#   timeout  the repeat gets no answer (curl exit 28)
#   second   the runtime opens a second task for the repeat
#   nolist   as new, and ListTasks is not answered
# Usage: hack/ci/msgid-scope-test.sh   (exit 1 on any failure). Needs bash, jq, python3.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
PASS=0; FAIL=0
ok(){ PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad(){ FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT; mkdir -p "$D/bin"
cat > "$D/bin/kubectl" <<'EOS'
#!/usr/bin/env bash
case "$*" in
  "config current-context") echo kind-fake ;;
  port-forward*) exec sleep 60 ;;
esac
exit 0
EOS
cat > "$D/bin/curl" <<'EOS'
#!/usr/bin/env bash
# fake runtime: state in $FAKE_DIR (one file per user+messageId holding "<task>|<text>|<context>")
body=""; user=""
# the user is the "sub" claim of the identity token (the runtime does not read X-User-Id)
while [ $# -gt 0 ]; do case "$1" in -d) body=$2; shift ;; -H) case "$2" in
  Authorization:\ Bearer\ *) c=$(printf '%s' "${2##*Bearer }" | cut -d. -f2 | tr '_-' '/+'); user=$(printf '%s' "$c" | { cat; printf '=='; } | base64 -d 2>/dev/null | jq -r .sub) ;;
  X-User-Id:*) echo "X-User-Id was sent: the runtime does not read it" >&2; exit 99 ;; esac; shift ;; esac; shift; done
[ -n "$body" ] || exit 0                        # the health probe
method=$(jq -r .method <<<"$body")
reply() { printf '%s\n200' "$1"; exit 0; }
if [ "$method" = ListTasks ]; then
  [ "$FAKE_MODE" != nolist ] || reply '{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"method not found"}}'
  ctx=$(jq -r .params.contextId <<<"$body"); n=$(grep -l "|$ctx\$" "$FAKE_DIR"/t.* 2>/dev/null | wc -l | tr -d ' ')
  n=$(( n + $(cat "$FAKE_DIR/extra.$ctx" 2>/dev/null || echo 0) ))
  reply "$(jq -nc --argjson n "$n" '{jsonrpc:"2.0",id:1,result:{tasks:[range($n)|{id:"x"}]}}')"
fi
mid=$(jq -r .params.message.messageId <<<"$body"); text=$(jq -r '.params.message.parts[0].text' <<<"$body")
f="$FAKE_DIR/t.$(printf '%s' "$user|$mid" | tr -c 'A-Za-z0-9' _)"
mk() { printf '{"jsonrpc":"2.0","id":1,"result":{"task":{"id":"%s","contextId":"%s","status":{"state":"TASK_STATE_COMPLETED"}}}}' "$1" "$2"; }
if [ ! -f "$f" ]; then n=$(ls "$FAKE_DIR" | wc -l | tr -d ' '); echo "task-$n|$text|ctx-$n" > "$f"; IFS='|' read -r t _ c < "$f"; reply "$(mk "$t" "$c")"; fi
IFS='|' read -r t txt c < "$f"
[ "$text" = "$txt" ] && reply "$(mk "$t" "$c")"      # an identical repeat: the first task, in every mode
case "$FAKE_MODE" in
  old) reply "$(mk "$t" "$c")" ;;
  new|nolist) reply '{"jsonrpc":"2.0","id":1,"error":{"code":-32600,"message":"message ID was already used with a different request"}}' ;;
  other) reply '{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"internal error"}}' ;;
  timeout) exit 28 ;;
  second) echo 1 > "$FAKE_DIR/extra.$c"; reply "$(mk "task-new" "$c")" ;;
esac
EOS
chmod +x "$D/bin/kubectl" "$D/bin/curl"
run() { rm -rf "$D/state"; mkdir -p "$D/state"; PATH="$D/bin:$PATH" FAKE_MODE=$1 FAKE_DIR="$D/state" GITHUB_ACTIONS=true KUBECTL="$D/bin/kubectl" bash "$HERE/msgid-scope.sh" > "$D/out.$1" 2>&1; echo $?; }
chk() { # mode expected-exit description grep-pattern
  local rc; rc=$(run "$1")
  if [ "$rc" = "$2" ] && { [ -z "${4:-}" ] || grep -q -- "$4" "$D/out.$1"; }; then ok "$3"; else bad "$3" "exit $rc (want $2); output: $(tail -n 6 "$D/out.$1" | tr '\n' '|')"; fi
}
chk old 0 "old runtime: the first task comes back on the repeat, one task in the conversation: passes" "the kagent 1.0.1 answer"
chk new 0 "new runtime: -32600 'already used with a different request', one task: passes" "the kagent 1.1 answer"
chk other 1 "any other error on the repeat fails" "neither the first task nor the -32600 refusal"
chk timeout 1 "a timeout on the repeat fails" "neither the first task nor the -32600 refusal"
chk second 1 "a second task for the repeat fails" "neither the first task nor the -32600 refusal"
chk nolist 0 "ListTasks not answered: the check says so and falls back to an identical repeat" "the runtime did not answer ListTasks"
echo; echo "passed=$PASS failed=$FAIL"; [ "$FAIL" -eq 0 ]
