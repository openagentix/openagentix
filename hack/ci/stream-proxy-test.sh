#!/usr/bin/env bash
set -uo pipefail
# Live proof of two open claims of the console's streamed Playground turn (issue #1, ADR 0007 Amendment 3), on a throwaway kind cluster:
#   A. the stream works through an ingress: events are not buffered, the heartbeat keeps an idle stream open, a proxy idle timeout does not cut a long turn;
#   B. a rolling restart of the console while streams are open: every open stream ends in a defined way (a final event, or an error event with the code
#      server_shutdown), none hangs and none ends with a transport error without an event; new turns started during the rollout succeed.
# After ADR 0024 Amendment 2 (issue #336) the console drains for 70 s and the gate for 80 s in this job (hack/ci/stream-proxy-values.yaml). B restarts the console under
# open streams: all end in a defined way and new turns reach final at the first try. D proves the drain against the SIGTERM time of each pod: it deletes one console
# pod and then one gate pod while turns that go straight to that pod are open, records the deletion time of the pod from the API server, and checks every turn against it:
# a medium turn that is open at the SIGTERM runs on to its end, a long turn is cut at the end of the drain (SIGTERM plus the drain time), not before and not long after.
# C is information only: it measures why a quick turn is slow while the agent has open turns.
# The model is the stub model with the scripted turns of hack/ci/stream-proxy-scenarios.json (the slow turn: a tool call after 25 s, the answer 25 s later). Install first:
#   PROFILE=quickstart STUB_SCENARIOS=hack/ci/stream-proxy-scenarios.json VALUES_FILE=hack/ci/stream-proxy-values.yaml ./install.sh
# The offline test of the parsing is hack/ci/stream-proxy-test-test.sh.
K=${KUBECTL:-kubectl}
. "$(cd "$(dirname "$0")" && pwd)/lib/require-ci-context.sh"
KUBECTL=$K; export KUBECTL
require_ci_context stream-proxy-test STREAM_CI_CONTEXT
. "$(cd "$(dirname "$0")" && pwd)/lib/sse-analyze.sh"
# shellcheck source=hack/ci/lib/wait-hosts.sh
. "$(cd "$(dirname "$0")" && pwd)/lib/wait-hosts.sh"
RELEASE_NS=${RELEASE_NS:-openagentix-system}; GATE_NS=${GATE_NS:-openagentix-gateway}
CI_NS=stream-ci
ING_NS=ingress-nginx
# ingress-nginx, pinned by the tag of its static manifest and by the sha256 of that file (the images in it are pinned by digest)
ING_VERSION=${STREAM_INGRESS_VERSION:-controller-v1.12.1}
ING_URL="https://raw.githubusercontent.com/kubernetes/ingress-nginx/$ING_VERSION/deploy/static/provider/cloud/deploy.yaml"
ING_SHA256=${STREAM_INGRESS_SHA256:-c6dbb962b7b396369fce700bafe3f789fd25f31ca093d499f7c165dd31b0ecff}
IMAGE=${STREAM_CLIENT_IMAGE:-docker.io/curlimages/curl:8.10.1@sha256:d9b4541e214bcd85196d6e92e2753ac6d0ea699f0af5741f8c6cccbfcf00ef4b}
AGENT=${STREAM_AGENT:-quickstart}
HOST_PLAIN=console.ci.test          # an Ingress with the controller's defaults
HOST_HELD=console-held.ci.test      # an Ingress that asks nginx to buffer (proxy-buffering on) and to cut a silent upstream after 20 s (proxy-read-timeout)
SLOW_MIN=${STREAM_SLOW_MIN:-35}     # the slow turn must last at least this long (the script makes it last about 50 s)
OPEN=${STREAM_OPEN:-6}              # streams open during the restart
NEW_MIN=${STREAM_NEW_MIN:-5}        # new turns started during the rollout
BEFORE=${STREAM_BEFORE:-5}          # seconds between the start of the open streams and the restart
SVC_URL="http://openagentix-console.$RELEASE_NS.svc.cluster.local:8080"
ING_URL_BASE="http://ingress-nginx-controller.$ING_NS.svc.cluster.local"
MSG_PATH="/api/v1/agents/$AGENT/messages"
W=$(mktemp -d)
fail=0
ok(){ printf 'ok    %s\n' "$1"; }
bad(){ fail=1; printf 'FAIL  %s\n' "$1" >&2; [ -z "${2:-}" ] || printf '%s\n' "$2" | sed 's/^/      /' >&2; }
die(){ printf 'stream-proxy-test: %s\n' "$1" >&2; exit 2; }

cleanup(){
  $K delete ingress stream-ci-plain stream-ci-held -n "$RELEASE_NS" --ignore-not-found >/dev/null 2>&1
  $K delete networkpolicy stream-ci-console -n "$RELEASE_NS" --ignore-not-found >/dev/null 2>&1
  $K delete networkpolicy stream-ci-gate -n "$GATE_NS" --ignore-not-found >/dev/null 2>&1
  [ ! -f "$W/ingress.yaml" ] || $K delete -f "$W/ingress.yaml" --ignore-not-found --wait=false >/dev/null 2>&1
  $K delete namespace "$CI_NS" --ignore-not-found --wait=false >/dev/null 2>&1
  rm -rf "$W"
}
trap cleanup EXIT

sha256_of(){ if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi; }

echo "# nodes"
$K get nodes -o wide
for d in "openagentix-gateway/a2a-gate" "$RELEASE_NS/openagentix-console"; do
  ns=${d%%/*}; name=${d#*/}
  ready=$($K get deployment "$name" -n "$ns" -o json 2>/dev/null | jq -r '.status.readyReplicas // 0')
  if [ "$ready" = 2 ]; then ok "$name has $ready ready replicas"; else die "$name has $ready ready replicas, expected 2: install with VALUES_FILE=hack/ci/stream-proxy-values.yaml"; fi
done
[ "$($K get deployment openagentix-console -n "$RELEASE_NS" -o json | jq -r '[.spec.template.spec.containers[0].env[]|select(.name=="CONSOLE_PLAYGROUND_STREAM")|.value]|join(",")')" = 1 ] || die "the console has no CONSOLE_PLAYGROUND_STREAM=1: install with VALUES_FILE=hack/ci/stream-proxy-values.yaml"

echo "# the ingress controller $ING_VERSION (pinned manifest, sha256 checked)"
curl -fsSL --retry 3 --max-time 60 -o "$W/ingress.yaml" "$ING_URL" || die "cannot download $ING_URL"
got=$(sha256_of "$W/ingress.yaml")
[ "$got" = "$ING_SHA256" ] || die "the manifest of $ING_VERSION has sha256 $got, expected $ING_SHA256: a changed file is not applied"
$K apply -f "$W/ingress.yaml" >/dev/null || die "cannot apply the ingress controller manifest"
$K wait --for=condition=complete job/ingress-nginx-admission-create job/ingress-nginx-admission-patch -n "$ING_NS" --timeout=300s >/dev/null || die "the admission jobs of the ingress controller did not finish"
$K rollout status deployment/ingress-nginx-controller -n "$ING_NS" --timeout=300s >/dev/null || die "the ingress controller did not become ready"
ok "ingress-nginx is ready"

echo "# the client: a pod in the namespace $CI_NS, the console header in a Secret, a NetworkPolicy and two Ingresses"
$K create namespace "$CI_NS" >/dev/null 2>&1 || die "cannot create the namespace $CI_NS (does it exist from an earlier run? delete it first)"
$K create secret generic stream-console-header -n "$CI_NS" \
  --from-file=header=<(printf 'Authorization: Bearer %s' "$($K get secret console-token -n "$RELEASE_NS" -o jsonpath='{.data.token}' | base64 -d)") >/dev/null || die "cannot make the console header Secret"
$K get serviceaccount quickstart-ask -n "$RELEASE_NS" >/dev/null 2>&1 || $K create serviceaccount quickstart-ask -n "$RELEASE_NS" >/dev/null || die "no ServiceAccount quickstart-ask"
$K create secret generic stream-gate-header -n "$CI_NS" \
  --from-file=header=<(printf 'Authorization: Bearer %s' "$($K create token quickstart-ask -n "$RELEASE_NS" --audience openagentix-a2a --duration 60m)") >/dev/null || die "cannot make the gate header Secret"
cat <<EOF | $K apply -f - >/dev/null || die "cannot apply the temporary NetworkPolicy and Ingresses"
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: stream-ci-gate, namespace: $GATE_NS}
spec:
  podSelector: {matchLabels: {app: a2a-gate}}
  policyTypes: [Ingress]
  ingress:
    - from: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: $CI_NS}}, podSelector: {matchLabels: {app: stream-client}}}]
      ports: [{protocol: TCP, port: 8080}]
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: stream-ci-console, namespace: $RELEASE_NS}
spec:
  podSelector: {matchLabels: {app: console}}
  policyTypes: [Ingress]
  ingress:
    - from: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: $CI_NS}}, podSelector: {matchLabels: {app: stream-client}}}]
      ports: [{protocol: TCP, port: 8080}]
EOF
# the Ingresses are made after the admission webhook of the controller answers (it can need a few seconds after the Deployment is ready)
mk_ingress(){   # mk_ingress <name> <host> [annotation lines]
  local name=$1 host=$2 ann=${3:-}
  cat <<EOF
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: $name
  namespace: $RELEASE_NS
$ann
spec:
  ingressClassName: nginx
  rules:
    - host: $host
      http:
        paths:
          - {path: /, pathType: Prefix, backend: {service: {name: openagentix-console, port: {number: 8080}}}}
EOF
}
made=0
for i in 1 2 3 4 5 6 7 8 9 10 11 12; do
  if { mk_ingress stream-ci-plain "$HOST_PLAIN"
       echo '---'
       mk_ingress stream-ci-held "$HOST_HELD" '  annotations:
    nginx.ingress.kubernetes.io/proxy-buffering: "on"
    nginx.ingress.kubernetes.io/proxy-read-timeout: "20"'; } | $K apply -f - >"$W/ing-apply.log" 2>&1; then made=1; break; fi
  sleep 5
done
[ "$made" = 1 ] || { cat "$W/ing-apply.log" >&2; die "cannot make the Ingresses"; }
ok "two Ingresses: $HOST_PLAIN (the controller's defaults) and $HOST_HELD (proxy-buffering on, proxy-read-timeout 20 s)"

cat <<'EOF' | $K create configmap stream-client-script -n "$CI_NS" --from-file=stream.sh=/dev/stdin >/dev/null || die "cannot make the client script"
# stream.sh <url> <host> <header file> <max seconds> <message>: one streamed turn, every line of the answer with the seconds of the pod's uptime in front
url=$1; host=$2; hdr=$3; maxt=$4; msg=$5
now() { read -r up _ < /proc/uptime; echo "$up"; }
echo "$(now) #start"
body=$(printf '{"message":"%s"}' "$msg")
{
  curl -sN --max-time "$maxt" -X POST -H @"$hdr" -H "Host: $host" -H 'Accept: text/event-stream' -H 'Content-Type: application/json' -d "$body" \
    -w '\n#end %{http_code} %{content_type}\n' "$url" 2>/dev/null
  echo "#exit $?"
} | while IFS= read -r line || [ -n "$line" ]; do
  echo "$(now) $line"
done
EOF
# the order of the end lines: curl prints #end before the shell prints #exit; the analysis reads both by their text, not by their place
cat <<EOF | $K apply -f - >/dev/null || die "cannot start the client pod"
apiVersion: v1
kind: Pod
metadata: {name: stream-client, namespace: $CI_NS, labels: {app: stream-client}}
spec:
  restartPolicy: Never
  securityContext: {runAsNonRoot: true, runAsUser: 100, seccompProfile: {type: RuntimeDefault}}
  containers:
    - name: client
      image: $IMAGE
      command: [sleep, "3600"]
      securityContext: {allowPrivilegeEscalation: false, capabilities: {drop: [ALL]}}
      volumeMounts:
        - {name: script, mountPath: /script}
        - {name: console-header, mountPath: /hdr, readOnly: true}
        - {name: gate-header, mountPath: /hdr-gate, readOnly: true}
  volumes:
    - {name: script, configMap: {name: stream-client-script, defaultMode: 0555}}
    - {name: console-header, secret: {secretName: stream-console-header}}
    - {name: gate-header, secret: {secretName: stream-gate-header}}
EOF
$K wait --for=condition=Ready pod/stream-client -n "$CI_NS" --timeout=180s >/dev/null || { $K describe pod stream-client -n "$CI_NS" | tail -20 >&2; die "the client pod did not become Ready"; }
ok "the client pod is Ready"

# stream <outfile> <url> <host> <max seconds> <message>
stream(){ $K exec -n "$CI_NS" stream-client -- sh /script/stream.sh "$2" "$3" /hdr/header "$4" "$5" > "$1" 2> "$1.err"; }
# timed_stream <outfile> <url> <host> <max> <message>: as stream, and writes "<start> <end>" (epoch seconds of this runner) to <outfile>.t
timed_stream(){ local a b; a=$(date +%s); stream "$@"; b=$(date +%s); echo "$a $b" > "$1.t"; }
SLOW_MSG="slow turn: look up lodash 4.17.20 (npm)"
QUICK_MSG="Look up known vulnerabilities of lodash 4.17.20 (npm)"
MED_MSG="medium turn: look up lodash 4.17.20 (npm)"     # about 24 s: shorter than the drain, still open at the SIGTERM of the pod that D deletes 5 s after the start
LONG_MSG="long turn: look up lodash 4.17.20 (npm)"      # about 105 s: longer than the drain (SIGTERM about 10 s after the start, plus the drain), also when the agent is slowed down
PRESTOP=5                                               # the preStop sleep of the chart (oa.preStop): the SIGTERM comes this long after the deletion

echo "# the console answers through the ingress, and says the stream is on"
sess=""
for i in 1 2 3 4 5 6; do
  sess=$($K exec -n "$CI_NS" stream-client -- curl -s --max-time 10 -H @/hdr/header -H "Host: $HOST_PLAIN" "$ING_URL_BASE/api/v1/session" 2>/dev/null)
  [ "$(printf '%s' "$sess" | jq -r '.playground.stream // false' 2>/dev/null)" = true ] && break
  sleep 5
done
if [ "$(printf '%s' "$sess" | jq -r '.playground.stream // false' 2>/dev/null)" = true ]; then ok "GET /api/v1/session through the ingress: playground.stream is true"; else bad "GET /api/v1/session through the ingress: playground.stream is true" "$(printf '%s' "$sess" | cut -c1-300)"; fi

# Each Ingress host is waited for before it is used: the controller loads the two Ingresses one after the other, and the second host answered 404 on the first try of a run.
ing_code() { $K exec -n "$CI_NS" stream-client -- curl -s -o /dev/null -w '%{http_code}' --max-time 10 -H @/hdr/header -H "Host: $1" "$ING_URL_BASE/api/v1/session" 2>/dev/null; }
if wait_hosts_answer ing_code 30 2 "$HOST_PLAIN" "$HOST_HELD"; then ok "both Ingress hosts answer (not 404) before the turns start"; else bad "both Ingress hosts answer (not 404) before the turns start" "see the line above"; fi

echo
echo "# A. one slow turn through each Ingress, at the same time (about 50 s: a tool after 25 s, the answer after 25 s more)"
stream "$W/a-plain.txt" "$ING_URL_BASE$MSG_PATH" "$HOST_PLAIN" 110 "$SLOW_MSG" &
pa=$!
stream "$W/a-held.txt" "$ING_URL_BASE$MSG_PATH" "$HOST_HELD" 110 "$SLOW_MSG" &
pb=$!
wait "$pa" "$pb"
report_a(){   # report_a <label> <file>
  local an v
  an=$(sse_analyze "$2")
  echo "      $1: $an"
  [ ! -s "$2.err" ] || sed 's/^/      client stderr: /' "$2.err" | head -5
  v=$(sse_verdict_through_proxy "$an" "$SLOW_MIN")
  if [ -z "$v" ]; then ok "A. $1: HTTP 200 text/event-stream, started within 5 s, a heartbeat after 10 s, the tool event 10 s or more before final, ends with final, the turn lasted $(sse_get "$an" final) s"
  else bad "A. $1" "$v"; fi
}
report_a "through $HOST_PLAIN (defaults)" "$W/a-plain.txt"
report_a "through $HOST_HELD (proxy-buffering on, proxy-read-timeout 20 s)" "$W/a-held.txt"
/usr/bin/grep -h '^[0-9.]* \(event: \|: hb\|#\)' "$W/a-plain.txt" | sed 's/^/      plain  /' | head -30

echo
# new_turn <n>: a quick turn started during the rollout. A turn that is cut because its console pod is replaced (an error event server_shutdown, or a 503 shutting_down
# from a pod that already drains) is sent again once, as the message of the console tells a person to do. The agent may still be busy with the cut slow turns (the
# console does not cancel an agent's task), so the time limit is generous.
new_turn(){
  timed_stream "$W/b-new-$1.txt" "$SVC_URL$MSG_PATH" localhost 100 "$QUICK_MSG"
  case "$(sse_end_state_new "$(sse_analyze "$W/b-new-$1.txt")")" in
    "ok server_shutdown" | "ok retry"*) stream "$W/b-new-$1-retry.txt" "$SVC_URL$MSG_PATH" localhost 100 "$QUICK_MSG" ;;
  esac
}
echo
echo "# C. why a quick turn is slow while the agent has open turns (information, no check)"
GATE_URL="http://a2a-gate.$GATE_NS.svc.cluster.local:8080/agents/kagent/$AGENT"
# gate_turn <outfile> <label>: a quick turn straight to the gate (no console, so no console session; the caller rule allows the user id quickstart:ask only); prints the code and the seconds in <outfile>
gate_turn(){
  local body='{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"iso-'"$2"'","role":"ROLE_USER","parts":[{"text":"'"$QUICK_MSG"'"}]}}}'
  $K exec -n "$CI_NS" stream-client -- curl -s --max-time 110 -o /dev/null -w '%{http_code} %{time_total}' -X POST -H @/hdr-gate/header -H 'Content-Type: application/json' -H 'A2A-Version: 1.0' -H "X-User-Id: quickstart:ask" -d "$body" "$GATE_URL" > "$1" 2>/dev/null
}
secs(){ sse_get "$(sse_analyze "$1")" end; }
stream "$W/c-alone.txt" "$SVC_URL$MSG_PATH" localhost 110 "$QUICK_MSG"
gate_turn "$W/c-gate-alone.txt" alone
echo "      alone: a quick turn through the console took $(secs "$W/c-alone.txt") s ($(sse_end_state "$(sse_analyze "$W/c-alone.txt")")); straight to the gate (code, seconds): $(cat "$W/c-gate-alone.txt")"
for k in 1 2 3; do stream "$W/c-open-$k.txt" "$SVC_URL$MSG_PATH" localhost 110 "$SLOW_MSG" & CPIDS="${CPIDS:-} $!"; done
sleep 6
stream "$W/c-busy-console.txt" "$SVC_URL$MSG_PATH" localhost 110 "$QUICK_MSG" & c1=$!
gate_turn "$W/c-busy-gate.txt" other & c2=$!
wait "$c1" "$c2"
echo "      with 3 slow turns open (the same console user): a quick turn through the console took $(secs "$W/c-busy-console.txt") s ($(sse_end_state "$(sse_analyze "$W/c-busy-console.txt")"))"
echo "      with the same 3 slow turns open: a quick turn straight to the gate (the only user the caller rule allows, code and seconds): $(cat "$W/c-busy-gate.txt")"
# shellcheck disable=SC2086
wait $CPIDS
echo "      reading: close to the alone figures means the open turns do not hold back a new one. A long figure through the console and a short one through the gate means a per-user or per-session limit"
echo "      in the console or the gate path; long in both means the agent or the model path is busy (the gate and the console are not the cause)."

echo
echo "# B. $OPEN slow turns open on the Service, the console restarted after ${BEFORE}s, quick turns started during the rollout"
$K get pods -n "$RELEASE_NS" -l app=console -o wide
i=0
while [ "$i" -lt "$OPEN" ]; do
  i=$((i+1))
  stream "$W/b-slow-$i.txt" "$SVC_URL$MSG_PATH" localhost 110 "$SLOW_MSG" &
  PIDS="${PIDS:-} $!"
done
sleep "$BEFORE"
# the deletion time of every old console pod (its deletionTimestamp minus its grace period), read once a second while the rollout runs: the new turns are judged against it
( while :; do $K get pods -n "$RELEASE_NS" -l app=console -o json 2>/dev/null | jq -r '.items[]|select(.metadata.deletionTimestamp!=null)|.metadata.name+" "+((((.metadata.deletionTimestamp|fromdateiso8601) - .metadata.deletionGracePeriodSeconds))|tostring)'; sleep 1; done ) > "$W/b-deleted.txt" 2>/dev/null &
DELPID=$!
t0=$(date +%s)
$K rollout restart deployment/openagentix-console -n "$RELEASE_NS" >/dev/null || bad "rollout restart of the console"
$K rollout status deployment/openagentix-console -n "$RELEASE_NS" --timeout=300s >"$W/rollout.log" 2>&1 &
rs=$!
n=0
while kill -0 "$rs" 2>/dev/null || [ "$n" -lt "$NEW_MIN" ]; do
  [ "$n" -lt 60 ] || break
  n=$((n+1))
  new_turn "$n" &
  PIDS="${PIDS:-} $!"
  sleep 1
done
wait "$rs"; rrc=$?
t1=$(date +%s)
# shellcheck disable=SC2086
wait $PIDS
kill "$DELPID" 2>/dev/null; wait "$DELPID" 2>/dev/null
if [ "$rrc" = 0 ]; then ok "B. the rollout finished in $(( t1 - t0 )) s; $n new turns were started while it ran (one a second)"; else bad "B. the rollout finished" "$(cat "$W/rollout.log")"; fi
$K get pods -n "$RELEASE_NS" -l app=console -o wide

echo
echo "# B. end state of every stream (stream, last event, seconds after its start)"
printf '      %-12s %-10s %-5s %-16s %-14s %-8s %s\n' stream kind http "last event" "error code" seconds "end state"
badn=0
last_state=
row(){   # row <name> <kind> <file> <end state function>
  local an st
  an=$(sse_analyze "$3"); st=$($4 "$an"); last_state=$st
  printf '      %-12s %-10s %-5s %-16s %-14s %-8s %s\n' "$1" "$2" "$(sse_get "$an" http)" "$(sse_get "$an" last)" "$(sse_get "$an" errcode)" "$(sse_get "$an" end)" "$st"
  [ ! -s "$3.err" ] || sed 's/^/      client stderr: /' "$3.err" | head -3
  case "$st" in BAD*) badn=$((badn+1));; esac
}
i=0; while [ "$i" -lt "$OPEN" ]; do i=$((i+1)); row "open-$i" "slow" "$W/b-slow-$i.txt" sse_end_state; done
open_bad=$badn
badn=0; first_final=0; retried=0; retry_bad=0
j=0
while [ "$j" -lt "$n" ]; do
  j=$((j+1))
  row "new-$j" "quick" "$W/b-new-$j.txt" sse_end_state_new
  [ "$last_state" != "ok final" ] || first_final=$((first_final+1))
  if [ -f "$W/b-new-$j-retry.txt" ]; then
    retried=$((retried+1))
    row "new-$j retry" "quick" "$W/b-new-$j-retry.txt" sse_end_state
    [ "$last_state" = "ok final" ] || retry_bad=$((retry_bad+1))
  fi
done
new_bad=$badn
if [ "$open_bad" = 0 ]; then ok "B. all $OPEN open streams ended in a defined way (final or server_shutdown), none hung, none ended with a transport error"; else bad "B. every open stream ends in a defined way" "$open_bad of $OPEN did not (see the table)"; fi
echo "      new turns: $n started during the rollout, $first_final reached final at the first try, $retried were cut by the restart and sent again"
if [ "$new_bad" = 0 ] && [ "$retry_bad" = 0 ] && [ "$n" -ge "$NEW_MIN" ]; then ok "B. all $n new turns started during the rollout ended in a defined way and reached final (at once, or after one new send when the restart cut them)"; else bad "B. new turns started during the rollout complete" "$new_bad of $n ended in an undefined way, $retry_bad of $retried new sends did not reach final, or fewer than $NEW_MIN were started"; fi
# The strict check of part B, judged per turn (new_turn_verdict in hack/ci/lib/sse-analyze.sh): a new turn that reached final at the first try is fine; one that a pod refused (503) or cut at the end of its drain
# is fine only if it started before that pod was deleted; a turn that started after every old pod was deleted must reach final. This is the rule of the stream test README: a new turn can land on a pod
# that the rollout is about to stop, and the cut is then by design.
DEL_MIN=$(sort -u -k1,1 "$W/b-deleted.txt" | awk 'NR==1||$2<m{m=$2} END{print m}'); DEL_MAX=$(sort -u -k1,1 "$W/b-deleted.txt" | awk 'NR==1||$2>m{m=$2} END{print m}')
echo "      old console pods deleted (epoch s, from the API server): $(sort -u -k1,1 "$W/b-deleted.txt" | tr '\n' ';')"
if [ -z "$DEL_MIN" ]; then
  bad "B. (strict) the deletion time of the old console pods was read" "no pod with a deletionTimestamp was seen during the rollout"
else
  DRAIN_CON_B=$($K get deployment openagentix-console -n "$RELEASE_NS" -o json | jq -r '.spec.template.spec.containers[0].env[]|select(.name=="CONSOLE_DRAIN_SECONDS")|.value')
  case "$DRAIN_CON_B" in ''|*[!0-9]*) die "cannot read CONSOLE_DRAIN_SECONDS of the console ($DRAIN_CON_B)";; esac
  strict_bad=0; j=0
  while [ "$j" -lt "$n" ]; do
    j=$((j+1))
    read -r ts te < "$W/b-new-$j.txt.t"
    st=$(sse_end_state_new "$(sse_analyze "$W/b-new-$j.txt")")
    why=$(new_turn_verdict "$st" "$ts" "$te" "$((DEL_MIN - 1))" "$((DEL_MAX + 1))" "$PRESTOP" "$DRAIN_CON_B")
    if [ -n "$why" ]; then strict_bad=$((strict_bad+1)); echo "      new-$j: $why"; fi
  done
  if [ "$strict_bad" = 0 ]; then ok "B. (strict) every new turn reached final, or was refused or cut only by a pod that was deleted after the turn started"; else bad "B. (strict) a new turn may be cut only by a pod that was deleted after it started" "$strict_bad of $n did not follow that rule (see above)"; fi
fi

echo
echo "# D. the drain, checked against the SIGTERM time of each pod: one console pod, then one gate pod, with turns open that go straight to that pod"
env_of(){ $K get deployment "$2" -n "$1" -o json | jq -r --arg n "$3" '.spec.template.spec.containers[0].env[]|select(.name==$n)|.value'; }
DRAIN_CON=$(env_of "$RELEASE_NS" openagentix-console CONSOLE_DRAIN_SECONDS); DRAIN_GATE=$(env_of "$GATE_NS" a2a-gate A2A_GATE_DRAIN_SECONDS)
case "$DRAIN_CON$DRAIN_GATE" in ''|*[!0-9]*) die "cannot read the drain times of the console and the gate from their Deployments ($DRAIN_CON, $DRAIN_GATE)";; esac
DOPEN=${STREAM_DRAIN_OPEN:-2}              # turns per pod: one medium and one long. Several turns of the same scripted scenario at once slow each other down in the stub model, so keep it low
echo "      drain: console ${DRAIN_CON} s, gate ${DRAIN_GATE} s, preStop ${PRESTOP} s"
# a_ready_pod <ns> <app>: the name and the address of one Ready pod that is not being deleted
a_ready_pod(){ $K get pods -n "$1" -l "app=$2" -o json | jq -r '[.items[]|select(.metadata.deletionTimestamp==null)|select(.status.containerStatuses[0].ready==true)][0]|(.metadata.name+" "+.status.podIP)'; }
# delete_epoch <ns> <pod>: the time (epoch seconds, from the API server) at which the deletion of the pod was requested: its deletionTimestamp minus its grace period
delete_epoch(){ $K get pod "$2" -n "$1" -o json | jq -r '(.metadata.deletionTimestamp|fromdateiso8601) - .metadata.deletionGracePeriodSeconds'; }
# wait_two_ready <ns> <deployment>: the replacement of the deleted pod is Ready, so the next part starts with both replicas
wait_two_ready(){ local k=0; while [ "$k" -lt 40 ]; do [ "$($K get deployment "$2" -n "$1" -o json | jq -r '.status.readyReplicas // 0')" = 2 ] && return 0; k=$((k+1)); sleep 5; done; return 1; }
# gate_probe <outfile> <pod address> <user id> <message>: one non-streamed turn straight to a gate pod; writes "<http code> <start> <end>" to <outfile>
gate_probe(){
  local a b code body
  body='{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"d-'"$3"'","role":"ROLE_USER","parts":[{"text":"'"$4"'"}]}}}'
  a=$(date +%s)
  code=$($K exec -n "$CI_NS" stream-client -- curl -s --max-time 150 -o /dev/null -w '%{http_code}' -X POST -H @/hdr-gate/header -H 'Content-Type: application/json' -H 'A2A-Version: 1.0' -H "X-User-Id: quickstart:ask" -d "$body" "http://$2:8080/agents/kagent/$AGENT" 2>/dev/null)
  b=$(date +%s)
  echo "${code:-000} $a $b" > "$1"
}
# judge <label> <kind> <state ok?> <end> <sigterm> <drain>: prints one row; sets d_bad to 1 and prints why for a turn that does not behave as the drain says
d_open=0; d_med_bad=0; d_long_bad=0
judge(){   # judge <name> <medium|long> <outcome: final|cut|other> <end epoch> <sigterm> <drain>
  local why=""
  ran_past_sigterm "$4" "$5" 2 && d_open=$((d_open+1))
  if [ "$2" = medium ]; then
    [ "$3" = final ] || why="did not end with a final answer"
    ran_past_sigterm "$4" "$5" 2 || why="${why:+$why; }ended before the SIGTERM of its pod, so it proves nothing"
    drain_in_window "$4" "$5" "$6" 9999 -2 || why="${why:+$why; }ran to the end of the drain"
    [ -z "$why" ] || d_med_bad=$((d_med_bad+1))
  else
    [ "$3" = cut ] || why="was not cut"
    drain_in_window "$4" "$5" "$6" 5 15 || why="${why:+$why; }ended $(( $4 - $5 )) s after the SIGTERM, not at the end of the drain (${6} s, window -5 s to +15 s)"
    [ -z "$why" ] || d_long_bad=$((d_long_bad+1))
  fi
  printf '      %-12s %-7s ended %3d s after the SIGTERM of its pod: %s%s\n' "$1" "$2" "$(( $4 - $5 ))" "$3" "${why:+  <-- $why}"
}

# D1: the console pod
read -r CPOD CIP <<<"$(a_ready_pod "$RELEASE_NS" console)"
[ -n "$CPOD" ] && [ -n "$CIP" ] || die "no Ready console pod"
i=0
while [ "$i" -lt "$DOPEN" ]; do
  i=$((i+1))
  if [ "$i" -le $((DOPEN / 2)) ]; then m=$MED_MSG; else m=$LONG_MSG; fi
  timed_stream "$W/d1-$i.txt" "http://$CIP:8080$MSG_PATH" localhost 125 "$m" &
  DPIDS="${DPIDS:-} $!"
done
sleep "$BEFORE"
$K delete pod "$CPOD" -n "$RELEASE_NS" --wait=false >/dev/null || bad "D. delete the console pod $CPOD"
CSIG=$(( $(delete_epoch "$RELEASE_NS" "$CPOD") + PRESTOP ))
# shellcheck disable=SC2086
wait $DPIDS; DPIDS=
d_open=0; d_med_bad=0; d_long_bad=0
echo "      console pod $CPOD: SIGTERM at $CSIG (deletion plus the preStop sleep)"
i=0
while [ "$i" -lt "$DOPEN" ]; do
  i=$((i+1))
  an=$(sse_analyze "$W/d1-$i.txt"); st=$(sse_end_state "$an"); read -r _ dend < "$W/d1-$i.txt.t"
  case "$st" in "ok final") o=final;; "ok server_shutdown") o="cut";; *) o="other ($st)";; esac
  if [ "$i" -le $((DOPEN / 2)) ]; then judge "console-$i" medium "$o" "$dend" "$CSIG" "$DRAIN_CON"; else judge "console-$i" long "$o" "$dend" "$CSIG" "$DRAIN_CON"; fi
done
if [ "$d_open" -ge 1 ]; then ok "D. the deletion of the console pod reached $d_open open streams (they were still running at its SIGTERM)"; else bad "D. the deletion of the console pod reached at least one open stream" "no turn was open at the SIGTERM"; fi
if [ "$d_med_bad" = 0 ]; then ok "D. every medium turn that was open at the SIGTERM of the console pod ran on to final (no cut at the SIGTERM)"; else bad "D. a medium turn open at the SIGTERM runs on to final" "$d_med_bad of $((DOPEN / 2)) did not (see the rows)"; fi
if [ "$d_long_bad" = 0 ]; then ok "D. every long turn was cut with server_shutdown at the end of the console drain (SIGTERM plus ${DRAIN_CON} s, window -5 s to +15 s)"; else bad "D. a long turn is cut with server_shutdown at the end of the drain" "$d_long_bad of $((DOPEN - DOPEN / 2)) were not (see the rows)"; fi
wait_two_ready "$RELEASE_NS" openagentix-console || die "the console did not get its second replica back"

# D2: the gate pod
read -r GPOD GIP <<<"$(a_ready_pod "$GATE_NS" a2a-gate)"
[ -n "$GPOD" ] && [ -n "$GIP" ] || die "no Ready gate pod"
i=0
while [ "$i" -lt "$DOPEN" ]; do
  i=$((i+1))
  if [ "$i" -le $((DOPEN / 2)) ]; then m=$MED_MSG; else m=$LONG_MSG; fi
  gate_probe "$W/d2-$i.txt" "$GIP" "d2-$i" "$m" &
  DPIDS="${DPIDS:-} $!"
done
sleep "$BEFORE"
$K delete pod "$GPOD" -n "$GATE_NS" --wait=false >/dev/null || bad "D. delete the gate pod $GPOD"
GSIG=$(( $(delete_epoch "$GATE_NS" "$GPOD") + PRESTOP ))
# shellcheck disable=SC2086
wait $DPIDS; DPIDS=
d_open=0; d_med_bad=0; d_long_bad=0
echo "      gate pod $GPOD: SIGTERM at $GSIG"
i=0
while [ "$i" -lt "$DOPEN" ]; do
  i=$((i+1))
  read -r dcode _ dend < "$W/d2-$i.txt"
  case "$dcode" in 4??) bad "D. the gate refused request $i with HTTP $dcode: the probe is wrong, not the drain";; esac
  if [ "$dcode" = 200 ]; then o="final"; else o="cut"; fi
  if [ "$i" -le $((DOPEN / 2)) ]; then judge "gate-$i" medium "$o" "$dend" "$GSIG" "$DRAIN_GATE"; else judge "gate-$i" long "$o" "$dend" "$GSIG" "$DRAIN_GATE"; fi
done
if [ "$d_open" -ge 1 ]; then ok "D. the deletion of the gate pod reached $d_open open requests (they were still running at its SIGTERM)"; else bad "D. the deletion of the gate pod reached at least one open request" "no request was open at the SIGTERM"; fi
if [ "$d_med_bad" = 0 ]; then ok "D. every medium request that was open at the SIGTERM of the gate pod ran on to an answer (HTTP 200)"; else bad "D. a medium request open at the SIGTERM of the gate pod runs on to an answer" "$d_med_bad of $((DOPEN / 2)) did not (see the rows)"; fi
if [ "$d_long_bad" = 0 ]; then ok "D. every long request was cut when the gate drain ended (SIGTERM plus ${DRAIN_GATE} s, window -5 s to +15 s)"; else bad "D. a long request through the gate is cut when its drain ends" "$d_long_bad of $((DOPEN - DOPEN / 2)) were not (see the rows)"; fi
wait_two_ready "$GATE_NS" a2a-gate || die "the gate did not get its second replica back"

echo
if [ "$fail" = 0 ]; then echo "stream-proxy-test: all checks passed"; exit 0; fi
echo "stream-proxy-test: FAILED"; exit 1
