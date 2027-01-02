#!/usr/bin/env bash
# Chart tests of ADR 0033, slice 1: the registry kinds, their admission guard and their Roles (controlPlane.registry). Sourced by run.sh (it shares eq, q, count,
# docs, render_err, CP9, CPSVC and CHART). The guard's expressions are EXECUTED by hack/ci/guardtest (make test-guard), not only rendered here.
echo "# registry (ADR 0033, slice 1): off by default"
RGV=(-f "$CHART/tests/fixtures/registry-base-values.yaml" --set controlPlane.registry.enabled=true --set mcp.virtual.ownServiceAccounts=true --set mcp.serversNamespace=mcp-servers)
RGKINDS='toolservers toolserverversions toolprofiles toolprofileversions registryapprovals'
eq "registry defaults: off, no served namespace"            "$(yq -c '.controlPlane.registry|[.enabled,.namespaces]' "$CHART/values.yaml")" '[false,[]]'
eq "policy.registry defaults: mode self, no identity, empty deny list" "$(yq -c '.controlPlane.policy.registry|[.approval.defaultMode,.approval.namespaces,.platformApproverIdentities,.breakGlassIdentities,.gitOpsIdentities,.blocked]' "$CHART/values.yaml")" '["self",{},[],[],[],{"digests":[],"origins":[]}]'
RG_H0=$(helm template openagentix "$CHART" -n openagentix-system "${CP9[@]}" 2>&1 | shasum -a 256)
RG_OFF=$(helm template openagentix "$CHART" -n openagentix-system "${CP9[@]}" --set controlPlane.registry.enabled=false --set 'controlPlane.registry.namespaces={team-a}' --set controlPlane.policy.registry.approval.defaultMode=two-person --set 'controlPlane.policy.registry.platformApproverIdentities={ci-applier}' --set 'controlPlane.policy.registry.breakGlassIdentities={root}' --set 'controlPlane.policy.registry.gitOpsIdentities={argo}' --set 'controlPlane.policy.registry.blocked.origins={https://evil.example}' --set 'controlPlane.policy.registry.blocked.digests={sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa}' 2>&1 | shasum -a 256)
eq "enabled=false with every other registry value set renders byte-identical (control plane demo files)" "$RG_OFF" "$RG_H0"
RG_PLAIN=$(helm template openagentix "$CHART" -n openagentix-system 2>&1 | shasum -a 256)
RG_PLAIN2=$(helm template openagentix "$CHART" -n openagentix-system --set controlPlane.registry.enabled=false --set 'controlPlane.registry.namespaces={team-a}' 2>&1 | shasum -a 256)
eq "the default render (control plane off) is byte-identical with registry values set" "$RG_PLAIN2" "$RG_PLAIN"
RGPAT='(registry|toolserver|toolprofile|registryapproval)'
eq "the default render has no registry object"             "$(count "$(docs)" "(.metadata.name|tostring|test(\"$RGPAT\"))")" 0
eq "the control plane demo render has none either"         "$(count "$(docs "${CP9[@]}")" "(.metadata.name|tostring|test(\"$RGPAT\"))")" 0
eq "off: the controller's Role has no rule on a registry kind" "$(q "$(docs "${CP9[@]}")" '[.[]|select(.kind=="Role" and .metadata.name=="openagentix-control-plane")|.rules[]|select(.resources|map(test("tool|registry"))|any)]|length')" 0
eq "off: guard-other excludes no registry kind"            "$(q "$(docs "${CP9[@]}")" '[.[]|select(.kind=="ValidatingAdmissionPolicy")|.spec.matchConstraints.excludeResourceRules[]?|.resources[]|select(test("registry|toolserver|toolprofile"))]|length')" 0

echo "# registry (ADR 0033, slice 1): refused configurations"
rgfail() { [ -n "$(render_err "${CP9[@]}" "$@")" ] && echo failed || echo rendered; }
eq "registry needs the control plane"                      "$([ -n "$(render_err --set controlPlane.registry.enabled=true)" ] && echo failed || echo rendered)" failed
eq "registry needs mcp.virtual.ownServiceAccounts"         "$(rgfail --set controlPlane.registry.enabled=true --set mcp.serversNamespace=mcp-servers)" failed
eq "registry needs mcp.serversNamespace"                   "$(rgfail --set controlPlane.registry.enabled=true --set mcp.virtual.ownServiceAccounts=true)" failed
eq "the refusal names ADR 0033 section 4"                  "$(render_err "${CP9[@]}" --set controlPlane.registry.enabled=true --set mcp.serversNamespace=mcp-servers | /usr/bin/grep -cF "ADR 0033, section 4")" 1
eq "enabled must be a boolean"                             "$(rgfail --set controlPlane.registry.enabled=yes)" failed
eq "the mode policy is refused until release 0.5"          "$(rgfail "${RGV[@]}" --set controlPlane.policy.registry.approval.defaultMode=policy)" failed
eq "an unknown mode is refused"                            "$(rgfail "${RGV[@]}" --set controlPlane.policy.registry.approval.defaultMode=any)" failed
eq "the mode two-person is accepted"                       "$(rgfail "${RGV[@]}" --set controlPlane.policy.registry.approval.defaultMode=two-person)" rendered
eq "a per namespace mode policy is refused"                "$(rgfail "${RGV[@]}" --set controlPlane.policy.registry.approval.namespaces.team-a.mode=policy)" failed
eq "a per namespace mode two-person is accepted"           "$(rgfail "${RGV[@]}" --set controlPlane.policy.registry.approval.namespaces.team-a.mode=two-person)" rendered
eq "an unknown key of a namespace policy is refused"       "$(rgfail "${RGV[@]}" --set controlPlane.policy.registry.approval.namespaces.team-a.mode=self --set controlPlane.policy.registry.approval.namespaces.team-a.x=1)" failed
eq "a namespace name that is not one is refused"           "$(rgfail "${RGV[@]}" --set 'controlPlane.registry.namespaces={Team_A}')" failed
eq "a namespace listed twice is refused"                   "$(rgfail "${RGV[@]}" --set 'controlPlane.registry.namespaces={a,a}')" failed
eq "an identity with a quote is refused"                   "$(rgfail "${RGV[@]}" --set 'controlPlane.policy.registry.breakGlassIdentities={a"b}')" failed
eq "an identity listed twice is refused"                   "$(rgfail "${RGV[@]}" --set 'controlPlane.policy.registry.platformApproverIdentities={a,a}')" failed
RGD=controlPlane.policy.registry.blocked
RGAAA=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
eq "a valid origin and digest are accepted"                "$(rgfail "${RGV[@]}" --set "$RGD.origins={https://evil.example,http://10.0.0.5:8080,https://[2001:db8::1]:8443}" --set "$RGD.digests={$RGAAA}")" rendered
for e in 'https://*.evil.example' 'evil.example' 'https://evil.example/mcp' 'https://user@evil.example' 'https://exämple.test' 'ftp://' 'https://evil.example:99999x' 'https://a..b.example' 'https://.evil.example' 'https://example.0x10' 'https://0x7f.1' 'https://example.123' 'https://example.0x10.'; do
  eq "an origin that has no normal form is refused at render ($e)" "$(rgfail "${RGV[@]}" --set-string "$RGD.origins[0]=$e")" failed
done
eq "the refusal names the list and the entry"              "$(render_err "${CP9[@]}" "${RGV[@]}" --set-string "$RGD.origins[0]=https://*.evil.example" | /usr/bin/grep -cF 'controlPlane.policy.registry.blocked.origins entry https://*.evil.example')" 1
for e in 'aaaa' 'sha256:aa' "sha256:${RGAAA#sha256:}0" 'sha256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA' 'ghcr.io/x/y@sha256:aaaa'; do
  eq "a digest that has no normal form is refused at render ($e)" "$(rgfail "${RGV[@]}" --set-string "$RGD.digests[0]=$e")" failed
done
eq "the digest refusal names the list and the entry"       "$(render_err "${CP9[@]}" "${RGV[@]}" --set-string "$RGD.digests[0]=sha256:aa" | /usr/bin/grep -cF 'controlPlane.policy.registry.blocked.digests entry sha256:aa')" 1
eq "a deny list entry listed twice is refused"             "$(rgfail "${RGV[@]}" --set "$RGD.origins={https://a.example,https://a.example}")" failed
eq "an unknown key under blocked is refused"               "$(rgfail "${RGV[@]}" --set "$RGD.origin={https://a.example}")" failed
eq "a deny list that is not a list is refused"             "$(rgfail "${RGV[@]}" --set "$RGD.origins=https://a.example")" failed
eq "a date of a mode entry is accepted (date and RFC 3339)" "$(rgfail "${RGV[@]}" --set-string controlPlane.policy.registry.approval.namespaces.team-a.mode=two-person --set-string controlPlane.policy.registry.approval.namespaces.team-a.strictFrom=2027-01-15)$(rgfail "${RGV[@]}" --set-string controlPlane.policy.registry.approval.namespaces.team-a.mode=two-person --set-string controlPlane.policy.registry.approval.namespaces.team-a.strictFrom=2027-01-15T10:00:00Z)" renderedrendered
eq "a date that is not a date is refused"                  "$(rgfail "${RGV[@]}" --set-string controlPlane.policy.registry.approval.namespaces.team-a.mode=two-person --set-string controlPlane.policy.registry.approval.namespaces.team-a.strictFrom=15/01/2027)" failed
eq "gitOpsIdentities must be a list of names"              "$(rgfail "${RGV[@]}" --set 'controlPlane.policy.registry.gitOpsIdentities={a b}')" failed
eq "gitOpsIdentities: a ServiceAccount of a served namespace is refused" "$(rgfail "${RGV[@]}" --set 'controlPlane.registry.namespaces={team-a}' --set 'controlPlane.policy.registry.gitOpsIdentities={system:serviceaccount:team-a:ci}')" failed
eq "gitOpsIdentities: a served namespace with an empty ServiceAccount name is refused, as the controller refuses it" "$(rgfail "${RGV[@]}" --set 'controlPlane.registry.namespaces={team-a}' --set 'controlPlane.policy.registry.gitOpsIdentities={system:serviceaccount:team-a:}')" failed
eq "gitOpsIdentities: a ServiceAccount of the platform namespace is refused" "$(rgfail "${RGV[@]}" --set 'controlPlane.registry.namespaces={team-a}' --set 'controlPlane.policy.registry.gitOpsIdentities={system:serviceaccount:openagentix-system:default}')" failed
eq "gitOpsIdentities: a ServiceAccount of a namespace that is not served is accepted" "$(rgfail "${RGV[@]}" --set 'controlPlane.registry.namespaces={team-a}' --set 'controlPlane.policy.registry.gitOpsIdentities={system:serviceaccount:argocd:applier,system:serviceaccount:team-ab:ci}')" rendered
eq "the other identity lists may name a ServiceAccount of a served namespace" "$(rgfail "${RGV[@]}" --set 'controlPlane.registry.namespaces={team-a}' --set 'controlPlane.policy.registry.breakGlassIdentities={system:serviceaccount:team-a:ci}')" rendered
eq "identities must be a list"                             "$(rgfail "${RGV[@]}" --set controlPlane.policy.registry.platformApproverIdentities=a)" failed

echo "# registry (ADR 0033, slice 1): on"
D=$(docs "${CP9[@]}" "${RGV[@]}" --set 'controlPlane.registry.namespaces={openagentix-system,security-tools}')
for k in toolserver toolserverversion toolprofile toolprofileversion registryapproval; do
  eq "the CRD $k is byte-identical to the service's"       "$(cmp -s "$CHART/files/registry-$k-crd.yaml" "$CPSVC/crd/$k.yaml" && echo identical || echo differs)" identical
done
eq "five registry CRDs are rendered"                       "$(count "$D" '.kind=="CustomResourceDefinition" and (.spec.group=="openagentix.io") and (.spec.names.plural|test("^(toolservers|toolserverversions|toolprofiles|toolprofileversions|registryapprovals)$"))')" 5
eq "each registry CRD is kept on helm uninstall"           "$(q "$D" '[.[]|select(.kind=="CustomResourceDefinition" and (.spec.names.plural|test("^(toolservers|toolserverversions|toolprofiles|toolprofileversions|registryapprovals)$")))|.metadata.annotations["helm.sh/resource-policy"]]|unique|join(",")')" keep
RGCRDR=$(q "$D" '.[]|select(.kind=="CustomResourceDefinition" and .metadata.name=="toolserverversions.openagentix.io")|del(.metadata.annotations)|walk(if type=="object" then with_entries(select(.value!=null)) else . end)' | jq -S .)
RGCRDS=$(yq -c . "$CPSVC/crd/toolserverversion.yaml" | jq -S 'walk(if type=="object" then with_entries(select(.value!=null)) else . end)')
eq "the rendered ToolServerVersion CRD equals the service's CRD (annotations aside)" "$([ "$RGCRDR" = "$RGCRDS" ] && echo identical || echo differs)" identical
RGCP='.[]|select(.kind=="Role" and .metadata.name=="openagentix-control-plane-registry")'
eq "the controller has a registry Role in each served namespace" "$(q "$D" "[$RGCP|.metadata.namespace]|sort|join(\",\")")" "openagentix-system,security-tools"
eq "the controller Role: read and watch the five kinds"    "$(q "$D" "[$RGCP|select(.metadata.namespace==\"security-tools\")|.rules[0]|(.resources|join(\" \")),(.verbs|join(\",\"))]|join(\" | \")")" "toolservers toolserverversions toolprofiles toolprofileversions registryapprovals | get,list,watch"
eq "the controller Role: patch only the status"            "$(q "$D" "[$RGCP|select(.metadata.namespace==\"security-tools\")|.rules[1]|(.resources|join(\" \")),(.verbs|join(\",\"))]|join(\" | \")")" "toolservers/status toolserverversions/status toolprofiles/status toolprofileversions/status registryapprovals/status | patch"
eq "the controller Role has exactly two rules"             "$(q "$D" "[$RGCP|select(.metadata.namespace==\"security-tools\")|.rules|length]|first")" 2
eq "no registry Role gives any right on a Secret"          "$(q "$D" '[.[]|select(.kind=="Role" and (.metadata.name|test("registry")) and (.metadata.name|test("gateway")|not))|.rules[]|select(.resources|index("secrets") or index("*"))]|length')" 0
eq "no registry Role has a wildcard verb or resource"      "$(q "$D" '[.[]|select(.kind=="Role" and (.metadata.name|test("registry")) and (.metadata.name|test("gateway")|not))|.rules[]|(.verbs[],.resources[],.apiGroups[])|select(.=="*")]|length')" 0
eq "no registry Role has the delete verb"                  "$(q "$D" '[.[]|select(.kind=="Role" and (.metadata.name|test("registry")) and (.metadata.name|test("gateway")|not))|.rules[]|.verbs[]|select(.=="delete" or .=="deletecollection")]|length')" 0
eq "no registry Role can create a status (no create on /status)" "$(q "$D" '[.[]|select(.kind=="Role" and (.metadata.name|test("registry")) and (.metadata.name|test("gateway")|not))|.rules[]|select((.resources|map(test("/status"))|any) and (.verbs|index("create") or index("update")))]|length')" 0
eq "the controller binding names the controller's ServiceAccount only" "$(q "$D" '[.[]|select(.kind=="RoleBinding" and .metadata.name=="openagentix-control-plane-registry")|[.subjects[]|.kind+"/"+.name+"@"+.namespace]|join(",")]|unique|join(";")')" "ServiceAccount/openagentix-control-plane@openagentix-system"
PUB='.[]|select(.kind=="Role" and .metadata.name=="openagentix-registry-publisher" and .metadata.namespace=="security-tools")|.rules'
eq "publisher: write and update the two items"            "$(q "$D" "$PUB|.[0]|(.resources|join(\",\"))+\" \"+(.verbs|join(\",\"))")" "toolservers,toolprofiles get,list,watch,create,update,patch"
eq "publisher: create but never change a version"          "$(q "$D" "$PUB|.[1]|(.resources|join(\",\"))+\" \"+(.verbs|join(\",\"))")" "toolserverversions,toolprofileversions get,list,watch,create"
eq "publisher: read approvals and every status"            "$(q "$D" "$PUB|.[2]|(.resources|join(\",\"))+\" \"+(.verbs|join(\",\"))")" "registryapprovals,toolservers/status,toolserverversions/status,toolprofiles/status,toolprofileversions/status,registryapprovals/status get,list,watch"
eq "publisher: three rules, no more"                       "$(q "$D" "$PUB|length")" 3
APP='.[]|select(.kind=="Role" and .metadata.name=="openagentix-registry-approver" and .metadata.namespace=="security-tools")|.rules'
eq "approver: create approvals, no update, no delete"      "$(q "$D" "$APP|.[0]|(.resources|join(\",\"))+\" \"+(.verbs|join(\",\"))")" "registryapprovals get,list,watch,create"
eq "approver: read the items, the versions and every status" "$(q "$D" "$APP|.[1]|(.verbs|join(\",\"))+\" \"+(.resources|length|tostring)")" "get,list,watch 9"
eq "approver: two rules, no more"                          "$(q "$D" "$APP|length")" 2
eq "approver: no right to write an item or a version"      "$(q "$D" "[$APP[]|select((.resources|map(select(test(\"tool\")))|length)>0)|.verbs[]|select(.!=\"get\" and .!=\"list\" and .!=\"watch\")]|length")" 0
VIEW='.[]|select(.kind=="Role" and .metadata.name=="openagentix-registry-viewer" and .metadata.namespace=="security-tools")|.rules'
eq "viewer: read only"                                     "$(q "$D" "[$VIEW[]|.verbs[]]|unique|join(\",\")")" "get,list,watch"
eq "viewer: ten resources (five kinds and their status)"   "$(q "$D" "$VIEW|.[0].resources|length")" 10
eq "three people Roles in every served namespace"          "$(count "$D" '.kind=="Role" and (.metadata.name|test("^openagentix-registry-(publisher|approver|viewer)$"))')" 6
eq "the people Roles are NOT bound by the chart"           "$(q "$D" '[.[]|select(.kind=="RoleBinding" or .kind=="ClusterRoleBinding")|select(.roleRef.name|test("openagentix-registry-(publisher|approver|viewer)"))]|length')" 0
eq "the people Roles carry no aggregation label"           "$(q "$D" '[.[]|select(.kind=="Role" and (.metadata.name|test("^openagentix-registry-(publisher|approver|viewer)$")))|(.metadata.labels//{})|keys[]|select(test("aggregate-to"))]|length')" 0
eq "the registry adds one ClusterRole, to read a Namespace by name"  "$(count "$D" '.kind=="ClusterRole" and (.metadata.name|tostring|test("registry"))')" 1
eq "the registry adds one ClusterRoleBinding, to the controller"      "$(count "$D" '.kind=="ClusterRoleBinding" and (.metadata.name|tostring|test("registry"))')" 1
RGCR='.[]|select(.kind=="ClusterRole" and .metadata.name=="openagentix-registry-namespaces")'
eq "the ClusterRole has one rule: get on namespaces, by name"        "$(q "$D" "$RGCR|.rules|map([.apiGroups,.resources,.verbs,.resourceNames])|tojson")" '[[[""],["namespaces"],["get"],["openagentix-system","security-tools"]]]'
eq "the ClusterRole has no list, no watch and no Secret"             "$(q "$D" "[$RGCR|.rules[]|(.verbs[],.resources[])|select(.==\"list\" or .==\"watch\" or .==\"secrets\" or .==\"*\")]|length")" 0
eq "the ClusterRoleBinding names the controller's ServiceAccount only" "$(q "$D" '.[]|select(.kind=="ClusterRoleBinding" and .metadata.name=="openagentix-registry-namespaces")|[.roleRef.name,(.subjects|map(.kind+"/"+.namespace+"/"+.name))]|tojson')" '["openagentix-registry-namespaces",["ServiceAccount/openagentix-system/openagentix-control-plane"]]'
eq "the ClusterRole names every served namespace"                   "$(q "$(docs "${CP9[@]}" "${RGV[@]}" --set 'controlPlane.registry.namespaces={team-a,team-b}')" '.[]|select(.kind=="ClusterRole" and .metadata.name=="openagentix-registry-namespaces")|.rules[0].resourceNames|sort|join(",")')" "openagentix-system,team-a,team-b"
eq "registry off: no ClusterRole and no ClusterRoleBinding of the registry" "$(count "$(docs "${CP9[@]}")" '(.kind=="ClusterRole" or .kind=="ClusterRoleBinding") and (.metadata.name|tostring|test("registry"))')" 0
eq "no Secret object is rendered by the registry"          "$(count "$D" '.kind=="Secret" and (.metadata.name|tostring|test("registry|toolserver|toolprofile"))')" 0
DD=$(docs "${CP9[@]}" "${RGV[@]}")
eq "no served namespace set: the controller's namespace only" "$(q "$DD" '[.[]|select(.kind=="Role" and (.metadata.name|test("^openagentix-registry-(publisher|approver|viewer)$")))|.metadata.namespace]|unique|join(",")')" "openagentix-system"
eq "the guard has two policies (and the gateway guard of Amendment 7 and the link guard of Amendment 10), each with one Deny binding" "$(q "$D" '[.[]|select(.kind=="ValidatingAdmissionPolicyBinding" and (.spec.policyName|test("registry")) and (.spec.policyName|test("gateway")|not))|.spec.validationActions|join(",")]|join(" ")')" "Deny Deny Deny"
GP='.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-registry-guard")'
eq "the all-users policy fails closed"                      "$(q "$D" "$GP|.spec.failurePolicy")" Fail
eq "the all-users policy matches the five kinds and their status" "$(q "$D" "$GP|.spec.matchConstraints.resourceRules[0].resources|length")" 10
eq "the all-users policy matches create, update and delete only" "$(q "$D" "$GP|.spec.matchConstraints.resourceRules[0].operations|join(\",\")")" "CREATE,UPDATE,DELETE"
eq "the all-users policy has no match condition"            "$(q "$D" "$GP|(.spec.matchConditions//[])|length")" 0
CGP='.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-control-plane-guard-registry")'
eq "the controller policy fails closed"                     "$(q "$D" "$CGP|.spec.failurePolicy")" Fail
eq "the controller policy is limited to the controller's ServiceAccount" "$(q "$D" "$CGP|.spec.matchConditions[0].expression|contains(\"system:serviceaccount:openagentix-system:openagentix-control-plane\")")" true
eq "guard-other leaves the registry kinds to their own policy" "$(q "$D" '[.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-control-plane-guard-other")|.spec.matchConstraints.excludeResourceRules[]|.resources[]|select(.=="registryapprovals" or .=="toolservers/status")]|length')" 2
eq "the identity lists are rendered into the policy"        "$(q "$(docs "${CP9[@]}" "${RGV[@]}" --set 'controlPlane.policy.registry.platformApproverIdentities={system:serviceaccount:openagentix-system:applier}' --set 'controlPlane.policy.registry.breakGlassIdentities={root-admin}')" '.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-registry-guard")|[.spec.variables[]|select(.name=="platformUser" or .name=="breakGlass")|.expression]|join(" ")')" 'variables.user in ["system:serviceaccount:openagentix-system:applier"] variables.user in ["root-admin"]'
eq "the identity lists hold only what the test fixture lists: the installer's user as platform approver, nobody as break-glass (the values default to none, checked above)" "$(q "$D" "$GP|[.spec.variables[]|select(.name==\"platformUser\" or .name==\"breakGlass\")|.expression]|join(\" \")")" 'variables.user in ["kubernetes-admin"] variables.user in []'
eq "the registry on adds no NetworkPolicy and no Deployment" "$(q "$D" '[.[]|select((.kind=="NetworkPolicy" or .kind=="Deployment") and (.metadata.name|test("registry|toolserver|toolprofile")))]|length')" 0
eq "the registry on adds one ResourceQuota per served namespace and no other" "$(q "$D" '[.[]|select(.kind=="ResourceQuota" and (.metadata.name|test("registry")))|.metadata.namespace]|sort|join(",")')" "openagentix-system,security-tools"
RGPOLD=$(q "$D" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson')
eq "registry on: the policy file has the registry block"   "$(jq -c '.registry|keys' <<<"$RGPOLD")" '["agentStatusRate","allowedRemoteOrigins","approval","blocked","breakGlassIdentities","gateways","gitOpsIdentities","namespaces","platformApproverIdentities","platformNamespace","quota"]'
eq "registry on: the platform namespace is the controller's and is served" "$(jq -c '.registry|[.platformNamespace,.namespaces]' <<<"$RGPOLD")" '["openagentix-system",["openagentix-system","security-tools"]]'
eq "registry on: the default mode and no per namespace entry" "$(jq -c '.registry.approval' <<<"$RGPOLD")" '{"defaultMode":"self","namespaces":{}}'
eq "registry on: the origin allow-list is empty by default, as a list not null" "$(jq -c '.registry.allowedRemoteOrigins' <<<"$RGPOLD")" '[]'
eq "the allow-list default is the empty list"              "$(yq -c '.controlPlane.policy.registry.allowedRemoteOrigins' "$CHART/values.yaml")" '[]'
RGA=controlPlane.policy.registry.allowedRemoteOrigins
RGAV="$RGA={https://mcp.example,http://records.team-a.svc:8080}" # in a variable: bash 3.2 splits a brace list inside nested command substitutions
RGPOLA=$(q "$(docs "${CP9[@]}" "${RGV[@]}" --set "$RGAV")" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson')
eq "registry on: the allow-list reaches the policy file"   "$(jq -c '.registry.allowedRemoteOrigins' <<<"$RGPOLA")" '["https://mcp.example","http://records.team-a.svc:8080"]'
eq "registry on: the policy checksum follows the allow-list" "$([ "$(q "$(docs "${CP9[@]}" "${RGV[@]}" --set "$RGA={https://mcp.example}")" '.[]|select(.kind=="Deployment" and .metadata.name=="openagentix-control-plane")|.spec.template.metadata.annotations["checksum/policy"]')" != "$(q "$D" '.[]|select(.kind=="Deployment" and .metadata.name=="openagentix-control-plane")|.spec.template.metadata.annotations["checksum/policy"]')" ] && echo differs || echo same)" differs
eq "registry off: an allow-list changes nothing (byte-identical render)" "$(helm template openagentix "$CHART" -n openagentix-system "${CP9[@]}" --set "$RGA={https://mcp.example}" 2>&1 | shasum -a 256)" "$RG_H0"
eq "registry off: an allow-list leaves the default render alone" "$(helm template openagentix "$CHART" -n openagentix-system --set "$RGA={https://mcp.example}" 2>&1 | shasum -a 256)" "$RG_PLAIN"
RGAOK="$RGA={https://mcp.example,https://10.0.0.5:8443,http://records.team-a.svc,http://records.team-a.svc.cluster.local:8080}"
eq "an allow-list with in-cluster http and https is accepted" "$(rgfail "${RGV[@]}" --set "$RGAOK")" rendered
for e in 'https://*.evil.example' 'evil.example' 'https://evil.example/mcp' 'https://user@evil.example' 'https://exämple.test' 'ftp://x.example' 'https://010.0.0.5' 'http://mcp.example' 'http://10.0.0.5:8080' 'http://svc' 'http://x.svc.evil.example' 'https://a..b.example' 'https://example.0x10' 'http://a..b.svc'; do
  eq "an allow-list entry that cannot count is refused at render ($e)" "$(rgfail "${RGV[@]}" --set-string "$RGA[0]=$e")" failed
done
eq "the allow-list refusal names the value and the entry"  "$(render_err "${CP9[@]}" "${RGV[@]}" --set-string "$RGA[0]=https://*.evil.example" | /usr/bin/grep -cF 'controlPlane.policy.registry.allowedRemoteOrigins entry https://*.evil.example')" 1
eq "the http refusal says why"                             "$(render_err "${CP9[@]}" "${RGV[@]}" --set-string "$RGA[0]=http://mcp.example" | /usr/bin/grep -cF 'http for a host outside the cluster')" 1
RGADUP="$RGA={https://a.example,https://a.example}"
eq "an allow-list entry listed twice is refused"           "$(rgfail "${RGV[@]}" --set "$RGADUP")" failed
eq "an allow-list that is not a list is refused"           "$(rgfail "${RGV[@]}" --set "$RGA=https://a.example")" failed
eq "registry on: the deny list is empty by default, as lists not null" "$(jq -c '.registry.blocked' <<<"$RGPOLD")" '{"digests":[],"origins":[]}'
RGPOL2=$(q "$(docs "${CP9[@]}" "${RGV[@]}" --set 'controlPlane.registry.namespaces={team-a}' --set controlPlane.policy.registry.approval.defaultMode=two-person --set-string controlPlane.policy.registry.approval.namespaces.team-a.mode=self --set-string controlPlane.policy.registry.approval.namespaces.team-a.approverContact=payments --set-string controlPlane.policy.registry.approval.namespaces.team-a.strictFrom=2027-01-15 --set 'controlPlane.policy.registry.gitOpsIdentities={argo}' --set "$RGD.origins={https://evil.example}" --set "$RGD.digests={$RGAAA}")" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson|.registry')
eq "registry on: every new value reaches the policy file"  "$(jq -c '[.approval,.gitOpsIdentities,.blocked,.namespaces]' <<<"$RGPOL2")" '[{"defaultMode":"two-person","namespaces":{"team-a":{"approverContact":"payments","mode":"self","strictFrom":"2027-01-15"}}},["argo"],{"digests":["sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"],"origins":["https://evil.example"]},["openagentix-system","team-a"]]'
eq "registry on, only team-a listed: the platform namespace still has the controller's Role" "$(q "$(docs "${CP9[@]}" "${RGV[@]}" --set 'controlPlane.registry.namespaces={team-a}')" '[.[]|select(.kind=="Role" and .metadata.name=="openagentix-control-plane-registry")|.metadata.namespace]|sort|join(",")')" "openagentix-system,team-a"
eq "registry on: the policy checksum of the Deployment follows the registry values" "$([ "$(q "$(docs "${CP9[@]}" "${RGV[@]}" --set "$RGD.origins={https://evil.example}")" '.[]|select(.kind=="Deployment" and .metadata.name=="openagentix-control-plane")|.spec.template.metadata.annotations["checksum/policy"]')" != "$(q "$D" '.[]|select(.kind=="Deployment" and .metadata.name=="openagentix-control-plane")|.spec.template.metadata.annotations["checksum/policy"]')" ] && echo differs || echo same)" differs
eq "registry off: the policy file has no registry block"    "$(q "$(docs "${CP9[@]}")" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson|has("registry")')" false
eq "registry on: the controller has no right on a Secret in any served namespace" "$(q "$D" '[.[]|select(.kind=="Role" and .metadata.name=="openagentix-control-plane-registry")|.rules[]|select(.resources|index("secrets"))]|length')" 0
eq "registry on: the only ClusterRoleBinding of the controller for the registry reads a Namespace" "$(q "$D" '[.[]|select(.kind=="ClusterRoleBinding" and ((.subjects//[])|map(.name)|index("openagentix-control-plane")) and (.roleRef.name|test("registry")))|.roleRef.name]|join(",")')" "openagentix-registry-namespaces"

echo "# registry (ADR 0033 Amendment 4): the quota, the modes and the shape of an origin"
RGQ=$(q "$D" '[.[]|select(.kind=="ResourceQuota" and .metadata.name=="openagentix-registry" and .metadata.namespace=="security-tools")|.spec.hard][0]')
eq "the quota defaults are the targets of ADR 0033 section 7" "$(jq -c '[.["count/toolservers.openagentix.io"],.["count/toolserverversions.openagentix.io"],.["count/toolprofiles.openagentix.io"],.["count/toolprofileversions.openagentix.io"],.["count/registryapprovals.openagentix.io"]]' <<<"$RGQ")" '["1000","10000","2000","10000","50000"]'
eq "the quota is only object counts of the five kinds"     "$(jq -c 'keys|length' <<<"$RGQ")" 5
eq "the controller's policy file carries the same counts"  "$(jq -c '.registry.quota' <<<"$RGPOLD")" '{"registryApprovals":50000,"toolProfileVersions":10000,"toolProfiles":2000,"toolServerVersions":10000,"toolServers":1000}'
RGQ2=$(q "$(docs "${CP9[@]}" "${RGV[@]}" --set 'controlPlane.registry.namespaces={team-a}' --set controlPlane.registry.quota.registryApprovals=70000 --set controlPlane.registry.quota.toolServers=5)" '[.[]|select(.kind=="ResourceQuota" and .metadata.name=="openagentix-registry")]')
eq "every quota value reaches every served namespace"      "$(jq -c '[.[]|[.metadata.namespace,.spec.hard["count/registryapprovals.openagentix.io"],.spec.hard["count/toolservers.openagentix.io"]]]|sort' <<<"$RGQ2")" '[["openagentix-system","70000","5"],["team-a","70000","5"]]'
eq "every quota value reaches the policy file"             "$(q "$(docs "${CP9[@]}" "${RGV[@]}" --set controlPlane.registry.quota.registryApprovals=70000 --set controlPlane.registry.quota.toolServers=5)" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson|.registry.quota|[.registryApprovals,.toolServers]|@json')" '[70000,5]'
eq "registry off: no ResourceQuota of the registry, with the quota values set" "$(count "$(docs "${CP9[@]}" --set controlPlane.registry.enabled=false --set controlPlane.registry.quota.toolServers=5)" '.kind=="ResourceQuota" and (.metadata.name|test("registry"))')" 0
eq "an unknown quota key is refused"                       "$(rgfail "${RGV[@]}" --set controlPlane.registry.quota.pods=5)" failed
eq "a quota of 0 is refused"                               "$(rgfail "${RGV[@]}" --set controlPlane.registry.quota.toolServers=0)" failed
eq "a quota that is not a number is refused"               "$(rgfail "${RGV[@]}" --set-string controlPlane.registry.quota.toolServers=many)" failed
eq "a quota over 1000000 is refused"                       "$(rgfail "${RGV[@]}" --set controlPlane.registry.quota.toolServers=1000001)" failed
eq "a quota that is not a whole number is refused"         "$(rgfail "${RGV[@]}" --set controlPlane.registry.quota.toolServers=1.5)" failed
eq "the quota refusal names the key"                       "$(render_err "${CP9[@]}" "${RGV[@]}" --set controlPlane.registry.quota.toolServers=0 | /usr/bin/grep -cF 'controlPlane.registry.quota.toolServers')" 1
eq "an empty default mode is refused, not read as self"    "$(rgfail "${RGV[@]}" --set-string controlPlane.policy.registry.approval.defaultMode=)" failed
eq "an empty mode of a namespace is refused"               "$(rgfail "${RGV[@]}" --set-string controlPlane.policy.registry.approval.namespaces.team-a.mode=)" failed
eq "the empty mode refusal names the key"                  "$(render_err "${CP9[@]}" "${RGV[@]}" --set-string controlPlane.policy.registry.approval.defaultMode= | /usr/bin/grep -cF 'controlPlane.policy.registry.approval.defaultMode')" 1
for e in 'ftp://evil.example' 'ws://evil.example' 'wss://evil.example' 'custom+x.y://evil.example' 'https://evil.example:99999' 'https://evil.example:65536' 'https://evil.example:0' 'https://evil.example:08080' 'http://010.0.0.1' 'http://1.2.3' 'http://10.0.0.256' 'http://1.2.3.4.5' 'http://2130706433'; do
  eq "an origin that can never match is refused at render ($e)" "$(rgfail "${RGV[@]}" --set-string "$RGD.origins[0]=$e")" failed
done
for e in 'http://evil.example' 'https://evil.example:65535' 'https://evil.example:1' 'http://10.0.0.5:8080' 'http://0.0.0.0' 'http://255.255.255.255' 'https://[2001:db8::1]:8443'; do
  eq "an origin of the allowed shape is accepted ($e)" "$(rgfail "${RGV[@]}" --set-string "$RGD.origins[0]=$e")" rendered
done
eq "the scheme refusal says that only http and https can match" "$(render_err "${CP9[@]}" "${RGV[@]}" --set-string "$RGD.origins[0]=ftp://evil.example" | /usr/bin/grep -cF 'Only http and https origins can match')" 1

echo "# registry (ADR 0033 Amendment 6): allowedProfiles takes namespace/name and namespace/*"
RGAP=controlPlane.policy.allowedProfiles
RGAPOK="$RGAP={team-a/lookup,team-a/*,security-tools/vulndb,*}"
eq "registry on: allowedProfiles takes namespace/name and namespace/* of a served namespace" "$(rgfail "${RGV[@]}" --set 'controlPlane.registry.namespaces={team-a,security-tools}' --set "$RGAPOK")" rendered
for e in 'team-b/lookup' 'team-a/' 'team-a/Lookup' 'team-a/a/b' '/lookup' 'team-a/-x' 'team-a/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' 'team-a/x_y'; do
  eq "registry on: an allowedProfiles entry that is not a served namespace/name is refused ($e)" "$(rgfail "${RGV[@]}" --set 'controlPlane.registry.namespaces={team-a}' --set-string "$RGAP[0]=$e")" failed
done
eq "registry on: a bare name must still be an mcp.profiles name" "$(rgfail "${RGV[@]}" --set "$RGAP={nope}")" failed
eq "registry off: namespace/name is refused as before"       "$(rgfail --set 'controlPlane.registry.namespaces={team-a}' --set "$RGAP={team-a/lookup}")" failed
eq "registry off: namespace/* is refused as before"          "$(rgfail --set "$RGAP={team-a/*}")" failed

echo "# registry (ADR 0033 Amendment 7): the tool gateways, their Roles and their guard"
DG=$(docs "${CP9[@]}" "${RGV[@]}")
eq "the gateway caps default to the targets of ADR 0033 section 7" "$(yq -c '.controlPlane.registry|[.maxGatewaysPerNamespace,.maxGateways]' "$CHART/values.yaml")" '[20,200]'
RGPG=$(q "$DG" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson')
eq "registry on: the caps reach the policy file"           "$(jq -c '.registry.gateways' <<<"$RGPG")" '{"max":200,"maxPerNamespace":20}'
RGPG2=$(q "$(docs "${CP9[@]}" "${RGV[@]}" --set controlPlane.registry.maxGatewaysPerNamespace=3 --set controlPlane.registry.maxGateways=9)" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson')
eq "registry on: a cap that is set reaches the policy file" "$(jq -c '.registry.gateways' <<<"$RGPG2")" '{"max":9,"maxPerNamespace":3}'
for e in 0 -1 100001 1.5; do
  eq "a gateway cap of $e is refused"                      "$(rgfail "${RGV[@]}" --set controlPlane.registry.maxGateways=$e)" failed
  eq "a per namespace gateway cap of $e is refused"        "$(rgfail "${RGV[@]}" --set controlPlane.registry.maxGatewaysPerNamespace=$e)" failed
done
eq "a gateway cap that is not a number is refused"         "$(rgfail "${RGV[@]}" --set-string controlPlane.registry.maxGateways=many)" failed
eq "a per namespace cap above the total is refused"        "$(rgfail "${RGV[@]}" --set controlPlane.registry.maxGatewaysPerNamespace=30 --set controlPlane.registry.maxGateways=20)" failed
eq "the cap refusal names the value"                       "$(render_err "${CP9[@]}" "${RGV[@]}" --set controlPlane.registry.maxGateways=0 | /usr/bin/grep -cF 'controlPlane.registry.maxGateways must be a whole number from 1 to 100000')" 1
eq "the registry needs incoming auth of type oidc"         "$(rgfail "${RGV[@]}" --set mcp.virtual.incomingAuth.type=anonymous)" failed
RGCATG=$(q "$DG" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]|fromjson|.tools.toolhive.registryGateways')
eq "registry on: the catalog has the gateway settings"     "$(jq -c '[.role,.identityConfig,.port,.prefixFormat]' <<<"$RGCATG")" '["openagentix-registry-gateway","substrate-actor-jwt",4483,"{workload}_"]'
eq "registry on: the gateway peers are the peers of the shared gateway's network policy" "$(jq -c '[.peers[]|.namespace]' <<<"$RGCATG")" "$(q "$DG" '[.[]|select(.kind=="NetworkPolicy" and .metadata.name=="openagentix-vmcp-ingress")|.spec.ingress[0].from[]|.namespaceSelector.matchLabels["kubernetes.io/metadata.name"]]|tojson')"
eq "registry on: the gateway peers' pod labels are the shared gateway's" "$(jq -c '[.peers[]|.podLabels]' <<<"$RGCATG")" "$(q "$DG" '[.[]|select(.kind=="NetworkPolicy" and .metadata.name=="openagentix-vmcp-ingress")|.spec.ingress[0].from[]|.podSelector.matchLabels]|tojson')"
eq "registry on: exactly two peers"                        "$(jq '.peers|length' <<<"$RGCATG")" 2
eq "registry off: the catalog has no gateway settings"     "$(q "$(docs "${CP9[@]}")" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]|fromjson|.tools.toolhive|has("registryGateways")')" false
TNS=$(q "$DG" '[.[]|select(.kind=="Role" and .metadata.name=="openagentix-registry-gateway")|.metadata.namespace]|first')
GWR='.[]|select(.kind=="Role" and .metadata.name=="openagentix-registry-gateway")'
eq "the gateway Role is in the tools namespace"            "$TNS" "$(yq -r '.mcp.namespace' "$CHART/values.yaml")"
eq "the gateway Role: exactly the four rules of a tool server account" "$(q "$DG" "$GWR|.rules|length")" 4
eq "the gateway Role has no right on a Secret and no wildcard" "$(q "$DG" "[$GWR|.rules[]|(.verbs[],.resources[],.apiGroups[])|select(.==\"secrets\" or .==\"*\")]|length")" 0
eq "the gateway Role can write only the status of the gateway itself" "$(q "$DG" "[$GWR|.rules[]|select(.verbs|map(select(.==\"update\" or .==\"patch\" or .==\"create\" or .==\"delete\"))|length>0)|.resources[]]|join(\",\")")" "virtualmcpservers/status"
CGR='.[]|select(.kind=="Role" and .metadata.name=="openagentix-control-plane-registry-gateways")'
eq "the controller Role for the gateways is in the tools namespace" "$(q "$DG" "[$CGR|.metadata.namespace]|first")" "$TNS"
eq "the controller Role: no Secret, no wildcard, no escalate, no deletecollection" "$(q "$DG" "[$CGR|.rules[]|(.verbs[],.resources[],.apiGroups[])|select(.==\"secrets\" or .==\"*\" or .==\"escalate\" or .==\"deletecollection\" or .==\"impersonate\")]|length")" 0
eq "the controller Role: bind only on the one Role, by name" "$(q "$DG" "[$CGR|.rules[]|select(.verbs|index(\"bind\"))|[.resources,.resourceNames,.verbs]]|tojson")" '[[["roles"],["openagentix-registry-gateway"],["bind"]]]'
eq "the controller Role: only one rule has bind, and it is the only one with resourceNames" "$(q "$DG" "[$CGR|.rules[]|select(.resourceNames)]|length")" 1
eq "the controller Role: exactly the seven kinds are written" "$(q "$DG" "[$CGR|.rules[]|select(.verbs|index(\"create\"))|.resources[]]|sort|join(\",\")")" "mcpexternalauthconfigs,mcpgroups,mcpserverentries,networkpolicies,rolebindings,serviceaccounts,virtualmcpservers"
eq "the controller Role: only the gateway is read by name, the other six are not" "$(q "$DG" "[$CGR|.rules[]|select(.verbs|index(\"get\"))|.resources[]]|join(\",\")")" "virtualmcpservers"
eq "the controller Role: the seven kinds are listed and watched (the label selector of the controller), and nothing else" "$(q "$DG" "[$CGR|.rules[]|select(.verbs|index(\"list\") and index(\"watch\"))|.resources[]]|sort|join(\",\")")" "mcpexternalauthconfigs,mcpgroups,mcpserverentries,networkpolicies,rolebindings,serviceaccounts,virtualmcpservers"
eq "the controller Role: no update verb, and on roles only bind" "$(q "$DG" "[$CGR|.rules[]|select(.verbs|index(\"update\"))]|length") $(q "$DG" "[$CGR|.rules[]|select(.resources|index(\"roles\"))|.verbs[]|select(.!=\"bind\")]|length")" "0 0"
eq "the controller binding for the gateways names the controller only" "$(q "$DG" '.[]|select(.kind=="RoleBinding" and .metadata.name=="openagentix-control-plane-registry-gateways")|[.roleRef.name,(.subjects|map(.kind+"/"+.namespace+"/"+.name)|join(","))]|join(" ")')" "openagentix-control-plane-registry-gateways ServiceAccount/openagentix-system/openagentix-control-plane"
eq "the registry renders no ClusterRole for the gateways"  "$(count "$DG" '.kind=="ClusterRole" and (.metadata.name|tostring|test("gateway"))')" 0
GGP='.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-control-plane-guard-registry-gateway")'
eq "the gateway guard is rendered, fails closed, with one Deny binding" "$(q "$DG" "[$GGP|.spec.failurePolicy]|first") $(q "$DG" '[.[]|select(.kind=="ValidatingAdmissionPolicyBinding" and .spec.policyName=="openagentix-control-plane-guard-registry-gateway")|.spec.validationActions|join(",")]|join(" ")')" "Fail Deny"
eq "the gateway guard is limited to the controller's ServiceAccount and the tools namespace" "$(q "$DG" "$GGP|[.spec.matchConditions[]|.expression]|join(\" \")|(contains(\"system:serviceaccount:openagentix-system:openagentix-control-plane\") and contains(\"request.namespace == \\\"$TNS\\\"\"))")" true
eq "the gateway guard matches the seven kinds and no other" "$(q "$DG" "[$GGP|.spec.matchConstraints.resourceRules[]|.resources[]]|sort|join(\",\")")" "mcpexternalauthconfigs,mcpgroups,mcpserverentries,networkpolicies,rolebindings,serviceaccounts,virtualmcpservers"
eq "the gateway guard matches create, update and delete only" "$(q "$DG" "[$GGP|.spec.matchConstraints.resourceRules[]|.operations|join(\",\")]|unique|join(\" \")")" "CREATE,UPDATE,DELETE"
eq "the gateway guard names the Role, the identity settings and the port of the catalog" "$(q "$DG" "$GGP|[.spec.validations[]|.expression]|join(\" \")|(contains(\"openagentix-registry-gateway\") and contains(\"substrate-actor-jwt\") and contains(\"4483\"))")" true
eq "guard-other steps aside for the seven exact kinds in the tools namespace" "$(q "$DG" "[.[]|select(.kind==\"ValidatingAdmissionPolicy\" and .metadata.name==\"openagentix-control-plane-guard-other\")|.spec.matchConditions[]|select(.name==\"not-a-registry-gateway-object\")|.expression|contains(\"$TNS\")]|first")" true
eq "the step-aside names the exact resource (no subresource), the tools namespace and the two labels of the controller, and no other request" "$(q "$DG" "[.[]|select(.kind==\"ValidatingAdmissionPolicy\" and (.metadata.name==\"openagentix-control-plane-guard-other\" or (.metadata.name|test(\"guard-workload-(serviceaccounts|networkpolicies)\$\"))))|.spec.matchConditions[]|select(.name==\"not-a-registry-gateway-object\")|.expression|(contains(\"request.subResource\") and contains(\"openagentix.io/registry-gateway\") and contains(\"app.kubernetes.io/managed-by\") and contains(\"$TNS\"))]|all")" true
SA_EXPR='[.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-control-plane-guard-other")|.spec.matchConditions[]|select(.name=="not-a-registry-gateway-object")|.expression][0]'
eq "the step-aside pairs every resource with its API group, from the same list as the gateway guard's rules (no group-blind step-aside)" "$(q "$DG" "($SA_EXPR) as \$e | [$GGP|.spec.matchConstraints.resourceRules[]] as \$r | ((\$r|length) + 1 == (\$e|[match(\"request.resource.group ==\";\"g\")]|length)) and (\$e|contains(\"request.resource.group == 'api.kagent.dev'\") and contains(\"'remotemcpservers'\")) and ([\$r[]|. as \$x|(\$e|contains(\"request.resource.group == '\" + \$x.apiGroups[0] + \"'\")) and ([\$x.resources[]|. as \$n|\$e|contains(\"'\" + \$n + \"'\")]|all)]|all)")" true
eq "the step-aside pairs the operations of the gateway guard's rules (CREATE, UPDATE, DELETE), from the same list: an operation that the guard does not match is not released" "$(q "$DG" "($SA_EXPR) as \$e | [$GGP|.spec.matchConstraints.resourceRules[]|.operations|join(\",\")]|unique|. as \$ops | (\$ops|length == 1) and (\$e|contains(\"request.operation in ['\" + (\$ops[0]|split(\",\")|join(\"', '\")) + \"']\"))")" true
eq "the gateway status policy is rendered with the registry on: fails closed, update of virtualmcpservers/status only, one Deny binding" "$(q "$DG" '[.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-registry-gateway-status")|[.spec.failurePolicy,(.spec.matchConstraints.resourceRules|length),.spec.matchConstraints.resourceRules[0].operations[0],.spec.matchConstraints.resourceRules[0].resources[0]]|join(" ")]|first') $(q "$DG" '[.[]|select(.kind=="ValidatingAdmissionPolicyBinding" and .spec.policyName=="openagentix-registry-gateway-status")|.spec.validationActions[0]]|first')" "Fail 1 UPDATE virtualmcpservers/status Deny"
IDP='.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-registry-gateway-identity")'
eq "the identity policy is rendered with the registry on: fails closed, create and update only, one Deny binding" "$(q "$DG" "[$IDP|[.spec.failurePolicy,([.spec.matchConstraints.resourceRules[].operations|join(\",\")]|unique|join(\";\"))]|join(\" \")]|first") $(q "$DG" '[.[]|select(.kind=="ValidatingAdmissionPolicyBinding" and .spec.policyName=="openagentix-registry-gateway-identity")|.spec.validationActions|join(",")]|join(" ")')" "Fail CREATE,UPDATE Deny"
eq "the identity policy judges the seven kinds of the gateway guard, with the same groups, and the link kind of Amendment 10" "$(q "$DG" "[$IDP|.spec.matchConstraints.resourceRules|map([.apiGroups,.resources])|tojson]|first")" "$(q "$DG" "[$GGP|.spec.matchConstraints.resourceRules|map([.apiGroups,.resources]) + [[[\"api.kagent.dev\"],[\"remotemcpservers\"]]]|tojson]|first")"
eq "the identity policy looks at the tools namespace and at every account but the controller" "$(q "$DG" "[$IDP|.spec.matchConditions|map(.expression)|join(\" \")|(contains(\"$TNS\") and contains(\"!= \\\"system:serviceaccount:openagentix-system:openagentix-control-plane\\\"\"))]|first")" true
eq "registry off: guard-other has no such condition"       "$(q "$(docs "${CP9[@]}")" '[.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-control-plane-guard-other")|.spec.matchConditions[]|select(.name=="not-a-registry-gateway-object")]|length')" 0
eq "registry off: no gateway guard, no gateway Role"       "$(count "$(docs "${CP9[@]}")" '(.metadata.name|tostring|test("registry-gateway"))')" 0
RGCA=(--set controlPlane.containerAgents.enabled=true --set 'controlPlane.policy.allowedRuntimes={builtin,container}' --set 'controlPlane.policy.runtimes.container.images={registry.local/oa/}')
eq "registry and container agents: the workload guards of accounts and network policies step aside in the tools namespace" "$(q "$(docs "${CP9[@]}" "${RGV[@]}" "${RGCA[@]}")" '[.[]|select(.kind=="ValidatingAdmissionPolicy" and (.metadata.name|test("guard-workload-(serviceaccounts|networkpolicies)$")))|.spec.matchConditions[]|select(.name=="not-a-registry-gateway-object")]|length')" 2
eq "registry and container agents: the other workload guards do not step aside" "$(q "$(docs "${CP9[@]}" "${RGV[@]}" "${RGCA[@]}")" '[.[]|select(.kind=="ValidatingAdmissionPolicy" and (.metadata.name|test("guard-workload-(deployments|services)$")))|.spec.matchConditions[]|select(.name=="not-a-registry-gateway-object")]|length')" 0
eq "registry off with container agents: no workload guard steps aside" "$(q "$(docs "${CP9[@]}" "${RGCA[@]}")" '[.[]|select(.kind=="ValidatingAdmissionPolicy")|.spec.matchConditions[]?|select(.name=="not-a-registry-gateway-object")]|length')" 0
eq "registry on: no Deployment, Service or NetworkPolicy of the gateways is rendered by the chart" "$(count "$DG" '(.kind=="Deployment" or .kind=="Service" or .kind=="NetworkPolicy") and (.metadata.name|tostring|test("tp-|registry-gateway"))')" 0
eq "registry on: the policy checksum follows the gateway caps" "$([ "$(q "$DG" '.[]|select(.kind=="Deployment" and .metadata.name=="openagentix-control-plane")|.spec.template.metadata.annotations|tojson')" != "$(q "$(docs "${CP9[@]}" "${RGV[@]}" --set controlPlane.registry.maxGateways=9)" '.[]|select(.kind=="Deployment" and .metadata.name=="openagentix-control-plane")|.spec.template.metadata.annotations|tojson')" ] && echo differs || echo same)" differs

echo "# registry (ADR 0033 Amendment 10): agents get their tools through the registry"
DA=$(docs "${CP9[@]}" "${RGV[@]}")
KRM='.[]|select(.kind=="Role" and .metadata.name=="openagentix-control-plane")|.rules[]|select(.resources==["remotemcpservers"])|.verbs|join(",")'
eq "registry on: the controller may get, list, watch, create, patch and delete RemoteMCPServers (its gateway links), nothing more" "$(q "$DA" "$KRM")" "get,list,watch,create,patch,delete"
eq "registry off: the controller may only get RemoteMCPServers (as before)" "$(q "$(docs "${CP9[@]}")" "$KRM")" "get"
eq "registry on: the Role that holds the write is in the agents namespace" "$(q "$DA" '.[]|select(.kind=="Role" and .metadata.name=="openagentix-control-plane" and (.rules|map(select(.resources==["remotemcpservers"] and (.verbs|index("create"))))|length)>0)|.metadata.namespace')" "kagent"
eq "registry on: no rule of the controller reads a Secret" "$(q "$DA" '[.[]|select(.kind=="Role" and .metadata.name=="openagentix-control-plane")|.rules[]|select((.resources|index("secrets")) and (.verbs|map(select(.=="get" or .=="list" or .=="watch"))|length>0))]|length')" 0
eq "registry on: the link guard has one Deny binding" "$(q "$DA" '[.[]|select(.kind=="ValidatingAdmissionPolicyBinding" and .spec.policyName=="openagentix-control-plane-guard-registry-link")|.spec.validationActions|join(",")]|join(" ")')" "Deny"
eq "registry off: no link guard" "$(count "$(docs "${CP9[@]}")" '(.metadata.name|tostring|test("registry-link"))')" 0
eq "registry on: the link guard is for the controller, in the agents namespace only" "$(q "$DA" '.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-control-plane-guard-registry-link")|[.spec.matchConditions[].expression|test("kagent|openagentix-control-plane")]|all')" true
eq "registry on: the link guard pins the audience, the name and the URL" "$(q "$DA" '.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-control-plane-guard-registry-link")|[.spec.validations[].expression]|join(" ")|[contains("audiences == [variables.nm]"),contains("svc.cluster.local"),contains("^tp-")]|all')" true
eq "registry on: the policy file carries the status rate, default 20" "$(jq -c '.registry.agentStatusRate' <<<"$(q "$DA" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson')")" 20
eq "registry on: a status rate of 5 reaches the policy file" "$(jq -c '.registry.agentStatusRate' <<<"$(q "$(docs "${CP9[@]}" "${RGV[@]}" --set controlPlane.registry.agentStatusRate=5)" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson')")" 5
for bad in 0 1001 -3 1.5 '"x"'; do
  eq "a status rate of $bad is refused" "$(rgfail "${RGV[@]}" --set-json "controlPlane.registry.agentStatusRate=$bad")" failed
done
eq "a status rate of 1000 is accepted" "$(rgfail "${RGV[@]}" --set controlPlane.registry.agentStatusRate=1000)" rendered
eq "the catalog carries the link settings of the gateways" "$(jq -c '.tools.toolhive.registryGateways|[.linkTimeout,.linkTokenSeconds]' <<<"$(q "$DA" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]|fromjson')")" '["60s",3600]'

echo "# registry (ADR 0033 Amendment 13): the console reads the registry, read-only"
DCR=$(docs "${CP9[@]}" "${RGV[@]}" --set console.enabled=true --set 'controlPlane.registry.namespaces={team-a,security-tools}')
CRR='.[]|select(.kind=="Role" and .metadata.name=="openagentix-console-registry")'
CRB='.[]|select(.kind=="RoleBinding" and .metadata.name=="openagentix-console-registry")'
eq "console and registry on: one Role in each served namespace (the platform namespace too)" "$(q "$DCR" "[$CRR|.metadata.namespace]|sort|join(\",\")")" "openagentix-system,security-tools,team-a"
eq "the Role gets and lists the five registry kinds, nothing else" "$(q "$DCR" "[$CRR|.rules|tojson]|unique|join(\";\")")" '[{"apiGroups":["openagentix.io"],"resources":["toolservers","toolserverversions","toolprofiles","toolprofileversions","registryapprovals"],"verbs":["get","list"]}]'
eq "the Role has no watch, no write, no Secret, no wildcard and no status subresource" "$(q "$DCR" "[$CRR|.rules[]|(.resources+.verbs+.apiGroups)[]|select(.==\"secrets\" or .==\"*\" or .==\"watch\" or .==\"create\" or .==\"update\" or .==\"patch\" or .==\"delete\" or (.|tostring|endswith(\"/status\")))]|length")" 0
eq "each RoleBinding binds that Role to the console ServiceAccount only, in its own namespace" "$(q "$DCR" "[$CRB|[.metadata.namespace,.roleRef.kind,.roleRef.name,(.subjects|map(.kind+\":\"+.namespace+\"/\"+.name)|join(\",\"))]|join(\" \")]|sort|join(\";\")")" "openagentix-system Role openagentix-console-registry ServiceAccount:openagentix-system/openagentix-console;security-tools Role openagentix-console-registry ServiceAccount:openagentix-system/openagentix-console;team-a Role openagentix-console-registry ServiceAccount:openagentix-system/openagentix-console"
eq "the console ServiceAccount has no registry right outside these Roles (no ClusterRole)" "$(q "$DCR" '[.[]|select(.kind=="ClusterRoleBinding")|select(any(.subjects[]?;.name=="openagentix-console"))]|length')" 0
eq "the console still has no permission on Secrets anywhere, registry on" "$(q "$DCR" '[.[]|select(.kind=="RoleBinding" or .kind=="ClusterRoleBinding")|select(any(.subjects[]?;.name=="openagentix-console"))|.roleRef.name] as $names|[.[]|select((.kind=="Role" or .kind=="ClusterRole") and (.metadata.name|IN($names[])))|.rules[]|select(.resources|index("secrets") or index("*"))]|length')" 0
eq "no new chart value: the console reads the served list from the policy file it already mounts" "$(q "$DCR" '.[]|select(.kind=="Deployment" and .metadata.name=="openagentix-console")|[.spec.template.spec.containers[0].env[]|select(.name|test("REGISTRY"))]|length')" 0
eq "the policy file the console mounts holds the served list" "$(jq -c '.registry|[.platformNamespace,.namespaces]' <<<"$(q "$DCR" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson')")" '["openagentix-system",["openagentix-system","team-a","security-tools"]]'
DCV=$(docs "${CP9[@]}" "${RGV[@]}" --set console.enabled=true --set console.viewer=true)
eq "viewer mode gets the same read Role" "$(q "$DCV" "[$CRR|.rules[].verbs[]]|sort|join(\",\")")" "get,list"
eq "registry on, console off: no console registry Role or binding" "$(count "$(docs "${CP9[@]}" "${RGV[@]}")" '.metadata.name=="openagentix-console-registry"')" 0
eq "registry off, console on: no console registry Role or binding" "$(count "$(docs "${CP9[@]}" --set console.enabled=true)" '.metadata.name=="openagentix-console-registry"')" 0
CRX=$(mktemp)
cat >"$CRX" <<'YAML'
controlPlane:
  registry:
    enabled: false
    namespaces: [team-a]
YAML
eq "registry off with its values set and the console on: byte-identical to registry values unset" "$(helm template openagentix "$CHART" -n openagentix-system "${CP9[@]}" --set console.enabled=true -f "$CRX" 2>&1 | shasum -a 256)" "$(helm template openagentix "$CHART" -n openagentix-system "${CP9[@]}" --set console.enabled=true 2>&1 | shasum -a 256)"
rm -f "$CRX"
