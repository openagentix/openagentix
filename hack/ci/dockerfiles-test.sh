#!/usr/bin/env bash
# Tests for the Dockerfiles that build the release images (ADR 0018 Amendment 2: linux/amd64 and linux/arm64 from one amd64
# runner, no emulation). Offline: only reads the files. It checks that
#   - hack/ci/dockerfiles.sh still finds every Dockerfile with a Go build stage (the stage line has --platform=$BUILDPLATFORM),
#   - each Go build stage runs on the build platform and cross-compiles with GOOS/GOARCH from the target,
#   - no build stage hard codes an architecture, and no final stage RUNs a command (that would need emulation),
#   - every base image is pinned by digest.
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }

list=$(hack/ci/dockerfiles.sh)
t "dockerfiles.sh finds the 8 released images, 3 samples and the Python sample" "$(printf '%s\n' "$list" | wc -l | tr -d ' ')" 12
for d in $list; do
  f=$d/Dockerfile
  if ! grep -Eq '^FROM.*golang' "$f"; then continue; fi   # the Python sample is not a Go image
  t "$d: Go stage runs on the build platform" "$(grep -cE '^FROM --platform=\$BUILDPLATFORM golang:[^ ]+@sha256:[0-9a-f]{64} AS build$' "$f")" 1
  t "$d: GOOS and GOARCH come from the target" "$(grep -c 'GOOS=\$TARGETOS GOARCH=\$TARGETARCH go build' "$f")" 1
  t "$d: TARGETOS and TARGETARCH are declared in the stage" "$(grep -c '^ARG TARGETOS TARGETARCH$' "$f")" 1
  t "$d: no architecture hard coded" "$(grep -cE 'GOARCH=(amd64|arm64)|GOOS=linux' "$f")" 0
  # the last stage must not RUN anything: it would be emulated for the other platform
  t "$d: the final stage has no RUN" "$(awk '/^FROM /{c=0} /^RUN /{c++} END{print c+0}' "$f")" 0
done
# the console web app is built once on the build platform: its output is the same for both targets
t "console: web stage on the build platform" "$(grep -cE '^FROM --platform=\$BUILDPLATFORM node:26@sha256:[0-9a-f]{64} AS web$' services/console/Dockerfile)" 1
# every FROM is pinned by digest (the Python sample takes its image from an ARG that is pinned)
bad=$(for d in $list; do grep -hE '^FROM ' "$d/Dockerfile" | grep -v '@sha256:' | grep -v '\${PYTHON_IMAGE}'; done)
t "every base image is pinned by digest" "$bad" ""
if [ "$F" = 0 ]; then echo "dockerfiles tests passed"; else echo "dockerfiles tests FAILED"; exit 1; fi
