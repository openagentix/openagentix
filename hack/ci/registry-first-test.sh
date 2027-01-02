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

# The fake kubectl. Every call is one line of $D/calls. State: $D/ns = namespaces that exist, $D/pre/<resource>.<name> = objects that exist before the run (JSON),
# $D/stored.<resource>.<name> = policies and bindings the run stored. A stored policy is not yet observed for its first $UNOBS reads (the API server has not
# reported on it); $D/events records "read <name> unobserved|observed" and "apply <kinds>" in order. FAIL_KIND makes an apply that holds that kind fail.
cat > "$D/bin/kubectl" <<EOS
#!/usr/bin/env bash
a=(); while [ \$# -gt 0 ]; do case "\$1" in --context) shift 2;; --context=*) shift;; -n) shift 2;; *) a+=("\$1"); shift;; esac; done
echo "\${a[*]}" >> "$D/calls"
case "\${a[0]}" in
  get)
    case "\${a[1]}" in
      namespace) grep -qxF "\${a[2]}" "$D/ns" 2>/dev/null && exit 0; echo 'Error from server (NotFound)' >&2; exit 1;;
      validatingadmissionpolicy|validatingadmissionpolicybinding)
        r="\${a[1]}"; n="\${a[2]}"
        if [ -f "$D/stored.\$r.\$n" ]; then
          if [ "\$r" = validatingadmissionpolicy ]; then
            c=\$(cat "$D/stored.\$r.\$n"); if [ "\$c" -lt "\${UNOBS:-0}" ]; then echo \$((c+1)) > "$D/stored.\$r.\$n"; echo "read \$n unobserved" >> "$D/events"; echo '{"metadata":{"generation":2},"status":{"observedGeneration":1}}'; exit 0; fi
            echo "read \$n observed" >> "$D/events"; echo '{"metadata":{"generation":2},"status":{"observedGeneration":2}}'; exit 0
          fi
          echo '{"metadata":{}}'; exit 0
        fi
        [ -f "$D/pre/\$r.\$n" ] && { cat "$D/pre/\$r.\$n"; exit 0; }
        echo 'Error from server (NotFound)' >&2; exit 1;;
      resourcequota) echo '{"status":{"used":{"a":"0","b":"0","c":"0","d":"0","e":"0"}}}'; exit 0;;
    esac;;
  create) [ "\${a[1]}" = namespace ] && echo "\${a[2]}" >> "$D/ns"; exit 0;;
  apply) f="$D/applied.\$(wc -l < "$D/calls" | tr -d ' ')"; cat > "\$f"
    echo "apply \$(jq -r '.kind' "\$f" | sort -u | paste -sd, -)" >> "$D/events"
    if [ -n "\${FAIL_KIND:-}" ] && jq -e --arg k "\$FAIL_KIND" 'select(.kind==\$k)' "\$f" >/dev/null 2>&1; then echo boom >&2; exit 1; fi
    for r in validatingadmissionpolicy validatingadmissionpolicybinding; do
      jq -r --arg r "\$r" 'select((.kind|ascii_downcase)==\$r)|\$r+"."+.metadata.name' "\$f" | while read -r k; do [ -n "\$k" ] && echo 0 > "$D/stored.\$k"; done
    done
    exit 0;;
  wait|label|annotate|patch) exit 0;;
esac
exit 0
EOS
chmod +x "$D/bin/kubectl"
: > "$D/calls"; echo openagentix-system > "$D/ns"; echo team-a >> "$D/ns"; mkdir -p "$D/pre"

run() { : > "$D/calls"; : > "$D/events"; rm -f "$D"/applied.* "$D"/stored.*; UNOBS=${UNOBS:-2} KUBECTL="$D/bin/kubectl" RELEASE=openagentix RELEASE_NS=openagentix-system REGISTRY_FIRST_TRIES=3 REGISTRY_FIRST_SLEEP=0 bash hack/registry-first.sh < "${1:-$D/render}" > "$D/out" 2>&1; echo $?; }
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
# the wait: the API server has not reported on a stored policy for its first reads (UNOBS=2), and the fake records each read. No CRD may be applied before the
# last read of each policy said "observed", and the script must have read again and again (at least UNOBS + 1 reads) until then.
cr=$(grep -n '^apply CustomResourceDefinition' "$D/events" | head -1 | cut -d: -f1)
for pn in openagentix-registry-guard openagentix-control-plane-guard-registry; do
  t "policy $pn: the script read it as not observed twice, then as observed, all before the first CRD apply" "$(head -n "$((cr-1))" "$D/events" | grep "^read $pn " | paste -sd, - | sed 's/read [a-z-]* //g')" "unobserved,unobserved,observed"
done
t "the first CRD apply is the next event after the last observed read" "$(sed -n "$((cr-1))p" "$D/events" | cut -d' ' -f1,3)" "read observed"

# a render with no registry object: the script does nothing
grep -v '"kind":"ToolServer"' "$D/render" > "$D/render.none"
rc=$(run "$D/render.none"); t "a render without a registry object: exit 0" "$rc" 0
t "and no apply, no create (nothing is touched)" "$(grep -c '^apply\|^create' "$D/calls")" 0

# a guard that is not there: the script refuses to apply CRDs (fail closed)
grep -v 'ValidatingAdmissionPolicy' "$D/render" > "$D/render.noguard"
rc=$(run "$D/render.noguard"); t "a render with seeds and no registry guard policy: refused" "$rc" 1
t "and no CRD was applied" "$(grep -c '^apply' "$D/calls")" 0

# only the apply of the guard policies fails (the other applies would work): no CRD and no quota apply is attempted
: > "$D/calls"; : > "$D/events"; rm -f "$D"/applied.* "$D"/stored.*
FAIL_KIND=ValidatingAdmissionPolicy KUBECTL="$D/bin/kubectl" RELEASE=openagentix RELEASE_NS=openagentix-system REGISTRY_FIRST_TRIES=2 REGISTRY_FIRST_SLEEP=0 bash hack/registry-first.sh < "$D/render" > "$D/out" 2>&1; rc=$?
t "the guard cannot be applied: the script stops with an error" "$rc" 1
t "and it says nothing else was changed" "$(grep -c 'Nothing else was changed\|nothing else was changed' "$D/out")" 1
t "the guard apply was attempted" "$(grep -c '^apply ValidatingAdmissionPolicy' "$D/events")" 1
t "and no CRD apply and no quota apply was attempted after it" "$(grep -c '^apply .*\(CustomResourceDefinition\|ResourceQuota\)' "$D/events")" 0

# guards that exist already (issue #434, review): another release's object is not taken over
pre() { mkdir -p "$D/pre"; rm -f "$D"/pre/*; jq -nc --arg r "$2" --arg n "$3" '{metadata:{annotations:{"meta.helm.sh/release-name":$r,"meta.helm.sh/release-namespace":$n}}}' > "$D/pre/$1"; }
runpre() { : > "$D/calls"; : > "$D/events"; rm -f "$D"/applied.* "$D"/stored.*; KUBECTL="$D/bin/kubectl" RELEASE=openagentix RELEASE_NS=openagentix-system REGISTRY_FIRST_TRIES=3 REGISTRY_FIRST_SLEEP=0 bash hack/registry-first.sh < "$D/render" > "$D/out" 2>&1; echo $?; }
pre validatingadmissionpolicy.openagentix-registry-guard other-release openagentix-system
rc=$(runpre); t "a guard policy that belongs to another release name: the script stops" "$rc" 1
t "and it names the object and says nothing was changed" "$(grep -c 'ValidatingAdmissionPolicy openagentix-registry-guard.*other-release.*nothing else was changed\|ValidatingAdmissionPolicy openagentix-registry-guard.*other-release.*Nothing was changed' "$D/out")" 1
t "and nothing was applied or created (not the other guards, not the namespace)" "$(grep -c '^apply\|^create' "$D/calls")" 0
pre validatingadmissionpolicybinding.openagentix-control-plane-guard-registry openagentix other-ns
rc=$(runpre); t "a guard binding that belongs to another release namespace: the script stops" "$rc" 1
t "and nothing was applied" "$(grep -c '^apply\|^create' "$D/calls")" 0
pre validatingadmissionpolicy.openagentix-registry-guard openagentix openagentix-system
rc=$(runpre); t "a guard that belongs to this release (same name and namespace): the script goes on" "$rc" 0
t "and the guards are applied (idempotent)" "$(grep -c '^apply ValidatingAdmissionPolicy' "$D/events")" 1
rm -f "$D"/pre/*
[ "$F" = 0 ] && echo "registry-first tests passed" || { echo "registry-first tests FAILED"; exit 1; }
