#!/usr/bin/env bash
# Live proof of AgentAccess (ADR 0016) on a cluster that ./install.sh set up with hack/ci/agent-access-ci-values.yaml (quick start, stub model, two gate replicas):
#   kind create cluster --name openagentix --config hack/kind-config.yaml
#   PROFILE=quickstart VALUES_FILE=hack/ci/agent-access-ci-values.yaml ./install.sh
#   AGENT_ACCESS_LIVE=1 hack/ci/agent-access-live.sh
# Opt-in: it does nothing without AGENT_ACCESS_LIVE=1. It refuses any cluster that is not a kind or k3d CI cluster. The e2e workflow runs it on request (input agent_access).
# Run it right after the install: the first AgentAccess it creates is the proof that the install waited for the quota on AgentAccess objects (no retry, one apply).
# What it checks, with a ServiceAccount of the namespace access-ci that no rule names at first, against EACH gate pod (port-forward to the pod, not the Service):
#   1. no rule: the caller gets 403 from every gate pod;
#   2. the first AgentAccess (applied once, right after the install) is accepted and Ready; the time to the first 200 (through the Service) and to a 200 on every pod is printed;
#   3. the user id: the caller's own id (access:access-ci:ci-caller:<name>) gets 200, another id gets 403; a method outside the rule (SendStreamingMessage) gets 403;
#   4. a rule that asks for a method the operator did not allow (CancelTask) is refused by the controller (Accepted=False);
#   5. the rule is deleted: the time until EVERY pod answers 403 is printed per pod and checked against the stated bound (REVOKE_BOUND seconds, default 120: the kubelet's
#      refresh of a mounted ConfigMap, 1 minute by default, plus the gate's check every 2 seconds). Nothing else is waited for: the polling is one request per pod per second or so.
# Nothing here uses a paid model. It never prints a token. Exit 1 when a check fails.
set -u
[ "${AGENT_ACCESS_LIVE:-0}" = 1 ] || { echo "agent-access-live: set AGENT_ACCESS_LIVE=1 to run this against the current cluster (it is opt-in)"; exit 0; }
K=${KUBECTL:-kubectl}
# the one guard of the live CI scripts (issue #212): kind or k3d only, a CI run or the named context, never kind-openagentix by hand; it reads the kubeconfig and nothing else
. "$(cd "$(dirname "$0")" && pwd)/lib/require-ci-context.sh"
KUBECTL=${KUBECTL:-kubectl}; export KUBECTL
require_ci_context agent-access-live AGENT_ACCESS_CI_CONTEXT
AGENTS_NS=${AGENTS_NAMESPACE:-kagent}; GATE_NS=${GATE_NAMESPACE:-openagentix-gateway}; CALLER_NS=access-ci; SA=ci-caller
AGENT=${AGENT_NAME:-quickstart}; RULE=ci-caller-quickstart
BOUND=${REVOKE_BOUND:-120}; GRANT_BOUND=${GRANT_BOUND:-180}
UID_PREFIX="access:$CALLER_NS:$SA:"
PASS=0; FAIL=0; PFS=""; TD=$(mktemp -d)
cleanup() {
  # shellcheck disable=SC2086
  [ -z "$PFS" ] || kill $PFS 2>/dev/null
  $K delete agentaccess "$RULE" "$RULE-bad" -n "$AGENTS_NS" --ignore-not-found --wait=false >/dev/null 2>&1
  rm -rf "$TD"
}
trap cleanup EXIT
ok()  { PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "got '$2', want '$3'"; fi; }
obs() { printf '  observed: %s\n' "$1"; }
now() { date +%s; }

echo "# setup: the caller's namespace and ServiceAccount, the gate pods"
$K get namespace "$CALLER_NS" >/dev/null 2>&1 || $K create namespace "$CALLER_NS" >/dev/null
$K get serviceaccount "$SA" -n "$CALLER_NS" >/dev/null 2>&1 || $K create serviceaccount "$SA" -n "$CALLER_NS" >/dev/null
TOKEN=$($K create token "$SA" -n "$CALLER_NS" --audience openagentix-a2a --duration 60m)
$K delete agentaccess "$RULE" "$RULE-bad" -n "$AGENTS_NS" --ignore-not-found >/dev/null 2>&1
mapfile -t PODS < <($K get pods -n "$GATE_NS" -l app=a2a-gate -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}')
check "two gate pods run" "${#PODS[@]}" 2
$K wait pod -l app=a2a-gate -n "$GATE_NS" --for=condition=Ready --timeout=120s >/dev/null 2>&1 || bad "the gate pods are Ready" "not within 120s"
PORTS=()
i=0
for p in "${PODS[@]}"; do
  port=$((18090 + i)); i=$((i + 1)); PORTS+=("$port")
  $K port-forward -n "$GATE_NS" "pod/$p" "$port:8080" >/dev/null 2>&1 &
  PFS="$PFS $!"
done
for port in "${PORTS[@]}"; do for _ in $(seq 1 50); do curl -fsS -o /dev/null "http://127.0.0.1:$port/healthz" 2>/dev/null && break; sleep 0.2; done; done
$K get agentdefinition "$AGENT" -n "$AGENTS_NS" >/dev/null 2>&1 || bad "the agent $AGENT exists" "install the quick start first"

# call <port> <method> <user id>: the HTTP status
call() {
  local body
  body=$(jq -nc --arg m "$2" --arg id "aa-$(now)-$RANDOM" '{jsonrpc:"2.0",id:1,method:$m,params:{message:{messageId:$id,role:"ROLE_USER",parts:[{text:"ping"}]}}}')
  curl -sS -o "$TD/body" -w '%{http_code}' --max-time 90 -X POST "http://127.0.0.1:$1/agents/$AGENTS_NS/$AGENT" \
    -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -H 'A2A-Version: 1.0' -H "X-User-Id: $3" -d "$body" 2>/dev/null || echo 000
}
OWN="${UID_PREFIX}alice"
all_pods() { local m=${2:-SendMessage} u=${3:-$OWN} out="" port; for port in "${PORTS[@]}"; do out="$out $(call "$port" "$m" "$u")"; done; echo "${out# }"; }

echo "# 1 no rule: every gate pod refuses the caller"
check "403 from every pod before any rule" "$(all_pods x)" "$(printf '403 %.0s' "${PODS[@]}" | sed 's/ $//')"

echo "# 2 the first AgentAccess after the install (one apply, no retry)"
cat > "$TD/rule.yaml" <<EOT
apiVersion: openagentix.io/v1alpha1
kind: AgentAccess
metadata: {name: $RULE, namespace: $AGENTS_NS}
spec:
  caller: {serviceAccount: {namespace: $CALLER_NS, name: $SA}}
  agents: [{name: $AGENT}]
  userId: {prefix: "$UID_PREFIX"}
  methods: [SendMessage]
EOT
T0=$(now)
if $K apply -f "$TD/rule.yaml" >"$TD/apply.out" 2>&1; then ok "the first AgentAccess is accepted by the API server on the first try"; else bad "the first AgentAccess is accepted by the API server on the first try" "$(head -c 300 "$TD/apply.out")"; fi
st() { $K get agentaccess "$RULE" -n "$AGENTS_NS" -o json 2>/dev/null | jq -r --arg t "$1" '[.status.conditions[]?|select(.type==$t)|.status+"/"+.reason]|first // "none"'; }
for _ in $(seq 1 60); do [ "$(st Ready)" = "True/Ready" ] && break; sleep 1; done
check "Accepted is True" "$(st Accepted)" "True/Accepted"
check "Ready is True (the rule is in the published list)" "$(st Ready)" "True/Ready"
obs "the controller marked the rule Ready $(( $(now) - T0 )) s after the apply"
# the first 200: through the Service the call may reach either pod; then both pods
SVCPORT=18099
$K port-forward -n "$GATE_NS" svc/a2a-gate "$SVCPORT:8080" >/dev/null 2>&1 &
PFS="$PFS $!"
for _ in $(seq 1 50); do curl -fsS -o /dev/null "http://127.0.0.1:$SVCPORT/healthz" 2>/dev/null && break; sleep 0.2; done
FIRST200=""
while [ $(( $(now) - T0 )) -lt "$GRANT_BOUND" ]; do
  c=$(call "$SVCPORT" SendMessage "$OWN")
  if [ "$c" = 200 ]; then FIRST200=$(( $(now) - T0 )); break; fi
  sleep 1
done
if [ -n "$FIRST200" ]; then ok "the caller gets 200 after the grant (first 200 after ${FIRST200} s)"; else bad "the caller gets 200 after the grant" "no 200 within ${GRANT_BOUND}s"; fi
obs "time from the apply to the first 200: ${FIRST200:-none} s"
declare -A GOT=()
while [ $(( $(now) - T0 )) -lt "$GRANT_BOUND" ] && [ "${#GOT[@]}" -lt "${#PORTS[@]}" ]; do
  for port in "${PORTS[@]}"; do [ -n "${GOT[$port]:-}" ] || { [ "$(call "$port" SendMessage "$OWN")" = 200 ] && GOT[$port]=$(( $(now) - T0 )); }; done
  sleep 1
done
check "every gate pod answers 200 after the grant" "${#GOT[@]}" "${#PORTS[@]}"
for port in "${PORTS[@]}"; do obs "pod on port $port: first 200 after ${GOT[$port]:-none} s"; done

echo "# 3 the user id and the method are checked by the gate"
check "another user id gets 403 on every pod" "$(all_pods x SendMessage alice)" "$(printf '403 %.0s' "${PODS[@]}" | sed 's/ $//')"
check "the user id of another caller gets 403 on every pod" "$(all_pods x SendMessage access:other-ns:other-sa:alice)" "$(printf '403 %.0s' "${PODS[@]}" | sed 's/ $//')"
check "a method outside the rule (SendStreamingMessage) gets 403 on every pod" "$(all_pods x SendStreamingMessage "$OWN")" "$(printf '403 %.0s' "${PODS[@]}" | sed 's/ $//')"

echo "# 4 a rule that asks for a method the operator did not allow is refused by the controller"
sed -e "s/$RULE/$RULE-bad/" -e 's/methods: \[SendMessage\]/methods: [CancelTask]/' -e "s/name: $SA}/name: $SA-two}/" "$TD/rule.yaml" > "$TD/bad.yaml"
if $K apply -f "$TD/bad.yaml" >/dev/null 2>&1; then
  for _ in $(seq 1 60); do [ "$($K get agentaccess "$RULE-bad" -n "$AGENTS_NS" -o json 2>/dev/null | jq -r '[.status.conditions[]?|select(.type=="Accepted")|.status+"/"+.reason]|first // "none"')" != none ] && break; sleep 1; done
  check "the rule with CancelTask is Accepted=False PolicyViolation" "$($K get agentaccess "$RULE-bad" -n "$AGENTS_NS" -o json | jq -r '[.status.conditions[]?|select(.type=="Accepted")|.status+"/"+.reason]|first // "none"')" "False/PolicyViolation"
else bad "the rule with CancelTask can be created (the controller, not the schema, refuses it)" "apply failed"; fi
$K delete agentaccess "$RULE-bad" -n "$AGENTS_NS" --ignore-not-found >/dev/null 2>&1

echo "# 5 the revoke: delete the rule, ask every pod until it answers 403 (bound ${BOUND} s)"
T1=$(now)
$K delete agentaccess "$RULE" -n "$AGENTS_NS" >/dev/null 2>&1 || bad "the rule is deleted" "delete failed"
declare -A REFUSED=(); declare -A N200=()
for port in "${PORTS[@]}"; do N200[$port]=0; done
while [ $(( $(now) - T1 )) -lt $(( BOUND + 120 )) ] && [ "${#REFUSED[@]}" -lt "${#PORTS[@]}" ]; do
  for port in "${PORTS[@]}"; do
    [ -z "${REFUSED[$port]:-}" ] || continue
    c=$(call "$port" SendMessage "$OWN")
    if [ "$c" = 403 ]; then REFUSED[$port]=$(( $(now) - T1 )); else N200[$port]=$(( ${N200[$port]} + 1 )); fi
  done
  sleep 1
done
LAST=0
for port in "${PORTS[@]}"; do
  obs "pod on port $port: first 403 ${REFUSED[$port]:-never} s after the delete, $((${N200[$port]})) calls answered before it"
  [ -z "${REFUSED[$port]:-}" ] || [ "${REFUSED[$port]}" -le "$LAST" ] || LAST=${REFUSED[$port]}
done
check "every gate pod refuses after the delete" "${#REFUSED[@]}" "${#PORTS[@]}"
obs "time until EVERY gate pod refuses the revoked caller: ${LAST} s (stated bound ${BOUND} s)"
if [ "${#REFUSED[@]}" = "${#PORTS[@]}" ] && [ "$LAST" -le "$BOUND" ]; then ok "the revoke is in force on every pod within ${BOUND} s (took ${LAST} s)"; else bad "the revoke is in force on every pod within ${BOUND} s" "took ${LAST} s"; fi
check "after that, 403 on every pod again (it stays refused)" "$(all_pods x)" "$(printf '403 %.0s' "${PODS[@]}" | sed 's/ $//')"

echo
echo "agent-access-live: passed=$PASS failed=$FAIL"
[ "$FAIL" = 0 ]
