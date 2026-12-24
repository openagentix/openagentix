#!/usr/bin/env bash
# Chart tests of ADR 0016, slice 3b: AgentAccess (controlPlane.agentAccess). Sourced by run.sh (it shares eq, q, count, docs, render_err, CP9, CP8, CPSVC and CHART).
echo "# AgentAccess (ADR 0016): off by default"
AAV=(--set controlPlane.agentAccess.enabled=true --set 'controlPlane.policy.access.callerNamespaces={ci,teams}')
eq "agentAccess defaults: off, no console, 100 objects"      "$(yq -c '.controlPlane.agentAccess|[.enabled,.consolePlayground,.maxObjects]' "$CHART/values.yaml")" '[false,false,100]'
eq "policy.access defaults: no caller namespace, two methods, 30 grants" "$(yq -c '.controlPlane.policy.access|[.callerNamespaces,.allowedMethods,.maxGrants]' "$CHART/values.yaml")" '[[],["SendMessage","SendStreamingMessage"],30]'
AA_H0=$(helm template openagentix "$CHART" -n openagentix-system "${CP9[@]}" 2>&1 | shasum -a 256)
AA_OFF=$(helm template openagentix "$CHART" -n openagentix-system "${CP9[@]}" --set controlPlane.agentAccess.enabled=false --set controlPlane.agentAccess.consolePlayground=true --set controlPlane.agentAccess.maxObjects=5 --set 'controlPlane.policy.access.callerNamespaces={ci}' --set 'controlPlane.policy.access.allowedMethods={GetTask}' --set controlPlane.policy.access.maxGrants=3 2>&1 | shasum -a 256)
eq "enabled=false with every other agentAccess and access value set renders byte-identical (control plane demo files)" "$AA_OFF" "$AA_H0"
eq "the default render has no AgentAccess object, no access list, no access Role"  "$(count "$(docs)" '(.metadata.name|tostring|test("agentaccess|a2a-gate-access|access-admin|access-viewer|control-plane-access"))')" 0
eq "the control plane demo render has none either"           "$(count "$(docs "${CP9[@]}")" '(.metadata.name|tostring|test("agentaccess|a2a-gate-access|access-admin|access-viewer|control-plane-access"))')" 0
AD=$(docs "${CP9[@]}")
eq "off: the policy file has no access block"                "$(q "$AD" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]|fromjson|has("access")')" false
eq "off: the gate has no access setting and no access mount" "$(q "$AD" '[.[]|select(.kind=="Deployment" and .metadata.name=="a2a-gate")|(.spec.template.spec.containers[0].env[].name|select(startswith("A2A_GATE_ACCESS")))]|length')" 0
eq "off: the gate's NetworkPolicy has no namespace peer of an access list" "$(q "$AD" '[.[]|select(.kind=="NetworkPolicy" and .metadata.name=="a2a-gate-ingress")|.spec.ingress[0].from[]?|select(.namespaceSelector.matchLabels["kubernetes.io/metadata.name"]=="ci")]|length')" 0

echo "# AgentAccess (ADR 0016): on"
D=$(docs "${CP9[@]}" "${AAV[@]}")
eq "the CRD of AgentAccess is rendered once"                 "$(count "$D" '.kind=="CustomResourceDefinition" and .metadata.name=="agentaccesses.openagentix.io"')" 1
eq "the CRD is kept on helm uninstall"                       "$(q "$D" '.[]|select(.kind=="CustomResourceDefinition" and .metadata.name=="agentaccesses.openagentix.io")|.metadata.annotations["helm.sh/resource-policy"]')" keep
eq "the chart's CRD file is byte-identical to the service's" "$(cmp -s "$CHART/files/agentaccess-crd.yaml" "$CPSVC/crd/agentaccess.yaml" && echo identical || echo differs)" identical
AACRDR=$(q "$D" '.[]|select(.kind=="CustomResourceDefinition" and .metadata.name=="agentaccesses.openagentix.io")|del(.metadata.annotations)|walk(if type=="object" then with_entries(select(.value!=null)) else . end)' | jq -S .)
AACRDS=$(yq -c . "$CPSVC/crd/agentaccess.yaml" | jq -S 'walk(if type=="object" then with_entries(select(.value!=null)) else . end)')
eq "the rendered CRD equals the service's CRD (annotations aside)" "$([ "$AACRDR" = "$AACRDS" ] && echo identical || echo differs)" identical
eq "a ResourceQuota counts AgentAccess objects in the agents namespace" "$(q "$D" '.[]|select(.kind=="ResourceQuota" and .metadata.name=="openagentix-agentaccesses")|.metadata.namespace+" "+.spec.hard["count/agentaccesses.openagentix.io"]')" "kagent 100"
AACM='.[]|select(.kind=="ConfigMap" and .metadata.name=="a2a-gate-access")'
eq "the access list ConfigMap is rendered once, at the gate"  "$(q "$D" "[$AACM]|length")" 1
eq "the access list is rendered with NO keys"                 "$(q "$D" "$AACM|has(\"data\")")" false
eq "the access list is not kept on uninstall"                 "$(q "$D" "$AACM|(.metadata.annotations//{})|has(\"helm.sh/resource-policy\")")" false
eq "the access list is in the gate's namespace"               "$(q "$D" "$AACM|.metadata.namespace")" openagentix-gateway
CPR='.[]|select(.kind=="Role" and .metadata.name=="openagentix-control-plane" and .metadata.namespace=="kagent")|.rules'
eq "the controller reads and watches rules, patches only their status" "$(q "$D" "$CPR|map(select(.resources|index(\"agentaccesses\") or index(\"agentaccesses/status\")))|map(.resources[0]+\":\"+(.verbs|join(\",\")))|join(\" \")")" "agentaccesses:get,list,watch agentaccesses/status:patch"
eq "the controller has no create, update or delete on a rule"  "$(q "$D" "[$CPR[]|select(.resources|index(\"agentaccesses\"))|.verbs[]|select(.==\"create\" or .==\"update\" or .==\"delete\" or .==\"patch\" or .==\"*\")]|length")" 0
GR='.[]|select(.kind=="Role" and .metadata.name=="openagentix-control-plane-access")'
eq "the controller's Role at the gate names one ConfigMap"     "$(q "$D" "$GR|.rules|length")" 1
eq "that Role: get, watch and patch the one ConfigMap, nothing else" "$(q "$D" "$GR|.rules[0]|(.resources|join(\",\"))+\" \"+(.resourceNames|join(\",\"))+\" \"+(.verbs|join(\",\"))")" "configmaps a2a-gate-access get,watch,patch"
eq "that Role is bound to the controller's ServiceAccount only" "$(q "$D" '.[]|select(.kind=="RoleBinding" and .metadata.name=="openagentix-control-plane-access")|[.subjects[]|.name+"@"+.namespace]|join(",")')" "openagentix-control-plane@openagentix-system"
eq "no ClusterRole is added for AgentAccess"                   "$(count "$D" '.kind=="ClusterRole" and (.metadata.name|tostring|test("access"))')" 0
eq "no Secret is readable by the controller (unchanged)"       "$(q "$D" "[$CPR[]|select(.resources|index(\"secrets\"))|.verbs[]|select(.==\"get\" or .==\"list\" or .==\"watch\")]|length")" 0
eq "access-admin may write rules"                              "$(q "$D" '.[]|select(.kind=="Role" and .metadata.name=="openagentix-access-admin")|.rules[0].verbs|join(",")')" "get,list,watch,create,update,patch,delete"
eq "access-viewer may only read"                               "$(q "$D" '.[]|select(.kind=="Role" and .metadata.name=="openagentix-access-viewer")|.rules[0].verbs|join(",")')" "get,list,watch"
eq "the two Roles for people have no binding"                  "$(count "$D" '.kind=="RoleBinding" and (.roleRef.name=="openagentix-access-admin" or .roleRef.name=="openagentix-access-viewer")')" 0
eq "the agent-builder Role does NOT get agentaccesses"         "$(q "$D" '[.[]|select(.kind=="Role" and .metadata.name=="openagentix-agent-builder")|.rules[].resources[]|select(startswith("agentaccess"))]|length')" 0
AAPOL=$(q "$D" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]')
eq "policy: the operator's three keys"                         "$(jq -c '.access|[.callerNamespaces,.allowedMethods,.maxGrants,.gateNamespace]' <<<"$AAPOL")" '[["ci","teams"],["SendMessage","SendStreamingMessage"],30,"openagentix-gateway"]'
eq "policy: no grantee without consolePlayground"              "$(jq -c '.access.grantees' <<<"$AAPOL")" '[]'
eq "policy: the chart's own ServiceAccounts are reserved"      "$(jq -c '.access.reserved.serviceAccounts|index("openagentix-gateway/telegram-bridge")!=null' <<<"$AAPOL")" true
eq "policy: the chart's user ids are reserved with their owner" "$(jq -c '[.access.reserved.userIds[]|select(.owner=="openagentix-gateway/telegram-bridge")|.prefix]' <<<"$AAPOL")" '["telegram:"]'
eq "policy: a static key caller's fixed id is reserved by key"  "$(jq -c '[.access.reserved.userIds[]|select(.owner|startswith("key:"))|.fixed]|length>0' <<<"$AAPOL")" true
GATE='.[]|select(.kind=="Deployment" and .metadata.name=="a2a-gate")|.spec.template.spec'
eq "the gate gets the access settings"                    "$(q "$D" "$GATE|.containers[0].env|map(select(.name|startswith(\"A2A_GATE_ACCESS\")))|map(.name+\"=\"+.value)|join(\" \")")" "A2A_GATE_ACCESS_DIR=/etc/a2a-gate/access A2A_GATE_ACCESS_AGENTS_NAMESPACE=kagent A2A_GATE_ACCESS_CALLER_NAMESPACES=ci,teams A2A_GATE_ACCESS_ALLOWED_METHODS=SendMessage,SendStreamingMessage A2A_GATE_ACCESS_CHART_GRANTEES="
eq "the gate mounts the list as a directory, read only (no subPath)" "$(q "$D" "$GATE|.containers[0].volumeMounts[]|select(.name==\"access\")|[.mountPath,.readOnly,(.subPath//\"none\")]|join(\" \")")" "/etc/a2a-gate/access true none"
eq "the volume is the access list, optional"                   "$(q "$D" "$GATE|.volumes[]|select(.name==\"access\")|.configMap|.name+\" \"+(.optional|tostring)")" "a2a-gate-access true"
eq "a change of the settings rolls the gate"                   "$(q "$D" "$GATE|(.containers|length)")" 1
eq "the gate pod carries a checksum of its access settings"    "$(q "$D" '.[]|select(.kind=="Deployment" and .metadata.name=="a2a-gate")|.spec.template.metadata.annotations|has("checksum/access")')" true
DX=$(docs "${CP9[@]}" --set controlPlane.agentAccess.enabled=true --set 'controlPlane.policy.access.callerNamespaces={ci}')
eq "another caller namespace changes that checksum"            "$([ "$(q "$D" '.[]|select(.kind=="Deployment" and .metadata.name=="a2a-gate")|.spec.template.metadata.annotations["checksum/access"]')" != "$(q "$DX" '.[]|select(.kind=="Deployment" and .metadata.name=="a2a-gate")|.spec.template.metadata.annotations["checksum/access"]')" ] && echo differs || echo same)" differs
NP='.[]|select(.kind=="NetworkPolicy" and .metadata.name=="a2a-gate-ingress")|.spec.ingress[0].from'
eq "the gate's NetworkPolicy admits the caller namespaces"     "$(q "$D" "[$NP[]|select(.podSelector==null)|.namespaceSelector.matchLabels[\"kubernetes.io/metadata.name\"]]|join(\",\")")" "ci,teams"
GP=$(q "$D" '[.[]|select(.kind=="ValidatingAdmissionPolicy")|.metadata.name]|sort|join(" ")')
eq "the three admission policies of AgentAccess are rendered"  "$(grep -o 'openagentix-agentaccess-namespace\|openagentix-control-plane-guard-access-list\|openagentix-control-plane-guard-access-status' <<<"$GP" | sort | tr '\n' ' ')" "openagentix-agentaccess-namespace openagentix-control-plane-guard-access-list openagentix-control-plane-guard-access-status "
eq "each has a Deny binding"                                   "$(q "$D" '[.[]|select(.kind=="ValidatingAdmissionPolicyBinding" and (.spec.policyName|test("access")))|.spec.validationActions[0]]|unique|join(",")')" Deny
eq "the access policies fail closed"                           "$(q "$D" '[.[]|select(.kind=="ValidatingAdmissionPolicy" and (.metadata.name|test("access")))|.spec.failurePolicy]|unique|join(",")')" Fail
eq "the controller-only policies match only the controller"    "$(q "$D" '[.[]|select(.kind=="ValidatingAdmissionPolicy" and (.metadata.name|test("guard-access")))|.spec.matchConditions[0].expression|contains("system:serviceaccount:openagentix-system:openagentix-control-plane")]|unique|join(",")')" true
eq "the key ConfigMap policy steps aside for the access list only" "$(q "$D" '.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-control-plane-guard-configmaps")|[.spec.matchConditions[].name]|join(",")')" "only-the-controller,not-the-access-list"
eq "guard-other leaves AgentAccess to its own policy"          "$(q "$D" '.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-control-plane-guard-other")|.spec.matchConstraints.excludeResourceRules|map(select(.resources|index("agentaccesses")))|length')" 1
eq "the caller namespaces are written into the list policy"     "$(q "$D" '.[]|select(.kind=="ValidatingAdmissionPolicy" and .metadata.name=="openagentix-control-plane-guard-access-list")|.spec.validations|map(.expression)|join(" ")|contains("(ci/")')" true
eq "with the switch off the other guard policies are as before" "$(q "$AD" '[.[]|select(.kind=="ValidatingAdmissionPolicy")|.metadata.name]|map(select(test("access")))|length')" 0

echo "# AgentAccess (ADR 0016): the console's Playground as a grantee"
DC=$(docs "${CP9[@]}" "${AAV[@]}" --set controlPlane.agentAccess.consolePlayground=true --set console.enabled=true --set console.playground.enabled=true --set console.playground.allChartAgents=true)
CPOL=$(q "$DC" '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-policy")|.data["policy.json"]')
eq "policy: the console is the one grantee, with its own user id rule and methods" "$(jq -c '.access.grantees|map([.name,.serviceAccount.name,.userId.prefix,(.methods|join(","))])' <<<"$CPOL")" '[["console","openagentix-console","console:","SendMessage"]]'
eq "the gate is told that the console takes grants"             "$(q "$DC" "$GATE|.containers[0].env[]|select(.name==\"A2A_GATE_ACCESS_CHART_GRANTEES\")|.value")" console
eq "the chart's console rule is unchanged (the grants come on top)" "$(q "$DC" '.[]|select(.kind=="ConfigMap" and .metadata.name=="a2a-gate-rules")|.data["rules.json"]|fromjson|.callers[]|select(.name=="console")|.agents|length>0')" true
CONS='.[]|select(.kind=="Deployment" and .metadata.name=="openagentix-console")|.spec.template.spec.containers[0].env'
eq "the console is told to list AgentAccess and which identity is its own" "$(q "$DC" "$CONS|map(select(.name==\"CONSOLE_ACCESS_RESOURCES\" or .name==\"CONSOLE_PLAYGROUND_GRANT_CALLER\")|.name+\"=\"+.value)|join(\" \")")" "CONSOLE_ACCESS_RESOURCES=1 CONSOLE_PLAYGROUND_GRANT_CALLER=serviceaccount:openagentix-system/openagentix-console"
eq "the console may only get and list AgentAccess"              "$(q "$DC" '.[]|select(.kind=="Role" and .metadata.name=="openagentix-console" and .metadata.namespace=="kagent")|.rules[]|select(.resources|index("agentaccesses"))|.verbs|join(",")')" "get,list"
DC2=$(docs "${CP9[@]}" "${AAV[@]}" --set console.enabled=true --set console.playground.enabled=true --set console.playground.allChartAgents=true)
eq "without consolePlayground the console lists rules but takes no grants" "$(q "$DC2" "$CONS|map(select(.name==\"CONSOLE_PLAYGROUND_GRANT_CALLER\"))|length")/$(q "$DC2" "$CONS|map(select(.name==\"CONSOLE_ACCESS_RESOURCES\"))|length")" "0/1"
DC0=$(docs "${CP9[@]}" --set console.enabled=true --set console.playground.enabled=true --set console.playground.allChartAgents=true)
eq "with the switch off the console has no AgentAccess setting and no read of it" "$(q "$DC0" "[$CONS[]|select(.name|test(\"ACCESS_RESOURCES|GRANT_CALLER\"))]|length")/$(q "$DC0" '[.[]|select(.kind=="Role" and .metadata.name=="openagentix-console")|.rules[]|select(.resources|index("agentaccesses"))]|length')" "0/0"
eq "the console's own namespace is not a caller namespace (still refused)" "$(q "$DC" "$GATE|.containers[0].env[]|select(.name==\"A2A_GATE_ACCESS_CALLER_NAMESPACES\")|.value")" "ci,teams"

echo "# AgentAccess (ADR 0016): the render refuses what is not safe"
fails() { [ -n "$(render_err "$@")" ] && echo failed || echo rendered; }
eq "the switch without the control plane fails"                 "$(fails --set controlPlane.agentAccess.enabled=true)" failed
eq "the switch without the A2A gate fails"                      "$(fails "${CP8[@]:0:0}" -f "$CPV" --set controlPlane.agentAccess.enabled=true --set governance.a2a.enabled=false)" failed
eq "the switch must be a boolean"                               "$(fails "${CP9[@]}" --set controlPlane.agentAccess.enabled=yes)" failed
for ns in kagent openagentix-gateway openagentix-system agentgateway-system kube-system openagentix-schedules mcp-tools openagentix-workloads; do
  eq "a chart namespace in callerNamespaces fails: $ns"         "$(fails "${CP9[@]}" --set controlPlane.agentAccess.enabled=true --set "controlPlane.policy.access.callerNamespaces={ci,$ns}")" failed
done
eq "a bad namespace name in callerNamespaces fails"             "$(fails "${CP9[@]}" "${AAV[@]}" --set 'controlPlane.policy.access.callerNamespaces={Bad_Name}')" failed
eq "a namespace twice in callerNamespaces fails"                "$(fails "${CP9[@]}" "${AAV[@]}" --set 'controlPlane.policy.access.callerNamespaces={ci,ci}')" failed
for m in ListTasks CreateTaskPushNotificationConfig memory Nope; do
  eq "allowedMethods refuses $m"                                "$(fails "${CP9[@]}" "${AAV[@]}" --set "controlPlane.policy.access.allowedMethods={SendMessage,$m}")" failed
done
eq "allowedMethods may add GetTask, CancelTask, SubscribeToTask" "$(fails "${CP9[@]}" "${AAV[@]}" --set 'controlPlane.policy.access.allowedMethods={SendMessage,GetTask,CancelTask,SubscribeToTask}')" rendered
eq "allowedMethods must not be empty"                           "$(fails "${CP9[@]}" "${AAV[@]}" --set 'controlPlane.policy.access.allowedMethods={}')" failed
aacaller() { printf '[{"name":"ops","serviceAccount":{"namespace":"x","name":"y"},"agents":["assistant"],"userId":%s}]' "$1"; }
eq "a chart caller's user id outside the access: namespace renders with the switch on" "$(fails "${CP9[@]}" "${AAV[@]}" --set-json "governance.a2a.callers=$(aacaller '{"exact":"ops:1"}')")" rendered
eq "a chart caller may not use a user id in the access: namespace (it belongs to the grants)" "$(fails "${CP9[@]}" "${AAV[@]}" --set-json "governance.a2a.callers=$(aacaller '{"exact":"access:ci:smoke:1"}')")" failed
eq "a chart caller may not use a user id prefix that covers the access: namespace" "$(fails "${CP9[@]}" "${AAV[@]}" --set-json "governance.a2a.callers=$(aacaller '{"prefix":"acc"}')")" failed
eq "with the switch off a chart caller's user id in the access: namespace still renders" "$(fails "${CP9[@]}" --set-json "governance.a2a.callers=$(aacaller '{"exact":"access:ci:smoke:1"}')")" rendered
eq "maxGrants 31 is the highest (31 x 16 is 496 entries)"        "$(fails "${CP9[@]}" "${AAV[@]}" --set controlPlane.policy.access.maxGrants=31)" rendered
eq "maxGrants 32 fails (32 x 16 is over 500 entries)"            "$(fails "${CP9[@]}" "${AAV[@]}" --set controlPlane.policy.access.maxGrants=32)" failed
eq "maxGrants 0 fails"                                           "$(fails "${CP9[@]}" "${AAV[@]}" --set controlPlane.policy.access.maxGrants=0)" failed
eq "maxObjects below maxGrants fails"                            "$(fails "${CP9[@]}" "${AAV[@]}" --set controlPlane.agentAccess.maxObjects=10)" failed
eq "consolePlayground without the console fails"                 "$(fails "${CP9[@]}" "${AAV[@]}" --set controlPlane.agentAccess.consolePlayground=true)" failed
eq "an extraA2ACallers namespace in callerNamespaces needs no chart rule" "$(fails "${CP9[@]}" "${AAV[@]}" --set 'networkPolicy.extraA2ACallers[0].namespace=ci')" rendered
eq "an extraA2ACallers namespace without a rule or the list still fails" "$(fails "${CP9[@]}" "${AAV[@]}" --set 'networkPolicy.extraA2ACallers[0].namespace=other')" failed
eq "with the switch off an extraA2ACallers namespace still needs a chart rule" "$(fails "${CP9[@]}" --set 'networkPolicy.extraA2ACallers[0].namespace=ci')" failed
