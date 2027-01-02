#!/usr/bin/env bash
# Chart tests of ADR 0033 section 6 and Amendment 11: the registry seeded by content hash. Sourced by run.sh (it shares eq, q, count, docs, render_err and CHART).
# The chart computes the hash of every seeded version with Helm's sha256sum and toJson; the controller computes it with Go. The test runs the Go function (the command
# tools/oa-registry) over every rendered version object and compares, so the "unverified" note of the ADR (do Helm and Go write the same bytes) is settled by a run.
echo "# registry seeding (ADR 0033 section 6, Amendment 11)"
SEEDROOT="$(cd "$CHART/../.." && pwd)"
SEEDTMP=$(mktemp -d)
SEEDV=(-f "$CHART/tests/fixtures/registry-seeds-values.yaml")
if command -v go >/dev/null 2>&1 && (cd "$SEEDROOT/tools/oa-registry" && go build -o "$SEEDTMP/oa-registry" ./cmd/oa-registry) 2>"$SEEDTMP/build.err"; then
  OAREG="$SEEDTMP/oa-registry"
else
  bad "the Go function of the hash can be built (go and tools/oa-registry)" "a binary" "$(head -c 300 "$SEEDTMP/build.err" 2>/dev/null)${OAREG:-no go}"
  OAREG=""
fi

SD=$(docs "${SEEDV[@]}")
SKINDS='.kind=="ToolServer" or .kind=="ToolServerVersion" or .kind=="ToolProfile" or .kind=="ToolProfileVersion" or .kind=="RegistryApproval"'
eq "seeded: three tool servers' worth of entries become two servers, one endpoint and two profiles (a server no profile uses, and a profile that lists the knowledge base, are not seeded)" "$(q "$SD" '[.[]|select(.kind=="ToolServer" or .kind=="ToolProfile")|.kind+"/"+.metadata.name]|sort|join(",")')" "ToolProfile/cases,ToolProfile/lookup,ToolProfile/lookup-more,ToolServer/osv,ToolServer/records"
eq "seeded: one version and one approval for each item" "$(q "$SD" '[.[]|select(.kind=="ToolServerVersion" or .kind=="ToolProfileVersion")]|length'),$(q "$SD" '[.[]|select(.kind=="RegistryApproval")]|length')" "5,5"
eq "seeded: every object is in the platform namespace" "$(q "$SD" "[.[]|select($SKINDS)|.metadata.namespace]|unique|join(\",\")")" openagentix-system
eq "seeded: every object keeps on uninstall and is labelled as Helm's" "$(q "$SD" "[.[]|select($SKINDS)|select(.metadata.annotations[\"helm.sh/resource-policy\"]==\"keep\" and .metadata.labels[\"app.kubernetes.io/managed-by\"]==\"Helm\")]|length")" 15
eq "seeded: a version is named <item>.chart-<8 hex>" "$(q "$SD" '[.[]|select(.kind|test("Version$"))|.metadata.name|test("^[a-z0-9-]+\\.chart-[0-9a-f]{8}$")]|all')" true
eq "seeded: the version string in the spec is the last part of the name" "$(q "$SD" '[.[]|select(.kind|test("Version$"))|(.metadata.name|sub("^[^.]+\\.";""))==.spec.version]|all')" true
eq "seeded: publishedBy is the fixed name, whoever runs the installer" "$(q "$SD" '[.[]|select(.kind|test("Version$"))|.spec.publishedBy]|unique|join(",")')" "platform:chart"
eq "seeded: an approval is named chart-<the full hash>, approves that hash and is a platform approval" "$(q "$SD" '[.[]|select(.kind=="RegistryApproval")|select(.metadata.name=="chart-"+(.spec.subject.hash|sub("^sha256:";"")) and .spec.state=="Approved" and .spec.approver=={"platform":{}})]|length')" 5
eq "seeded: an approval names a version of the render and its kind" "$(q "$SD" '[.[]|select(.kind=="RegistryApproval")|.spec.subject.kind+"/"+.spec.subject.name]|sort|join(",")')" "$(q "$SD" '[.[]|select(.kind|test("Version$"))|.kind+"/"+.metadata.name]|sort|join(",")')"
eq "seeded: the server is an image by digest, the endpoint a remote with the header and the key of its Secret only" "$(q "$SD" '[.[]|select(.kind=="ToolServerVersion")|.spec.source|if .image then "image:"+(.image.reference|test("@sha256:[0-9a-f]{64}$")|tostring) else "remote:"+(.remote|[.url,.transport,.credential.header,.credential.key]|join(" ")) end]|sort|join("|")')" "image:true|remote:http://records.records-ns.svc.cluster.local:8080/mcp streamable-http Authorization value"
eq "seeded: a server lists the union of the tool names of the profiles that use it, as unknown effects, sorted" "$(q "$SD" '.[]|select(.kind=="ToolServerVersion" and .spec.toolServer=="osv")|.spec.tools|map(.name+":"+.effect)|join(",")')" "get_vulnerability:unknown,query_vulnerability:unknown"
eq "seeded: a profile pins the exact server version and its hash, in the platform namespace" "$(q "$SD" '. as $all|[.[]|select(.kind=="ToolProfileVersion")|.spec.servers[]|.toolServerVersion|select(.namespace=="openagentix-system")|. as $p|[$all[]|select(.kind=="ToolServerVersion" and .metadata.name==$p.name)|.kind]|length]|all(.==1)')" true
eq "seeded: a profile keeps the codeMode value and the tool list of the values" "$(q "$SD" '[.[]|select(.kind=="ToolProfileVersion")|.spec.toolProfile+":"+(.spec.codeMode|tostring)+":"+(.spec.servers[0].tools|join("+"))]|sort|join(",")')" "cases:false:list_cases+get_case,lookup-more:true:query_vulnerability,lookup:false:query_vulnerability+get_vulnerability"
eq "seeded: the render says which entries are not seeded, and why" "$(helm template openagentix "$CHART" -n openagentix-system "${SEEDV[@]}" | /usr/bin/grep -c '^# not seeded: mcp\.\(servers\[fetch\]\|profiles\[with-kb\]\):')" 2

echo "# registry seeding: the seed list and the origin list"
SCAT=$(q "$SD" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]|fromjson')
SPOL=$(q "$SD" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson')
eq "the catalog holds the full hash of every seeded version, sorted, and no other" "$(jq -c '.registry.seedHashes' <<<"$SCAT")" "$(q "$SD" '[.[]|select(.kind=="RegistryApproval")|.spec.subject.hash]|sort|tojson' | jq -c .)"
eq "the catalog names the seeded profiles (ADR 0033 Amendment 12), sorted: exactly the tool profiles the render made items of, so a profile that was not seeded is not in it" "$(jq -c '.registry.seedProfiles' <<<"$SCAT")" "$(q "$SD" '[.[]|select(.kind=="ToolProfile")|.metadata.name]|sort|tojson' | jq -c .)"
eq "a profile that lists the knowledge base is not in seedProfiles, so a string toolProfile of it stays on the catalog path" "$(jq -c '.registry.seedProfiles|index("with-kb")' <<<"$SCAT")" null
eq "the catalog file is the place of the list, not the policy file" "$(jq -c '.registry|has("seedHashes")' <<<"$SPOL")" false
eq "the origin of a seeded endpoint is in the catalog, next to the seed hashes (the default port of the scheme is left out, the path is not part of an origin)" "$(jq -c '.registry.seedOrigins' <<<"$SCAT")" '["http://records.records-ns.svc.cluster.local:8080"]'
eq "the operator's allowedRemoteOrigins is not touched by a seed: with seeds present and no value of the operator it is empty" "$(jq -c '.registry.allowedRemoteOrigins' <<<"$SPOL")" '[]'
OPSET='controlPlane.policy.registry.allowedRemoteOrigins={https://mcp.example,http://other.records-ns.svc.cluster.local:9090}'
eq "the operator's allowedRemoteOrigins is byte for byte the value of the operator, whatever is seeded (no derived origin, no sorting, no merge)" "$(q "$(docs "${SEEDV[@]}" --set "$OPSET")" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson|.registry.allowedRemoteOrigins|tojson')" '["https://mcp.example","http://other.records-ns.svc.cluster.local:9090"]'
eq "a seed origin the operator also listed stays in both lists, and the operator's list is still its own" "$(q "$(docs "${SEEDV[@]}" --set 'controlPlane.policy.registry.allowedRemoteOrigins={http://records.records-ns.svc.cluster.local:8080}')" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson|.registry.allowedRemoteOrigins|tojson')" '["http://records.records-ns.svc.cluster.local:8080"]'
eq "an endpoint on the default port of its scheme gets an origin without the port" "$(q "$(docs "${SEEDV[@]}" --set 'mcp.endpoints[0].url=http://records.records-ns.svc:80/mcp')" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]|fromjson|.registry.seedOrigins|join(",")')" "http://records.records-ns.svc"
eq "the control plane pod restarts when the seed list changes (the checksum follows the catalog)" "$([ "$(q "$SD" '.[]|select(.kind=="Deployment" and .metadata.name=="openagentix-control-plane")|.spec.template.metadata.annotations|tojson')" != "$(q "$(docs "${SEEDV[@]}" --set 'mcp.servers[0].port=8081')" '.[]|select(.kind=="Deployment" and .metadata.name=="openagentix-control-plane")|.spec.template.metadata.annotations|tojson')" ] && echo changed || echo same)" changed

echo "# registry seeding: the hash of the chart is the hash of the Go function"
# seedhashes <label> <docs json> <expected number of versions>: every rendered version object goes through the Go function
seedhashes() {
  local label=$1 d=$2 want=$3 n=0 same=0 suffix=0 line got nov
  while IFS= read -r line; do
    n=$((n+1))
    local h; h=$(jq -r '.hash' <<<"$line")
    got=$(jq '.obj' <<<"$line" | "$OAREG" hash - 2>&1)
    if [ "$got" = "$h" ]; then same=$((same+1)); else echo "       $label: the chart wrote $h, the Go function says $got"; fi
    nov=$(jq '.obj|del(.spec.version)' <<<"$line" | "$OAREG" hash - 2>&1 | sed 's/^sha256://' | cut -c1-8)
    if [ "chart-$nov" = "$(jq -r '.obj.spec.version' <<<"$line")" ]; then suffix=$((suffix+1)); else echo "       $label: the version of $(jq -r '.obj.metadata.name' <<<"$line") is not chart-$nov"; fi
  done < <(jq -c '. as $all|.[]|select(.kind|test("Version$"))|. as $v|{obj:$v, hash:($all[]|select(.kind=="RegistryApproval" and .spec.subject.name==$v.metadata.name and .spec.subject.kind==$v.kind)|.spec.subject.hash)}' <<<"$d" 2>/dev/null)
  eq "$label: the number of version objects that were checked" "$n" "$want"
  eq "$label: the Go function gives the hash that the chart wrote into the approval, for every version" "$same" "$want"
  eq "$label: the version string is the first 8 hex of the hash of the spec without the version, for every version" "$suffix" "$want"
}
if [ -n "$OAREG" ]; then
  seedhashes "values file (numbers are float64 in Helm)" "$SD" 5
  seedhashes "--set (numbers are int64 in Helm)" "$(docs "${SEEDV[@]}" --set mcp.servers[0].port=8081 --set mcp.endpoints[0].ingress.port=8081)" 5
  seedhashes "tool names with dots, dashes, underscores and capitals" "$(docs "${SEEDV[@]}" --set 'mcp.profiles[0].tools.osv={a.b-c_D,Z9}')" 5
  seedhashes "an endpoint url with a path and no port" "$(docs "${SEEDV[@]}" --set mcp.endpoints[0].url=https://records.records-ns.svc/a/b_c.d~e-f)" 5
else
  bad "the hash of the chart equals the hash of the Go function" "a comparison" "no Go function to compare with"
fi

echo "# registry seeding: a second install run with a changed seed value"
SD2=$(docs "${SEEDV[@]}" --set 'mcp.profiles[0].tools.osv={query_vulnerability}')
SDH() { q "$1" '[.[]|select(.kind=="RegistryApproval")|.spec.subject.hash]|sort|join(" ")'; }
eq "the same values render the same objects (a third run changes nothing)" "$(docs "${SEEDV[@]}" | jq -S -c . | shasum -a 256)" "$(echo "$SD" | jq -S -c . | shasum -a 256)"
OLDSERVER=$(q "$SD" '.[]|select(.kind=="ToolServerVersion" and .spec.toolServer=="osv")|.metadata.name')
NEWSERVER=$(q "$SD2" '.[]|select(.kind=="ToolServerVersion" and .spec.toolServer=="osv")|.metadata.name')
eq "a changed tool list gives the server a new version string (a version is never changed)" "$([ "$OLDSERVER" != "$NEWSERVER" ] && echo different || echo same)" different
eq "the new render has an approval for the new version, and none for the old one (Helm leaves the old ones in the cluster: keep)" "$(q "$SD2" "[.[]|select(.kind==\"RegistryApproval\" and .spec.subject.name==\"$NEWSERVER\")]|length"),$(q "$SD2" "[.[]|select(.metadata.name==\"$OLDSERVER\")]|length")" "1,0"
OLDH=$(q "$SD" '.[]|select(.kind=="RegistryApproval" and .spec.subject.name=="'"$OLDSERVER"'")|.spec.subject.hash')
NEWLIST=$(q "$SD2" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]|fromjson|.registry.seedHashes|join(" ")')
eq "the old server hash has left the seed list, and the new one is in it" "$(/usr/bin/grep -c "$OLDH" <<<"$NEWLIST")/$(/usr/bin/grep -c "$(q "$SD2" '.[]|select(.kind=="RegistryApproval" and .spec.subject.name=="'"$NEWSERVER"'")|.spec.subject.hash')" <<<"$NEWLIST")" "0/1"
eq "the profile that pins the server gets a new version too, because its pin holds the server hash" "$([ "$(q "$SD" '.[]|select(.kind=="ToolProfileVersion" and .spec.toolProfile=="lookup")|.metadata.name')" != "$(q "$SD2" '.[]|select(.kind=="ToolProfileVersion" and .spec.toolProfile=="lookup")|.metadata.name')" ] && echo different || echo same)" different
eq "a profile of an unchanged server keeps its version (the cases profile and the endpoint)" "$(q "$SD" '.[]|select(.kind=="ToolProfileVersion" and .spec.toolProfile=="cases")|.metadata.name')" "$(q "$SD2" '.[]|select(.kind=="ToolProfileVersion" and .spec.toolProfile=="cases")|.metadata.name')"
# what the controller does with the old version (Retired, never served again, its string never reused) is the decision logic of the registry package, run by
# services/control-plane/internal/registryctl (TestASeededVersionLeftOutOfTheSeedListIsRetired) and registry (TestSeededVersions...)

echo "# registry seeding: what is refused"
eq "no platform approver identity: refused, and the message names the value and the command that finds the name" "$(render_err "${SEEDV[@]}" --set 'controlPlane.policy.registry.platformApproverIdentities=null' | /usr/bin/grep -c 'kubectl auth whoami')" 1
eq "an image by tag is refused, with the way out" "$(render_err "${SEEDV[@]}" --set mcp.servers[0].image=ghcr.io/stackloklabs/osv-mcp/server:0.2.1 | /usr/bin/grep -c 'image by digest only')" 1
eq "a tag next to the digest is refused (the schema of the version has one form)" "$(render_err "${SEEDV[@]}" --set mcp.servers[0].image=ghcr.io/stackloklabs/osv-mcp/server:0.2.1@sha256:480569fef607f85bc02217ffbf0c5b87a4cd38e2c20712b5a348a7386d0cfd03 | /usr/bin/grep -c 'image by digest only')" 1
eq "a seeded server port above 65535 is refused at render, naming the entry" "$(render_err "${SEEDV[@]}" --set mcp.servers[0].port=70000 | /usr/bin/grep -c 'mcp.servers\[osv\].*port')" 1
eq "a seeded server port of 0 is refused" "$(render_err "${SEEDV[@]}" --set mcp.servers[0].port=0 | /usr/bin/grep -c 'mcp.servers\[osv\].*port')" 1
eq "a seeded server port that is not a whole number is refused" "$(render_err "${SEEDV[@]}" --set mcp.servers[0].port=80.5 | /usr/bin/grep -c 'mcp.servers\[osv\].*port')" 1
eq "a seeded server port of 65535 renders" "$([ -z "$(render_err "${SEEDV[@]}" --set mcp.servers[0].port=65535)" ] && echo rendered || echo failed)" rendered
eq "an endpoint url with a port above 65535 is refused at render" "$(render_err "${SEEDV[@]}" --set 'mcp.endpoints[0].url=http://records.records-ns.svc:70000/mcp' | /usr/bin/grep -c 'mcp.endpoints\[records\].*port')" 1
eq "an endpoint url with a port that has a leading zero is refused at render (Helm would read it as octal and Go as decimal)" "$(render_err "${SEEDV[@]}" --set 'mcp.endpoints[0].url=http://records.records-ns.svc:010/mcp' | /usr/bin/grep -c 'mcp.endpoints\[records\].*port.*plain')" 1
eq "an endpoint url with a port of 0 is refused" "$(render_err "${SEEDV[@]}" --set 'mcp.endpoints[0].url=http://records.records-ns.svc:0/mcp' | /usr/bin/grep -c 'mcp.endpoints\[records\].*port')" 1
eq "an endpoint url with a port that is not plain digits is refused" "$(render_err "${SEEDV[@]}" --set 'mcp.endpoints[0].url=http://records.records-ns.svc:80a/mcp' | /usr/bin/grep -c 'mcp.endpoints\[records\].*port')" 1
eq "an endpoint url with an empty port is refused" "$(render_err "${SEEDV[@]}" --set 'mcp.endpoints[0].url=http://records.records-ns.svc:/mcp' | /usr/bin/grep -c 'mcp.endpoints\[records\].*port')" 1
eq "an endpoint url with a port of 65535 and one with no port render" "$([ -z "$(render_err "${SEEDV[@]}" --set 'mcp.endpoints[0].url=http://records.records-ns.svc:65535/mcp')" ] && [ -z "$(render_err "${SEEDV[@]}" --set 'mcp.endpoints[0].url=http://records.records-ns.svc/mcp')" ] && echo rendered || echo failed)" rendered
eq "an image by tag of a server that no profile uses is not a problem (it is not seeded)" "$([ -z "$(render_err "${SEEDV[@]}" --set mcp.servers[1].image=ghcr.io/stackloklabs/gofetch/server:2.0.1)" ] && echo rendered || echo failed)" rendered
eq "registry on with nothing to seed renders, and needs no identity (the seed list is empty)" "$([ -z "$(render_err --set controlPlane.enabled=true --set controlPlane.registry.enabled=true --set mcp.virtual.ownServiceAccounts=true --set mcp.serversNamespace=mcp-servers)" ] && echo rendered || echo failed)" rendered
eq "registry on with nothing to seed: the catalog holds an empty list, as a list" "$(q "$(docs --set controlPlane.enabled=true --set controlPlane.registry.enabled=true --set mcp.virtual.ownServiceAccounts=true --set mcp.serversNamespace=mcp-servers)" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]|fromjson|.registry|tojson')" '{"seedHashes":[],"seedOrigins":[],"seedProfiles":[]}'
eq "registry off: no seeded object, no registry key in the catalog (the default render is byte-identical, see above)" "$(q "$(docs "${SEEDV[@]}" --set controlPlane.registry.enabled=false)" "[.[]|select($SKINDS)]|length"),$(q "$(docs "${SEEDV[@]}" --set controlPlane.registry.enabled=false)" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]|fromjson|has("registry")')" "0,false"
rm -rf "$SEEDTMP"
