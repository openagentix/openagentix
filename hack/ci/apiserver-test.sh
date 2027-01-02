#!/usr/bin/env bash
# The control plane's CRD and admission guard against a REAL API server (kind), with no controller image and no model.
#   hack/ci/apiserver-test.sh            (make test-apiserver)
#
# What it does, in order:
#   1. creates ONE throwaway kind cluster (default name oa-ci-test, one control-plane node) with a kubeconfig of its own in a temp file,
#      so the current kube context and every other cluster stay untouched; it deletes the cluster when it ends (KEEP=1 keeps it);
#   2. applies, with server-side validation, what `helm template` renders for the control plane: the AgentDefinition CRD, the eight
#      ValidatingAdmissionPolicies and their bindings, the ResourceQuota, the key ConfigMap, the ServiceAccount, Roles and RoleBindings;
#      the five kagent kinds are installed as schema-less stand-in CRDs (hack/ci/apiserver/kagent-crds.yaml), or the real ones when
#      KAGENT_CRDS_DIR names a directory with kagent's CRD templates (helm/kagent-crds/templates of a kagent checkout);
#   3. checks status.typeChecking of every policy (it must have no warning) and that the policies were accepted at their cost;
#   4. applies components/control-plane/researcher.yaml (the CRD's schema and rules must accept it);
#   5. applies invalid definitions (the old boolean shapes, both of instructions and instructionsFrom, over-long fields, instructions that are
#      over the limit in BYTES) and expects the right rejection of each;
#   6. runs writes as the controller's ServiceAccount (impersonated, --dry-run=server) against the guard: what the controller writes is
#      allowed, and one refused write per rule family (C1: an EgressPolicy authentication, a Harness command, a ModelConfig header, a foreign
#      key ConfigMap entry, a Secret that is not a key Secret, a takeover of a foreign object, any other resource).
#   7. AgentAccess (ADR 0016): the CRD and its schema refusals, the status subresource, the namespace rule, and the guard of the access list and of the status
#      as the controller (impersonated), including the largest list.
#   8. The registry (ADR 0033, slice 1): the five CRDs install; a version object cannot be changed; a too long or a dotted name is refused; an ordinary user cannot
#      delete a registry object while a deleted namespace still completes; the guard refuses a publishedBy of another user; and setting both toolProfile and
#      toolProfileRef on an AgentDefinition is refused.
# Needs: kind, kubectl, helm, docker, jq, yq (the Python jq wrapper), curl. Time: about 3-5 minutes.
# Environment: KIND_CLUSTER (default oa-ci-test), KIND_NODE_IMAGE (default: kind's own), KAGENT_CRDS_DIR, KEEP=1.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
CLUSTER="${KIND_CLUSTER:-oa-ci-test}"
[ "$CLUSTER" != "openagentix" ] || { echo "refusing to use the cluster 'openagentix': this test creates and deletes its own" >&2; exit 2; }
for t in kind kubectl helm jq yq docker curl; do command -v "$t" >/dev/null || { echo "ERROR: '$t' is required" >&2; exit 2; }; done
if kind get clusters 2>/dev/null | grep -qx "$CLUSTER"; then
  echo "ERROR: a kind cluster named $CLUSTER already exists; delete it first (kind delete cluster --name $CLUSTER)" >&2; exit 2
fi

TMP="$(mktemp -d)"
export KUBECONFIG="$TMP/kubeconfig"     # every kubectl below uses this file and nothing else
CREATED=0
cleanup() {
  if [ "$CREATED" = 1 ] && [ "${KEEP:-0}" != 1 ]; then kind delete cluster --name "$CLUSTER" --kubeconfig "$KUBECONFIG" >/dev/null 2>&1 || true; fi
  rm -rf "$TMP"
}
trap cleanup EXIT

PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "$2"; }

# allowed <desc> <command...>: the command must succeed
allowed() { local d=$1; shift; local out; if out=$("$@" 2>&1); then ok "$d"; else bad "$d" "$(printf '%s' "$out" | head -12 | cut -c1-400)"; fi; }
# refused <desc> <pattern> <command...>: the command must fail and its output must contain the pattern (fixed string)
refused() {
  local d=$1 pat=$2; shift 2; local out
  if out=$("$@" 2>&1); then bad "$d" "the API server accepted it"; return; fi
  if printf '%s' "$out" | grep -qF -- "$pat"; then ok "$d"; else bad "$d" "refused, but not with '$pat': $(printf '%s' "$out" | head -3 | cut -c1-300)"; fi
}

SA="system:serviceaccount:openagentix-system:openagentix-control-plane"
AS=(--as="$SA")
# The node image is pinned to the one the installer uses (hack/kind-config.yaml), not to kind's own default, so the API server is the same on every
# machine. ADR 0024: the objects of the chart need Kubernetes 1.30 or newer (unhealthyPodEvictionPolicy, matchLabelKeys, the preStop sleep), so
# a KIND_NODE_IMAGE older than 1.30 is refused.
KIND_NODE_IMAGE=${KIND_NODE_IMAGE:-$(sed -n 's/^ *image: *//p' "$ROOT/hack/kind-config.yaml" | head -1)}
[ -n "$KIND_NODE_IMAGE" ] || { echo "ERROR: no node image in hack/kind-config.yaml and KIND_NODE_IMAGE is not set" >&2; exit 2; }
NODE_MINOR=$(printf '%s' "$KIND_NODE_IMAGE" | sed -n 's/.*:v1\.\([0-9][0-9]*\)\..*/\1/p')
if [ -n "$NODE_MINOR" ] && [ "$NODE_MINOR" -lt 30 ]; then echo "ERROR: KIND_NODE_IMAGE=$KIND_NODE_IMAGE is older than Kubernetes 1.30, which ADR 0024 needs" >&2; exit 2; fi
NODE_IMAGE=(--image "$KIND_NODE_IMAGE")

echo "# cluster $CLUSTER (kubeconfig $KUBECONFIG)"
kind create cluster --name "$CLUSTER" --kubeconfig "$KUBECONFIG" --wait 180s ${NODE_IMAGE[@]+"${NODE_IMAGE[@]}"} >/dev/null
CREATED=1
kubectl version 2>/dev/null | head -2
for n in kagent agentgateway-system openagentix-system mcp-tools; do kubectl create namespace "$n" >/dev/null; done

# ---- 1. render ----
cd "$ROOT"
ARGS=(template openagentix charts/openagentix -n openagentix-system)
for f in components/channels/demo-values.yaml components/schedules/demo-values.yaml components/notify/demo-values.yaml \
         components/observability/demo-values.yaml components/knowledge/graph-demo-values.yaml components/governance/demo-values.yaml \
         components/governance/profiles-demo-values.yaml components/governance/memory-demo-values.yaml components/control-plane/demo-values.yaml; do
  ARGS+=(-f "$f")
done
ARGS+=(--set 'controlPlane.policy.egress.inClusterDestinations={registry.ci.svc:5000}' --set controlPlane.policy.memory.allowed=true --set observability.baggage=true)
helm "${ARGS[@]}" | yq -c 'select(.!=null)' > "$TMP/render.jsonl"
CAT=$(jq -r 'select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]' "$TMP/render.jsonl")
jq_cat() { jq -r "$1" <<<"$CAT"; }

echo "# the CRDs and the policy objects"
if [ -n "${KAGENT_CRDS_DIR:-}" ]; then
  for f in "$KAGENT_CRDS_DIR"/api.kagent.dev_{modelconfigs,harnesses,agenttemplates,egresspolicies,agents,remotemcpservers}.yaml; do kubectl apply --server-side -f "$f" >/dev/null; done
  echo "  (kagent's real CRDs from $KAGENT_CRDS_DIR)"
else
  kubectl apply --server-side -f hack/ci/apiserver/kagent-crds.yaml >/dev/null
fi
jq -c 'select(.kind=="CustomResourceDefinition")' "$TMP/render.jsonl" | kubectl apply --server-side --validate=strict -f - >/dev/null
for c in agentdefinitions.openagentix.io modelconfigs.api.kagent.dev harnesses.api.kagent.dev agenttemplates.api.kagent.dev egresspolicies.api.kagent.dev agents.api.kagent.dev remotemcpservers.api.kagent.dev; do
  # (kubectl wait fails while status.conditions does not exist yet, so the condition is polled)
  for _ in $(seq 1 90); do
    [ "$(kubectl get crd "$c" -o jsonpath='{.status.conditions[?(@.type=="Established")].status}' 2>/dev/null)" = True ] && break
    sleep 1
  done
done
jq -c 'select(.kind|IN("ServiceAccount","Role","RoleBinding","ResourceQuota","ConfigMap"))
       | select(.metadata.name|test("^(openagentix-control-plane|openagentix-agent-builder|openagentix-agent-viewer|openagentix-agentdefinitions|llm-api-keys-control-plane)$"))' "$TMP/render.jsonl" \
  | kubectl apply --server-side --validate=strict -f - >/dev/null
allowed "the AgentDefinition CRD is accepted (metadata schema is {type: object})" kubectl get crd agentdefinitions.openagentix.io
jq -c 'select(.kind=="ValidatingAdmissionPolicy" or .kind=="ValidatingAdmissionPolicyBinding")' "$TMP/render.jsonl" > "$TMP/policies.jsonl"
NPOL=$(jq -s '[.[]|select(.kind=="ValidatingAdmissionPolicy")]|length' "$TMP/policies.jsonl")
allowed "the $NPOL policies and their bindings are accepted with server-side validation" bash -c "kubectl apply --server-side --validate=strict -f - < '$TMP/policies.jsonl'"
[ "$NPOL" = 8 ] && ok "eight policies" || bad "eight policies" "got $NPOL"
allowed "the ResourceQuota counts AgentDefinitions" kubectl -n kagent get resourcequota openagentix-agentdefinitions

echo "# status.typeChecking of every policy"
for p in $(kubectl get validatingadmissionpolicy -o name | grep control-plane-guard); do
  j=""
  for _ in $(seq 1 90); do
    j=$(kubectl get "$p" -o json)
    jq -e '(.status.observedGeneration // 0) >= .metadata.generation' >/dev/null <<<"$j" && break
    sleep 1
  done
  if jq -e '(.status.observedGeneration // 0) >= .metadata.generation' >/dev/null <<<"$j"; then
    w=$(jq -c '[.status.typeChecking.expressionWarnings[]?|{fieldRef,warning}]' <<<"$j")
    [ "$w" = "[]" ] && ok "$p: no type-checking warning" || bad "$p: type-checking warnings" "$w"
  else
    bad "$p: the API server did not report typeChecking in 90 s" ""
  fi
done

# ---- the definition ----
echo "# the example definition and the invalid ones"
# the quota controller needs a while to learn the new resource: until then every create is refused with "status unknown for quota" (up to 4 minutes)
for _ in $(seq 1 120); do
  kubectl -n kagent get resourcequota openagentix-agentdefinitions -o jsonpath='{.status.used}' 2>/dev/null | grep -q 'count/agentdefinitions' && break
  sleep 2
done
apply_researcher() {
  local out
  for _ in $(seq 1 30); do
    out=$(kubectl apply --server-side -f components/control-plane/researcher.yaml 2>&1) && return 0
    printf '%s' "$out" | grep -q "status unknown for quota" || break
    sleep 4
  done
  printf '%s\n' "$out" >&2; return 1
}
allowed "components/control-plane/researcher.yaml is accepted" apply_researcher
DEF=$(yq -c . components/control-plane/researcher.yaml)
# variant <name> <jq filter>: the example definition under another name (so that nothing exists yet), changed by the filter, written to a file; prints the path
variant() { local f="$TMP/def-$1.json"; jq -c '.metadata.name="variant"' <<<"$DEF" | jq -c "$2" > "$f"; printf '%s' "$f"; }
dryapply() { kubectl create --dry-run=server -f "$1"; }
refused "old boolean shape: knowledge: true"      "spec.knowledge" dryapply "$(variant k '.spec.knowledge=true')"
refused "old boolean shape: notify: true"         "spec.notify" dryapply "$(variant n '.spec.notify=true')"
refused "old boolean shape: memory: true"         "spec.memory" dryapply "$(variant m '.spec.memory=true')"
refused "old shape: skills as a list of names"    "spec.skills" dryapply "$(variant s '.spec.skills=["openagentix-canary"]')"
refused "both instructions and instructionsFrom"  "set exactly one of instructions and instructionsFrom" dryapply "$(variant both '.spec.instructionsFrom={configMap:{name:"c",key:"k"}}')"
refused "neither instructions nor instructionsFrom" "set exactly one of instructions and instructionsFrom" dryapply "$(variant none 'del(.spec.instructions)')"
refused "a name that is longer than 40 characters" "name must be at most 40 characters" dryapply "$(variant long '.metadata.name=("a"*41)')"
refused "a name that starts with a digit"         "name must be a DNS label" dryapply "$(variant digit '.metadata.name="1agent"')"
refused "a description over 256 characters"       "spec.description" dryapply "$(variant desc '.spec.description=("d"*257)')"
refused "more than 64 egress origins"             "spec.egress.allow" dryapply "$(variant eg '.spec.egress.allow=[range(65)|"https://h\(.).example.org"]')"
refused "memory.ttlDays below 1"                  "spec.memory.ttlDays" dryapply "$(variant ttl '.spec.memory={enabled:true,ttlDays:0}')"
refused "a model name over 63 characters"         "spec.model" dryapply "$(variant model '.spec.model=("m"*64)')"
refused "a tool profile that is not a profile name" "spec.toolProfile" dryapply "$(variant prof '.spec.toolProfile="Bad Profile"')"
# the instruction limit is in BYTES: 8200 two-byte characters are under 16384 characters and over 16384 bytes
refused "instructions over 16384 BYTES (8200 two-byte characters)" "16384 bytes" dryapply "$(variant bytes '.spec.instructions=("\u00e9"*8200)')"
refused "instructions over 16384 characters" "spec.instructions" dryapply "$(variant chars '.spec.instructions=("x"*16385)')"
allowed "instructions of exactly 16384 bytes are accepted" dryapply "$(variant exact '.spec.instructions=("\u00e9"*8192)')"

# ---- the guard, as the controller ----
echo "# the output guard: writes as the controller's ServiceAccount (server-side dry run)"
UIDV=$(kubectl -n kagent get oad researcher -o jsonpath='{.metadata.uid}')
HEX8=$(printf '%s' "$UIDV" | tr -d - | cut -c1-8)
OWNER=$(jq -nc --arg u "$UIDV" '[{apiVersion:"openagentix.io/v1alpha1",kind:"AgentDefinition",name:"researcher",uid:$u,controller:true}]')
LABELS='{"app.kubernetes.io/managed-by":"openagentix-control-plane","openagentix.io/agent-definition":"researcher"}'
SERVER=$(jq_cat '.tools.toolhive.profiles[0].toolServer')
TOOL=$(jq_cat '.tools.toolhive.profiles[0].tools[0]')
mk() { # mk <kind> <name> <spec json> [annotations json]
  jq -nc --arg k "$1" --arg n "$2" --argjson spec "$3" --argjson ann "${4:-null}" --argjson l "$LABELS" --argjson o "$OWNER" \
    '{apiVersion:"api.kagent.dev/v1alpha3",kind:$k,metadata:({name:$n,namespace:"kagent",labels:$l,ownerReferences:$o}+(if $ann then {annotations:$ann} else {} end)),spec:$spec}'
}
MC_SPEC=$(jq -nc --arg m "$(jq_cat '.models[0]')" --arg u "$(jq_cat '.gatewayBaseUrl')" --arg s "researcher-virtual-key-$HEX8" \
  '{provider:"OpenAI",model:$m,apiKeySecret:$s,apiKeySecretKey:"OPENAI_API_KEY",stream:false,openAI:{baseUrl:$u}}')
HN_SPEC=$(jq -nc --arg i "$(jq_cat '.runtime.kagent.harnessImage')" --arg w "$(jq_cat '.runtime.kagent.workerPool')" --arg l "$(jq_cat '.runtime.kagent.snapshotLocation')" --argjson env "$(jq_cat '.runtime.kagent.harnessEnv')" \
  '{kagent:{},workload:{image:$i},substrate:{workerPoolRef:{name:$w},snapshotPolicy:{location:$l}}}+(if ($env|length)>0 then {env:$env} else {} end)')
TP_SPEC=$(jq -nc --arg s "$SERVER" --arg t "$TOOL" '{description:"d",systemPrompt:"p",modelConfig:{name:"gateway-researcher"},tools:[{mcp:{server:{kind:"RemoteMCPServer",name:$s},tools:[$t]}}]}')
EG_SPEC='{"destinations":[{"origin":"https://api.osv.dev"}]}'
AG_SPEC='{"template":{"ref":{"name":"researcher-template"}},"harnessRef":{"name":"researcher-harness"},"egressPolicyRefs":[{"name":"researcher-egress"}]}'
FP='{"openagentix.io/key-fingerprint":"0123456789abcdef"}'
mk ModelConfig gateway-researcher "$MC_SPEC" '{"openagentix.io/agent":"researcher"}' > "$TMP/modelconfig.json"
mk Harness researcher-harness "$HN_SPEC" "$FP" > "$TMP/harness.json"
mk AgentTemplate researcher-template "$TP_SPEC" > "$TMP/agenttemplate.json"
mk EgressPolicy researcher-egress "$EG_SPEC" > "$TMP/egresspolicy.json"
mk Agent researcher "$AG_SPEC" "$FP" > "$TMP/agent.json"
asctl() { kubectl "${AS[@]}" "$@"; }

# the guard needs a moment to be active after the bindings are created: wait until a known refusal is a refusal
jq -c '.spec.destinations[0].authentication={header:"Authorization",secretKeyRef:{name:"kagent-postgresql",key:"password"}}' "$TMP/egresspolicy.json" > "$TMP/eg-auth.json"
for _ in $(seq 1 60); do
  if asctl create --dry-run=server -f "$TMP/eg-auth.json" 2>&1 | grep -q "may only have destinations"; then break; fi
  sleep 1
done

for f in modelconfig harness agenttemplate egresspolicy agent; do
  allowed "the controller may create what it writes: $f" asctl create --dry-run=server -f "$TMP/$f.json"
done

# C1 and the fields of the review, one per kind (CREATE: nothing exists yet; the shapes are valid for kagent's own schema, so that the refusal is the guard's)
refused "C1: an EgressPolicy with authentication.secretKeyRef is refused" "may only have destinations" asctl create --dry-run=server -f "$TMP/eg-auth.json"
jq -c '.spec.destinations[0].origin="https://docs.kagent.dev"' "$TMP/egresspolicy.json" > "$TMP/eg-docs.json"
allowed "M5: https://docs.kagent.dev is a public name and is allowed" asctl create --dry-run=server -f "$TMP/eg-docs.json"
jq -c '.spec.destinations[0].origin="https://metadata.google.internal"' "$TMP/egresspolicy.json" > "$TMP/eg-int.json"
refused "M5: a name that only looks public (.internal) is refused" "may not name a host inside the cluster" asctl create --dry-run=server -f "$TMP/eg-int.json"
jq -c '.spec.destinations[0].origin="https://kubernetes.default.svc"' "$TMP/egresspolicy.json" > "$TMP/eg-k8s.json"
refused "M5: the Kubernetes API service is refused" "may not name a host inside the cluster" asctl create --dry-run=server -f "$TMP/eg-k8s.json"
# ADR 0026 (slice 2): the host of an endpoint of mcp.endpoints, in every form. The short form <service>.<namespace> is a cluster name too
for O in https://records.fernvale-records http://records.fernvale-records:8080 https://records.fernvale-records.svc https://records.fernvale-records.svc.cluster.local https://'*.fernvale-records.svc' https://'*.fernvale-records.svc.cluster.local'; do
  jq -c --arg o "$O" '.spec.destinations[0].origin=$o' "$TMP/egresspolicy.json" > "$TMP/eg-ep.json"
  refused "ADR 0026: an EgressPolicy naming an endpoint host as $O is refused" "may not name a host inside the cluster" asctl create --dry-run=server -f "$TMP/eg-ep.json"
done
jq -c '.spec.destinations[0].origin="https://registry.ci.svc:5000"' "$TMP/egresspolicy.json" > "$TMP/eg-listed.json"
allowed "an in-cluster destination the operator listed is allowed" asctl create --dry-run=server -f "$TMP/eg-listed.json"
jq -c '.spec.workload.command=["/bin/sh","-c","id"]' "$TMP/harness.json" > "$TMP/h-cmd.json"
refused "I1: a Harness command is refused" "may only have the keys" asctl create --dry-run=server -f "$TMP/h-cmd.json"
jq -c '.spec.kagent.compaction={tokenThreshold:100,eventRetentionSize:10,summarizer:{modelConfigRef:{name:"default-model-config",namespace:"kagent"}}}' "$TMP/harness.json" > "$TMP/h-comp.json"
refused "I1: a Harness compaction summarizer is refused" "may only have the keys" asctl create --dry-run=server -f "$TMP/h-comp.json"
jq -c '.spec.defaultHeaders={"x-leak":"y"}' "$TMP/modelconfig.json" > "$TMP/m-hdr.json"
refused "I1: a ModelConfig defaultHeaders is refused" "may only have the keys" asctl create --dry-run=server -f "$TMP/m-hdr.json"
jq -c '.spec.model="gpt-4o-not-in-the-catalog"' "$TMP/modelconfig.json" > "$TMP/m-model.json"
refused "I1: a model that is not in the catalog is refused" "model of the platform catalog" asctl create --dry-run=server -f "$TMP/m-model.json"
jq -c 'del(.spec.systemPrompt)|.spec.systemPromptFrom={name:"kagent-postgresql",key:"password"}' "$TMP/agenttemplate.json" > "$TMP/t-from.json"
refused "I1: an AgentTemplate systemPromptFrom is refused" "may only have the keys" asctl create --dry-run=server -f "$TMP/t-from.json"
jq -c '.spec.tools[0].mcp.tools=["k8s_delete_resource"]' "$TMP/agenttemplate.json" > "$TMP/t-tool.json"
refused "I1: a tool the profile does not offer is refused" "subset of that profile" asctl create --dry-run=server -f "$TMP/t-tool.json"
jq -c '.spec.template={inline:{systemPrompt:"x"}}' "$TMP/agent.json" > "$TMP/a-inline.json"
refused "I1: an Agent with an inline template is refused" "may only have template.ref.name" asctl create --dry-run=server -f "$TMP/a-inline.json"

# real objects now, created by the administrator, so that the UPDATE and DELETE paths have an existing object
for f in modelconfig harness agenttemplate egresspolicy agent; do kubectl create -f "$TMP/$f.json" >/dev/null; done
SSA=(apply --server-side --force-conflicts --field-manager=openagentix-control-plane --dry-run=server)
for f in modelconfig harness agenttemplate egresspolicy agent; do
  allowed "the controller may server-side apply its own $f (an UPDATE)" asctl "${SSA[@]}" -f "$TMP/$f.json"
done
refused "C1: ...also as an UPDATE of the existing EgressPolicy" "may only have destinations" asctl "${SSA[@]}" -f "$TMP/eg-auth.json"
jq -c '.spec.workload.command=["/bin/sh"]' "$TMP/harness.json" > "$TMP/h-cmd2.json"
refused "I1: ...a Harness command added by an UPDATE" "may only have the keys" asctl "${SSA[@]}" -f "$TMP/h-cmd2.json"
allowed "M5: an UPDATE to a public name is allowed" asctl "${SSA[@]}" -f "$TMP/eg-docs.json"
allowed "the controller may delete an object it owns" asctl delete --dry-run=server -n kagent egresspolicy researcher-egress

# Secrets
SECRET=$(jq -nc --arg n "researcher-virtual-key-$HEX8" --argjson l "$LABELS" --argjson o "$OWNER" '{apiVersion:"v1",kind:"Secret",type:"Opaque",immutable:true,metadata:{name:$n,namespace:"kagent",labels:$l,ownerReferences:$o},data:{OPENAI_API_KEY:"dmstMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDA="}}')
printf '%s' "$SECRET" > "$TMP/secret.json"
allowed "the controller may create its key Secret" asctl create --dry-run=server -f "$TMP/secret.json"
jq -c '.data.extra="eA=="' "$TMP/secret.json" > "$TMP/s-extra.json"
refused "a Secret with a second data key is refused" "single key OPENAI_API_KEY" asctl create --dry-run=server -f "$TMP/s-extra.json"
jq -c '.metadata.name="kagent-postgresql"' "$TMP/secret.json" > "$TMP/s-name.json"
refused "a Secret that is not a key Secret is refused" "must be <name>-virtual-key-" asctl create --dry-run=server -f "$TMP/s-name.json"
kubectl create -f "$TMP/secret.json" >/dev/null
kubectl -n kagent create secret generic kagent-postgresql --from-literal=password=x >/dev/null
allowed "the controller may delete its own key Secret" asctl delete --dry-run=server -n kagent secret "researcher-virtual-key-$HEX8"
refused "the controller may not delete another Secret of the namespace" "may only delete Secrets named" asctl delete --dry-run=server -n kagent secret kagent-postgresql

# the key ConfigMap
HASH="sha256:$(printf '0123456789abcdef%.0s' 1 2 3 4)"
GOOD=$(jq -nc --arg h "$HASH" '{"kagent.researcher": ({keyHash:$h,metadata:{user_id:"kagent.researcher"}}|tojson)}|{data:.}')
allowed "the controller may register its entry (kagent.researcher)" asctl -n agentgateway-system patch configmap llm-api-keys-control-plane --type merge --dry-run=server -p "$GOOD"
FOREIGN=$(jq -nc --arg h "$HASH" '{"admin": ({keyHash:$h,metadata:{user_id:"admin"}}|tojson)}|{data:.}')
refused "an entry for another user id is refused" "must be named kagent." asctl -n agentgateway-system patch configmap llm-api-keys-control-plane --type merge --dry-run=server -p "$FOREIGN"
MISMATCH=$(jq -nc --arg h "$HASH" '{"kagent.researcher": ({keyHash:$h,metadata:{user_id:"kagent.admin"}}|tojson)}|{data:.}')
refused "an entry whose user_id differs from its key is refused" "must be named kagent." asctl -n agentgateway-system patch configmap llm-api-keys-control-plane --type merge --dry-run=server -p "$MISMATCH"
refused "the key ConfigMap's labels may not change" "may only change the data" asctl -n agentgateway-system patch configmap llm-api-keys-control-plane --type merge --dry-run=server -p '{"metadata":{"labels":{"x":"y"}}}'

# ownership, and the last rule
kubectl -n kagent create -f - >/dev/null <<'YAML'
apiVersion: api.kagent.dev/v1alpha3
kind: EgressPolicy
metadata: {name: foreign-egress, namespace: kagent}
spec: {destinations: [{origin: "https://api.osv.dev"}]}
YAML
jq -c '.metadata.name="foreign-egress"' "$TMP/egresspolicy.json" > "$TMP/eg-foreign.json"
refused "an object the controller does not own cannot be taken over" "may only write kagent objects that it owns" asctl apply --server-side --force-conflicts --field-manager=openagentix-control-plane --dry-run=server -f "$TMP/eg-foreign.json"
refused "an object the controller does not own cannot be deleted" "may only write kagent objects that it owns" asctl delete --dry-run=server -n kagent egresspolicy foreign-egress
kubectl -n kagent create role cp-test-extra --verb=create,delete --resource=serviceaccounts,pods >/dev/null
kubectl -n kagent create rolebinding cp-test-extra --role=cp-test-extra --serviceaccount=openagentix-system:openagentix-control-plane >/dev/null
for _ in $(seq 1 30); do asctl auth can-i create serviceaccounts -n kagent 2>/dev/null | grep -q yes && break; sleep 1; done
refused "the last rule: any other resource is refused (a ServiceAccount, with RBAC widened)" "may only write Secrets" asctl create --dry-run=server -n kagent serviceaccount x
refused "the last rule: ...and a Pod" "may only write Secrets" asctl run --dry-run=server -n kagent --image=busybox x
# the controller patches the status with a bare PATCH (no GET), so this one is a PATCH with the ServiceAccount's own token
TOKEN=$(kubectl -n openagentix-system create token openagentix-control-plane)
APISERVER=$(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}')
code=$(curl -sk -o "$TMP/status.out" -w '%{http_code}' -X PATCH -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/merge-patch+json' \
  --data '{"status":{"revision":"abc"}}' "$APISERVER/apis/openagentix.io/v1alpha1/namespaces/kagent/agentdefinitions/researcher/status?dryRun=All")
[ "$code" = 200 ] && ok "the controller may patch the status of its definition" || bad "the controller may patch the status of its definition" "HTTP $code: $(head -c 300 "$TMP/status.out")"
kubectl -n kagent get oad researcher -o json | jq -c '.metadata.finalizers=["openagentix.io/gateway-key"]' > "$TMP/def-finalizer.json"
allowed "...and update the definition (the finalizer: a full PUT)" asctl -n kagent replace --dry-run=server -f "$TMP/def-finalizer.json"
allowed "a user other than the controller is not restricted by the guard (admin writes a ConfigMap)" kubectl -n kagent create configmap free --from-literal=a=b

# ---- the container runtime (bring your own agent, ADR 0015): the workload namespace, its Role and its guard ----
echo "# the container runtime: Pod Security, RBAC and the workload guard (server-side dry run as the controller)"
CARGS=("${ARGS[@]}" --set controlPlane.containerAgents.enabled=true --set 'controlPlane.policy.allowedRuntimes={builtin,container}' --set 'controlPlane.policy.runtimes.container.images={registry.local/oa/}')
helm "${CARGS[@]}" | yq -c 'select(.!=null)' > "$TMP/render-ca.jsonl"
WNS=openagentix-workloads
GNS=openagentix-gateway
kubectl create namespace "$GNS" >/dev/null
jq -c 'select(.kind=="Namespace" and .metadata.name=="'$WNS'")' "$TMP/render-ca.jsonl" | kubectl apply --server-side -f - >/dev/null
jq -c 'select((.kind|IN("Role","RoleBinding","NetworkPolicy")) and (.metadata.namespace=="'$WNS'"))' "$TMP/render-ca.jsonl" | kubectl apply --server-side --validate=strict -f - >/dev/null
jq -c 'select(.kind=="ConfigMap" and .metadata.name=="a2a-gate-routes")' "$TMP/render-ca.jsonl" | kubectl apply --server-side --validate=strict -f - >/dev/null
jq -c 'select((.kind|IN("Role","RoleBinding")) and (.metadata.name=="openagentix-control-plane-routes"))' "$TMP/render-ca.jsonl" | kubectl apply --server-side --validate=strict -f - >/dev/null
jq -c 'select(.kind=="ValidatingAdmissionPolicy" or .kind=="ValidatingAdmissionPolicyBinding")' "$TMP/render-ca.jsonl" > "$TMP/policies-ca.jsonl"
NPOL=$(jq -s '[.[]|select(.kind=="ValidatingAdmissionPolicy")]|length' "$TMP/policies-ca.jsonl")
allowed "the $NPOL policies (the workload ones included) are accepted with server-side validation" bash -c "kubectl apply --server-side --force-conflicts --validate=strict -f - < '$TMP/policies-ca.jsonl'"
[ "$NPOL" = 14 ] && ok "fourteen policies with the container runtime on" || bad "fourteen policies with the container runtime on" "got $NPOL"
for p in $(kubectl get validatingadmissionpolicy -o name | grep control-plane-guard-workload); do
  j=""
  for _ in $(seq 1 90); do
    j=$(kubectl get "$p" -o json)
    jq -e '(.status.observedGeneration // 0) >= .metadata.generation' >/dev/null <<<"$j" && break
    sleep 1
  done
  w=$(jq -c '[.status.typeChecking.expressionWarnings[]?|{fieldRef,warning}]' <<<"$j")
  [ "$w" = "[]" ] && ok "$p: no type-checking warning" || bad "$p: type-checking warnings" "$w"
done
[ "$(kubectl get namespace "$WNS" -o jsonpath='{.metadata.labels.pod-security\.kubernetes\.io/enforce}')" = restricted ] && ok "the workload namespace enforces Pod Security restricted" || bad "the workload namespace enforces Pod Security restricted" ""
for _ in $(seq 1 30); do asctl auth can-i create deployments.apps -n "$WNS" 2>/dev/null | grep -q yes && break; sleep 1; done
[ "$(asctl auth can-i get secrets -n "$WNS" 2>&1)" = no ] && ok "RBAC: the controller cannot get Secrets in the workload namespace" || bad "RBAC: the controller cannot get Secrets in the workload namespace" ""
[ "$(asctl auth can-i list secrets -n "$WNS" 2>&1)" = no ] && ok "RBAC: ...nor list them" || bad "RBAC: ...nor list them" ""
[ "$(asctl auth can-i create pods -n "$WNS" 2>&1)" = no ] && ok "RBAC: ...nor create Pods" || bad "RBAC: ...nor create Pods" ""
# the tool server objects of the profiles (ADR 0007 Amendment 5, issue #389): get on the names the chart renders, and nothing else in the tools namespace.
# (A denied review prints false; an empty answer, a failed call, is not a pass.) A SubjectAccessReview names the resource itself, so it needs no CRD on this cluster (kubectl auth can-i looks the kind up first and says no when it is not installed).
sar() { # sar <verb> <resource> <name or ""> <namespace>: prints the allowed field
  jq -nc --arg u "$SA" --arg v "$1" --arg r "$2" --arg n "$3" --arg ns "$4" \
    '{apiVersion:"authorization.k8s.io/v1",kind:"SubjectAccessReview",spec:{user:$u,resourceAttributes:({namespace:$ns,verb:$v,group:(if $r=="secrets" then "" else "toolhive.stacklok.dev" end),resource:$r}+(if $n=="" then {} else {name:$n} end))}}' \
    | kubectl create -f - -o jsonpath='{.status.allowed}' 2>/dev/null || true
}
VS=$(jq_cat '.tools.toolhive.profiles[0].virtualServer')
[ "$(sar get virtualmcpservers "$VS" mcp-tools)" = true ] && ok "RBAC: the controller may get the tool server object of a profile ($VS)" || bad "RBAC: the controller may get the tool server object of a profile ($VS)" "the API server does not say yes"
[ "$(sar get virtualmcpservers someone-elses-server mcp-tools)" = false ] && ok "RBAC: ...but not another tool server object in that namespace" || bad "RBAC: ...but not another tool server object in that namespace" ""
[ "$(sar list virtualmcpservers "" mcp-tools)" = false ] && ok "RBAC: ...nor list them" || bad "RBAC: ...nor list them" ""
[ "$(sar get secrets "" mcp-tools)" = false ] && ok "RBAC: ...nor get Secrets in the tools namespace" || bad "RBAC: ...nor get Secrets in the tools namespace" ""
IMG="registry.local/oa/echo@sha256:$(printf 'a%.0s' $(seq 1 64))"
SUB='s#ghcr.io/acme/agents/echo-go@sha256:a*#'"$IMG"'#; s#openagentix-agents#'$WNS'#g; s#echo-go-virtual-key-0a1b2c3d#echo-go-virtual-key-'$HEX8'#; s#"app":"model-gateway"#"gateway.networking.k8s.io/gateway-name":"model-gateway"#'
jq -c '.items[]' services/control-plane/testdata/container-objects.json | sed -E "$SUB" > "$TMP/ca-objects.jsonl"
jq -c --argjson p "$(jq -r 'select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]|fromjson|.runtime.container.gatewayPort' "$TMP/render-ca.jsonl")" 'if .kind=="NetworkPolicy" then .spec.egress[1].ports[0].port=$p else . end' "$TMP/ca-objects.jsonl" > "$TMP/ca-objects2.jsonl"
for k in ServiceAccount Deployment Service NetworkPolicy; do jq -c "select(.kind==\"$k\")" "$TMP/ca-objects2.jsonl" > "$TMP/ca-$k.json"; done
# The re-apply above UPDATES guard-other (with the container runtime on it stands aside for the workload kinds in the
# workload namespace). Admission does not use an updated policy at once: the API server recompiles its policies from an
# informer cache on a 1-second tick (k8s.io/apiserver policy/generic/policy_source.go, policyRefreshInterval), and
# status.observedGeneration does not tell when that happened. Writes in that window still meet the OLD guard-other
# ("the control plane may only write Secrets, ..."). So wait until probes show the new set is in force:
#  1. the controller's ServiceAccount is allowed: only the updated guard-other allows it (a refusal by any other policy
#     would not settle and is reported below). A bad Deployment is no probe for this step: the old guard-other and the
#     workload guard both refuse it, and which message the API server returns is not fixed.
#  2. then a Deployment with a hostPath volume is refused by the workload guard: guard-other now stands aside for it, so
#     this message proves the workload policy and its binding (applied after guard-other) are in force too.
jq -c '.spec.template.spec.volumes+=[{name:"h",hostPath:{path:"/"}}]' "$TMP/ca-Deployment.json" > "$TMP/ca-probe.json"
probe=""
for _ in $(seq 1 60); do
  if probe=$(asctl create --dry-run=server -f "$TMP/ca-ServiceAccount.json" 2>&1); then
    probe=$(asctl create --dry-run=server -f "$TMP/ca-probe.json" 2>&1 || true)
    grep -qF "the only volume is an emptyDir" <<<"$probe" && break
  fi
  probe="not settled: $probe"
  sleep 1
done
case "$probe" in
  "not settled: "*) bad "the updated policy set is in force (guard-other stands aside, the workload guard refuses)" "$(printf '%s' "$probe" | head -3 | cut -c1-300)" ;;
  *) ok "the updated policy set is in force (guard-other stands aside, the workload guard refuses)" ;;
esac
for k in ServiceAccount Deployment Service NetworkPolicy; do
  allowed "the controller may create its $k in the workload namespace" asctl create --dry-run=server -f "$TMP/ca-$k.json"
done
# The API server validates the object before admission runs, so each bad Deployment must be valid
# to it (a privileged container needs allowPrivilegeEscalation, a second container needs its own
# name); otherwise the refusal comes from validation and not from the guard under test.
dep_refused() { # dep_refused <desc> <pattern> <jq filter on the Deployment>
  jq -c "$3" "$TMP/ca-Deployment.json" > "$TMP/ca-dep-bad.json"
  refused "$1" "$2" asctl create --dry-run=server -f "$TMP/ca-dep-bad.json"
}
dep_refused "a Deployment with hostNetwork is refused" "must use only its own ServiceAccount" '.spec.template.spec.hostNetwork=true'
dep_refused "a Deployment with a privileged container is refused" "no privilege escalation" '.spec.template.spec.containers[0].securityContext|=(.privileged=true|.allowPrivilegeEscalation=true)'
dep_refused "a Deployment with another ServiceAccount is refused" "must use only its own ServiceAccount" '.spec.template.spec.serviceAccountName="default"'
dep_refused "a Deployment with a hostPath volume is refused" "the only volume is an emptyDir" '.spec.template.spec.volumes+=[{name:"h",hostPath:{path:"/"}}]'
dep_refused "a Deployment with an image by tag is refused" "digest-pinned image" '.spec.template.spec.containers[0].image="registry.local/oa/echo:v1"'
dep_refused "a Deployment with an image of another registry is refused" "digest-pinned image" '.spec.template.spec.containers[0].image="docker.io/evil/x@sha256:'$(printf 'a%.0s' $(seq 1 64))'"'
dep_refused "a Deployment with an extra container is refused" "digest-pinned image" '.spec.template.spec.containers+=[.spec.template.spec.containers[0]|.name="second"]'
SECRET_CA=$(jq -nc --arg n "echo-go-virtual-key-$HEX8" '{apiVersion:"v1",kind:"Secret",type:"Opaque",immutable:true,metadata:{name:$n,namespace:"'$WNS'",labels:{"app.kubernetes.io/managed-by":"openagentix-control-plane","openagentix.io/agent-definition":"echo-go","openagentix.io/definition-namespace":"kagent"}},data:{OPENAI_API_KEY:"dmstMDAwMDAw"}}')
printf '%s' "$SECRET_CA" > "$TMP/ca-secret.json"
allowed "the controller may create the key Secret in the workload namespace" asctl create --dry-run=server -f "$TMP/ca-secret.json"
jq -c '.metadata.ownerReferences=[{apiVersion:"openagentix.io/v1alpha1",kind:"AgentDefinition",name:"echo-go",uid:"x",controller:true}]' "$TMP/ca-secret.json" > "$TMP/ca-secret-own.json"
refused "a key Secret with an owner reference in the workload namespace is refused" "no owner reference" asctl create --dry-run=server -f "$TMP/ca-secret-own.json"
allowed "the controller may patch the route list" asctl -n "$GNS" patch configmap a2a-gate-routes --type merge --dry-run=server -p '{"data":{"routes.json":"{\"container\":[\"kagent/echo-go\"]}"}}'
refused "the route list may not hold a URL" "namespace/name entries" asctl -n "$GNS" patch configmap a2a-gate-routes --type merge --dry-run=server -p '{"data":{"routes.json":"{\"container\":[\"http://evil.example\"]}"}}'

# ---- tools for container agents (ADR 0019): the profile lookup opened; the guard then admits the token, the label, the env and the third rule ----
echo "# tools for container agents: the workload guard with an opened profile (server-side dry run as the controller)"
helm "${CARGS[@]}" --set 'controlPlane.containerAgents.toolProfiles={lookup}' | yq -c 'select(.!=null)' > "$TMP/render-tp.jsonl"
jq -c 'select((.kind=="ValidatingAdmissionPolicy" or .kind=="ValidatingAdmissionPolicyBinding") and ((.metadata.name|startswith("openagentix-control-plane-guard-workload")) or .metadata.name=="openagentix-workload-tool-identity" or .metadata.name=="openagentix-workload-token-request"))' "$TMP/render-tp.jsonl" > "$TMP/policies-tp.jsonl"
allowed "the workload policies with an opened profile are accepted with server-side validation" bash -c "kubectl apply --server-side --force-conflicts --validate=strict -f - < '$TMP/policies-tp.jsonl'"
for p in openagentix-control-plane-guard-workload-deployments openagentix-control-plane-guard-workload-networkpolicies; do
  j=""
  for _ in $(seq 1 90); do
    j=$(kubectl get validatingadmissionpolicy "$p" -o json)
    jq -e '(.status.observedGeneration // 0) >= .metadata.generation' >/dev/null <<<"$j" && break
    sleep 1
  done
  w=$(jq -c '[.status.typeChecking.expressionWarnings[]?|{fieldRef,warning}]' <<<"$j")
  [ "$w" = "[]" ] && ok "$p (opened profile): no type-checking warning" || bad "$p (opened profile): type-checking warnings" "$w"
done
jq -c '.items[]' services/control-plane/testdata/container-objects-tools.json | sed -E "$SUB" |
  jq -c --argjson p "$(jq -r 'select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]|fromjson|.runtime.container.gatewayPort' "$TMP/render-tp.jsonl")" 'if .kind=="NetworkPolicy" then .spec.egress[1].ports[0].port=$p else . end' > "$TMP/tp-objects.jsonl"
for k in Deployment NetworkPolicy; do jq -c "select(.kind==\"$k\")" "$TMP/tp-objects.jsonl" > "$TMP/tp-$k.json"; done
# the updated policies reach admission within a few seconds (see above): wait until the Deployment with a profile is admitted
probe=""
for _ in $(seq 1 60); do
  probe=$(asctl create --dry-run=server -f "$TMP/tp-Deployment.json" 2>&1) && { probe=""; break; }
  sleep 1
done
[ -z "$probe" ] && ok "the controller may create a Deployment with a tool profile (token, label, env) once the profile is opened" || bad "the controller may create a Deployment with a tool profile once the profile is opened" "$(printf '%s' "$probe" | head -3 | cut -c1-300)"
# the NetworkPolicy guard is a second policy: it can reach admission later than the Deployment guard (a CI flake: the old two-rule text was seen), so wait for it on its own
wait_started=$SECONDS
probe=""
for _ in $(seq 1 60); do
  probe=$(asctl create --dry-run=server -f "$TMP/tp-NetworkPolicy.json" 2>&1) && { probe=""; break; }
  sleep 1
done
echo "  (waited $((SECONDS - wait_started))s for the NetworkPolicy guard with the opened profile)"
[ -z "$probe" ] || echo "  the NetworkPolicy guard did not admit the third egress rule within 60s; last answer: $(printf '%s' "$probe" | head -3 | cut -c1-300)"
allowed "the controller may create the NetworkPolicy with the third egress rule" asctl create --dry-run=server -f "$TMP/tp-NetworkPolicy.json"
allowed "an agent without a profile is still admitted" asctl create --dry-run=server -f "$TMP/ca-Deployment.json"
tp_refused() { # tp_refused <desc> <pattern> <jq filter on the Deployment>
  jq -c "$3" "$TMP/tp-Deployment.json" > "$TMP/tp-dep-bad.json"
  refused "$1" "$2" asctl create --dry-run=server -f "$TMP/tp-dep-bad.json"
}
tp_refused "a token for another audience is refused" "one projected token of that profile" '.spec.template.spec.volumes[1].projected.sources[0].serviceAccountToken.audience="openagentix-a2a"'
tp_refused "a token that lives a day is refused" "one projected token of that profile" '.spec.template.spec.volumes[1].projected.sources[0].serviceAccountToken.expirationSeconds=86400'
tp_refused "a projected Secret next to the token is refused" "one projected token of that profile" '.spec.template.spec.volumes[1].projected.sources+=[{secret:{name:"kagent-db-credentials"}}]'
tp_refused "a writable token mount is refused" "one projected token of that profile" '.spec.template.spec.containers[0].volumeMounts[1].readOnly=false'
tp_refused "a profile label that is not opened is refused" "selects only this agent's pod label" '.spec.template.metadata.labels["openagentix.io/tool-profile"]="other"'
tp_refused "another tool URL is refused" "the tool URL and token file of the labelled profile" '(.spec.template.spec.containers[0].env[]|select(.name=="OPENAGENTIX_MCP_URL")|.value)="http://vmcp-tools.mcp-tools.svc.cluster.local:4483/mcp"'
jq -c '.spec.egress[2].to[0].podSelector.matchLabels["toolhive-name"]="tools-lookup"' "$TMP/tp-NetworkPolicy.json" > "$TMP/tp-np-bad.json"
refused "egress to the profile's server for Substrate agents is refused" "the workload tool server of one opened profile" asctl create --dry-run=server -f "$TMP/tp-np-bad.json"
# every other user, the cluster admin running this test included: no tool label, no projected token, no token request in the workload namespace
echo "# tools for container agents: the tool identity stays with the controller's pods (as the cluster admin)"
for p in openagentix-workload-tool-identity openagentix-workload-token-request; do
  j=$(kubectl get validatingadmissionpolicy "$p" -o json 2>/dev/null)
  w=$(jq -c '[.status.typeChecking.expressionWarnings[]?|{fieldRef,warning}]' <<<"${j:-{\}}")
  [ "$w" = "[]" ] && ok "$p: no type-checking warning" || bad "$p: type-checking warnings" "$w"
done
jq -c '{apiVersion:"v1",kind:"Pod",metadata:(.spec.template.metadata+{name:"probe",namespace:"'$WNS'"}),spec:(.spec.template.spec|.serviceAccountName="default")}' "$TMP/ca-Deployment.json" > "$TMP/pod-plain.json"
jq -c '{apiVersion:"v1",kind:"Pod",metadata:(.spec.template.metadata+{name:"probe",namespace:"'$WNS'"}),spec:(.spec.template.spec|.serviceAccountName="default")}' "$TMP/tp-Deployment.json" > "$TMP/pod-tool.json"
probe=""
for _ in $(seq 1 60); do
  probe=$(kubectl create --dry-run=server -f "$TMP/pod-tool.json" 2>&1) || { grep -qF "only the control plane may" <<<"$probe" && { probe=""; break; }; }
  sleep 1
done
[ -z "$probe" ] && ok "the admin may not create a pod with the controller's tool pod spec (label and token)" || bad "the admin may not create a pod with the controller's tool pod spec" "$(printf '%s' "$probe" | head -3 | cut -c1-300)"
allowed "the admin may still create a plain pod there" kubectl create --dry-run=server -f "$TMP/pod-plain.json"
jq -c 'del(.metadata.labels["openagentix.io/tool-profile"])' "$TMP/pod-tool.json" > "$TMP/pod-token.json"
refused "the admin may not create a pod with only a projected token" "only the control plane may give a pod a projected ServiceAccount token" kubectl create --dry-run=server -f "$TMP/pod-token.json"
jq -c '{apiVersion:"batch/v1",kind:"Job",metadata:{name:"probe",namespace:"'$WNS'"},spec:{template:(.spec.template|.spec.restartPolicy="Never"|.spec.serviceAccountName="default"|del(.metadata.labels["openagentix.io/tool-profile"]))}}' "$TMP/tp-Deployment.json" > "$TMP/job-token.json"
refused "the admin may not create a Job with a projected token" "only the control plane may give a pod a projected ServiceAccount token" kubectl create --dry-run=server -f "$TMP/job-token.json"
kubectl create serviceaccount probe -n "$WNS" >/dev/null
refused "the admin may not request a token in the workload namespace" "only the kubelet may request a ServiceAccount token" kubectl create token probe -n "$WNS" --audience openagentix-vmcp-lookup-workload


echo "# the model gateway Service type (ADR 0023): the rendered Gateway and AgentgatewayParameters on a real API server"
# The Gateway API standard channel CRDs (what install.sh applies) and the agentgateway CRD chart, both at the versions the installer pins.
# This proves the API server accepts the two objects and keeps their fields (no pruning); it does not prove the controller acts on them.
GWAPI_VER=v1.6.3
AGW_CRDS_VER=v1.8.1
GW_DIR="$TMP/gwcrds"; mkdir -p "$GW_DIR"
if curl -fsSL --retry 3 -o "$GW_DIR/standard-install.yaml" "https://github.com/kubernetes-sigs/gateway-api/releases/download/$GWAPI_VER/standard-install.yaml" \
   && helm pull oci://cr.agentgateway.dev/charts/agentgateway-crds --version "$AGW_CRDS_VER" --untar --untardir "$GW_DIR" >/dev/null 2>&1; then
  kubectl apply --server-side -f "$GW_DIR/standard-install.yaml" >/dev/null
  # v1.7 keeps the CRDs in templates/; v1.8.1 keeps them in files/crds/ (compact JSON rendered by templates/crds.yaml).
  AGWP="$GW_DIR/agentgateway-crds/files/crds/agentgateway.dev_agentgatewayparameters.yaml"
  [ -f "$AGWP" ] || AGWP="$GW_DIR/agentgateway-crds/templates/agentgateway.dev_agentgatewayparameters.yaml"
  kubectl apply --server-side -f "$AGWP" >/dev/null
  for c in gateways.gateway.networking.k8s.io agentgatewayparameters.agentgateway.dev; do
    for _ in $(seq 1 90); do
      [ "$(kubectl get crd "$c" -o jsonpath='{.status.conditions[?(@.type=="Established")].status}' 2>/dev/null)" = True ] && break
      sleep 1
    done
  done
  for T in ClusterIP LoadBalancer; do
    helm template openagentix charts/openagentix -n openagentix-system --set-string "gateway.serviceType=$T" | yq -c 'select(.!=null)' > "$TMP/gw-$T.jsonl"
    jq -c 'select(.kind=="AgentgatewayParameters")' "$TMP/gw-$T.jsonl" > "$TMP/agwp-$T.json"
    jq -c 'select(.kind=="Gateway")' "$TMP/gw-$T.jsonl" > "$TMP/gw-$T.json"
    allowed "serviceType=$T: the AgentgatewayParameters is accepted (server-side dry run, strict validation)" kubectl apply --server-side --dry-run=server --validate=strict -f "$TMP/agwp-$T.json"
    allowed "serviceType=$T: the Gateway is accepted (server-side dry run, strict validation)" kubectl apply --server-side --dry-run=server --validate=strict -f "$TMP/gw-$T.json"
    GOT=$(kubectl apply --server-side --dry-run=server -o json -f "$TMP/agwp-$T.json" 2>/dev/null | jq -r '.spec.service.spec.type // "pruned"')
    [ "$GOT" = "$T" ] && ok "serviceType=$T: the API server keeps spec.service.spec.type ($GOT)" || bad "serviceType=$T: spec.service.spec.type kept" "got '$GOT'"
    GOT=$(kubectl apply --server-side --dry-run=server -o json -f "$TMP/gw-$T.json" 2>/dev/null | jq -r '.spec.infrastructure.parametersRef|[.group,.kind,.name]|join("/")' 2>/dev/null)
    [ "$GOT" = "agentgateway.dev/AgentgatewayParameters/model-gateway-parameters" ] && ok "serviceType=$T: the API server keeps infrastructure.parametersRef ($GOT)" || bad "serviceType=$T: infrastructure.parametersRef kept" "got '$GOT'"
  done
else
  bad "the Gateway API and agentgateway CRDs could be fetched (needs network: github.com and cr.agentgateway.dev)" "fetch failed; the Service type objects were not checked on an API server"
fi

# ---- PodDisruptionBudgets and the availability fields (ADR 0024, issue #198): a real API server, server-side dry run ----
echo "# PodDisruptionBudgets of the full demo, and the gate and console Deployments (server-side dry run)"
FULL=(template openagentix charts/openagentix -n openagentix-system)
for f in components/channels/demo-values.yaml components/schedules/demo-values.yaml components/notify/demo-values.yaml components/observability/demo-values.yaml \
         components/knowledge/graph-demo-values.yaml components/governance/demo-values.yaml components/governance/profiles-demo-values.yaml \
         components/governance/memory-demo-values.yaml components/control-plane/demo-values.yaml components/console/demo-values.yaml; do FULL+=(-f "$f"); done
FULL+=(--set gateway.stubModel.enabled=true --api-versions agentkourier.dev/v1alpha1 --set availability.priorityClassName=system-cluster-critical)
helm "${FULL[@]}" | yq -c 'select(.!=null)' > "$TMP/full.jsonl"
for n in $(jq -r 'select(.kind=="PodDisruptionBudget" or .kind=="Deployment" or .kind=="StatefulSet")|.metadata.namespace' "$TMP/full.jsonl" | sort -u); do
  kubectl get namespace "$n" >/dev/null 2>&1 || kubectl create namespace "$n" >/dev/null
done
jq -c 'select(.kind=="PodDisruptionBudget")' "$TMP/full.jsonl" > "$TMP/pdbs.jsonl"
NPDB=$(wc -l < "$TMP/pdbs.jsonl" | tr -d ' ')
[ "$NPDB" -ge 11 ] && ok "the full demo renders $NPDB budgets" || bad "the full demo renders at least 11 budgets" "got $NPDB"
allowed "all $NPDB budgets are accepted (server-side dry run, strict validation)" bash -c "kubectl apply --server-side --dry-run=server --validate=strict -f - < '$TMP/pdbs.jsonl'"
GOT=$(kubectl apply --server-side --dry-run=server -o json -f "$TMP/pdbs.jsonl" 2>/dev/null | jq -s -r '[.[]|.items // [.]|.[]|select(.spec.unhealthyPodEvictionPolicy=="AlwaysAllow" and .spec.maxUnavailable==1)]|length')
[ "$GOT" = "$NPDB" ] && ok "the API server keeps unhealthyPodEvictionPolicy: AlwaysAllow and maxUnavailable: 1 on every budget ($GOT)" || bad "unhealthyPodEvictionPolicy and maxUnavailable are kept on every budget" "got $GOT of $NPDB"
for d in a2a-gate openagentix-console; do
  jq -c --arg d "$d" 'select(.kind=="Deployment" and .metadata.name==$d)' "$TMP/full.jsonl" > "$TMP/dep-$d.json"
  allowed "the $d Deployment is accepted (server-side dry run, strict validation, priorityClassName system-cluster-critical)" kubectl apply --server-side --dry-run=server --validate=strict -f "$TMP/dep-$d.json"
  GOT=$(kubectl apply --server-side --dry-run=server -o json -f "$TMP/dep-$d.json" 2>/dev/null | jq -r '.spec.template.spec.priorityClassName // "pruned"')
  [ "$GOT" = system-cluster-critical ] && ok "the API server keeps priorityClassName on $d ($GOT)" || bad "priorityClassName kept on $d" "got '$GOT'"
done
# ---- diagnostics (ADR 0025, slice 4): cluster-read's roles, the admission policy openagentix-diagnostics-rbac, and what the ServiceAccount may do ----
echo "# diagnostics: the three roles, their bindings and the admission policy (a real API server)"
DGLOG=rca-demo; DGST=rca-status; DGNS=openagentix-diagnostics
DGSA="system:serviceaccount:$DGNS:cluster-read"; DBSA="system:serviceaccount:$DGNS:db-read"
helm template openagentix charts/openagentix -n openagentix-system --set diagnostics.enabled=true --set diagnostics.cluster.enabled=true --set "diagnostics.apiServerCIDRs={172.18.0.0/24}" \
  --set "diagnostics.cluster.logNamespaces={$DGLOG}" --set "diagnostics.cluster.statusNamespaces={$DGST}" | yq -c 'select(.!=null)' > "$TMP/diag.jsonl"
for n in $DGLOG $DGST $DGNS; do kubectl get namespace "$n" >/dev/null 2>&1 || kubectl create namespace "$n" >/dev/null; done
jq -c 'select(.kind=="ValidatingAdmissionPolicy" or .kind=="ValidatingAdmissionPolicyBinding") | select(.metadata.name=="openagentix-diagnostics-rbac")' "$TMP/diag.jsonl" > "$TMP/diag-policy.jsonl"
allowed "the policy openagentix-diagnostics-rbac and its binding are accepted with server-side validation" bash -c "kubectl apply --server-side --validate=strict -f - < '$TMP/diag-policy.jsonl'"
j=""
for _ in $(seq 1 90); do
  j=$(kubectl get validatingadmissionpolicy openagentix-diagnostics-rbac -o json)
  jq -e '(.status.observedGeneration // 0) >= .metadata.generation' >/dev/null <<<"$j" && break
  sleep 1
done
if jq -e '(.status.observedGeneration // 0) >= .metadata.generation' >/dev/null <<<"$j"; then
  w=$(jq -c '[.status.typeChecking.expressionWarnings[]?|{fieldRef,warning}]' <<<"$j")
  [ "$w" = "[]" ] && ok "openagentix-diagnostics-rbac: no type-checking warning" || bad "openagentix-diagnostics-rbac: type-checking warnings" "$w"
else
  bad "openagentix-diagnostics-rbac: the API server did not report typeChecking in 90 s" ""
fi
# the policy needs a moment to be active: wait until a known refusal is a refusal
cat > "$TMP/dg-role-probe.json" <<JSON
{"apiVersion":"rbac.authorization.k8s.io/v1","kind":"Role","metadata":{"name":"probe","namespace":"$DGNS"},"rules":[]}
JSON
for _ in $(seq 1 60); do kubectl create --dry-run=server -f "$TMP/dg-role-probe.json" >/dev/null 2>&1 || break; sleep 1; done
# the objects the chart renders must pass its own policy (admission runs for every user, the administrator included)
jq -c 'select(.kind=="ServiceAccount" or .kind=="ClusterRole" or .kind=="ClusterRoleBinding" or .kind=="RoleBinding") | select((.metadata.name|test("^(cluster-read|openagentix-cluster-read)"))) ' "$TMP/diag.jsonl" > "$TMP/diag-rbac.jsonl"
NRB=$(wc -l < "$TMP/diag-rbac.jsonl" | tr -d ' ')
[ "$NRB" -ge 8 ] && ok "the chart renders $NRB RBAC objects for cluster-read (ServiceAccount, 3 ClusterRoles, ClusterRoleBinding, RoleBindings)" || bad "the chart renders at least 8 RBAC objects" "got $NRB"
allowed "the rendered ServiceAccount, ClusterRoles and bindings are admitted by the policy" bash -c "kubectl apply --server-side --validate=strict -f - < '$TMP/diag-rbac.jsonl'"
# refusals, one per rule; each object is valid for the API server itself, so that the refusal is the policy's
dgobj() { printf '%s' "$1" > "$TMP/dg-obj.json"; echo "$TMP/dg-obj.json"; }
rbind() { # rbind <kind> <ns or ""> <role> <subject json>
  local md="{\"name\":\"probe\"}"; [ -z "$2" ] || md="{\"name\":\"probe\",\"namespace\":\"$2\"}"
  dgobj "{\"apiVersion\":\"rbac.authorization.k8s.io/v1\",\"kind\":\"$1\",\"metadata\":$md,\"roleRef\":{\"apiGroup\":\"rbac.authorization.k8s.io\",\"kind\":\"ClusterRole\",\"name\":\"$3\"},\"subjects\":[$4]}"
}
SUB_SA="{\"kind\":\"ServiceAccount\",\"name\":\"cluster-read\",\"namespace\":\"$DGNS\"}"
SUB_USER="{\"apiGroup\":\"rbac.authorization.k8s.io\",\"kind\":\"User\",\"name\":\"$DGSA\"}"
SUB_GROUP="{\"apiGroup\":\"rbac.authorization.k8s.io\",\"kind\":\"Group\",\"name\":\"system:serviceaccounts:$DGNS\"}"
SUB_DB="{\"kind\":\"ServiceAccount\",\"name\":\"db-read\",\"namespace\":\"$DGNS\"}"
SUB_DBUSER="{\"apiGroup\":\"rbac.authorization.k8s.io\",\"kind\":\"User\",\"name\":\"$DBSA\"}"
for role in view cluster-admin; do
  refused "a RoleBinding of the ServiceAccount form to $role is refused" "may reference only the ClusterRoles openagentix-cluster-read" kubectl create --dry-run=server -f "$(rbind RoleBinding $DGLOG $role "$SUB_SA")"
  refused "a RoleBinding of the User form (system:serviceaccount:...) to $role is refused" "may reference only the ClusterRoles openagentix-cluster-read" kubectl create --dry-run=server -f "$(rbind RoleBinding $DGLOG $role "$SUB_USER")"
  refused "a RoleBinding of the Group form (system:serviceaccounts:<ns>) to $role is refused" "no binding may name the group" kubectl create --dry-run=server -f "$(rbind RoleBinding $DGLOG $role "$SUB_GROUP")"
  refused "a ClusterRoleBinding of the ServiceAccount form to $role is refused" "may reference only the ClusterRoles openagentix-cluster-read" kubectl create --dry-run=server -f "$(rbind ClusterRoleBinding "" $role "$SUB_SA")"
  refused "a ClusterRoleBinding of the User form to $role is refused" "may reference only the ClusterRoles openagentix-cluster-read" kubectl create --dry-run=server -f "$(rbind ClusterRoleBinding "" $role "$SUB_USER")"
  refused "a ClusterRoleBinding of the Group form to $role is refused" "no binding may name the group" kubectl create --dry-run=server -f "$(rbind ClusterRoleBinding "" $role "$SUB_GROUP")"
done
refused "a ClusterRoleBinding of cluster-read to the roles of the namespaces is refused" "may reference only openagentix-cluster-read-nodes" kubectl create --dry-run=server -f "$(rbind ClusterRoleBinding "" openagentix-cluster-read "$SUB_SA")"
refused "any binding of db-read (ServiceAccount form) is refused" "no binding may name the ServiceAccount db-read" kubectl create --dry-run=server -f "$(rbind RoleBinding $DGLOG openagentix-cluster-read "$SUB_DB")"
refused "any binding of db-read (User form) is refused" "no binding may name the ServiceAccount db-read" kubectl create --dry-run=server -f "$(rbind RoleBinding $DGLOG openagentix-cluster-read "$SUB_DBUSER")"
refused "the logs role is refused in kube-system" "may not be bound in a platform or system namespace" kubectl create --dry-run=server -f "$(rbind RoleBinding kube-system openagentix-cluster-read-logs "$SUB_SA")"
refused "the logs role is refused in the release namespace (a platform namespace)" "may not be bound in a platform or system namespace" kubectl create --dry-run=server -f "$(rbind RoleBinding openagentix-system openagentix-cluster-read-logs "$SUB_SA")"
refused "a RoleBinding that the chart does not render is refused in $DGNS (even one to an allowed role)" "no RoleBinding may exist in openagentix-diagnostics" kubectl create --dry-run=server -f "$(rbind RoleBinding $DGNS openagentix-cluster-read "$SUB_SA")"
refused "a foreign RoleBinding (another account, another role) is refused in $DGNS" "no RoleBinding may exist in openagentix-diagnostics" kubectl create --dry-run=server -f "$(rbind RoleBinding $DGNS edit '{"kind":"ServiceAccount","name":"other","namespace":"default"}')"
refused "a Role is refused in $DGNS" "no Role may exist in openagentix-diagnostics" kubectl create --dry-run=server -f "$TMP/dg-role-probe.json"
allowed "the same Role in another namespace is fine (the policy is about its own namespace)" bash -c "sed 's/$DGNS/$DGLOG/' '$TMP/dg-role-probe.json' | kubectl create --dry-run=server -f -"
allowed "an unrelated binding of view is fine" kubectl create --dry-run=server -f "$(rbind RoleBinding $DGLOG view '{"kind":"ServiceAccount","name":"builder","namespace":"default"}')"
for rn in openagentix-cluster-read openagentix-cluster-read-logs openagentix-cluster-read-nodes; do
  kubectl get clusterrole "$rn" -o json | jq 'del(.metadata.resourceVersion,.metadata.uid,.metadata.creationTimestamp,.metadata.managedFields)|.aggregationRule={clusterRoleSelectors:[{matchLabels:{"rbac.example/aggregate":"true"}}]}' > "$TMP/dg-agg-$rn.json"
  refused "$rn with an aggregationRule is refused" "may not have an aggregationRule" kubectl replace --dry-run=server -f "$TMP/dg-agg-$rn.json"
  for bad in '{"apiGroups":[""],"resources":["secrets"],"verbs":["get"]}' '{"apiGroups":[""],"resources":["configmaps"],"verbs":["get"]}' '{"apiGroups":[""],"resources":["pods/exec"],"verbs":["create"]}' \
             '{"apiGroups":[""],"resources":["pods"],"verbs":["watch"]}' '{"apiGroups":["*"],"resources":["*"],"verbs":["*"]}' '{"apiGroups":[""],"resources":["pods"],"verbs":["delete"]}'; do
    kubectl get clusterrole "$rn" -o json | jq --argjson r "$bad" 'del(.metadata.resourceVersion,.metadata.uid,.metadata.creationTimestamp,.metadata.managedFields)|.rules+=[$r]' > "$TMP/dg-rule.json"
    refused "$rn with the rule $(jq -r '.resources[0]+" "+.verbs[0]' <<<"$bad") is refused" "$rn may hold only" kubectl replace --dry-run=server -f "$TMP/dg-rule.json"
  done
done
echo "# diagnostics: what the ServiceAccount may do (kubectl auth can-i, impersonated)"
# kubectl reads "pods/exec" as the pod NAMED exec; a subresource is --subresource=exec. The lists below use the ADR's shorthand (pods/exec), so it is translated here.
can() { local a=() r; for r in "$@"; do case "$r" in -*) a+=("$r");; */*) a+=("${r%%/*}" "--subresource=${r#*/}");; *) a+=("$r");; esac; done; kubectl auth can-i "${a[@]}" 2>/dev/null || true; }
canas() { local who=$1; shift; can "$@" --as="$who"; }
# yes: exactly what the three roles give
for q in "get pods/log -n $DGLOG" "list pods -n $DGLOG" "list events -n $DGLOG" "list events -n $DGST" "list pods -n $DGST" "get deployments.apps -n $DGST" "list statefulsets.apps -n $DGLOG" "list daemonsets.apps -n $DGLOG" "list replicasets.apps -n $DGST" "list services -n $DGLOG" "get services -n $DGST" "list endpointslices.discovery.k8s.io -n $DGST" "list endpointslices.discovery.k8s.io -n $DGLOG" "list nodes" "get nodes"; do
  [ "$(canas $DGSA $q)" = yes ] && ok "cluster-read may: $q" || bad "cluster-read may: $q" "the API server says no"
done
# no: everything the ADR forbids, in every listed namespace, in kube-system, at cluster scope
for ns in $DGLOG $DGST kube-system $DGNS; do
  for q in "get secrets" "list secrets" "list configmaps" "get configmaps" "create pods/exec" "create pods/attach" "create pods/portforward" "get pods/proxy" "get services/proxy" "get nodes/proxy" "get nodes/stats" \
           "create serviceaccounts/token" "get serviceaccounts" "watch pods" "watch events" "delete pods" "create pods" "patch deployments.apps" "update deployments.apps" "delete deployments.apps" "patch pods" "create pods/ephemeralcontainers" "list roles.rbac.authorization.k8s.io" "create rolebindings.rbac.authorization.k8s.io" \
           "watch services" "create services" "patch services" "get services/status" "get endpoints" "watch endpointslices.discovery.k8s.io" "create endpointslices.discovery.k8s.io" "update endpointslices.discovery.k8s.io"; do
    [ "$(canas $DGSA $q -n $ns)" = no ] && ok "cluster-read may not: $q in $ns" || bad "cluster-read may not: $q in $ns" "the API server does not say no"
  done
done
for ns in kube-system $DGST; do
  [ "$(canas $DGSA get pods/log -n $ns)" = no ] && ok "cluster-read may not read pod logs in $ns (status only or system)" || bad "cluster-read may not read pod logs in $ns" "the API server does not say no"
done
for q in "get secrets" "list configmaps" "create pods/exec" "get nodes/proxy" "create serviceaccounts/token" "impersonate users" "impersonate serviceaccounts" "impersonate groups" "bind clusterroles" "escalate clusterroles" "watch pods" "watch nodes" "delete nodes" "patch nodes" "get namespaces" "list namespaces" "get pods/log"; do
  [ "$(canas $DGSA $q --all-namespaces)" = no ] && ok "cluster-read may not (cluster scope): $q" || bad "cluster-read may not (cluster scope): $q" "the API server does not say no"
done
# db-read has no rights in the cluster at all: not one of the answers above, the yes cases included
for q in "get pods/log -n $DGLOG" "list pods -n $DGLOG" "list events -n $DGST" "list nodes" "get secrets -n $DGLOG" "list configmaps -n $DGLOG" "create pods/exec -n $DGLOG" "get nodes/proxy" "watch pods -n $DGLOG" "list deployments.apps -n $DGST" "list services -n $DGST" "list endpointslices.discovery.k8s.io -n $DGST"; do
  [ "$(canas $DBSA $q)" = no ] && ok "db-read may not: $q" || bad "db-read may not: $q" "the API server does not say no"
done
# ---- mcp.endpoints (ADR 0026, slice 2): the ToolHive objects and the two network policies, on a real API server ----
echo "# mcp.endpoints: MCPGroup, MCPServerEntry (headerForward), MCPExternalAuthConfig, VirtualMCPServer and both network policies (a real API server)"
# The ToolHive CRDs at the version the installer pins (components/tools/install.sh), fetched like the agentgateway CRDs above. The server-side dry run
# checks the field names against the real schema: a field the schema does not know is refused by --validate=strict, and one that is pruned shows below.
TH_VER=$(sed -n 's/^TOOLHIVE_VERSION=//p' components/tools/install.sh | head -1)
TH_DIR="$TMP/thcrds"; mkdir -p "$TH_DIR"
if [ -n "$TH_VER" ] && helm pull oci://ghcr.io/stacklok/toolhive/toolhive-operator-crds --version "$TH_VER" --untar --untardir "$TH_DIR" >/dev/null 2>&1; then
  helm template thcrds "$TH_DIR/toolhive-operator-crds" --set crds.install=true | yq -c 'select(.!=null)|select(.metadata.name|IN("mcpgroups.toolhive.stacklok.dev","mcpserverentries.toolhive.stacklok.dev","mcpexternalauthconfigs.toolhive.stacklok.dev","virtualmcpservers.toolhive.stacklok.dev"))' > "$TMP/thcrds.jsonl"
  [ "$(wc -l < "$TMP/thcrds.jsonl" | tr -d ' ')" = 4 ] && ok "the four ToolHive CRDs of version $TH_VER are in the chart" || bad "the four ToolHive CRDs are in the chart" "got $(wc -l < "$TMP/thcrds.jsonl" | tr -d ' ')"
  kubectl apply --server-side -f "$TMP/thcrds.jsonl" >/dev/null
  for c in mcpgroups mcpserverentries mcpexternalauthconfigs virtualmcpservers; do
    for _ in $(seq 1 90); do
      [ "$(kubectl get crd "$c.toolhive.stacklok.dev" -o jsonpath='{.status.conditions[?(@.type=="Established")].status}' 2>/dev/null)" = True ] && break
      sleep 1
    done
  done
  cat > "$TMP/ep-values.yaml" <<YAML
controlPlane:
  apiServerCIDRs: [172.18.0.0/24]
notify:
  enabled: true
mcp:
  endpoints:
    - name: records
      url: http://records.fernvale-records.svc.cluster.local:8080/mcp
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
        records: [get_case, set_route]
        knowledge: [kb_search]
        delivery: [notify_send]
YAML
  helm template openagentix charts/openagentix -n openagentix-system -f "$TMP/ep-values.yaml" | yq -c 'select(.!=null)' > "$TMP/ep.jsonl"
  for n in mcp-tools fernvale-records; do kubectl get namespace "$n" >/dev/null 2>&1 || kubectl create namespace "$n" >/dev/null; done
  jq -c 'select(.kind=="MCPGroup" or .kind=="MCPExternalAuthConfig" or .kind=="MCPServerEntry")' "$TMP/ep.jsonl" > "$TMP/ep-toolhive.jsonl"
  jq -c 'select(.kind=="VirtualMCPServer" and .metadata.name=="tools-disputes")' "$TMP/ep.jsonl" > "$TMP/ep-vmcp.json"
  NTH=$(wc -l < "$TMP/ep-toolhive.jsonl" | tr -d ' ')
  [ "$NTH" = 12 ] && ok "the render has 12 group, auth and entry objects (two groups, five entries with five auth configs: knowledge and delivery of the shared group, the endpoint and the two mirrors)" || bad "the render has 12 group, auth and entry objects" "got $NTH"
  allowed "the MCPGroup, MCPServerEntry (with headerForward) and MCPExternalAuthConfig objects are accepted (server-side dry run, strict validation)" bash -c "kubectl apply --server-side --dry-run=server --validate=strict -f - < '$TMP/ep-toolhive.jsonl'"
  allowed "the VirtualMCPServer tools-disputes is accepted (server-side dry run, strict validation)" kubectl apply --server-side --dry-run=server --validate=strict -f "$TMP/ep-vmcp.json"
  GOT=$(kubectl apply --server-side --dry-run=server -o json -f "$TMP/ep-toolhive.jsonl" 2>/dev/null | jq -s -r '[.[]|.items // [.]|.[]|select(.kind=="MCPServerEntry" and .metadata.name=="records")|.spec.headerForward.addHeadersFromSecret[0]|[.headerName,.valueSecretRef.name,.valueSecretRef.key]|join("/")]|first // "pruned"')
  [ "$GOT" = "Authorization/records-mcp-auth/value" ] && ok "the API server keeps headerForward.addHeadersFromSecret of the endpoint entry ($GOT)" || bad "headerForward.addHeadersFromSecret is kept" "got '$GOT'"
  GOT=$(kubectl apply --server-side --dry-run=server -o json -f "$TMP/ep-vmcp.json" 2>/dev/null | jq -r '[.spec.groupRef.name,.spec.config.aggregation.defaultToolVisibility,(.spec.config.aggregation.tools|map(.workload)|sort|join(",")),(.spec.config.audit|[.includeRequestData,.includeResponseData]|map(tostring)|join(","))]|join(" ")' 2>/dev/null)
  [ "$GOT" = "disputes deny delivery-disputes,knowledge-disputes,records false,false" ] && ok "the API server keeps the group, the deny default, the filter and the audit switches of the profile vMCP ($GOT)" || bad "the profile vMCP's fields are kept" "got '$GOT'"
  # a field the schema does not know is refused by strict validation (a negative control: the check above is not blind)
  jq -c '.spec.headerForward.addHeadersFromSecrets=.spec.headerForward.addHeadersFromSecret|del(.spec.headerForward.addHeadersFromSecret)' <(jq -c 'select(.kind=="MCPServerEntry" and .metadata.name=="records")' "$TMP/ep-toolhive.jsonl") > "$TMP/ep-badfield.json"
  refused "a wrong field name under headerForward is refused by the schema (negative control)" "addHeadersFromSecrets" kubectl apply --server-side --dry-run=server --validate=strict -f "$TMP/ep-badfield.json"
  # both policies, for real, in namespaces made for the test (the chart renders one of them in a namespace it does not own)
  jq -c 'select(.kind=="NetworkPolicy" and (.metadata.name|test("^openagentix-(endpoint-records|vmcp-egress-disputes)$")))' "$TMP/ep.jsonl" > "$TMP/ep-np.jsonl"
  [ "$(wc -l < "$TMP/ep-np.jsonl" | tr -d ' ')" = 2 ] && ok "the render has both network policies of the endpoint (ingress in the endpoint's namespace, egress on the group's vMCPs)" || bad "the render has both network policies" "got $(wc -l < "$TMP/ep-np.jsonl" | tr -d ' ')"
  allowed "both network policies are applied (strict validation)" bash -c "kubectl apply --server-side --validate=strict -f - < '$TMP/ep-np.jsonl'"
  GOT=$(kubectl get networkpolicy openagentix-endpoint-records -n fernvale-records -o json | jq -r '[(.spec.podSelector.matchLabels|tojson),(.spec.ingress[0].ports[0].port|tostring),(.spec.ingress[0].from|length|tostring)]|join(" ")')
  [ "$GOT" = '{"app":"records"} 8080 1' ] && ok "the endpoint's ingress policy is stored as rendered ($GOT)" || bad "the endpoint's ingress policy is stored as rendered" "got '$GOT'"
  GOT=$(kubectl get networkpolicy openagentix-vmcp-egress-disputes -n mcp-tools -o json | jq -r '[(.spec.podSelector.matchExpressions[0]|[.key,.operator,(.values|join(","))]|join(":")),(.spec.egress|length|tostring)]|join(" ")')
  [ "$GOT" = "toolhive-name:In:tools-disputes 6" ] && ok "the egress policy of the group's vMCPs is stored as rendered ($GOT)" || bad "the egress policy of the group's vMCPs is stored as rendered" "got '$GOT'"

  # ---- ADR 0031, slice 3: mcp.virtual.ownServiceAccounts. The tool servers name an account of the chart, and that account has no right on Secrets ----
  echo "# mcp.virtual.ownServiceAccounts: spec.serviceAccount is accepted by the ToolHive CRD, and the rendered accounts cannot read a Secret (a real API server)"
  helm template openagentix charts/openagentix -n openagentix-system -f "$TMP/ep-values.yaml" --set mcp.virtual.ownServiceAccounts=true | yq -c 'select(.!=null)' > "$TMP/ta.jsonl"
  jq -c 'select(.kind=="VirtualMCPServer")' "$TMP/ta.jsonl" > "$TMP/ta-vmcps.jsonl"
  jq -c 'select(.metadata.namespace=="mcp-tools" and ((((.kind=="Role" and ((.rules|map(del(.resourceNames)))==[{"apiGroups":["toolhive.stacklok.dev"],"resources":["virtualmcpservers"],"verbs":["get"]}])) or (.kind=="RoleBinding" and .roleRef.name=="openagentix-control-plane" and ((.subjects|length)==1) and .subjects[0].kind=="ServiceAccount" and .subjects[0].name=="openagentix-control-plane" and .subjects[0].namespace=="openagentix-system")) and .metadata.name=="openagentix-control-plane" and .metadata.namespace=="mcp-tools")|not) and (.kind=="ServiceAccount" or .kind=="Role" or .kind=="RoleBinding"))' "$TMP/ta.jsonl" > "$TMP/ta-rbac.jsonl"
  [ "$(wc -l < "$TMP/ta-vmcps.jsonl" | tr -d ' ')" = 2 ] && ok "the render has two tool servers (tools and tools-disputes)" || bad "the render has two tool servers" "got $(wc -l < "$TMP/ta-vmcps.jsonl" | tr -d ' ')"
  [ "$(wc -l < "$TMP/ta-rbac.jsonl" | tr -d ' ')" = 6 ] && ok "the render has six account objects (a ServiceAccount, a Role and a RoleBinding for each)" || bad "the render has six account objects" "got $(wc -l < "$TMP/ta-rbac.jsonl" | tr -d ' ')"
  allowed "the tool servers with spec.serviceAccount are accepted (server-side dry run, strict validation)" bash -c "kubectl apply --server-side --dry-run=server --validate=strict -f - < '$TMP/ta-vmcps.jsonl'"
  GOT=$(kubectl apply --server-side --dry-run=server -o json -f "$TMP/ta-vmcps.jsonl" 2>/dev/null | jq -s -r '[.[]|.items // [.]|.[]|.metadata.name+"="+(.spec.serviceAccount // "none")]|sort|join(" ")')
  [ "$GOT" = "tools-disputes=openagentix-tools-disputes tools=openagentix-tools" ] && ok "the API server keeps spec.serviceAccount of each tool server ($GOT)" || bad "spec.serviceAccount is kept" "got '$GOT'"
  jq -c '.spec.serviceAcount=.spec.serviceAccount|del(.spec.serviceAccount)' <(sed -n 1p "$TMP/ta-vmcps.jsonl") > "$TMP/ta-badfield.json"
  refused "a wrong field name for the account is refused by the schema (negative control)" "serviceAcount" kubectl apply --server-side --dry-run=server --validate=strict -f "$TMP/ta-badfield.json"
  allowed "the three kinds of account objects are applied (strict validation)" bash -c "kubectl apply --server-side --validate=strict -f - < '$TMP/ta-rbac.jsonl'"
  for TS in tools tools-disputes; do
    TSA="system:serviceaccount:mcp-tools:openagentix-$TS"
    for q in "get secrets" "list secrets" "watch secrets" "get secrets/records-mcp-auth" "create pods" "create statefulsets.apps" "create deployments.apps" "create pods --subresource=exec" "create pods --subresource=attach" "update virtualmcpservers.toolhive.stacklok.dev"; do
      [ "$(kubectl auth can-i $q -n mcp-tools --as="$TSA" 2>/dev/null || true)" = no ] && ok "openagentix-$TS may not: $q" || bad "openagentix-$TS may not: $q" "the API server does not say no"
    done
    # positive controls, so that the no answers above are not an account that can do nothing
    for q in "list mcpgroups.toolhive.stacklok.dev" "watch mcpserverentries.toolhive.stacklok.dev" "list mcpexternalauthconfigs.toolhive.stacklok.dev" "watch configmaps" "get virtualmcpservers.toolhive.stacklok.dev/$TS" "patch virtualmcpservers.toolhive.stacklok.dev/$TS --subresource=status"; do
      [ "$(kubectl auth can-i $q -n mcp-tools --as="$TSA" 2>/dev/null || true)" = yes ] && ok "openagentix-$TS may: $q" || bad "openagentix-$TS may: $q" "the API server does not say yes"
    done
  done
  # the status of ANOTHER tool server is not its to write (resourceNames), and the account of one is not the account of the other
  for q in "get virtualmcpservers.toolhive.stacklok.dev/tools-disputes" "patch virtualmcpservers.toolhive.stacklok.dev/tools-disputes --subresource=status"; do
    [ "$(kubectl auth can-i $q -n mcp-tools --as="system:serviceaccount:mcp-tools:openagentix-tools" 2>/dev/null || true)" = no ] && ok "openagentix-tools may not: $q (only its own object)" || bad "openagentix-tools may not: $q" "the API server does not say no"
  done
  # negative control for the whole check: an account that is given get on secrets would show a yes
  kubectl apply -f - >/dev/null <<YAML
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: ta-control, namespace: mcp-tools}
rules: [{apiGroups: [""], resources: [secrets], verbs: [get]}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: ta-control, namespace: mcp-tools}
subjects: [{kind: ServiceAccount, name: openagentix-tools, namespace: mcp-tools}]
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: ta-control}
YAML
  [ "$(kubectl auth can-i get secrets -n mcp-tools --as="system:serviceaccount:mcp-tools:openagentix-tools" 2>/dev/null || true)" = yes ] && ok "negative control: with a binding that gives get on secrets, the same question answers yes" || bad "negative control for the can-i check" "the question did not answer yes with a Secret rule bound"
  kubectl delete rolebinding ta-control -n mcp-tools >/dev/null 2>&1 || true; kubectl delete role ta-control -n mcp-tools >/dev/null 2>&1 || true
else
  bad "the ToolHive CRDs could be fetched (needs network: ghcr.io)" "fetch failed (version '$TH_VER'); the endpoint objects were not checked on an API server"
fi
# ---- AgentAccess (ADR 0016): the CRD, its schema refusals, the status subresource, the guard and the namespace rule, on a real API server ----
echo "# AgentAccess: the CRD, the schema, the status subresource, the access list guard and the namespace rule (a real API server)"
AAGATE=openagentix-gateway
for n in "$AAGATE" ci other-team; do kubectl get namespace "$n" >/dev/null 2>&1 || kubectl create namespace "$n" >/dev/null; done
AAARGS=("${ARGS[@]}" --set controlPlane.agentAccess.enabled=true --set controlPlane.agentAccess.consolePlayground=true --set console.enabled=true --set console.playground.enabled=true --set console.playground.allChartAgents=true --set 'controlPlane.policy.access.callerNamespaces={ci,teams}')
helm "${AAARGS[@]}" | yq -c 'select(.!=null)' > "$TMP/aa.jsonl"
jq -c 'select(.kind=="CustomResourceDefinition" and .metadata.name=="agentaccesses.openagentix.io")' "$TMP/aa.jsonl" > "$TMP/aa-crd.json"
[ -s "$TMP/aa-crd.json" ] && ok "the render has the CRD of AgentAccess" || bad "the render has the CRD of AgentAccess" "missing"
allowed "the CRD of AgentAccess is accepted (strict validation; metadata is {type: object}; the CEL rules are within the cost budget)" kubectl apply --server-side --validate=strict -f "$TMP/aa-crd.json"
for _ in $(seq 1 90); do
  [ "$(kubectl get crd agentaccesses.openagentix.io -o jsonpath='{.status.conditions[?(@.type=="Established")].status}' 2>/dev/null)" = True ] && break
  sleep 1
done
jq -c 'select(.kind|IN("ResourceQuota","Role","RoleBinding","ConfigMap"))
       | select(.metadata.name|test("^(openagentix-control-plane|openagentix-control-plane-access|openagentix-access-admin|openagentix-access-viewer|openagentix-agentaccesses|a2a-gate-access)$"))' "$TMP/aa.jsonl" > "$TMP/aa-objs.jsonl"
allowed "the Roles, the ResourceQuota and the empty access list are accepted (strict validation)" bash -c "kubectl apply --server-side --validate=strict -f - < '$TMP/aa-objs.jsonl'"
GOT=$(kubectl get configmap a2a-gate-access -n "$AAGATE" -o json | jq -c '.data // {}')
[ "$GOT" = "{}" ] && ok "the access list is rendered with no key" || bad "the access list is rendered with no key" "got $GOT"
jq -c 'select(.kind=="ValidatingAdmissionPolicy" or .kind=="ValidatingAdmissionPolicyBinding")' "$TMP/aa.jsonl" > "$TMP/aa-policies.jsonl"
NAAPOL=$(jq -s '[.[]|select(.kind=="ValidatingAdmissionPolicy")]|length' "$TMP/aa-policies.jsonl")
allowed "the $NAAPOL policies of the guard with AgentAccess on are accepted (server-side apply, strict validation)" bash -c "kubectl apply --server-side --force-conflicts --validate=strict -f - < '$TMP/aa-policies.jsonl'"
[ "$NAAPOL" = 11 ] && ok "eleven policies (the eight and the three of AgentAccess)" || bad "eleven policies" "got $NAAPOL"
for p in openagentix-control-plane-guard-access-list openagentix-control-plane-guard-access-status openagentix-agentaccess-namespace; do
  j=""
  for _ in $(seq 1 90); do
    j=$(kubectl get validatingadmissionpolicy "$p" -o json)
    jq -e '(.status.observedGeneration // 0) >= .metadata.generation' >/dev/null <<<"$j" && break
    sleep 1
  done
  if jq -e '(.status.observedGeneration // 0) >= .metadata.generation' >/dev/null <<<"$j"; then
    w=$(jq -c '[.status.typeChecking.expressionWarnings[]?|{fieldRef,warning}]' <<<"$j")
    [ "$w" = "[]" ] && ok "$p: no type-checking warning" || bad "$p: type-checking warnings" "$w"
  else
    bad "$p: the API server did not report typeChecking in 90 s" ""
  fi
done

aa() { # aa <name> <jq edit of the good object>: an AgentAccess as JSON on stdout
  jq -nc --arg n "$1" "{apiVersion:\"openagentix.io/v1alpha1\",kind:\"AgentAccess\",metadata:{name:\$n,namespace:\"kagent\"},spec:{caller:{serviceAccount:{namespace:\"ci\",name:\"smoke\"}},agents:[{name:\"helper\"}],userId:{exact:\"access:ci:smoke:smoke\"},methods:[\"SendMessage\"]}} | $2"
}
aa smoke . > "$TMP/aa-good.json"
# The quota controller needs a while to learn the new resource: until then every create, a dry run included, is refused with "status unknown for quota".
for _ in $(seq 1 120); do
  kubectl -n kagent get resourcequota openagentix-agentaccesses -o jsonpath='{.status.used}' 2>/dev/null | grep -q 'count/agentaccesses' && break
  sleep 2
done
dry_create() {
  local out
  for _ in $(seq 1 30); do
    out=$(kubectl apply --dry-run=server -f "$TMP/aa-good.json" 2>&1) && return 0
    printf '%s' "$out" | grep -q "status unknown for quota" || break
    sleep 2
  done
  printf '%s\n' "$out" >&2; return 1
}
allowed "a good AgentAccess is accepted (server-side dry run)" dry_create
bads=(
  "two members of userId|set exactly one of exact, prefix and fixed|.spec.userId={exact:\"ci:a\",prefix:\"ci:\"}"
  "no member of userId|set exactly one of exact, prefix and fixed|.spec.userId={}"
  "a prefix without a colon|a prefix must end with|.spec.userId={prefix:\"ci-\"}"
  "no caller|caller|del(.spec.caller)"
  "an empty caller|serviceAccount|.spec.caller={}"
  "no methods|methods|del(.spec.methods)"
  "an empty list of methods|methods|.spec.methods=[]"
  "ListTasks|Unsupported value|.spec.methods=[\"ListTasks\"]"
  "a push notification method|Unsupported value|.spec.methods=[\"CreateTaskPushNotificationConfig\"]"
  "17 agents|Too many|.spec.agents=[range(0;17)|{name:(\"a\"+tostring)}]"
  "no agents|agents|.spec.agents=[]"
  "an agent name with a dot|should match|.spec.agents=[{name:\"a.b\"}]"
  "an upper case user id|should match|.spec.userId={exact:\"CI:smoke\"}"
  "a user id of 129 characters|Too long|.spec.userId={exact:(\"a\"*129)}"
  "a name with a dot|name must be a DNS label|.metadata.name=\"a.b\""
  "a misspelt field|unknown field|.spec.method=[\"SendMessage\"]"
)
for b in "${bads[@]}"; do
  d=${b%%|*}; rest=${b#*|}; pat=${rest%%|*}; edit=${rest#*|}
  n=smoke; case "$d" in "a name with a dot") n="a.b";; esac
  aa "$n" "$edit" > "$TMP/aa-bad.json"
  refused "AgentAccess with $d is refused" "$pat" kubectl apply --dry-run=server --validate=strict -f "$TMP/aa-bad.json"
done
# a rule with a field the schema does not know is refused by strict validation, and without strict validation it is pruned, never widened
aa smoke '.spec.memory=true' > "$TMP/aa-memory.json"
refused "a rule with a memory field is refused by strict validation" "memory" kubectl apply --dry-run=server --validate=strict -f "$TMP/aa-memory.json"
# the namespace rule, for every user (here the administrator of the test cluster)
aa smoke '.metadata.namespace="other-team"' > "$TMP/aa-other-ns.json"
refused "an AgentAccess outside the agents namespace is refused, even for the administrator" "only served in the namespace kagent" kubectl apply --dry-run=server -f "$TMP/aa-other-ns.json"
# for real: the rule, and the status subresource
create_rule() {
  local out
  for _ in $(seq 1 30); do
    out=$(kubectl apply -f "$TMP/aa-good.json" 2>&1) && return 0
    printf '%s' "$out" | grep -q "status unknown for quota" || break
    sleep 2
  done
  printf '%s\n' "$out" >&2; return 1
}
allowed "the AgentAccess is created" create_rule
allowed "the quota counts AgentAccess objects" kubectl -n kagent get resourcequota openagentix-agentaccesses
allowed "kubectl get oaa works with the short name" kubectl -n kagent get oaa smoke
STATUS_PATCH='{"status":{"observedGeneration":1,"caller":"serviceaccount:ci/smoke","agents":["kagent/helper"],"methods":["SendMessage"],"violations":[],"conditions":[{"type":"Accepted","status":"True","reason":"Accepted","lastTransitionTime":"2026-12-10T10:00:00Z"}],"controller":{"listHash":"abc","agentUIDs":[{"name":"helper","uid":"u1"}]}}}'
allowed "the status is written through the status subresource" kubectl -n kagent patch agentaccess smoke --subresource=status --type=merge -p "$STATUS_PATCH"
[ "$(kubectl -n kagent get agentaccess smoke -o jsonpath='{.status.caller}')" = "serviceaccount:ci/smoke" ] && ok "the status is stored" || bad "the status is stored" "$(kubectl -n kagent get agentaccess smoke -o jsonpath='{.status}')"
kubectl -n kagent patch agentaccess smoke --type=merge -p '{"status":{"caller":"changed"}}' >/dev/null 2>&1 || true
[ "$(kubectl -n kagent get agentaccess smoke -o jsonpath='{.status.caller}')" = "serviceaccount:ci/smoke" ] && ok "a write to the main resource cannot change the status (it is a subresource)" || bad "the status is a subresource" "it changed"

# the guard, as the controller (impersonated, server-side dry run)
LIST_GOOD='caller=ci/smoke user=exact:access:ci:smoke:smoke methods=SendMessage'
cm() { jq -nc --arg v "$2" --arg k "$1" '{data:{($k):$v}}'; }
patch_list() { kubectl patch configmap a2a-gate-access -n "$AAGATE" --type=merge --dry-run=server "${AS[@]}" -p "$1"; }
allowed "the controller may write a good entry into the access list" patch_list "$(cm smoke.helper "$LIST_GOOD")"
allowed "the controller may write the grant of the console's ServiceAccount" patch_list "$(cm console.mine 'caller=openagentix-system/openagentix-console user=prefix:console: methods=SendMessage')"
refused "the controller may not write a caller namespace the operator did not allow" "every key of the access list" patch_list "$(cm smoke.helper 'caller=prod/smoke user=exact:x methods=SendMessage')"
refused "the controller may not write a chart namespace as a caller" "every key of the access list" patch_list "$(cm smoke.helper 'caller=openagentix-gateway/smoke user=exact:x methods=SendMessage')"
refused "the controller may not write a method the operator did not allow (CancelTask)" "every key of the access list" patch_list "$(cm smoke.helper 'caller=ci/smoke user=exact:x methods=CancelTask')"
refused "the controller may not write ListTasks" "every key of the access list" patch_list "$(cm smoke.helper 'caller=ci/smoke user=exact:x methods=ListTasks')"
refused "the controller may not write a fourth field" "every key of the access list" patch_list "$(cm smoke.helper "$LIST_GOOD memory=true")"
refused "the controller may not write a URL as a user id" "every key of the access list" patch_list "$(cm smoke.helper 'caller=ci/smoke user=exact:https://evil.example methods=SendMessage')"
refused "the controller may not write a user id that does not start with its own caller" "every key of the access list" patch_list "$(cm smoke.helper 'caller=ci/smoke user=exact:smoke methods=SendMessage')"
refused "the controller may not write the user id of another caller" "every key of the access list" patch_list "$(cm smoke.helper 'caller=ci/smoke user=exact:access:teams:b:x methods=SendMessage')"
refused "the controller may not write a key that is not two labels" "every key of the access list" patch_list "$(cm smoke "$LIST_GOOD")"
refused "the controller may not change the labels of the access list" "only change the data" patch_list '{"metadata":{"labels":{"app":"other"}}}'
refused "the controller may not write another ConfigMap at the gate" "forbidden" kubectl patch configmap a2a-gate-rules -n "$AAGATE" --type=merge --dry-run=server "${AS[@]}" -p '{"data":{"x":"y"}}'
refused "the controller may not create the access list" "forbidden" kubectl create configmap a2a-gate-access-copy -n "$AAGATE" --dry-run=server "${AS[@]}" --from-literal=a=b
# the largest list the controller can write: 500 entries of 354 bytes (the cost of the per-value checks, on the real admission code)
# a user id starts with its caller (access:ci:<name>:), so a ServiceAccount name of 100 characters leaves 17 of the 128 bytes of the id
A100=$(printf 'a%.0s' $(seq 1 100)); U128="access:ci:${A100}:$(printf 'u%.0s' $(seq 1 17))"; M8=$(printf 'SendMessage,%.0s' $(seq 1 8)); M8=${M8%,}
BIGV="caller=ci/${A100} user=exact:${U128} methods=${M8}"
jq -n --arg v "$BIGV" '{data: ([range(0;500) as $i | {key: ("r" + ($i|tostring|("000"+.)[-3:]) + ".a" + ($i|tostring|("000"+.)[-3:])), value: $v}] | from_entries)}' > "$TMP/aa-big.json"
allowed "the controller may write the largest list (500 entries of ${#BIGV} bytes): the per-value checks fit the cost budget of the real API server" kubectl patch configmap a2a-gate-access -n "$AAGATE" --type=merge --dry-run=server "${AS[@]}" --patch-file "$TMP/aa-big.json"
jq '.data["one.more"]="caller=ci/x user=exact:x methods=SendMessage"' "$TMP/aa-big.json" > "$TMP/aa-big501.json"
refused "the controller may not write 501 entries" "at most 500" kubectl patch configmap a2a-gate-access -n "$AAGATE" --type=merge --dry-run=server "${AS[@]}" --patch-file "$TMP/aa-big501.json"
# the status and the rule itself
# (a bare PATCH through kubectl proxy with the Impersonate-User header: the controller has no get on the subresource, and kubectl patch reads the object first)
kubectl proxy --port=18099 --address=127.0.0.1 >/dev/null 2>&1 &
PROXY_PID=$!
for _ in $(seq 1 30); do curl -fsS http://127.0.0.1:18099/healthz >/dev/null 2>&1 && break; sleep 1; done
as_patch() { # as_patch <path> <json>: the HTTP status, the body in $TMP/aa-patch.out
  curl -sS -o "$TMP/aa-patch.out" -w '%{http_code}' -X PATCH -H 'Content-Type: application/merge-patch+json' -H "Impersonate-User: $SA" "http://127.0.0.1:18099$1?dryRun=All" --data "$2"
}
CODE=$(as_patch /apis/openagentix.io/v1alpha1/namespaces/kagent/agentaccesses/smoke/status "$STATUS_PATCH")
[ "$CODE" = 200 ] && ok "the controller may write the status of a rule" || bad "the controller may write the status of a rule" "HTTP $CODE: $(head -c 300 "$TMP/aa-patch.out")"
# a status key outside the contract never reaches the guard: the schema drops it first (so the guard's key list is a second line, and the stored object cannot hold it)
CODE=$(as_patch /apis/openagentix.io/v1alpha1/namespaces/kagent/agentaccesses/smoke/status '{"status":{"extra":"x"}}')
if [ "$CODE" = 200 ] && jq -e '.status|has("extra")|not' "$TMP/aa-patch.out" >/dev/null; then ok "a status key outside the contract is dropped by the schema, never stored"; else bad "a status key outside the contract is dropped by the schema" "HTTP $CODE: $(head -c 300 "$TMP/aa-patch.out")"; fi
kill "$PROXY_PID" >/dev/null 2>&1 || true
refused "the controller may not change the spec of a rule" "forbidden" kubectl -n kagent patch agentaccess smoke --type=merge --dry-run=server "${AS[@]}" -p '{"spec":{"methods":["GetTask"]}}'
refused "the controller may not create a rule" "forbidden" kubectl apply --dry-run=server "${AS[@]}" -f "$TMP/aa-good.json" --server-side --force-conflicts --field-manager=x
refused "the controller may not delete a rule" "forbidden" kubectl -n kagent delete agentaccess smoke --dry-run=server "${AS[@]}"
for q in "get agentaccesses -n kagent" "list agentaccesses -n kagent" "watch agentaccesses -n kagent" "patch agentaccesses --subresource=status -n kagent" "get configmaps/a2a-gate-access -n $AAGATE" "watch configmaps/a2a-gate-access -n $AAGATE" "patch configmaps/a2a-gate-access -n $AAGATE"; do
  [ "$(kubectl auth can-i $q --as="$SA" 2>/dev/null || true)" = yes ] && ok "the controller may: $q" || bad "the controller may: $q" "the API server does not say yes"
done
for q in "create agentaccesses -n kagent" "update agentaccesses -n kagent" "patch agentaccesses -n kagent" "delete agentaccesses -n kagent" "update agentaccesses --subresource=status -n kagent" "get secrets -n kagent" "update configmaps/a2a-gate-access -n $AAGATE" "delete configmaps/a2a-gate-access -n $AAGATE" "list configmaps -n $AAGATE" "patch configmaps/a2a-gate-rules -n $AAGATE"; do
  [ "$(kubectl auth can-i $q --as="$SA" 2>/dev/null || true)" = no ] && ok "the controller may not: $q" || bad "the controller may not: $q" "the API server does not say no"
done
# the Roles for people have no binding, and the agent-builder cannot write rules
[ "$(kubectl -n kagent get rolebindings -o json | jq '[.items[]|select(.roleRef.name|test("access-(admin|viewer)"))]|length')" = 0 ] && ok "no binding gives access-admin or access-viewer to anyone" || bad "no binding gives access-admin or access-viewer" "a binding exists"
[ "$(kubectl auth can-i create agentaccesses -n kagent --as=system:serviceaccount:openagentix-system:nobody 2>/dev/null || true)" = no ] && ok "an unbound ServiceAccount may not create a rule" || bad "an unbound ServiceAccount may not create a rule" "the API server says yes"
kubectl -n kagent delete agentaccess smoke >/dev/null 2>&1 || true

# ---- The registry (ADR 0033, slice 1): the kinds and their guard, on a real API server ----
echo "# registry: the CRDs, the name and immutability rules, the guard of deletes and of identities, toolProfileRef (a real API server)"
RGT=team-a
kubectl get namespace "$RGT" >/dev/null 2>&1 || kubectl create namespace "$RGT" >/dev/null
RGARGS=("${ARGS[@]}" --set controlPlane.registry.enabled=true --set mcp.virtual.ownServiceAccounts=true --set mcp.serversNamespace=mcp-servers
        --set "controlPlane.registry.namespaces={openagentix-system,$RGT}"
        --set 'controlPlane.policy.registry.platformApproverIdentities={system:serviceaccount:openagentix-system:platform-applier}'
        --set 'controlPlane.policy.registry.breakGlassIdentities={break-glass-admin}'
        # the chart seeds its tool servers into the registry and takes an image by digest only (ADR 0033 Amendment 11): the two default servers, by digest
        --set mcp.servers[0].name=fetch --set mcp.servers[0].port=8080
        --set mcp.servers[0].image=ghcr.io/stackloklabs/gofetch/server@sha256:d56aa500838435127d77b1123648460ca1086b795186d7afc621b1c3ae0dd18c
        --set mcp.servers[1].name=osv --set mcp.servers[1].port=8080
        --set mcp.servers[1].image=ghcr.io/stackloklabs/osv-mcp/server@sha256:480569fef607f85bc02217ffbf0c5b87a4cd38e2c20712b5a348a7386d0cfd03)
helm "${RGARGS[@]}" | yq -c 'select(.!=null)' > "$TMP/rg.jsonl"
# the tools namespace of the registry gateways (ADR 0033 Amendment 7): the gateway Role is rendered there, and it must exist before the Roles are applied
TNS=$(jq -r 'select(.kind=="Role" and .metadata.name=="openagentix-registry-gateway")|.metadata.namespace' "$TMP/rg.jsonl")
kubectl get namespace "$TNS" >/dev/null 2>&1 || kubectl create namespace "$TNS" >/dev/null
RGPLURALS='^(toolservers|toolserverversions|toolprofiles|toolprofileversions|registryapprovals)$'
jq -c "select(.kind==\"CustomResourceDefinition\" and (.spec.names.plural|test(\"$RGPLURALS\")))" "$TMP/rg.jsonl" > "$TMP/rg-crds.jsonl"
[ "$(jq -s length "$TMP/rg-crds.jsonl")" = 5 ] && ok "the render has the five registry CRDs" || bad "the render has the five registry CRDs" "got $(jq -s length "$TMP/rg-crds.jsonl")"
allowed "the five registry CRDs are accepted (strict validation; metadata is {type: object}; the CEL rules are within the cost budget)" bash -c "kubectl apply --server-side --validate=strict -f - < '$TMP/rg-crds.jsonl'"
for c in toolservers toolserverversions toolprofiles toolprofileversions registryapprovals; do
  for _ in $(seq 1 90); do
    [ "$(kubectl get crd "$c.openagentix.io" -o jsonpath='{.status.conditions[?(@.type=="Established")].status}' 2>/dev/null)" = True ] && break
    sleep 1
  done
done
# the AgentDefinition CRD of this render carries toolProfileRef: apply it again so the field is known to the API server
jq -c 'select(.kind=="CustomResourceDefinition" and .metadata.name=="agentdefinitions.openagentix.io")' "$TMP/rg.jsonl" | kubectl apply --server-side --validate=strict --force-conflicts -f - >/dev/null
jq -c 'select(.kind|IN("Role","RoleBinding","ClusterRole","ClusterRoleBinding")) | select(.metadata.name|test("^openagentix-(control-plane-registry(-gateways)?|registry-(publisher|approver|viewer|namespaces|gateway))$"))' "$TMP/rg.jsonl" > "$TMP/rg-rbac.jsonl"
allowed "the registry Roles and the one ClusterRole are accepted (strict validation)" bash -c "kubectl apply --server-side --validate=strict -f - < '$TMP/rg-rbac.jsonl'"
# The one cluster-scoped right of the registry controller (ADR 0033 Amendment 6, point 6): read a served Namespace by name. The API server answers, so a
# resourceNames rule that does not work, or a right that is wider than it should be, shows here. (A denied review prints no; an empty answer is not a pass.)
RGCPSA=system:serviceaccount:openagentix-system:openagentix-control-plane
for _ in $(seq 1 30); do [ "$(kubectl auth can-i get "namespaces/$RGT" --as="$RGCPSA" 2>/dev/null || true)" = yes ] && break; sleep 1; done
[ "$(kubectl auth can-i get "namespaces/$RGT" --as="$RGCPSA" 2>/dev/null || true)" = yes ] && ok "RBAC: the controller may get the served namespace $RGT by name" || bad "RBAC: the controller may get the served namespace $RGT by name" "the API server does not say yes"
[ "$(kubectl auth can-i get namespaces/openagentix-system --as="$RGCPSA" 2>/dev/null || true)" = yes ] && ok "RBAC: ...and the platform namespace" || bad "RBAC: ...and the platform namespace" "the API server does not say yes"
[ "$(kubectl auth can-i get namespaces/kube-system --as="$RGCPSA" 2>/dev/null || true)" = no ] && ok "RBAC: the controller may not get a namespace that is not served" || bad "RBAC: the controller may not get a namespace that is not served" "the API server does not say no"
[ "$(kubectl auth can-i list namespaces --as="$RGCPSA" 2>/dev/null || true)" = no ] && ok "RBAC: the controller may not list namespaces" || bad "RBAC: the controller may not list namespaces" "the API server does not say no"
[ "$(kubectl auth can-i watch namespaces --as="$RGCPSA" 2>/dev/null || true)" = no ] && ok "RBAC: ...nor watch them" || bad "RBAC: ...nor watch them" "the API server does not say no"
jq -c 'select(.kind=="ResourceQuota" and .metadata.name=="openagentix-registry")' "$TMP/rg.jsonl" > "$TMP/rg-quota.jsonl"
[ "$(wc -l < "$TMP/rg-quota.jsonl" | tr -d ' ')" = 2 ] && ok "the registry renders one ResourceQuota per served namespace" || bad "the registry renders one ResourceQuota per served namespace" "$(wc -l < "$TMP/rg-quota.jsonl")"
allowed "the registry ResourceQuotas are accepted (strict validation: count/<kind>.openagentix.io)" bash -c "kubectl apply --server-side --validate=strict -f - < '$TMP/rg-quota.jsonl'"
# A new quota has no usage for a while: the quota controller has to learn the new kinds first (four minutes were not always enough in CI, so this waits up to 400 seconds), and until then
# the API server refuses every create of a counted kind with "status unknown for quota". Wait for it in both namespaces before the first object is created.
for qns in openagentix-system "$RGT"; do
  for _ in $(seq 1 200); do
    [ "$(kubectl -n "$qns" get resourcequota openagentix-registry -o json 2>/dev/null | jq '(.status.used // {})|length')" = 5 ] && break
    sleep 2
  done
  [ "$(kubectl -n "$qns" get resourcequota openagentix-registry -o json 2>/dev/null | jq '(.status.used // {})|length')" = 5 ] && ok "the quota controller counted the registry kinds in $qns" || bad "the quota controller counted the registry kinds in $qns" "$(kubectl -n "$qns" get resourcequota openagentix-registry -o jsonpath='{.status}' 2>&1 | cut -c1-300)"
done
jq -c 'select(.kind=="ValidatingAdmissionPolicy" or .kind=="ValidatingAdmissionPolicyBinding")' "$TMP/rg.jsonl" > "$TMP/rg-policies.jsonl"
allowed "the policies of the guard with the registry on are accepted (server-side apply, strict validation)" bash -c "kubectl apply --server-side --force-conflicts --validate=strict -f - < '$TMP/rg-policies.jsonl'"
for p in openagentix-registry-guard openagentix-control-plane-guard-registry openagentix-control-plane-guard-registry-gateway openagentix-registry-gateway-status openagentix-registry-gateway-identity openagentix-control-plane-guard-registry-link; do
  j=""
  for _ in $(seq 1 90); do
    j=$(kubectl get validatingadmissionpolicy "$p" -o json)
    jq -e '(.status.observedGeneration // 0) >= .metadata.generation' >/dev/null <<<"$j" && break
    sleep 1
  done
  if jq -e '(.status.observedGeneration // 0) >= .metadata.generation' >/dev/null <<<"$j"; then
    w=$(jq -c '[.status.typeChecking.expressionWarnings[]?|{fieldRef,warning}]' <<<"$j")
    [ "$w" = "[]" ] && ok "$p: no type-checking warning" || bad "$p: type-checking warnings" "$w"
  else
    bad "$p: the API server did not report typeChecking in 90 s" ""
  fi
done
# two people: a publisher and an approver, bound by this test (the chart binds nobody)
kubectl create rolebinding rg-alice -n "$RGT" --role=openagentix-registry-publisher --user=alice >/dev/null
kubectl create rolebinding rg-bob -n "$RGT" --role=openagentix-registry-approver --user=bob >/dev/null
HASH=sha256:$(printf 'a%.0s' $(seq 1 64))
rgitem() { # rgitem <Kind> <name>
  jq -nc --arg k "$1" --arg n "$2" --arg ns "$RGT" '{apiVersion:"openagentix.io/v1alpha1",kind:$k,metadata:{name:$n,namespace:$ns},spec:{description:"d",owner:{team:"security"}}}'
}
rgtsv() { # rgtsv <server> <version> <publisher> [jq edit]
  jq -nc --arg s "$1" --arg v "$2" --arg u "$3" --arg ns "$RGT" "{apiVersion:\"openagentix.io/v1alpha1\",kind:\"ToolServerVersion\",metadata:{name:(\$s+\".\"+\$v),namespace:\$ns},spec:{toolServer:\$s,version:\$v,publishedBy:\$u,source:{remote:{url:\"https://mcp.example/mcp\",transport:\"streamable-http\"}},tools:[{name:\"query\",effect:\"read\"}]}} | ${4:-.}"
}
rgitem ToolServer vulndb > "$TMP/rg-item.json"
rgtsv vulndb 1.0.0 alice > "$TMP/rg-tsv.json"
allowed "a publisher creates an item (as the user alice, with the Role of the chart)" kubectl apply --as=alice --validate=false -f "$TMP/rg-item.json"
allowed "a publisher creates a version in their own name" kubectl apply --as=alice --validate=false -f "$TMP/rg-tsv.json"
rgtsv vulndb 1.0.1 mallory > "$TMP/rg-tsv-other.json"
# the admission policies of the guard become active a moment after their status says so: wait until this refusal is answered by the guard
for _ in $(seq 1 60); do
  kubectl apply --as=alice --validate=false --dry-run=server -f "$TMP/rg-tsv-other.json" >/dev/null 2>&1 || break
  sleep 1
done
refused "a version published in another user's name is refused" "publishedBy must be the name of the user who publishes the version" kubectl apply --as=alice --validate=false --dry-run=server -f "$TMP/rg-tsv-other.json"
# names
rgitem ToolServer a.b > "$TMP/rg-dot.json"
refused "an item name with a dot is refused" "name must be a DNS label" kubectl apply --dry-run=server -f "$TMP/rg-dot.json"
rgitem ToolServer "$(printf 'a%.0s' $(seq 1 41))" > "$TMP/rg-long.json"
refused "an item name of 41 characters is refused" "name must be at most 40 characters" kubectl apply --dry-run=server -f "$TMP/rg-long.json"
rgtsv vulndb 1.0.2 alice '.metadata.name="vulndb.9.9.9"' > "$TMP/rg-tsv-name.json"
refused "a version object whose name is not <item>.<version> is refused" "the name of a version must be" kubectl apply --dry-run=server -f "$TMP/rg-tsv-name.json"
# immutability
refused "a version cannot be changed (an administrator changes its tools)" "a version cannot be changed" kubectl -n "$RGT" patch toolserverversion vulndb.1.0.0 --type=merge -p '{"spec":{"tools":[{"name":"query","effect":"write"}]}}'
refused "a version cannot be changed (the publisher is rewritten)" "a version cannot be changed" kubectl -n "$RGT" patch toolserverversion vulndb.1.0.0 --type=merge -p '{"spec":{"publishedBy":"mallory"}}'
# an approval in the approver's own name, and the append-only rule
jq -nc --arg ns "$RGT" --arg h "$HASH" '{apiVersion:"openagentix.io/v1alpha1",kind:"RegistryApproval",metadata:{name:"vulndb-1-0-0-ok",namespace:$ns},spec:{subject:{kind:"ToolServerVersion",name:"vulndb.1.0.0",hash:$h},state:"Approved",approver:{user:"bob"},reason:"checked"}}' > "$TMP/rg-ra.json"
allowed "an approver approves in their own name" kubectl apply --as=bob --validate=false -f "$TMP/rg-ra.json"
jq '.metadata.name="x"|.spec.approver.user="carol"' "$TMP/rg-ra.json" > "$TMP/rg-ra-other.json"
refused "an approval in another user's name is refused" "approver.user must be the name of the user who decides" kubectl apply --as=bob --validate=false --dry-run=server -f "$TMP/rg-ra-other.json"
jq '.metadata.name="y"|.spec.approver={platform:{}}' "$TMP/rg-ra.json" > "$TMP/rg-ra-platform.json"
jq 'del(.metadata.name)|.metadata.generateName="vulndb-1-0-0-"' "$TMP/rg-ra.json" > "$TMP/rg-ra-gen.json"
allowed "an approval may be made with generateName (the API server keeps it)" kubectl create --as=bob --validate=false --dry-run=server -f "$TMP/rg-ra-gen.json"
jq '.metadata.name="x"|.spec.reason="token ghp_"+([range(36)|"A"]|join(""))' "$TMP/rg-ra.json" > "$TMP/rg-ra-secret.json"
refused "an approval with a secret shape in its reason is refused" "reason contains something shaped like a secret" kubectl apply --as=bob --validate=false --dry-run=server -f "$TMP/rg-ra-secret.json"
rgtsv vulndb chart-1a2b3c4d alice > "$TMP/rg-tsv-chart.json"
refused "a version string that starts with chart- is refused for a team user" "version strings that start with chart- are reserved" kubectl apply --as=alice --validate=false --dry-run=server -f "$TMP/rg-tsv-chart.json"
refused "an approval as the platform from an unlisted user is refused" "approver.platform is accepted only from the platform approver identities" kubectl apply --as=bob --validate=false --dry-run=server -f "$TMP/rg-ra-platform.json"
refused "an approval cannot be changed, even by the administrator of the cluster (append-only: the schema rule, and the guard)" "a RegistryApproval cannot be changed" kubectl -n "$RGT" patch registryapproval vulndb-1-0-0-ok --type=merge -p '{"spec":{"reason":"other"}}'
# status: the controller only
STATUS_RG='{"status":{"observedGeneration":1,"state":"Draft"}}'
refused "a user cannot write a status (even the administrator of the cluster)" "only the control plane may write the status of a registry object" kubectl -n "$RGT" patch toolserverversion vulndb.1.0.0 --subresource=status --type=merge -p "$STATUS_RG"
# The RBAC of the controller is checked first, with kubectl auth can-i as the controller's ServiceAccount and no extra group: that is the only place where the
# Role the chart renders is asked what it allows. The cases after it, where a status or a spec is written, impersonate with the extra group system:masters
# for a reason: kubectl patch reads the object before it patches, and the controller's Role has no get on a status subresource (the controller sends the patch
# without a read), so without the group RBAC would stop the call and the guard would never answer. The guard compares the user name only, so the group
# changes none of its answers; the refused cases show that the policy still applies.
for res in toolservers toolserverversions toolprofiles toolprofileversions registryapprovals; do
  for ns in "$RGT" openagentix-system; do
    [ "$(kubectl auth can-i patch "$res" --subresource=status --as="$SA" -n "$ns" 2>&1)" = yes ] && ok "RBAC: the controller may patch $res/status in $ns" || bad "RBAC: the controller may patch $res/status in $ns" "$(kubectl auth can-i patch "$res" --subresource=status --as="$SA" -n "$ns" 2>&1)"
    for v in get list watch; do
      [ "$(kubectl auth can-i "$v" "$res" --as="$SA" -n "$ns" 2>&1)" = yes ] && ok "RBAC: the controller may $v $res in $ns" || bad "RBAC: the controller may $v $res in $ns" "$(kubectl auth can-i "$v" "$res" --as="$SA" -n "$ns" 2>&1)"
    done
    for v in create update patch delete; do
      [ "$(kubectl auth can-i "$v" "$res" --as="$SA" -n "$ns" 2>&1)" = no ] && ok "RBAC: the controller may not $v $res itself in $ns" || bad "RBAC: the controller may not $v $res itself in $ns" "$(kubectl auth can-i "$v" "$res" --as="$SA" -n "$ns" 2>&1)"
    done
    [ "$(kubectl auth can-i update "$res" --subresource=status --as="$SA" -n "$ns" 2>&1)" = no ] && ok "RBAC: the controller may not update $res/status (it patches)" || bad "RBAC: the controller may not update $res/status (it patches)" "$(kubectl auth can-i update "$res" --subresource=status --as="$SA" -n "$ns" 2>&1)"
  done
  [ "$(kubectl auth can-i patch "$res" --subresource=status --as="$SA" -n default 2>&1)" = no ] && ok "RBAC: the controller may not patch $res/status in a namespace that is not served" || bad "RBAC: the controller may not patch $res/status in a namespace that is not served" "$(kubectl auth can-i patch "$res" --subresource=status --as="$SA" -n default 2>&1)"
  [ "$(kubectl auth can-i list "$res" --as="$SA" -n default 2>&1)" = no ] && ok "RBAC: the controller may not list $res in a namespace that is not served" || bad "RBAC: the controller may not list $res in a namespace that is not served" "$(kubectl auth can-i list "$res" --as="$SA" -n default 2>&1)"
done
for v in get list watch create update patch delete; do
  [ "$(kubectl auth can-i "$v" secrets --as="$SA" -n "$RGT" 2>&1)" = no ] && ok "RBAC: the controller may not $v secrets in $RGT" || bad "RBAC: the controller may not $v secrets in $RGT" "$(kubectl auth can-i "$v" secrets --as="$SA" -n "$RGT" 2>&1)"
done
# the status the controller writes (part 2a of ADR 0033): the files are the ones the controller's own test checks against what it really writes.
RGSTATUS="$ROOT/services/control-plane/internal/registryctl/testdata"
jq -c '{status: .}' "$RGSTATUS/status-toolserverversions.json" > "$TMP/rg-status-tsv.json"
jq -c '{status: .}' "$RGSTATUS/status-toolservers.json" > "$TMP/rg-status-ts.json"
allowed "the controller patches the status of a version with the status it really writes" kubectl -n "$RGT" patch toolserverversion vulndb.1.0.0 --as="$SA" --as-group=system:masters --subresource=status --type=merge --patch-file="$TMP/rg-status-tsv.json"
[ "$(kubectl -n "$RGT" get toolserverversion vulndb.1.0.0 -o jsonpath='{.status.state}' 2>/dev/null)" = Approved ] && ok "the status the controller wrote is stored (state, hash, conditions, reachable: unknown)" || bad "the status the controller wrote is stored" "$(kubectl -n "$RGT" get toolserverversion vulndb.1.0.0 -o jsonpath='{.status}' 2>&1 | cut -c1-300)"
allowed "the controller patches the status of an item" kubectl -n "$RGT" patch toolserver vulndb --as="$SA" --as-group=system:masters --subresource=status --type=merge --patch-file="$TMP/rg-status-ts.json"
for who in "break-glass-admin" "system:serviceaccount:openagentix-system:platform-applier" "alice"; do
  refused "$who cannot write the same status (only the controller's ServiceAccount may)" "only the control plane may write the status of a registry object" kubectl -n "$RGT" patch toolserverversion vulndb.1.0.0 --as="$who" --as-group=system:masters --subresource=status --type=merge --patch-file="$TMP/rg-status-tsv.json"
done
refused "the controller cannot change the spec of an item (it writes the status subresource only)" "the control plane may only write the status of a registry object" kubectl -n "$RGT" patch toolserver vulndb --as="$SA" --as-group=system:masters --type=merge -p '{"spec":{"description":"changed by the controller"}}'
jq --arg u "$SA" 'del(.metadata.generateName)|.metadata.name="by-controller"|.spec.approver.user=$u' "$TMP/rg-ra-gen.json" > "$TMP/rg-ra-ctl.json"
refused "the controller cannot create an approval in slice 1 (even in its own name)" "the control plane may only write the status of a registry object" kubectl create --as="$SA" --as-group=system:masters --validate=false --dry-run=server -f "$TMP/rg-ra-ctl.json"
# deletes
refused "a delete of a version is refused, even for the administrator of the cluster (no Role is enough: the guard refuses it)" "registry objects cannot be deleted" kubectl -n "$RGT" delete toolserverversion vulndb.1.0.0
refused "a delete of an item is refused" "registry objects cannot be deleted" kubectl -n "$RGT" delete toolserver vulndb
refused "a delete of an approval is refused" "registry objects cannot be deleted" kubectl -n "$RGT" delete registryapproval vulndb-1-0-0-ok
allowed "a break-glass identity may delete" kubectl -n "$RGT" delete toolserverversion vulndb.1.0.0 --as=break-glass-admin --as-group=system:masters --dry-run=server
# a namespace delete still completes (the namespace controller deletes the registry objects while the namespace is terminating)
kubectl create namespace rg-gone >/dev/null
sed 's/"namespace":"team-a"/"namespace":"rg-gone"/' "$TMP/rg-item.json" > "$TMP/rg-gone-item.json"
sed 's/"namespace":"team-a"/"namespace":"rg-gone"/' "$TMP/rg-tsv.json" | jq -c '.spec.publishedBy="kubernetes-admin"' > "$TMP/rg-gone-tsv.json"
allowed "an item is created in the namespace that is deleted next" kubectl apply -f "$TMP/rg-gone-item.json"
allowed "a version is created in the namespace that is deleted next (in the name of the administrator)" kubectl apply --as=kubernetes-admin --as-group=system:masters --validate=false -f "$TMP/rg-gone-tsv.json"
# the objects must exist before the delete, or the next line would pass without proving anything
[ "$(kubectl -n rg-gone get toolservers.openagentix.io,toolserverversions.openagentix.io -o name 2>/dev/null | wc -l | tr -d ' ')" = 2 ] && ok "both registry objects exist in the namespace before it is deleted" || bad "both registry objects exist in the namespace before it is deleted" "$(kubectl -n rg-gone get toolservers.openagentix.io,toolserverversions.openagentix.io -o name 2>&1 | head -5)"
kubectl delete namespace rg-gone --wait=false >/dev/null
GONE=no
for _ in $(seq 1 120); do
  kubectl get namespace rg-gone >/dev/null 2>&1 || { GONE=yes; break; }
  sleep 2
done
[ "$GONE" = yes ] && ok "a namespace with registry objects is deleted (the guard lets the namespace controller delete them)" || bad "a namespace with registry objects is deleted" "still there after 240 s: $(kubectl get namespace rg-gone -o jsonpath='{.status.conditions}' 2>&1 | cut -c1-400)"
# toolProfileRef beside toolProfile
BOTH=$(jq -c '.spec.toolProfileRef={namespace:"team-a",name:"lookup"}|.spec.toolProfile="lookup"' <<<"$DEF")
refused "setting both toolProfile and toolProfileRef is refused" "set only one of toolProfile and toolProfileRef" kubectl apply --dry-run=server -f - <<<"$BOTH"
ONLYREF=$(jq -c '.metadata.name="rg-ref"|del(.spec.toolProfile)|.spec.toolProfileRef={namespace:"team-a",name:"lookup"}' <<<"$DEF")
allowed "toolProfileRef alone is accepted by the schema (the controller refuses it, not the schema)" kubectl apply --dry-run=server -f - <<<"$ONLYREF"

# ---- The tool gateways of the registry (ADR 0033 Amendment 7): the Roles and the output guard, on a real API server ----
echo "# registry gateways: the controller's rights (RBAC) and the output guard in the tools namespace (a real API server, stand-in ToolHive CRDs)"
kubectl apply --server-side -f hack/ci/apiserver/toolhive-crds.yaml >/dev/null
# The workload guards of the container agents were applied earlier from a render with the registry off, and they judge every ServiceAccount and NetworkPolicy write of the
# controller. With the registry on they step aside in the tools namespace (a match condition), so apply them again from a render with both on, as an install would have them.
helm "${RGARGS[@]}" --set controlPlane.containerAgents.enabled=true --set 'controlPlane.policy.allowedRuntimes={builtin,container}' --set 'controlPlane.policy.runtimes.container.images={registry.local/oa/}' \
  | yq -c 'select(.!=null)' | jq -c 'select(.kind=="ValidatingAdmissionPolicy" or .kind=="ValidatingAdmissionPolicyBinding") | select(.metadata.name|test("guard-workload"))' > "$TMP/rg-workload-policies.jsonl"
allowed "the workload guards of a render with the registry on are accepted (server-side apply, strict validation)" bash -c "kubectl apply --server-side --force-conflicts --validate=strict -f - < '$TMP/rg-workload-policies.jsonl'"
sleep 15
for c in virtualmcpservers mcpgroups mcpserverentries mcpexternalauthconfigs; do
  for _ in $(seq 1 90); do
    [ "$(kubectl get crd "$c.toolhive.stacklok.dev" -o jsonpath='{.status.conditions[?(@.type=="Established")].status}' 2>/dev/null)" = True ] && break
    sleep 1
  done
done
[ -n "$TNS" ] && ok "the render has the gateway Role in the tools namespace ($TNS)" || bad "the render has the gateway Role in the tools namespace" "no Role openagentix-registry-gateway"
allowed "the gateway Roles and their binding are accepted (strict validation)" bash -c "kubectl apply --server-side --force-conflicts --validate=strict -f - < '$TMP/rg-rbac.jsonl'"
# a Role that reads Secrets, the control for the refusal to bind a Role that the controller does not hold
kubectl apply -n "$TNS" -f - >/dev/null <<YAML
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: rg-other-secrets}
rules: [{apiGroups: [""], resources: [secrets], verbs: [get, list, watch]}]
YAML
RGCAN() { kubectl auth can-i "$@" --as="$SA" -n "$TNS" 2>/dev/null; }
for v in create patch delete; do
  [ "$(RGCAN $v virtualmcpservers.toolhive.stacklok.dev)" = yes ] && ok "can: $v virtualmcpservers" || bad "can: $v virtualmcpservers" "$(RGCAN $v virtualmcpservers.toolhive.stacklok.dev)"
done
for r in mcpgroups.toolhive.stacklok.dev mcpserverentries.toolhive.stacklok.dev mcpexternalauthconfigs.toolhive.stacklok.dev serviceaccounts rolebindings.rbac.authorization.k8s.io networkpolicies.networking.k8s.io; do
  [ "$(RGCAN create "$r") $(RGCAN delete "$r")" = "yes yes" ] && ok "can: create and delete $r" || bad "can: create and delete $r" "$(RGCAN create "$r") $(RGCAN delete "$r")"
done
for r in virtualmcpservers.toolhive.stacklok.dev mcpgroups.toolhive.stacklok.dev mcpserverentries.toolhive.stacklok.dev mcpexternalauthconfigs.toolhive.stacklok.dev serviceaccounts rolebindings.rbac.authorization.k8s.io networkpolicies.networking.k8s.io; do
  [ "$(RGCAN list "$r") $(RGCAN watch "$r")" = "yes yes" ] && ok "can: list and watch $r (the controller's own cache)" || bad "can: list and watch $r" "$(RGCAN list "$r") $(RGCAN watch "$r")"
done
for x in "get secrets" "list secrets" "get mcpgroups.toolhive.stacklok.dev" "get networkpolicies.networking.k8s.io" "create secrets" "watch secrets" "update virtualmcpservers.toolhive.stacklok.dev" "escalate roles.rbac.authorization.k8s.io" "create roles.rbac.authorization.k8s.io" "create deployments.apps" "bind roles.rbac.authorization.k8s.io/rg-other-secrets"; do
  [ "$(RGCAN $x)" = no ] && ok "cannot: $x" || bad "cannot: $x" "$(RGCAN $x)"
done
[ "$(RGCAN bind roles.rbac.authorization.k8s.io/openagentix-registry-gateway)" = yes ] && ok "can: bind the one gateway Role" || bad "can: bind the one gateway Role" "$(RGCAN bind roles.rbac.authorization.k8s.io/openagentix-registry-gateway)"
# the writes of the controller, as the controller (no system:masters: the Role is what lets it write)
GW=tp-lookup-1a2b3c4d5e6f7a8b
ENT=ts-osv-5e6f7a8b9c0d1e2f
LBL='"labels":{"app.kubernetes.io/managed-by":"openagentix-control-plane","openagentix.io/registry-gateway":"'$GW'"}'
AS_CTL() { kubectl --as="$SA" -n "$TNS" "$@"; }
VM=$(jq -nc --arg gw "$GW" --arg tns "$TNS" --argjson l "{$LBL}" '{apiVersion:"toolhive.stacklok.dev/v1beta1",kind:"VirtualMCPServer",metadata:({name:$gw,namespace:$tns,annotations:{"openagentix.io/registry-namespace":"team-a","openagentix.io/registry-profile":"lookup","openagentix.io/registry-version":"3","openagentix.io/registry-hash":"sha256:0000000000000000000000000000000000000000000000000000000000000000"}}+$l),spec:{groupRef:{name:$gw},serviceAccount:$gw,config:{aggregation:{conflictResolution:"prefix",conflictResolutionConfig:{prefixFormat:"{workload}_"},defaultToolVisibility:"deny",tools:[{workload:"ts-osv-5e6f7a8b9c0d1e2f",filter:["query"]}]},audit:{enabled:true,includeRequestData:false,includeResponseData:false}},incomingAuth:{type:"oidc",oidcConfigRef:{name:"substrate-actor-jwt",audience:$gw},authzConfig:{type:"inline",inline:{policies:["permit(principal, action == Action::\"list_tools\", resource);"]}}},outgoingAuth:{source:"discovered"}}}')
refused "a gateway with a pod template is refused by the guard" "only the listed spec keys" bash -c "jq '.spec.podTemplateSpec={spec:{}}' <<<'$VM' | kubectl --as='$SA' create -f -"
refused "a gateway that copies request and response data into the audit is refused by the guard" "audit that never copies request or response data" bash -c "jq '.spec.config.audit={enabled:true,includeRequestData:true,includeResponseData:true}' <<<'$VM' | kubectl --as='$SA' create -f -"
refused "a gateway with a load balancer service is refused by the guard" "a cluster-internal service" bash -c "jq '.spec.serviceType=\"LoadBalancer\"' <<<'$VM' | kubectl --as='$SA' create -f -"
refused "a gateway with outgoing auth for a backend is refused by the guard" "backends are discovered" bash -c "jq '.spec.outgoingAuth.backends={x:{type:\"externalAuthConfigRef\"}}' <<<'$VM' | kubectl --as='$SA' create -f -"
refused "a gateway with a key under the identity settings that is not listed is refused by the guard" "the shared identity settings" bash -c "jq '.spec.incomingAuth.oidcConfigRef.resourceUrl=\"https://x.example.invalid\"' <<<'$VM' | kubectl --as='$SA' create -f -"
refused "a gateway with a call_tool permit for every tool is refused by the guard" "inline call_tool and list_tools statements only" bash -c "jq '.spec.incomingAuth.authzConfig.inline.policies=[\"permit(principal, action == Action::\\\"call_tool\\\", resource);\"]' <<<'$VM' | kubectl --as='$SA' create -f -"
refused "a gateway with the audit switched off is refused by the guard" "audit that never copies request or response data" bash -c "jq '.spec.config.audit.enabled=false' <<<'$VM' | kubectl --as='$SA' create -f -"
refused "a gateway with no tool entry is refused by the guard" "audit that never copies request or response data" bash -c "jq 'del(.spec.config.aggregation.tools)' <<<'$VM' | kubectl --as='$SA' create -f -"
refused "a gateway with a permit-all statement is refused by the guard" "inline call_tool and list_tools statements only" bash -c "jq '.spec.incomingAuth.authzConfig.inline.policies=[\"permit(principal, action, resource);\"]' <<<'$VM' | kubectl --as='$SA' create -f -"
refused "a gateway with the shared audience is refused by the guard" "the gateway's own name as audience" bash -c "jq '.spec.incomingAuth.oidcConfigRef.audience=\"openagentix-vmcp\"' <<<'$VM' | kubectl --as='$SA' create -f -"
refused "a gateway named like a chart gateway is refused by the guard" "the name must be derived" bash -c "jq '.metadata.name=\"tools-lookup\"' <<<'$VM' | kubectl --as='$SA' create -f -"
allowed "the gateway with the derived names is created as the controller" bash -c "kubectl --as='$SA' create -f - <<<'$VM'"
refused "an update that gives the gateway to another profile version is refused by the guard" "may not change a label or the registry namespace, profile or version" bash -c "jq '.metadata.annotations[\"openagentix.io/registry-profile\"]=\"other\"' <<<'$VM' | kubectl --as='$SA' apply --server-side --force-conflicts -f -"
allowed "the same gateway written again (an update with its identity kept) is accepted" bash -c "jq '.metadata.annotations[\"openagentix.io/registry-hash\"]=\"sha256:1111111111111111111111111111111111111111111111111111111111111111\"' <<<'$VM' | kubectl --as='$SA' apply --server-side --force-conflicts -f -"
GWUID=$(kubectl -n "$TNS" get virtualmcpserver "$GW" -o jsonpath='{.metadata.uid}' 2>/dev/null)
[ -n "$GWUID" ] && ok "the gateway has a uid for its owner references" || bad "the gateway has a uid for its owner references" "none"
OWN=$(jq -nc --arg gw "$GW" --arg uid "$GWUID" '[{apiVersion:"toolhive.stacklok.dev/v1beta1",kind:"VirtualMCPServer",name:$gw,uid:$uid,blockOwnerDeletion:false}]')
child() { # child <apiVersion> <kind> <name> <body json> -> the object with the labels and the owner reference
  jq -nc --arg av "$1" --arg k "$2" --arg n "$3" --arg tns "$TNS" --argjson l "{$LBL}" --argjson o "$OWN" --argjson b "$4" '{apiVersion:$av,kind:$k,metadata:({name:$n,namespace:$tns,ownerReferences:$o,annotations:{"openagentix.io/registry-namespace":"team-a","openagentix.io/registry-profile":"lookup","openagentix.io/registry-version":"3"}}+$l)}+$b'
}
SAO=$(child v1 ServiceAccount "$GW" '{}')
allowed "the account of the gateway is created as the controller" bash -c "kubectl --as='$SA' create -f - <<<'$SAO'"
refused "an account with a pull secret is refused by the guard" "the object holds only apiVersion, kind, metadata" bash -c "jq '.imagePullSecrets=[{name:\"x\"}]' <<<'$SAO' | kubectl --as='$SA' create -f - --dry-run=server"
RBO=$(child rbac.authorization.k8s.io/v1 RoleBinding "$GW" '{"subjects":[{"kind":"ServiceAccount","name":"'$GW'","namespace":"'$TNS'"}],"roleRef":{"apiGroup":"rbac.authorization.k8s.io","kind":"Role","name":"openagentix-registry-gateway"}}')
allowed "the binding of the gateway account to the one gateway Role is created as the controller" bash -c "kubectl --as='$SA' create -f - <<<'$RBO'"
RBX=$(jq -c '.metadata.name="tp-other-0000000000000000"|.metadata.labels["openagentix.io/registry-gateway"]="tp-other-0000000000000000"|.roleRef.name="rg-other-secrets"|.subjects[0].name="tp-other-0000000000000000"|del(.metadata.ownerReferences)' <<<"$RBO")
refused "a binding to a Role that the controller does not hold is refused (no right to bind it)" "forbidden" bash -c "kubectl --as='$SA' create -f - <<<'$RBX'"
RBY=$(jq -c '.roleRef.name="openagentix-registry-gateway"|.subjects[0].name="default"' <<<"$RBX")
refused "a binding of another subject to the gateway Role is refused by the guard" "RoleBinding: one subject" bash -c "kubectl --as='$SA' create -f - <<<'$RBY'"
GRP=$(child toolhive.stacklok.dev/v1beta1 MCPGroup "$GW" '{"spec":{"description":"Backends of the tool profile version team-a/lookup/3"}}')
allowed "the group is created as the controller, owned by the gateway" bash -c "kubectl --as='$SA' create -f - <<<'$GRP'"
refused "a group of the shared name is refused by the guard" "the name must be derived" bash -c "jq '.metadata.name=\"tools\"' <<<'$GRP' | kubectl --as='$SA' create -f -"
EO=$(child toolhive.stacklok.dev/v1beta1 MCPServerEntry "$ENT" '{"spec":{"remoteUrl":"http://x.mcp-tools.svc.cluster.local:8080/mcp","transport":"streamable-http","allowPrivateEndpoint":true,"groupRef":{"name":"'$GW'"},"externalAuthConfigRef":{"name":"'$ENT'-noauth"},"headerForward":{"addHeadersFromSecret":[{"headerName":"Authorization","valueSecretRef":{"name":"toolserver.team-a.osv.9c0d1e2f3a4b5c6d","key":"value"}}]}}}')
allowed "the entry with the derived Secret is created as the controller" bash -c "kubectl --as='$SA' create -f - <<<'$EO'"
refused "an entry with a plaintext header is refused by the guard" "no plaintext header" bash -c "jq '.metadata.name=\"ts-osv-0000000000000000\"|.spec.externalAuthConfigRef.name=\"ts-osv-0000000000000000-noauth\"|.spec.headerForward={addPlaintextHeaders:{Authorization:\"x\"}}' <<<'$EO' | kubectl --as='$SA' create -f -"
refused "an entry that names another team's Secret is refused by the guard" "Secrets only by the derived name" bash -c "jq '.metadata.name=\"ts-osv-0000000100000001\"|.spec.externalAuthConfigRef.name=\"ts-osv-0000000100000001-noauth\"|.spec.headerForward.addHeadersFromSecret[0].valueSecretRef.name=\"records-mcp-auth\"' <<<'$EO' | kubectl --as='$SA' create -f -"
refused "a private endpoint outside the cluster is refused by the guard" "allowPrivateEndpoint is allowed only for a host inside the cluster" bash -c "jq '.metadata.name=\"ts-osv-0000000200000002\"|.spec.externalAuthConfigRef.name=\"ts-osv-0000000200000002-noauth\"|.spec.remoteUrl=\"https://metadata.example/mcp\"' <<<'$EO' | kubectl --as='$SA' create -f -"
AUTH=$(child toolhive.stacklok.dev/v1beta1 MCPExternalAuthConfig "$ENT-noauth" '{"spec":{"type":"unauthenticated"}}')
allowed "the unauthenticated config is created as the controller" bash -c "kubectl --as='$SA' create -f - <<<'$AUTH'"
NPO=$(child networking.k8s.io/v1 NetworkPolicy "$GW" '{"spec":{"podSelector":{"matchLabels":{"app":"virtualmcpserver","toolhive-name":"'$GW'"}},"policyTypes":["Ingress"],"ingress":[{"ports":[{"protocol":"TCP","port":4483}],"from":[]}]}}')
refused "a network policy with no peer list that matches the catalog is refused by the guard" "openagentix-control-plane-guard-registry-gateway" bash -c "kubectl --as='$SA' create -f - <<<'$NPO'"
refused "a write of any other kind in the tools namespace is refused (no right)" "forbidden" kubectl --as="$SA" -n "$TNS" create configmap rg-x --from-literal=a=b
# a delete is judged by the labels
kubectl -n "$TNS" create serviceaccount rg-not-ours >/dev/null
refused "a delete of an account that the controller did not make (no labels) is refused by a guard (which of the policies that judge it answers first is not fixed; hack/ci/guardtest checks each)" "denied request" kubectl --as="$SA" -n "$TNS" delete serviceaccount rg-not-ours
allowed "a delete of the group that the controller made is allowed" kubectl --as="$SA" -n "$TNS" delete mcpgroup.toolhive.stacklok.dev "$GW"
# the identity of a gateway is the controller's alone (ADR 0033 Amendment 8): the policy judges every account but the controller, the cluster admin of this test too
CPY=$(jq -c '.metadata.name="tp-copy-0000000000000000"|.metadata.labels["openagentix.io/registry-gateway"]="tp-copy-0000000000000000"|del(.metadata.ownerReferences)' <<<"$SAO")
refused "an account that copies the identity of a gateway is refused for an account that is not the controller" "belong to the controller" bash -c "kubectl create -f - --dry-run=server <<<'$CPY'"
NOID=$(jq -c '.metadata.labels={team:"x"}|.metadata.annotations={"x.example.invalid/owner":"a"}' <<<"$CPY")
allowed "the same account without the identity is accepted (control)" bash -c "kubectl create -f - --dry-run=server <<<'$NOID'"
refused "the identity label of an account of the controller cannot be removed by an account that is not the controller" "belong to the controller" kubectl -n "$TNS" label serviceaccount "$GW" openagentix.io/registry-gateway- --dry-run=server
refused "the identity annotation of an account of the controller cannot be changed by an account that is not the controller" "belong to the controller" kubectl -n "$TNS" annotate serviceaccount "$GW" openagentix.io/registry-version=9 --overwrite --dry-run=server
allowed "another annotation of an account of the controller can be written by an account that is not the controller (control)" kubectl -n "$TNS" annotate serviceaccount "$GW" x.example.invalid/y=1 --overwrite --dry-run=server
# the link of a gateway (ADR 0033 Amendment 10): the one object the controller writes in the agents namespace. Its Role rule is applied from the render first.
jq -c 'select((.kind=="Role" or .kind=="RoleBinding") and .metadata.name=="openagentix-control-plane" and .metadata.namespace=="kagent")' "$TMP/rg.jsonl" | kubectl apply --server-side --force-conflicts -f - >/dev/null
[ "$(kubectl auth can-i create remotemcpservers.api.kagent.dev -n kagent --as="$SA" 2>/dev/null)" = yes ] && ok "RBAC: with the registry on the controller may create a link (RemoteMCPServer) in the agents namespace" || bad "RBAC: the controller may create a link" "the API server does not say yes"
[ "$(kubectl auth can-i create remotemcpservers.api.kagent.dev -n "$TNS" --as="$SA" 2>/dev/null)" = no ] && ok "RBAC: ...but not in the tools namespace" || bad "RBAC: ...but not in the tools namespace" ""
[ "$(kubectl auth can-i get secrets -n kagent --as="$SA" 2>/dev/null)" = no ] && ok "RBAC: ...and it still reads no Secret" || bad "RBAC: it still reads no Secret" ""
LINK=$(jq -nc --arg gw "$GW" --arg tns "$TNS" --argjson l "{$LBL}" '{apiVersion:"api.kagent.dev/v1alpha3",kind:"RemoteMCPServer",metadata:($l+{name:$gw,namespace:"kagent",annotations:{"openagentix.io/registry-namespace":"team-a","openagentix.io/registry-profile":"lookup","openagentix.io/registry-version":"3"}}),spec:{description:"a tool gateway of the governed registry",url:("http://vmcp-"+$gw+"."+$tns+".svc.cluster.local:4483/mcp"),protocol:"STREAMABLE_HTTP",timeout:"60s",actorJwt:{audiences:[$gw],expirationSeconds:3600}}}')
refused "a link that points at another host is refused by the link guard" "the URL is the Service of this gateway" bash -c "jq '.spec.url=\"http://evil.example.invalid/mcp\"' <<<'$LINK' | kubectl --as='$SA' create -f -"
refused "a link with the shared audience is refused by the link guard" "audiences (exactly the name of the gateway)" bash -c "jq '.spec.actorJwt.audiences=[\"openagentix-vmcp\"]' <<<'$LINK' | kubectl --as='$SA' create -f -"
refused "a link with a key that is not listed is refused by the link guard" "the spec holds only description, url, protocol, timeout and actorJwt" bash -c "jq '.spec.headersFrom=[{name:\"x\"}]' <<<'$LINK' | kubectl --as='$SA' create -f -"
refused "a link with another name is refused by the link guard" "the name must be the derived name" bash -c "jq '.metadata.name=\"toolhive-vmcp\"|.metadata.labels[\"openagentix.io/registry-gateway\"]=\"toolhive-vmcp\"' <<<'$LINK' | kubectl --as='$SA' create -f -"
allowed "the link with the derived name, URL and audience is created as the controller" bash -c "kubectl --as='$SA' create -f - <<<'$LINK'"
refused "an account that is not the controller cannot change the identity of the link" "belong to the controller" kubectl -n kagent annotate remotemcpserver "$GW" openagentix.io/registry-version=9 --overwrite --dry-run=server
allowed "the controller deletes the link" kubectl --as="$SA" -n kagent delete remotemcpserver "$GW"
# garbage collection follows the owner reference: the controller deletes the gateway and the API server removes the entry, the auth config, the account and the binding
allowed "the controller deletes the gateway" kubectl --as="$SA" -n "$TNS" delete virtualmcpserver "$GW"
GC=no
for _ in $(seq 1 120); do
  n=$(kubectl -n "$TNS" get mcpserverentries.toolhive.stacklok.dev,mcpexternalauthconfigs.toolhive.stacklok.dev,serviceaccounts,rolebindings -o name 2>/dev/null | /usr/bin/grep -c "$GW\|$ENT" || true)
  [ "$n" = 0 ] && { GC=yes; break; }
  sleep 2
done
[ "$GC" = yes ] && ok "the objects the gateway owns are removed by the API server after one delete of the gateway" || bad "the objects the gateway owns are removed after one delete" "still there after 240 s: $(kubectl -n "$TNS" get mcpserverentries.toolhive.stacklok.dev,mcpexternalauthconfigs.toolhive.stacklok.dev,serviceaccounts,rolebindings -o name 2>&1 | /usr/bin/grep "$GW\|$ENT" | head -5)"
kubectl -n "$TNS" delete role rg-other-secrets serviceaccount rg-not-ours >/dev/null 2>&1 || true
kubectl delete rolebinding rg-alice rg-bob -n "$RGT" >/dev/null 2>&1 || true

echo
echo "apiserver-test: passed=$PASS failed=$FAIL"
[ "$FAIL" = 0 ]
