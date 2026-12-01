#!/usr/bin/env bash
# The installer's part of ADR 0031 Amendment 1 (issue #229): the MCPServer objects of mcp.servers in a namespace of their own (chart value mcp.serversNamespace).
# Sourced by install.sh. Tests: hack/ci/servers-namespace-check-test.sh (fake kubectl and helm, no cluster).
#
#   sn_ns <<<RENDERED                      the namespace of the rendered MCPServer objects that have no groupRef ("" when the value is off)
#   sn_warn_off <<<RENDERED                a warning (names of Secrets only) while the value is off and credentials sit in the tools namespace
#   sn_live_ns <helm> <release> <ns> <ctx> the value of the LIVE release; "" when there is no release or the release has no such key; 2 when it cannot tell
#   sn_refuse_off <helm> <rel> <ns> <ctx> <new value>   exit 1 when the live release has a name and this run has "" (ALLOW_SERVERS_IN_TOOLS_NAMESPACE=1 overrides)
#   sn_label_ns <kubectl> <ns>             Pod Security restricted on the namespace
#   sn_wait_servers <kubectl> <ns> <max s> <names...>   every MCPServer is Ready
#   sn_restart_rows <<<RENDERED            namespace/name of every tool server whose group holds a moved server (a server or a mirror of it)
#   sn_restart <kubectl> <ns/name>...      rollout restart and rollout status of each
#   sn_check_left <kubectl> <tools ns> <max s>          fails when an MCPServer is in the tools namespace
#   sn_check_runner <kubectl> <servers ns> <tools ns> <server>   the runner account may create pods and StatefulSets nowhere in the tools namespace and read no Secret
#   sn_check_secrets <kubectl> <servers ns>             fails when a Secret exists in the servers namespace
# Every read fails closed: any answer but the exact "not found" sentences is an error, and an error stops the install.

sn_ns() { jq -rs '[.[]|select(.kind=="MCPServer" and ((.spec.groupRef // null) == null))|.metadata.namespace]|unique|first // ""'; }

sn_warn_off() {
  local docs servers names
  docs=$(cat)
  servers=$(jq -rs '[.[]|select(.kind=="MCPServer" and ((.spec.groupRef // null) != null))|.metadata.name]|join(", ")' <<<"$docs")
  [ -n "$servers" ] || return 0
  names=$(jq -r 'select(.kind=="MCPServerEntry")|.metadata.namespace as $ns|.spec.headerForward.addHeadersFromSecret[]?|$ns+"/"+.valueSecretRef.name' <<<"$docs" | sort -u)
  [ -n "$names" ] || return 0
  {
    echo "WARNING: mcp.serversNamespace is empty. The proxy runners of the MCP servers ($servers) can create pods in the tools namespace, which holds these credentials (names only):"
    printf '  - %s\n' $names
    echo "Set mcp.serversNamespace (components/tools/servers-namespace-values.yaml) to move the servers to a namespace of their own. See docs/decisions/0031-tool-server-secret-reach.md, Amendment 1."
  } >&2
}

sn_live_ns() {
  local helm=$1 rel=$2 rns=$3 ctx=$4 vals err rc out
  err=$(mktemp)
  vals=$($helm get values "$rel" -n "$rns" --kube-context "$ctx" -a -o json 2>"$err"); rc=$?
  if [ "$rc" != 0 ]; then
    if [ "$(head -n 1 "$err")" = "Error: release: not found" ]; then rm -f "$err"; return 0; fi
    echo "cannot read the values of the release $rel in namespace $rns: $(head -n 1 "$err" | cut -c1-300)" >&2; rm -f "$err"; return 2
  fi
  rm -f "$err"
  # the chart of an older release has no such key: that release cannot have the servers in a namespace of their own. A key that is not a string cannot be told.
  out=$(jq -r 'if type != "object" then error("not an object") elif ((.mcp // {}) | type) != "object" then error("mcp is not an object") elif ((.mcp // {}) | has("serversNamespace") | not) then "" elif (.mcp.serversNamespace | type) == "string" then .mcp.serversNamespace else error("mcp.serversNamespace is not a string") end' <<<"$vals" 2>&1) || {
    echo "cannot read mcp.serversNamespace from the values of the release $rel: $(head -n 1 <<<"$out" | cut -c1-200)" >&2; return 2; }
  printf '%s' "$out"
}

sn_refuse_off() {
  local helm=$1 rel=$2 rns=$3 ctx=$4 new=${5:-} live
  live=$(sn_live_ns "$helm" "$rel" "$rns" "$ctx") || { echo "ERROR: cannot tell whether the live release keeps the MCP servers in a namespace of their own (see above), so this run is stopped. Nothing was changed." >&2; return 1; }
  [ -n "$live" ] || return 0
  if [ -z "$new" ]; then
    if [ "${ALLOW_SERVERS_IN_TOOLS_NAMESPACE:-0}" = 1 ]; then
      echo "WARNING: moving the MCP servers back from $live to the tools namespace (ALLOW_SERVERS_IN_TOOLS_NAMESPACE=1): their proxy runners can create pods next to the credentials there again." >&2
      return 0
    fi
    echo "ERROR: the live release keeps the MCP servers in the namespace $live, and this run's values turn mcp.serversNamespace off (a values file left out of the list? Helm replaces the release values on every run). That would give the proxy runners the right to create pods in the tools namespace again. Give the same list of values files, or set ALLOW_SERVERS_IN_TOOLS_NAMESPACE=1 if you mean it. Nothing was changed." >&2
    return 1
  fi
  if [ "$live" != "$new" ]; then
    echo "NOTE: the MCP servers move from the namespace $live to $new: the old namespace is not deleted by this script (delete it yourself when it is empty)." >&2
  fi
  return 0
}

sn_label_ns() {
  local k=$1 ns=$2
  $k label namespace "$ns" pod-security.kubernetes.io/enforce=restricted pod-security.kubernetes.io/enforce-version=latest pod-security.kubernetes.io/audit=restricted pod-security.kubernetes.io/warn=restricted --overwrite >/dev/null
}

sn_wait_servers() {
  local k=$1 ns=$2 max=$3 n waited ph; shift 3
  for n in "$@"; do
    waited=0
    while :; do
      ph=$($k get mcpserver "$n" -n "$ns" -o jsonpath='{.status.phase}' 2>/dev/null) || ph=""
      case "$ph" in Ready|Running) break;; esac
      [ "$waited" -lt "$max" ] || { echo "ERROR: the MCPServer $n in $ns is not Ready after ${max}s (phase '${ph:-unknown}'): $k get mcpserver $n -n $ns -o yaml" >&2; return 1; }
      sleep 3; waited=$((waited + 3))
    done
  done
}

sn_restart_rows() {
  jq -rs '
    [.[]|select(.kind=="MCPServer" and ((.spec.groupRef // null) == null))|{n:.metadata.name, ns:.metadata.namespace}] as $moved
    | ([.[]|select(.kind=="MCPServerEntry")|(.spec.remoteUrl // "") as $u|select(any($moved[]; . as $m|$u|startswith("http://mcp-"+$m.n+"-proxy."+$m.ns+".")))|.spec.groupRef.name]|unique) as $groups
    | .[]|select(.kind=="VirtualMCPServer" and ((.spec.groupRef.name) as $g|$groups|index($g) != null))|.metadata.namespace+"/"+.metadata.name' | sort
}

sn_restart() {
  local k=$1 row ns name; shift
  for row in "$@"; do
    ns=${row%%/*}; name=${row##*/}
    $k rollout restart "deployment/$name" -n "$ns" >/dev/null || { echo "ERROR: could not restart the tool server $name in $ns." >&2; return 1; }
  done
  for row in "$@"; do
    ns=${row%%/*}; name=${row##*/}
    $k rollout status "deployment/$name" -n "$ns" --timeout=300s >/dev/null || { echo "ERROR: the tool server $name in $ns did not finish its restart: $k rollout status deployment/$name -n $ns" >&2; return 1; }
  done
}

sn_check_left() {
  local k=$1 ns=$2 max=$3 out names waited=0
  while :; do
    if ! out=$($k get mcpserver -n "$ns" -o json 2>&1); then
      if grep -q "doesn't have a resource type" <<<"$out"; then return 0; fi
      echo "ERROR: cannot tell whether an MCPServer is left in the tools namespace $ns: the read failed ($(head -n 1 <<<"$out" | cut -c1-200))." >&2
      return 1
    fi
    names=$(jq -r '[.items[]?|.metadata.name]|join(" ")' <<<"$out" 2>/dev/null) || { echo "ERROR: cannot read the MCPServers of $ns: the answer is not JSON." >&2; return 1; }
    [ -n "$names" ] || return 0
    [ "$waited" -lt "$max" ] || break
    sleep 3; waited=$((waited + 3))
  done
  echo "ERROR: mcp.serversNamespace is set and the tools namespace $ns still holds an MCPServer ($names). Its proxy runner can create pods next to the credentials there, which is what the value is for: delete it ($k delete mcpserver <name> -n $ns) if the chart did not make it; it is not covered by this install." >&2
  return 1
}

sn_check_runner() {
  local k=$1 sns=$2 tns=$3 n=$4 sa out q verb res bad=0
  sa="system:serviceaccount:$sns:$n-proxy-runner"
  for q in "create pods" "create statefulsets" "create deployments" "get secrets" "list secrets"; do
    verb=${q% *}; res=${q#* }
    out=$($k auth can-i "$verb" "$res" -n "$tns" --as="$sa" 2>/dev/null)
    case "$out" in
      no) ;;
      yes) echo "ERROR: the runner account $n-proxy-runner of $sns can $verb $res in the tools namespace $tns. It must not (ADR 0031 Amendment 1)." >&2; bad=1;;
      *) echo "ERROR: cannot tell whether the runner account $n-proxy-runner of $sns can $verb $res in $tns (the answer was '${out:-none}'): the install check cannot tell, so the install fails." >&2; bad=1;;
    esac
  done
  out=$($k auth can-i get secrets -n "$sns" --as="$sa" 2>/dev/null)
  case "$out" in
    no) ;;
    *) echo "ERROR: the runner account $n-proxy-runner of $sns may read Secrets in $sns or the answer was '${out:-none}' (it must be no)." >&2; bad=1;;
  esac
  [ "$bad" = 0 ] || return 1
  echo "$n-proxy-runner ($sns): no right to create pods, StatefulSets or Deployments or to read Secrets in $tns, and no Secret read in $sns"
}

sn_check_secrets() {
  local k=$1 sns=$2 out names
  if ! out=$($k get secret -n "$sns" -o json 2>&1); then
    echo "ERROR: cannot tell whether a Secret exists in the servers namespace $sns: the read failed ($(head -n 1 <<<"$out" | cut -c1-200))." >&2
    return 1
  fi
  names=$(jq -r '[.items[]?|.metadata.name]|join(" ")' <<<"$out" 2>/dev/null) || { echo "ERROR: cannot read the Secrets of $sns: the answer is not JSON." >&2; return 1; }
  [ -z "$names" ] || { echo "ERROR: the servers namespace $sns holds a Secret ($names). It must hold none: the servers have no credential. Use a namespace of its own." >&2; return 1; }
  echo "$sns: no Secret"
}
