#!/usr/bin/env bash
# Live proof of the registry's tool gateways (ADR 0033 Amendment 7) on a cluster that ./install.sh set up with hack/ci/registry-live-values.yaml (quick start, stub
# model, registry on, the namespace registry-ci made before the install):
#   kind create cluster --name openagentix --config hack/kind-config.yaml ; kubectl create namespace registry-ci
#   (and, as the e2e job does before the install, the key discovery binding: the gateways trust the API server's tokens, see hack/ci/registry-live-values.yaml)
#   PROFILE=quickstart VALUES_FILE=hack/ci/registry-live-values.yaml ./install.sh
#   REGISTRY_LIVE=1 hack/ci/registry-live.sh
# Opt-in: it does nothing without REGISTRY_LIVE=1. It refuses a context that is not a named throwaway cluster (hack/ci/lib/require-ci-context.sh, CI variable
# REGISTRY_LIVE_CI_CONTEXT). It changes the cluster (objects in registry-ci, a Secret in the tools namespace) and removes them on every way out.
# What it checks (no paid model, no token printed; the credential value is a canary that is searched for by value, from a file):
#   1. a tool server version (the quick start's osv proxy as a remote server, with a credential) and a tool profile version are published by one user and approved by
#      another (mode self), and the controller reports both Approved;
#   2. the controller renders the gateway named in the status of the profile version; it becomes Ready; the ToolProfile says Ready and serves that version;
#   3. tools/list through the gateway, with a token whose audience is the gateway name, returns exactly the one tool of the profile version; a token of another audience
#      and no token are refused; a tool of the same server that the version does not list is refused;
#   4. all seven objects of the gateway exist, each with the labels and an owner reference to the gateway; the gateway account has no right on a Secret;
#   5. the control: a gateway that is deleted by hand while its version is served comes back (new uid);
#   6. the version is retired: the gateway is gone within GONE_BOUND seconds (the time is printed), and it does not come back during a further quiet period;
#   7. the canary credential value is in no object, event or log that the script can read (the control: the dump holds the Secret's name).
#   8. the identity labels are the controller's alone (ADR 0033 Amendment 8): a write by the job's admin that sets or changes them is refused, and the same write without them
#      is accepted (the control);
#   9. a name that is taken: an object of the job's admin sits at the derived name of a new profile version before the version is approved. The profile shows the
#      collision, no object of the controller exists for that version after a bounded wait, the foreign object is unchanged (uid, generation, resource version, managed
#      fields), and after the foreign object is removed the gateway is made (all seven objects, the account now the controller's);
#  10. the same, after the gateway is up and sealed: the admin removes a child of the controller and makes a foreign object (no identity) at its name. The gateway and its children
#      are gone within GONE_BOUND seconds (the clean-up delete path), the foreign object is unchanged, and after its removal the gateway comes back and is Ready. The admin
#      stops the controller while it does this (the controller would make the child again before the admin's create), and starts it again.
#  11. a server version is checked against the limits of the gateway guard when it is made (ADR 0033 Amendment 9): a URL that the schema of an older release allowed and the guard
#      refuses (too long after the scheme, a quote, a private host in upper case) can no longer be made, and a control of the same kind is accepted;
#  12. the controller checks a render against the cluster before it writes: the admin lowers the URL limit of the gateway guard (and restores it on every way out), a new profile
#      version is approved whose render the guard now refuses, and the profile says RenderRefused. The controller made, changed and removed nothing for that version (no object, no
#      log line of a write, the objects of another gateway unchanged by uid and by the time of the controller's own writes), it tried again at a growing wait (the log
#      lines of the refusals are counted against the schedule), and after the guard is restored the seven objects are made.
#  13. the seeded items (ADR 0033 section 6 and Amendment 11): the quick start's tool server osv and profile lookup exist in the platform namespace as registry items, each with one
#      chart- version, a platform approval named after the hash, Helm's marks and the keep annotation; the controller computes for each version the hash that the chart wrote (the
#      chart and the Go function agree on a real cluster), reports it Approved and Accepted, serves the profile's seeded version, and the catalog's seed list holds every hash; a chart-
#      version from a user who is not a platform approver identity is refused, and so is a platform approval from one.
#  12. a string toolProfile of a seeded profile goes through the registry (ADR 0033 Amendment 12): the quick start agent (spec.toolProfile: lookup) is Ready and its RegistryCurrent
#      is True with the reason Current; its tools are the chart's own tool server (no gateway of the controller) and the controller made no gateway for it; a platform approval
#      retires the seeded version (the supported way: a platform approver identity, state Retired), and within GONE_BOUND seconds the agent says ToolsAvailable=False (ToolRetired) and
#      RegistryCurrent=False, its AgentTemplate has no tools, and its objects and its key stay, also after a quiet period. This section runs last: a retired version is never served again.
# Exit 1 when a check fails. Env: KUBECTL, REGISTRY_LIVE_WAIT (seconds to wait for a state, default 300), GONE_BOUND (default 120), QUIET (seconds of the quiet period, default 45), REGISTRY_LIVE_BACKOFF_WINDOW (seconds that the refused version is watched, default 90).
set -u
[ "${REGISTRY_LIVE:-0}" = 1 ] || { echo "registry-live: set REGISTRY_LIVE=1 to run this against the current cluster (it is opt-in)"; exit 0; }
KBASE=${KUBECTL:-kubectl}
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/lib/require-ci-context.sh"
KUBECTL=$KBASE; export KUBECTL
require_ci_context registry-live REGISTRY_LIVE_CI_CONTEXT
CTX_NOW=$($KBASE config current-context 2>/dev/null || true)
K="$KBASE --context=$CTX_NOW"
RNS=registry-ci; TNS=mcp-tools; CPNS=openagentix-system
WAIT=${REGISTRY_LIVE_WAIT:-300}; GONE_BOUND=${GONE_BOUND:-120}; QUIET=${QUIET:-45}; NAP=${REGISTRY_LIVE_NAP:-3}
PUB=ci-publisher; APP=ci-approver
PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "got '$2', want '$3'"; fi; }
obs() { printf '  observed: %s\n' "$1"; }
PRIV=$(mktemp -d); PF=""
now() { date +%s; }
cleanup() {
  [ -z "$PF" ] || kill "$PF" 2>/dev/null
  $K delete toolprofileversions.openagentix.io,toolprofiles.openagentix.io,toolserverversions.openagentix.io,toolservers.openagentix.io,registryapprovals.openagentix.io -n "$RNS" --all --ignore-not-found --wait=false --as=break-glass-ci >/dev/null 2>&1 || true
  $K delete secret -n "$TNS" -l openagentix.io/registry-live=1 --ignore-not-found >/dev/null 2>&1
  [ -z "${OSVNS:-}" ] || $K delete networkpolicy -n "$OSVNS" -l openagentix.io/registry-live=1 --ignore-not-found >/dev/null 2>&1
  $K delete agentdefinition.openagentix.io regagent regwait regnew -n "${AKNS:-kagent}" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  $K delete registryapproval.openagentix.io chart-retire-ci -n "$CPNS" --ignore-not-found --wait=false --as=break-glass-ci >/dev/null 2>&1 || true
  $K delete rolebinding ci-publisher ci-approver -n "$RNS" --ignore-not-found >/dev/null 2>&1
  $K delete serviceaccount -n "$TNS" -l live.example.invalid/collide=1 --ignore-not-found >/dev/null 2>&1
  [ -z "${CP_STOPPED:-}" ] || $K -n "$CPNS" scale deploy/openagentix-control-plane --replicas=1 >/dev/null 2>&1
  [ -z "${VAP_PATCH:-}" ] || $K patch validatingadmissionpolicy "$VAP_NAME" --type=json -p "$VAP_RESTORE" >/dev/null 2>&1
  rm -rf "$PRIV"
}
trap cleanup EXIT
# a signal ends the script through the same clean-up (the guard is put back on every way out, a kill that cannot be caught excepted)
trap 'exit 130' INT
trap 'exit 143' TERM HUP
# wait_for <seconds> <description (for the reader of the script)> <command...>: polls the command until it succeeds
wait_for() { local t=$1; shift; shift; [ $# -gt 0 ] && [ -n "$(type -t "$1")" ] || { echo "registry-live: wait_for: no command to wait for (the description is missing?): $*" >&2; exit 2; }; local end=$(( $(now) + t )); while [ "$(now)" -lt "$end" ]; do "$@" >/dev/null 2>&1 && return 0; sleep "$NAP"; done; return 1; }
jget() { $K get "$@" -o json 2>/dev/null; }
# count <kubectl get args...>: the number of objects, or "error" when kubectl itself fails. A failed command is never read as "none": a check of "gone" or "nothing left"
# that counted the output of a broken kubectl would pass on any failure.
count() { local out; out=$($K get "$@" -o name 2>/dev/null) || { echo error; return; }; if [ -z "$out" ]; then echo 0; else printf '%s\n' "$out" | wc -l | tr -d ' '; fi; }

echo "# 0 the cluster is as the proof needs it"
check "the controller runs" "$($K get deploy openagentix-control-plane -n "$CPNS" -o jsonpath='{.status.readyReplicas}' 2>/dev/null)" 1
check "the registry CRDs are installed" "$($K get crd toolprofileversions.openagentix.io -o name 2>/dev/null | wc -l | tr -d ' ')" 1
check "the served namespace exists" "$($K get ns "$RNS" -o name 2>/dev/null | wc -l | tr -d ' ')" 1
check "the chart's gateway tools-lookup exists (the control for the counts below: kubectl answers, and there is an object that the controller must leave alone)" "$(count virtualmcpserver tools-lookup -n "$TNS")" 1
CHUID=$($K get virtualmcpserver tools-lookup -n "$TNS" -o jsonpath='{.metadata.uid}' 2>/dev/null); CHGEN=$($K get virtualmcpserver tools-lookup -n "$TNS" -o jsonpath='{.metadata.generation}' 2>/dev/null)
check "no gateway of the registry exists yet (the control for the later checks)" "$(count virtualmcpserver -n "$TNS" -l openagentix.io/registry-gateway)" 0
OSVNS=$($K get service -A --field-selector metadata.name=mcp-osv-proxy -o jsonpath='{.items[0].metadata.namespace}' 2>/dev/null)
check "the quick start's osv proxy Service exists (the remote server of the proof)" "$([ -n "$OSVNS" ] && echo yes || echo no)" yes
REMOTE="http://mcp-osv-proxy.$OSVNS.svc.cluster.local:8080/mcp"
if [ "$FAIL" -gt 0 ]; then echo; echo "registry-live: passed=$PASS failed=$FAIL (the cluster is not as the proof needs it)"; exit 1; fi

echo "# 0b the seeded items: made by Helm at the install (ADR 0033 section 6, Amendment 11)"
SEEDL=$($K get toolservers.openagentix.io,toolprofiles.openagentix.io,toolserverversions.openagentix.io,toolprofileversions.openagentix.io,registryapprovals.openagentix.io -n "$CPNS" -o json 2>/dev/null)
check "the platform namespace holds the seeded tool server osv and the profile lookup (one item each)" "$(jq -r '[.items[]|select((.kind=="ToolServer" and .metadata.name=="osv") or (.kind=="ToolProfile" and .metadata.name=="lookup"))]|length' <<<"$SEEDL")" 2
SSV=$(jq -r '.items[]|select(.kind=="ToolServerVersion" and .spec.toolServer=="osv")|.metadata.name' <<<"$SEEDL"); SPV=$(jq -r '.items[]|select(.kind=="ToolProfileVersion" and .spec.toolProfile=="lookup")|.metadata.name' <<<"$SEEDL")
check "the seeded server version is named osv.chart-<8 hex>" "$(printf '%s' "$SSV" | /usr/bin/grep -cE '^osv\.chart-[0-9a-f]{8}$')" 1
check "the seeded profile version is named lookup.chart-<8 hex>" "$(printf '%s' "$SPV" | /usr/bin/grep -cE '^lookup\.chart-[0-9a-f]{8}$')" 1
check "every seeded object keeps on uninstall, is labelled managed-by Helm and is owned by the release (the installer's step made the CRDs and quotas first)" "$(jq -r '[.items[]|select(.metadata.annotations["helm.sh/resource-policy"]=="keep" and .metadata.labels["app.kubernetes.io/managed-by"]=="Helm" and .metadata.annotations["meta.helm.sh/release-name"]!=null)]|length' <<<"$SEEDL")" 6
SAPPR=$(jq -c '[.items[]|select(.kind=="RegistryApproval")]' <<<"$SEEDL")
check "each seeded version has one platform approval named chart-<its full hash>, state Approved" "$(jq -r '[.[]|select(.spec.approver.platform!=null and .spec.state=="Approved" and .metadata.name=="chart-"+(.spec.subject.hash|sub("^sha256:";"")))]|length' <<<"$SAPPR")" 2
SSVH=$(jq -r --arg n "$SSV" '.[]|select(.spec.subject.name==$n)|.spec.subject.hash' <<<"$SAPPR"); SPVH=$(jq -r --arg n "$SPV" '.[]|select(.spec.subject.name==$n)|.spec.subject.hash' <<<"$SAPPR")
seeded_ok() { [ "$($K get toolserverversion.openagentix.io "$SSV" -n "$CPNS" -o jsonpath='{.status.state}' 2>/dev/null)" = Approved ] && [ "$($K get toolprofileversion.openagentix.io "$SPV" -n "$CPNS" -o jsonpath='{.status.state}' 2>/dev/null)" = Approved ]; }
wait_for "$WAIT" seeded seeded_ok && ok "the controller reports both seeded versions Approved" || bad "the controller reports both seeded versions Approved" "server: $($K get toolserverversion.openagentix.io "$SSV" -n "$CPNS" -o jsonpath='{.status.state}{" "}{.status.conditions[*].message}' 2>/dev/null | head -c 400); profile: $($K get toolprofileversion.openagentix.io "$SPV" -n "$CPNS" -o jsonpath='{.status.state}{" "}{.status.conditions[*].message}' 2>/dev/null | head -c 400)"
check "the hash that the controller computed (Go) is the hash that the chart wrote into the approval (Helm): server version" "$($K get toolserverversion.openagentix.io "$SSV" -n "$CPNS" -o jsonpath='{.status.hash}' 2>/dev/null)" "$SSVH"
check "the hash that the controller computed (Go) is the hash that the chart wrote into the approval (Helm): profile version" "$($K get toolprofileversion.openagentix.io "$SPV" -n "$CPNS" -o jsonpath='{.status.hash}' 2>/dev/null)" "$SPVH"
check "both seeded versions are Accepted" "$($K get toolserverversion.openagentix.io "$SSV" -n "$CPNS" -o jsonpath='{.status.conditions[?(@.type=="Accepted")].status}' 2>/dev/null)/$($K get toolprofileversion.openagentix.io "$SPV" -n "$CPNS" -o jsonpath='{.status.conditions[?(@.type=="Accepted")].status}' 2>/dev/null)" True/True
# the order of the installer (ADR 0033 Amendment 11, point 9): the registry guard policies and their bindings were stored before the first registry kind, and the first kind before
# the first registry object (the seeded ones), so no registry kind ever existed without its guard. Creation times are the API server's own, with a second's resolution: "not after".
ts() { date -u -d "$1" +%s 2>/dev/null || echo 0; }
GT=$($K get validatingadmissionpolicy,validatingadmissionpolicybinding -o json 2>/dev/null | jq -r '[.items[]|select(.metadata.name=="openagentix-registry-guard" or .metadata.name=="openagentix-control-plane-guard-registry")|.metadata.creationTimestamp]|max // empty')
CT=$($K get crd toolservers.openagentix.io toolserverversions.openagentix.io toolprofiles.openagentix.io toolprofileversions.openagentix.io registryapprovals.openagentix.io -o json 2>/dev/null | jq -r '[.items[].metadata.creationTimestamp]|min // empty')
OT=$(jq -r '[.items[].metadata.creationTimestamp]|min // empty' <<<"$SEEDL")
check "the four registry guard objects exist (two policies, two bindings), and every one was stored no later than the first registry kind" "$($K get validatingadmissionpolicy,validatingadmissionpolicybinding -o name 2>/dev/null | /usr/bin/grep -cE 'openagentix-(registry-guard|control-plane-guard-registry)$')/$([ -n "$GT" ] && [ -n "$CT" ] && [ "$(ts "$GT")" -le "$(ts "$CT")" ] && echo before || echo "after ($GT $CT)")" "4/before"
check "the first registry kind was stored no later than the first registry object" "$([ -n "$CT" ] && [ -n "$OT" ] && [ "$(ts "$CT")" -le "$(ts "$OT")" ] && echo before || echo "after ($CT $OT)")" before
HM=$(helm -n "$CPNS" get manifest openagentix 2>/dev/null)
check "the release owns the guard policies, the kinds and the quotas that the installer stored first (nine names in the release's manifest: two policies, two bindings, five kinds: Helm adopted them)" "$(printf '%s\n' "$HM" | /usr/bin/grep -cE '^  name: (openagentix-registry-guard|openagentix-control-plane-guard-registry|toolservers\.openagentix\.io|toolserverversions\.openagentix\.io|toolprofiles\.openagentix\.io|toolprofileversions\.openagentix\.io|registryapprovals\.openagentix\.io)$')" 9
check "the catalog's seed list holds both hashes and no other" "$($K get configmap openagentix-control-plane-catalog -n "$CPNS" -o jsonpath='{.data.catalog\.json}' 2>/dev/null | jq -c '.registry.seedHashes|sort')" "$(jq -nc --arg a "$SSVH" --arg b "$SPVH" '[$a,$b]|sort')"
seeded_served() { [ "$($K get toolprofile.openagentix.io lookup -n "$CPNS" -o jsonpath='{.status.servedVersion}' 2>/dev/null)" = "${SPV#lookup.}" ]; }
wait_for "$WAIT" served seeded_served && ok "the seeded profile lookup serves its seeded version (it is not held for a gateway of this controller: the chart's own gateway serves it)" || bad "the seeded profile lookup serves its seeded version" "servedVersion: $($K get toolprofile.openagentix.io lookup -n "$CPNS" -o jsonpath='{.status.servedVersion}{" "}{.status.conditions[*].reason}' 2>/dev/null)"
check "the seeded tool server osv is Ready" "$($K get toolserver.openagentix.io osv -n "$CPNS" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)" True
check "the seeded profile says Unknown, not True, for a gateway this controller does not read" "$($K get toolprofile.openagentix.io lookup -n "$CPNS" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}/{.status.conditions[?(@.type=="Ready")].reason}' 2>/dev/null)" Unknown/GatewayUnknown
check "the controller renders no gateway of the registry for a seeded item" "$(count virtualmcpserver -n "$TNS" -l "openagentix.io/registry-namespace=$CPNS")" 0

# What the API server keeps of a link (the runtime's CRD defaults fields): the closed guard of the link must list every key that the defaulted object holds, or the
# controller's own write is refused. The defaulted spec of the shape the controller writes is read from a dry run (nothing is stored).
DEFLINK=$(jq -nc '{apiVersion:"api.kagent.dev/v1alpha3",kind:"RemoteMCPServer",metadata:{name:"registry-live-defaults",namespace:"kagent"},spec:{description:"x",url:"http://x.mcp-tools.svc.cluster.local:4483/mcp",protocol:"STREAMABLE_HTTP",timeout:"60s",actorJwt:{audiences:["x"],expirationSeconds:3600}}}' | $K create --dry-run=server -o json -f - 2>&1)
obs "a link as the API server keeps it (spec keys): $(jq -r '.spec|keys|join(" ")' <<<"$DEFLINK" 2>/dev/null || echo "not readable: $(printf '%s' "$DEFLINK" | head -c 300)")"
obs "the defaulted spec: $(jq -c '.spec' <<<"$DEFLINK" 2>/dev/null | head -c 600)"
obs "the metadata keys the API server adds: $(jq -r '.metadata|keys|join(" ")' <<<"$DEFLINK" 2>/dev/null)"
check "the defaulted link holds only keys that the link guard allows" "$(jq -r '[.spec|keys[]|select(IN("description","url","protocol","timeout","actorJwt","terminateOnClose")|not)]|join(" ")' <<<"$DEFLINK" 2>/dev/null || echo unreadable)" ""
# The installer wrote the IdP's CA into the ConfigMap that the identity settings name (ci-apiserver-ca); the gateways of this job must verify the API server's keys, so the
# API server's CA goes in its place (the same step as hack/ci/tool-accounts-live.sh). Before any gateway exists, so that no pod has read the other CA.
$K get configmap kube-root-ca.crt -n "$TNS" -o json | jq '{apiVersion:"v1",kind:"ConfigMap",metadata:{name:"ci-apiserver-ca",namespace:.metadata.namespace},data:{"ca.crt":.data["ca.crt"]}}' | $K apply -f - >/dev/null 2>&1 || bad "the CA of the API server is put in ci-apiserver-ca" "apply failed"
check "the CA ConfigMap holds the API server's CA" "$([ "$($K get configmap ci-apiserver-ca -n "$TNS" -o jsonpath='{.data.ca\.crt}' 2>/dev/null)" = "$($K get configmap kube-root-ca.crt -n "$TNS" -o jsonpath='{.data.ca\.crt}' 2>/dev/null)" ] && echo same || echo different)" same
echo "# 1 publish and approve (mode self: a second person approves)"
$K create rolebinding ci-publisher -n "$RNS" --role=openagentix-registry-publisher --user="$PUB" >/dev/null 2>&1 || bad "the publisher is bound" "create rolebinding failed"
$K create rolebinding ci-approver -n "$RNS" --role=openagentix-registry-approver --user="$APP" >/dev/null 2>&1 || bad "the approver is bound" "create rolebinding failed"
printf 'Bearer canary-%s' "$(head -c 33 /dev/urandom | base64 | tr -dc 'A-Za-z0-9')" > "$PRIV/val"
[ -s "$PRIV/val" ] || { echo "registry-live: could not make a credential value"; exit 1; }
# the forms the value could show up in: the whole value, the bare token (without "Bearer "), and the base64 of each (what a Secret, or an encoded log line, holds)
BARE=$(sed 's/^Bearer //' "$PRIV/val")
{ cat "$PRIV/val"; echo; printf '%s\n' "$BARE"; base64 < "$PRIV/val" | tr -d '\n'; echo; printf '%s' "$BARE" | base64 | tr -d '\n'; echo; } | /usr/bin/grep -v '^$' > "$PRIV/vals"
[ "$(wc -l < "$PRIV/vals" | tr -d ' ')" = 4 ] || { echo "registry-live: could not make the search patterns"; exit 1; }
KP="$K --as=$PUB"; KA="$K --as=$APP"
item() { jq -nc --arg k "$1" --arg n "$2" --arg ns "$RNS" '{apiVersion:"openagentix.io/v1alpha1",kind:$k,metadata:{name:$n,namespace:$ns},spec:{description:"live proof",owner:{team:"registry-ci"}}}'; }
# mustapply <description> <kubectl prefix>: reads an object on standard input (call it with a redirect, not a pipe, so that its exit stops the run). The first object of a
# kind right after the install can meet "status unknown for quota" (the quota controller has not counted the new kind yet: the installer retries it too), so that answer,
# and only that one, is retried for up to 150 s. Any other refusal stops the run, because nothing below can mean anything without the object.
# apply_retry <kubectl prefix>: reads an object on standard input, prints the answer of the API server, returns its status (retrying only the quota answer)
apply_retry() { local out obj; obj=$(cat)
  for _ in $(seq 1 50); do
    if out=$(printf '%s' "$obj" | $1 apply --validate=false -f - 2>&1); then printf '%s' "$out"; return 0; fi
    printf '%s' "$out" | /usr/bin/grep -q 'status unknown for quota' || break
    sleep 3
  done
  printf '%s' "$out"; return 1; }
mustapply() { local out; if out=$(apply_retry "$2"); then ok "$1"; return 0; fi
  bad "$1" "$(printf '%s' "$out" | head -c 600)"; echo "registry-live: passed=$PASS failed=$FAIL (stopped: the objects below need this one)"; exit 1; }
mustapply "the publisher makes the tool server item" "$KP" < <(item ToolServer osv)
mustapply "the publisher makes the tool profile item" "$KP" < <(item ToolProfile lookup)
mustapply "the publisher makes the tool server version" "$KP" < <(jq -nc --arg ns "$RNS" --arg u "$PUB" --arg url "$REMOTE" '{apiVersion:"openagentix.io/v1alpha1",kind:"ToolServerVersion",metadata:{name:"osv.1.0.0",namespace:$ns},spec:{toolServer:"osv",version:"1.0.0",publishedBy:$u,source:{remote:{url:$url,transport:"streamable-http",credential:{header:"Authorization",key:"value"}}},tools:[{name:"query_vulnerability",effect:"read"}]}}')

# a chart- version and a platform approval are the platform's (ADR 0033 Amendment 11): the same objects as the seeded ones, from users who are not platform approver identities
jq -nc --arg ns "$RNS" --arg u "$PUB" '{apiVersion:"openagentix.io/v1alpha1",kind:"ToolServerVersion",metadata:{name:"osv.chart-aaaaaaaa",namespace:$ns},spec:{toolServer:"osv",version:"chart-aaaaaaaa",publishedBy:$u,source:{remote:{url:"https://mcp.example/mcp",transport:"streamable-http"}},tools:[{name:"q",effect:"read"}]}}' > "$PRIV/chart-tsv.json"
OUT=$($KP create --dry-run=server --validate=false -f "$PRIV/chart-tsv.json" 2>&1); check "a chart- version from a user who is not a platform approver identity is refused" "$(printf '%s' "$OUT" | /usr/bin/grep -c 'version strings that start with chart- are reserved')" 1
OUT=$($KP create --dry-run=server --validate=false -f <(jq '.spec.publishedBy="platform:chart"' "$PRIV/chart-tsv.json") 2>&1); check "and the fixed publisher platform:chart does not let it through" "$(printf '%s' "$OUT" | /usr/bin/grep -c 'version strings that start with chart- are reserved\|publishedBy must be')" 1
jq -nc --arg ns "$RNS" '{apiVersion:"openagentix.io/v1alpha1",kind:"RegistryApproval",metadata:{name:"osv-platform-try",namespace:$ns},spec:{subject:{kind:"ToolServerVersion",name:"osv.1.0.0",hash:"sha256:0000000000000000000000000000000000000000000000000000000000000000"},state:"Approved",approver:{platform:{}},reason:"live proof"}}' > "$PRIV/plat-ra.json"
OUT=$($KA create --dry-run=server --validate=false -f "$PRIV/plat-ra.json" 2>&1); check "a platform approval from a user who is not a platform approver identity is refused" "$(printf '%s' "$OUT" | /usr/bin/grep -c 'approver.platform is accepted only from the platform approver identities')" 1
have_hash() { [ -n "$($K get "$1" -n "$RNS" -o jsonpath='{.status.hash}' 2>/dev/null)" ]; }
wait_for 120 "hash" have_hash toolserverversion.openagentix.io/osv.1.0.0; SVHASH=$($K get toolserverversion.openagentix.io/osv.1.0.0 -n "$RNS" -o jsonpath='{.status.hash}' 2>/dev/null)
check "the controller computed the hash of the server version" "$(printf '%s' "$SVHASH" | /usr/bin/grep -cE '^sha256:[0-9a-f]{64}$')" 1
SEC=$($K get toolserverversion.openagentix.io/osv.1.0.0 -n "$RNS" -o jsonpath='{.status.credentialSecret}' 2>/dev/null)
check "the status names the derived credential Secret" "$(printf '%s' "$SEC" | /usr/bin/grep -cE '^toolserver\.registry-ci\.osv\.[0-9a-f]{16}$')" 1
# the credential Secret is made by the operator of the cluster, never by the controller; the value never goes into argv or output
$K create secret generic "$SEC" -n "$TNS" --from-file=value="$PRIV/val" >/dev/null 2>&1 || bad "the operator makes the credential Secret" "create secret failed"
$K label secret "$SEC" -n "$TNS" openagentix.io/registry-live=1 >/dev/null 2>&1
approve() { # approve <kind> <version object> <hash> <name> [state]
  jq -nc --arg ns "$RNS" --arg k "$1" --arg n "$2" --arg h "$3" --arg an "$4" --arg s "${5:-Approved}" --arg u "$APP" \
    '{apiVersion:"openagentix.io/v1alpha1",kind:"RegistryApproval",metadata:{name:$an,namespace:$ns},spec:({subject:{kind:$k,name:$n},state:$s,approver:{user:$u},reason:"live proof"}|if $s=="Approved" then .subject.hash=$h else . end)}' | apply_retry "$KA"
}
approve ToolServerVersion osv.1.0.0 "$SVHASH" osv-1-0-0-ok >/dev/null || bad "the approver approves the server version" "apply failed"
is_approved() { [ "$($K get "$1" -n "$RNS" -o jsonpath='{.status.state}' 2>/dev/null)" = Approved ]; }
wait_for 120 approved is_approved toolserverversion.openagentix.io/osv.1.0.0 && ok "the server version is Approved" || bad "the server version is Approved" "state: $($K get toolserverversion.openagentix.io/osv.1.0.0 -n "$RNS" -o jsonpath='{.status.state}{" "}{.status.conditions}' 2>&1 | cut -c1-400)"
jq -nc --arg ns "$RNS" --arg u "$PUB" --arg h "$SVHASH" '{apiVersion:"openagentix.io/v1alpha1",kind:"ToolProfileVersion",metadata:{name:"lookup.1",namespace:$ns},spec:{toolProfile:"lookup",version:"1",publishedBy:$u,codeMode:false,servers:[{toolServerVersion:{namespace:$ns,name:"osv.1.0.0",hash:$h},tools:["query_vulnerability"]}]}}' | apply_retry "$KP" >/dev/null || bad "the publisher makes the profile version" "apply failed"
wait_for 120 "hash" have_hash toolprofileversion.openagentix.io/lookup.1; PVHASH=$($K get toolprofileversion.openagentix.io/lookup.1 -n "$RNS" -o jsonpath='{.status.hash}' 2>/dev/null)
approve ToolProfileVersion lookup.1 "$PVHASH" lookup-1-ok >/dev/null || bad "the approver approves the profile version" "apply failed"

echo "# 2 the gateway is rendered, and becomes Ready"
have_gw() { [ -n "$($K get toolprofileversion.openagentix.io/lookup.1 -n "$RNS" -o jsonpath='{.status.gateway}' 2>/dev/null)" ]; }
wait_for "$WAIT" gateway have_gw; GW=$($K get toolprofileversion.openagentix.io/lookup.1 -n "$RNS" -o jsonpath='{.status.gateway}' 2>/dev/null)
check "the status names a gateway of the derived form" "$(printf '%s' "$GW" | /usr/bin/grep -cE '^tp-lookup-[0-9a-f]{16}$')" 1
# The quick start's osv proxy sits in the servers namespace behind a default-deny ingress policy that names only the chart's own gateways (ADR 0031 Amendment 1). The
# registry adds no allowance (a team's gateway must not reach a platform server by accident), so the operator of the proof opens the proxy to this one gateway, and the
# script removes the policy on every way out. Without it the gateway reports its only backend unhealthy (the first live run showed this).
$K apply -f - >/dev/null <<YAML || bad "the proxy of osv admits the gateway (a policy of this proof)" "kubectl apply failed"
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: registry-live-$GW, namespace: $OSVNS, labels: {openagentix.io/registry-live: "1"}}
spec:
  podSelector: {matchLabels: {app: mcpserver, toolhive-name: osv}}
  policyTypes: [Ingress]
  ingress:
    - ports: [{protocol: TCP, port: 8080}]
      from:
        - namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: $TNS}}
          podSelector: {matchLabels: {app: virtualmcpserver, toolhive-name: $GW}}
YAML
gw_ready() { [ "$($K get virtualmcpserver "$GW" -n "$TNS" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)" = True ]; }
T0=$(now)
if wait_for "$WAIT" ready gw_ready; then ok "the gateway $GW is Ready"; else
  bad "the gateway $GW is Ready" "not within $WAIT s"
  # what a reader needs to find the cause: every condition, every backend, the gateway's pod and its log (tokens cut)
  $K get virtualmcpserver "$GW" -n "$TNS" -o json 2>&1 | jq -r '.status|("       phase: "+(.phase//"-")+"  message: "+((.message//"")|.[0:200])), (.conditions[]?|"       condition "+.type+"="+.status+" "+(.reason//"")+": "+((.message//"")|.[0:200])), (.discoveredBackends[]?|"       backend "+(.name//"")+" status="+(.status//"")+" "+((.message//"")|.[0:200]))' 2>&1 | head -30
  $K get pods -n "$TNS" -l "toolhive-name=$GW" -o wide 2>&1 | sed 's/^/       /' | head -5
  $K describe pod -n "$TNS" -l "toolhive-name=$GW" 2>&1 | sed -n '/^Events:/,$p' | tail -15 | sed 's/^/       /'
  $K logs -n "$TNS" -l "toolhive-name=$GW" --all-containers --tail=30 2>&1 | sed -E 's/eyJ[A-Za-z0-9._-]+/<jwt>/g' | cut -c1-240 | sed 's/^/       log: /'
fi
obs "the gateway became Ready $(( $(now) - T0 )) s after its name appeared in the status"
pv_ready() { [ "$($K get toolprofile.openagentix.io/lookup -n "$RNS" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}{.status.servedVersion}' 2>/dev/null)" = "True1" ]; }
wait_for 180 served pv_ready && ok "the profile lookup is Ready and serves version 1" || bad "the profile lookup is Ready and serves version 1" "$($K get toolprofile.openagentix.io/lookup -n "$RNS" -o jsonpath='{.status}' 2>&1 | cut -c1-600)"

echo "# 3 the seven objects, their labels and owners, and what the gateway account may do"
ENT=$($K get mcpserverentry.toolhive.stacklok.dev -n "$TNS" -l "openagentix.io/registry-gateway=$GW" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)
check "the server entry has the derived form" "$(printf '%s' "$ENT" | /usr/bin/grep -cE '^ts-osv-[0-9a-f]{16}$')" 1
GWUID=$($K get virtualmcpserver "$GW" -n "$TNS" -o jsonpath='{.metadata.uid}' 2>/dev/null)
for r in "virtualmcpserver $GW" "mcpgroup.toolhive.stacklok.dev $GW" "mcpserverentry.toolhive.stacklok.dev $ENT" "mcpexternalauthconfig.toolhive.stacklok.dev $ENT-noauth" "serviceaccount $GW" "rolebinding.rbac.authorization.k8s.io $GW" "networkpolicy.networking.k8s.io $GW"; do
  set -- $r
  J=$(jget "$1" "$2" -n "$TNS")
  check "$1 $2: managed-by and gateway labels" "$(jq -r '[.metadata.labels["app.kubernetes.io/managed-by"],.metadata.labels["openagentix.io/registry-gateway"]]|join(" ")' <<<"$J")" "openagentix-control-plane $GW"
  if [ "$1" != virtualmcpserver ]; then check "$1 $2: owned by the gateway" "$(jq -r '.metadata.ownerReferences[0]|[.kind,.name,.uid]|join(" ")' <<<"$J")" "VirtualMCPServer $GW $GWUID"; fi
done
check "the gateway carries the registry annotations" "$($K get virtualmcpserver "$GW" -n "$TNS" -o json | jq -r '[.metadata.annotations["openagentix.io/registry-namespace"],.metadata.annotations["openagentix.io/registry-profile"],.metadata.annotations["openagentix.io/registry-version"]]|join(" ")')" "$RNS lookup 1"
check "the RoleBinding names the one shared gateway Role" "$($K get rolebinding "$GW" -n "$TNS" -o jsonpath='{.roleRef.name}' 2>/dev/null)" openagentix-registry-gateway
GWSA="system:serviceaccount:$TNS:$GW"
check "the control: the gateway account can get virtualmcpservers" "$($K auth can-i get virtualmcpservers.toolhive.stacklok.dev --as="$GWSA" -n "$TNS" 2>/dev/null)" yes
check "the gateway account cannot get, list or watch Secrets" "$($K auth can-i get secrets --as="$GWSA" -n "$TNS" 2>/dev/null) $($K auth can-i list secrets --as="$GWSA" -n "$TNS" 2>/dev/null) $($K auth can-i watch secrets --as="$GWSA" -n "$TNS" 2>/dev/null)" "no no no"
check "the controller's account cannot read the credential Secret" "$($K auth can-i get secrets --as="system:serviceaccount:$CPNS:openagentix-control-plane" -n "$TNS" 2>/dev/null)" no

echo "# 4 tools through the gateway, with a token whose audience is the gateway name"
free_port() { python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])'; }
PORT=$(free_port)
$K port-forward -n "$TNS" "svc/vmcp-$GW" "$PORT:4483" >/dev/null 2>&1 & PF=$!
tok() { $K create token default -n "$TNS" --audience "$1" --duration 10m 2>/dev/null; }
mcp_post() { # <token file or -> <session id or -> <json>: the JSON-RPC answer
  local tf=$1 sid=$2 body=$3 out hdr=() auth=()
  [ "$sid" = - ] || hdr=(-H "Mcp-Session-Id: $sid")
  [ "$tf" = - ] || { printf 'header = "Authorization: Bearer %s"\n' "$(cat "$tf")" > "$PRIV/cfg"; auth=(-K "$PRIV/cfg"); }
  out=$(curl -s -m 30 -D "$PRIV/h" ${auth[@]+"${auth[@]}"} -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' ${hdr[@]+"${hdr[@]}"} -d "$body" "http://127.0.0.1:$PORT/mcp" 2>/dev/null)
  if printf '%s' "$out" | /usr/bin/grep -q '^data:'; then printf '%s' "$out" | sed -n 's/^data: *//p' | tail -1; else printf '%s' "$out"; fi
}
INIT='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"registry-live","version":"0"}}}'
mcp_code() { local auth=(); [ "$1" = - ] || { printf 'header = "Authorization: Bearer %s"\n' "$(cat "$1")" > "$PRIV/cfg"; auth=(-K "$PRIV/cfg"); }
  curl -s -o /dev/null -w '%{http_code}' -m 20 ${auth[@]+"${auth[@]}"} -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d "$INIT" "http://127.0.0.1:$PORT/mcp" 2>/dev/null; }
mcp_open() { mcp_post "$1" - "$INIT" >/dev/null; local sid; sid=$(/usr/bin/grep -i '^mcp-session-id:' "$PRIV/h" | tr -d '\r' | awk '{print $2}'); [ -z "$sid" ] || mcp_post "$1" "$sid" '{"jsonrpc":"2.0","method":"notifications/initialized"}' >/dev/null; printf '%s' "${sid:--}"; }
mcp_call() { mcp_post "$1" "$2" "{\"jsonrpc\":\"2.0\",\"id\":$3,\"method\":\"$4\",\"params\":$5}"; }
tok "$GW" > "$PRIV/tg"; tok "registry-live-another" > "$PRIV/tw"
check "the tokens were made" "$([ -s "$PRIV/tg" ] && [ -s "$PRIV/tw" ] && echo yes || echo no)" yes
SID=-; for _ in $(seq 1 15); do SID=$(mcp_open "$PRIV/tg"); [ "$SID" != - ] && break; sleep "$NAP"; done
check "a session opens with the token of the gateway's audience (the control for the refusals below)" "$([ "$SID" != - ] && echo yes || echo no)" yes
if [ "$SID" = - ]; then
  # why no session opened: the status and the start of the answer to initialize, the gateway's log (tokens cut), and what the gateway reports
  printf 'header = "Authorization: Bearer %s"\n' "$(cat "$PRIV/tg")" > "$PRIV/cfg"
  echo "       initialize answered: $(curl -s -m 20 -K "$PRIV/cfg" -o "$PRIV/body" -w '%{http_code}' -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d "$INIT" "http://127.0.0.1:$PORT/mcp" 2>&1) $(head -c 400 "$PRIV/body" | tr '\n' ' ')"
  $K logs -n "$TNS" -l "toolhive-name=$GW" --all-containers --tail=25 2>&1 | /usr/bin/grep -v "Kubernetes cache sync\|cache synced" | sed -E 's/eyJ[A-Za-z0-9._-]+/<jwt>/g' | cut -c1-300 | sed 's/^/       log: /'
  $K get virtualmcpserver "$GW" -n "$TNS" -o json | jq -r '.status|(.phase//"-"), (.conditions[]?|select(.status!="True")|.type+"="+.status+" "+((.message//"")|.[0:200]))' | sed 's/^/       /'
fi
check "a token of another audience is refused (HTTP 401)" "$(mcp_code "$PRIV/tw")" 401
check "no token is refused (HTTP 401)" "$(mcp_code -)" 401
LIST=$(mcp_call "$PRIV/tg" "$SID" 2 tools/list '{}')
check "tools/list returns exactly the one tool of the profile version, prefixed with the entry name" "$(jq -r '[.result.tools[]?.name]|join(" ")' <<<"$LIST" 2>/dev/null)" "${ENT}_query_vulnerability"
check "the status of the profile version lists the same agent-side name" "$($K get toolprofileversion.openagentix.io/lookup.1 -n "$RNS" -o jsonpath='{.status.tools[*]}' 2>/dev/null)" "${ENT}_query_vulnerability"
OKC=false; for _ in 1 2 3; do
  CALL=$(mcp_call "$PRIV/tg" "$SID" 3 tools/call '{"name":"'"$ENT"'_query_vulnerability","arguments":{"package_name":"lodash","ecosystem":"npm","version":"4.17.15"}}')
  [ "$(jq -r '(.error==null and .result!=null and ((.result.isError//false)==false))|tostring' <<<"$CALL" 2>/dev/null)" = true ] && { OKC=true; break; }; sleep "$NAP"
done
check "a call of the listed tool answers (the gateway reached the remote server through its entry)" "$OKC" true
HID=$(mcp_call "$PRIV/tg" "$SID" 4 tools/call '{"name":"'"$ENT"'_get_vulnerability","arguments":{"id":"GHSA-jf85-cpcp-j695"}}')
check "a tool of the same server that the version does not list is refused" "$(jq -r '((.error!=null) or (.result.isError==true))|tostring' <<<"$HID" 2>/dev/null)" true
kill "$PF" 2>/dev/null; PF=""

echo "# 5 the control: a gateway deleted by hand while its version is served comes back"
$K delete virtualmcpserver "$GW" -n "$TNS" --wait=true >/dev/null 2>&1
back() { [ -n "$($K get virtualmcpserver "$GW" -n "$TNS" -o jsonpath='{.metadata.uid}' 2>/dev/null)" ]; }
check "the uid of the gateway before the delete was read (the control for the comparison below)" "$([ -n "$GWUID" ] && echo yes || echo no)" yes
wait_for "$WAIT" "the gateway is there" back && { NEWUID=$($K get virtualmcpserver "$GW" -n "$TNS" -o jsonpath='{.metadata.uid}' 2>/dev/null); check "the served gateway is made again (a uid that was read, and not the old one)" "$([ -n "$NEWUID" ] && [ -n "$GWUID" ] && [ "$NEWUID" != "$GWUID" ] && echo new || echo "same or empty (old '$GWUID', now '$NEWUID')")" new; } || { bad "the served gateway is made again" "not within ${WAIT} s"
  $K logs -n "$CPNS" deploy/openagentix-control-plane --tail=60 2>&1 | /usr/bin/grep -E 'render_refused|pass_failed|gateway|link' | tail -12 | cut -c1-500 | sed 's/^/       log: /'; }
wait_for "$WAIT" ready gw_ready || bad "the made-again gateway is Ready" "not within ${WAIT} s"

echo "# 5b agents get their tools through the registry (ADR 0033 Amendment 10, mode self)"
# The quick start's control plane is on, the registry is on: an AgentDefinition with toolProfileRef is accepted. Its tools are the gateway's link and every tool of the
# version. The agent's own running link is read from its AgentTemplate, and the gateway's identity from the gateway's annotations (nothing from the definition's status).
AKNS=kagent
MODEL=$($K get configmap openagentix-control-plane-catalog -n "$CPNS" -o jsonpath='{.data.catalog\.json}' 2>/dev/null | jq -r '.models[0]' 2>/dev/null)
check "the control for the agents: the catalog names a model" "$([ -n "$MODEL" ] && [ "$MODEL" != null ] && echo yes || echo no)" yes
agentdef() { # agentdef <name> <profile version or ->: an AgentDefinition that names the tool profile lookup
  jq -nc --arg n "$1" --arg ns "$AKNS" --arg m "$MODEL" --arg rns "$RNS" --arg v "$2" '{apiVersion:"openagentix.io/v1alpha1",kind:"AgentDefinition",metadata:{name:$n,namespace:$ns,labels:{"openagentix.io/team":"registry-ci","openagentix.io/project":"live"}},spec:({description:"live proof of toolProfileRef",model:$m,instructions:"You look up known vulnerabilities with the tool you have. Answer in one sentence.",toolProfileRef:({namespace:$rns,name:"lookup"}+(if $v=="-" then {} else {version:$v} end))})}'; }
adcond() { $K get agentdefinition.openagentix.io "$1" -n "$AKNS" -o json 2>/dev/null | jq -r --arg t "$2" '.status.conditions[]?|select(.type==$t)|[.status,.reason]|join(" ")' 2>/dev/null; }
A0=$(now)
agentdef regagent - | $K apply -f - >"$PRIV/ad" 2>&1 || { bad "the agent with toolProfileRef is accepted by the API server" "$(head -c 400 "$PRIV/ad")"; }
agent_applied() { [ "$(adcond regagent Applied | cut -d' ' -f1)" = True ]; }
if wait_for "$WAIT" "applied" agent_applied; then ok "the agent regagent is Applied"; obs "regagent was Applied $(( $(now) - A0 )) s after it was made"; else
  bad "the agent regagent is Applied" "conditions: $($K get agentdefinition.openagentix.io regagent -n "$AKNS" -o json 2>&1 | jq -c '.status.conditions' | head -c 900)"
  $K get agentdefinition.openagentix.io regagent -n "$AKNS" -o json 2>&1 | jq -r '.status.violations[]?|"       violation: "+tostring' | head -5 | cut -c1-400
  $K logs -n "$CPNS" deploy/openagentix-control-plane --tail=40 2>&1 | /usr/bin/grep -E 'regagent|render_refused|pass_failed|gateway' | tail -12 | cut -c1-400 | sed 's/^/       log: /'
fi
check "RegistryCurrent is True with the reason Current" "$(adcond regagent RegistryCurrent)" "True Current"
TJ=$(jget agenttemplate.api.kagent.dev regagent-template -n "$AKNS")
check "the AgentTemplate's tool server is the gateway of the served version" "$(jq -r '.spec.tools[0].mcp.server|[.kind,.name]|join(" ")' <<<"$TJ" 2>/dev/null)" "RemoteMCPServer $GW"
check "the AgentTemplate lists the tool of the version by its agent side name" "$(jq -r '.spec.tools[0].mcp.tools|join(" ")' <<<"$TJ" 2>/dev/null)" "${ENT}_query_vulnerability"
LJ=$(jget remotemcpserver.api.kagent.dev "$GW" -n "$AKNS")
check "the link (RemoteMCPServer) of the gateway exists in the agents namespace with the controller's labels" "$(jq -r '[.metadata.labels["app.kubernetes.io/managed-by"],.metadata.labels["openagentix.io/registry-gateway"]]|join(" ")' <<<"$LJ" 2>/dev/null)" "openagentix-control-plane $GW"
check "the link's URL is the Service of the gateway in the tools namespace" "$(jq -r '.spec.url' <<<"$LJ" 2>/dev/null)" "http://vmcp-$GW.$TNS.svc.cluster.local:4483/mcp"
check "the link's audience is the gateway's name" "$(jq -r '.spec.actorJwt.audiences|join(" ")' <<<"$LJ" 2>/dev/null)" "$GW"
check "the link carries no owner reference and the three identity annotations" "$(jq -r '[(.metadata.ownerReferences//[]|length),(.metadata.annotations|[.["openagentix.io/registry-namespace"],.["openagentix.io/registry-profile"],.["openagentix.io/registry-version"]]|join("/"))]|join(" ")' <<<"$LJ" 2>/dev/null)" "0 $RNS/lookup/1"
obs "regagent: Ready=$(adcond regagent Ready) ToolsAvailable=$(adcond regagent ToolsAvailable)"
check "the agent's key Secret exists (the agent was built, not only accepted)" "$($K get secret -n "$AKNS" -o name 2>/dev/null | /usr/bin/grep -c '^secret/regagent-virtual-key' | tr -d ' ')" 1
# a new agent that names a version that is not approved starts nothing and makes no key
jq -nc --arg ns "$RNS" --arg u "$PUB" --arg h "$SVHASH" '{apiVersion:"openagentix.io/v1alpha1",kind:"ToolProfileVersion",metadata:{name:"lookup.2",namespace:$ns},spec:{toolProfile:"lookup",version:"2",publishedBy:$u,codeMode:false,servers:[{toolServerVersion:{namespace:$ns,name:"osv.1.0.0",hash:$h},tools:["query_vulnerability"]}]}}' | apply_retry "$KP" >/dev/null || bad "the publisher makes a second profile version (a draft)" "apply failed"
agentdef regwait 2 | $K apply -f - >/dev/null 2>&1 || bad "the agent regwait (version 2, not approved) is accepted by the API server" "apply failed"
waiting() { [ "$(adcond regwait Ready)" = "False AwaitingApproval" ]; }
wait_for "$WAIT" "awaiting approval" waiting && ok "a new agent that names a version that is not approved says Ready=False, reason AwaitingApproval" || bad "a new agent that names a version that is not approved says AwaitingApproval" "Ready: '$(adcond regwait Ready)'"
sleep "$NAP"; sleep "$NAP"
check "the waiting agent wrote no AgentTemplate" "$(count agenttemplate.api.kagent.dev -n "$AKNS" --field-selector metadata.name=regwait-template)" 0
check "the waiting agent made no key Secret" "$($K get secret -n "$AKNS" -o name 2>/dev/null | /usr/bin/grep -c '^secret/regwait-virtual-key' | tr -d ' ')" 0
check "the waiting agent made no ModelConfig" "$(count modelconfig.api.kagent.dev -n "$AKNS" --field-selector metadata.name=gateway-regwait)" 0
check "a new draft version does not move the running agent (its template still points at the first gateway)" "$(jget agenttemplate.api.kagent.dev regagent-template -n "$AKNS" | jq -r '.spec.tools[0].mcp.server.name' 2>/dev/null)" "$GW"
check "the running agent is still Applied after the draft was published" "$(adcond regagent Applied | cut -d' ' -f1)" True
$K delete agentdefinition.openagentix.io regwait -n "$AKNS" --wait=true --timeout=120s >/dev/null 2>&1
# the policy of the quick start allows 3 agents: the waiting agent is gone before the next one is made, so that a refusal below is the registry's and not the count
check "the waiting agent is gone (the control for the agent limit of the policy)" "$(count agentdefinition.openagentix.io -n "$AKNS" --field-selector metadata.name=regwait)" 0

echo "# 5c deprecate: the running agent keeps its tools, a new reference is refused"
approve ToolProfileVersion lookup.1 "" lookup-1-deprecated Deprecated >/dev/null || bad "the approver deprecates the profile version" "apply failed"
depr() { [ "$(adcond regagent RegistryCurrent)" = "False Deprecated" ]; }
D0=$(now)
wait_for "$WAIT" deprecated depr && { ok "the running agent says RegistryCurrent=False, reason Deprecated"; obs "the agent said Deprecated $(( $(now) - D0 )) s after the approval was applied"; } || bad "the running agent says RegistryCurrent=False, reason Deprecated" "RegistryCurrent: '$(adcond regagent RegistryCurrent)'"
check "the deprecated version's agent keeps its tools (the template still points at the gateway)" "$(jget agenttemplate.api.kagent.dev regagent-template -n "$AKNS" | jq -r '.spec.tools[0].mcp.server.name' 2>/dev/null)" "$GW"
check "the deprecated version's agent stays Applied" "$(adcond regagent Applied | cut -d' ' -f1)" True
agentdef regnew 1 | $K apply -f - >/dev/null 2>&1 || bad "the agent regnew (version 1, deprecated) is accepted by the API server" "apply failed"
refused_new() { [ "$(adcond regnew Accepted | cut -d' ' -f1)" = False ]; }
wait_for "$WAIT" "refused" refused_new && ok "a new agent that names the deprecated version is refused (Accepted=False)" || bad "a new agent that names the deprecated version is refused" "Accepted: '$(adcond regnew Accepted)'"
check "the refusal says that the version is deprecated (the registry's reason, not the agent limit)" "$($K get agentdefinition.openagentix.io regnew -n "$AKNS" -o json 2>/dev/null | jq -r '[.status.violations[]?|select(test("deprecated"))]|length')" 1
check "the refused new agent wrote no AgentTemplate" "$(count agenttemplate.api.kagent.dev -n "$AKNS" --field-selector metadata.name=regnew-template)" 0
$K delete agentdefinition.openagentix.io regnew -n "$AKNS" --wait=false >/dev/null 2>&1

echo "# 6 retire: the gateway goes, and stays gone"
# the credential value is searched for before the retirement, while the gateway exists
{ $K get virtualmcpserver,mcpserverentry,mcpgroup,mcpexternalauthconfig,deployment,configmap,service,serviceaccount,rolebinding,role,networkpolicy,event -n "$TNS" -o json
  $K get toolservers.openagentix.io,toolserverversions.openagentix.io,toolprofiles.openagentix.io,toolprofileversions.openagentix.io,registryapprovals.openagentix.io -n "$RNS" -o json
  $K logs -n "$CPNS" deploy/openagentix-control-plane --tail=2000 2>&1
  for p in $($K get pods -n "$TNS" -l "toolhive-name=$GW" -o name 2>/dev/null); do $K logs -n "$TNS" "$p" --all-containers --tail=500 2>&1; done
  $K get events -n "$RNS" -o json
  $K get events -n "$CPNS" -o json; } > "$PRIV/dump" 2>&1
check "the control for the search: the dump holds the Secret's name" "$(/usr/bin/grep -c -F "$SEC" "$PRIV/dump" | awk '{print ($1>0)?"yes":"no"}')" yes
check "the control for the patterns: each form of the value is found in a file that holds it" "$(for i in 1 2 3 4; do sed -n "${i}p" "$PRIV/vals" | sed 's/^/x/;s/$/y/' | /usr/bin/grep -c -F -f "$PRIV/vals"; done | tr -d ' \n')" 1111
check "the canary credential value (whole, bare token, and the base64 of each) is in no object, event or log (searched by value, from a file)" "$(/usr/bin/grep -c -F -f "$PRIV/vals" "$PRIV/dump" | tr -d ' ')" 0
approve ToolProfileVersion lookup.1 "" lookup-1-retired Retired >/dev/null || bad "the approver retires the profile version" "apply failed"
R0=$(now)
stopped() { [ "$(adcond regagent ToolsAvailable)" = "False ToolRetired" ]; }
gone() { [ "$(count virtualmcpserver -n "$TNS" -l "openagentix.io/registry-gateway=$GW")" = 0 ]; }
if wait_for $((GONE_BOUND * 2)) "gateway gone" gone; then
  T=$(( $(now) - R0 )); obs "the gateway was gone $T s after the retirement was applied (bound: $GONE_BOUND s)"
  check "the gateway is gone within the stated bound" "$([ "$T" -le "$GONE_BOUND" ] && echo within || echo "over ($T s)")" within
else bad "the gateway is gone" "still there after $((GONE_BOUND * 2)) s"; fi
if wait_for $((GONE_BOUND * 2)) "agent tools stopped" stopped; then
  T=$(( $(now) - R0 )); obs "the agent said ToolsAvailable=False, reason ToolRetired $T s after the retirement was applied (bound: $GONE_BOUND s)"
  check "the agent's tools stop within the stated bound" "$([ "$T" -le "$GONE_BOUND" ] && echo within || echo "over ($T s)")" within
else bad "the agent says ToolsAvailable=False, reason ToolRetired" "ToolsAvailable: '$(adcond regagent ToolsAvailable)'"; fi
check "a retired version takes only the tools: the agent still exists and its key Secret stays" "$($K get secret -n "$AKNS" -o name 2>/dev/null | /usr/bin/grep -c '^secret/regagent-virtual-key' | tr -d ' ')/$(count agentdefinition.openagentix.io -n "$AKNS" --field-selector metadata.name=regagent)" "1/1"
check "a retired version's agent has no tool from the profile in its template" "$(jget agenttemplate.api.kagent.dev regagent-template -n "$AKNS" | jq -r '(.spec.tools//[])|length' 2>/dev/null)" 0
check "a retired version's agent is not deleted by the registry (no PolicyRemoved)" "$(adcond regagent Accepted | cut -d' ' -f1)" True
link_gone() { [ "$(count remotemcpserver.api.kagent.dev -n "$AKNS" --field-selector metadata.name=$GW)" = 0 ]; }
wait_for 120 "link gone" link_gone
check "the link goes with its gateway" "$(count remotemcpserver.api.kagent.dev -n "$AKNS" --field-selector metadata.name=$GW)" 0
owned() { count mcpserverentry.toolhive.stacklok.dev,mcpexternalauthconfig.toolhive.stacklok.dev,mcpgroup.toolhive.stacklok.dev,serviceaccount,rolebinding.rbac.authorization.k8s.io,networkpolicy.networking.k8s.io -n "$TNS" -l "openagentix.io/registry-gateway=$GW"; }
none_owned() { [ "$(owned)" = 0 ]; }
wait_for 120 "nothing owned" none_owned
check "no object of that gateway is left in the tools namespace" "$(owned)" 0
sleep "$QUIET"
check "the retired gateway does not come back during the quiet period ($QUIET s)" "$(count virtualmcpserver -n "$TNS" -l "openagentix.io/registry-gateway=$GW")" 0
check "the profile does not say Ready once nothing is served" "$($K get toolprofile.openagentix.io/lookup -n "$RNS" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)" False
# The chart's gateway is not the controller's: the same object (uid), never written by the controller (it is not among the field managers of the object), and the
# controller never sent a delete or a write for it (its log). Each of the three fails if the controller touches the object.
check "the chart's gateway tools-lookup is still there, the same object (uid)" "$($K get virtualmcpserver tools-lookup -n "$TNS" -o jsonpath='{.metadata.uid}' 2>/dev/null)" "$CHUID"
check "the chart's gateway tools-lookup has the same generation (its spec was not written)" "$($K get virtualmcpserver tools-lookup -n "$TNS" -o jsonpath='{.metadata.generation}' 2>/dev/null)" "$CHGEN"
CHMGR=$($K get virtualmcpserver tools-lookup -n "$TNS" -o jsonpath='{range .metadata.managedFields[*]}{.manager}{"\n"}{end}' 2>/dev/null)
check "the control for the field managers: the list is not empty" "$([ -n "$CHMGR" ] && echo yes || echo no)" yes
check "the controller is not a field manager of the chart's gateway" "$(printf '%s\n' "$CHMGR" | /usr/bin/grep -c -x 'openagentix-control-plane' | tr -d ' ')" 0
CPLOG=$($K logs -n "$CPNS" deploy/openagentix-control-plane --tail=5000 2>&1)
check "the control for the controller's log: it says the gateways it rendered" "$(printf '%s\n' "$CPLOG" | /usr/bin/grep -c 'gateway_rendered' | awk '{print ($1>0)?"yes":"no"}')" yes
check "the controller's log has no removal, refused delete or write that names tools-lookup" "$(printf '%s\n' "$CPLOG" | /usr/bin/grep 'tools-lookup' | /usr/bin/grep -c -E 'gateway_removed|delete_refused|gateway_updated|gateway_rendered|gateway_repaired' | tr -d ' ')" 0
# a write that the output guard or the API server refused logs pass_failed with the status (422 or 403): the run has none, and the log is read like the rest
check "the controller's log has no refused write (pass_failed with 422 or 403)" "$(printf '%s\n' "$CPLOG" | /usr/bin/grep 'pass_failed' | /usr/bin/grep -c -E '422|403|Forbidden' | tr -d ' ')" 0
check "the controller's log has no name collision in this run (the control: the log is not empty of the registry)" "$(printf '%s\n' "$CPLOG" | /usr/bin/grep -c 'gateway_name_collision' | tr -d ' ')" 0

echo "# 7 the identity labels are the controller's alone (ADR 0033 Amendment 8)"
# The job's admin is not the controller, so the policy openagentix-registry-gateway-identity judges it. Every refusal below has a control that is accepted by the same command.
ident_sa() { jq -nc --arg n "$1" --arg tns "$TNS" --argjson l "$2" '{apiVersion:"v1",kind:"ServiceAccount",metadata:{name:$n,namespace:$tns,labels:$l}}'; }
try_create() { local out rc; out=$(printf '%s' "$1" | $K create -f - --dry-run=server 2>&1); rc=$?; printf '%s\n%s' "$rc" "$out"; }
R=$(try_create "$(ident_sa registry-live-plant '{"app.kubernetes.io/managed-by":"openagentix-control-plane","openagentix.io/registry-gateway":"tp-plant-0000000000000000"}')")
check "a create with the identity labels of the controller is refused for the admin of this job" "$(printf '%s' "$R" | head -1 | sed 's/^0$/accepted/;s/^[1-9][0-9]*$/refused/')" refused
check "the refusal is the policy's sentence (the control for the refusal: not another error)" "$(printf '%s' "$R" | /usr/bin/grep -c 'belong to the controller' | tr -d ' ')" 1
R=$(try_create "$(ident_sa registry-live-plant '{"live.example.invalid/collide":"1"}')")
check "the control: the same account without the identity labels is accepted" "$(printf '%s' "$R" | head -1)" 0

echo "# 8 a name that is taken: nothing of the controller is kept for the version, and the gateway comes up when the name is free"
CP=collide
CGW=$(python3 -I -c 'import hashlib,sys;h=hashlib.sha256();[h.update(("%d:%s;"%(len(p),p)).encode()) for p in sys.argv[1:]];print("tp-collide-"+h.hexdigest()[:16])' "$RNS" "$CP" 1)
check "the derived name of the new profile version has the form of a gateway name" "$(printf '%s' "$CGW" | /usr/bin/grep -cE '^tp-collide-[0-9a-f]{16}$')" 1
# the foreign object is made by the admin of this job, at the name of the gateway (its account has the gateway's name), before the version is approved
jq -nc --arg n "$CGW" --arg tns "$TNS" '{apiVersion:"v1",kind:"ServiceAccount",metadata:{name:$n,namespace:$tns,labels:{"live.example.invalid/collide":"1"}}}' | $K create -f - >/dev/null 2>&1 || bad "the admin makes the foreign account at the derived name" "create failed"
snap_foreign() { $K get serviceaccount "$CGW" -n "$TNS" -o json 2>/dev/null | jq -S -c '[.metadata.uid,.metadata.generation,.metadata.resourceVersion,.metadata.labels,.metadata.ownerReferences,.metadata.managedFields]'; }
FB=$(snap_foreign)
check "the foreign account exists, with no label or owner of the controller (the control for the checks below)" "$(printf '%s' "$FB" | jq -r '(.[0]!=null) and (.[3]|keys==["live.example.invalid/collide"]) and (.[4]==null)')" true
# an update that gives the foreign account the identity of the controller is refused, and leaves the object as it was
$K label serviceaccount "$CGW" -n "$TNS" openagentix.io/registry-gateway="$CGW" >"$PRIV/lab" 2>&1; LRC=$?
check "an update that gives the foreign account the gateway label is refused for the admin of this job" "$([ "$LRC" != 0 ] && echo refused || echo accepted)" refused
check "the refusal is the policy's sentence" "$(/usr/bin/grep -c 'belong to the controller' "$PRIV/lab" | tr -d ' ')" 1
check "the refused update changed nothing (the foreign account is as it was)" "$(snap_foreign)" "$FB"
$K create -f - >/dev/null 2>&1 <<YAML || bad "the publisher makes the tool profile item of the collision" "create failed"
apiVersion: openagentix.io/v1alpha1
kind: ToolProfile
metadata: {name: $CP, namespace: $RNS}
spec: {description: "live proof of a taken name", owner: {team: registry-ci}}
YAML
jq -nc --arg ns "$RNS" --arg u "$PUB" --arg h "$SVHASH" --arg p "$CP" '{apiVersion:"openagentix.io/v1alpha1",kind:"ToolProfileVersion",metadata:{name:($p+".1"),namespace:$ns},spec:{toolProfile:$p,version:"1",publishedBy:$u,codeMode:false,servers:[{toolServerVersion:{namespace:$ns,name:"osv.1.0.0",hash:$h},tools:["query_vulnerability"]}]}}' | apply_retry "$KP" >/dev/null || bad "the publisher makes the profile version of the collision" "apply failed"
wait_for 120 "hash" have_hash toolprofileversion.openagentix.io/$CP.1; CHASH=$($K get toolprofileversion.openagentix.io/$CP.1 -n "$RNS" -o jsonpath='{.status.hash}' 2>/dev/null)
check "the controller computed the hash of the version of the collision" "$(printf '%s' "$CHASH" | /usr/bin/grep -cE '^sha256:[0-9a-f]{64}$')" 1
approve ToolProfileVersion $CP.1 "$CHASH" $CP-1-ok >/dev/null || bad "the approver approves the version of the collision" "apply failed"
ps_json() { $K get toolprofile.openagentix.io/$CP -n "$RNS" -o json 2>/dev/null; }
shows_collision() { ps_json | jq -e '[.status.conditions[]?|select(.type=="Ready")|.message]|join(" ")|startswith("NameCollision")' >/dev/null 2>&1; }
wait_for 120 collision shows_collision && ok "the profile shows the collision (its Ready message starts with NameCollision)" || bad "the profile shows the collision" "$(ps_json | jq -c '.status' 2>&1 | cut -c1-500)"
check "the reason is NotRendered, not RenderRefused (the collision is a taken name)" "$(ps_json | jq -r '[.status.conditions[]?|select(.type=="Ready")|.reason]|join(" ")')" NotRendered
# a bounded wait of several backoffs (10 s each), then: nothing of the controller exists for that version, and it is checked again at the end
sleep "$QUIET"
mine() { count virtualmcpserver,mcpgroup.toolhive.stacklok.dev,mcpserverentry.toolhive.stacklok.dev,mcpexternalauthconfig.toolhive.stacklok.dev,serviceaccount,rolebinding.rbac.authorization.k8s.io,networkpolicy.networking.k8s.io -n "$TNS" -l "openagentix.io/registry-gateway=$CGW"; }
check "no object of the controller exists for the version of the collision after $QUIET s (six backoffs)" "$(mine)" 0
check "the gateway of the version of the collision does not exist" "$(count virtualmcpserver -n "$TNS" --field-selector "metadata.name=$CGW")" 0
check "the control for the counts: the same command finds the foreign account at the name" "$(count serviceaccount -n "$TNS" --field-selector "metadata.name=$CGW")" 1
check "the foreign account is unchanged (uid, generation, resource version, labels, owners, managed fields)" "$(snap_foreign)" "$FB"
check "the controller is not a field manager of the foreign account" "$($K get serviceaccount "$CGW" -n "$TNS" -o jsonpath='{range .metadata.managedFields[*]}{.manager}{"\n"}{end}' 2>/dev/null | /usr/bin/grep -c -x 'openagentix-control-plane' | tr -d ' ')" 0
CPLOG=$($K logs -n "$CPNS" deploy/openagentix-control-plane --tail=5000 2>&1)
check "the control for the controller's log: it names the collision of this version" "$(printf '%s\n' "$CPLOG" | /usr/bin/grep -c 'gateway_name_collision' | awk '{print ($1>0)?"yes":"no"}')" yes
# the name is free: the foreign account is removed and the gateway is made, all seven objects, and the account at the name is now the controller's
$K delete serviceaccount "$CGW" -n "$TNS" --wait=true >/dev/null 2>&1 || bad "the admin removes the foreign account" "delete failed"
check "the foreign account is gone (the control: the name is free)" "$(count serviceaccount -n "$TNS" --field-selector "metadata.name=$CGW")" 0
seven() { [ "$(mine)" = 7 ]; }
wait_for "$WAIT" "seven objects" seven && ok "the seven objects of the gateway are made once the name is free" || bad "the seven objects of the gateway are made once the name is free" "count: $(mine)"
check "the account at the name is the controller's now (its labels and an owner of the gateway)" "$($K get serviceaccount "$CGW" -n "$TNS" -o json 2>/dev/null | jq -r '[.metadata.labels["app.kubernetes.io/managed-by"],.metadata.ownerReferences[0].kind,.metadata.ownerReferences[0].name]|join(" ")')" "openagentix-control-plane VirtualMCPServer $CGW"
have_cgw() { [ "$($K get toolprofileversion.openagentix.io/$CP.1 -n "$RNS" -o jsonpath='{.status.gateway}' 2>/dev/null)" = "$CGW" ]; }
wait_for 120 "the status names the gateway" have_cgw
check "the profile version names the gateway in its status" "$($K get toolprofileversion.openagentix.io/$CP.1 -n "$RNS" -o jsonpath='{.status.gateway}' 2>/dev/null)" "$CGW"

echo "# 9 a name that is taken after the gateway is up and sealed: the clean-up deletes what the controller made"
# The gateway of section 8 is made again; it needs the same allowance as the first one to reach the osv proxy (removed with the others on every way out).
$K apply -f - >/dev/null <<YAML || bad "the proxy of osv admits the gateway of the collision case (a policy of this proof)" "kubectl apply failed"
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: registry-live-$CGW, namespace: $OSVNS, labels: {openagentix.io/registry-live: "1"}}
spec:
  podSelector: {matchLabels: {app: mcpserver, toolhive-name: osv}}
  policyTypes: [Ingress]
  ingress:
    - ports: [{protocol: TCP, port: 8080}]
      from:
        - namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: $TNS}}
          podSelector: {matchLabels: {app: virtualmcpserver, toolhive-name: $CGW}}
YAML
cgw_ready() { [ "$($K get virtualmcpserver "$CGW" -n "$TNS" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)" = True ]; }
wait_for "$WAIT" "the gateway of the collision case is Ready" cgw_ready && ok "the gateway of the collision case is up (Ready)" || bad "the gateway of the collision case is up (Ready)" "not within $WAIT s"
check "the gateway is sealed (it carries a render fingerprint)" "$([ -n "$($K get virtualmcpserver "$CGW" -n "$TNS" -o jsonpath='{.metadata.annotations.openagentix\.io/registry-render}' 2>/dev/null)" ] && echo sealed || echo unsealed)" sealed
check "the control: seven objects of the controller exist for the version before the name is taken" "$(mine)" 7
CGWUID=$($K get virtualmcpserver "$CGW" -n "$TNS" -o jsonpath='{.metadata.uid}' 2>/dev/null)
check "the uid of the gateway was read (the control for the comparison below)" "$([ -n "$CGWUID" ] && echo yes || echo no)" yes
# The controller makes a missing child again at once, so a create by the admin would lose the race. The admin stops the controller, removes the account of the gateway,
# makes a foreign account (no identity labels, no owner) at its name, and starts the controller again: it then finds a sealed gateway with a child missing and the name
# taken, and the clean-up has to remove what it made. (The controller is started again on every way out.)
cp_scale() { $K -n "$CPNS" scale deploy/openagentix-control-plane --replicas="$1" >/dev/null 2>&1; }
cp_down() { [ "$(($($K -n "$CPNS" get deploy openagentix-control-plane -o jsonpath='{.status.replicas}' 2>/dev/null || echo x) + 0))" = 0 ] 2>/dev/null; }
cp_up() { [ "$($K -n "$CPNS" get deploy openagentix-control-plane -o jsonpath='{.status.readyReplicas}' 2>/dev/null)" = 1 ]; }
CP_STOPPED=1; cp_scale 0 && wait_for 120 "the controller is stopped" cp_down && ok "the controller is stopped (the admin can take the name without a race)" || bad "the controller is stopped" "still running after 120 s"
$K delete serviceaccount "$CGW" -n "$TNS" --wait=true >/dev/null 2>&1 || bad "the admin removes the account of the gateway" "delete failed"
check "the account of the gateway is gone while the controller is stopped (it was not made again)" "$(count serviceaccount -n "$TNS" --field-selector "metadata.name=$CGW")" 0
check "the control: while the controller is stopped nothing else was removed (six objects of the controller are left)" "$(mine)" 6
TAKEN=no
jq -nc --arg n "$CGW" --arg tns "$TNS" '{apiVersion:"v1",kind:"ServiceAccount",metadata:{name:$n,namespace:$tns,labels:{"live.example.invalid/collide":"1"}}}' | $K create -f - >"$PRIV/take" 2>&1 && TAKEN=yes
[ "$TAKEN" = yes ] || obs "the create of the foreign account answered: $(head -c 300 "$PRIV/take")"
check "the admin took the name of the account of a gateway that is up" "$TAKEN" yes
FB2=$(snap_foreign)
check "the foreign account is the admin's (no label or owner of the controller)" "$(printf '%s' "$FB2" | jq -r '(.[0]!=null) and (.[3]|keys==["live.example.invalid/collide"]) and (.[4]==null)')" true
CP_STOPPED=; cp_scale 1 && wait_for 180 "the controller is running again" cp_up && ok "the controller is started again" || bad "the controller is started again" "not ready after 180 s"
CLEAN_START=$(now)
cgw_clean() { [ "$(mine)" = 0 ] && [ "$(count virtualmcpserver -n "$TNS" --field-selector "metadata.name=$CGW")" = 0 ]; }
if wait_for "$GONE_BOUND" "the gateway and its children are gone" cgw_clean; then
  obs "the gateway and its children were gone $(( $(now) - CLEAN_START )) s after the name was taken (bound: $GONE_BOUND s)"; ok "the gateway and all its children are gone within the bound (the clean-up delete path)"
else bad "the gateway and all its children are gone within the bound" "still there after $GONE_BOUND s: $(mine) objects of the controller"; fi
sleep "$QUIET"
check "they stay gone while the name is taken (nothing is made again in $QUIET s)" "$(mine)" 0
check "the foreign account is unchanged (uid, generation, labels, owners)" "$($K get serviceaccount "$CGW" -n "$TNS" -o json 2>/dev/null | jq -c '[.metadata.uid,.metadata.generation,.metadata.labels,.metadata.ownerReferences]')" "$(printf '%s' "$FB2" | jq -c '[.[0],.[1],.[3],.[4]]')"
check "the foreign account is byte for byte as the admin made it (uid, generation, resource version, managed fields)" "$(snap_foreign)" "$FB2"
check "the profile shows the collision again" "$(ps_json | jq -r '[.status.conditions[]?|select(.type=="Ready")|.message]|join(" ")|startswith("NameCollision")')" true
$K delete serviceaccount "$CGW" -n "$TNS" --wait=true >/dev/null 2>&1 || bad "the admin removes the foreign account" "delete failed"
wait_for "$WAIT" "seven objects again" seven && ok "the seven objects of the gateway are made again once the name is free" || bad "the seven objects of the gateway are made again once the name is free" "count: $(mine)"
wait_for "$WAIT" "the gateway is Ready again" cgw_ready && ok "the gateway is Ready again" || bad "the gateway is Ready again" "not within $WAIT s"
check "the gateway is a new object (another uid than before the name was taken)" "$([ "$($K get virtualmcpserver "$CGW" -n "$TNS" -o jsonpath='{.metadata.uid}' 2>/dev/null)" != "$CGWUID" ] && echo new || echo same)" new

echo "# 10 a server version is checked against the limits of the gateway guard when it is made (ADR 0033 Amendment 9)"
# The schema of an older release allowed a URL of 2048 characters and a host of any case; the gateway guard refuses both. A version that the guard would refuse at the write can no longer
# be made. Each refusal is a server-side dry run of a create by the publisher, with its control (the same command with a URL inside the limits is accepted).
tsv_try() { # tsv_try <url>: prints the exit status of a dry-run create of a server version with that URL, and the answer
  local out rc
  out=$(jq -nc --arg ns "$RNS" --arg u "$PUB" --arg url "$1" '{apiVersion:"openagentix.io/v1alpha1",kind:"ToolServerVersion",metadata:{name:"osv.9.9.9",namespace:$ns},spec:{toolServer:"osv",version:"9.9.9",publishedBy:$u,source:{remote:{url:$url,transport:"streamable-http"}},tools:[{name:"query_vulnerability",effect:"read"}]}}' | $KP create --validate=false -f - --dry-run=server 2>&1); rc=$?
  printf '%s\n%s' "$rc" "$out"
}
answer() { printf '%s' "$1" | head -1 | sed 's/^0$/accepted/;s/^[1-9][0-9]*$/refused/'; }
R=$(tsv_try "https://mcp.example.invalid/ok")
check "the control: a server version with a URL inside the limits is accepted (a dry-run create by the publisher)" "$(answer "$R")" accepted
R=$(tsv_try "http://records.team.svc.cluster.local:8080/mcp")
check "the control: a host inside the cluster in lower case is accepted" "$(answer "$R")" accepted
R=$(tsv_try "http://mcp.example.invalid/$(head -c 981 /dev/zero | tr '\0' a)")
check "a URL of 1001 characters after the scheme (inside the length of the schema) is refused" "$(answer "$R")" refused
check "the refusal is the sentence of the schema about the URL (not another error)" "$(printf '%s' "$R" | /usr/bin/grep -c '1 to 1000 characters' | tr -d ' ')" 1
R=$(tsv_try "https://mcp.example.invalid/a\"b")
check "a URL with a double quote is refused" "$(answer "$R")" refused
check "the refusal says space, quote or backslash" "$(printf '%s' "$R" | /usr/bin/grep -c 'no space, quote or backslash' | tr -d ' ')" 1
R=$(tsv_try "http://Records.team.svc.cluster.local:8080/mcp")
check "a host inside the cluster in upper case is refused" "$(answer "$R")" refused
check "the refusal says lower case" "$(printf '%s' "$R" | /usr/bin/grep -c 'lower case' | tr -d ' ')" 1
R=$(tsv_try "http://records.team.svc.cluster.local.:8080/mcp")
check "a host inside the cluster with a trailing dot is refused" "$(answer "$R")" refused
R=$(tsv_try "https://mcp.example.invalid/$(head -c 1100 /dev/zero | tr '\0' a)")
check "a URL of 1100 characters (the older bound was 2048) is refused" "$(answer "$R")" refused
check "that refusal is the length of the schema" "$(printf '%s' "$R" | /usr/bin/grep -c 'Too long' | tr -d ' ')" 1

echo "# 11 the controller checks a render against the cluster before it writes (ADR 0033 Amendment 9)"
# The admin lowers the URL limit of the gateway guard to 30 characters (and the script puts it back on every way out), so that the render of a new profile version is refused by
# the cluster: the guard is the only thing that changes. The controller must check the render (a dry run) before it writes, so nothing of it is made or removed for the version.
VAP_NAME=openagentix-control-plane-guard-registry-gateway
$K get validatingadmissionpolicy "$VAP_NAME" -o json > "$PRIV/vap.json" 2>/dev/null || bad "the gateway guard is read" "get failed"
VIDX=$(jq -r '[.spec.validations|to_entries[]|select(.value.expression|contains("{1,1000}"))|.key]|if length==1 then .[0] else "none" end' "$PRIV/vap.json" 2>/dev/null)
check "the URL limit is in exactly one rule of the gateway guard (the control for the patch below)" "$(printf '%s' "$VIDX" | /usr/bin/grep -cE '^[0-9]+$')" 1
VAP_RESTORE=$(jq -c --argjson i "${VIDX:-0}" '[{op:"replace",path:("/spec/validations/"+($i|tostring)+"/expression"),value:.spec.validations[$i].expression}]' "$PRIV/vap.json")
VAP_LOW=$(jq -c --argjson i "${VIDX:-0}" '[{op:"replace",path:("/spec/validations/"+($i|tostring)+"/expression"),value:(.spec.validations[$i].expression|sub("\\{1,1000\\}";"{1,30}"))}]' "$PRIV/vap.json")
check "the lowered rule differs from the restored one (the control: the patch changes something)" "$([ "$VAP_LOW" != "$VAP_RESTORE" ] && echo different || echo same)" different
RP=refuse
REFGW=$(python3 -I -c 'import hashlib,sys;h=hashlib.sha256();[h.update(("%d:%s;"%(len(p),p)).encode()) for p in sys.argv[1:]];print("tp-refuse-"+h.hexdigest()[:16])' "$RNS" "$RP" 1)
check "the derived name of the profile version has the form of a gateway name" "$(printf '%s' "$REFGW" | /usr/bin/grep -cE '^tp-refuse-[0-9a-f]{16}$')" 1
KINDS=virtualmcpserver,mcpgroup.toolhive.stacklok.dev,mcpserverentry.toolhive.stacklok.dev,mcpexternalauthconfig.toolhive.stacklok.dev,serviceaccount,rolebinding.rbac.authorization.k8s.io,networkpolicy.networking.k8s.io
of() { count $KINDS -n "$TNS" -l "openagentix.io/registry-gateway=$1"; }
# what the controller wrote last, for each object of a gateway: its uid and the time of the controller's own managed-fields entry (a write that changes something moves it)
wrote() { $K get --show-managed-fields $KINDS -n "$TNS" -l "openagentix.io/registry-gateway=$1" -o json 2>/dev/null | jq -S -c '[.items[]|[.kind,.metadata.name,.metadata.uid,[.metadata.managedFields[]?|select(.manager=="openagentix-control-plane")|.time]]]|sort'; }
BEFORE=$(wrote "$CGW")
check "the control for the snapshot: the seven objects of the gateway that is up are in it, each with a time of the controller's own writes" "$(printf '%s' "$BEFORE" | jq -r 'length==7 and all(.[]; (.[3]|length)>0)')" true
LOGN=$($K logs -n "$CPNS" deploy/openagentix-control-plane --tail=20000 2>&1 | /usr/bin/grep -c 'gateway_rendered' | tr -d ' ')
check "the control for the log: it holds the lines of the gateways that were made before" "$([ "${LOGN:-0}" -gt 0 ] && echo yes || echo no)" yes
VAP_PATCH=1 # set before the patch: a patch that was applied and answered with an error must still be put back by the clean-up (putting back is harmless)
$K patch validatingadmissionpolicy "$VAP_NAME" --type=json -p "$VAP_LOW" >/dev/null 2>&1 || bad "the admin lowers the URL limit of the gateway guard" "patch failed"
check "the guard now has the lowered limit" "$($K get validatingadmissionpolicy "$VAP_NAME" -o json 2>/dev/null | jq -r --argjson i "${VIDX:-0}" '.spec.validations[$i].expression|contains("{1,30}")')" true
# the API server compiles a changed policy in the background: the first run of this job rendered the gateway within a second of the patch, before the
# lowered rule was in force, and the render was accepted. Wait for it. The test below stays able to fail: if the rule were not in force, the render is accepted.
sleep 20
$K create -f - >/dev/null 2>&1 <<YAML || bad "the publisher makes the tool profile item of the refused render" "create failed"
apiVersion: openagentix.io/v1alpha1
kind: ToolProfile
metadata: {name: $RP, namespace: $RNS}
spec: {description: "live proof of a render that the cluster refuses", owner: {team: registry-ci}}
YAML
jq -nc --arg ns "$RNS" --arg u "$PUB" --arg h "$SVHASH" --arg p "$RP" '{apiVersion:"openagentix.io/v1alpha1",kind:"ToolProfileVersion",metadata:{name:($p+".1"),namespace:$ns},spec:{toolProfile:$p,version:"1",publishedBy:$u,codeMode:false,servers:[{toolServerVersion:{namespace:$ns,name:"osv.1.0.0",hash:$h},tools:["query_vulnerability"]}]}}' | apply_retry "$KP" >/dev/null || bad "the publisher makes the profile version of the refused render" "apply failed"
wait_for 120 "hash" have_hash toolprofileversion.openagentix.io/$RP.1; RHASH=$($K get toolprofileversion.openagentix.io/$RP.1 -n "$RNS" -o jsonpath='{.status.hash}' 2>/dev/null)
check "the controller computed the hash of the profile version of the refused render" "$(printf '%s' "$RHASH" | /usr/bin/grep -cE '^sha256:[0-9a-f]{64}$')" 1
approve ToolProfileVersion $RP.1 "$RHASH" $RP-1-ok >/dev/null || bad "the approver approves the profile version of the refused render" "apply failed"
rps() { $K get toolprofile.openagentix.io/$RP -n "$RNS" -o json 2>/dev/null; }
shows_refused() { rps | jq -e '[.status.conditions[]?|select(.type=="Ready")|.reason]|join(" ")=="RenderRefused"' >/dev/null 2>&1; }
wait_for 180 "the profile says RenderRefused" shows_refused && ok "the profile says RenderRefused (the reason of the Ready condition)" || bad "the profile says RenderRefused" "$(rps | jq -c '.status.conditions' 2>&1 | cut -c1-500)"
RMSG=$(rps | jq -r '[.status.conditions[]?|select(.type=="Ready")|.message]|join(" ")')
check "the sentence says that the render was checked and nothing was written" "$(printf '%s' "$RMSG" | /usr/bin/grep -c 'Nothing was written' | tr -d ' ')" 1
check "the sentence is the chart's own about the entry (the control: the guard refused it, not another rule)" "$(printf '%s' "$RMSG" | /usr/bin/grep -c 'MCPServerEntry: only the listed spec keys' | tr -d ' ')" 1
RSTART=$(now)
sleep "${REGISTRY_LIVE_BACKOFF_WINDOW:-90}"
RT=$(( $(now) - RSTART ))
check "no object of the controller exists for the refused version after $RT s" "$(of "$REFGW")" 0
check "the gateway of the refused version does not exist" "$(count virtualmcpserver -n "$TNS" --field-selector "metadata.name=$REFGW")" 0
check "the gateway that is up is as it was (the same seven objects, the same uid, the same time of the controller's own writes)" "$(wrote "$CGW")" "$BEFORE"
RLOG=$($K logs -n "$CPNS" deploy/openagentix-control-plane --tail=20000 2>&1 | /usr/bin/grep "$REFGW")
check "the control for the log lines: the log says that the render of this gateway was refused" "$(printf '%s\n' "$RLOG" | /usr/bin/grep -c 'render_refused' | awk '{print ($1>0)?"yes":"no"}')" yes
check "the refusals are those of the check, before any write" "$(printf '%s\n' "$RLOG" | /usr/bin/grep 'render_refused' | /usr/bin/grep -cvE 'checked"?[:=]"?true' | tr -d ' ')" 0
check "the log holds no line of a write, a repair or a removal for this gateway" "$(printf '%s\n' "$RLOG" | /usr/bin/grep -cE 'gateway_rendered|gateway_updated|gateway_repaired|gateway_removed|cleanup_failed' | tr -d ' ')" 0
NREF=$(printf '%s\n' "$RLOG" | /usr/bin/grep -c 'render_refused' | tr -d ' ')
# the waits are 10, 20, 40, 80 s (and so on, to 10 minutes): in $RT s the checks are at 0, 10, 30, 70 s, so at most 4 (a fixed wait of 10 s would give $((RT/10+1)))
RMAX=$(awk -v t="$RT" 'BEGIN{n=1;at=0;w=10;while(at+w<=t){at+=w;n++;w=w*2}; print n+2}')
check "the refused render was tried again at a growing wait: $NREF checks in $RT s (at most $RMAX by the schedule, at least 2)" "$([ "${NREF:-0}" -ge 2 ] && [ "${NREF:-0}" -le "$RMAX" ] && echo yes || echo no)" yes
# the guard is put back; the next check of the controller is accepted, and the seven objects are made
$K patch validatingadmissionpolicy "$VAP_NAME" --type=json -p "$VAP_RESTORE" >/dev/null 2>&1 && VAP_PATCH= || bad "the admin puts the URL limit of the gateway guard back" "patch failed"
check "the guard has its own limit again" "$($K get validatingadmissionpolicy "$VAP_NAME" -o json 2>/dev/null | jq -r --argjson i "${VIDX:-0}" '.spec.validations[$i].expression|contains("{1,1000}")')" true
seven_ref() { [ "$(of "$REFGW")" = 7 ]; }
wait_for $((WAIT + 120)) "seven objects of the refused version once the guard is back" seven_ref && ok "the seven objects of the gateway are made after the guard is back (the refusal was the guard's, and the controller tried again)" || bad "the seven objects of the gateway are made after the guard is back" "count: $(of "$REFGW")"
echo "# 12 a string toolProfile of a seeded profile goes through the registry (ADR 0033 Amendment 12)"
# The quick start agent names the profile lookup by the string. The chart seeded lookup, so the registry answers for it: the agent keeps the chart's own tool server, and a
# stop of the seeded version takes the tools away and nothing else. This section is last because a retired version is never served again (the seeded profile lookup of this
# cluster is spent). It is the supported way to stop a seeded version: a platform approval in state Retired, made by a platform approver identity (the admin of this cluster).
QS=quickstart
qs_current() { [ "$(adcond $QS RegistryCurrent)" = "True Current" ]; }
wait_for "$WAIT" "the quick start agent says RegistryCurrent=True" qs_current && ok "the quick start agent's registry condition is True, reason Current (its string toolProfile resolved through the registry)" || bad "the quick start agent's registry condition is True, reason Current" "RegistryCurrent: '$(adcond $QS RegistryCurrent)'; conditions: $($K get agentdefinition.openagentix.io $QS -n "$AKNS" -o json 2>&1 | jq -c '.status.conditions' | head -c 700)"
check "the quick start agent is Ready" "$(adcond $QS Ready | cut -d' ' -f1)" True
obs "quickstart: Ready=$(adcond $QS Ready) ToolsAvailable=$(adcond $QS ToolsAvailable) RegistryCurrent=$(adcond $QS RegistryCurrent)"
QT=$(jget agenttemplate.api.kagent.dev $QS-template -n "$AKNS")
QSRV=$(jq -r '.spec.tools[0].mcp.server.name' <<<"$QT" 2>/dev/null)
check "the agent's tool server is the chart's own (a RemoteMCPServer that the controller did not make, and not a gateway of the controller)" "$(jget remotemcpserver.api.kagent.dev "$QSRV" -n "$AKNS" | jq -r '[.metadata.labels["openagentix.io/registry-gateway"]==null, (.metadata.name|startswith("tp-")|not)]|all' 2>/dev/null)" true
check "the agent has its tools (the chart's profile: more than none)" "$(jq -r '(.spec.tools[0].mcp.tools|length)>0' <<<"$QT" 2>/dev/null)" true
check "the controller made no gateway for the seeded profile (it renders none for a seeded version)" "$(count virtualmcpserver -n "$TNS" -l "openagentix.io/registry-namespace=$CPNS")" 0
QKEY=$($K get secret -n "$AKNS" -o name 2>/dev/null | /usr/bin/grep -c "^secret/$QS-virtual-key" | tr -d ' ')
check "the control for the stop: the agent's key Secret exists" "$QKEY" 1
QUID=$($K get agentdefinition.openagentix.io $QS -n "$AKNS" -o jsonpath='{.metadata.uid}' 2>/dev/null)
# the supported way to stop a seeded version: a platform approval in state Retired (a platform approver identity; a deny-list entry needs the controller restarted)
jq -nc --arg ns "$CPNS" --arg n "$SPV" '{apiVersion:"openagentix.io/v1alpha1",kind:"RegistryApproval",metadata:{name:"chart-retire-ci",namespace:$ns},spec:{subject:{kind:"ToolProfileVersion",name:$n},state:"Retired",approver:{platform:{}},reason:"live proof of a stop of a seeded version"}}' | apply_retry "$K" >"$PRIV/ret" 2>&1 && ok "a platform approver retires the seeded profile version $SPV" || bad "a platform approver retires the seeded profile version" "$(head -c 400 "$PRIV/ret")"
R0=$(now)
qs_stopped() { [ "$(adcond $QS ToolsAvailable)" = "False ToolRetired" ]; }
if wait_for "$GONE_BOUND" "the agent's tools stop" qs_stopped; then obs "the quick start agent said ToolsAvailable=False (ToolRetired) $(( $(now) - R0 )) s after the seeded version was retired (bound: $GONE_BOUND s)"; ok "the agent loses its profile tools within the bound: ToolsAvailable=False, reason ToolRetired"
else bad "the agent loses its profile tools within the bound" "ToolsAvailable: '$(adcond $QS ToolsAvailable)', RegistryCurrent: '$(adcond $QS RegistryCurrent)'"
  $K logs -n "$CPNS" deploy/openagentix-control-plane --tail=40 2>&1 | /usr/bin/grep -E "$QS|registry_|pass_failed" | tail -10 | cut -c1-400 | sed 's/^/       log: /'; fi
check "the registry condition says so: RegistryCurrent=False, reason ToolRetired" "$(adcond $QS RegistryCurrent)" "False ToolRetired"
check "the agent's AgentTemplate has no tools any more" "$(jget agenttemplate.api.kagent.dev $QS-template -n "$AKNS" | jq -r '(.spec.tools//[])|length' 2>/dev/null)" 0
check "the agent and its key stay (the definition has the same uid, the template, the key Secret; no PolicyRemoved)" "$([ "$($K get agentdefinition.openagentix.io $QS -n "$AKNS" -o jsonpath='{.metadata.uid}' 2>/dev/null)" = "$QUID" ] && [ "$(count agenttemplate.api.kagent.dev -n "$AKNS" --field-selector metadata.name=$QS-template)" = 1 ] && [ "$($K get secret -n "$AKNS" -o name 2>/dev/null | /usr/bin/grep -c "^secret/$QS-virtual-key" | tr -d ' ')" = "$QKEY" ] && [ "$(adcond $QS Applied | cut -d' ' -f2)" != PolicyRemoved ] && echo stays || echo changed)" stays
sleep "$QUIET"
check "after a quiet period of $QUIET s the tools are still gone and the agent still stands" "$(adcond $QS ToolsAvailable) / $(jget agenttemplate.api.kagent.dev $QS-template -n "$AKNS" | jq -r '(.spec.tools//[])|length' 2>/dev/null)" "False ToolRetired / 0"

echo
echo "registry-live: passed=$PASS failed=$FAIL"
[ "$FAIL" = 0 ]
