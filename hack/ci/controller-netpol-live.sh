#!/usr/bin/env bash
# Live check of the network policy of the kagent controller (ADR 0006 Amendment 5), on a cluster whose network plugin enforces NetworkPolicy (the e2e-k3s job:
# k3s; kind's default plugin does not enforce policies, so this is not run there). Opt-in: CONTROLLER_NETPOL_LIVE=1. Run it after the quick start install.
# What it shows, with throwaway busybox pods (no token, no model key, the stub model answers):
#   - the live policy has no rule without a source, and admits only the A2A port
#   - the controller's TLS port 8444 is listening (a port-forward, which connects inside the pod, gets an HTTP answer): so the closed port is not a dead port
#   - a pod with the labels of the kagent UI (a named source) reaches 8083 and does not reach 8444
#   - a pod in another namespace reaches neither 8083 nor 8444, after it showed that the controller's name resolves from there and that an allowed target (the Kubernetes API Service) answers
#   - the agent still answers through the A2A gate
set -u
[ "${CONTROLLER_NETPOL_LIVE:-0}" = 1 ] || { echo "controller-netpol-live: set CONTROLLER_NETPOL_LIVE=1 to run this against the current cluster (it is opt-in)"; exit 0; }
K=${KUBECTL:-kubectl}
. "$(cd "$(dirname "$0")" && pwd)/lib/require-ci-context.sh"
KUBECTL=$K; export KUBECTL
require_ci_context controller-netpol-live CONTROLLER_NETPOL_CI_CONTEXT
NS=${KAGENT_NS:-kagent}; OTHER=${CONTROLLER_NETPOL_OTHER_NS:-default}; IMG=${NETPOL_IMAGE:-busybox:1.37}
HOST="kagent-controller.$NS.svc.cluster.local"; AGENT=${CONTROLLER_NETPOL_AGENT:-quickstart}
HERE="$(cd "$(dirname "$0")" && pwd)"
PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "got '$2', want '$3'"; fi; }
cleanup() { $K delete pod cn-probe-ui -n "$NS" --ignore-not-found --wait=false >/dev/null 2>&1; $K delete pod cn-probe-other -n "$OTHER" --ignore-not-found --wait=false >/dev/null 2>&1; [ -z "${PF:-}" ] || kill "$PF" 2>/dev/null; }
trap cleanup EXIT

echo "# the policy as it is on the cluster"
POL=$($K get networkpolicy openagentix-kagent-controller -n "$NS" -o json 2>/dev/null) || { bad "the policy openagentix-kagent-controller exists in $NS" "not found"; echo "controller-netpol-live: passed=$PASS failed=$FAIL"; exit 1; }
check "no rule of the policy is without a source" "$(jq '[.spec.ingress[]|select(has("from")|not)]|length' <<<"$POL")" 0
check "the only port any rule admits is 8083" "$(jq -r '[.spec.ingress[].ports[].port]|unique|join(",")' <<<"$POL")" 8083

echo "# the TLS port is listening (through a port-forward, which the policy does not touch)"
LP=$(python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
$K port-forward -n "$NS" svc/kagent-controller "$LP:8444" >/dev/null 2>&1 & PF=$!
CODE=000; for _ in $(seq 1 25); do CODE=$(curl -sk -o /dev/null -m 5 -w '%{http_code}' "https://127.0.0.1:$LP/" 2>/dev/null); [ "$CODE" != 000 ] && break; sleep 1; done
check "port 8444 of the controller answers HTTP over TLS (some status code, not 000)" "$([ "$CODE" != 000 ] && echo answered || echo "no answer ($CODE)")" answered
kill "$PF" 2>/dev/null; PF=""

echo "# probes: a named source and a pod in another namespace"
SEC='"securityContext":{"runAsNonRoot":true,"runAsUser":1000,"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"]},"seccompProfile":{"type":"RuntimeDefault"}}'
mkpod() { # name namespace labels-json
  $K apply -f - >/dev/null <<POD
{"apiVersion":"v1","kind":"Pod","metadata":{"name":"$1","namespace":"$2","labels":$3},"spec":{"automountServiceAccountToken":false,"containers":[{"name":"c","image":"$IMG","command":["sleep","600"],$SEC}]}}
POD
}
UILAB=$(jq -c '[.spec.ingress[].from[]?|select(.podSelector.matchLabels["app.kubernetes.io/component"]=="ui")|.podSelector.matchLabels][0]' <<<"$POL")
[ "$UILAB" != null ] || UILAB='{"app.kubernetes.io/component":"ui","app.kubernetes.io/name":"kagent"}'
mkpod cn-probe-ui "$NS" "$UILAB"
mkpod cn-probe-other "$OTHER" '{"app":"cn-probe"}'
$K wait pod cn-probe-ui -n "$NS" --for=condition=Ready --timeout=180s >/dev/null 2>&1 || bad "the probe pod in $NS is Ready" "$($K get pod cn-probe-ui -n "$NS" 2>&1 | tail -2)"
$K wait pod cn-probe-other -n "$OTHER" --for=condition=Ready --timeout=180s >/dev/null 2>&1 || bad "the probe pod in $OTHER is Ready" "$($K get pod cn-probe-other -n "$OTHER" 2>&1 | tail -2)"
reach() { $K exec -n "$1" "$2" -- nc -w 5 "$HOST" "$3" </dev/null >/dev/null 2>&1 && echo reached || echo refused; }
check "a pod with the labels of the kagent UI (a named source) reaches 8083 (the control: the policy admits what it names)" "$(reach "$NS" cn-probe-ui 8083)" reached
check "the same pod does not reach 8444" "$(reach "$NS" cn-probe-ui 8444)" refused
# positive controls for the pod in the other namespace, so that a DNS or network failure of the probe cannot look like a refusal by the policy
resolves() { $K exec -n "$1" "$2" -- nslookup "$HOST" </dev/null 2>&1 | grep -q 'Address.*[0-9]\.[0-9]'; }
if resolves "$OTHER" cn-probe-other; then ok "the probe in $OTHER resolves the controller's name"; else bad "the probe in $OTHER resolves the controller's name" "nslookup $HOST failed: a refusal below would prove nothing"; fi
check "the probe in $OTHER reaches an allowed target (the Kubernetes API Service on 443)" "$($K exec -n "$OTHER" cn-probe-other -- nc -w 5 kubernetes.default.svc.cluster.local 443 </dev/null >/dev/null 2>&1 && echo reached || echo refused)" reached
check "a pod in $OTHER does not reach 8083" "$(reach "$OTHER" cn-probe-other 8083)" refused
check "a pod in $OTHER does not reach 8444" "$(reach "$OTHER" cn-probe-other 8444)" refused

echo "# the agent still answers through the A2A gate"
ANS=$("${CONTROLLER_NETPOL_ASK:-$HERE/../ask.sh}" "$AGENT" "Say hello in one short sentence." 2>&1); RC=$?
check "hack/ask.sh $AGENT exits 0" "$RC" 0
check "the answer is not empty" "$([ -n "$(printf '%s' "$ANS" | head -c 20)" ] && echo yes || echo no)" yes
echo
echo "controller-netpol-live: passed=$PASS failed=$FAIL"
[ "$FAIL" = 0 ]
