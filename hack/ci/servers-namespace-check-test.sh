#!/usr/bin/env bash
# Tests for hack/servers-namespace-check.sh (ADR 0031 Amendment 1), with a fake `kubectl`, a fake `helm` and a fake `sleep` (no cluster): the namespace of a render, the warning,
# the read of the live release and the refusal to set the value back to "" (a first install, a move on an existing install, a second run, the refusal, the override, an API
# error during the read), the restart rows, the restart, the install check (an MCPServer left behind, a runner account that can create pods, a Secret in the servers
# namespace), and that no call reads a Secret.
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }
D=$(mktemp -d); : > "$D/allcalls"; trap 'rm -rf "$D"' EXIT
mkdir -p "$D/bin"
printf '#!/usr/bin/env bash\necho "sleep $*" >> "%s/sleeps"\n' "$D" > "$D/bin/sleep"
# helm: `get values <rel> ...` answers $D/helm-values (exit 0), or "Error: release: not found" when $D/helm-notfound exists, or $D/helm-err (exit 1).
cat > "$D/bin/helm" <<EOS
#!/usr/bin/env bash
echo "helm \$*" >> "$D/calls"
[ "\$1 \$2" = "get values" ] || exit 0
if [ -f "$D/helm-notfound" ]; then echo "Error: release: not found" >&2; exit 1; fi
if [ -f "$D/helm-err" ]; then cat "$D/helm-err" >&2; exit 1; fi
cat "$D/helm-values"
EOS
# kubectl: `auth can-i <verb> <resource> -n <ns> --as=system:serviceaccount:<sns>:<sa>` answers yes when $D/yes-<sa>-<ns>-<verb>-<resource> exists, "error" when $D/err-<sa>
# exists, else no. `get mcpserver -n <ns> -o json` answers $D/mcpservers-<ns>.json (or the resource-type sentence when there is none, or $D/apierr-mcpserver).
# `get secret -n <ns> -o json` answers $D/secrets-<ns>.json. `get mcpserver <name> -n <ns> -o jsonpath` answers $D/phase-<name>. rollout and label are recorded.
cat > "$D/bin/kubectl" <<EOS
#!/usr/bin/env bash
echo "kubectl \$*" >> "$D/calls"
case "\$1 \$2" in
  "auth can-i")
    ns=\$6; sa=\${@: -1}; sa=\${sa##*:}
    if [ -f "$D/err-\$sa" ]; then echo "error: boom" >&2; exit 2; fi
    if [ -f "$D/yes-\$sa-\$ns-\$3-\$4" ]; then echo yes; exit 0; fi
    echo no; exit 1;;
  "get mcpserver")
    if [ "\$3" = "-n" ]; then
      if [ -f "$D/apierr-mcpserver" ]; then cat "$D/apierr-mcpserver" >&2; exit 1; fi
      f="$D/mcpservers-\$4.json"; if [ ! -f "\$f" ]; then echo "error: the server doesn't have a resource type \"mcpserver\"" >&2; exit 1; fi; cat "\$f"
    else
      [ -f "$D/phase-\$3" ] || exit 1; cat "$D/phase-\$3"
    fi;;
  "get secret")
    if [ -f "$D/apierr-secret" ]; then cat "$D/apierr-secret" >&2; exit 1; fi
    f="$D/secrets-\$4.json"; if [ ! -f "\$f" ]; then echo '{"items":[]}'; else cat "\$f"; fi;;
  "get namespace")
    [ -f "$D/apierr-ns" ] && { cat "$D/apierr-ns" >&2; exit 1; }
    f="$D/ns-\$3.json"; if [ ! -f "\$f" ]; then echo "Error from server (NotFound): namespaces \\"\$3\\" not found" >&2; exit 1; fi; cat "\$f";;
  "apply -f") cat > "$D/applied-ns.json";;
  "get serviceaccount")
    if [ "\$3" = "-n" ]; then f="$D/sas-\$4.json"; if [ -f "\$f" ]; then cat "\$f"; else echo '{"items":[{"metadata":{"name":"default"}}]}'; fi
    else [ -f "$D/sa-\$5-\$3" ] || { echo "Error from server (NotFound): serviceaccounts \\"\$3\\" not found" >&2; exit 1; }; echo "serviceaccount/\$3"; fi;;
  "get rolebinding") f="$D/rbs-\$4.json"; if [ -f "\$f" ]; then cat "\$f"; else echo '{"items":[]}'; fi;;
  "get pod") f="$D/pods-\$4.json"; if [ -f "\$f" ]; then cat "\$f"; else echo '{"items":[]}'; fi;;
  "rollout status") [ -f "$D/norollout-\${3#deployment/}" ] && exit 1; echo "rolled out";;
  "rollout restart") [ -f "$D/norestart-\${3#deployment/}" ] && exit 1; echo restarted;;
esac
exit 0
EOS
chmod +x "$D/bin/"*
run() { local out rc; rm -f "$D/sleeps"; : > "$D/calls"; out=$(PATH="$D/bin:$PATH" bash -c '. hack/servers-namespace-check.sh; '"$1" _ "${@:2}" 2>&1); rc=$?; printf '%s\n' "$out"; echo "exit=$rc"; cat "$D/calls"; cat "$D/calls" >> "$D/allcalls"; }
# rb <name> [role kind] [role name] [subject kind] [subject name] [subject namespace]: one RoleBinding as the operator makes it by default (the Role and the account of the same name)
rb() { printf '{"metadata":{"name":"%s","namespace":"oa-servers"},"roleRef":{"apiGroup":"rbac.authorization.k8s.io","kind":"%s","name":"%s"},"subjects":[{"kind":"%s","name":"%s","namespace":"%s"}]}' "$1" "${2:-Role}" "${3:-$1}" "${4:-ServiceAccount}" "${5:-$1}" "${6:-oa-servers}"; }
SNS=oa-servers
srv() { local gr=""; [ -z "${3:-}" ] || gr=$(printf ',"groupRef":{"name":"%s"}' "$3"); printf '{"kind":"MCPServer","metadata":{"name":"%s","namespace":"%s"},"spec":{"image":"x"%s}}\n' "$1" "$2" "$gr"; }
ent() { local hf=""; [ -z "${4:-}" ] || hf=$(printf ',"headerForward":{"addHeadersFromSecret":[{"headerName":"Authorization","valueSecretRef":{"name":"%s","key":"value"}}]}' "$4"); printf '{"kind":"MCPServerEntry","metadata":{"name":"%s","namespace":"mcp-tools"},"spec":{"groupRef":{"name":"%s"},"remoteUrl":"%s"%s}}\n' "$1" "$2" "$3" "$hf"; }
vm() { printf '{"kind":"VirtualMCPServer","metadata":{"name":"%s","namespace":"mcp-tools"},"spec":{"groupRef":{"name":"%s"}}}\n' "$1" "$2"; }
URL() { echo "http://mcp-$1-proxy.$SNS.svc.cluster.local:8080/mcp"; }
ON="$(srv fetch $SNS; srv osv $SNS; ent fetch tools "$(URL fetch)"; ent osv tools "$(URL osv)"; ent osv-diagnostics diagnostics "$(URL osv)"; ent records disputes http://records.ns.svc:8080/mcp records-mcp-auth; vm tools tools; vm tools-lookup tools; vm tools-disputes disputes; vm tools-rca diagnostics)"
OFF="$(srv fetch mcp-tools tools; srv osv mcp-tools tools; ent records disputes http://records.ns.svc:8080/mcp records-mcp-auth; vm tools tools; vm tools-disputes disputes)"
NOCRED="$(srv fetch mcp-tools tools; srv osv mcp-tools tools; vm tools tools)"

echo "# the namespace of a render"
t "on: the namespace of the servers" "$(run 'sn_ns <<<"$1"' "$ON" | head -n 1)" "$SNS"
t "off: empty" "$(run 'sn_ns <<<"$1"' "$OFF" | head -n 1)" ""

echo "# the warning while the value is off"
OUT=$(run 'sn_warn_off <<<"$1"' "$OFF")
t "off with a header Secret: a WARNING naming the servers, the Secret and the value" "$(grep -c 'WARNING' <<<"$OUT")/$(grep -c 'fetch, osv' <<<"$OUT")/$(grep -c 'mcp-tools/records-mcp-auth' <<<"$OUT")/$(grep -c 'mcp.serversNamespace' <<<"$OUT")" 1/1/1/2
OUT=$(run 'sn_warn_off <<<"$1"' "$NOCRED")
t "off with no credential: no warning" "$(grep -c 'WARNING' <<<"$OUT")" 0
OUT=$(run 'sn_warn_off <<<"$1"' "$ON")
t "on: no warning" "$(grep -c 'WARNING' <<<"$OUT")" 0

echo "# the read of the live release"
rm -f "$D"/helm-*; echo '{"mcp":{"serversNamespace":"oa-servers"}}' > "$D/helm-values"
t "the live release has a name: it is read" "$(run 'sn_live_ns helm openagentix openagentix-system ctx' | head -n 1)" "oa-servers"
echo '{"mcp":{"serversNamespace":""}}' > "$D/helm-values"
OUT=$(run 'sn_live_ns helm openagentix openagentix-system ctx')
t "the live release has the empty value: empty, exit 0" "$(grep -c '^exit=0$' <<<"$OUT")" 1
echo '{"mcp":{"namespace":"mcp-tools"}}' > "$D/helm-values"
t "an older release with no such key: empty, exit 0 (it cannot have the servers elsewhere)" "$(run 'sn_live_ns helm openagentix openagentix-system ctx' | grep -c '^exit=0$')" 1
echo '{"mcp":{"serversNamespace":7}}' > "$D/helm-values"
OUT=$(run 'sn_live_ns helm openagentix openagentix-system ctx')
t "a value that is not a string: cannot tell, exit 2" "$(grep -c '^exit=2$' <<<"$OUT")/$(grep -c 'cannot read mcp.serversNamespace' <<<"$OUT")" 1/1
echo 'not json' > "$D/helm-values"
t "values that are not JSON: cannot tell, exit 2" "$(run 'sn_live_ns helm openagentix openagentix-system ctx' | grep -c '^exit=2$')" 1
: > "$D/helm-notfound"
t "helm's own line 'release: not found' (a first install): empty, exit 0" "$(run 'sn_live_ns helm openagentix openagentix-system ctx' | grep -c '^exit=0$')" 1
rm -f "$D/helm-notfound"; echo 'Error: Kubernetes cluster unreachable: Get "https://x": dial tcp: i/o timeout' > "$D/helm-err"
OUT=$(run 'sn_live_ns helm openagentix openagentix-system ctx')
t "any other helm error (a timeout): cannot tell, exit 2 (not 'no value')" "$(grep -c '^exit=2$' <<<"$OUT")" 1
echo 'Error: release: not found but with more words' > "$D/helm-err"
t "a sentence that only starts like the exact one is an error too" "$(run 'sn_live_ns helm openagentix openagentix-system ctx' | grep -c '^exit=2$')" 1

echo "# the refusal to set the value back to empty"
rm -f "$D"/helm-*; echo '{"mcp":{"serversNamespace":"oa-servers"}}' > "$D/helm-values"
OUT=$(run 'sn_refuse_off helm openagentix openagentix-system ctx ""')
t "live name, this run empty: refused, exit 1, names the namespace, the override and 'Nothing was changed'" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'oa-servers' <<<"$OUT")/$(grep -c 'ALLOW_SERVERS_IN_TOOLS_NAMESPACE=1' <<<"$OUT")/$(grep -c 'Nothing was changed' <<<"$OUT")" 1/1/1/1
OUT=$(ALLOW_SERVERS_IN_TOOLS_NAMESPACE=1 run 'sn_refuse_off helm openagentix openagentix-system ctx ""')
t "with ALLOW_SERVERS_IN_TOOLS_NAMESPACE=1: exit 0 and a WARNING" "$(grep -c '^exit=0$' <<<"$OUT")/$(grep -c 'WARNING' <<<"$OUT")" 1/1
OUT=$(run 'sn_refuse_off helm openagentix openagentix-system ctx oa-servers')
t "live name, this run the same name (a second run): passes, no output" "$(grep -c '^exit=0$' <<<"$OUT")/$(grep -c 'ERROR\|NOTE' <<<"$OUT")" 1/0
OUT=$(run 'sn_refuse_off helm openagentix openagentix-system ctx other-servers')
t "live name, this run another name: passes with a NOTE that the old namespace stays" "$(grep -c '^exit=0$' <<<"$OUT")/$(grep -c 'NOTE' <<<"$OUT")" 1/1
echo '{"mcp":{"serversNamespace":""}}' > "$D/helm-values"
t "live empty, this run a name (the move on an existing install): passes" "$(run 'sn_refuse_off helm openagentix openagentix-system ctx oa-servers' | grep -c '^exit=0$')" 1
t "live empty, this run empty: passes" "$(run 'sn_refuse_off helm openagentix openagentix-system ctx ""' | grep -c '^exit=0$')" 1
: > "$D/helm-notfound"
t "no release (a first install) with a name: passes" "$(run 'sn_refuse_off helm openagentix openagentix-system ctx oa-servers' | grep -c '^exit=0$')" 1
rm -f "$D/helm-notfound"; echo 'Error: Get "https://x": context deadline exceeded' > "$D/helm-err"
OUT=$(run 'sn_refuse_off helm openagentix openagentix-system ctx oa-servers')
t "an API error during the live read, this run with a name: stopped, exit 1, 'Nothing was changed'" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'Nothing was changed' <<<"$OUT")" 1/1
OUT=$(ALLOW_SERVERS_IN_TOOLS_NAMESPACE=1 run 'sn_refuse_off helm openagentix openagentix-system ctx ""')
t "an API error during the live read stops the run even with the override (the override is for a decision, not for a read that failed)" "$(grep -c '^exit=1$' <<<"$OUT")" 1
OUT=$(run 'sn_refuse_off helm openagentix openagentix-system ctx ""')
t "an API error during the live read, this run empty: stopped too" "$(grep -c '^exit=1$' <<<"$OUT")" 1

echo "# the label of the namespace"
OUT=$(run 'sn_label_ns kubectl oa-servers')
t "it labels the namespace for Pod Security restricted (enforce, audit, warn)" "$(grep -c '^kubectl label namespace oa-servers pod-security.kubernetes.io/enforce=restricted .*audit=restricted .*warn=restricted --overwrite' <<<"$OUT")" 1

echo "# the servers are waited for"
rm -f "$D"/phase-*; echo Ready > "$D/phase-fetch"; echo Running > "$D/phase-osv"
t "both Ready or Running: exit 0" "$(run 'sn_wait_servers kubectl oa-servers 6 fetch osv' | grep -c '^exit=0$')" 1
rm -f "$D/phase-osv"
OUT=$(run 'sn_wait_servers kubectl oa-servers 6 fetch osv')
t "one never answers: exit 1, names the server and the namespace" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'MCPServer osv in oa-servers is not Ready' <<<"$OUT")" 1/1

echo "# the tool servers that are restarted"
OUT=$(run 'sn_restart_rows <<<"$1"' "$ON")
t "every tool server of a group that holds a server or a mirror of it (the shared group, the diagnostics group), not the group of an endpoint" "$(grep -v '^exit=' <<<"$OUT" | tr '\n' ' ')" "mcp-tools/tools mcp-tools/tools-lookup mcp-tools/tools-rca "
OUT=$(run 'sn_restart_rows <<<"$1"' "$OFF")
t "off: none" "$(grep -c '^mcp-tools/' <<<"$OUT")" 0
OUT=$(run 'sn_restart kubectl mcp-tools/tools mcp-tools/tools-lookup')
t "restart: a rollout restart and a rollout status of each, restarts first" "$(grep -c '^kubectl rollout restart deployment/tools -n mcp-tools' <<<"$OUT")/$(grep -c '^kubectl rollout status deployment/tools-lookup -n mcp-tools' <<<"$OUT")/$(grep -n 'rollout' <<<"$OUT" | head -n 1 | grep -c 'restart')" 1/1/1
touch "$D/norollout-tools-lookup"
OUT=$(run 'sn_restart kubectl mcp-tools/tools mcp-tools/tools-lookup')
t "a rollout that does not finish: exit 1, names the tool server" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'tool server tools-lookup' <<<"$OUT")" 1/1
rm -f "$D/norollout-tools-lookup"; touch "$D/norestart-tools"
t "a restart that fails: exit 1" "$(run 'sn_restart kubectl mcp-tools/tools' | grep -c '^exit=1$')" 1
rm -f "$D/norestart-tools"

echo "# the install check: an MCPServer left in the tools namespace"
rm -f "$D"/mcpservers-* "$D/apierr-mcpserver"
t "the resource type is not there (no ToolHive): nothing is left, exit 0" "$(run 'sn_check_left kubectl mcp-tools 3' | grep -c '^exit=0$')" 1
echo '{"items":[]}' > "$D/mcpservers-mcp-tools.json"
t "no MCPServer in the tools namespace: exit 0" "$(run 'sn_check_left kubectl mcp-tools 3' | grep -c '^exit=0$')" 1
echo '{"items":[{"metadata":{"name":"hand-made"}}]}' > "$D/mcpservers-mcp-tools.json"
OUT=$(run 'sn_check_left kubectl mcp-tools 3')
t "an MCPServer made by hand: exit 1, names it and the namespace, and it waited first" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'hand-made' <<<"$OUT")/$(grep -c 'still holds an MCPServer' <<<"$OUT")/$([ -s "$D/sleeps" ] && echo slept)" 1/1/1/slept
echo 'Error from server (Forbidden): mcpservers.toolhive.stacklok.dev is forbidden: User "x" cannot list' > "$D/apierr-mcpserver"
OUT=$(run 'sn_check_left kubectl mcp-tools 3')
t "an API error on the read: fails closed, exit 1, says it cannot tell" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'cannot tell whether an MCPServer is left' <<<"$OUT")" 1/1
rm -f "$D/apierr-mcpserver"; echo 'not json' > "$D/mcpservers-mcp-tools.json"
t "an answer that is not JSON: fails closed" "$(run 'sn_check_left kubectl mcp-tools 3' | grep -c '^exit=1$')" 1

echo "# the install check: the runner account"
rm -f "$D"/yes-* "$D"/err-*; : > "$D/sa-oa-servers-osv-proxy-runner"
OUT=$(run 'sn_check_runner kubectl oa-servers mcp-tools osv')
t "all no: exit 0, one line" "$(grep -c '^exit=0$' <<<"$OUT")/$(grep -c 'osv-proxy-runner (oa-servers): no right to create pods' <<<"$OUT")" 1/1
t "it asked as system:serviceaccount:oa-servers:osv-proxy-runner in the tools namespace (pods, statefulsets, deployments, get and list secrets)" "$(grep -c '^kubectl auth can-i \(create pods\|create statefulsets\|create deployments\|get secrets\|list secrets\) -n mcp-tools --as=system:serviceaccount:oa-servers:osv-proxy-runner' <<<"$OUT")" 5
for q in 'create pods' 'create statefulsets' 'create deployments' 'get secrets'; do
  rm -f "$D"/yes-*; : > "$D/yes-osv-proxy-runner-mcp-tools-${q% *}-${q#* }"
  OUT=$(run 'sn_check_runner kubectl oa-servers mcp-tools osv')
  t "a yes for '$q' in the tools namespace: exit 1, names the account" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c "ERROR: the runner account osv-proxy-runner of oa-servers can $q in the tools namespace" <<<"$OUT")" 1/1
done
rm -f "$D"/yes-*; : > "$D/yes-osv-proxy-runner-oa-servers-get-secrets"
t "a yes for get secrets in the servers namespace: exit 1" "$(run 'sn_check_runner kubectl oa-servers mcp-tools osv' | grep -c '^exit=1$')" 1
rm -f "$D"/yes-*; : > "$D/err-osv-proxy-runner"
OUT=$(run 'sn_check_runner kubectl oa-servers mcp-tools osv')
t "a can-i that errors: exit 1 (it cannot tell, so the install fails)" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'cannot tell' <<<"$OUT")" 1/5
rm -f "$D"/err-*

echo "# the install check: no Secret in the servers namespace"
rm -f "$D"/secrets-* "$D/apierr-secret"
t "none: exit 0" "$(run 'sn_check_secrets kubectl oa-servers' | grep -c '^exit=0$')" 1
echo '{"items":[{"metadata":{"name":"stray"}}]}' > "$D/secrets-oa-servers.json"
OUT=$(run 'sn_check_secrets kubectl oa-servers')
t "a Secret: exit 1, names it" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'stray' <<<"$OUT")" 1/1
echo 'Error from server (Forbidden): secrets is forbidden' > "$D/apierr-secret"
t "an API error: fails closed" "$(run 'sn_check_secrets kubectl oa-servers' | grep -c '^exit=1$')" 1
rm -f "$D/apierr-secret"

echo "# the install check: the runner account must exist (a can-i of a missing account answers no and proves nothing)"
rm -f "$D"/sa-oa-servers-osv-proxy-runner
OUT=$(run 'sn_check_runner kubectl oa-servers mcp-tools osv')
t "the runner account does not exist: exit 1, names it, says nothing was checked" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'osv-proxy-runner of oa-servers does not exist' <<<"$OUT")" 1/1
: > "$D/sa-oa-servers-osv-proxy-runner"

echo "# the install check: every account left in the tools namespace may create nothing"
echo '{"items":[{"metadata":{"name":"default"}},{"metadata":{"name":"osv-proxy-runner"}},{"metadata":{"name":"tools-vmcp"}}]}' > "$D/sas-mcp-tools.json"
rm -f "$D"/yes-*
OUT=$(run 'sn_check_tools_accounts kubectl mcp-tools')
t "all no: exit 0 and the accounts asked (3 accounts, 3 questions each)" "$(grep -c '^exit=0$' <<<"$OUT")/$(grep -c '^kubectl auth can-i create \(pods\|statefulsets\|deployments\) -n mcp-tools --as=system:serviceaccount:mcp-tools:' <<<"$OUT")" 1/9
: > "$D/yes-osv-proxy-runner-mcp-tools-create-statefulsets"
OUT=$(run 'sn_check_tools_accounts kubectl mcp-tools')
t "a runner account left behind in the tools namespace that can create StatefulSets: exit 1, names it" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'ERROR: the account osv-proxy-runner of mcp-tools can create statefulsets' <<<"$OUT")" 1/1
rm -f "$D"/yes-*; echo '{"nope":1}' > "$D/sas-mcp-tools.json"
t "an answer that is not a list of accounts: fails closed" "$(run 'sn_check_tools_accounts kubectl mcp-tools' | grep -c '^exit=1$')" 1
rm -f "$D/sas-mcp-tools.json"

echo "# the servers namespace is one the installer made (a marker label), and nothing else lives in it"
rm -f "$D"/ns-* "$D"/applied-ns.json "$D/apierr-ns" "$D"/secrets-* "$D"/pods-* "$D"/rbs-* "$D"/sas-*
OUT=$(run 'sn_prepare_ns kubectl oa-servers openagentix')
t "no such namespace: created with the marker and the Pod Security labels, exit 0" "$(grep -c '^exit=0$' <<<"$OUT")/$(jq -r '.metadata.labels["openagentix.io/servers-namespace"]' "$D/applied-ns.json")/$(jq -r '.metadata.labels["pod-security.kubernetes.io/enforce"]' "$D/applied-ns.json")" 1/openagentix/restricted
echo '{"metadata":{"name":"oa-servers","labels":{"openagentix.io/servers-namespace":"openagentix"}}}' > "$D/ns-oa-servers.json"
OUT=$(run 'sn_prepare_ns kubectl oa-servers openagentix')
t "a namespace with this release's marker: exit 0, labelled again for Pod Security" "$(grep -c '^exit=0$' <<<"$OUT")/$(grep -c '^kubectl label namespace oa-servers pod-security.kubernetes.io/enforce=restricted' <<<"$OUT")" 1/1
OUT=$(run 'sn_prepare_ns kubectl oa-servers other-release')
t "a namespace marked by another release: refused, exit 1" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'another release' <<<"$OUT")" 1/1
echo '{"metadata":{"name":"oa-servers","labels":{"pod-security.kubernetes.io/enforce":"baseline"}}}' > "$D/ns-oa-servers.json"
OUT=$(run 'sn_prepare_ns kubectl oa-servers openagentix')
t "an existing namespace with no marker: refused, exit 1, names the override, no label call" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'ALLOW_SERVERS_NAMESPACE_ADOPT=1' <<<"$OUT")/$(grep -c '^kubectl label' <<<"$OUT")" 1/1/0
OUT=$(ALLOW_SERVERS_NAMESPACE_ADOPT=1 run 'sn_prepare_ns kubectl oa-servers openagentix')
t "with the override and an empty namespace: exit 0, a NOTE with the Pod Security label it replaces, the marker is set" "$(grep -c '^exit=0$' <<<"$OUT")/$(grep -c 'NOTE.*enforce=baseline' <<<"$OUT")/$(grep -c '^kubectl label namespace oa-servers openagentix.io/servers-namespace=openagentix' <<<"$OUT")" 1/1/1
for what in pods secrets rbs sas; do
  rm -f "$D"/pods-* "$D"/secrets-oa-servers.json "$D"/rbs-* "$D"/sas-oa-servers.json
  case $what in
    pods) echo '{"items":[{"metadata":{"name":"stray-pod"}}]}' > "$D/pods-oa-servers.json";;
    secrets) echo '{"items":[{"metadata":{"name":"stray-secret"}}]}' > "$D/secrets-oa-servers.json";;
    rbs) echo '{"items":[{"metadata":{"name":"stray-binding"}}]}' > "$D/rbs-oa-servers.json";;
    sas) echo '{"items":[{"metadata":{"name":"default"}},{"metadata":{"name":"stray-account"}}]}' > "$D/sas-oa-servers.json";;
  esac
  OUT=$(ALLOW_SERVERS_NAMESPACE_ADOPT=1 run 'sn_prepare_ns kubectl oa-servers openagentix')
  t "with the override but the namespace holds $what: still refused, exit 1, no label call" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'stray' <<<"$OUT")/$(grep -c '^kubectl label' <<<"$OUT")" 1/1/0
done
rm -f "$D"/pods-* "$D"/secrets-oa-servers.json "$D"/rbs-* "$D"/sas-oa-servers.json
echo 'Error from server (Forbidden): namespaces "oa-servers" is forbidden' > "$D/apierr-ns"
OUT=$(run 'sn_prepare_ns kubectl oa-servers openagentix')
t "an API error reading the namespace: fails closed, nothing created" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c '^kubectl apply' <<<"$OUT")" 1/0
rm -f "$D/apierr-ns" "$D"/ns-*

echo "# nothing to borrow in the servers namespace, before the apply and after it"
rm -f "$D"/secrets-* "$D"/sas-* "$D"/rbs-*
echo '{"items":[{"metadata":{"name":"default"}},{"metadata":{"name":"osv-proxy-runner"}},{"metadata":{"name":"fetch-proxy-runner"}}]}' > "$D/sas-oa-servers.json"
echo "{\"items\":[$(rb osv-proxy-runner),$(rb fetch-proxy-runner)]}" > "$D/rbs-oa-servers.json"
echo '{"items":[{"metadata":{"name":"default"}},{"metadata":{"name":"osv-proxy-runner"}},{"metadata":{"name":"osv-sa"}}]}' > "$D/sas-oa-servers.json"
echo "{\"items\":[$(rb osv-proxy-runner)]}" > "$D/rbs-oa-servers.json"
t "the account of the server pod itself (osv-sa, made by the operator) is expected: exit 0" "$(run 'sn_check_borrow kubectl oa-servers osv' | grep -c '^exit=0$')" 1
echo '{"items":[{"metadata":{"name":"default"}},{"metadata":{"name":"osv-proxy-runner"}},{"metadata":{"name":"fetch-proxy-runner"}}]}' > "$D/sas-oa-servers.json"
echo "{\"items\":[$(rb osv-proxy-runner),$(rb fetch-proxy-runner)]}" > "$D/rbs-oa-servers.json"
t "only the expected runner accounts and bindings: exit 0" "$(run 'sn_check_borrow kubectl oa-servers fetch osv' | grep -c '^exit=0$')" 1
t "the same objects with no server expected (before the first apply): refused" "$(run 'sn_check_borrow kubectl oa-servers' | grep -c '^exit=1$')" 1
echo "{\"items\":[$(rb osv-proxy-runner)]}" > "$D/rbs-oa-servers.json"
echo '{"items":[{"metadata":{"name":"default"}},{"metadata":{"name":"osv-proxy-runner"}},{"metadata":{"name":"osv-sa"}}]}' > "$D/sas-oa-servers.json"
t "the exact binding of the runner (Role and subject of the same name in the namespace): exit 0" "$(run 'sn_check_borrow kubectl oa-servers osv' | grep -c '^exit=0$')" 1
for bad in "$(rb osv-sa)" "$(rb default)" "$(rb osv-proxy-runner ClusterRole)" "$(rb osv-proxy-runner Role osv-sa)" "$(rb osv-proxy-runner Role osv-proxy-runner ServiceAccount osv-sa)" "$(rb osv-proxy-runner Role osv-proxy-runner ServiceAccount osv-proxy-runner other-ns)" "$(rb osv-proxy-runner Role osv-proxy-runner User osv-proxy-runner)"; do
  echo "{\"items\":[$(rb osv-proxy-runner),$bad]}" > "$D/rbs-oa-servers.json"
  OUT=$(run 'sn_check_borrow kubectl oa-servers osv'); t "a binding that is not exactly the runner's ($(jq -r '[.metadata.name,.roleRef.kind,.roleRef.name,.subjects[0].kind,.subjects[0].name,.subjects[0].namespace]|join("/")' <<<"$bad")): exit 1" "$(grep -c '^exit=1$' <<<"$OUT")" 1
done
echo "{\"items\":[$(rb osv-proxy-runner | jq -c '.subjects += [{"kind":"ServiceAccount","name":"builder","namespace":"oa-servers"}]')]}" > "$D/rbs-oa-servers.json"
t "a binding with a second subject: exit 1" "$(run 'sn_check_borrow kubectl oa-servers osv' | grep -c '^exit=1$')" 1
echo "{\"items\":[$(rb osv-proxy-runner | jq -c 'del(.subjects)')]}" > "$D/rbs-oa-servers.json"
t "a binding with no subject: exit 1" "$(run 'sn_check_borrow kubectl oa-servers osv' | grep -c '^exit=1$')" 1
echo "{\"items\":[$(rb osv-proxy-runner)]}" > "$D/rbs-oa-servers.json"
echo '{"items":[{"metadata":{"name":"default"}},{"metadata":{"name":"osv-proxy-runner"}},{"metadata":{"name":"builder"}}]}' > "$D/sas-oa-servers.json"
OUT=$(run 'sn_check_borrow kubectl oa-servers osv')
t "a ServiceAccount that is not a runner account: exit 1, names it" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'builder' <<<"$OUT")" 1/1
echo '{"items":[{"metadata":{"name":"default"}}]}' > "$D/sas-oa-servers.json"
echo '{"items":[{"metadata":{"name":"cluster-admin-binding"}}]}' > "$D/rbs-oa-servers.json"
OUT=$(run 'sn_check_borrow kubectl oa-servers osv')
t "a RoleBinding that is not a runner binding: exit 1, names it" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'cluster-admin-binding' <<<"$OUT")" 1/1
rm -f "$D"/sas-* "$D"/rbs-*; echo '{"items":[{"metadata":{"name":"stray"}}]}' > "$D/secrets-oa-servers.json"
t "a Secret: exit 1" "$(run 'sn_check_borrow kubectl oa-servers osv' | grep -c '^exit=1$')" 1
rm -f "$D"/secrets-*

echo "# the value without a server, and the network policy that is off"
POL='{"kind":"NetworkPolicy","metadata":{"name":"openagentix-servers-default","namespace":"oa-servers"}}'
GRP='{"kind":"MCPGroup","metadata":{"name":"tools","namespace":"mcp-tools","annotations":{"openagentix.io/servers-namespace":"oa-servers"}}}'
t "the namespace is read from the value (the annotation of the group) when mcp.servers is empty" "$(run 'sn_ns <<<"$1"' "$GRP" | head -n 1)" oa-servers
OUT=$(run 'sn_note_noservers <<<"$1"' "$GRP")
t "the value set and no server: a NOTE that nothing moves" "$(grep -c 'NOTE.*mcp.servers is empty' <<<"$OUT")" 1
t "the value set with servers: no note" "$(run 'sn_note_noservers <<<"$1"' "$ON"$'\n'"$GRP" | grep -c NOTE)" 0
OUT=$(run 'sn_warn_nonetpol <<<"$1"' "$ON"$'\n'"$GRP")
t "the value set and no NetworkPolicy in the namespace: a WARNING that the proxies are reachable from the whole cluster" "$(grep -c 'WARNING' <<<"$OUT")/$(grep -c 'networkPolicy.enabled' <<<"$OUT")" 1/1
OUT=$(run 'sn_warn_nonetpol <<<"$1"' "$ON"$'\n'"$GRP"$'\n'"$POL")
t "with the policies: no warning" "$(grep -c 'WARNING' <<<"$OUT")" 0
t "the value off: no warning" "$(run 'sn_warn_nonetpol <<<"$1"' "$OFF" | grep -c WARNING)" 0

echo "# install.sh uses them"
t "install.sh makes the servers namespace with sn_prepare_ns and leaves it out of the generic namespace loop" "$(grep -c 'sn_prepare_ns "\$K" "\$SN_NS" "\$RELEASE"' install.sh)/$(grep -c '\$NAMESPACES' install.sh | awk '{print ($1>0)?1:0}')/$(grep -c '"\$ns" != "\${SN_NS:-}"' install.sh)" 1/1/1
t "install.sh checks that there is nothing to borrow before the apply and after it" "$(grep -c 'sn_check_borrow "\$K" "\$SN_NS"' install.sh)" 2
t "install.sh checks the accounts of the tools namespace and warns about a missing network policy" "$(grep -c 'sn_check_tools_accounts' install.sh)/$(grep -c 'sn_warn_nonetpol' install.sh)/$(grep -c 'sn_note_noservers' install.sh)" 1/1/1

echo "# no call reads a Secret's value (the check lists names with a read of the list, the account questions are can-i)"
t "no 'get secret <name>' and no jsonpath on a Secret in any call above" "$(grep -c 'get secret [a-z]\|get secret .*jsonpath' "$D/allcalls")" 0

echo "# plain English"
t "no em dash in the script or in this test" "$(grep -c $'\xe2\x80\x94' hack/servers-namespace-check.sh hack/ci/servers-namespace-check-test.sh | awk -F: '{s+=$2} END {print s+0}')" 0
exit $F
