#!/usr/bin/env bash
# Chart tests of ADR 0031 Amendment 1 (issue #229): mcp.serversNamespace, the MCPServer objects of mcp.servers in a namespace of their own and an MCPServerEntry of the
# same name in the tools namespace. Sourced by run.sh (it shares eq, q, count, docs, render_err and the variables CHART, REPO, RC, RCDEMO, GKAPI). Every check here was
# written before the chart code and failed first (see the pull request).
echo "# servers namespace (ADR 0031 Amendment 1): mcp.serversNamespace, empty by default"
SX="$(dirname "$0")/.sn-values.yaml"
SX2="$(dirname "$0")/.sn-values2.yaml"
# One install with every kind of tool server (the shared one, a profile, a -workload variant, a profile on the diagnostics group that lists osv through diagnostics.allowWith,
# a profile on an endpoint group) so the peers of the policies are checked in every shape.
cat > "$SX" <<YAML
controlPlane:
  enabled: true
  apiServerCIDRs: [172.18.0.0/24]
  policy:
    allowedRuntimes: [builtin, container]
    runtimes:
      container:
        images: [registry.local/oa/]
  containerAgents:
    enabled: true
    toolProfiles: [lookup]
governance:
  a2a:
    enabled: true
notify:
  enabled: true
diagnostics:
  enabled: true
  allowDefinitions: true
  apiServerCIDRs: [172.18.0.0/24]
  allowWith:
    osv: [query_vulnerability]
  cluster:
    enabled: true
    logNamespaces: [rca-demo]
    statusNamespaces: [openagentix-knowledge, kagent]
mcp:
  endpoints:
    - name: records
      url: http://records.records-ns.svc.cluster.local:8080/mcp
      group: disputes
      auth:
        header: {name: Authorization, secret: {name: records-mcp-auth, key: value}}
      ingress:
        podSelector: {app: records}
        port: 8080
  profiles:
    - name: disputes
      codeMode: false
      tools:
        records: [get_case]
        knowledge: [kb_search]
    - name: lookup
      codeMode: false
      tools:
        osv: [query_vulnerability]
    - name: rca
      codeMode: false
      tools:
        cluster-read: [pods_list_in_namespace]
        osv: [query_vulnerability]
YAML
SA=(-f "$SX" --set diagnostics.allowAnyApiServerAddress=true)
SNS=oa-servers
SON=("${SA[@]}" --set "mcp.serversNamespace=$SNS")
sv() { yq -y "$1" "$SX" > "$SX2"; }     # sv <jq filter>: the values with one edit in $SX2
ser() { local d=$1 s=$2; shift 2; eq "$d" "$(render_err "$@" | /usr/bin/grep -cF -- "$s")" 1; }
h256() { helm template openagentix "$CHART" -n openagentix-system "$@" 2>&1 | shasum -a 256; }

eq "default: serversNamespace is empty" "$(yq -c '.mcp.serversNamespace' "$CHART/values.yaml")" '""'
echo "# servers namespace: empty renders byte for byte what it did before"
eq "default render = render with the value empty" "$(h256 --set mcp.serversNamespace=)" "$(h256)"
eq "quick start render = render with the value empty" "$(h256 -f "$RC/quickstart/values.yaml" --set mcp.serversNamespace=)" "$(h256 -f "$RC/quickstart/values.yaml")"
eq "full demo render = render with the value empty" "$(h256 "${RCDEMO[@]}" $GKAPI --set mcp.serversNamespace=)" "$(h256 "${RCDEMO[@]}" $GKAPI)"
eq "every-kind render = render with the value empty" "$(h256 "${SA[@]}" --set mcp.serversNamespace=)" "$(h256 "${SA[@]}")"
# Against main: OA_BASELINE_CHART names a copy of the chart as it is on main (it ran in CI once, for the pull request of this feature, on an earlier commit; no CI step keeps it, because a pull request may change the default render on purpose; by hand:
# git archive origin/main charts/openagentix | tar -x -C <dir>, then OA_BASELINE_CHART=<dir>/charts/openagentix). With the value unset the default, quick start and full demo
# renders must be byte for byte those of main. Without the variable these three checks are skipped and say so.
if [ -n "${OA_BASELINE_CHART:-}" ]; then
  bh() { local c=$1; shift; helm template openagentix "$c" -n openagentix-system "$@" 2>&1 | shasum -a 256; }
  eq "default render is byte for byte the render of main (OA_BASELINE_CHART)" "$(bh "$CHART")" "$(bh "$OA_BASELINE_CHART")"
  eq "quick start render is byte for byte the render of main (OA_BASELINE_CHART)" "$(bh "$CHART" -f "$RC/quickstart/values.yaml")" "$(bh "$OA_BASELINE_CHART" -f "$RC/quickstart/values.yaml")"
  eq "full demo render is byte for byte the render of main (OA_BASELINE_CHART)" "$(bh "$CHART" "${RCDEMO[@]}" $GKAPI)" "$(bh "$OA_BASELINE_CHART" "${RCDEMO[@]}" $GKAPI)"
else
  echo "  skip the three checks against the render of main: OA_BASELINE_CHART is not set"
fi
SOFF=$(docs "${SA[@]}")
eq "off: both MCPServers are in the tools namespace and in the shared group" "$(q "$SOFF" '[.[]|select(.kind=="MCPServer")|.metadata.namespace+"/"+.metadata.name+" "+.spec.groupRef.name]|sort|join(",")')" "mcp-tools/fetch tools,mcp-tools/osv tools"
eq "off: no object in a servers namespace, no NetworkPolicy openagentix-servers-*" "$(count "$SOFF" '.kind=="NetworkPolicy" and (.metadata.name|startswith("openagentix-servers-"))')" 0
eq "off: no entry named fetch or osv, no auth config fetch-noauth or osv-noauth" "$(count "$SOFF" '((.kind=="MCPServerEntry" and (.metadata.name=="fetch" or .metadata.name=="osv")) or (.kind=="MCPExternalAuthConfig" and (.metadata.name=="fetch-noauth" or .metadata.name=="osv-noauth")))')" 0

echo "# servers namespace: on"
SNON=$(docs "${SON[@]}")
eq "on: the every-kind values render" "$([ -z "$(render_err "${SON[@]}")" ] && echo rendered || echo failed)" rendered
eq "on: no MCPServer in the tools namespace" "$(count "$SNON" '.kind=="MCPServer" and .metadata.namespace=="mcp-tools"')" 0
eq "on: both MCPServers are in $SNS" "$(q "$SNON" '[.[]|select(.kind=="MCPServer")|.metadata.namespace+"/"+.metadata.name]|sort|join(",")')" "$SNS/fetch,$SNS/osv"
eq "on: an MCPServer has no groupRef (a group and its servers share a namespace)" "$(count "$SNON" '.kind=="MCPServer" and (.spec|has("groupRef"))')" 0
eq "on: the MCPServers keep image, transport, ports and resources" "$(q "$SNON" '[.[]|select(.kind=="MCPServer")|.spec|[.image,.transport,.proxyPort,.mcpPort,(.resources.limits.memory)]|join(" ")]|sort|join(",")')" "$(q "$SOFF" '[.[]|select(.kind=="MCPServer")|.spec|[.image,.transport,.proxyPort,.mcpPort,(.resources.limits.memory)]|join(" ")]|sort|join(",")')"
eq "on: one entry per server in the tools namespace, with the server's name, in the shared group" "$(q "$SNON" '[.[]|select(.kind=="MCPServerEntry" and (.metadata.name=="fetch" or .metadata.name=="osv"))|.metadata.namespace+"/"+.metadata.name+" "+.spec.groupRef.name]|sort|join(",")')" "mcp-tools/fetch tools,mcp-tools/osv tools"
eq "on: the entry points at mcp-<name>-proxy in $SNS on the proxy port, same transport, private address allowed" "$(q "$SNON" '[.[]|select(.kind=="MCPServerEntry" and (.metadata.name=="fetch" or .metadata.name=="osv"))|[.metadata.name,.spec.remoteUrl,.spec.transport,(.spec.allowPrivateEndpoint|tostring)]|join(" ")]|sort|join(",")')" "fetch http://mcp-fetch-proxy.$SNS.svc.cluster.local:8080/mcp streamable-http true,osv http://mcp-osv-proxy.$SNS.svc.cluster.local:8080/mcp streamable-http true"
eq "on: each entry has an unauthenticated auth config <name>-noauth in the tools namespace" "$(q "$SNON" '[.[]|select(.kind=="MCPExternalAuthConfig" and (.metadata.name=="fetch-noauth" or .metadata.name=="osv-noauth"))|.metadata.namespace+"/"+.metadata.name+" "+.spec.type]|sort|join(",")')/$(q "$SNON" '[.[]|select(.kind=="MCPServerEntry" and (.metadata.name=="fetch" or .metadata.name=="osv"))|.spec.externalAuthConfigRef.name]|sort|join(",")')" "mcp-tools/fetch-noauth unauthenticated,mcp-tools/osv-noauth unauthenticated/fetch-noauth,osv-noauth"
eq "on: the entries carry no header and no Secret reference" "$(count "$SNON" '.kind=="MCPServerEntry" and (.metadata.name=="fetch" or .metadata.name=="osv") and (.spec|has("headerForward"))')" 0
eq "on: nothing but the servers, their policies stay in $SNS (no Secret, ConfigMap, ServiceAccount, Role, Deployment)" "$(q "$SNON" '[.[]|select(.metadata.namespace=="'"$SNS"'")|.kind]|unique|sort|join(",")')" "MCPServer,NetworkPolicy"
eq "on: no Secret and no reference to a Secret in an object of $SNS" "$(q "$SNON" '[.[]|select(.metadata.namespace=="'"$SNS"'")|tojson|select(test("secret";"i"))]|length')" 0
eq "on: the group, the shared tool server and the profiles are where they were" "$(q "$SNON" '[.[]|select((.kind=="MCPGroup" or .kind=="VirtualMCPServer"))|.kind+"/"+.metadata.namespace+"/"+.metadata.name]|sort|join(",")')" "$(q "$SOFF" '[.[]|select((.kind=="MCPGroup" or .kind=="VirtualMCPServer"))|.kind+"/"+.metadata.namespace+"/"+.metadata.name]|sort|join(",")')"
eq "on: every profile filter is unchanged (the entry has the server's name)" "$(q "$SNON" '[.[]|select(.kind=="VirtualMCPServer")|.spec.config.aggregation.tools]|tojson' | shasum -a 256)" "$(q "$SOFF" '[.[]|select(.kind=="VirtualMCPServer")|.spec.config.aggregation.tools]|tojson' | shasum -a 256)"
eq "on: the mirror entry osv-diagnostics (diagnostics.allowWith) points at the proxy in $SNS" "$(q "$SNON" '.[]|select(.kind=="MCPServerEntry" and .metadata.name=="osv-diagnostics")|.spec.remoteUrl')" "http://mcp-osv-proxy.$SNS.svc.cluster.local:8080/mcp"
eq "off: the mirror entry osv-diagnostics points at the proxy in the tools namespace (as before)" "$(q "$SOFF" '.[]|select(.kind=="MCPServerEntry" and .metadata.name=="osv-diagnostics")|.spec.remoteUrl')" "http://mcp-osv-proxy.mcp-tools.svc.cluster.local:8080/mcp"
eq "on: the rest of the render is unchanged apart from the servers, the entries, the auth configs, the mirror URL and the policies of $SNS" "$(q "$SNON" '[.[]|select((.metadata.namespace=="'"$SNS"'" or ((.kind=="MCPServerEntry" or .kind=="MCPExternalAuthConfig") and (.metadata.name=="fetch" or .metadata.name=="osv" or .metadata.name=="fetch-noauth" or .metadata.name=="osv-noauth")))|not)|if (.kind=="MCPServerEntry" and .metadata.name=="osv-diagnostics") then del(.spec.remoteUrl) elif .kind=="MCPGroup" then del(.metadata.annotations) else . end]|map(select(.kind!="ValidatingAdmissionPolicy" and (.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog"|not)) | if .kind=="Deployment" then del(.spec.template.metadata.annotations["checksum/catalog"]) else . end)|tojson' | shasum -a 256)" "$(q "$SOFF" '[.[]|select(.kind!="MCPServer")|if (.kind=="MCPServerEntry" and .metadata.name=="osv-diagnostics") then del(.spec.remoteUrl) else . end]|map(select(.kind!="ValidatingAdmissionPolicy" and (.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog"|not)) | if .kind=="Deployment" then del(.spec.template.metadata.annotations["checksum/catalog"]) else . end)|tojson' | shasum -a 256)"

eq "on: the shared group carries the value itself (the installer reads it, also when mcp.servers is empty)" "$(q "$SNON" '.[]|select(.kind=="MCPGroup" and .metadata.name=="tools")|.metadata.annotations["openagentix.io/servers-namespace"]')" "$SNS"
eq "on with mcp.servers empty: the group still carries the value, no MCPServer is rendered" "$(q "$(docs --set mcp.serversNamespace=oa-servers --set-json 'mcp.servers=[]' --set-json 'mcp.profiles=[]')" '[.[]|select(.kind=="MCPGroup" and .metadata.name=="tools")|.metadata.annotations["openagentix.io/servers-namespace"]]|join(",")')/$(count "$(docs "${SON[@]}" --set-json 'mcp.servers=[]')" '.kind=="MCPServer"')" "$SNS/0"
eq "off: the group has no annotations of this kind" "$(q "$SOFF" '[.[]|select(.kind=="MCPGroup" and .metadata.name=="tools")|.metadata.annotations]|map(select(.!=null))|length')" 0
eq "on: the catalog of the controller carries the servers namespace (an egress host inside it is refused)" "$(q "$SNON" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]|fromjson|.namespaces.servers')" "$SNS"
eq "off: the catalog has no such key" "$(q "$SOFF" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]|fromjson|.namespaces|has("servers")')" false
eq "on: the admission guard of the egress hosts lists the servers namespace" "$(q "$SNON" '[.[]|select(.kind=="ValidatingAdmissionPolicy")|tojson|select(contains("'"$SNS"'"))]|length|. > 0')" true
eq "off: no admission policy names it" "$(q "$SOFF" '[.[]|select(.kind=="ValidatingAdmissionPolicy")|tojson|select(contains("'"$SNS"'"))]|length')" 0
echo "# servers namespace: the network policies (ingress only)"
eq "on: the policies of $SNS are a default deny and two per server" "$(q "$SNON" '[.[]|select(.kind=="NetworkPolicy" and .metadata.namespace=="'"$SNS"'")|.metadata.name]|sort|join(",")')" "openagentix-servers-default,openagentix-servers-proxy-fetch,openagentix-servers-proxy-osv,openagentix-servers-server-fetch,openagentix-servers-server-osv"
eq "on: the default deny selects every pod and is for ingress only, with no rule" "$(q "$SNON" '.[]|select(.kind=="NetworkPolicy" and .metadata.name=="openagentix-servers-default")|[(.spec.podSelector|tojson),(.spec.policyTypes|tojson),(.spec.ingress|tojson)]|join(" ")')" '{} ["Ingress"] null'
eq "on: no policy of the platform has an egress rule or the type Egress in $SNS" "$(q "$SNON" '[.[]|select(.kind=="NetworkPolicy" and .metadata.namespace=="'"$SNS"'")|select((.spec.policyTypes|index("Egress")!=null) or (.spec|has("egress")))]|length')" 0
eq "on: no egress policy selects a tool server of the shared group or the server pods (the render has the same egress policies as off)" "$(q "$SNON" '[.[]|select(.kind=="NetworkPolicy" and (.spec.policyTypes|index("Egress")!=null))|.metadata.namespace+"/"+.metadata.name+" "+(.spec|tojson)]|sort|tojson' | shasum -a 256)" "$(q "$SOFF" '[.[]|select(.kind=="NetworkPolicy" and (.spec.policyTypes|index("Egress")!=null))|.metadata.namespace+"/"+.metadata.name+" "+(.spec|tojson)]|sort|tojson' | shasum -a 256)"
PEERS='[.spec.ingress[].from[]|if .podSelector.matchLabels["toolhive-name"]!=null then .namespaceSelector.matchLabels["kubernetes.io/metadata.name"]+"/"+.podSelector.matchLabels["app"]+"/"+.podSelector.matchLabels["toolhive-name"] else "ns:"+.namespaceSelector.matchLabels["kubernetes.io/metadata.name"] end]|sort|join(" ")'
eq "on: the proxy of fetch admits exactly the shared tool server, the profiles on the shared group and their -workload variants, and the operator namespace" "$(q "$SNON" ".[]|select(.kind==\"NetworkPolicy\" and .metadata.name==\"openagentix-servers-proxy-fetch\")|$PEERS")" "mcp-tools/virtualmcpserver/tools mcp-tools/virtualmcpserver/tools-lookup mcp-tools/virtualmcpserver/tools-lookup-workload ns:toolhive-system"
eq "on: the proxy of osv also admits the profile on the diagnostics group (osv is in diagnostics.allowWith), not the endpoint group's" "$(q "$SNON" ".[]|select(.kind==\"NetworkPolicy\" and .metadata.name==\"openagentix-servers-proxy-osv\")|$PEERS")" "mcp-tools/virtualmcpserver/tools mcp-tools/virtualmcpserver/tools-lookup mcp-tools/virtualmcpserver/tools-lookup-workload mcp-tools/virtualmcpserver/tools-rca ns:toolhive-system"
eq "on: a proxy policy selects the proxy pods of its server and admits only the proxy port" "$(q "$SNON" '.[]|select(.kind=="NetworkPolicy" and .metadata.name=="openagentix-servers-proxy-osv")|(.spec.podSelector.matchLabels|tojson)+" "+(.spec.ingress|map(.ports|tojson)|join(","))')" '{"app":"mcpserver","toolhive-name":"osv"} [{"protocol":"TCP","port":8080}]'
eq "on: a server pod admits only the proxy pods of the same server" "$(q "$SNON" '.[]|select(.kind=="NetworkPolicy" and .metadata.name=="openagentix-servers-server-osv")|(.spec.podSelector.matchLabels|tojson)+" "+(.spec.ingress|tojson)')" '{"statefulset.kubernetes.io/pod-name":"osv-0"} [{"from":[{"podSelector":{"matchLabels":{"app":"mcpserver","toolhive-name":"osv"}}}]}]'
eq "on: no peer of any policy of $SNS is a namespace selector with no pod selector, but the operator namespace" "$(q "$SNON" '[.[]|select(.kind=="NetworkPolicy" and .metadata.namespace=="'"$SNS"'")|.spec.ingress[]?.from[]?|select(.podSelector==null)|.namespaceSelector.matchLabels["kubernetes.io/metadata.name"]]|unique|join(",")')" "toolhive-system"
eq "networkPolicy.enabled=false with the value on renders no policy in $SNS" "$(count "$(docs "${SON[@]}" --set networkPolicy.enabled=false)" '.kind=="NetworkPolicy" and .metadata.namespace=="'"$SNS"'"')" 0
eq "the existing default policy of the tools namespace is unchanged by the value" "$(q "$SNON" '.[]|select(.kind=="NetworkPolicy" and .metadata.name=="openagentix-mcp-tools-default")|.spec|tojson')" "$(q "$SOFF" '.[]|select(.kind=="NetworkPolicy" and .metadata.name=="openagentix-mcp-tools-default")|.spec|tojson')"

echo "# servers namespace: the refusals"
ser "the tools namespace is refused" "mcp.serversNamespace \"mcp-tools\" is the tools namespace" "${SA[@]}" --set mcp.serversNamespace=mcp-tools
ser "a platform namespace of the values (knowledge.namespace) is refused" "mcp.serversNamespace \"openagentix-knowledge\" is a platform or system namespace" "${SA[@]}" --set mcp.serversNamespace=openagentix-knowledge
ser "the release namespace is refused" "mcp.serversNamespace \"openagentix-system\"" "${SA[@]}" --set mcp.serversNamespace=openagentix-system
ser "default is refused" "mcp.serversNamespace \"default\"" "${SA[@]}" --set mcp.serversNamespace=default
ser "kube-system is refused" "mcp.serversNamespace \"kube-system\"" "${SA[@]}" --set mcp.serversNamespace=kube-system
ser "a kube- namespace is refused" "is a system namespace" "${SA[@]}" --set mcp.serversNamespace=kube-servers
ser "the namespace of an endpoint is refused" "is the namespace of an entry of mcp.endpoints" "${SA[@]}" --set mcp.serversNamespace=records-ns
# hardening: a namespace that holds workload identities (callers of the A2A gate) or that the diagnostics tools read is not a namespace for the servers
SNCAL='governance.a2a.callers=[{"name":"ci-smoke","serviceAccount":{"namespace":"ci","name":"smoke"},"agents":["assistant"],"userId":{"exact":"ci:smoke"}}]'
ser "the namespace of an A2A caller (governance.a2a.callers[].serviceAccount.namespace) is refused" "holds workload identities or is read by the diagnostics tools" "${SA[@]}" --set-json "$SNCAL" --set mcp.serversNamespace=ci
ser "the namespace of an extra A2A caller (networkPolicy.extraA2ACallers[].namespace) is refused" "holds workload identities or is read by the diagnostics tools" "${SA[@]}" --set-json "$SNCAL" --set-json 'networkPolicy.extraA2ACallers=[{"namespace":"ci"}]' --set mcp.serversNamespace=ci
ser "a diagnostics log namespace (diagnostics.cluster.logNamespaces) is refused" "holds workload identities or is read by the diagnostics tools" "${SA[@]}" --set mcp.serversNamespace=rca-demo
ser "a diagnostics status namespace (diagnostics.cluster.statusNamespaces) is refused" "holds workload identities or is read by the diagnostics tools" "${SA[@]}" --set-json 'diagnostics.cluster.statusNamespaces=["openagentix-knowledge","kagent","zz-status"]' --set mcp.serversNamespace=zz-status
eq "the same caller namespace is not refused for the servers namespace when the value is off" "$([ -z "$(render_err "${SA[@]}" --set-json "$SNCAL")" ] && echo rendered || echo failed)" rendered
ser "a namespace value that is new in the values (zzz.extraNamespace) is refused at once: the list is built from the values" "mcp.serversNamespace \"zz-ns\" is a platform or system namespace" "${SA[@]}" --set zzz.extraNamespace=zz-ns --set mcp.serversNamespace=zz-ns
ser "a name that is not a namespace name is refused" "is not a namespace name" "${SA[@]}" --set mcp.serversNamespace=Not_A_Name
ser "a number is refused" "mcp.serversNamespace must be a namespace name or empty" "${SA[@]}" --set mcp.serversNamespace=7
ser "null is refused" "mcp.serversNamespace must be a namespace name or empty, got null" "${SA[@]}" --set mcp.serversNamespace=null
ser "a value with mcp.enabled=false is refused" "mcp.serversNamespace needs mcp.enabled=true" --set mcp.enabled=false --set knowledge.enabled=false --set "mcp.serversNamespace=$SNS"
ser "a server transport that an entry cannot carry is refused" "needs streamable-http or sse" "${SON[@]}" --set-json 'mcp.servers=[{"name":"fetch","image":"x","transport":"stdio"}]'
ser "an endpoint whose URL names the servers namespace (short .svc form) is refused too; the servers check runs first, so its message shows" "is the namespace of an entry of mcp.endpoints" -f "$SX" --set diagnostics.allowAnyApiServerAddress=true --set "mcp.serversNamespace=$SNS" --set "mcp.endpoints[0].url=http://records.$SNS.svc:8080/mcp"
ser "an agent egress origin inside the servers namespace is refused (an unauthenticated proxy around the profile)" "is inside the servers namespace \"$SNS\"" "${SON[@]}" --set 'controlPlane.policy.egress.allowedOrigins={http://mcp-osv-proxy.'"$SNS"'.svc.cluster.local:8080}'
ser "an in-cluster egress destination inside the servers namespace is refused" "is inside the servers namespace \"$SNS\"" "${SON[@]}" --set 'controlPlane.policy.egress.inClusterDestinations={mcp-osv-proxy.'"$SNS"'.svc:8080}'
eq "the same egress origin is not refused for the servers namespace when the value is off (the namespace name means nothing then)" "$(render_err "${SA[@]}" --set 'controlPlane.policy.egress.allowedOrigins={http://mcp-osv-proxy.'"$SNS"'.svc.cluster.local:8080}' | /usr/bin/grep -c 'servers namespace')" 0

echo "# servers namespace: the warning of NOTES.txt (rendered from a copy of the chart as a plain template)"
NC=$(mktemp -d)
cp -R "$CHART" "$NC/chart"
{ echo '{{- define "oa.notesCopy" -}}'; cat "$NC/chart/templates/NOTES.txt"; echo '{{- end -}}'; echo 'notes: {{ include "oa.notesCopy" . | toJson }}'; } > "$NC/chart/templates/notes-copy.yaml"
rm "$NC/chart/templates/NOTES.txt"
snotes() { helm template openagentix "$NC/chart" -n openagentix-system --show-only templates/notes-copy.yaml "$@" 2>&1; }
N=$(snotes "${SA[@]}")
eq "off with credentials: the warning names the servers, the tools namespace and the header Secret" "$(printf '%s' "$N" | /usr/bin/grep -c 'WARNING: mcp.serversNamespace is empty. The proxy runners of mcp.servers (fetch, osv) can create pods in the namespace mcp-tools')/$(printf '%s' "$N" | /usr/bin/grep -c 'records-mcp-auth (header of the endpoint records)')" "1/1"
eq "off with credentials: the warning says to restart the tool servers by hand with Helm alone" "$(printf '%s' "$N" | /usr/bin/grep -c 'restart the')" 1
eq "on: no warning about the servers namespace" "$(snotes "${SON[@]}" | /usr/bin/grep -c 'mcp.serversNamespace is empty')" 0
eq "on with networkPolicy.enabled=false: the warning says every pod can call the proxies" "$(snotes --set mcp.serversNamespace=oa-servers --set networkPolicy.enabled=false | /usr/bin/grep -c 'WARNING: mcp.serversNamespace is set and networkPolicy.enabled is false')" 1
eq "on with the network policies: no such warning" "$(snotes "${SON[@]}" | /usr/bin/grep -c 'networkPolicy.enabled is false')" 0
eq "off with networkPolicy.enabled=false: no such warning" "$(snotes --set networkPolicy.enabled=false | /usr/bin/grep -c 'mcp.serversNamespace is set and networkPolicy.enabled is false')" 0
eq "off with no credential in the install (the default values): no warning" "$(snotes | /usr/bin/grep -c 'mcp.serversNamespace is empty')" 0
rm -rf "$NC"
rm -f "$SX" "$SX2"   # no trap: each sourced test file would replace the trap of the one before
