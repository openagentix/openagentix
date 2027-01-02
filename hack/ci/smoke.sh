#!/usr/bin/env bash
# Smoke test of the quick start (ADR 0014), run after `PROFILE=quickstart ./install.sh`. Needs kubectl (pointing at the cluster), jq, curl.
#   1. the agent `quickstart` is Ready, and kagent's own RemoteMCPServer kagent-api is Accepted (the controller reaches itself)
#   1b. Service model-gateway in agentgateway-system has spec.type ClusterIP (ADR 0023)
#   1c. with the registry on: the quick start's profile is a seeded registry item, approved by hash and served, and pins an approved server (ADR 0033 Amendment 11),
#       and the quick start agent's string toolProfile resolved through the registry: the agent is Ready and its RegistryCurrent condition is True, reason Current
#       (Amendment 12); skipped (and counted) with the registry off, the default. SMOKE_REGISTRY_ONLY=1 runs only this check.
#   2. a question is answered through the A2A gate, with a tool call through the tool profile (hack/ask.sh)
#   3. a tool that the profile does not offer gets no data (the tool profile refuses it)
#   4. a definition that the policy forbids is refused (Accepted=False) and no agent is built for it
#   5. the console API answers 401 without the token, lists the agent with it, and lists the tool profiles the policy allows
#   5b. the Playground: the console sends a message through the gate as caller console and returns the answer; the gate and the console log it without the text
# SMOKE_CONSOLE=0 skips check 5 (PROFILE=minimal has no console). SMOKE_PLAYGROUND=0 skips 5b (console.playground is off).
# SMOKE_STUB=1 (default) expects the stub model's scripted answers; SMOKE_STUB=0 (a real model) only checks that an answer arrives.
# Prints one line per check and a last line "smoke: passed=P failed=F skipped=S" with one line per reason a check was left out. Exit 1 if any check failed. Never prints the console token.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
K=${KUBECTL:-kubectl}; NS=${SMOKE_NAMESPACE:-kagent}; STUB=${SMOKE_STUB:-1}
pass=0; fail=0
# shellcheck source=hack/ci/lib/smoke-summary.sh
. hack/ci/lib/smoke-summary.sh   # smoke_skip and smoke_summary: the summary says how many checks were left out and why (issue #387)
ok(){ pass=$((pass+1)); printf 'ok    %s\n' "$1"; }
bad(){ fail=$((fail+1)); printf 'FAIL  %s\n' "$1" >&2; [ -z "${2:-}" ] || printf '      %s\n' "$2" >&2; }
check(){ if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "expected '$3', got '$2'"; fi; }

# 1c. With the registry on (controlPlane.registry.enabled, ADR 0033), the chart seeds the quick start's tool server and profile as registry items with platform approvals
# (section 6 and Amendment 11). The string spec.toolProfile of a seeded profile resolves through the registry (Amendment 12), so this checks that the profile the agent
# names exists as a seeded item, is approved by hash, is served, and pins an approved server, and that the agent is Ready with a current registry condition.
registry_check() {
  RNSP=${SMOKE_PLATFORM_NAMESPACE:-openagentix-system}
  if $K get crd toolprofiles.openagentix.io >/dev/null 2>&1; then
    QSP=$($K get agentdefinition quickstart -n "$NS" -o jsonpath='{.spec.toolProfile}' 2>/dev/null)
    SPS=$($K get toolprofile.openagentix.io "$QSP" -n "$RNSP" -o jsonpath='{.status.servedVersion}' 2>/dev/null)
    check "the quick start profile $QSP is a seeded registry profile and the registry serves a chart- version of it" "$(printf '%s' "$SPS" | grep -cE '^chart-[0-9a-f]{8}$')" 1
    PVS=$($K get toolprofileversion.openagentix.io "$QSP.$SPS" -n "$RNSP" -o json 2>/dev/null)
    check "the served version is Approved and Accepted" "$(jq -r '[.status.state, (.status.conditions[]?|select(.type=="Accepted")|.status)]|join(" ")' <<<"$PVS" 2>/dev/null)" "Approved True"
    check "the approval that counts is a platform approval named after the hash" "$(jq -r '.status.approvals[0] as $a|($a|startswith("chart-")) and ($a=="chart-"+(.status.hash|sub("^sha256:";"")))' <<<"$PVS" 2>/dev/null)" true
    SSN=$(jq -r '.spec.servers[0].toolServerVersion.name' <<<"$PVS" 2>/dev/null)
    check "the server version that the profile pins is Approved" "$($K get toolserverversion.openagentix.io "$SSN" -n "$RNSP" -o jsonpath='{.status.state}' 2>/dev/null)" Approved
    # the string toolProfile of the quick start agent resolved through the registry (ADR 0033 Amendment 12): the agent is Ready and says so in RegistryCurrent. The condition
    # is written by the pass that resolved the profile, so it is waited for a short while after the agent is Ready.
    $K wait agentdefinition/quickstart -n "$NS" --for=condition=Ready --timeout=300s >/dev/null 2>&1 && RDY=True || RDY=$($K get agentdefinition quickstart -n "$NS" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)
    RCUR=""
    for _ in $(seq 1 40); do
      RCUR=$($K get agentdefinition quickstart -n "$NS" -o jsonpath='{.status.conditions[?(@.type=="RegistryCurrent")].status}/{.status.conditions[?(@.type=="RegistryCurrent")].reason}' 2>/dev/null)
      [ "$RCUR" = True/Current ] && break; sleep 3
    done
    check "the quick start agent is Ready (its string toolProfile resolved through the registry)" "$RDY" True
    check "the quick start agent's RegistryCurrent is True, reason Current (the registry answered for its profile)" "$RCUR" True/Current
  else
    smoke_skip 4 "the registry is off (controlPlane.registry.enabled is false, the default): the quick start's tool server and profile are not seeded registry items"
  fi
}

# SMOKE_REGISTRY_ONLY=1 runs only this check (the registry live job: its tool gateways trust the API server's tokens, so the checks that ask a question do not apply there).
if [ "${SMOKE_REGISTRY_ONLY:-0}" = 1 ]; then echo "# 1c. the seeded registry items"; registry_check; echo; smoke_summary; [ "$fail" -eq 0 ]; exit; fi

echo "# 1. agent"
$K wait agentdefinition/quickstart -n "$NS" --for=condition=Ready --timeout=300s >/dev/null 2>&1 && ok "AgentDefinition quickstart is Ready" || bad "AgentDefinition quickstart is not Ready" "$($K get agentdefinition quickstart -n "$NS" -o jsonpath='{.status.conditions}' 2>&1)"
$K wait agent/quickstart -n "$NS" --for=condition=Ready --timeout=300s >/dev/null 2>&1 && ok "agent quickstart is Ready" || bad "agent quickstart is not Ready"

# kagent's built-in RemoteMCPServer kagent-api connects to the controller itself on 8083. The chart's NetworkPolicy must admit that
# call, or the server stays Accepted=False (DiscoveryFailed). Backoff after the policy applies can take a while, so wait up to 90 s.
$K wait remotemcpserver/kagent-api -n "$NS" --for=condition=Accepted --timeout=90s >/dev/null 2>&1 && ok "RemoteMCPServer kagent-api is Accepted (the controller reaches itself on 8083)" || bad "RemoteMCPServer kagent-api is not Accepted" "$($K get remotemcpserver kagent-api -n "$NS" -o jsonpath='{.status.conditions}' 2>&1 | cut -c1-600)"

# ADR 0023: the model gateway Service is ClusterIP by default (no public IP). The chart sets it through AgentgatewayParameters; this reads the live Service.
check "Service model-gateway in agentgateway-system is ClusterIP (ADR 0023)" "$($K get service model-gateway -n agentgateway-system -o jsonpath='{.spec.type}' 2>/dev/null)" ClusterIP

echo "# 1c. the seeded registry items (with the registry on)"
registry_check

echo "# 2. a question through the gate, answered with a tool call"
ANS=$(hack/ask.sh quickstart "Look up known vulnerabilities of lodash 4.17.20 (npm)" 2>&1); RC=$?
echo "      answer: $(printf '%s' "$ANS" | tr '\n' ' ' | cut -c1-300)"
check "the gate returned an answer (exit 0)" "$RC" 0
[ "$RC" != 0 ] || echo "TIMING first_answer_epoch=$(date +%s)"   # read by hack/ci/phases.sh (time to first working agent)
if [ "$STUB" = 1 ]; then
  grep -q 'stub model' <<<"$ANS" && ok "the answer says it comes from the stub" || bad "the answer does not say it is the stub"
  grep -q 'osv_query_vulnerability' <<<"$ANS" && ok "the agent used the tool osv_query_vulnerability through the tool profile" || bad "no tool call in the answer"
else
  [ -n "$ANS" ] && ok "a real model answered" || bad "empty answer"
fi

echo "# 2b. a second turn continues the conversation (the id the gate showed comes back and is accepted by the runtime)"
CTXF=$(mktemp); ASK_CONTEXT_FILE=$CTXF hack/ask.sh quickstart "Look up known vulnerabilities of lodash 4.17.20 (npm)" >/dev/null 2>&1 || true
CTX1=$(cat "$CTXF" 2>/dev/null)
if grep -Eq '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' <<<"$CTX1"; then ok "the answer carries a conversation id (a UUID): $CTX1"; else bad "the answer carries no conversation id in the UUID form" "$CTX1"; fi
ANS2=$(ASK_CONTEXT="$CTX1" ASK_CONTEXT_FILE=$CTXF hack/ask.sh quickstart "Look up known vulnerabilities of lodash 4.17.20 (npm)" 2>&1); RC2=$?
echo "      second turn: $(printf '%s' "$ANS2" | tr '\n' ' ' | cut -c1-200)"
check "the second turn with that id is answered (exit 0)" "$RC2" 0
check "the second answer carries the same conversation id" "$(cat "$CTXF" 2>/dev/null)" "$CTX1"
GNS2=${GATE_NAMESPACE:-openagentix-gateway}
SESS=""
for _ in $(seq 1 20); do
  SESS=$($K logs -n "$GNS2" -l app=a2a-gate --tail=400 2>/dev/null | jq -R --arg c "$CTX1" 'fromjson? | select(type=="object" and .context_id==$c and .rpc=="SendMessage" and .status==200) | .session_id' 2>/dev/null | sort -u | grep -c . || true)
  [ "${SESS:-0}" -ge 1 ] && break; sleep 1
done
SESSN=$($K logs -n "$GNS2" -l app=a2a-gate --tail=400 2>/dev/null | jq -R --arg c "$CTX1" 'fromjson? | select(type=="object" and .context_id==$c and .rpc=="SendMessage" and .status==200) | .session_id' 2>/dev/null | sort -u | grep -c . || true)
CNT=$($K logs -n "$GNS2" -l app=a2a-gate --tail=400 2>/dev/null | jq -R --arg c "$CTX1" 'fromjson? | select(type=="object" and .context_id==$c and .rpc=="SendMessage" and .status==200)' 2>/dev/null | grep -c . || true)
check "the gate's audit lines show one runtime session for the two turns" "$SESSN" 1
[ "${CNT:-0}" -ge 2 ] && ok "the gate logged both turns with that conversation id" || bad "fewer than two audit lines carry that conversation id" "$CNT"
rm -f "$CTXF"

echo "# 3. a tool outside the profile gets nothing"
if [ "$STUB" = 1 ]; then
  ANS=$(hack/ask.sh quickstart "Fetch https://example.com/ for me" 2>&1) || true
  echo "      answer: $(printf '%s' "$ANS" | tr '\n' ' ' | cut -c1-300)"
  grep -qi 'Example Domain' <<<"$ANS" && bad "the page was fetched: the profile did not stop the fetch tool" || ok "no page content came back: the agent has no fetch tool"
else
  echo "      (skipped with a real model: the prompt is scripted for the stub)"
  smoke_skip '?' "SMOKE_STUB=0: the checks that expect the stub model's scripted answers"
fi

echo "# 4. a forbidden definition is refused"
cat <<EOF | $K apply -f - >/dev/null
apiVersion: openagentix.io/v1alpha1
kind: AgentDefinition
metadata: {name: smoke-refused, namespace: $NS}
spec:
  description: A definition the policy must refuse (a model that is not offered)
  model: not-a-model
  instructions: x
  toolProfile: lookup
  tools: [osv_query_vulnerability]
EOF
ACC=""
for _ in $(seq 1 30); do
  ACC=$($K get agentdefinition smoke-refused -n "$NS" -o jsonpath='{.status.conditions[?(@.type=="Accepted")].status}' 2>/dev/null); [ -n "$ACC" ] && break; sleep 2
done
check "Accepted=False for a model that is not allowed" "$ACC" False
echo "      reason: $($K get agentdefinition smoke-refused -n "$NS" -o jsonpath='{.status.violations}' 2>/dev/null | cut -c1-200)"
check "no agent was built for it" "$($K get agent smoke-refused -n "$NS" --ignore-not-found -o name | wc -l | tr -d ' ')" 0
$K delete agentdefinition smoke-refused -n "$NS" --wait=false >/dev/null 2>&1

if [ "${SMOKE_CONSOLE:-1}" = 1 ]; then
  echo "# 5. console API"
  PORT=$(python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
  $K port-forward -n "${SMOKE_CONSOLE_NS:-openagentix-system}" svc/openagentix-console "$PORT:8080" >/dev/null 2>&1 & PF=$!
  trap 'kill $PF 2>/dev/null' EXIT
  for _ in $(seq 1 50); do curl -s -o /dev/null "http://127.0.0.1:$PORT/healthz" 2>/dev/null && break; sleep 0.2; done
  check "GET /api/v1/agents without a token is 401" "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PORT/api/v1/agents")" 401
  TOKEN=$($K get secret -n "${SMOKE_CONSOLE_NS:-openagentix-system}" console-token -o jsonpath='{.data.token}' | base64 -d)
  LIST=$(curl -s -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:$PORT/api/v1/agents")
  PLAT=$(curl -s -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:$PORT/api/v1/platform"); unset TOKEN
  grep -q '"quickstart"' <<<"$LIST" && ok "GET /api/v1/agents with the token lists quickstart" || bad "the console does not list quickstart" "$(printf '%s' "$LIST" | cut -c1-200)"
  # The builder offers what this answer lists. An empty profiles list with requireToolProfile left no way to create an
  # agent (the console once read a catalog shape the control plane never wrote). The install defines mcp.profiles, so the
  # list must not be empty and must hold every profile the policy names.
  NPROF=$(python3 -I -c 'import json,sys;print(len(json.load(sys.stdin).get("profiles") or []))' <<<"$PLAT" 2>/dev/null || echo error)
  if [ "$NPROF" != error ] && [ "$NPROF" -gt 0 ]; then ok "GET /api/v1/platform lists $NPROF tool profile(s)"; else bad "GET /api/v1/platform lists no tool profile" "$(printf '%s' "$PLAT" | cut -c1-200)"; fi
  MISSING=$(python3 -I -c 'import json,sys;d=json.load(sys.stdin);have={p["name"] for p in d.get("profiles") or []};print(" ".join(n for n in d["policy"].get("allowedProfiles") or [] if n!="*" and n not in have))' <<<"$PLAT" 2>/dev/null || echo error)
  check "every profile the policy allows is in the console's platform answer" "$MISSING" ""
  # The Playground (issue #1): the console sends one message through the A2A gate as the caller "console", with its own projected
  # token, and answers with the text, the task state and the tool calls. SMOKE_PLAYGROUND=0 skips it (console.playground is off).
  if [ "${SMOKE_PLAYGROUND:-1}" = 1 ]; then
    echo "# 5b. the Playground route (console -> gate -> agent)"
    CNS=${SMOKE_CONSOLE_NS:-openagentix-system}; GNS=${SMOKE_GATE_NS:-openagentix-gateway}
    MURL="http://127.0.0.1:$PORT/api/v1/agents/quickstart/messages"
    MBODY='{"message":"Look up known vulnerabilities of lodash 4.17.20 (npm)"}'
    check "POST /api/v1/agents/quickstart/messages without a token is 401" "$(curl -s -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d "$MBODY" "$MURL")" 401
    TOKEN=$($K get secret -n "$CNS" console-token -o jsonpath='{.data.token}' | base64 -d)
    mcurl(){ printf 'header = "Authorization: Bearer %s"\n' "$TOKEN" | curl -s -K - -X POST -H 'Content-Type: application/json' "$@"; }
    check "a cross-site request is refused before the gate is called (403)" "$(mcurl -o /dev/null -w '%{http_code}' -H 'Sec-Fetch-Site: cross-site' -d "$MBODY" "$MURL")" 403
    check "a message to an agent that does not exist is 404" "$(mcurl -o /dev/null -w '%{http_code}' -d "$MBODY" "http://127.0.0.1:$PORT/api/v1/agents/no-such-agent/messages")" 404
    MR=$(mcurl --max-time "${SMOKE_PLAYGROUND_WAIT:-300}" -w '\n%{http_code}' -d "$MBODY" "$MURL"); unset TOKEN
    MCODE=${MR##*$'\n'}; MR=${MR%$'\n'*}
    check "POST /api/v1/agents/quickstart/messages answers 200" "$MCODE" 200
    if [ "$MCODE" = 200 ]; then
      echo "      answer: $(jq -r '.answer' <<<"$MR" | tr '\n' ' ' | cut -c1-200)"
      check "the task state is completed, the caller is console" "$(jq -r '[.state,.caller]|join(" ")' <<<"$MR")" "completed console"
      check "the user id is console:<session>" "$(jq -r '.userId|test("^console:[0-9a-f]{16}$")' <<<"$MR")" true
      if [ "$STUB" = 1 ]; then
        grep -q 'stub model' <<<"$(jq -r '.answer' <<<"$MR")" && ok "the answer says it comes from the stub" || bad "the playground answer does not say it is the stub"
      else
        [ -n "$(jq -r '.answer' <<<"$MR")" ] && ok "a real model answered through the playground" || bad "empty playground answer"
      fi
      echo "      tool calls: $(jq -c '[.tools[]|.name+":"+.outcome]' <<<"$MR")   tokens: $(jq -c '.tokens // "none reported"' <<<"$MR")   duration: $(jq -r '.durationMs' <<<"$MR") ms"
      if [ "$STUB" = 1 ]; then
        check "the tool the agent used is listed with its outcome" "$(jq -r '[.tools[]|select(.name=="osv_query_vulnerability")|.outcome]|join(",")' <<<"$MR")" ok
      fi
      check "the response carries a duration and no tool arguments or results" "$(jq -r '[(.durationMs>0),(tostring|contains("lodash 4.17.20 (npm)")|not)]|map(tostring)|join(" ")' <<<"$MR")" "true true"
    else
      PGN=5; [ "$STUB" = 1 ] || PGN=4   # the checks inside the 200 branch above: five with the stub (it adds the tool outcome), four with a real model
      smoke_skip "$PGN" "the Playground answer was not 200 (HTTP $MCODE): task state, user id, answer text, tool outcome and response shape were not checked"   # the five checks inside the 200 branch above
    fi
    # the gate wrote its audit line for the caller console (a line is written when the handler returns, so wait for it)
    GL=""
    for _ in $(seq 1 15); do
      GL=$($K logs -n "$GNS" -l app=a2a-gate --tail=400 2>/dev/null | jq -cR 'fromjson? | select(type=="object") | select(.caller=="console" and .rpc=="SendMessage" and .status==200)' 2>/dev/null | tail -1)
      [ -z "$GL" ] || break; sleep 2
    done
    [ -n "$GL" ] && ok "the gate logged an audit line for caller console (SendMessage, 200, agent $(jq -r .agent <<<"$GL"))" || bad "no gate audit line for caller console" "$($K logs -n "$GNS" -l app=a2a-gate --tail=5 2>&1 | cut -c1-300)"
    check "the gate's audit line holds no message text" "$(grep -c 'lodash' <<<"$GL")" 0
    CL=$($K logs -n "$CNS" deploy/openagentix-console --tail=400 2>/dev/null)
    check "the console logged one audit line for the message (who, action, agent, outcome)" "$(jq -cR 'fromjson? | select(type=="object") | select(.action=="message" and .agent=="quickstart" and .outcome=="ok") | .who' <<<"$CL" 2>/dev/null | tail -1)" '"console"'
    check "the console log holds no message text and no answer text" "$(grep -c -i 'lodash\|stub model' <<<"$CL")" 0
  else
    echo "# 5b. the Playground route (skipped: SMOKE_PLAYGROUND=0)"
    smoke_skip '?' "SMOKE_PLAYGROUND=0: the Playground route checks (console.playground is off)"
  fi
else
  echo "# 5. console API (skipped: SMOKE_CONSOLE=0, the profile has no console)"
  smoke_skip '?' "SMOKE_CONSOLE=0: the console API and Playground checks (the profile has no console)"
fi

# 6. bring your own agent (ADR 0015), only when the quick start was installed with QUICKSTART_BYO=1 (SMOKE_BYO=1)
if [ "${SMOKE_BYO:-0}" = 1 ]; then
  echo "# 6. a container agent (the sample echo-go)"
  WNS=${SMOKE_WORKLOAD_NS:-openagentix-workloads}
  $K wait agentdefinition/echo-go -n "$NS" --for=condition=Ready --timeout=300s >/dev/null 2>&1 && ok "AgentDefinition echo-go is Ready" || bad "AgentDefinition echo-go is not Ready" "$($K get agentdefinition echo-go -n "$NS" -o jsonpath='{.status.conditions}' 2>&1 | cut -c1-600)"
  CREATED=$($K get agentdefinition echo-go -n "$NS" -o jsonpath='{.metadata.creationTimestamp}' 2>/dev/null)
  READYAT=$($K get agentdefinition echo-go -n "$NS" -o jsonpath='{.status.conditions[?(@.type=="Ready")].lastTransitionTime}' 2>/dev/null)
  if [ -n "$CREATED" ] && [ -n "$READYAT" ]; then
    S1=$(python3 -I -c 'import sys,datetime as d;f=lambda s:d.datetime.strptime(s,"%Y-%m-%dT%H:%M:%SZ");print(int((f(sys.argv[2])-f(sys.argv[1])).total_seconds()))' "$CREATED" "$READYAT" 2>/dev/null || echo "?")
    echo "      echo-go was Ready $S1 s after it was created"
  fi
  check "status.capabilities.isolation says container" "$($K get agentdefinition echo-go -n "$NS" -o jsonpath='{.status.capabilities.isolation}' 2>/dev/null)" container
  EP=$($K get agentdefinition echo-go -n "$NS" -o jsonpath='{.status.endpoint.url}' 2>/dev/null)
  echo "      status.endpoint.url: $EP"
  case "$EP" in *"/agents/$NS/echo-go") ok "the endpoint goes through the A2A gate, not to the pod";; *) bad "the endpoint is not the gate route" "$EP";; esac
  POD=$($K get pod -n "$WNS" -l openagentix.io/agent=echo-go -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)
  check "the pod runs as user 65532, non-root" "$($K get pod -n "$WNS" "$POD" -o jsonpath='{.spec.securityContext.runAsUser}:{.spec.securityContext.runAsNonRoot}' 2>/dev/null)" 65532:true
  check "the pod has a read-only root filesystem and no service account token" "$($K get pod -n "$WNS" "$POD" -o jsonpath='{.spec.containers[0].securityContext.readOnlyRootFilesystem}:{.spec.automountServiceAccountToken}' 2>/dev/null)" true:false
  # The gate learns a new agent from a route list file that the kubelet syncs into its pod from a ConfigMap (up to about two minutes after the
  # controller wrote it), so the agent can be Ready a little before the gate routes to it. Ask again until it answers; print how long it took.
  # With two gate pods (ADR 0024) each pod syncs the file on its own, so the first answer may come from the pod that has the route already: ask EVERY gate pod
  # (hack/ask.sh with ASK_TARGET=pod/<name>) and wait for each, within one budget.
  T0=$(date +%s); TRIES=0; RC=1; ANS=""
  GATE_PODS=$($K get pods -n openagentix-gateway -l app=a2a-gate --field-selector=status.phase=Running -o name 2>/dev/null)
  [ -n "$GATE_PODS" ] || GATE_PODS=svc/a2a-gate
  for GPOD in $GATE_PODS; do
    while :; do
      TRIES=$((TRIES+1)); ANS=$(ASK_TARGET=$GPOD hack/ask.sh echo-go "Say hello" 2>&1); RC=$?
      [ "$RC" = 0 ] && break
      [ $(( $(date +%s) - T0 )) -ge "${SMOKE_ROUTE_WAIT:-120}" ] && break
      sleep 5
    done
    [ "$RC" = 0 ] || break
  done
  echo "      gate pods asked one by one: $(printf '%s ' $GATE_PODS)"
  echo "      echo-go answered after $(( $(date +%s) - T0 )) s and $TRIES attempt(s) (exit $RC) after it was Ready"
  if [ "$RC" != 0 ]; then
    echo "      route list in the cluster:  $($K get configmap a2a-gate-routes -n openagentix-gateway -o jsonpath='{.data.routes\.json}' 2>&1 | cut -c1-300)"
    GP=$($K get pod -n openagentix-gateway -l app=a2a-gate -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)
    echo "      route list inside the gate pod ($GP): $($K exec -n openagentix-gateway "$GP" -- cat /etc/a2a-gate/routes/routes.json 2>&1 | cut -c1-300)"
    echo "      gate env: $($K get pod -n openagentix-gateway "$GP" -o jsonpath='{range .spec.containers[0].env[*]}{.name}={.value} {end}' 2>&1 | cut -c1-600)"
    $K logs -n openagentix-gateway "$GP" 2>&1 | grep -iv '"audit"' | head -20 | cut -c1-300 | sed 's/^/      gate log: /'
    $K logs -n openagentix-gateway "$GP" --tail=3 2>&1 | cut -c1-300 | sed 's/^/      gate last: /'
    GPF=$((20000 + RANDOM % 20000)); $K port-forward -n openagentix-gateway svc/a2a-gate "$GPF:8080" >/dev/null 2>&1 & GPID=$!; sleep 3
    TK=$($K create token quickstart-ask -n openagentix-system --audience openagentix-a2a --duration 5m 2>/dev/null)
    echo "      card via the gate: $(curl -sS --max-time 10 -H "Authorization: Bearer $TK" -H 'X-User-Id: quickstart:ask' "http://127.0.0.1:$GPF/agents/kagent/echo-go/.well-known/agent-card.json" 2>&1 | cut -c1-400)"
    echo "      raw SendMessage via the gate: $(curl -sS --max-time 20 -H "Authorization: Bearer $TK" -H 'Content-Type: application/json' -H 'A2A-Version: 1.0' -X POST -d '{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"m1","role":"ROLE_USER","parts":[{"text":"hi"}]}}}' "http://127.0.0.1:$GPF/agents/kagent/echo-go" 2>&1 | cut -c1-500)"
    kill $GPID 2>/dev/null; unset TK
    $K get svc,endpoints,networkpolicy,pod -n "$WNS" -o wide 2>&1 | cut -c1-250 | sed 's/^/      workload: /'
    $K logs -n "$WNS" -l openagentix.io/agent=echo-go --tail=15 2>&1 | cut -c1-300 | sed 's/^/      echo-go log: /'
  fi
  echo "      answer: $(printf '%s' "$ANS" | tr '\n' ' ' | cut -c1-300)"
  check "echo-go answered through the gate (exit 0)" "$RC" 0
  if [ "$STUB" = 1 ]; then
    grep -q 'stub model' <<<"$ANS" && ok "the answer came from the stub model, through the model gateway" || bad "the answer does not say it came from the stub model"
  else
    [ -n "$ANS" ] && ok "a real model answered" || bad "empty answer"
  fi
  KEYS=$($K get configmap llm-api-keys-control-plane -n agentgateway-system -o jsonpath='{.data}' 2>/dev/null)
  grep -q '"kagent.echo-go"' <<<"$KEYS" && ok "the gateway knows its own user: kagent.echo-go" || bad "no gateway key entry for kagent.echo-go"
  GWLOG=$($K logs -n agentgateway-system -l gateway.networking.k8s.io/gateway-name=model-gateway --tail=400 2>/dev/null | grep -c 'kagent.echo-go' || true)
  echo "      gateway log lines that mention kagent.echo-go: ${GWLOG:-0}"
  [ "${GWLOG:-0}" -gt 0 ] && ok "the gateway log shows the request under the gateway user kagent.echo-go" || echo "      (note: the gateway log does not name the user at this log level; the key entry above is the proof of identity)"
  echo "# 6a. tools through the profile lookup (ADR 0019)"
  check "the pod carries the profile label" "$($K get pod -n "$WNS" "$POD" -o jsonpath='{.metadata.labels.openagentix\.io/tool-profile}' 2>/dev/null)" lookup
  check "the pod gets the tool URL" "$($K get pod -n "$WNS" "$POD" -o jsonpath='{.spec.containers[0].env[?(@.name=="OPENAGENTIX_MCP_URL")].value}' 2>/dev/null)" "http://vmcp-tools-lookup-workload.mcp-tools.svc.cluster.local:4483/mcp"
  check "the token is a projected ServiceAccount token with the profile's audience" "$($K get pod -n "$WNS" "$POD" -o jsonpath='{.spec.volumes[?(@.name=="mcp-token")].projected.sources[0].serviceAccountToken.audience}' 2>/dev/null)" openagentix-vmcp-lookup-workload
  $K wait virtualmcpserver/tools-lookup-workload -n mcp-tools --for=jsonpath='{.status.phase}'=Ready --timeout=180s >/dev/null 2>&1 \
    && ok "the workload tool server is Ready" || bad "the workload tool server is not Ready" "$($K get virtualmcpserver tools-lookup-workload -n mcp-tools -o jsonpath='{.status}' 2>&1 | cut -c1-400)"
  T0=$(date +%s); TOOLS=""
  while :; do
    TOOLS=$(hack/ask.sh echo-go "/tools" 2>&1); RC=$?
    [ "$RC" = 0 ] && grep -q 'osv_query_vulnerability' <<<"$TOOLS" && break
    [ $(( $(date +%s) - T0 )) -ge "${SMOKE_TOOLS_WAIT:-180}" ] && break
    sleep 5
  done
  echo "      /tools answered after $(( $(date +%s) - T0 )) s: $(printf '%s' "$TOOLS" | tr '\n' ' ' | cut -c1-300)"
  grep -q 'tools: osv_query_vulnerability' <<<"$TOOLS" && ok "echo-go listed the profile's one tool through the workload tool server (its own token, its own network rule)" \
    || { bad "echo-go could not list the profile's tools" "$(printf '%s' "$TOOLS" | cut -c1-300)"
         $K logs -n mcp-tools -l toolhive-name=tools-lookup-workload --tail=400 2>&1 | grep -v '"AUDIT"\|cache sync' | tail -20 | cut -c1-400 | sed 's/^/      workload vMCP log: /'
         $K logs -n "$WNS" -l openagentix.io/agent=echo-go --tail=10 2>&1 | cut -c1-300 | sed 's/^/      echo-go log: /'; }
  # One tool CALL through the workload variant, with the agent's own pod-bound token. The policy of a profile server is an allow list (call_tool on the profile's
  # tools, list_tools), and in the workload variant every permit carries the pod-bound condition. The agent sends empty arguments: a real answer of the tool (its own
  # argument error) proves that the policy let the call through; a tool the profile does not list must be refused.
  CALL=$(hack/ask.sh echo-go "/call osv_query_vulnerability" 2>&1); echo "      /call osv_query_vulnerability answered: $(printf '%s' "$CALL" | tr '\n' ' ' | cut -c1-300)"
  if grep -q 'call osv_query_vulnerability: ' <<<"$CALL" && ! grep -q 'denied' <<<"$CALL"; then ok "echo-go called the profile's tool through the workload tool server (the allow list lets a listed call through for the pod-bound token)"
  else bad "echo-go could not call the profile's tool through the workload tool server" "$(printf '%s' "$CALL" | cut -c1-300)"; fi
  CALL=$(hack/ask.sh echo-go "/call osv_get_vulnerability" 2>&1); echo "      /call osv_get_vulnerability answered: $(printf '%s' "$CALL" | tr '\n' ' ' | cut -c1-300)"
  if grep -q 'call osv_get_vulnerability: refused' <<<"$CALL"; then ok "echo-go's call of a tool that its profile does not list was refused"
  else bad "echo-go's call of a tool that its profile does not list was not refused" "$(printf '%s' "$CALL" | cut -c1-300)"; fi
  # The identity, from outside: the port-forward goes around network policy on purpose, so only the token decides here.
  VPF=$((20000 + RANDOM % 20000)); $K port-forward -n mcp-tools svc/vmcp-tools-lookup-workload "$VPF:4483" >/dev/null 2>&1 & VPID=$!; sleep 3
  # The positive control of this flow is the /tools answer above: the agent ran the same initialize, initialized and tools/list with its
  # own pod-bound token. A token for a ServiceAccount of the workload namespace cannot be made from outside (admission refuses it).
  OUT=$($K create token echo-go -n "$WNS" --audience openagentix-vmcp-lookup-workload --duration 10m 2>&1 >/dev/null); RC=$?
  if [ "$RC" != 0 ] && grep -q 'only the kubelet may request a ServiceAccount token' <<<"$OUT"; then ok "a token for the agent's ServiceAccount cannot be requested from outside, not even by the cluster admin"
  else bad "a token for the agent's ServiceAccount could be requested from outside" "exit $RC: $(printf '%s' "$OUT" | cut -c1-200)"; fi
  mcp_list() { # mcp_list <token>: "<initialize status>|<session id>|<tools/list status>|<tools/list body>"
    local h st sid ls body
    h=$(mktemp)
    st=$(curl -sS -D "$h" -o "$h.body" -w '%{http_code}' --max-time 10 -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -X POST \
      -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}' "http://127.0.0.1:$VPF/mcp" 2>/dev/null)
    sid=$(tr -d '\r' < "$h" | awk -F': ' 'tolower($1)=="mcp-session-id"{print $2}')
    case "$st" in 401|403) body="initialize: $(tr '\n' ' ' < "$h.body" | cut -c1-700)";; esac   # the server's reason (no token in it)
    rm -f "$h" "$h.body"
    if [ -n "$sid" ]; then
      curl -sS -o /dev/null --max-time 10 -H "Authorization: Bearer $1" -H "Mcp-Session-Id: $sid" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -X POST \
        -d '{"jsonrpc":"2.0","method":"notifications/initialized"}' "http://127.0.0.1:$VPF/mcp" 2>/dev/null
      body=$(curl -sS -w '\n%{http_code}' --max-time 10 -H "Authorization: Bearer $1" -H "Mcp-Session-Id: $sid" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -X POST \
        -d '{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}' "http://127.0.0.1:$VPF/mcp" 2>/dev/null)
      ls=$(tail -n1 <<<"$body"); body=$(sed '$d' <<<"$body" | tr '\n' ' ' | cut -c1-400)
    fi
    printf '%s|%s|%s|%s' "$st" "$sid" "${ls:-}" "${body:-}"
  }
  denied() { # denied <desc> <mcp_list output>: an explicit refusal, or a list without the profile's tool
    local st sid ls body; IFS='|' read -r st sid ls body <<<"$2"
    echo "      $1: initialize HTTP $st, session ${sid:+set}${sid:-EMPTY}, tools/list HTTP ${ls:--}: $(printf '%s' "$body" | cut -c1-700)"
    case "$st" in 401|403) ok "$1: refused at initialize (HTTP $st)"; return;; esac
    if [ -z "$sid" ]; then bad "$1: no session id, so the check cannot judge" "initialize HTTP $st"; return; fi
    case "$ls" in 401|403) ok "$1: tools/list refused (HTTP $ls)"; return;; esac
    if grep -q 'osv_query_vulnerability' <<<"$body"; then bad "$1: the profile's tool was listed" "$body"
    elif grep -q '"error"' <<<"$body" || grep -Eq '"tools": ?\[\]' <<<"$body"; then ok "$1: tools/list gave an authorization error or an empty list"
    else bad "$1: no explicit refusal" "$body"; fi
  }
  TK=$($K create token quickstart-ask -n openagentix-system --audience openagentix-vmcp-lookup-workload --duration 10m 2>/dev/null)
  denied "a ServiceAccount of another namespace with the profile's audience" "$(mcp_list "$TK")"
  TK=$($K create token quickstart-ask -n openagentix-system --audience openagentix-vmcp-lookup --duration 10m 2>/dev/null)
  denied "a token with another audience" "$(mcp_list "$TK")"
  kill $VPID 2>/dev/null; unset TK
  echo "# 6b. a container agent that policy must refuse"
  GOODREF=$($K get agentdefinition echo-go -n "$NS" -o jsonpath='{.spec.runtime.container.image}')
  DIGEST=${GOODREF#*@}
  refuse_def() { # refuse_def <name> <expected text in the violations> <image> [extra spec json]
    local n=$1 want=$2 img=$3 extra=${4:-}; [ -n "$extra" ] || extra='{}'
    jq -nc --arg n "$n" --arg ns "$NS" --arg i "$img" --argjson x "$extra" '{apiVersion:"openagentix.io/v1alpha1",kind:"AgentDefinition",metadata:{name:$n,namespace:$ns},spec:({description:"must be refused",model:"quickstart-model",runtime:{type:"container",container:{image:$i,port:8080}}}+$x)}' | $K apply -f - >/dev/null
    local acc="" v=""
    for _ in $(seq 1 30); do acc=$($K get agentdefinition "$n" -n "$NS" -o jsonpath='{.status.conditions[?(@.type=="Accepted")].status}' 2>/dev/null); [ -n "$acc" ] && break; sleep 2; done
    v=$($K get agentdefinition "$n" -n "$NS" -o jsonpath='{.status.violations}' 2>/dev/null)
    check "$n: Accepted=False" "$acc" False
    grep -q "$want" <<<"$v" && ok "$n: the reason says '$want'" || bad "$n: the reason does not say '$want'" "$(printf '%s' "$v" | cut -c1-300)"
    check "$n: nothing was created in the workload namespace" "$($K get deploy -n "$WNS" -l openagentix.io/agent-definition="$n" -o name 2>/dev/null | wc -l | tr -d ' ')" 0
    $K delete agentdefinition "$n" -n "$NS" --wait=false >/dev/null 2>&1
  }
  refuse_def byo-bad-registry "not under a registry prefix" "docker.io/evil/agent@$DIGEST"
  refuse_def byo-bad-tag "must be pinned by digest" "registry.local/oa/echo-a2a:latest"
  refuse_def byo-bad-tools "tools cannot be listed" "$GOODREF" '{"tools":["osv_query_vulnerability"]}'
  refuse_def byo-bad-profile "is not defined" "$GOODREF" '{"toolProfile":"nope"}'
else
  smoke_skip '?' "SMOKE_BYO is not 1: the container agent checks (the quick start was not installed with QUICKSTART_BYO=1)"
fi

echo
smoke_summary
[ "$fail" -eq 0 ]
