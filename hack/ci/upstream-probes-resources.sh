#!/usr/bin/env bash
# Lists every container of the Deployments, StatefulSets and DaemonSets of a cluster that has no probe or no resource requests (issue #211).
# The point is the workloads the installer brings but does not build (kagent, Agent Substrate, agentgateway, ToolHive, the cluster's own);
# our own chart is covered by the same read and passes. Read only: the one call is `kubectl get deploy,sts,ds -A -o json`.
#
#   hack/ci/upstream-probes-resources.sh [--context CTX] [--allowlist FILE] [--require-limits]   live: reads the current (or named) cluster
#   hack/ci/upstream-probes-resources.sh --file DUMP.json [--allowlist FILE]                     offline: reads a recorded dump (kubectl ... -o json)
#
# A container has a gap when it has none of livenessProbe, readinessProbe, startupProbe ("no probe"), or when it lacks a cpu or a memory request
# ("no requests"). With --require-limits a missing cpu or memory limit is a gap too ("no limits"); off by default.
# Init containers are not read. The allowlist (default hack/ci/upstream-probes-resources.allow) has one entry per line:
#   <namespace>/<workload name>/<container>  <reason>      (* matches any part; # starts a comment)
# Every entry needs a reason, and the reason is written up in the NOTES.md of the component. Exit 0: no gap outside the allowlist. Exit 1: a gap
# outside it. Exit 2: bad usage or a bad allowlist. An allowlist entry that matches nothing is printed (a cluster of another profile has fewer
# workloads) and does not fail.
set -euo pipefail
cd "$(dirname "$0")/../.."
KUBECTL=${KUBECTL:-kubectl}
FILE="" CTX="" ALLOW=hack/ci/upstream-probes-resources.allow LIMITS=0
while [ $# -gt 0 ]; do
  case "$1" in
    --file) FILE=$2; shift 2;;
    --context) CTX=$2; shift 2;;
    --allowlist) ALLOW=$2; shift 2;;
    --require-limits) LIMITS=1; shift;;
    -h|--help) sed -n '2,15p' "$0"; exit 0;;
    *) echo "unknown argument: $1" >&2; exit 2;;
  esac
done
[ -f "$ALLOW" ] || { echo "allowlist $ALLOW not found" >&2; exit 2; }

PAT=() REASON=() HIT=()
while IFS= read -r line || [ -n "$line" ]; do
  line=${line%%#*}; [ -n "${line//[[:space:]]/}" ] || continue
  key=${line%%[[:space:]]*}; why=${line#"$key"}; why=${why#"${why%%[![:space:]]*}"}
  case "$key" in */*/*) ;; *) echo "allowlist: '$key' is not namespace/workload/container" >&2; exit 2;; esac
  [ -n "$why" ] || { echo "allowlist: '$key' has no reason" >&2; exit 2; }
  PAT+=("$key"); REASON+=("$why"); HIT+=(0)
done < "$ALLOW"

if [ -n "$FILE" ]; then DUMP=$(cat "$FILE")
elif [ -n "$CTX" ]; then DUMP=$("$KUBECTL" --context "$CTX" get deploy,sts,ds -A -o json)
else DUMP=$("$KUBECTL" get deploy,sts,ds -A -o json); fi

GAPS=$(jq -r --argjson lim "$LIMITS" '
  .items[] | . as $w | $w.spec.template.spec.containers[]
  | . as $c
  | [ (if ($c.livenessProbe or $c.readinessProbe or $c.startupProbe) then empty else "no probe" end),
      (if (($c.resources.requests.cpu // "") != "" and ($c.resources.requests.memory // "") != "") then empty else "no requests" end),
      (if $lim == 1 and (($c.resources.limits.cpu // "") == "" or ($c.resources.limits.memory // "") == "") then "no limits" else empty end) ]
  | select(length > 0)
  | "\($w.metadata.namespace)/\($w.kind)/\($w.metadata.name)/\($c.name): \(join(", "))"' <<<"$DUMP")

BAD=0 N=0 ALLOWED=0
while IFS= read -r g; do
  [ -n "$g" ] || continue
  N=$((N+1))
  id=${g%%:*}; ns=${id%%/*}; rest=${id#*/}; rest=${rest#*/}; name=${rest%%/*}; ctr=${rest#*/}
  found=-1
  for i in "${!PAT[@]}"; do
    # shellcheck disable=SC2254
    case "$ns/$name/$ctr" in ${PAT[$i]}) found=$i; HIT[i]=1; break;; esac
  done
  if [ "$found" -ge 0 ]; then ALLOWED=$((ALLOWED+1)); echo "allowed: $g  [${REASON[$found]}]"
  else BAD=$((BAD+1)); echo "$g"; fi
done <<<"$GAPS"
for i in "${!PAT[@]}"; do [ "${HIT[$i]}" = 1 ] || echo "stale allowlist entry: ${PAT[$i]} (no gap found for it)"; done
echo "containers with a gap: $N, allowed: $ALLOWED, not allowed: $BAD"
[ "$BAD" -eq 0 ]
