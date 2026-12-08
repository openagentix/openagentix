#!/usr/bin/env bash
# Tests for hack/guard-first.sh (issue #317) with a fake `kubectl` (no cluster). The case of the issue: an upgrade widens a ClusterRole and the admission
# policy that guards it in the same chart. The API server enforces the stored policy a moment after it is stored, so the first dry-run write of the new role
# is still refused by the OLD policy. The script must apply the live policies first, wait until the new role is accepted, and only then let helm run.
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1"; echo "       got:  $2"; echo "       want: $3"; F=1; fi; }
G=/usr/bin/grep
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
mkdir -p "$D/bin" "$D/live"
# The fake kubectl. State: $D/live/<kind>.<name> exists = that object is stored. $D/deny = how many dry-run writes are still refused by the old policy.
cat > "$D/bin/kubectl" <<EOF
#!/usr/bin/env bash
a=(); while [ \$# -gt 0 ]; do case "\$1" in --context) shift 2;; --context=*) shift;; *) a+=("\$1"); shift;; esac; done
echo "\${a[*]}" >> "$D/calls"
case "\${a[0]}" in
  get) if [ -n "\${FAKE_GET_ERROR:-}" ]; then echo "Error from server (Forbidden): cannot get" >&2; exit 1; fi
       f="$D/live/\${a[1]}.\${a[2]}"; [ -f "\$f" ] || { echo "Error from server (NotFound): \${a[1]} \"\${a[2]}\" not found" >&2; exit 1; }
       cat "\$f";;
  apply) case " \${a[*]} " in
    *" --dry-run=server "*) cat > "$D/probe.last"; echo probe >> "$D/events"
       n=\$(cat "$D/deny" 2>/dev/null || echo 0)
       if [ "\$n" -gt 0 ]; then echo \$((n-1)) > "$D/deny"
         echo "Error from server (Forbidden): clusterroles.rbac.authorization.k8s.io \"openagentix-cluster-read\" is forbidden: ValidatingAdmissionPolicy 'openagentix-diagnostics-rbac' with binding 'openagentix-diagnostics-rbac' denied request: openagentix-cluster-read may hold only get and list on pods, events" >&2; exit 1; fi
       exit 0;;
    *) cat > "$D/applied"; echo apply >> "$D/events"; exit 0;;
  esac;;
esac
EOF
chmod +x "$D/bin/kubectl"
export KUBECTL="$D/bin/kubectl" GUARD_SLEEP=0 GUARD_TRIES=20 GUARD_PASSES=3
reset(){ rm -rf "$D/live" "$D/calls" "$D/events" "$D/applied" "$D/probe.last" "$D/deny"; mkdir -p "$D/live"; : > "$D/events"; : > "$D/calls"; }
VAP='{"apiVersion":"admissionregistration.k8s.io/v1","kind":"ValidatingAdmissionPolicy","metadata":{"name":"openagentix-diagnostics-rbac"},"spec":{"matchConstraints":{"resourceRules":[{"apiGroups":["rbac.authorization.k8s.io"],"apiVersions":["*"],"operations":["CREATE","UPDATE"],"resources":["clusterroles","roles","rolebindings","clusterrolebindings"]}]}}}'
VAPB='{"apiVersion":"admissionregistration.k8s.io/v1","kind":"ValidatingAdmissionPolicyBinding","metadata":{"name":"openagentix-diagnostics-rbac"},"spec":{"policyName":"openagentix-diagnostics-rbac","validationActions":["Deny"]}}'
ROLE='{"apiVersion":"rbac.authorization.k8s.io/v1","kind":"ClusterRole","metadata":{"name":"openagentix-cluster-read"},"rules":[{"apiGroups":[""],"resources":["pods","events","services"],"verbs":["get","list"]}]}'
DEP='{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"console","namespace":"openagentix-system"},"spec":{}}'
R="$D/render.jsonl"; printf '%s\n' "$ROLE" "$VAP" "$VAPB" "$DEP" > "$R"
live_policy(){ echo '{}' > "$D/live/validatingadmissionpolicy.openagentix-diagnostics-rbac"; echo '{}' > "$D/live/validatingadmissionpolicybinding.openagentix-diagnostics-rbac"; }
run(){ RELEASE=openagentix KUBE_CONTEXT=kind-x bash hack/guard-first.sh "${1:-$R}" 2>&1; }

echo "# the issue: the live policy is the old one, the first dry-run writes of the widened role are refused by it"
reset; live_policy; echo 4 > "$D/deny"; OUT=$(run); RC=$?
t "exit 0 after the new policy is enforced" "$RC" 0
t "the live policy and its binding were applied" "$(jq -r '.kind' "$D/applied" | sort | tr '\n' ' ')" "ValidatingAdmissionPolicy ValidatingAdmissionPolicyBinding "
t "the role and the Deployment were not applied" "$(jq -r '.kind' "$D/applied" | $G -c -E 'ClusterRole$|Deployment')" 0
t "it applied the policies before it probed" "$(head -1 "$D/events")" apply
t "it kept probing through the refusals (4 refused, then 3 clean passes)" "$($G -c probe "$D/events")" 7
t "the probe holds the ClusterRole (a kind the policy matches)" "$(jq -r '.kind' "$D/probe.last" | tr '\n' ' ')" "ClusterRole "
t "the probes are server-side dry runs" "$($G '^apply' "$D/calls" | $G -v -e '--dry-run=server' | wc -l | tr -d ' ')" 1
t "it says what it waited for" "$(printf '%s\n' "$OUT" | $G -c 'enforced')" 1

echo "# the new policy is enforced at once"
reset; live_policy; OUT=$(run); RC=$?
t "exit 0" "$RC" 0
t "three clean probes, no more" "$($G -c probe "$D/events")" 3

echo "# the API server never enforces the new policy: stop before helm (exit 1)"
reset; live_policy; echo 1000 > "$D/deny"; OUT=$(run); RC=$?
t "exit 1" "$RC" 1
t "it names the policy that still refuses" "$(printf '%s\n' "$OUT" | $G -c "openagentix-diagnostics-rbac")" 2
t "it says only the guard policies were changed" "$(printf '%s\n' "$OUT" | $G -c 'Only the guard policies were changed')" 1

echo "# a first install: the policy is not stored yet, nothing to do (there is no old policy to wait for)"
reset; OUT=$(run); RC=$?
t "exit 0" "$RC" 0
t "no apply" "$($G -c '^apply' "$D/calls")" 0
t "it says it skipped" "$(printf '%s\n' "$OUT" | $G -c 'skipped')" 1

echo "# a render without a policy (the feature is off)"
reset; live_policy; $G -v ValidatingAdmission "$R" > "$D/nopol.jsonl"; OUT=$(run "$D/nopol.jsonl"); RC=$?
t "exit 0, no cluster call at all" "$RC:$(wc -l < "$D/calls" | tr -d ' ')" "0:0"

echo "# a policy that went away from the chart is not touched (helm removes it)"
reset; echo '{}' > "$D/live/validatingadmissionpolicy.openagentix-old-one"; OUT=$(run); RC=$?
t "exit 0 and no apply" "$RC:$($G -c '^apply' "$D/calls")" "0:0"

echo "# a read that fails for another reason than NotFound stops the install"
reset; live_policy; OUT=$(FAKE_GET_ERROR=1 run); RC=$?
t "exit 1" "$RC" 1

echo "# a policy that matches every resource probes every rendered object"
reset; live_policy; jq -c '.spec.matchConstraints.resourceRules[0].resources=["*"]' <<<"$VAP" > "$D/vap-all"
printf '%s\n' "$ROLE" "$(cat "$D/vap-all")" "$VAPB" "$DEP" > "$D/all.jsonl"; OUT=$(run "$D/all.jsonl"); RC=$?
t "exit 0" "$RC" 0
t "the probe holds the role and the Deployment" "$(jq -r '.kind' "$D/probe.last" | sort | tr '\n' ' ')" "ClusterRole Deployment "

echo "# install.sh runs the script before helm upgrade, and only on an upgrade (the release exists)"
CALL=$($G -n 'bash hack/guard-first.sh' install.sh | head -1 | cut -d: -f1)
HELM=$($G -n '^helm upgrade --install' install.sh | head -1 | cut -d: -f1)
t "install.sh calls hack/guard-first.sh" "$([ -n "$CALL" ] && echo yes || echo no)" yes
t "the call is before helm upgrade" "$([ -n "$CALL" ] && [ -n "$HELM" ] && [ "$CALL" -lt "$HELM" ] && echo yes || echo no)" yes
t "the call is inside an if that asks whether the release exists" "$(sed -n "$((CALL-3)),$((CALL))p" install.sh | $G -c 'helm_has "\$RELEASE"')" 1
exit $F
