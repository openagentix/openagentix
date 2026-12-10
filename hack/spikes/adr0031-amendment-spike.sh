#!/usr/bin/env bash
# Spike for Amendment 1 of ADR 0031 (PR #288, issue #229): the servers of mcp.servers[] in a namespace of their own. Run by the e2e workflow (input `adr0031_amendment`)
# on a throwaway kind cluster that `PROFILE=quickstart VALUES_FILE=hack/spikes/adr0031-amendment-values.yaml ./install.sh` made, in GitHub Actions only.
#
#   SPIKE_OUT=dir     where results-adr0031-amendment.md, its json and the dumps go (default ./spike-out)
#
# It changes the cluster it runs on (a namespace, two MCPServers and two entries, network policies, probe pods) and refuses to run elsewhere. It sets no secret on a
# command line and prints none. No paid model call.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
# the one guard of the live CI scripts (issue #212): kind or k3d only, a CI run or the named context, never kind-openagentix by hand; it reads the kubeconfig and nothing else
. "$(cd "$(dirname "$0")/../ci" && pwd)/lib/require-ci-context.sh"
require_ci_context adr0031-amendment-spike ADR0031_AMENDMENT_CI_CONTEXT
OUT=${SPIKE_OUT:-$PWD/spike-out}; mkdir -p "$OUT"; export SPIKE_OUT="$OUT"
rc=0
timeout 3000 python3 -I "$here/adr0031_amendment_spike.py" || rc=$?
kubectl get pods,svc,networkpolicy,mcpserver,mcpserverentry -A -o wide > "$OUT/objects.txt" 2>&1 || true
kubectl get networkpolicy -n mcp-tools -o yaml > "$OUT/networkpolicies-mcp-tools.yaml" 2>&1 || true
kubectl get networkpolicy -n spike-mcp-servers -o yaml > "$OUT/networkpolicies-servers.yaml" 2>&1 || true
kubectl get events -n spike-mcp-servers --sort-by=.lastTimestamp > "$OUT/events-servers-namespace.txt" 2>&1 || true
kubectl logs -n toolhive-system deploy/toolhive-operator --tail=3000 > "$OUT/log-operator.txt" 2>&1 || true
for d in tools tools-lookup tools-lookup-cm tools-lookup-workload; do kubectl logs -n mcp-tools "deploy/$d" --all-containers --tail=1500 > "$OUT/log-$d.txt" 2>&1 || true; done
[ -n "${GITHUB_STEP_SUMMARY:-}" ] && [ -f "$OUT/results-adr0031-amendment.md" ] && cat "$OUT/results-adr0031-amendment.md" >> "$GITHUB_STEP_SUMMARY"
exit "$rc"
