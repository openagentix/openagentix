#!/usr/bin/env bash
# The ONE place that names the versions of the agent runtime (sourced by up.sh, upgrade.sh, kagent-helm.sh and substrate-helm.sh).
# kagent and Agent Substrate are two products with two version lines: a kagent release is built against one Substrate release, and
# there is not always a Substrate release with the same number. kagent 1.1.1 is built against Substrate 1.1.0 (kagent go.mod at v1.1.1:
# go.ate.dev/substrate => github.com/kagent-dev/substrate v1.1.0). Move them together, and say so in the pull request.
# A value that is already set (KAGENT_VERSION, SUBSTRATE_VERSION) wins, for a test of another version.
: "${KAGENT_VERSION:=1.1.1}"
: "${SUBSTRATE_VERSION:=1.1.0}"
export KAGENT_OCI=oci://ghcr.io/kagent-dev/kagent/helm
export SUB_OCI=oci://ghcr.io/kagent-dev/substrate/helm
