#!/usr/bin/env bash
# kubectl-ate at the pinned Substrate version (SUBSTRATE_VERSION, versions.sh), sourced by up.sh. It makes the CA and JWT pools. An older one cannot
# create the P-384 pools of Substrate 1.1.0 ("unknown key type ECDSAP384"), so the one on the PATH is used only when its version is the pinned one.
# Otherwise the pinned release is downloaded (with its SHA-256 file, checked) into the install's own tool directory and put first on the PATH for this run.
# The binary on the PATH is never replaced. Version check: `kubectl-ate --version` (cobra's flag: it contacts no cluster, so it cannot touch the current context).
#   KUBECTL_ATE_DIR   the tool directory (default $HOME/.local/share/openagentix/kubectl-ate); the copy is <dir>/v<version>/kubectl-ate

# ate_cli_version <binary>: prints the version without the leading v ("1.1.0"), or nothing when the binary does not say one.
ate_cli_version() {
  # Only the first line, and only "kubectl-ate version vX.Y.Z ...": another tool that prints "version 3" (GNU echo does) is not a version of this one.
  "$1" --version 2>/dev/null | awk 'NR == 1 && $1 == "kubectl-ate" && $2 == "version" && $3 ~ /^v?[0-9]+[.][0-9]+[.][0-9]+/ { v = $3; sub(/^v/, "", v); print v }'
}

# ate_cli_ensure: after it returns 0, `kubectl-ate` on the PATH is the pinned version. Returns 1 (and says why) when it cannot make that so.
ate_cli_ensure() {
  local want=${SUBSTRATE_VERSION:?SUBSTRATE_VERSION is not set} found have dir os arch asset url dl
  found=$(command -v kubectl-ate || true)
  if [ -n "$found" ]; then
    have=$(ate_cli_version "$found")
    [ "$have" = "$want" ] && return 0
    echo "kubectl-ate ${have:-of unknown version} found at $found; this install pins $want: using the pinned copy" >&2
  fi
  dir=${KUBECTL_ATE_DIR:-$HOME/.local/share/openagentix/kubectl-ate}/v$want
  if [ -x "$dir/kubectl-ate" ] && [ "$(ate_cli_version "$dir/kubectl-ate")" = "$want" ]; then
    PATH="$dir:$PATH"; export PATH; return 0
  fi
  mkdir -p "$dir" || return 1
  os=$(uname -s | tr '[:upper:]' '[:lower:]'); arch=$(uname -m)
  case "$arch" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; esac
  # Plain curl of the public release asset plus its .sha256: no GitHub login needed.
  asset="kubectl-ate-$os-$arch"; url="https://github.com/kagent-dev/substrate/releases/download/v$want/$asset"
  dl=$(mktemp -d)
  if ! { curl -fsSL -o "$dl/$asset" "$url" && curl -fsSL -o "$dl/$asset.sha256" "$url.sha256"; }; then
    rm -rf "$dl"; echo "kubectl-ate $want could not be downloaded from $url" >&2; return 1
  fi
  if [ "$(shasum -a 256 "$dl/$asset" | awk '{print $1}')" != "$(awk '{print $1}' "$dl/$asset.sha256")" ]; then
    rm -rf "$dl"; echo "kubectl-ate checksum mismatch" >&2; return 1
  fi
  install -m 0755 "$dl/$asset" "$dir/kubectl-ate"; rm -rf "$dl"
  PATH="$dir:$PATH"; export PATH
}
