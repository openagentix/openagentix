#!/usr/bin/env bash
# Spike of issue #431 (ADR 0033, section 6): can the tool gateway objects that the controller of registry slice 1 would render for a team's profile version live next to
# the profiles that the chart renders from values, and which objects are they? Run it after `PROFILE=quickstart ./install.sh`, on a throwaway CI cluster only.
# Opt-in: it does nothing without REGISTRY_SPIKE_LIVE=1. It refuses a context that is not a named throwaway cluster (hack/ci/lib/require-ci-context.sh, CI variable
# REGISTRY_SPIKE_CI_CONTEXT). It changes the cluster (see below) and removes what it made on every way out. The workflow: .github/workflows/spike-registry.yml.
#
# What it does, with the stub model only (no paid call, no key, no token printed):
#   1. it records the chart's tool gateways (status, backends, pods) and asks the quick start agent a question that makes it call the tool of the chart profile `lookup`;
#   2. it makes a stand-in for the controller (a ServiceAccount and a Role with the rights of ADR 0033 section 4: create, patch and delete on the gateway kinds, `bind` on one
#      Role, nothing on Secrets) and the output guard of hack/ci/registry-spike/guard.yaml, and then writes the objects below AS that account (kubectl --as);
#   3. the objects are what the controller would render for one remote tool server (the osv proxy of the quick start, reached by its in-cluster URL) in one profile
#      version: a group, an unauthenticated auth config, a server entry that sends a header from a Secret named by derivation, a ServiceAccount, a RoleBinding to one
#      Role, an ingress network policy and the tool gateway (VirtualMCPServer) on that account and that group, owned by the gateway object so that one delete removes all;
#   4. it waits for the gateway to report Ready and the backend ready (the fields the tools adapter reads), lists the tools through it with a token of its own audience,
#      calls one tool, and checks what a wrong audience, a hidden tool, a missing token and the wrong namespace get;
#   5. it checks the constraints of the ADR one by one (names, the account, no Secret right, the credential reference, the guard), each with a control that shows the check
#      could have failed;
#   6. it deletes the gateway object and checks that everything it owned goes, and that the chart's gateways are exactly as before.
# Exit 1 when a check fails. Env: KUBECTL, REGISTRY_SPIKE_WAIT (seconds to wait for Ready, default 300), REGISTRY_SPIKE_ASK (the ask script), REGISTRY_SPIKE_OUT (a directory
# for the notes; default a temporary one).
set -u
[ "${REGISTRY_SPIKE_LIVE:-0}" = 1 ] || { echo "registry-spike-live: set REGISTRY_SPIKE_LIVE=1 to run this against the current cluster (it is opt-in)"; exit 0; }
KBASE=${KUBECTL:-kubectl}
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
. "$HERE/lib/require-ci-context.sh"
KUBECTL=$KBASE; export KUBECTL
require_ci_context registry-spike-live REGISTRY_SPIKE_CI_CONTEXT
CTX_NOW=$($KBASE config current-context 2>/dev/null || true)
K="$KBASE --context=$CTX_NOW"
NS=mcp-tools                      # the tools namespace; the guard names it
CTRLSA=spike-registry-controller
KC="$K --as=system:serviceaccount:$NS:$CTRLSA"      # every write of the controller's objects goes through this
ASK=${REGISTRY_SPIKE_ASK:-$ROOT/hack/ask.sh}
WAIT=${REGISTRY_SPIKE_WAIT:-300}
NAP=${REGISTRY_SPIKE_NAP:-3}       # the pause between polls (the offline test sets 0)
PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "got '$2', want '$3'"; fi; }
obs() { printf '  observed: %s\n' "$1"; }
if [ -n "${REGISTRY_SPIKE_OUT:-}" ]; then mkdir -p "$REGISTRY_SPIKE_OUT"; TD=$(cd "$REGISTRY_SPIKE_OUT" && pwd); else TD=$(mktemp -d); fi
PRIV=$(mktemp -d)                 # the credential value, the tokens and the dump that is searched for the value: never in the notes directory, removed on exit
PF=""; PROBES="sp-probe-ns sp-probe-def sp-probe-def-ok"

# ---- the derived names (ADR 0033 section 4 and 6). The profile and server names are 20 characters, the longest the rules allow ----
h8() { printf '%s' "$1" | { sha256sum 2>/dev/null || shasum -a 256; } | cut -c1-8; }
PROFILE=registryspikeprofile; SERVER=osvregistryspikeserv; TEAMNS=spike-registry
GW="tp-$PROFILE-$(h8 "$TEAMNS/$PROFILE/1")"                      # the tool gateway, its group, its ServiceAccount, its RoleBinding, its network policy
ENTRY="ts-$SERVER-$(h8 "$TEAMNS/$PROFILE/1/$SERVER/1.0.0")"       # the server entry (it is also the backend name, so it prefixes the tool names)
AUD="spike-registry-$GW"
LABELS='"app.kubernetes.io/managed-by":"openagentix-control-plane","openagentix.io/registry-spike":"1"'

free_port() { python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])'; }
cleanup() {
  [ -z "$PF" ] || kill $PF 2>/dev/null
  $K delete virtualmcpserver "$GW" -n "$NS" --ignore-not-found --wait=false >/dev/null 2>&1
  for kind in networkpolicy rolebinding serviceaccount mcpserverentry mcpexternalauthconfig mcpgroup virtualmcpserver role mcpoidcconfig secret; do
    $K delete "$kind" -n "$NS" -l openagentix.io/registry-spike=1 --ignore-not-found --wait=false >/dev/null 2>&1
  done
  $K delete clusterrolebinding spike-registry-jwks-anonymous --ignore-not-found >/dev/null 2>&1
  $K delete validatingadmissionpolicybinding,validatingadmissionpolicy openagentix-spike-registry-gateway-guard --ignore-not-found >/dev/null 2>&1
  for p in $PROBES; do $K delete pod "$p" -n "$NS" --ignore-not-found --wait=false >/dev/null 2>&1; $K delete pod "$p" -n default --ignore-not-found --wait=false >/dev/null 2>&1; done
  $K delete secret "$SEC" -n "$NS" --ignore-not-found >/dev/null 2>&1
  rm -rf "$PRIV"; [ -n "${REGISTRY_SPIKE_OUT:-}" ] || rm -rf "$TD"
}
trap cleanup EXIT
SEC="toolserver.$TEAMNS.$SERVER.$(h8 "http://mcp-osv-proxy.$NS.svc.cluster.local:8080")"   # derived from the origin of the remote server (ADR 0033 section 4)

# ---- what the chart renders, before: the gateways, their backends, their pods ----
snap() {
  { $K get virtualmcpserver -n "$NS" -o json | jq -S '[.items[]|select(.metadata.name|test("^tools(-|$)"))|{name:.metadata.name,uid:.metadata.uid,generation:.metadata.generation,observed:.status.observedGeneration,phase:.status.phase,ready:([.status.conditions[]?|select(.type=="Ready")|.status]|first),backends:([.status.discoveredBackends[]?|{name,status}]|sort_by(.name))}]|sort_by(.name)'
    $K get pods -n "$NS" -l app=virtualmcpserver -o json | jq -S '[.items[]|select(.metadata.labels["toolhive-name"]|test("^tools(-|$)"))|{name:.metadata.name,restarts:([.status.containerStatuses[]?.restartCount]|add)}]|sort_by(.name)'
    $K get mcpgroup tools -n "$NS" -o json | jq -S '{uid:.metadata.uid,entries:(.status.entries//[]),servers:(.status.servers//[])}'
  } 2>/dev/null
}
ask_tool() { "$ASK" quickstart "Look up known vulnerabilities of lodash 4.17.20 (npm)" 2>&1 | grep -c 'osv_query_vulnerability'; }

echo "# 0 the quick start is installed, and the chart's tool gateways are known"
snap > "$TD/s0"
check "the chart's tool gateways are there and Ready (tools and tools-lookup)" "$(jq -rs '[.[0][]|select(.ready=="True")|.name]|join(",")' "$TD/s0" 2>/dev/null | head -c 200)" "tools,tools-lookup"
OSVNS=$($K get service -A --field-selector metadata.name=mcp-osv-proxy -o jsonpath='{.items[0].metadata.namespace}' 2>/dev/null)
check "the tool server osv runs and has its proxy Service (the stand-in for a remote server) in $NS" "$OSVNS" "$NS"
REMOTE="http://mcp-osv-proxy.$NS.svc.cluster.local:8080/mcp"
[ "$(ask_tool)" -ge 1 ] && ok "before: the quick start agent calls osv_query_vulnerability through the chart profile lookup" || bad "before: the quick start agent calls osv_query_vulnerability through the chart profile lookup" "no tool call in the answer"
if [ "$FAIL" -gt 0 ]; then echo; echo "registry-spike-live: passed=$PASS failed=$FAIL (the cluster is not as the spike needs it)"; exit 1; fi

echo "# 1 the stand-in for the controller: its rights (ADR 0033 section 4), the one Role the gateways run under, the identity settings, the credential Secret"
printf 'Bearer spike-%s' "$(head -c 33 /dev/urandom | base64 | tr -dc 'A-Za-z0-9')" > "$PRIV/val"
[ -s "$PRIV/val" ] || { echo "registry-spike-live: could not make a credential value"; exit 1; }
$K apply -f - >/dev/null <<EOF || bad "the harness (ServiceAccount, Roles, RoleBinding, identity settings) is applied" "kubectl apply failed"
apiVersion: v1
kind: ServiceAccount
metadata: {name: $CTRLSA, namespace: $NS, labels: {openagentix.io/registry-spike: "1"}}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: $CTRLSA, namespace: $NS, labels: {openagentix.io/registry-spike: "1"}}
rules:
  - {apiGroups: [toolhive.stacklok.dev], resources: [virtualmcpservers, mcpgroups, mcpserverentries, mcpexternalauthconfigs], verbs: [get, list, watch, create, patch, delete]}
  - {apiGroups: [""], resources: [serviceaccounts], verbs: [get, list, watch, create, patch, delete]}
  - {apiGroups: [rbac.authorization.k8s.io], resources: [rolebindings], verbs: [get, list, watch, create, patch, delete]}
  - {apiGroups: [networking.k8s.io], resources: [networkpolicies], verbs: [get, list, watch, create, patch, delete]}
  - {apiGroups: [rbac.authorization.k8s.io], resources: [roles], verbs: [bind], resourceNames: [spike-registry-gateway]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: $CTRLSA, namespace: $NS, labels: {openagentix.io/registry-spike: "1"}}
subjects: [{kind: ServiceAccount, name: $CTRLSA, namespace: $NS}]
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: $CTRLSA}
---
# the one Role of every registry gateway: the rules of oa.toolServerAccount (charts/openagentix/templates/_helpers.tpl) with no resourceNames, since it is shared
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: spike-registry-gateway, namespace: $NS, labels: {openagentix.io/registry-spike: "1"}}
rules:
  - {apiGroups: [toolhive.stacklok.dev], resources: [mcpgroups, mcpservers, mcpremoteproxies, mcpserverentries, mcpexternalauthconfigs, mcptoolconfigs], verbs: [get, list, watch]}
  - {apiGroups: [toolhive.stacklok.dev], resources: [virtualmcpservers], verbs: [get]}
  - {apiGroups: [toolhive.stacklok.dev], resources: [virtualmcpservers/status], verbs: [update, patch]}
  - {apiGroups: [""], resources: [configmaps], verbs: [get, list, watch]}
---
# a Role that reads Secrets: the control for the refusal to bind a Role the controller does not hold
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: spike-other-secrets, namespace: $NS, labels: {openagentix.io/registry-spike: "1"}}
rules: [{apiGroups: [""], resources: [secrets], verbs: [get, list, watch]}]
EOF
ISS=$($K get --raw /.well-known/openid-configuration 2>/dev/null | jq -r '.issuer // empty'); ISS=${ISS:-https://kubernetes.default.svc.cluster.local}
$K apply -f - >/dev/null <<EOF || bad "the identity settings of the spike are applied" "kubectl apply failed"
# stands for the shared identity settings of the chart (substrate-actor-jwt): it lets the spike call the gateway with a token of the API server
apiVersion: toolhive.stacklok.dev/v1beta1
kind: MCPOIDCConfig
metadata: {name: spike-registry-sa, namespace: $NS, labels: {openagentix.io/registry-spike: "1"}}
spec:
  type: kubernetesServiceAccount
  kubernetesServiceAccount: {issuer: "$ISS", jwksUrl: "https://kubernetes.default.svc/openid/v1/jwks", useClusterAuth: true}
EOF
# ToolHive 0.67.1's gateway fetches the signing keys of the API server without a token, so the spike's own tokens need the same binding the chart makes with
# controlPlane.containerAgents.serviceAccountTokens.anonymousKeys (the quick start without the sample container agent does not have it). Removed on exit.
$K apply -f - >/dev/null <<EOF || bad "the keys of the API server are readable for the spike's tokens" "kubectl apply failed"
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: spike-registry-jwks-anonymous, labels: {openagentix.io/registry-spike: "1"}}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: system:service-account-issuer-discovery}
subjects: [{apiGroup: rbac.authorization.k8s.io, kind: Group, name: system:unauthenticated}]
EOF
# the credential Secret is made by the operator of the cluster, not by the controller; the value never goes into argv or output
$K create secret generic "$SEC" -n "$NS" --from-file=value="$PRIV/val" >/dev/null 2>&1 || bad "the credential Secret $SEC is made" "kubectl create secret failed"
$K label secret "$SEC" -n "$NS" openagentix.io/registry-spike=1 >/dev/null 2>&1

echo "# 2 the rights of the controller account (before the output guard exists, so that a refusal below is the RBAC's)"
can() { $K auth can-i "$@" --as="system:serviceaccount:$NS:$CTRLSA" -n "$NS" 2>/dev/null; }
check "can: create virtualmcpservers, the control that the account has the rights it should" "$(can create virtualmcpservers.toolhive.stacklok.dev)" yes
for r in mcpgroups mcpserverentries mcpexternalauthconfigs; do check "can: create and delete $r" "$(can create $r.toolhive.stacklok.dev) $(can delete $r.toolhive.stacklok.dev)" "yes yes"; done
check "can: create serviceaccounts and rolebindings" "$(can create serviceaccounts) $(can create rolebindings.rbac.authorization.k8s.io)" "yes yes"
check "can: bind the one Role spike-registry-gateway" "$(can bind roles.rbac.authorization.k8s.io/spike-registry-gateway)" yes
check "can not: bind another Role (spike-other-secrets)" "$(can bind roles.rbac.authorization.k8s.io/spike-other-secrets)" no
check "can not: escalate roles" "$(can escalate roles.rbac.authorization.k8s.io)" no
check "can not: get, list or create secrets" "$(can get secrets) $(can list secrets) $(can create secrets)" "no no no"
check "can not: create pods, deployments or roles" "$(can create pods) $(can create deployments.apps) $(can create roles.rbac.authorization.k8s.io)" "no no no"
rbac_err() { grep -qE 'forbidden|not currently held' <<<"$1" && ! grep -q 'ValidatingAdmissionPolicy' <<<"$1"; }
BINDOTHER=$($KC create rolebinding "$GW" -n "$NS" --role=spike-other-secrets --serviceaccount="$NS:$GW" --dry-run=server 2>&1); RC=$?
[ "$RC" != 0 ] && rbac_err "$BINDOTHER" && ok "a RoleBinding to a Role that reads Secrets is refused by the RBAC (no bind on it, and the rights are not held)" || bad "a RoleBinding to a Role that reads Secrets is refused by the RBAC" "exit $RC: $(printf '%s' "$BINDOTHER" | head -c 300)"
BINDOK=$($KC create rolebinding "$GW" -n "$NS" --role=spike-registry-gateway --serviceaccount="$NS:$GW" --dry-run=server 2>&1); RC=$?
check "the control: a RoleBinding to the one Role spike-registry-gateway is accepted (server dry run)" "$RC" 0
ROLE_STATUS='{"apiVersion":"rbac.authorization.k8s.io/v1","kind":"Role","metadata":{"name":"'"$GW"'","namespace":"'"$NS"'"},"rules":[{"apiGroups":["toolhive.stacklok.dev"],"resources":["virtualmcpservers/status"],"verbs":["update"],"resourceNames":["'"$GW"'"]}]}'
ROLEOUT=$(printf '%s' "$ROLE_STATUS" | $KC create -f - --dry-run=server 2>&1); RC=$?
[ "$RC" != 0 ] && rbac_err "$ROLEOUT" && ok "a Role of its own for one gateway (status update by resourceNames) is refused: the controller does not hold that right, and holds no escalate" || bad "a per-gateway Role is refused to the controller" "exit $RC: $(printf '%s' "$ROLEOUT" | head -c 300)"
check "the control: the same Role is accepted from the cluster admin (server dry run)" "$(printf '%s' "$ROLE_STATUS" | $K create -f - --dry-run=server >/dev/null 2>&1; echo $?)" 0
$KC get secret "$SEC" -n "$NS" >/dev/null 2>&1; check "the controller cannot get the credential Secret" "$?" 1
$K get secret "$SEC" -n "$NS" >/dev/null 2>&1; check "the control: the cluster admin can get it" "$?" 0

echo "# 3 the output guard (hack/ci/registry-spike/guard.yaml) is applied, then the objects of the controller are written through it"
$K apply -f "$HERE/registry-spike/guard.yaml" >/dev/null 2>&1 || bad "the output guard is applied" "kubectl apply failed"
BADSA='{"apiVersion":"v1","kind":"ServiceAccount","metadata":{"name":"default-x","namespace":"'"$NS"'"}}'
GUARDED=no; for _ in $(seq 1 40); do printf '%s' "$BADSA" | $KC create -f - --dry-run=server 2>&1 | grep -q 'ValidatingAdmissionPolicy' && { GUARDED=yes; break; }; sleep "$NAP"; done
check "the output guard is enforced: a ServiceAccount that does not carry a derived name is refused" "$GUARDED" yes
mkobj() { $KC create -f - 2>&1; }
SAJ='{"apiVersion":"v1","kind":"ServiceAccount","metadata":{"name":"'"$GW"'","namespace":"'"$NS"'","labels":{'"$LABELS"'}}}'
RBJ='{"apiVersion":"rbac.authorization.k8s.io/v1","kind":"RoleBinding","metadata":{"name":"'"$GW"'","namespace":"'"$NS"'","labels":{'"$LABELS"'}},"subjects":[{"kind":"ServiceAccount","name":"'"$GW"'","namespace":"'"$NS"'"}],"roleRef":{"apiGroup":"rbac.authorization.k8s.io","kind":"Role","name":"spike-registry-gateway"}}'
mk() { printf '%s' "$1" | $KC create -f - >/dev/null 2>"$TD/err" && echo created || { echo "refused: $(head -c 300 "$TD/err")"; }; }
check "the controller makes the ServiceAccount $GW (derived name, ${#GW} characters)" "$(mk "$SAJ")" created
check "the controller makes the RoleBinding $GW to the one Role" "$(mk "$RBJ")" created
# The four objects of one profile version with one remote server (jq builds them, so the same JSON feeds the create and the guard probes below)
GRP=$(jq -nc --arg gw "$GW" --arg ns "$NS" --arg pv "$TEAMNS/$PROFILE/1" --argjson l "{$LABELS}" '{apiVersion:"toolhive.stacklok.dev/v1beta1",kind:"MCPGroup",metadata:{name:$gw,namespace:$ns,labels:$l},spec:{description:("Backends of the tool profile version "+$pv)}}')
AUTHC=$(jq -nc --arg e "$ENTRY" --arg ns "$NS" --argjson l "{$LABELS}" '{apiVersion:"toolhive.stacklok.dev/v1beta1",kind:"MCPExternalAuthConfig",metadata:{name:($e+"-noauth"),namespace:$ns,labels:$l},spec:{type:"unauthenticated"}}')
EN=$(jq -nc --arg gw "$GW" --arg e "$ENTRY" --arg ns "$NS" --arg url "$REMOTE" --arg sec "$SEC" --argjson l "{$LABELS}" '{apiVersion:"toolhive.stacklok.dev/v1beta1",kind:"MCPServerEntry",metadata:{name:$e,namespace:$ns,labels:$l},spec:{groupRef:{name:$gw},remoteUrl:$url,transport:"streamable-http",allowPrivateEndpoint:true,externalAuthConfigRef:{name:($e+"-noauth")},headerForward:{addHeadersFromSecret:[{headerName:"Authorization",valueSecretRef:{name:$sec,key:"value"}}]}}}')
VM=$(jq -nc --arg gw "$GW" --arg e "$ENTRY" --arg ns "$NS" --arg aud "$AUD" --argjson l "{$LABELS}" '{apiVersion:"toolhive.stacklok.dev/v1beta1",kind:"VirtualMCPServer",metadata:{name:$gw,namespace:$ns,labels:$l},spec:{groupRef:{name:$gw},serviceAccount:$gw,config:{aggregation:{conflictResolution:"prefix",conflictResolutionConfig:{prefixFormat:"{workload}_"},defaultToolVisibility:"deny",tools:[{workload:$e,filter:["query_vulnerability"]}]},audit:{enabled:true,includeRequestData:false,includeResponseData:false}},incomingAuth:{type:"oidc",oidcConfigRef:{name:"spike-registry-sa",audience:$aud},authzConfig:{type:"inline",inline:{policies:[("permit(principal, action == Action::\"call_tool\", resource == Tool::\""+$e+"_query_vulnerability\");"),"permit(principal, action == Action::\"list_tools\", resource);"]}}},outgoingAuth:{source:"discovered"}}}')
jq -nc --argjson a "$GRP" --argjson b "$AUTHC" --argjson c "$EN" --argjson d "$VM" '{apiVersion:"v1",kind:"List",items:[$a,$b,$c,$d]}' > "$TD/objs.json"
CREATE=$($KC create -f "$TD/objs.json" 2>&1); RC=$?
check "the controller makes the group, the auth config, the server entry and the gateway through the guard" "$RC" 0
[ "$RC" = 0 ] || echo "       $(printf '%s' "$CREATE" | head -c 400)"
VUID=$($K get virtualmcpserver "$GW" -n "$NS" -o jsonpath='{.metadata.uid}' 2>/dev/null)
OWNER='{"metadata":{"ownerReferences":[{"apiVersion":"toolhive.stacklok.dev/v1beta1","kind":"VirtualMCPServer","name":"'"$GW"'","uid":"'"$VUID"'","blockOwnerDeletion":false}]}}'
OWNOK=0
for ref in "serviceaccount/$GW" "rolebinding.rbac.authorization.k8s.io/$GW" "mcpgroup/$GW" "mcpexternalauthconfig/$ENTRY-noauth" "mcpserverentry/$ENTRY"; do
  $KC patch "$ref" -n "$NS" --type merge -p "$OWNER" >/dev/null 2>&1 && OWNOK=$((OWNOK+1))
done
check "the controller sets the gateway as the owner of the five objects it made (patch passes the guard)" "$OWNOK" 5

echo "# 4 the gateway becomes Ready, with the fields the tools adapter reads (conditions[Ready], observedGeneration, discoveredBackends[].name and .status)"
state() { $K get virtualmcpserver "$GW" -n "$NS" -o json 2>/dev/null | jq -r --arg e "$ENTRY" '(.status.observedGeneration // -1) as $o | (.metadata.generation // 0) as $g | ([.status.conditions[]?|select(.type=="Ready")|.status]|first // "none") as $r | ([.status.discoveredBackends[]?|select(.name==$e and .status=="ready")]|length) as $b | "\(if $o>=$g then "current" else "stale" end) \($r) \($b)"'; }
ST=""; START=$(date +%s); while [ $(( $(date +%s) - START )) -lt "$WAIT" ]; do ST=$(state); [ "$ST" = "current True 1" ] && break; sleep "$NAP"; done
check "the gateway reports a current status, Ready True and the entry as a ready backend (after $(( $(date +%s) - START )) s)" "$ST" "current True 1"
if [ "$ST" != "current True 1" ]; then
  $K get virtualmcpserver "$GW" -n "$NS" -o json 2>/dev/null | jq -c '{phase:.status.phase,message:.status.message,conditions:[.status.conditions[]?|{type,status,reason}],backends:.status.discoveredBackends}' | head -c 1500
  $K get mcpserverentry "$ENTRY" -n "$NS" -o json 2>/dev/null | jq -c '[.status.conditions[]?|{type,status,reason}]' | head -c 800
fi
obs "ready after $(( $(date +%s) - START )) s from the create of the objects"
$K get virtualmcpserver "$GW" -n "$NS" -o json > "$TD/vmcp.json" 2>/dev/null

echo "# 5 what the operator made on its own, and what it did not"
owned() { $K get "$1" -n "$NS" -o json 2>/dev/null | jq -r --arg u "$VUID" '[.items[]|select(any(.metadata.ownerReferences[]?; .uid==$u))|.metadata.name]|sort|join(",")'; }
check "owned by the gateway: Deployment $GW" "$(owned deployments)" "$GW"
check "owned by the gateway: Service vmcp-$GW" "$(owned services)" "vmcp-$GW"
check "owned by the gateway: ConfigMap $GW-vmcp-config" "$(owned configmaps)" "$GW-vmcp-config"
check "owned by the gateway: Secret $GW-hmac-secret (made by the operator, a session key; the pod gets it as an environment value)" "$(owned secrets)" "$GW-hmac-secret"
check "the operator made no ServiceAccount, Role or RoleBinding $GW-vmcp (spec.serviceAccount is set)" "$($K get serviceaccount,role,rolebinding -n "$NS" -o name 2>/dev/null | grep -c "$GW-vmcp")" 0
check "the control: it did for a chart gateway that sets no serviceAccount (the quick start default): tools-lookup-vmcp exists" "$($K get serviceaccount tools-lookup-vmcp -n "$NS" -o name 2>/dev/null | wc -l | tr -d ' ')" 1
check "the gateway pod runs as the ServiceAccount $GW" "$($K get deployment "$GW" -n "$NS" -o jsonpath='{.spec.template.spec.serviceAccountName}' 2>/dev/null)" "$GW"
MAXLEN=$(printf '%s\n' "$GW" "vmcp-$GW" "$GW-vmcp-config" "$GW-hmac-secret" "$ENTRY" "$ENTRY-noauth" "$SEC" | awk '{ if (length($0)>m) m=length($0) } END { print m }')
obs "the longest derived name in this run has $MAXLEN characters (gateway $GW: ${#GW}, entry $ENTRY: ${#ENTRY}, credential Secret: ${#SEC})"
check "every derived name that is a DNS label is at most 63 characters, and the Secret name at most 253" "$([ "$(printf '%s\n' "$GW" "vmcp-$GW" "$GW-vmcp-config" "$GW-hmac-secret" "$ENTRY-noauth" | awk '{ if (length($0)>m) m=length($0) } END { print m }')" -le 63 ] && [ ${#SEC} -le 253 ] && echo yes || echo no)" yes

echo "# 6 the credential: a reference to the derived Secret, resolved by the kubelet, no value anywhere the controller or the pod can read through the API"
$K get pods -n "$NS" -l "app=virtualmcpserver,toolhive-name=$GW" -o json > "$TD/pod.json" 2>/dev/null
check "the gateway pod has an environment value from a reference to the Secret $SEC and no plain value for it" "$(jq -r --arg s "$SEC" '[.items[0].spec.containers[].env[]?|select(.valueFrom.secretKeyRef.name==$s)]|length|tostring' "$TD/pod.json" 2>/dev/null) $(jq -r '[.items[0].spec.containers[].env[]?|select(.name|test("HEADER_FORWARD"))|select(.value!=null and (.name|test("SECRET")))]|length' "$TD/pod.json" 2>/dev/null)" "1 0"
check "no other pod of the tools namespace refers to the credential Secret (the chart's gateways do not)" "$($K get pods -n "$NS" -o json 2>/dev/null | jq -r --arg s "$SEC" --arg g "$GW" '[.items[]|select(.metadata.labels["toolhive-name"]!=$g)|select(tostring|contains($s))]|length')" 0
check "the pod mounts no Secret volume" "$(jq -r '[.items[0].spec.volumes[]?|select(.secret!=null)]|length' "$TD/pod.json" 2>/dev/null)" 0
GWSA="system:serviceaccount:$NS:$GW"
check "the control: the gateway's account can get virtualmcpservers (its Role works)" "$($K auth can-i get virtualmcpservers.toolhive.stacklok.dev --as="$GWSA" -n "$NS" 2>/dev/null)" yes
check "the gateway's account cannot get, list or watch Secrets" "$($K auth can-i get secrets --as="$GWSA" -n "$NS" 2>/dev/null) $($K auth can-i list secrets --as="$GWSA" -n "$NS" 2>/dev/null) $($K auth can-i watch secrets --as="$GWSA" -n "$NS" 2>/dev/null)" "no no no"
check "the gateway's account cannot create pods or statefulsets" "$($K auth can-i create pods --as="$GWSA" -n "$NS" 2>/dev/null) $($K auth can-i create statefulsets.apps --as="$GWSA" -n "$NS" 2>/dev/null)" "no no"
check "the control: the operator's account of the chart gateway tools-lookup-vmcp can read Secrets (what the spec.serviceAccount field avoids)" "$($K auth can-i get secrets --as="system:serviceaccount:$NS:tools-lookup-vmcp" -n "$NS" 2>/dev/null)" yes
{ $K get virtualmcpserver,mcpserverentry,mcpgroup,mcpexternalauthconfig,deployment,configmap,service,serviceaccount,rolebinding,role,networkpolicy -n "$NS" -o json; $K get events -n "$NS" -o json; $K logs -n "$NS" "deploy/$GW" --all-containers --tail=500; } > "$PRIV/dump" 2>&1
check "the control for the search: the dump holds the Secret's name" "$(grep -c -F "$SEC" "$PRIV/dump" | awk '{print ($1>0)?"yes":"no"}')" yes
check "the credential value is in no object, event or log of the gateway (searched by value, from a file)" "$(grep -c -F -f "$PRIV/val" "$PRIV/dump" | tr -d ' ')" 0

echo "# 7 tools through the gateway, with the token of its audience"
PORT=$(free_port)
$K port-forward -n "$NS" "svc/vmcp-$GW" "$PORT:4483" >/dev/null 2>&1 & PF=$!
tok() { $K create token default -n "$NS" --audience "$1" --duration 10m 2>/dev/null; }
mcp_post() {  # mcp_post <token file or -> <session id or -> <json>: prints the JSON-RPC answer (the data line of an event stream, or the body)
  local tf=$1 sid=$2 body=$3 out hdr=() auth=()
  [ "$sid" = - ] || hdr=(-H "Mcp-Session-Id: $sid")
  [ "$tf" = - ] || { printf 'header = "Authorization: Bearer %s"\n' "$(cat "$tf")" > "$PRIV/cfg"; auth=(-K "$PRIV/cfg"); }
  out=$(curl -s -m 30 -D "$TD/h" ${auth[@]+"${auth[@]}"} -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' ${hdr[@]+"${hdr[@]}"} -d "$body" "http://127.0.0.1:$PORT/mcp" 2>/dev/null)
  if grep -q '^data:' <<<"$out"; then sed -n 's/^data: *//p' <<<"$out" | tail -1; else printf '%s' "$out"; fi
}
INIT='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"registry-spike","version":"0"}}}'
mcp_code() { # <token file or -> : the HTTP status of an initialize
  local auth=(); [ "$1" = - ] || { printf 'header = "Authorization: Bearer %s"\n' "$(cat "$1")" > "$PRIV/cfg"; auth=(-K "$PRIV/cfg"); }
  curl -s -o /dev/null -w '%{http_code}' -m 20 ${auth[@]+"${auth[@]}"} -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d "$INIT" "http://127.0.0.1:$PORT/mcp" 2>/dev/null
}
mcp_open() { # <token file>: the session id
  mcp_post "$1" - "$INIT" >/dev/null
  local sid; sid=$(grep -i '^mcp-session-id:' "$TD/h" | tr -d '\r' | awk '{print $2}')
  [ -z "$sid" ] || mcp_post "$1" "$sid" '{"jsonrpc":"2.0","method":"notifications/initialized"}' >/dev/null
  printf '%s' "${sid:--}"
}
mcp_call() { mcp_post "$1" "$2" "{\"jsonrpc\":\"2.0\",\"id\":$3,\"method\":\"$4\",\"params\":$5}"; }
tok "$AUD" > "$PRIV/tg"; tok "spike-registry-another" > "$PRIV/tw"
check "the tokens were made" "$([ -s "$PRIV/tg" ] && [ -s "$PRIV/tw" ] && echo yes || echo no)" yes
SID=-; for _ in $(seq 1 12); do SID=$(mcp_open "$PRIV/tg"); [ "$SID" != - ] && break; sleep "$NAP"; done
check "a session opens with the token of the gateway's audience (the control for the refusals below)" "$([ "$SID" != - ] && echo yes || echo no)" yes
if [ "$SID" = - ]; then
  echo "       the answer to initialize: $(mcp_post "$PRIV/tg" - "$INIT" | head -c 700)"
  echo "       the gateway log (tail, tokens cut):"; $K logs -n "$NS" "deploy/$GW" --all-containers --tail=30 2>&1 | sed -E 's/eyJ[A-Za-z0-9._-]+/<jwt>/g' | cut -c1-300 | sed 's/^/         /'
fi
check "a token of another audience is refused (HTTP 401)" "$(mcp_code "$PRIV/tw")" 401
check "no token is refused (HTTP 401)" "$(mcp_code -)" 401
LIST=$(mcp_call "$PRIV/tg" "$SID" 2 tools/list '{}')
check "tools/list names exactly the one tool of the profile version, prefixed with the entry name" "$(jq -r '[.result.tools[]?.name]|join(" ")' <<<"$LIST" 2>/dev/null)" "${ENTRY}_query_vulnerability"
obs "the agent-side tool name is ${ENTRY}_query_vulnerability (${#ENTRY} + 1 + 19 = $(( ${#ENTRY} + 20 )) characters)"
OK=false; for _ in 1 2 3; do
  CALL=$(mcp_call "$PRIV/tg" "$SID" 3 tools/call '{"name":"'"$ENTRY"'_query_vulnerability","arguments":{"package_name":"lodash","ecosystem":"npm","version":"4.17.15"}}')
  [ "$(jq -r '(.error==null and .result!=null and ((.result.isError//false)==false))|tostring' <<<"$CALL" 2>/dev/null)" = true ] && { OK=true; break; }; sleep "$NAP"
done
echo "       the call answered: $(printf '%s' "$CALL" | cut -c1-500)"
check "a call of the tool answers (the gateway reached the remote server through its entry)" "$OK" true
HID=$(mcp_call "$PRIV/tg" "$SID" 4 tools/call '{"name":"'"$ENTRY"'_get_vulnerability","arguments":{"id":"GHSA-jf85-cpcp-j695"}}')
check "a tool of the same server that the profile version does not list is refused (the control: the listed call answered above)" "$(jq -r '((.error!=null) or (.result.isError==true))|tostring' <<<"$HID" 2>/dev/null)" true
kill $PF 2>/dev/null; PF=""

$K logs -n "$NS" "deploy/$GW" --all-containers --tail=400 2>&1 | sed -E 's/eyJ[A-Za-z0-9._-]+/<jwt>/g' > "$TD/gateway.log"
$K get virtualmcpserver,mcpserverentry,mcpgroup,mcpexternalauthconfig,serviceaccount,rolebinding -n "$NS" -l openagentix.io/registry-spike=1 -o json 2>/dev/null | jq '.items|=map(del(.metadata.managedFields))' > "$TD/objects-as-stored.json"
echo "# 8 the chart's gateways are untouched while the controller's objects exist, and the two groups are separate"
snap > "$TD/s1"
check "the chart's gateways, their backends, their pods and their group are exactly as before (status, uids, restarts)" "$(cmp -s "$TD/s0" "$TD/s1" && echo same || echo different)" same
check "the group of the chart lists no entry of the controller, and the control: the group of the controller lists its entry" "$($K get mcpgroup tools -n "$NS" -o json | jq -r --arg e "$ENTRY" '[.status.entries[]?|select(.==$e)]|length') $($K get mcpgroup "$GW" -n "$NS" -o json | jq -r --arg e "$ENTRY" '[.status.entries[]?|select(.==$e)]|length')" "0 1"
check "the backends of the controller's gateway are only its own entry (no backend of the chart's group)" "$(jq -r '[.status.discoveredBackends[]?.name]|join(",")' "$TD/vmcp.json")" "$ENTRY"
check "no backend of the chart's gateway tools-lookup is the controller's entry, and the control: it has backends" "$($K get virtualmcpserver tools-lookup -n "$NS" -o json | jq -r --arg e "$ENTRY" '([.status.discoveredBackends[]?|select(.name==$e)]|length|tostring)+" "+([.status.discoveredBackends[]?]|length>0|tostring)')" "0 true"
RELNS=$(helm list -A --kube-context "$CTX_NOW" -o json 2>/dev/null | jq -r '.[]|select(.name=="openagentix")|.namespace' | head -1)
if command -v helm >/dev/null 2>&1 && [ -n "$RELNS" ]; then
  MAN=$(helm get manifest openagentix -n "$RELNS" --kube-context "$CTX_NOW" 2>/dev/null)
  check "the Helm release manifest names the chart's gateway and not the controller's objects (so a Helm upgrade does not own them)" "$(grep -c 'name: tools-lookup$' <<<"$MAN" | awk '{print ($1>0)?"chart":"no"}') $(grep -c -- "$GW" <<<"$MAN")" "chart 0"
else obs "helm or the release was not found: the check of the release manifest is skipped"; fi
[ "$(ask_tool)" -ge 1 ] && ok "during: the quick start agent still calls osv_query_vulnerability through the chart profile lookup" || bad "during: the quick start agent still calls osv_query_vulnerability" "no tool call in the answer"

echo "# 9 the output guard refuses what the controller must not write (server dry runs; each refusal names the policy)"
guard_refuses() { # <name> <json>: a dry-run create as the controller, refused by the policy
  local out rc; out=$(printf '%s' "$2" | $KC create -f - --dry-run=server 2>&1); rc=$?
  [ "$rc" != 0 ] && grep -q 'ValidatingAdmissionPolicy' <<<"$out" && ok "refused by the guard: $1" || bad "refused by the guard: $1" "exit $rc: $(printf '%s' "$out" | head -c 300)"
}
{
  # the controls: the objects with the derived names pass the same dry run when the name is new
  CTRLOUT=$(jq -c '.metadata.name="tp-registryspikeprofile-00000000"|.spec.groupRef.name="tp-registryspikeprofile-00000000"|.spec.serviceAccount="tp-registryspikeprofile-00000000"' <<<"$VM" | $KC create -f - --dry-run=server 2>&1); RC=$?
  check "the control: a gateway object with derived names passes the guard (server dry run)" "$RC" 0
  [ "$RC" = 0 ] || echo "       $(printf '%s' "$CTRLOUT" | head -c 300)"
  guard_refuses "a gateway on the account of a chart gateway (spec.serviceAccount tools-lookup-vmcp)" "$(jq -c '.metadata.name="tp-registryspikeprofile-00000001"|.spec.groupRef.name="tp-registryspikeprofile-00000001"|.spec.serviceAccount="tools-lookup-vmcp"' <<<"$VM")"
  guard_refuses "a gateway with no serviceAccount (the operator would make its own Role that reads Secrets)" "$(jq -c '.metadata.name="tp-registryspikeprofile-00000002"|.spec.groupRef.name="tp-registryspikeprofile-00000002"|del(.spec.serviceAccount)' <<<"$VM")"
  guard_refuses "a gateway with a podTemplateSpec (a volume or an environment value from any Secret)" "$(jq -c '.metadata.name="tp-registryspikeprofile-00000003"|.spec.groupRef.name="tp-registryspikeprofile-00000003"|.spec.serviceAccount=.metadata.name|.spec.podTemplateSpec={"spec":{"volumes":[]}}' <<<"$VM")"
  guard_refuses "a gateway named like a chart gateway (tools-lookup)" "$(jq -c '.metadata.name="tools-lookup"|.spec.groupRef.name="tools-lookup"|.spec.serviceAccount="tools-lookup"' <<<"$VM")"
  guard_refuses "a server entry that names a Secret of someone else (records-mcp-auth)" "$(jq -c '.metadata.name="ts-other-00000004"|.spec.externalAuthConfigRef.name="ts-other-00000004-noauth"|.spec.headerForward.addHeadersFromSecret[0].valueSecretRef.name="records-mcp-auth"' <<<"$EN")"
  guard_refuses "a server entry in the group of the chart (tools)" "$(jq -c '.metadata.name="ts-other-00000005"|.spec.externalAuthConfigRef.name="ts-other-00000005-noauth"|.spec.groupRef.name="tools"' <<<"$EN")"
}
RBCTRL=$(printf '%s' '{"apiVersion":"rbac.authorization.k8s.io/v1","kind":"RoleBinding","metadata":{"name":"tp-registryspikeprofile-00000006","namespace":"'"$NS"'"},"subjects":[{"kind":"ServiceAccount","name":"tp-registryspikeprofile-00000006","namespace":"'"$NS"'"}],"roleRef":{"apiGroup":"rbac.authorization.k8s.io","kind":"Role","name":"spike-registry-gateway"}}' | $KC create -f - --dry-run=server >/dev/null 2>&1; echo $?)
check "the control: that RoleBinding (derived name, the one Role) passes the guard and the RBAC" "$RBCTRL" 0
guard_refuses "a RoleBinding that names another account as its subject" '{"apiVersion":"rbac.authorization.k8s.io/v1","kind":"RoleBinding","metadata":{"name":"tp-registryspikeprofile-00000007","namespace":"'"$NS"'"},"subjects":[{"kind":"ServiceAccount","name":"default","namespace":"'"$NS"'"}],"roleRef":{"apiGroup":"rbac.authorization.k8s.io","kind":"Role","name":"spike-registry-gateway"}}'

echo "# 10 ingress to the gateway: the namespace denies by default, so the controller (or the chart) must render a policy for each gateway"
mkpod() { # <name> <namespace> <labels json>
  $K apply -f - >/dev/null <<EOF
{"apiVersion":"v1","kind":"Pod","metadata":{"name":"$1","namespace":"$2","labels":$3},"spec":{"restartPolicy":"Never","automountServiceAccountToken":false,"securityContext":{"runAsNonRoot":true,"runAsUser":65532,"runAsGroup":65532,"seccompProfile":{"type":"RuntimeDefault"}},"containers":[{"name":"curl","image":"${CURL_IMAGE:-curlimages/curl:8.10.1}","command":["sleep","300"],"securityContext":{"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"]}}}]}}
EOF
}
mkpod sp-probe-ns "$NS" '{"app":"sp-probe"}'; mkpod sp-probe-def default '{"app":"sp-probe"}'; mkpod sp-probe-def-ok default '{"app":"sp-probe","spike-client":"true"}'
$K wait pod/sp-probe-ns -n "$NS" --for=condition=Ready --timeout=180s >/dev/null 2>&1; $K wait pod/sp-probe-def pod/sp-probe-def-ok -n default --for=condition=Ready --timeout=180s >/dev/null 2>&1
URL="http://vmcp-$GW.$NS.svc.cluster.local:4483/mcp"
code() { $K exec -n "$1" "$2" -- curl -s -o /dev/null -w '%{http_code}' -m 8 "$URL" 2>/dev/null; }
C_NS=$(code "$NS" sp-probe-ns); C_DEF=$(code default sp-probe-def)
check "the control: a pod in the tools namespace reaches the gateway (some HTTP status, not 000)" "$([ -n "$C_NS" ] && [ "$C_NS" != 000 ] && echo yes || echo "no ($C_NS)")" yes
if [ -n "$C_DEF" ] && [ "$C_DEF" != 000 ]; then
  obs "a pod in the default namespace REACHED the gateway before any policy of the controller (HTTP $C_DEF): this network plugin does not enforce ingress, so the policy part is not shown here"
else
  ok "a pod in the default namespace does not reach the gateway before a policy admits it (the namespace's default deny covers the new pod)"
  NPJ='{"apiVersion":"networking.k8s.io/v1","kind":"NetworkPolicy","metadata":{"name":"'"$GW"'","namespace":"'"$NS"'","labels":{'"$LABELS"'},"ownerReferences":[{"apiVersion":"toolhive.stacklok.dev/v1beta1","kind":"VirtualMCPServer","name":"'"$GW"'","uid":"'"$VUID"'"}]},"spec":{"podSelector":{"matchLabels":{"app":"virtualmcpserver","toolhive-name":"'"$GW"'"}},"policyTypes":["Ingress"],"ingress":[{"ports":[{"protocol":"TCP","port":4483}],"from":[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"default"}},"podSelector":{"matchLabels":{"spike-client":"true"}}}]}]}}'
  check "the controller makes the ingress NetworkPolicy $GW (selects only its own gateway's pods)" "$(mk "$NPJ")" created
  sleep "$NAP"
  check "a pod that the policy names reaches the gateway" "$(c=$(code default sp-probe-def-ok); [ -n "$c" ] && [ "$c" != 000 ] && echo yes || echo "no ($c)")" yes
  check "a pod in the same namespace as the first, that the policy does not name, still does not" "$(c=$(code default sp-probe-def); [ "$c" = 000 ] || [ -z "$c" ] && echo refused || echo "reached ($c)")" refused
  guard_refuses "a network policy that selects every pod of the namespace" '{"apiVersion":"networking.k8s.io/v1","kind":"NetworkPolicy","metadata":{"name":"tp-registryspikeprofile-00000008","namespace":"'"$NS"'"},"spec":{"podSelector":{"matchLabels":{}},"policyTypes":["Ingress"]}}'
fi

echo "# 11 a retirement is one delete: the gateway object goes, and everything it owns goes with it"
left_count() { $K get deployment,service,configmap,secret,serviceaccount,rolebinding,networkpolicy,mcpgroup,mcpserverentry,mcpexternalauthconfig,virtualmcpserver -n "$NS" -o name 2>/dev/null | grep -c -E "$GW|$ENTRY" || true; }
BEFORE=$(left_count)
check "the control: before the delete the same listing finds the objects of the gateway (at least 10: 11 with the network policy)" "$([ "${BEFORE:-0}" -ge 10 ] && echo yes || echo "no ($BEFORE)")" yes
T0=$(date +%s)
$KC delete virtualmcpserver "$GW" -n "$NS" --wait=false >/dev/null 2>&1; check "the controller deletes the gateway object (create, patch, delete only: the guard does not stand in the way)" "$?" 0
LEFT=x; for _ in $(seq 1 60); do
  LEFT=$(left_count)
  [ "$LEFT" = 0 ] && break; sleep "$NAP"
done
check "after the delete none of the 11 objects of the gateway is left (Deployment, Service, ConfigMap, session Secret, ServiceAccount, RoleBinding, NetworkPolicy, group, entry, auth config, gateway; took $(( $(date +%s) - T0 )) s)" "$LEFT" 0
obs "retired in $(( $(date +%s) - T0 )) s from the delete to the last object gone"
check "the credential Secret is still there (it belongs to the operator, not to the gateway)" "$($K get secret "$SEC" -n "$NS" -o name 2>/dev/null | wc -l | tr -d ' ')" 1
snap > "$TD/s2"
check "the chart's gateways are exactly as before the spike (status, uids, restarts, group)" "$(cmp -s "$TD/s0" "$TD/s2" && echo same || echo different)" same
[ "$(ask_tool)" -ge 1 ] && ok "after: the quick start agent calls osv_query_vulnerability through the chart profile lookup" || bad "after: the quick start agent calls osv_query_vulnerability" "no tool call in the answer"

echo; echo "registry-spike-live: passed=$PASS failed=$FAIL"
[ "$FAIL" -eq 0 ]
