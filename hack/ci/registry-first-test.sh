#!/usr/bin/env bash
# Tests for hack/registry-first.sh (issue #434, ADR 0033 Amendment 11, point 9) with a fake `kubectl` (no cluster). With the registry on and seeds in the render, the script
# must make the registry kinds and their quotas exist before Helm, and it must put the registry guard policies and their bindings in place BEFORE the first registry kind
# (the CRDs), so the kinds never exist without their guard. The test reads the order of the calls the fake kubectl recorded.
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1"; echo "       got:  $2"; echo "       want: $3"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
mkdir -p "$D/bin"

# The render: five CRDs, two registry guard policies with their bindings, one policy of another group, quotas, and seeded objects.
PL='["toolservers","toolserverversions","toolprofiles","toolprofileversions","registryapprovals"]'
{
  for p in toolservers toolserverversions toolprofiles toolprofileversions registryapprovals; do
    jq -nc --arg p "$p" '{apiVersion:"apiextensions.k8s.io/v1",kind:"CustomResourceDefinition",metadata:{name:($p+".openagentix.io")},spec:{group:"openagentix.io",names:{plural:$p}}}'
  done
  jq -nc '{apiVersion:"apiextensions.k8s.io/v1",kind:"CustomResourceDefinition",metadata:{name:"agentdefinitions.openagentix.io"},spec:{group:"openagentix.io",names:{plural:"agentdefinitions"}}}'
  jq -nc --argjson pl "$PL" '{apiVersion:"admissionregistration.k8s.io/v1",kind:"ValidatingAdmissionPolicy",metadata:{name:"openagentix-registry-guard"},spec:{matchConstraints:{resourceRules:[{apiGroups:["openagentix.io"],resources:$pl}]}}}'
  jq -nc '{apiVersion:"admissionregistration.k8s.io/v1",kind:"ValidatingAdmissionPolicyBinding",metadata:{name:"openagentix-registry-guard"},spec:{policyName:"openagentix-registry-guard"}}'
  jq -nc '{apiVersion:"admissionregistration.k8s.io/v1",kind:"ValidatingAdmissionPolicy",metadata:{name:"openagentix-control-plane-guard-registry"},spec:{matchConstraints:{resourceRules:[{apiGroups:["openagentix.io"],resources:["toolservers","registryapprovals"]}]}}}'
  jq -nc '{apiVersion:"admissionregistration.k8s.io/v1",kind:"ValidatingAdmissionPolicyBinding",metadata:{name:"openagentix-control-plane-guard-registry"},spec:{policyName:"openagentix-control-plane-guard-registry"}}'
  jq -nc '{apiVersion:"admissionregistration.k8s.io/v1",kind:"ValidatingAdmissionPolicy",metadata:{name:"openagentix-agent-guard"},spec:{matchConstraints:{resourceRules:[{apiGroups:["openagentix.io"],resources:["agentdefinitions"]}]}}}'
  jq -nc '{apiVersion:"admissionregistration.k8s.io/v1",kind:"ValidatingAdmissionPolicyBinding",metadata:{name:"openagentix-agent-guard"},spec:{policyName:"openagentix-agent-guard"}}'
  jq -nc '{apiVersion:"admissionregistration.k8s.io/v1",kind:"ValidatingAdmissionPolicy",metadata:{name:"openagentix-gateway-guard"},spec:{matchConstraints:{resourceRules:[{apiGroups:["toolhive.stacklok.dev"],resources:["virtualmcpservers"]}]}}}'
  jq -nc '{apiVersion:"v1",kind:"ResourceQuota",metadata:{name:"openagentix-registry",namespace:"team-a"},spec:{hard:{"count/toolservers.openagentix.io":"10"}}}'
  jq -nc '{apiVersion:"openagentix.io/v1alpha1",kind:"ToolServer",metadata:{name:"osv",namespace:"openagentix-system"}}'
} > "$D/render"

# The fake kubectl. Every call is one line of $D/calls. State: $D/ns = namespaces that exist, $D/pol = policies stored, $D/quota = counted quotas.
cat > "$D/bin/kubectl" <<EOS
#!/usr/bin/env bash
a=(); while [ \$# -gt 0 ]; do case "\$1" in --context) shift 2;; --context=*) shift;; -n) shift 2;; *) a+=("\$1"); shift;; esac; done
echo "\${a[*]}" >> "$D/calls"
case "\${a[0]}" in
  get)
    case "\${a[1]}" in
      namespace) grep -qxF "\${a[2]}" "$D/ns" 2>/dev/null && exit 0; echo 'Error from server (NotFound)' >&2; exit 1;;
      validatingadmissionpolicy) # the generation is seen at once (observedGeneration = generation)
        echo '{"metadata":{"generation":1},"status":{"observedGeneration":1}}'; exit 0;;
      resourcequota) echo '{"status":{"used":{"a":"0","b":"0","c":"0","d":"0","e":"0"}}}'; exit 0;;
    esac;;
  create) [ "\${a[1]}" = namespace ] && echo "\${a[2]}" >> "$D/ns"; exit 0;;
  apply) cat > "$D/applied.\$(wc -l < "$D/calls" | tr -d ' ')"; exit 0;;
  wait|label|annotate|patch) exit 0;;
esac
exit 0
EOS
chmod +x "$D/bin/kubectl"
: > "$D/calls"; echo openagentix-system > "$D/ns"; echo team-a >> "$D/ns"

run() { : > "$D/calls"; KUBECTL="$D/bin/kubectl" RELEASE=openagentix RELEASE_NS=openagentix-system REGISTRY_FIRST_TRIES=3 REGISTRY_FIRST_SLEEP=0 bash hack/registry-first.sh < "${1:-$D/render}" > "$D/out" 2>&1; echo $?; }
line() { grep -n "$1" "$D/calls" | head -1 | cut -d: -f1; }
applied_of() { for f in "$D"/applied.*; do jq -r '[.kind,.metadata.name]|join("/")' "$f" 2>/dev/null; done; }

rc=$(run)
t "the script succeeds on a render with seeds" "$rc" 0
# which objects were applied, in which call
for f in "$D"/applied.*; do n=${f##*.}; printf '%s\t%s\n' "$n" "$(jq -r '[.kind,.metadata.name]|join("/")' "$f" | paste -sd, -)" ; done | sort -n > "$D/order"
first_pol=$(grep -n 'ValidatingAdmissionPolicy' "$D/order" | head -1 | cut -d: -f1)
first_crd=$(grep -n 'CustomResourceDefinition' "$D/order" | head -1 | cut -d: -f1)
first_quota=$(grep -n 'ResourceQuota' "$D/order" | head -1 | cut -d: -f1)
t "the registry guard policies and bindings are applied" "$(grep -c 'ValidatingAdmissionPolicy/openagentix-registry-guard\|ValidatingAdmissionPolicyBinding/openagentix-registry-guard' "$D/order")" 1
t "and the second registry guard" "$(grep -c 'openagentix-control-plane-guard-registry' "$D/order")" 1
t "a policy of another group (the agent guard, the gateway guard) is not applied here" "$(grep -c 'agent-guard\|gateway-guard' "$D/order")" 0
t "the guards are applied before the first registry CRD" "$([ "$first_pol" -lt "$first_crd" ] && echo before || echo "after ($first_pol $first_crd)")" before
t "the CRDs are applied before the quotas" "$([ "$first_crd" -lt "$first_quota" ] && echo before || echo after)" before
t "exactly the five registry CRDs are applied, not the agent CRD" "$(for f in "$D"/applied.*; do jq -r 'select(.kind=="CustomResourceDefinition")|.metadata.name' "$f"; done | sort | paste -sd, -)" "registryapprovals.openagentix.io,toolprofiles.openagentix.io,toolprofileversions.openagentix.io,toolservers.openagentix.io,toolserverversions.openagentix.io"
t "the policies and the bindings are marked for Helm to adopt (managed-by, release name and namespace)" "$(for f in "$D"/applied.*; do jq -r 'select(.kind|test("^ValidatingAdmissionPolicy"))|[(.metadata.labels["app.kubernetes.io/managed-by"]//"-"),(.metadata.annotations["meta.helm.sh/release-name"]//"-"),(.metadata.annotations["meta.helm.sh/release-namespace"]//"-")]|join(" ")' "$f"; done | sort -u)" "Helm openagentix openagentix-system"
# the wait: the script reads the policy's status before the CRDs
t "the script waits for the guard policies (reads their observed generation) before it applies a CRD" "$(a=$(line 'get validatingadmissionpolicy'); [ -n "$a" ] && { [ "$a" -lt "$(grep -n 'apply' "$D/calls" | sed -n 2p | cut -d: -f1)" ] && echo waited || echo late; } || echo never)" waited

# a render with no registry object: the script does nothing
grep -v '"kind":"ToolServer"' "$D/render" > "$D/render.none"
rc=$(run "$D/render.none"); t "a render without a registry object: exit 0" "$rc" 0
t "and no apply, no create (nothing is touched)" "$(grep -c '^apply\|^create' "$D/calls")" 0

# a guard that is not there: the script refuses to apply CRDs (fail closed)
grep -v 'ValidatingAdmissionPolicy' "$D/render" > "$D/render.noguard"
rc=$(run "$D/render.noguard"); t "a render with seeds and no registry guard policy: refused" "$rc" 1
t "and no CRD was applied" "$(grep -c '^apply' "$D/calls")" 0

# the guard apply fails: no CRD
cat > "$D/bin/kubectl.fail" <<EOS
#!/usr/bin/env bash
case "\$*" in *apply*) echo "boom" >&2; exit 1;; esac
exec "$D/bin/kubectl" "\$@"
EOS
chmod +x "$D/bin/kubectl.fail"
: > "$D/calls"; KUBECTL="$D/bin/kubectl.fail" RELEASE=openagentix RELEASE_NS=openagentix-system REGISTRY_FIRST_TRIES=2 REGISTRY_FIRST_SLEEP=0 bash hack/registry-first.sh < "$D/render" > "$D/out" 2>&1; rc=$?
t "the guard cannot be applied: the script stops with an error" "$rc" 1
t "and it says nothing else was changed" "$(grep -c 'Nothing else was changed\|nothing else was changed' "$D/out")" 1
[ "$F" = 0 ] && echo "registry-first tests passed" || { echo "registry-first tests FAILED"; exit 1; }
