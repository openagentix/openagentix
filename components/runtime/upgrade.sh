#!/usr/bin/env bash
# Bring an EXISTING kagent + Agent Substrate install to the versions in versions.sh (issue #245). install.sh calls this when the Helm
# releases already exist; up.sh is for a new cluster. Without it an old controller kept running while the chart moved on to a newer
# agent runtime image, and a fix to a post-renderer (the init containers of issues #178 and #203) never reached an existing cluster.
#
# A release is applied again when
#   - it is missing, or (kagent: its CRDs release is applied again), or its chart version differs from the one pinned in versions.sh, or
#   - (kagent, Substrate API server) its Deployment lacks the init container that a post-renderer adds (same chart version, older script).
# Order, as upstream needs it: Substrate CRDs, the pod-certificate controller, the node agent (atelet), the Substrate release, then the
# kagent CRDs and the kagent release. Every step is the same command as in up.sh (helm-releases.sh, substrate-helm.sh, kagent-helm.sh),
# so values/*.yaml and the post-renderers are never dropped. Nothing is deleted. Data stays in PostgreSQL and the object store.
# Not restored by this script: extra kagent values that install.sh adds after it (telemetry, memory); install.sh checks those next
# and applies them again when they were dropped.
# SKIP_RUNTIME_UPGRADE=1 leaves the runtime as it is. Needs helm 3, kubectl, jq. KUBECTL names another kubectl.
set -euo pipefail
cd "$(dirname "$0")"
K=${KUBECTL:-kubectl}
# shellcheck source=versions.sh
. ./versions.sh
# shellcheck source=helm-releases.sh
. ./helm-releases.sh
log(){ printf '\n=== %s\n' "$*"; }

CHECK=0; [ "${1:-}" = --check ] && CHECK=1   # --check: say what differs and change nothing; exit 0 when nothing differs, 3 when something does

if [ "$CHECK" = 0 ] && [ "${SKIP_RUNTIME_UPGRADE:-0}" = 1 ]; then
  echo "SKIP_RUNTIME_UPGRADE=1: the kagent and Substrate releases stay as they are. The chart may then name an agent runtime image that the installed controller does not match (issue #245)."
  exit 0
fi

# One line per release, "<namespace>/<release> <chart>-<version>" (no associative array: macOS ships bash 3.2).
CHARTS=""
for ns in kagent ate-system podcertificate-controller-system; do
  CHARTS="$CHARTS$(helm list -n "$ns" -o json | jq -r --arg ns "$ns" '.[] | "\($ns)/\(.name) \(.chart)"')"$'\n'
done
drift(){ ! grep -qxF "$1/$2 $2-$3" <<<"$CHARTS"; }   # namespace release version
init_missing(){ # deployment namespace init-container-name
  ! "$K" -n "$2" get deployment "$1" -o 'jsonpath={.spec.template.spec.initContainers[*].name}' 2>/dev/null | tr ' ' '\n' | grep -qx "$3"; }

W_SCRDS=0 W_POD=0 W_ATE=0 W_SUB=0 W_KCRDS=0 W_KAG=0
drift ate-system substrate-crds "$SUBSTRATE_VERSION" && W_SCRDS=1
drift podcertificate-controller-system substrate-podcert "$SUBSTRATE_VERSION" && W_POD=1
drift ate-system substrate-atelet "$SUBSTRATE_VERSION" && W_ATE=1
{ drift ate-system substrate "$SUBSTRATE_VERSION" || init_missing ate-api-server ate-system wait-for-postgres; } && W_SUB=1
drift kagent kagent-crds "$KAGENT_VERSION" && W_KCRDS=1
{ [ "$W_KCRDS" = 1 ] || drift kagent kagent "$KAGENT_VERSION" || init_missing kagent-controller kagent wait-for-ate-api; } && W_KAG=1

have(){ local h; h=$(grep -F "$1/$2 " <<<"$CHARTS" | awk '{print $2}' | head -1); echo "${h:-missing}"; }   # the deployed chart of a release
show(){ [ "$1" = 0 ] || echo "  $3: $(have "$2" "$3") (wanted $3-$4)"; }   # flag namespace release version
if [ "$CHECK" = 1 ]; then
  if [ $((W_SCRDS + W_POD + W_ATE + W_SUB + W_KCRDS + W_KAG)) = 0 ]; then echo "kagent + Substrate: already at kagent $KAGENT_VERSION and Substrate $SUBSTRATE_VERSION"; exit 0; fi
  echo "kagent + Substrate: the install differs from kagent $KAGENT_VERSION and Substrate $SUBSTRATE_VERSION, or lacks a change of a post-renderer:"
  show "$W_SCRDS" ate-system substrate-crds "$SUBSTRATE_VERSION"; show "$W_POD" podcertificate-controller-system substrate-podcert "$SUBSTRATE_VERSION"
  show "$W_ATE" ate-system substrate-atelet "$SUBSTRATE_VERSION"; show "$W_SUB" ate-system substrate "$SUBSTRATE_VERSION"
  show "$W_KCRDS" kagent kagent-crds "$KAGENT_VERSION"; show "$W_KAG" kagent kagent "$KAGENT_VERSION"
  exit 3
fi
if [ $((W_SCRDS + W_POD + W_ATE + W_SUB + W_KCRDS + W_KAG)) = 0 ]; then
  echo "kagent + Substrate: already at kagent $KAGENT_VERSION and Substrate $SUBSTRATE_VERSION"
  exit 0
fi

# What an operator must know before the controller of a new kagent release starts (upgrade notes in CHANGELOG.md).
if [ "$W_KAG" = 1 ] || [ "$W_KCRDS" = 1 ]; then
  cat <<NOTE
-> upgrading the agent runtime to kagent $KAGENT_VERSION + Agent Substrate $SUBSTRATE_VERSION (components/runtime/upgrade.sh)
   - kagent runs new database migrations when its controller starts (kagent 1.1 adds four). They cannot be rolled back: going back to
     an older kagent after this step is not supported. Back up the kagent database first if you need a way back.
   - Substrate 1.1 moves the sandbox configuration from v7 to v9. A memory snapshot taken before the upgrade cannot be restored on
     the new version, so a suspended agent session starts without its in-memory state. Stored messages and long-term memory stay.
   - Runtimes of agents are rebuilt for the new image: agents are not Ready until their first snapshot is built again.
   - A runtime that wakes without work is now suspended after 300 s (kagent default, config.runtimeDefaults.idleTimeout).
NOTE
fi
[ "$W_SCRDS" = 0 ] || { log "substrate-crds $SUBSTRATE_VERSION"; rt_substrate_crds; }
[ "$W_POD" = 0 ]    || { log "substrate-podcert $SUBSTRATE_VERSION"; rt_substrate_podcert; }
if [ "$W_ATE" = 1 ]; then log "substrate-atelet $SUBSTRATE_VERSION"; rt_substrate_atelet; "$K" -n ate-system rollout status daemonset/atelet --timeout=5m; fi
[ "$W_SUB" = 0 ]    || { log "substrate $SUBSTRATE_VERSION"; bash substrate-helm.sh; }
[ "$W_KCRDS" = 0 ]  || { log "kagent-crds $KAGENT_VERSION"; rt_kagent_crds; }
[ "$W_KAG" = 0 ]    || { log "kagent $KAGENT_VERSION"; bash kagent-helm.sh; }
log "kagent + Substrate: upgraded"
