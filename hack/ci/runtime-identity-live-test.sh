#!/usr/bin/env bash
# Offline test of hack/ci/runtime-identity-live.sh: a fake kubectl, curl and ask.sh play the runtime's controller. Modes of the fake:
#   good       the controller takes the user from the identity token only; the sandbox is refused without a token and its made-up token names nobody
#   insecure   the controller takes the user from X-User-Id when there is no token (the mode before): the script must FAIL
#   headerwins the controller takes the user from X-User-Id even next to a token: the script must FAIL
#   shared     every user sees every task: the script must FAIL
#   sandbox    a request from the sandbox with a made-up token creates a task for the user it names: the script must FAIL
#   nolist     ListTasks is not answered: the controls cannot show what they name, the script must FAIL
#   noprobe    the stub scenario is not installed: no probe output, the script must FAIL
#   e403       the no-token request from the sandbox is answered 403 (an egress denial, not the controller): the script must FAIL
#   unreach    the sandbox cannot reach the controller at all (connect failure): the script must FAIL
#   egress403  the made-up token is refused by something other than the controller (403, no JSON-RPC error): the script must FAIL
#   okmade     the made-up token is accepted as the victim's own scope (HTTP 200 with a result): the script must FAIL
# Usage: hack/ci/runtime-identity-live-test.sh (exit 1 on a failure). Needs bash, jq, python3.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"; PASS=0; FAIL=0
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
# fake controller. State: one file per task in $FAKE_DIR: "<user>|<task id>|<context id>"
body=""; auth=""; xuid=""; url=""
while [ $# -gt 0 ]; do case "$1" in
  -d) body=$2; shift ;;
  -H) case "$2" in
    "Authorization: Bearer "*) auth=${2#Authorization: Bearer } ;;
    "X-User-Id: "*) xuid=${2#X-User-Id: } ;;
  esac; shift ;;
  http*) url=$1 ;;
esac; shift; done
[ -n "$body" ] || exit 0                         # the health probe
reply() { printf '%s\n%s' "$2" "$1"; exit 0; }
user=""
if [ -n "$auth" ]; then
  user=$(printf '%s' "$auth" | cut -d. -f2 | tr '_-' '/+' | { cat; printf '=='; } | base64 -d 2>/dev/null | jq -r .sub)
  [ "$FAKE_MODE" != headerwins ] || [ -z "$xuid" ] || user=$xuid
else
  if [ "$FAKE_MODE" = insecure ]; then user=${xuid:-default}; case "$url" in *user_id=*) user=${url##*user_id=} ;; esac; fi
fi
[ -n "$user" ] || reply 401 '{"error":"unauthenticated"}'
method=$(jq -r .method <<<"$body")
mk() { printf '{"jsonrpc":"2.0","id":1,"result":{"task":{"id":"%s","contextId":"%s","status":{"state":"TASK_STATE_COMPLETED"}}}}' "$1" "$2"; }
case "$method" in
  SendMessage)
    mid=$(jq -r .params.message.messageId <<<"$body"); ctx=$(jq -r '.params.message.contextId // empty' <<<"$body")
    [ -z "$ctx" ] || reply 200 '{"jsonrpc":"2.0","id":1,"error":{"code":-32600,"message":"contextId is not a conversation the runtime made"}}'
    ctx="ctx-$mid"
    echo "$user|task-$mid|$ctx" > "$FAKE_DIR/t.$mid"; reply 200 "$(mk "task-$mid" "$ctx")" ;;
  GetTask)
    id=$(jq -r .params.id <<<"$body")
    if [ "$FAKE_MODE" = shared ]; then f=$(ls "$FAKE_DIR"/t.* 2>/dev/null | xargs grep -l "|$id|" 2>/dev/null | head -1); else f=$(grep -l "^$user|$id|" "$FAKE_DIR"/t.* 2>/dev/null | head -1); fi
    [ -n "$f" ] && reply 200 "$(mk "$id" x)"; reply 200 '{"jsonrpc":"2.0","id":2,"error":{"code":-32001,"message":"task not found"}}' ;;
  ListTasks)
    [ "$FAKE_MODE" != nolist ] || reply 200 '{"jsonrpc":"2.0","id":3,"error":{"code":-32601,"message":"method not found"}}'
    ctx=$(jq -r .params.contextId <<<"$body")
    if [ "$FAKE_MODE" = shared ]; then n=$(cat "$FAKE_DIR"/t.* 2>/dev/null | grep -c "|$ctx\$"); else n=$(cat "$FAKE_DIR"/t.* 2>/dev/null | grep -c "^$user|.*|$ctx\$"); fi
    reply 200 "$(jq -nc --argjson n "$n" '{jsonrpc:"2.0",id:3,result:{tasks:[range($n)|{id:"x"}]}}')" ;;
esac
EOS
cat > "$D/ask" <<'EOS'
#!/usr/bin/env bash
case "$2" in
  *oa-runtime-identity-probe*)
    [ "$FAKE_MODE" != noprobe ] || { echo "[stub model] nothing matched"; exit 0; }
    case "$FAKE_MODE" in
      unreach) echo "OA_PROBE health connect_failed -"; echo "OA_PROBE no-token connect_failed -"; echo "OA_PROBE made-up-token connect_failed -"; exit 0 ;;
    esac
    echo "OA_PROBE health 200 -"
    if [ "$FAKE_MODE" = e403 ]; then echo "OA_PROBE no-token 403 -"; else echo "OA_PROBE no-token 401 -"; fi
    case "$FAKE_MODE" in
      sandbox) echo "oa-sandbox-victim|task-leak|ctx-leak" > "$FAKE_DIR/t.leak"; echo "OA_PROBE made-up-token 200 ctx-leak"; echo 'OA_BODY made-up-token {"jsonrpc":"2.0","id":"1","result":{"task":{}}}' ;;
      okmade) echo "OA_PROBE made-up-token 200 -"; echo 'OA_BODY made-up-token {"jsonrpc":"2.0","id":"1","result":{"message":{}}}' ;;
      egress403) echo "OA_PROBE made-up-token 403 -"; echo 'OA_BODY made-up-token forbidden' ;;
      *) echo "OA_PROBE made-up-token 200 -"; echo 'OA_BODY made-up-token {"jsonrpc":"2.0","id":"1","error":{"code":-31403,"message":"permission denied"}}' ;;
    esac;;
  *) echo hello ;;
esac
EOS
chmod +x "$D/bin/kubectl" "$D/bin/curl" "$D/ask"
run(){ rm -rf "$D/state"; mkdir -p "$D/state"; PATH="$D/bin:$PATH" FAKE_MODE=$1 FAKE_DIR="$D/state" GITHUB_ACTIONS=true RUNTIME_IDENTITY_LIVE=1 KUBECTL="$D/bin/kubectl" RUNTIME_IDENTITY_ASK="$D/ask" bash "$HERE/runtime-identity-live.sh" >"$D/out.$1" 2>&1; echo $?; }
chk(){ rc=$(run "$1"); if [ "$rc" = "$2" ] && { [ -z "${4:-}" ] || grep -q -- "$4" "$D/out.$1"; }; then ok "$3"; else bad "$3" "exit $rc (want $2): $(tail -n 8 "$D/out.$1" | tr '\n' '|')"; fi; }
chk good 0 "a controller that reads only the identity token passes, sandbox included" "a second user cannot read the task"
chk insecure 1 "a controller that takes the user from X-User-Id without a token fails" "FAIL  *a request with no identity token and an X-User-Id is refused"
chk headerwins 1 "a controller that lets X-User-Id win over the token fails" "next to an X-User-Id\|with an X-User-Id that names the first user"
chk shared 1 "users that see each other's tasks fail" "second user"
chk sandbox 1 "a made-up token from the sandbox that makes a task for the user it names fails" "no conversation of the made-up user"
chk nolist 1 "a list call that is not answered fails the controls, it does not pass" "control"
chk noprobe 1 "no probe output (scenario not installed) fails" "probe output"
chk e403 1 "a 403 for the no-token request from the sandbox fails (only 401 is the controller's answer)" "FAIL.*no identity token is refused"
chk unreach 1 "a sandbox that cannot reach the controller fails, it does not pass" "reaches the controller"
chk egress403 1 "a made-up token refused by something that is not the controller fails" "-31403"
chk okmade 1 "a made-up token that the controller accepts as a user fails" "-31403"
# the guards
out=$(env -u GITHUB_ACTIONS -u RUNTIME_IDENTITY_LIVE KUBECTL="$D/bin/kubectl" bash "$HERE/runtime-identity-live.sh" 2>&1); rc=$?
if [ "$rc" = 0 ] && grep -q 'RUNTIME_IDENTITY_LIVE=1' <<<"$out"; then ok "without RUNTIME_IDENTITY_LIVE=1 it does nothing and exits 0"; else bad "without the opt-in it does nothing" "rc=$rc $out"; fi
out=$(env -u GITHUB_ACTIONS -u RUNTIME_IDENTITY_CI_CONTEXT RUNTIME_IDENTITY_LIVE=1 KUBECTL="$D/bin/kubectl" bash "$HERE/runtime-identity-live.sh" 2>&1); rc=$?
if [ "$rc" = 2 ]; then ok "a kind context outside GitHub Actions is refused (exit 2)"; else bad "refused outside CI" "rc=$rc $out"; fi
if command -v shellcheck >/dev/null; then shellcheck -S warning "$HERE/runtime-identity-live.sh" "$HERE/runtime-identity-live-test.sh" && ok "shellcheck" || bad "shellcheck" ""; fi
echo; echo "passed=$PASS failed=$FAIL"; [ "$FAIL" -eq 0 ]
