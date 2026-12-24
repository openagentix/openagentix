#!/usr/bin/env bash
# Helm post-renderer for the kagent release (kagent-helm.sh passes it on every install and upgrade). Issue #178.
#
# kagent (1.0.1; the 1.1.1 source has the same constant) dials the Substrate API (api.ate-system.svc:443) once at start-up with a fixed 10 s deadline (substrate.Dial in
# go/core/internal/substrate/client.go; app.go sets no DialTimeout and the controller config has no field for it) and exits when
# the API does not answer. After a node restart the Substrate API is often not serving for one to three minutes (its pod waits for
# a pod certificate), so the controller exited and crash-looped, and the back-off added about 100 s to the recovery.
# The kagent chart has no value for init containers, so this adds one to the kagent-controller Deployment: it waits until the
# API Service has a ready endpoint (a TCP connect succeeds), then the controller starts and its 10 s dial succeeds.
# It also waits for the identity provider (issue #203): at start the controller fetches https://idp.ate-system.svc/.well-known/openid-configuration
# (the Actor JWT discovery) with a fixed 10 s client timeout and exits when that does not answer in time; after a node restart the identity provider
# pods are often late (they wait for a pod certificate), and the second controller restart made the recovery test fail. The probe is a plain GET of that
# public discovery document; it does not verify the certificate (the init image has no CA for the cluster's identity provider, and busybox wget does not
# verify anyway), so it only proves that the server answers in time. The controller itself still verifies the certificate against its trust bundle.
# It also labels the RemoteMCPServer kagent-api (the controller's own tool server, http://kagent-controller:8083/mcp) with kagent.dev/discovery=disabled
# (ADR 0006 Amendment 6): the controller runs in trusted-proxy mode and cannot send an identity token to itself, so it could not list that server's tools.
# The object stays Accepted; agents that use it list the tools at run time with their own token.
# It changes nothing else. It fails when the Deployment or the tool server is not in the render, so a renamed object cannot drop the wait or the label silently.
# Reads the rendered manifests on standard input, writes them to standard output. Needs kubectl (kustomize is built in).
set -euo pipefail
K=${KUBECTL:-kubectl}
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
cat > "$T/rendered.yaml"
# The image is the one the install already pulls for the Substrate PostgreSQL (manifests/substrate-postgres), so nothing new is
# pulled; its busybox nc has -z and -w. The deadline is a little longer than the recovery budget; after it the init container exits
# 1, so the pod shows Init:Error and restarts instead of hanging without a sign. Backticks, not $(...): Kubernetes expands $(NAME).
cat > "$T/wait-for-ate-api.yaml" <<'EOF'
apiVersion: apps/v1
kind: Deployment
metadata:
  name: kagent-controller
spec:
  template:
    spec:
      initContainers:
        - name: wait-for-ate-api
          image: postgres:18-alpine@sha256:9a8afca54e7861fd90fab5fdf4c42477a6b1cb7d293595148e674e0a3181de15
          command:
            - /bin/sh
            - -c
            - >-
              end=$((`date +%s` + 660));
              until nc -z -w 2 api.ate-system.svc 443; do
              if [ `date +%s` -ge $end ]; then echo "Substrate API api.ate-system.svc:443 not reachable after 660 s" >&2; exit 1; fi;
              sleep 2; done;
              echo "Substrate API api.ate-system.svc:443 is reachable";
              until wget -q -T 5 -O /dev/null --no-check-certificate https://idp.ate-system.svc/.well-known/openid-configuration; do
              if [ `date +%s` -ge $end ]; then echo "identity provider discovery https://idp.ate-system.svc/.well-known/openid-configuration not answering after 660 s" >&2; exit 1; fi;
              sleep 2; done;
              echo "identity provider discovery https://idp.ate-system.svc/.well-known/openid-configuration answers"
          securityContext:
            runAsNonRoot: true
            runAsUser: 65532
            runAsGroup: 65532
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: {drop: [ALL]}
          resources:
            requests: {cpu: 5m, memory: 8Mi}
            limits: {cpu: 50m, memory: 32Mi}
EOF
cat > "$T/no-discovery.yaml" <<'EOF'
apiVersion: kagent.dev/v1alpha3
kind: RemoteMCPServer
metadata:
  name: kagent-api
  labels:
    kagent.dev/discovery: disabled
EOF
cat > "$T/kustomization.yaml" <<'EOF'
resources: [rendered.yaml]
patches:
  - path: wait-for-ate-api.yaml
    target: {group: apps, version: v1, kind: Deployment, name: kagent-controller}
  - path: no-discovery.yaml
    target: {kind: RemoteMCPServer, name: kagent-api}
EOF
OUT=$($K kustomize "$T")
grep -q 'name: wait-for-ate-api' <<<"$OUT" || { echo "kagent-postrender: Deployment kagent-controller is not in the kagent render; the wait for the Substrate API was not added" >&2; exit 1; }
grep -q 'kagent.dev/discovery: disabled' <<<"$OUT" || { echo "kagent-postrender: RemoteMCPServer kagent-api is not in the kagent render; the controller's discovery of its own tool server was not switched off" >&2; exit 1; }
printf '%s\n' "$OUT"
