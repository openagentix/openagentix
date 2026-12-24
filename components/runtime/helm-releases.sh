#!/usr/bin/env bash
# The Helm commands of the runtime releases that are not in kagent-helm.sh or substrate-helm.sh. up.sh (a new cluster) and upgrade.sh
# (an existing one) both call these, so the flags are written once. Needs versions.sh sourced first, and the current directory
# components/runtime (values/ is a relative path). Each function installs or upgrades one release and waits for it.
rt_kagent_crds()      { helm upgrade --install kagent-crds "$KAGENT_OCI/kagent-crds" --version "$KAGENT_VERSION" -n kagent --create-namespace --wait; }
rt_substrate_crds()   { helm upgrade --install substrate-crds "$SUB_OCI/substrate-crds" --version "$SUBSTRATE_VERSION" -n ate-system --create-namespace --wait; }
rt_substrate_podcert(){ helm upgrade --install substrate-podcert "$SUB_OCI/substrate-podcert" --version "$SUBSTRATE_VERSION" -n podcertificate-controller-system --create-namespace --wait --timeout 5m; }
rt_substrate_atelet() { helm upgrade --install substrate-atelet "$SUB_OCI/substrate-atelet" --version "$SUBSTRATE_VERSION" -n ate-system --wait --timeout 10m -f values/substrate-atelet.yaml; }
