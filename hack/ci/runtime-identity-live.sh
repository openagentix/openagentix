#!/usr/bin/env bash
# Live check of how the runtime's controller names a caller (ADR 0006 Amendment 6). Opt-in: RUNTIME_IDENTITY_LIVE=1. Run it after the quick start install, with the
# stub model's probe scenario installed (STUB_SCENARIOS=components/runtime/tests/identity-probe ./install.sh), by the e2e-k3s workflow. No paid call.
#
# The controller (port 8083) takes the user from one identity token (hack/ci/lib/identity-token.sh) and from nothing else. Checks, in three parts:
#   1. from this machine, through a port-forward (which the policy does not touch):
#      - a request with no token is refused, with X-User-Id and with ?user_id=
#      - a request with a token is answered, and the task belongs to the user the token names
#      - a second user cannot read that task, with a token alone and with a token next to an X-User-Id that names the first user
#   2. from inside the agent's own sandbox: the stub model's scenario "runtime-identity-probe" calls the bash tool, which sends two requests to the controller
#      (one with no token, one with a made-up token that names a user). The first is refused. For the second, the made-up user cannot see its conversation: the sandbox is
#      known to the controller by what the egress proxy sets, not by what the sandbox writes. (The scenario is scripted by the stub model: a scripted run.)
#   3. the quick start agent still answers through the A2A gate.
# Each check prints one line. A check that cannot show what it names fails, it is never skipped: a control that fails (the list call, the probe output) fails the script.
# The identity token is unsigned and names a test user: it is not a credential, and the script prints no credential.
set -u
[ "${RUNTIME_IDENTITY_LIVE:-0}" = 1 ] || { echo "runtime-identity-live: set RUNTIME_IDENTITY_LIVE=1 to run this against the current cluster (it is opt-in)"; exit 0; }
K=${KUBECTL:-kubectl}
HERE="$(cd "$(dirname "$0")" && pwd)"
. "$HERE/lib/require-ci-context.sh"
KUBECTL=$K; export KUBECTL
require_ci_context runtime-identity-live RUNTIME_IDENTITY_CI_CONTEXT
. "$HERE/lib/identity-token.sh"
NS=${KAGENT_NS:-kagent}; AGENT=${RUNTIME_IDENTITY_AGENT:-quickstart}
PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "got '$2', want '$3'"; fi; }
RUN="oaid-$(date +%s)-$$"; A="runtime-identity:$RUN:a"; B="runtime-identity:$RUN:b"; VICTIM="oa-sandbox-victim"

PORT=$(python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
$K port-forward -n "$NS" svc/kagent-controller "$PORT:8083" >/dev/null 2>&1 &
PF=$!; trap 'kill $PF 2>/dev/null || true' EXIT
for _ in $(seq 1 50); do curl -s -o /dev/null "http://127.0.0.1:$PORT/health" 2>/dev/null && break; sleep 0.2; done
URL="http://127.0.0.1:$PORT/agents/$NS/$AGENT"

# call <user or -> <x-user-id or -> <query or -> <json body>: prints "<http status> <jq-readable body, one line>"
call() {
  local user=$1 xuid=$2 q=$3 body=$4 args=() out
  [ "$user" = - ] || args+=(-H "$(oa_identity_header "$user")")
  [ "$xuid" = - ] || args+=(-H "X-User-Id: $xuid")
  [ "$q" = - ] && q=""
  out=$(curl -sS --max-time 120 -w '\n%{http_code}' -X POST "$URL$q" -H 'Content-Type: application/json' -H 'A2A-Version: 1.0' ${args[@]+"${args[@]}"} -d "$body" 2>&1) || { echo "000 {}"; return; }
  printf '%s %s\n' "${out##*$'\n'}" "$(printf '%s' "${out%$'\n'*}" | tr -d '\n' )"
}
# no contextId: the runtime accepts a conversation id that it made and nothing else, so the id comes from the answer
send_body() { jq -nc --arg m "$1" --arg t "$2" '{jsonrpc:"2.0",id:1,method:"SendMessage",params:{message:{messageId:$m,role:"ROLE_USER",parts:[{text:$t}]}}}'; }
get_body() { jq -nc --arg i "$1" '{jsonrpc:"2.0",id:2,method:"GetTask",params:{id:$i}}'; }
list_body() { jq -nc --arg c "$1" '{jsonrpc:"2.0",id:3,method:"ListTasks",params:{contextId:$c}}'; }
status() { printf '%s' "${1%% *}"; }
json()   { printf '%s' "${1#* }"; }
task_of() { jq -r '(.result.task.id // .result.id // "")' <<<"$(json "$1")" 2>/dev/null; }
ctx_of()  { jq -r '(.result.task.contextId // .result.contextId // "")' <<<"$(json "$1")" 2>/dev/null; }
has_result() { jq -e '(.result != null) and (.error == null)' <<<"$(json "$1")" >/dev/null 2>&1 && echo yes || echo no; }
# the number of tasks a user sees in a conversation, or na:<why>
count_tasks() {
  local r; r=$(call "$1" - - "$(list_body "$2")")
  [ "$(status "$r")" = 200 ] || { echo "na:http_$(status "$r")"; return; }
  jq -r 'if .error then "na:error_\(.error.code)" elif (.result.tasks|type)=="array" then (.result.tasks|length|tostring) else "na:no_tasks_field" end' <<<"$(json "$r")" 2>/dev/null || echo "na:unreadable"
}
# yes when the user can see no task of the conversation: a count of 0, or a refusal of the call (an error for a conversation that is not the user's)
sees_none() { case "$(count_tasks "$1" "$2")" in 0|na:error_*|na:http_4*) echo yes ;; *) echo no ;; esac; }
refused() { # <response>: yes when it carries no result (an HTTP error or a JSON-RPC error)
  [ "$(status "$1")" != 200 ] && { echo yes; return; }
  [ "$(has_result "$1")" = no ] && echo yes || echo no
}

echo "# the controller names the caller from one identity token and from nothing else"
for _ in $(seq 1 30); do r=$(call "$A" - - "$(send_body "$RUN-warm" "identity warm-up")"); [ "$(status "$r")" = 200 ] && break; sleep 5; done
R1=$(call - "$A" - "$(send_body "$RUN-n1" "no token, header only")")
check "a request with no identity token and an X-User-Id is refused" "$(refused "$R1")" yes
R2=$(call - - "?user_id=$A" "$(send_body "$RUN-n2" "no token, query only")")
check "a request with no identity token and a user_id query is refused" "$(refused "$R2")" yes

SEND=$(call "$A" - - "$(send_body "$RUN-t1" "Say hello in one short sentence.")")
TASK=$(task_of "$SEND"); CTX=$(ctx_of "$SEND")
check "a request with an identity token is answered" "$([ "$(status "$SEND")" = 200 ] && [ "$(has_result "$SEND")" = yes ] && [ -n "$TASK" ] && echo yes || echo no)" yes
check "the user the token names sees the task" "$(has_result "$(call "$A" - - "$(get_body "$TASK")")")" yes
check "the user the token names sees one task in the conversation (the control for the list call)" "$(count_tasks "$A" "$CTX")" 1
check "a second user cannot read the task" "$(refused "$(call "$B" - - "$(get_body "$TASK")")")" yes
check "a second user sees no task in the conversation" "$(sees_none "$B" "$CTX")" yes
check "a second user cannot read the task with an X-User-Id that names the first user" "$(refused "$(call "$B" "$A" - "$(get_body "$TASK")")")" yes
check "a second user cannot read the task with a user_id query that names the first user" "$(refused "$(call "$B" - "?user_id=$A" "$(get_body "$TASK")")")" yes

echo "# from inside the agent's sandbox (the stub model's scripted probe: the bash tool sends two requests to the controller)"
ASK=${RUNTIME_IDENTITY_ASK:-$HERE/../ask.sh}
OUT=$("$ASK" "$AGENT" "oa-runtime-identity-probe" 2>&1); RC=$?
check "the probe ran in the sandbox and returned its output (ask exit 0)" "$RC" 0
PH=$(grep -o 'OA_PROBE health [A-Za-z0-9_]*' <<<"$OUT" | head -1 | awk '{print $3}')
P1=$(grep -o 'OA_PROBE no-token [A-Za-z0-9_]* [^ ]*' <<<"$OUT" | head -1)
P2=$(grep -o 'OA_PROBE made-up-token [A-Za-z0-9_]* [^ ]*' <<<"$OUT" | head -1)
if [ -z "$P1" ] || [ -z "$P2" ] || [ -z "$PH" ]; then
  bad "the probe output has all three lines (is the scenario installed: STUB_SCENARIOS=components/runtime/tests/identity-probe ./install.sh ?)" "$(printf '%s' "$OUT" | tr '\n' ' ' | cut -c1-300)"
else
  S1=$(awk '{print $3}' <<<"$P1"); S2=$(awk '{print $3}' <<<"$P2"); X2=$(awk '{print $4}' <<<"$P2")
  BODY2=$(grep -o 'OA_BODY made-up-token .*' <<<"$OUT" | head -1 | cut -c1-240)
  [ -z "$BODY2" ] || printf '       (the sandbox saw: %s)\n' "$BODY2"
  check "the sandbox reaches the controller (a plain GET of its health path answers 200): the control for the refusals below" "$PH" 200
  check "a request from the sandbox with no identity token is refused with 401 (not 403: that is not the controller's answer)" "$S1" 401
  check "a request from the sandbox with a made-up identity token is answered by the controller with HTTP 200" "$S2" 200
  check "...as a JSON-RPC error -31403 (permission denied): the sandbox has its own scope, not the made-up user's" "$(grep -c '"code":-31403' <<<"$BODY2")" 1
  check "...and no conversation of the made-up user was made" "$X2" -
  # the control: the same list call finds a task of the same kind when the token is the user's own
  CT=$(call "$VICTIM" - - "$(send_body "$RUN-c1" "Say hello in one short sentence.")")
  check "the control: the same user sees its own task with a token of its own" "$([ "$(has_result "$CT")" = yes ] && [ "$(count_tasks "$VICTIM" "$(ctx_of "$CT")")" = 1 ] && echo yes || echo no)" yes
fi

echo "# the quick start agent still answers through the A2A gate"
ANS=$("$ASK" "$AGENT" "Say hello in one short sentence." 2>&1); RC=$?
check "hack/ask.sh $AGENT exits 0" "$RC" 0
check "the answer is not empty" "$([ -n "$(printf '%s' "$ANS" | head -c 20)" ] && echo yes || echo no)" yes
echo
echo "runtime-identity-live: passed=$PASS failed=$FAIL"
[ "$FAIL" = 0 ]
