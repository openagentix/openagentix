#!/usr/bin/env bash
# Live check of the MCP servers in a namespace of their own (ADR 0031 Amendment 1), for a cluster whose network plugin enforces NetworkPolicy (the k3s job, e2e-k3s).
# Run it after ./install.sh with components/tools/servers-namespace-values.yaml in VALUES_FILE, and after hack/ci/smoke.sh (which makes a real call of osv through the profile):
#   SERVERS_NAMESPACE_LIVE=1 hack/ci/servers-namespace-netpol.sh
# It checks: no MCPServer is left in the tools namespace and both are in the servers namespace; every backend of the shared tool server and of the profile tool servers is
# ready; a pod in `default` and a pod in the tools namespace that is not a tool server cannot reach the proxy port; a pod in the tools namespace with the labels of a tool server
# can (the control: a refusal means something only when an admitted peer gets through). It prints no token and no header value.
# Opt-in: it does nothing without SERVERS_NAMESPACE_LIVE=1. It refuses any cluster that is not a kind or k3d CI cluster. Exit 1 when a check fails.
set -u
[ "${SERVERS_NAMESPACE_LIVE:-0}" = 1 ] || { echo "servers-namespace-netpol: set SERVERS_NAMESPACE_LIVE=1 to run this against the current cluster (it is opt-in)"; exit 0; }
K=${KUBECTL:-kubectl}
. "$(cd "$(dirname "$0")" && pwd)/lib/require-ci-context.sh"
KUBECTL=${KUBECTL:-kubectl}; export KUBECTL
require_ci_context servers-namespace-netpol SERVERS_NAMESPACE_CI_CONTEXT
MCPNS=${MCP_NAMESPACE:-mcp-tools}; SNS=${SERVERS_NAMESPACE:-openagentix-mcp-servers}; IMG=${NETPOL_IMAGE:-busybox:1.37}; PORT=8080
PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "got '$2', want '$3'"; fi; }
cleanup() { $K delete pod sn-probe-default -n default --ignore-not-found --wait=false >/dev/null 2>&1; $K delete pod sn-probe-other sn-probe-tool -n "$MCPNS" --ignore-not-found --wait=false >/dev/null 2>&1; }
trap cleanup EXIT

echo "# where the servers are"
check "no MCPServer is left in the tools namespace" "$($K get mcpserver -n "$MCPNS" -o json | jq -r '[.items[].metadata.name]|join(",")')" ""
# the quick start has the server osv only; a full demo has fetch as well: the servers are read from the entries that point into $SNS
WANT=$($K get mcpserverentry -n "$MCPNS" -o json | jq -r --arg ns ".$SNS.svc" '[.items[]|select(.spec.remoteUrl|contains($ns))|.metadata.name]|sort|join(",")')
check "at least one entry of the shared group points into $SNS" "$([ -n "$WANT" ] && echo yes || echo no)" yes
check "the servers in $SNS are the servers that those entries name" "$($K get mcpserver -n "$SNS" -o json | jq -r '[.items[].metadata.name]|sort|join(",")')" "$WANT"
check "no Secret in $SNS" "$($K get secret -n "$SNS" -o json | jq -r '[.items[]|select(.type!="kubernetes.io/service-account-token")]|length')" 0
check "those entries are in the shared group" "$($K get mcpserverentry -n "$MCPNS" -o json | jq -r --arg ns ".$SNS.svc" '[.items[]|select(.spec.remoteUrl|contains($ns))|.spec.groupRef.name]|unique|join(",")')" "tools"
echo "# every backend of the tool servers is ready"
# the operator may show a backend as not ready for a few seconds after the tool servers restarted (seen in the first k3s run, with the install check showing it ready a minute before): wait up to 90 s
for vm in $($K get virtualmcpserver -n "$MCPNS" -o json | jq -r '.items[].metadata.name'); do
  NR=x; for _ in $(seq 1 30); do
    NR=$($K get virtualmcpserver "$vm" -n "$MCPNS" -o json | jq -r '[.status.discoveredBackends[]?|select(.status!="ready")|.name]|join(",")'); [ -z "$NR" ] && break; sleep 3
  done
  check "tool server $vm: no backend that is not ready (settled: up to 90 s)" "$NR" ""
done

echo "# the network policy of $SNS"
SEC='"securityContext":{"runAsNonRoot":true,"runAsUser":1000,"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"]},"seccompProfile":{"type":"RuntimeDefault"}}'
mkpod() { # mkpod <name> <namespace> <labels json>
  $K apply -f - >/dev/null <<POD
{"apiVersion":"v1","kind":"Pod","metadata":{"name":"$1","namespace":"$2","labels":$3},"spec":{"automountServiceAccountToken":false,"containers":[{"name":"c","image":"$IMG","command":["sleep","600"],$SEC}]}}
POD
}
mkpod sn-probe-default default '{"app":"sn-probe"}'
mkpod sn-probe-other "$MCPNS" '{"app":"sn-probe"}'
mkpod sn-probe-tool "$MCPNS" '{"app":"virtualmcpserver","toolhive-name":"tools"}'
$K wait pod sn-probe-default -n default --for=condition=Ready --timeout=180s >/dev/null 2>&1 || bad "the probe pod in default is Ready" "$($K get pod sn-probe-default -n default 2>&1 | tail -2)"
$K wait pod sn-probe-other sn-probe-tool -n "$MCPNS" --for=condition=Ready --timeout=180s >/dev/null 2>&1 || bad "the probe pods in $MCPNS are Ready" "$($K get pod -n "$MCPNS" -l app=sn-probe 2>&1 | tail -3)"
reach() { $K exec -n "$1" "$2" -- nc -w 5 "$3" "$PORT" </dev/null >/dev/null 2>&1 && echo reached || echo refused; }
for s in ${WANT//,/ }; do
  H="mcp-$s-proxy.$SNS.svc.cluster.local"
  check "a pod labelled like a tool server of the shared group reaches the proxy of $s (the control)" "$(reach "$MCPNS" sn-probe-tool "$H")" reached
  check "a pod in $MCPNS that is not a tool server does not reach the proxy of $s" "$(reach "$MCPNS" sn-probe-other "$H")" refused
  check "a pod in default does not reach the proxy of $s" "$(reach default sn-probe-default "$H")" refused
done
echo
echo "servers-namespace-netpol: passed=$PASS failed=$FAIL"
[ "$FAIL" = 0 ]
