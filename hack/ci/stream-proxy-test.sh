#!/usr/bin/env bash
set -uo pipefail
# Live proof of two open claims of the console's streamed Playground turn (issue #1, ADR 0007 Amendment 3), on a throwaway kind cluster:
#   A. the stream works through an ingress: events are not buffered, the heartbeat keeps an idle stream open, a proxy idle timeout does not cut a long turn;
#   B. a rolling restart of the console while streams are open: every open stream ends in a defined way (a final event, or an error event with the code
#      server_shutdown), none hangs and none ends with a transport error without an event; new turns started during the rollout succeed.
# The model is the stub model with the scripted slow turn of hack/ci/stream-proxy-scenarios.json (a tool call after 25 s, the answer after 25 s more). Install first:
#   PROFILE=quickstart STUB_SCENARIOS=hack/ci/stream-proxy-scenarios.json VALUES_FILE=hack/ci/stream-proxy-values.yaml ./install.sh
# The offline test of the parsing is hack/ci/stream-proxy-test-test.sh.
K=${KUBECTL:-kubectl}
. "$(cd "$(dirname "$0")" && pwd)/lib/require-ci-context.sh"
KUBECTL=$K; export KUBECTL
require_ci_context stream-proxy-test STREAM_CI_CONTEXT
. "$(cd "$(dirname "$0")" && pwd)/lib/sse-analyze.sh"
# shellcheck source=hack/ci/lib/wait-hosts.sh
. "$(cd "$(dirname "$0")" && pwd)/lib/wait-hosts.sh"
RELEASE_NS=${RELEASE_NS:-openagentix-system}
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
cat <<EOF | $K apply -f - >/dev/null || die "cannot apply the temporary NetworkPolicy and Ingresses"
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
  volumes:
    - {name: script, configMap: {name: stream-client-script, defaultMode: 0555}}
    - {name: console-header, secret: {secretName: stream-console-header}}
EOF
$K wait --for=condition=Ready pod/stream-client -n "$CI_NS" --timeout=180s >/dev/null || { $K describe pod stream-client -n "$CI_NS" | tail -20 >&2; die "the client pod did not become Ready"; }
ok "the client pod is Ready"

# stream <outfile> <url> <host> <max seconds> <message>
stream(){ $K exec -n "$CI_NS" stream-client -- sh /script/stream.sh "$2" "$3" /hdr/header "$4" "$5" > "$1" 2> "$1.err"; }
SLOW_MSG="slow turn: look up lodash 4.17.20 (npm)"
QUICK_MSG="Look up known vulnerabilities of lodash 4.17.20 (npm)"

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
  stream "$W/b-new-$1.txt" "$SVC_URL$MSG_PATH" localhost 100 "$QUICK_MSG"
  case "$(sse_end_state_new "$(sse_analyze "$W/b-new-$1.txt")")" in
    "ok server_shutdown" | "ok retry"*) stream "$W/b-new-$1-retry.txt" "$SVC_URL$MSG_PATH" localhost 100 "$QUICK_MSG" ;;
  esac
}
echo "# B. $OPEN slow turns open on the Service, the console restarted after ${BEFORE}s, quick turns started during the rollout"
$K get pods -n "$RELEASE_NS" -l app=console -o wide
i=0
while [ "$i" -lt "$OPEN" ]; do
  i=$((i+1))
  stream "$W/b-slow-$i.txt" "$SVC_URL$MSG_PATH" localhost 110 "$SLOW_MSG" &
  PIDS="${PIDS:-} $!"
done
sleep "$BEFORE"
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
if [ "${STREAM_NEW_STRICT:-0}" = 1 ]; then
  if [ "$first_final" = "$n" ]; then ok "B. (strict) every new turn reached final at the first try"; else bad "B. (strict) every new turn reaches final at the first try" "$((n - first_final)) of $n were cut by the restart"; fi
fi
open_shut=0; i=0; while [ "$i" -lt "$OPEN" ]; do i=$((i+1)); [ "$(sse_end_state "$(sse_analyze "$W/b-slow-$i.txt")")" = "ok server_shutdown" ] && open_shut=$((open_shut+1)); done
echo "      open streams: $open_shut ended with server_shutdown, $((OPEN - open_shut - open_bad)) with final, $open_bad other"
if [ "$open_shut" -ge 1 ]; then ok "B. the restart reached open streams ($open_shut ended with server_shutdown), so the test was not empty"; else bad "B. the restart reached at least one open stream" "no open stream ended with server_shutdown: the rollout did not meet them"; fi

echo
if [ "$fail" = 0 ]; then echo "stream-proxy-test: all checks passed"; exit 0; fi
echo "stream-proxy-test: FAILED"; exit 1
