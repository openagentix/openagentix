# shellcheck shell=bash
# Sourced by install.sh. The console's own value for the knowledge base's stats route (ADR 0007, Amendment 2): two Secrets with one random value,
# created only when absent, never printed, never in an argument, never in a file on disk. Tests without a cluster: hack/ci/console-kb-reader-test.sh.
#
#   kb-stats-reader   key token   in the knowledge namespace   (the knowledge base mounts it as a file and compares requests to it)
#   console-kb-reader key token   in the console namespace     (the console mounts it as a file and sends it)
#
# A re-run keeps both. When one is missing it is made again from the other, so a half-done run is repaired and the value does not change.
# To rotate: delete both Secrets and run install.sh. The knowledge base and the console read the files on every call, so neither restarts.

ckr_read() {  # <kubectl command> <namespace> <name>: the value of key "token", empty when the Secret is absent; 2 when the API server could not be asked
  local v err rc
  err=$(mktemp)
  v=$($1 get secret -n "$2" "$3" -o jsonpath="{.data.token}" 2>"$err"); rc=$?
  if [ "$rc" != 0 ]; then
    if grep -q 'NotFound' "$err"; then rm -f "$err"; return 0; fi
    rm -f "$err"; return 2
  fi
  rm -f "$err"
  [ -n "$v" ] || return 0
  printf '%s' "$v" | base64 -d 2>/dev/null || true
}

ckr_put() {  # <kubectl command> <namespace> <name> <value variable name>
  local k=$1 ns=$2 name=$3 var=$4
  $k create secret generic "$name" -n "$ns" --from-file="token"=<(printf '%s' "${!var}") --dry-run=client -o yaml 2>/dev/null \
    | $k apply --server-side --force-conflicts --field-manager=openagentix-console-kb-reader -f - >/dev/null 2>&1
}

ckr_ensure() {  # <kubectl command> <knowledge namespace> <console namespace>
  local k=$1 kbns=$2 cnns=$3
  local kname=kb-stats-reader cname=console-kb-reader kv cv val
  kv=$(ckr_read "$k" "$kbns" "$kname") || { echo "ERROR: could not read the Secret $kbns/$kname (is the API server reachable, may this identity read Secrets?). Nothing was changed." >&2; return 1; }
  cv=$(ckr_read "$k" "$cnns" "$cname") || { unset kv; echo "ERROR: could not read the Secret $cnns/$cname (is the API server reachable, may this identity read Secrets?). Nothing was changed." >&2; return 1; }
  if [ -n "$kv" ]; then val=$kv
  elif [ -n "$cv" ]; then val=$cv
  else
    val=$(openssl rand -hex 32) && [ -n "$val" ] || { echo "ERROR: could not make a value for the console's reader (is openssl installed?)" >&2; return 1; }
  fi
  if [ "$kv" = "$val" ]; then echo "secret $kbns/$kname: kept"
  else
    ckr_put "$k" "$kbns" "$kname" val || { unset val kv cv; echo "ERROR: could not write the Secret $kbns/$kname" >&2; return 1; }
    echo "secret $kbns/$kname key token: $([ -n "$cv" ] && echo repaired || echo created)"
  fi
  if [ "$cv" = "$val" ]; then echo "secret $cnns/$cname: kept"
  else
    ckr_put "$k" "$cnns" "$cname" val || { unset val kv cv; echo "ERROR: could not write the Secret $cnns/$cname" >&2; return 1; }
    echo "secret $cnns/$cname key token: $([ -n "$kv" ] && echo repaired || echo created)"
  fi
  unset val kv cv
  return 0
}
