#!/usr/bin/env bash
# The ONE place that installs/upgrades the kagent Helm release (used by up.sh and by install.sh when memory needs a
# values change). Always passes values/kagent.yaml, so an upgrade never drops our values.
set -euo pipefail
cd "$(dirname "$0")"
K=${KUBECTL:-kubectl}
# shellcheck source=versions.sh
. ./versions.sh
VER=$KAGENT_VERSION
# KAGENT_EXTRA_VALUES: optional extra values files (space separated, applied after values/kagent.yaml); install.sh passes the
# telemetry settings derived from the chart's observability block. Without it the release carries only values/kagent.yaml.
EXTRA=(); for f in ${KAGENT_EXTRA_VALUES:-}; do EXTRA+=(-f "$f"); done
# The post-renderer makes the controller wait for the Substrate API before it starts (issue #178, see kagent-postrender.sh).
helm upgrade --install kagent oci://ghcr.io/kagent-dev/kagent/helm/kagent --version "$VER" -n kagent --timeout 12m -f values/kagent.yaml ${EXTRA[@]+"${EXTRA[@]}"} \
  --post-renderer ./kagent-postrender.sh
if ! $K rollout status deployment/kagent-controller -n kagent --timeout=300s; then
  # kagent 1.1 always serves a TLS port (8444) with a pod certificate from the Substrate signer servicedns.podcert.ate.dev. Without that signer,
  # or while no Service selects the controller pod, the pod waits for its certificate volume and never starts. Show what to look at.
  {
    echo "ERROR: kagent-controller did not become ready. Since kagent 1.1 it needs a serving certificate for port 8444 from the"
    echo "Substrate pod-certificate controller (release substrate-podcert, signer servicedns.podcert.ate.dev/identity). Pods and certificate requests:"
    $K get pods -n kagent -o wide || true
    $K get podcertificaterequests.certificates.k8s.io -A -o wide || true
    echo "A request that stays pending, or a pod stuck in ContainerCreating with a FailedMount event for controller-tls, means the signer did not issue it:"
    echo "check that substrate-podcert is Running and that Service kagent-controller selects the controller pod."
  } >&2
  exit 1
fi
