#!/usr/bin/env bash
# Helm 3.x only (issue #388). Run it (exit 1 and a message on anything else) or source it and call helm_require_v3.
# Helm 4 is not supported: the runtime and Substrate steps pass a script to --post-renderer, and Helm 4 accepts only a plugin there.
# Used by install.sh (before it changes anything), by `make test-chart` and by charts/openagentix/tests/run.sh.
helm_require_v3() {
  local v maj
  if ! command -v helm >/dev/null 2>&1; then
    echo "ERROR: helm is not on PATH. Helm 3.x is required (https://helm.sh/docs/intro/install/)." >&2
    return 1
  fi
  v=$(helm version --short 2>/dev/null | head -n 1) || v=""
  maj=$(printf '%s\n' "$v" | sed -n 's/^v\{0,1\}\([0-9][0-9]*\)\..*/\1/p')
  if [ "$maj" != 3 ]; then
    echo "ERROR: Helm 3.x is required, found ${v:-an unreadable version} ($(command -v helm)). Helm 4 is not supported: the installer passes scripts to --post-renderer, and Helm 4 accepts only plugins there. Install Helm 3 and put it first on PATH, then run this again." >&2
    return 1
  fi
}
# run directly: check and exit; sourced: only define the function
[ "${BASH_SOURCE[0]}" != "$0" ] || helm_require_v3
