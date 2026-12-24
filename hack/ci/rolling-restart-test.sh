#!/usr/bin/env bash
# Rolling restart test (ADR 0024, issue #199): with two replicas, `kubectl rollout restart` of the A2A gate and of the console must not fail one request.
# Run it against a throwaway kind cluster that has the quick start installed with two replicas of each:
#   PROFILE=quickstart VALUES_FILE=hack/ci/rolling-restart-values.yaml ./install.sh && hack/ci/rolling-restart-test.sh
# It changes the cluster: it makes the namespace rolling-ci (a client pod, two Secrets with a request header, two NetworkPolicies that let that pod reach the gate and
# the console), restarts the two Deployments, and removes what it made. So never point it at a cluster you use (the guard below refuses one).
#   1. both Deployments have the expected number of ready replicas (ROLLING_REPLICAS, default 2) before anything starts: a test on one replica proves nothing;
#   2. a client pod INSIDE the cluster (a port-forward would be tied to one pod) runs two clients at the same time for each Deployment. Client one starts a new curl
#      for every request, in the background, so a slow one does not delay the next: at the gate an A2A SendMessage to the quick start agent (stub model, the token of the
#      caller quickstart-ask) once a second; at the console an authenticated GET /api/v1/agents with the console token, 5 a second. Client two is a POOLED client: one curl
#      process that sends 5 requests a second over ONE kept-alive connection (curl --rate with a URL range) and reconnects only when the server closes it, as an SDK does:
#      at the gate GET /healthz (not an A2A turn), at the console the same authenticated GET. It prints how many requests reused the connection. The request headers sit in
#      a Secret that the pod mounts; no token is in an argument, an environment or the output;
#   3. after ROLLING_BEFORE seconds `kubectl rollout restart` of the Deployment, `rollout status` until it is done, then ROLLING_AFTER more seconds of requests. The
#      script prints how many requests of client one started inside the rollout window (from the restart to the end of the rollout);
#   4. the test fails when any request does not answer 200 (the A2A body must also hold a result and no error), when fewer than ROLLING_MIN_PERCENT of the
#      expected requests were sent, or when the Deployment did not roll (the pod names did not change);
#   5. before and after the console rollout, each console pod is asked for the session (by its pod IP, no agent turn) and the Playground user id must be the same on
#      every pod and the same after the restart (ADR 0024: the id is derived from the console token that every replica mounts).
# NOT covered: a request that is still in flight when its pod is stopped (the stub model answers at once and has no delay setting, so the 25 s drain of the gate and the 10 s
# drain of the console are tested only by Go tests, not live), a long A2A stream, a drain or the loss of a node.
# The pod placement is printed before and after. Exit 1 when a check fails. Exit 2: refused by the guard, or the test could not start.
# Env: RELEASE_NS (openagentix-system), GATE_NS (openagentix-gateway), ROLLING_REPLICAS (2), ROLLING_BEFORE (10), ROLLING_AFTER (15), ROLLING_MIN_PERCENT (90),
# ROLLING_AGENT (kagent/quickstart), ROLLING_CLIENT_IMAGE (a pinned curl image), ROLLING_CI_CONTEXT (the context name, outside GitHub Actions).
# Never prints a Secret value.
set -uo pipefail
K=${KUBECTL:-kubectl}
# the one guard of the live CI scripts (issue #212): kind or k3d only, a CI run or the named context, never kind-openagentix by hand; it reads the kubeconfig and nothing else
. "$(cd "$(dirname "$0")" && pwd)/lib/require-ci-context.sh"
KUBECTL=$K; export KUBECTL
require_ci_context rolling-restart-test ROLLING_CI_CONTEXT
RELEASE_NS=${RELEASE_NS:-openagentix-system}; GATE_NS=${GATE_NS:-openagentix-gateway}
CI_NS=rolling-ci
REPLICAS=${ROLLING_REPLICAS:-2}; BEFORE=${ROLLING_BEFORE:-10}; AFTER=${ROLLING_AFTER:-15}; MIN_PERCENT=${ROLLING_MIN_PERCENT:-90}
AGENT=${ROLLING_AGENT:-kagent/quickstart}
IMAGE=${ROLLING_CLIENT_IMAGE:-docker.io/curlimages/curl:8.10.1}
GATE_URL="http://a2a-gate.$GATE_NS.svc.cluster.local:8080/agents/$AGENT"
CONSOLE_URL="http://openagentix-console.$RELEASE_NS.svc.cluster.local:8080/api/v1/agents"
fail=0
ok(){ printf 'ok    %s\n' "$1"; }
bad(){ fail=1; printf 'FAIL  %s\n' "$1" >&2; [ -z "${2:-}" ] || printf '%s\n' "$2" | sed 's/^/      /' >&2; }
die(){ printf 'rolling-restart-test: %s\n' "$1" >&2; exit 2; }

cleanup(){
  $K delete networkpolicy rolling-ci-gate -n "$GATE_NS" --ignore-not-found >/dev/null 2>&1
  $K delete networkpolicy rolling-ci-console -n "$RELEASE_NS" --ignore-not-found >/dev/null 2>&1
  $K delete namespace "$CI_NS" --ignore-not-found --wait=false >/dev/null 2>&1
}
trap cleanup EXIT

placement(){   # placement <label> <namespace> <app>
  echo "--- where the pods of $3 run ($1)"
  $K get pods -n "$2" -l "app=$3" -o json | jq -r '.items[]|[.spec.nodeName//"-",.metadata.name,.status.phase,(if .metadata.deletionTimestamp then "Terminating" else "-" end)]|@tsv' | sort | awk -F'\t' '{printf "      %-22s %-40s %-9s %s\n",$1,$2,$3,$4}'
}
pod_names(){ $K get pods -n "$1" -l "app=$2" -o json | jq -r '[.items[]|select(.metadata.deletionTimestamp==null)|.metadata.name]|sort|join(",")'; }

echo "# nodes"
$K get nodes -o wide
for d in "$GATE_NS/a2a-gate" "$RELEASE_NS/openagentix-console"; do
  ns=${d%%/*}; name=${d#*/}
  ready=$($K get deployment "$name" -n "$ns" -o json 2>/dev/null | jq -r '.status.readyReplicas // 0')
  if [ "$ready" = "$REPLICAS" ]; then ok "$name has $ready ready replicas (expected $REPLICAS)"; else die "$name has $ready ready replicas, expected $REPLICAS: install with VALUES_FILE=hack/ci/rolling-restart-values.yaml"; fi
  if [ "$($K get deployment "$name" -n "$ns" -o json | jq -r '.spec.strategy.type')" = RollingUpdate ]; then ok "$name updates by RollingUpdate"; else bad "$name updates by RollingUpdate"; fi
done

echo "# the client: a pod in the namespace $CI_NS, and the request headers in two Secrets"
$K create namespace "$CI_NS" >/dev/null 2>&1 || die "cannot create the namespace $CI_NS (does it exist from an earlier run? delete it first)"
# the gate: the token of the caller quickstart-ask (a ServiceAccount token with the gate's audience), as a ready-made header file
$K get serviceaccount quickstart-ask -n "$RELEASE_NS" >/dev/null 2>&1 || $K create serviceaccount quickstart-ask -n "$RELEASE_NS" >/dev/null || die "no ServiceAccount quickstart-ask"
$K create secret generic rolling-gate-header -n "$CI_NS" \
  --from-file=header=<(printf 'Authorization: Bearer %s' "$($K create token quickstart-ask -n "$RELEASE_NS" --audience openagentix-a2a --duration 30m)") >/dev/null || die "cannot make the gate header Secret"
$K create secret generic rolling-console-header -n "$CI_NS" \
  --from-file=header=<(printf 'Authorization: Bearer %s' "$($K get secret console-token -n "$RELEASE_NS" -o jsonpath='{.data.token}' | base64 -d)") >/dev/null || die "cannot make the console header Secret"
# the two policies are removed when the script ends: the gate admits only its listed callers and the console admits no pod at all
cat <<EOF | $K apply -f - >/dev/null || die "cannot apply the temporary NetworkPolicies"
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: rolling-ci-gate, namespace: $GATE_NS}
spec:
  podSelector: {matchLabels: {app: a2a-gate}}
  policyTypes: [Ingress]
  ingress:
    - from: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: $CI_NS}}, podSelector: {matchLabels: {app: rolling-client}}}]
      ports: [{protocol: TCP, port: 8080}]
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: rolling-ci-console, namespace: $RELEASE_NS}
spec:
  podSelector: {matchLabels: {app: console}}
  policyTypes: [Ingress]
  ingress:
    - from: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: $CI_NS}}, podSelector: {matchLabels: {app: rolling-client}}}]
      ports: [{protocol: TCP, port: 8080}]
EOF
# The client script. Client one: a request every <pause> seconds until /tmp/stop exists (or <max> requests), each request in the background so a slow one does not
# delay the next; one result file per request: "<n> <http code> <body check> <epoch second it started>". Client two (ka): one curl process, <rate> requests a second
# over one kept-alive connection until /tmp/stop exists; one line per request: "<http code> <new connections this request made>" (0 means the connection was reused).
# The header file holds the whole Authorization header.
cat <<'EOF' | $K create configmap rolling-client-script -n "$CI_NS" --from-file=client.sh=/dev/stdin >/dev/null || die "cannot make the client script"
#!/bin/sh
# usage: client.sh <gate|console> <url> <header file> <max requests> <pause seconds>
#        client.sh ka <url> <header file> <requests per second> <max seconds>
if [ "$1" = ka ]; then
  url=$2; hdr=$3; rate=$4; max=$5
  rm -rf /tmp/ka; mkdir -p /tmp/ka
  n=$((rate * max))
  curl -s -o /dev/null --rate "$rate/s" -w '%{stderr}%{http_code} %{num_connects}\n' -H @"$hdr" -H 'Host: localhost' "$url?ka=[1-$n]" 2> /tmp/ka/out >/dev/null &
  p=$!
  while [ ! -e /tmp/stop ] && kill -0 "$p" 2>/dev/null; do sleep 0.5; done
  kill "$p" 2>/dev/null
  wait
  exit 0
fi
kind=$1; url=$2; hdr=$3; max=$4; pause=$5
rm -rf /tmp/r /tmp/stop; mkdir -p /tmp/r; i=0
while [ ! -e /tmp/stop ] && [ "$i" -lt "$max" ]; do
  i=$((i+1))
  (
    if [ "$kind" = gate ]; then
      body='{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"rolling-'$i'","role":"ROLE_USER","parts":[{"text":"Look up known vulnerabilities of lodash 4.17.20 (npm)"}]}}}'
      out=$(curl -s --max-time 60 -o /tmp/r/$i.body -w '%{http_code}' -X POST -H @"$hdr" -H 'Content-Type: application/json' -H 'A2A-Version: 1.0' -H 'X-User-Id: quickstart:ask' -d "$body" "$url" 2>/dev/null)
      if [ "$out" = 200 ] && grep -q '"result"' /tmp/r/$i.body && ! grep -q '"error"' /tmp/r/$i.body; then chk=ok; else chk=body; fi
    else
      out=$(curl -s --max-time 30 -o /tmp/r/$i.body -w '%{http_code}' -H @"$hdr" -H 'Host: localhost' "$url" 2>/dev/null)
      chk=ok
    fi
    echo "$i ${out:-000} $chk $(date +%s)" > /tmp/r/$i.res
  ) &
  sleep "$pause"
done
wait
touch /tmp/done
EOF
cat <<EOF | $K apply -f - >/dev/null || die "cannot start the client pod"
apiVersion: v1
kind: Pod
metadata: {name: rolling-client, namespace: $CI_NS, labels: {app: rolling-client}}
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
        - {name: gate-header, mountPath: /hdr-gate, readOnly: true}
        - {name: console-header, mountPath: /hdr-console, readOnly: true}
  volumes:
    - {name: script, configMap: {name: rolling-client-script, defaultMode: 0555}}
    - {name: gate-header, secret: {secretName: rolling-gate-header}}
    - {name: console-header, secret: {secretName: rolling-console-header}}
EOF
$K wait --for=condition=Ready pod/rolling-client -n "$CI_NS" --timeout=180s >/dev/null || { $K describe pod rolling-client -n "$CI_NS" | tail -20 >&2; die "the client pod did not become Ready"; }
ok "the client pod is Ready"

# session_ids <label>: the Playground user id that EVERY console pod gives for the same token (the session route, asked by pod IP from the client pod, no agent
# turn). Sets SESSION_ID to the one id; fails when a pod gives another id or none, or when there are not REPLICAS pods.
SESSION_ID=""
session_ids(){
  local label=$1 ips ip n=0 id ids=""
  ips=$($K get pods -n "$RELEASE_NS" -l app=console -o json | jq -r '.items[]|select(.metadata.deletionTimestamp==null)|select(any(.status.conditions[]?; .type=="Ready" and .status=="True"))|.status.podIP')
  for ip in $ips; do
    n=$((n+1))
    id=$($K exec -n "$CI_NS" rolling-client -- curl -s --max-time 10 -H @/hdr-console/header -H 'Host: localhost' "http://$ip:8080/api/v1/session" | /usr/bin/grep -o '"userId":"console:[0-9a-f]*"' | head -1)
    ids="$ids$id
"
  done
  local distinct; distinct=$(printf '%s' "$ids" | /usr/bin/grep -c . )
  local uniq; uniq=$(printf '%s' "$ids" | /usr/bin/grep . | sort -u | wc -l | tr -d ' ')
  SESSION_ID=$(printf '%s' "$ids" | /usr/bin/grep . | sort -u | head -1)
  if [ "$n" = "$REPLICAS" ] && [ "$distinct" = "$n" ] && [ "$uniq" = 1 ]; then ok "$label: the same token gives the same Playground user id on each of the $n console pods ($SESSION_ID)"
  else bad "$label: the same token gives the same Playground user id on each console pod" "pods: $n, ids found: $distinct, different ids: $uniq"; fi
}

# phase <label> <kind> <url> <namespace> <deployment> <app> <header dir> <requests per second of client one> <pooled url>: the request loops and the restart
phase(){
  local label=$1 kind=$2 url=$3 ns=$4 dep=$5 app=$6 hdr=$7 rate=$8 kaurl=$9
  local pause=1; [ "$rate" -gt 1 ] && pause=0.2
  local kamax=$((BEFORE + AFTER + 300)) max=$(( (BEFORE + AFTER + 300) * rate ))   # the most the loops may run; they end earlier, when the stop file is made
  echo "# $label: $rate request(s) a second by new curl processes and 5 a second over one kept-alive connection; rollout restart of $dep after ${BEFORE}s"
  placement "before" "$ns" "$app"
  local names_before; names_before=$(pod_names "$ns" "$app")
  $K exec -n "$CI_NS" rolling-client -- /script/client.sh "$kind" "$url" "$hdr/header" "$max" "$pause" >/dev/null 2>&1 &
  local loop=$!
  /bin/sleep 2
  $K exec -n "$CI_NS" rolling-client -- /script/client.sh ka "$kaurl" "$hdr/header" 5 "$kamax" >/dev/null 2>&1 &
  local kaloop=$!
  /bin/sleep "$BEFORE"
  local t0 t1; t0=$(date +%s)
  if ! $K rollout restart "deployment/$dep" -n "$ns" >/dev/null; then bad "$label: rollout restart"; $K exec -n "$CI_NS" rolling-client -- touch /tmp/stop; wait "$loop" "$kaloop"; return; fi
  if $K rollout status "deployment/$dep" -n "$ns" --timeout=300s >/dev/null; then t1=$(date +%s); ok "$label: rollout finished in $(( t1 - t0 )) s"; else t1=$(date +%s); bad "$label: rollout finished"; fi
  /bin/sleep "$AFTER"
  $K exec -n "$CI_NS" rolling-client -- touch /tmp/stop
  wait "$loop" "$kaloop"
  # client one: one line per request
  local res sent okn inwin
  res=$($K exec -n "$CI_NS" rolling-client -- sh -c 'cat /tmp/r/*.res 2>/dev/null' | sort -n)
  sent=$(printf '%s\n' "$res" | /usr/bin/grep -c .)
  okn=$(printf '%s\n' "$res" | /usr/bin/grep -c '^[0-9]* 200 ok ')
  inwin=$(printf '%s\n' "$res" | awk -v a="$t0" -v b="$t1" 'NF==4 && $4>=a && $4<=b' | wc -l | tr -d ' ')
  echo "      new curl per request: sent $sent, answered 200 with a good body $okn; $inwin of them started inside the rollout window (${t0} to ${t1}, $(( t1 - t0 )) s)"
  printf '%s\n' "$res" | /usr/bin/grep -v '^[0-9]* 200 ok ' | sed 's/^/      not ok (request, HTTP code, body check, second): /' | head -20
  if [ "$okn" = "$sent" ] && [ "$sent" -gt 0 ]; then ok "$label: every one of the $sent requests of new curl processes was answered 200"; else bad "$label: every request of new curl processes was answered 200" "$((sent - okn)) of $sent failed (HTTP code 000 means no answer)"; fi
  local want=$(( (BEFORE + AFTER) * rate * MIN_PERCENT / 100 ))
  if [ "$sent" -ge "$want" ]; then ok "$label: at least $want requests were sent (the test was not empty)"; else bad "$label: at least $want requests were sent" "sent $sent"; fi
  # client two: one connection pool
  local ka kasent kaok kareuse kanew
  ka=$($K exec -n "$CI_NS" rolling-client -- sh -c 'cat /tmp/ka/out 2>/dev/null')
  kasent=$(printf '%s\n' "$ka" | /usr/bin/grep -c '^[0-9]* [0-9]*$')
  kaok=$(printf '%s\n' "$ka" | /usr/bin/grep -c '^200 ')
  kareuse=$(printf '%s\n' "$ka" | /usr/bin/grep -c '^[0-9]* 0$')
  kanew=$((kasent - kareuse))
  echo "      one kept-alive connection pool: sent $kasent, answered 200 $kaok, on a reused connection $kareuse, new connections made $kanew"
  printf '%s\n' "$ka" | /usr/bin/grep -v '^200 ' | /usr/bin/grep . | sed 's/^/      not ok (HTTP code, new connections): /' | head -10
  if [ "$kaok" = "$kasent" ] && [ "$kasent" -gt 0 ]; then ok "$label: every one of the $kasent requests of the pooled client was answered 200"; else bad "$label: every request of the pooled client was answered 200" "$((kasent - kaok)) of $kasent failed"; fi
  local kawant=$(( (BEFORE + AFTER) * 5 * MIN_PERCENT / 100 ))
  if [ "$kasent" -ge "$kawant" ] && [ "$kareuse" -gt 0 ]; then ok "$label: the pooled client sent at least $kawant requests and reused its connection"; else bad "$label: the pooled client sent at least $kawant requests and reused its connection" "sent $kasent, reused $kareuse"; fi
  local names_after; names_after=$(pod_names "$ns" "$app")
  placement "after" "$ns" "$app"
  if [ "$names_before" != "$names_after" ] && [ -n "$names_after" ]; then ok "$label: the pods were replaced"; else bad "$label: the pods were replaced" "before: $names_before / after: $names_after"; fi
}

# One conversation across the gate rollout (ADR 0006 Amendment 3): turn one before the restart, turn two after it with the id that turn one returned. The
# new pods must show the same id for the conversation and the runtime must accept it, which holds only when every replica derives it from the one shared key.
conv_turn(){   # conv_turn [contextId]: one A2A turn through the gate from the client pod; prints the answer body
  local ctx=${1:-} extra=""
  [ -z "$ctx" ] || extra=',"contextId":"'$ctx'"'
  local body='{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"conv-'$RANDOM$RANDOM'"'$extra',"role":"ROLE_USER","parts":[{"text":"Look up known vulnerabilities of lodash 4.17.20 (npm)"}]}}}'
  $K exec -n "$CI_NS" rolling-client -- curl -s --max-time 90 -X POST -H @/hdr-gate/header -H 'Content-Type: application/json' -H 'A2A-Version: 1.0' -H 'X-User-Id: quickstart:ask' -d "$body" "$GATE_URL"
}
UUID_RE='^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
echo "# one conversation: turn one, before the gate restart"
T1=$(conv_turn); CONV1=$(jq -r '.result.task.contextId // empty' <<<"$T1" 2>/dev/null)
if [[ "$CONV1" =~ $UUID_RE ]] && [ "$(jq -r '.error // empty' <<<"$T1")" = "" ]; then ok "turn one answered, with the conversation id $CONV1"; else bad "turn one answered with a conversation id" "$(printf '%s' "$T1" | cut -c1-300)"; fi

phase "A2A gate" gate "$GATE_URL" "$GATE_NS" a2a-gate a2a-gate /hdr-gate 1 "http://a2a-gate.$GATE_NS.svc.cluster.local:8080/healthz"
echo "# one conversation: turn two, after the gate restart, with the id of turn one"
T2=$(conv_turn "$CONV1")
if [ -n "$CONV1" ] && [ "$(jq -r '.result.task.status.state // empty' <<<"$T2" 2>/dev/null)" = TASK_STATE_COMPLETED ] && [ "$(jq -r '.error // empty' <<<"$T2")" = "" ]; then ok "turn two (after every gate pod was replaced) was accepted and completed"; else bad "turn two was accepted and completed" "$(printf '%s' "$T2" | cut -c1-300)"; fi
if [ -n "$CONV1" ] && [ "$(jq -r '.result.task.contextId // empty' <<<"$T2" 2>/dev/null)" = "$CONV1" ]; then ok "turn two shows the same conversation id: every replica derives the same id from the shared key"; else bad "turn two shows the same conversation id" "$(printf '%s' "$T2" | cut -c1-300)"; fi
session_ids "console before its restart"
BEFORE_ID=$SESSION_ID
phase "console API" console "$CONSOLE_URL" "$RELEASE_NS" openagentix-console console /hdr-console 5 "$CONSOLE_URL"
session_ids "console after its restart"
if [ -n "$BEFORE_ID" ] && [ "$SESSION_ID" = "$BEFORE_ID" ]; then ok "console: the Playground user id is the same after the restart of every pod"; else bad "console: the Playground user id is the same after the restart" "before: $BEFORE_ID after: $SESSION_ID"; fi

echo
if [ "$fail" = 0 ]; then echo "rolling-restart-test: all checks passed"; exit 0; fi
echo "rolling-restart-test: FAILED"; exit 1
