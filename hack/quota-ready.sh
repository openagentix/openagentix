#!/usr/bin/env bash
# Wait until the ResourceQuota on AgentDefinitions reports a status for the counted resource (issue #210).
# Until then the API server refuses every AgentDefinition with "status unknown for quota": the Kubernetes quota controller learns a new CRD
# only at its next discovery pass and then backs off. The only write is a nudge (the limit up by one and back: the quota controller
# syncs again at once on a spec change). No state is kept: the answer is read from the quota object on every poll.
# Env: KUBECTL (default kubectl), NS (default kagent), QUOTA_WAIT seconds (default 300), QUOTA_POLL seconds (default 3),
#      QUOTA_NUDGE_EVERY polls (default 10).
# Exit 0: the quota has its count, or there is no such quota (the control plane is off: nothing to wait for).
# Exit 1: no status within QUOTA_WAIT (a clear message, never a silent pass). Exit 2: bad settings.
set -uo pipefail
K=${KUBECTL:-kubectl}
NS=${NS:-kagent}
Q=openagentix-agentdefinitions
KEY=count/agentdefinitions.openagentix.io
WAIT=${QUOTA_WAIT:-300}; POLL=${QUOTA_POLL:-3}; EVERY=${QUOTA_NUDGE_EVERY:-10}
for v in "$WAIT" "$POLL" "$EVERY"; do [[ $v =~ ^[0-9]+$ ]] || { echo "ERROR: QUOTA_WAIT, QUOTA_POLL and QUOTA_NUDGE_EVERY must be whole numbers" >&2; exit 2; }; done
[ "$EVERY" -gt 0 ] || EVERY=10

if [ "$POLL" -gt 0 ]; then tries=$(( WAIT / POLL )); else tries=$WAIT; fi; [ "$tries" -ge 1 ] || tries=1
for i in $(seq 1 "$tries"); do
  if out=$($K get resourcequota "$Q" -n "$NS" -o json 2>"${TMPDIR:-/tmp}/quota-ready.$$.err"); then
    if jq -e --arg k "$KEY" '((.status.hard[$k] // "") != "") and ((.status.used[$k] // "") != "")' >/dev/null 2>&1 <<<"$out"; then
      rm -f "${TMPDIR:-/tmp}/quota-ready.$$.err"
      echo "quota: $Q in $NS reports its count ($(jq -r --arg k "$KEY" '.status.used[$k] + " of " + .status.hard[$k]' <<<"$out"))"; exit 0
    fi
    if [ $((i % EVERY)) = 0 ]; then
      hard=$(jq -r --arg k "$KEY" '.spec.hard[$k] // empty' <<<"$out")
      if [[ $hard =~ ^[0-9]+$ ]]; then
        for v in $((hard + 1)) "$hard"; do
          $K patch resourcequota "$Q" -n "$NS" --type merge -p "{\"spec\":{\"hard\":{\"$KEY\":\"$v\"}}}" >/dev/null 2>&1 || true
        done
      fi
    fi
  elif /usr/bin/grep -qi "notfound\|not found" "${TMPDIR:-/tmp}/quota-ready.$$.err"; then
    rm -f "${TMPDIR:-/tmp}/quota-ready.$$.err"
    echo "quota: no ResourceQuota $Q in $NS (the control plane is off), nothing to wait for"; exit 0
  fi
  sleep "$POLL"
done
rm -f "${TMPDIR:-/tmp}/quota-ready.$$.err"
echo "ERROR: the ResourceQuota $Q in $NS has no status for $KEY after ${WAIT}s. Until it has, the API server refuses every AgentDefinition with \"status unknown for quota\". Check: kubectl describe resourcequota $Q -n $NS (docs/diary/guide/quick-start.md)." >&2
exit 1
