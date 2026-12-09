#!/usr/bin/env bash
# Rolling restart test (ADR 0024, issue #199): with two replicas, `kubectl rollout restart` of the A2A gate and of the console must not fail one request.
# Run it against a throwaway kind cluster that has the quick start installed with two replicas of each:
#   PROFILE=quickstart VALUES_FILE=hack/ci/rolling-restart-values.yaml ./install.sh && hack/ci/rolling-restart-test.sh
# It changes the cluster: it makes the namespace rolling-ci (a client pod, two Secrets with a request header, two NetworkPolicies that let that pod reach the gate and
# the console), restarts the two Deployments, and removes what it made. So never point it at a cluster you use (the guard below refuses one).
#   1. both Deployments have the expected number of ready replicas (ROLLING_REPLICAS, default 2) before anything starts: a test on one replica proves nothing;
#   2. a client pod INSIDE the cluster (a port-forward would be tied to one pod) sends one request per second, each in the background, so a slow one does not
#      delay the next. Gate: an A2A SendMessage to the quick start agent (stub model) with the token of the caller quickstart-ask. Console: an authenticated
#      GET /api/v1/agents with the console token. The request headers sit in a Secret that the pod mounts; no token is in an argument, an environment or the output;
#   3. after ROLLING_BEFORE seconds `kubectl rollout restart` of the Deployment, `rollout status` until it is done, then ROLLING_AFTER more seconds of requests;
#   4. the test fails when any request does not answer 200 (the A2A body must also hold a result and no error), when fewer than ROLLING_MIN_PERCENT of the
#      expected requests were sent, or when the Deployment did not roll (the pod names did not change).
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
# The client script: one request per second until /tmp/stop exists (or <max> seconds), each request in the background so a slow one does not delay the next.
# One result file per request: "<n> <http code> <body check>". The header file holds the whole Authorization header.
cat <<'EOF' | $K create configmap rolling-client-script -n "$CI_NS" --from-file=client.sh=/dev/stdin >/dev/null || die "cannot make the client script"
#!/bin/sh
# usage: client.sh <gate|console> <url> <header file> <max seconds>
kind=$1; url=$2; hdr=$3; max=$4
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
    echo "$i ${out:-000} $chk" > /tmp/r/$i.res
  ) &
  sleep 1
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

# phase <label> <kind> <url> <namespace> <deployment> <app> <header dir>: the request loop and the restart
phase(){
  local label=$1 kind=$2 url=$3 ns=$4 dep=$5 app=$6 hdr=$7
  local max=$((BEFORE + AFTER + 300))   # the most the loop may run; it ends earlier, when the stop file is made
  echo "# $label: one request per second, rollout restart of $dep after ${BEFORE}s"
  placement "before" "$ns" "$app"
  local names_before; names_before=$(pod_names "$ns" "$app")
  $K exec -n "$CI_NS" rolling-client -- /script/client.sh "$kind" "$url" "$hdr/header" "$max" >/dev/null 2>&1 &
  local loop=$!
  /bin/sleep "$BEFORE"
  local t0; t0=$(date +%s)
  if ! $K rollout restart "deployment/$dep" -n "$ns" >/dev/null; then bad "$label: rollout restart"; $K exec -n "$CI_NS" rolling-client -- touch /tmp/stop; wait "$loop"; return; fi
  if $K rollout status "deployment/$dep" -n "$ns" --timeout=300s >/dev/null; then ok "$label: rollout finished in $(( $(date +%s) - t0 )) s"; else bad "$label: rollout finished"; fi
  /bin/sleep "$AFTER"
  $K exec -n "$CI_NS" rolling-client -- touch /tmp/stop
  wait "$loop"
  local res sent okn
  res=$($K exec -n "$CI_NS" rolling-client -- sh -c 'cat /tmp/r/*.res 2>/dev/null' | sort -n)
  sent=$(printf '%s\n' "$res" | /usr/bin/grep -c .)
  okn=$(printf '%s\n' "$res" | /usr/bin/grep -c ' 200 ok$')
  echo "      requests sent: $sent, answered 200 with a good body: $okn"
  printf '%s\n' "$res" | /usr/bin/grep -v ' 200 ok$' | sed 's/^/      not ok (request, HTTP code, body check): /' | head -20
  if [ "$okn" = "$sent" ] && [ "$sent" -gt 0 ]; then ok "$label: every one of the $sent requests was answered 200"; else bad "$label: every request was answered 200" "$((sent - okn)) of $sent failed (HTTP code 000 means no answer)"; fi
  local want=$(( (BEFORE + AFTER) * MIN_PERCENT / 100 ))
  if [ "$sent" -ge "$want" ]; then ok "$label: at least $want requests were sent (the test was not empty)"; else bad "$label: at least $want requests were sent" "sent $sent"; fi
  local names_after; names_after=$(pod_names "$ns" "$app")
  placement "after" "$ns" "$app"
  if [ "$names_before" != "$names_after" ] && [ -n "$names_after" ]; then ok "$label: the pods were replaced"; else bad "$label: the pods were replaced" "before: $names_before / after: $names_after"; fi
}

phase "A2A gate" gate "$GATE_URL" "$GATE_NS" a2a-gate a2a-gate /hdr-gate
phase "console API" console "$CONSOLE_URL" "$RELEASE_NS" openagentix-console console /hdr-console

echo
if [ "$fail" = 0 ]; then echo "rolling-restart-test: all checks passed"; exit 0; fi
echo "rolling-restart-test: FAILED"; exit 1
