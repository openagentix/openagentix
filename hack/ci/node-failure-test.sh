#!/usr/bin/env bash
# Recovery after a node failure (issue #204). Run it against a kind cluster with a control plane and TWO workers
# (hack/kind-config-drain.yaml) that already has the quick start installed and answers the smoke test:
#   kind create cluster --name oa-nodefail --config hack/kind-config-drain.yaml
#   CLUSTER=oa-nodefail PROFILE=quickstart NODE_SETTINGS=daemonset ./install.sh && CLUSTER=oa-nodefail hack/ci/node-failure-test.sh
# It installs nothing. It STOPS the container of one worker node (`docker stop`), so never point it at a cluster you use. CLUSTER is the
# kind cluster name; the node containers are <CLUSTER>-worker and <CLUSTER>-worker2. The name `openagentix` is refused. In CI it runs on a
# throwaway runner (.github/workflows/recovery.yml, job node-failure).
#
# What it does:
#   1. the smoke test before (exit 2 when it fails), and a note of where every platform pod runs. "Platform pod" means a pod that is not
#      finished, not owned by a DaemonSet, and not in NODEFAIL_NS_EXCLUDE (kube-system, local-path-storage and similar).
#   2. `docker stop` of the worker that runs the most platform pods (NODEFAIL_NODE names another one)
#   3. wait until the node is NotReady (the node controller needs about 40 s)
#   4. wait for the pods to move. NOTE THE DELAY: the API server gives every pod a toleration for node.kubernetes.io/unreachable with
#      tolerationSeconds=300, so pods are evicted about 300 s after the node is NotReady. The test does not shorten that (a shorter
#      delay would hide what a user sees). The default budget of 900 s is sized for it. The wait ends when every workload has a Ready pod
#      on another node, or NODEFAIL_SETTLE seconds (default 120) after every pod of the lost node was deleted, or at the budget.
#   5. the smoke test again, until it passes or the budget is over
#   6. the report: what recovered (workload, new node), what did not (workload, state, node, volumes), and the times
#   7. unless NODEFAIL_RETURN_BUDGET is 0: `docker start` of the node, and the time until the node is Ready and the workloads that did not
#      move are Ready again. This part only reports; it never changes the exit code.
# A workload is the owner of a pod (the Deployment for a ReplicaSet, the StatefulSet, the Job) or, for a pod without an owner, the pod itself.
#
# What counts as a PASS today (single replicas, local-path volumes that do not move between nodes). Exit 0 only when ALL hold:
#   - the node became NotReady within the budget,
#   - the smoke test passes again within NODEFAIL_BUDGET seconds (default 900) of the stop. ONE exception: when it does not pass at all, and a
#     workload that stayed down is allowlisted with the word `smoke` (a database whose local volume cannot move: which node holds it changes
#     from run to run), the run still passes. The summary then says `PASS (smoke test excused by <workload>...)`. Without that, the result
#     of a run would depend on where the scheduler put PostgreSQL. A smoke test that passes after the budget is never excused.
#   - every workload that did not move is named in hack/ci/node-failure-allow.txt, each line with an issue number (an entry without
#     one is ignored), and there are at most NODEFAIL_STRANDED_MAX (default 8) of them, allowlisted or not.
# Exit 1 otherwise. Exit 2: the test could not start (the guard refused, the smoke test fails before, no worker, docker stop failed).
# With two replicas (#199) the allowlist should shrink; do not add an entry to hide a new finding. The result goes to NODEFAIL_SUMMARY
# (markdown; the workflow appends it to the job summary). Needs kubectl, jq, docker. Offline test: hack/ci/node-failure-test-test.sh.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
K=${KUBECTL:-kubectl}; DOCKER=${DOCKER:-docker}
# the one guard of the live CI scripts (issue #212): kind or k3d only, a CI run or the named context, never kind-openagentix by hand
. hack/ci/lib/require-ci-context.sh
KUBECTL=$K; export KUBECTL
require_ci_context node-failure-test NODEFAIL_CI_CONTEXT
CLUSTER=${CLUSTER:-oa-nodefail}
BUDGET=${NODEFAIL_BUDGET:-900}; POLL=${NODEFAIL_POLL:-10}; SETTLE=${NODEFAIL_SETTLE:-120}
RETURN_BUDGET=${NODEFAIL_RETURN_BUDGET:-600}; STRANDED_MAX=${NODEFAIL_STRANDED_MAX:-8}
EXCL=${NODEFAIL_NS_EXCLUDE:-'^(kube-system|kube-public|kube-node-lease|local-path-storage)$'}
SMOKE=${NODEFAIL_SMOKE_CMD:-hack/ci/smoke.sh}
ALLOW=${NODEFAIL_ALLOW:-hack/ci/node-failure-allow.txt}
OUT=${NODEFAIL_SUMMARY:-/dev/stdout}
SLEEP=${NODEFAIL_SLEEP:-sleep}; NOWCMD=${NODEFAIL_NOW_CMD:-date +%s}
now(){ $NOWCMD; }
log(){ printf '[node-failure %s] %s\n' "$(now)" "$*" >&2; }
fails=()

if [ "$CLUSTER" = openagentix ]; then
  echo "refusing to stop a node of the cluster 'openagentix'. Set CLUSTER to a throwaway cluster (CI uses oa-nodefail)." >&2
  exit 2
fi

# The allowlist: "<namespace>/<workload name prefix> [smoke]  # #<issue>". An entry without an issue number is ignored. The word smoke says that
# the workload (a database with a local volume) may keep the smoke test from passing while its node is lost; see allowed_smoke.
allowed(){
  [ -f "$ALLOW" ] || return 1
  local p rest
  while read -r p rest; do
    case "$p" in ''|'#'*) continue;; esac
    case "$rest" in *'#'[0-9]*) ;; *) continue;; esac
    case "$1" in "$p"*) return 0;; esac
  done < "$ALLOW"
  return 1
}

allowed_smoke(){ # allowed_smoke <ns/name>: an entry with the word smoke and an issue number
  [ -f "$ALLOW" ] || return 1
  local p rest
  while read -r p rest; do
    case "$p" in ''|'#'*) continue;; esac
    case "$rest" in *'#'[0-9]*) ;; *) continue;; esac
    case "$rest" in smoke*) ;; *) continue;; esac
    case "$1" in "$p"*) return 0;; esac
  done < "$ALLOW"
  return 1
}

# jq helpers. live: platform pods. key: the workload of a pod.
DEFS='def live: .items[] | select(.status.phase!="Succeeded" and .status.phase!="Failed") | select(.metadata.namespace|test($re)|not) | select((.metadata.ownerReferences//[])|all(.kind!="DaemonSet"));
def own: (.metadata.ownerReferences//[])[0];
def key: .metadata.namespace + "/" + (if own==null then .metadata.name elif own.kind=="ReplicaSet" then (own.name|sub("-[a-z0-9]+$";"")) else own.name end);
def ready: any(.status.conditions[]?; .type=="Ready" and .status=="True");'
pj(){ local f=${*: -1}; jq -r --arg re "$EXCL" --arg v "${VICTIM:-}" "${@:1:$#-1}" "$DEFS $f"; }   # pj [--arg k v] '<filter>' < pods.json
get_pods(){ $K get pods -A -o json 2>/dev/null; }
get_nodes(){ $K get nodes -o json 2>/dev/null; }
node_ready(){ jq -r --arg n "$1" '[.items[]|select(.metadata.name==$n)|.status.conditions[]?|select(.type=="Ready")|.status]|first // "Unknown"'; }
secs(){ if [ -n "$2" ]; then echo "$(( $2 - $1 )) s"; else echo "not reached"; fi; }

# ---------------------------------------------------------------- before
log "smoke test before the stop"
$SMOKE >&2 || { echo "the smoke test fails before the node is stopped: nothing to measure" >&2; exit 2; }
NODES=$(get_nodes); BASE=$(get_pods)
[ -n "$NODES" ] && [ -n "$BASE" ] || { echo "cannot list nodes or pods" >&2; exit 2; }
WORKERS=$(jq -r '.items[]|select(.metadata.labels|has("node-role.kubernetes.io/control-plane")|not)|.metadata.name' <<<"$NODES")
[ "$(grep -c . <<<"$WORKERS")" -ge 2 ] || { echo "the cluster needs at least two worker nodes, found: $(tr '\n' ' ' <<<"$WORKERS")" >&2; exit 2; }
VICTIM=${NODEFAIL_NODE:-}
if [ -z "$VICTIM" ]; then
  while read -r _ n; do
    grep -qx "$n" <<<"$WORKERS" && { VICTIM=$n; break; }
  done < <(pj '[live | .spec.nodeName // empty] | group_by(.) | map("\(length) \(.[0])") | sort_by(split(" ")[0]|tonumber) | reverse | .[]' <<<"$BASE")
fi
[ -n "$VICTIM" ] || { echo "no worker runs a platform pod" >&2; exit 2; }
BASE_KEYS=$(pj '[live | select(.spec.nodeName==$v) | key] | unique | .[]' <<<"$BASE")
log "platform pods per node before the stop:"
pj '[live | .spec.nodeName // "(none)"] | group_by(.) | .[] | "  \(.[0]) \(length)"' <<<"$BASE" >&2
log "workloads on $VICTIM: $(tr '\n' ' ' <<<"$BASE_KEYS")"
[ -n "$BASE_KEYS" ] || { echo "no platform pod runs on $VICTIM" >&2; exit 2; }

# ---------------------------------------------------------------- stop
T0=$(now); DEADLINE=$((T0 + BUDGET))
log "docker stop $VICTIM"
$DOCKER stop "$VICTIM" >/dev/null || { echo "docker stop $VICTIM failed" >&2; exit 2; }

NR_AT=""
while :; do
  [ "$(get_nodes | node_ready "$VICTIM")" != True ] && { NR_AT=$(now); break; }
  [ "$(now)" -ge "$DEADLINE" ] && break
  $SLEEP "$POLL"
done
[ -n "$NR_AT" ] || fails+=("node $VICTIM did not become NotReady within ${BUDGET}s")

# ---------------------------------------------------------------- the pods move (or not)
EVICT_AT=""; RESCHED_AT=""; P=""
if [ -n "$NR_AT" ]; then
  log "node $VICTIM is NotReady after $((NR_AT - T0)) s; pods are evicted after tolerationSeconds=300"
  while :; do
    P=$(get_pods)
    if [ -n "$P" ]; then
      REC=$(pj '[live | select((.metadata.deletionTimestamp==null) and (.spec.nodeName!=$v) and ready) | key] | unique | .[]' <<<"$P")
      MISSING=$(comm -23 <(sort <<<"$BASE_KEYS") <(sort <<<"$REC"))
      LEFT_ON=$(pj '[live | select(.spec.nodeName==$v and .metadata.deletionTimestamp==null)] | length' <<<"$P")
      [ -z "$EVICT_AT" ] && [ "$LEFT_ON" = 0 ] && EVICT_AT=$(now) && log "every pod of $VICTIM is deleted"
      if [ -z "$MISSING" ]; then RESCHED_AT=$(now); break; fi
      if [ -n "$EVICT_AT" ] && [ "$(now)" -ge $((EVICT_AT + SETTLE)) ]; then break; fi
    fi
    [ "$(now)" -ge "$DEADLINE" ] && break
    $SLEEP "$POLL"
  done
fi

# ---------------------------------------------------------------- smoke
SMOKE_AT=""; SMOKE_TRIES=0; SMOKE_MSG=""; EXCUSED_BY=""
if [ -n "$NR_AT" ]; then
  while :; do
    SMOKE_TRIES=$((SMOKE_TRIES+1))
    if $SMOKE >&2; then SMOKE_AT=$(now); break; fi
    [ "$(now)" -ge "$DEADLINE" ] && break
    $SLEEP "$POLL"
  done
  if [ -z "$SMOKE_AT" ]; then SMOKE_MSG="the smoke test did not pass within ${BUDGET}s of the stop"
  elif [ $((SMOKE_AT - T0)) -gt "$BUDGET" ]; then fails+=("recovery took $((SMOKE_AT - T0))s, budget ${BUDGET}s"); fi
fi

# ---------------------------------------------------------------- what recovered, what did not
P=$(get_pods); [ -z "$P" ] || [ -z "$NR_AT" ] || true
REC_ROWS=""; STRANDED_ROWS=""; WAIT_ROWS=""; STRANDED=(); WAITING=(); SMOKE_STUCK=""
if [ -n "$NR_AT" ] && [ -n "$P" ]; then
  REC=$(pj '[live | select((.metadata.deletionTimestamp==null) and (.spec.nodeName!=$v) and ready) | key] | unique | .[]' <<<"$P")
  while read -r k; do
    [ -n "$k" ] || continue
    if grep -qx "$k" <<<"$REC"; then
      NEWNODE=$(pj --arg k "$k" '[live | select(key==$k and (.metadata.deletionTimestamp==null) and (.spec.nodeName!=$v) and ready) | .spec.nodeName] | first' <<<"$P")
      REC_ROWS+=$(printf '%-44s now on %s' "$k" "$NEWNODE")$'\n'
    else
      STRANDED+=("$k")
      # waiting: a pod of the workload exists on another node but is not Ready (it waits for something that cannot move, a database)
      WAITNODE=$(pj --arg k "$k" '[live | select(key==$k and (.metadata.deletionTimestamp==null) and (.spec.nodeName!=$v) and (ready|not)) | .spec.nodeName // "no node"] | first // empty' <<<"$P")
      if [ -n "$WAITNODE" ]; then
        # A tool server made by ToolHive is a Deployment (the proxy) and a StatefulSet of the same name (issue #307): the StatefulSet pod stays
        # Terminating on the lost node, so the proxy on the other node waits for it. When the allowlist marks the name smoke, it explains itself.
        if allowed_smoke "$k"; then
          [ -n "$SMOKE_STUCK" ] || SMOKE_STUCK=$k
          WAIT_ROWS+=$(printf '%-44s Not Ready on %s  (allowlisted)' "$k" "$WAITNODE")$'\n'
          continue
        fi
        WAITING+=("$k")
        WAIT_ROWS+=$(printf '%-44s Not Ready on %s' "$k" "$WAITNODE")$'\n'
        continue
      fi
      DETAIL=$(pj --arg k "$k" '[live | select(key==$k)] | (map(select(.metadata.deletionTimestamp!=null))|length>0) as $term | .[0] | "\(if $term then "Terminating" elif .status.phase=="Pending" then "Pending" else "\(.status.phase) not Ready" end) on \(.spec.nodeName // "no node"); volumes: \([.spec.volumes[]?|.persistentVolumeClaim.claimName // empty]|join(",")|if .=="" then "none" else . end)"' <<<"$P")
      NOTE=""; allowed "$k" && NOTE="  (allowlisted)"
      STRANDED_ROWS+=$(printf '%-44s %s%s' "$k" "$DETAIL" "$NOTE")$'\n'
      allowed "$k" || fails+=("did not recover and is not allowlisted: $k")
      [ -n "$SMOKE_STUCK" ] || ! allowed_smoke "$k" || SMOKE_STUCK=$k
    fi
  done <<<"$BASE_KEYS"
  # a workload that waits is explained only by a stuck workload that the allowlist marks smoke (a database with a local volume)
  for k in ${WAITING[@]+"${WAITING[@]}"}; do
    [ -n "$SMOKE_STUCK" ] || fails+=("$k is not Ready on the other node and no allowlisted workload that cannot move (marked smoke) explains it")
  done
  [ ${#STRANDED[@]} -le "$STRANDED_MAX" ] || fails+=("${#STRANDED[@]} workloads did not recover, more than the cap of $STRANDED_MAX")
fi

# A smoke test that did not pass is excused only by a stranded workload that the allowlist marks smoke, with an issue number
EXCUSED_BY=$SMOKE_STUCK
if [ -n "$SMOKE_MSG" ]; then
  if [ -n "$EXCUSED_BY" ]; then log "$SMOKE_MSG (excused by $EXCUSED_BY)"; else fails+=("$SMOKE_MSG"); fi
fi

# ---------------------------------------------------------------- the node comes back (report only)
RET_AT=""; T1=""
if [ -n "$NR_AT" ] && [ "$RETURN_BUDGET" -gt 0 ]; then
  T1=$(now)
  log "docker start $VICTIM"
  $DOCKER start "$VICTIM" >/dev/null || log "docker start $VICTIM failed"
  while :; do
    PP=$(get_pods)
    if [ "$(get_nodes | node_ready "$VICTIM")" = True ] && [ -n "$PP" ]; then
      ALLREADY=$(pj '[live | select(.metadata.deletionTimestamp==null and ready) | key] | unique | .[]' <<<"$PP")
      NOTBACK=$(comm -23 <(sort <<<"$BASE_KEYS") <(sort <<<"$ALLREADY"))
      [ -z "$NOTBACK" ] && { RET_AT=$(now); break; }
    fi
    [ "$(now)" -ge $((T1 + RETURN_BUDGET)) ] && break
    $SLEEP "$POLL"
  done
fi

{
  echo "## Recovery after a node failure (docker stop $VICTIM, cluster $CLUSTER)"
  echo
  echo "Single replicas and local-path volumes (kind). Pods are evicted tolerationSeconds=300 after the node is NotReady; the test does not shorten that, so the times below include it."
  echo
  echo "| Measure | Value |"
  echo "|---|---|"
  echo "| budget | ${BUDGET} s |"
  echo "| node NotReady | $(secs "$T0" "$NR_AT") |"
  echo "| every pod of the lost node deleted (evicted) | $(secs "$T0" "$EVICT_AT") |"
  echo "| every workload Ready on another node | $(secs "$T0" "$RESCHED_AT") |"
  echo "| smoke test passes again | $(secs "$T0" "$SMOKE_AT") (attempts: $SMOKE_TRIES, passed: $([ -n "$SMOKE_AT" ] && echo yes || echo no)) |"
  echo "| workloads moved / did not move | $(grep -c . <<<"$REC_ROWS") / ${#STRANDED[@]} (of those, $(( ${#WAITING[@]} )) moved but wait) |"
  if [ -n "$T1" ]; then echo "| node Ready and every workload Ready again, after the node is started | $(secs "$T1" "$RET_AT") (budget ${RETURN_BUDGET} s) |"; fi
  RESULT=FAIL
  if [ ${#fails[@]} -eq 0 ]; then RESULT=PASS; [ -z "$SMOKE_MSG" ] || RESULT="PASS (smoke test excused by $EXCUSED_BY, which stays down on its local volume)"; fi
  echo "| result | $RESULT |"
  echo
  echo "### Recovered (a Ready pod on another node)"
  echo '```'; printf '%s' "${REC_ROWS:-none
}"; echo '```'
  echo
  echo "### Did not recover (stuck on the lost node or on its volume)"
  echo '```'; printf '%s' "${STRANDED_ROWS:-none
}"; echo '```'
  echo
  echo "### Moved but not Ready (waits for a workload that cannot move)"
  echo '```'; printf '%s' "${WAIT_ROWS:-none
}"; echo '```'
  if [ ${#fails[@]} -gt 0 ]; then echo; echo "### Why it failed"; printf -- '- %s\n' "${fails[@]}"; fi
} > "$OUT"
[ "$OUT" = /dev/stdout ] || cat "$OUT"

if [ ${#fails[@]} -gt 0 ]; then printf 'FAIL: %s\n' "${fails[@]}" >&2; exit 1; fi
if [ -n "$SMOKE_MSG" ]; then echo "PASS (excused): $SMOKE_MSG; excused by $EXCUSED_BY; ${#STRANDED[@]} workload(s) did not move" >&2
else echo "PASS: smoke test passed again $((SMOKE_AT - T0))s after the stop (budget ${BUDGET}s); ${#STRANDED[@]} workload(s) did not move" >&2; fi
