#!/usr/bin/env bash
# Guard policies first (issue #317). On an upgrade, apply the admission policies of the new chart BEFORE `helm upgrade`, and wait until the API server
# enforces them.
#
# Why: a release that widens a guarded object and the policy that guards it in the same chart (for example the ClusterRole openagentix-cluster-read and the
# policy openagentix-diagnostics-rbac) fails on the first helm upgrade: "UPGRADE FAILED: cannot patch ... denied request". Helm applies the kinds it knows
# in its install order and puts ValidatingAdmissionPolicy after ClusterRole (see the order of `helm template`), and it goes on after an error, so the role
# is patched while the stored policy is still the OLD one, and only then the policy is updated. That is why the policy already has the new text after the
# failure and a second run passes. Even a policy applied just before the role is enforced a moment late, so the order alone is not enough: this script
# applies the policies first AND waits until the API server enforces them. The policy is never weakened and never removed.
#
#   hack/guard-first.sh [rendered.jsonl]     the chart render as one JSON document per line (default: standard input)
#
# 1. From the render: every ValidatingAdmissionPolicy and ValidatingAdmissionPolicyBinding. Only those whose policy is ALREADY stored are used: on a first
#    install there is no old policy, so nothing can refuse (exit 0, "skipped"). A stored policy that the render no longer has is not touched.
# 2. Server-side apply of those objects (field manager openagentix-install, the one install.sh uses for its own convergence).
# 3. Wait. A policy has no status that says "enforced" (status.observedGeneration is not there, status.typeChecking only checks the expressions). So the
#    script observes what matters: a server-side DRY RUN of the rendered objects the policies match (by resource name, or all when a rule says "*") must
#    not be refused by one of these policies, GUARD_PASSES times in a row (default 3, so that an API server that is behind is likely seen). A dry run runs
#    admission and writes nothing. Any other error of a dry run (a missing namespace, a CRD not there yet) is not a policy refusal and is ignored.
# 4. Not enforced after GUARD_TRIES probes (default 60, GUARD_SLEEP seconds apart, default 2): exit 1 with the last refusal. Only the guard policies were
#    changed; run the installer again.
# It reads and applies the guard policies only. Helm still applies everything, and the guard is on the whole time: there is no window without it.
#
# Env: KUBECTL (default kubectl), KUBE_CONTEXT (optional, passed as --context), GUARD_TRIES, GUARD_SLEEP, GUARD_PASSES.
# Chart-only users (no install.sh): helm template <release> <chart> -n <ns> -f <values> | hack/guard-first.sh   (needs jq), then helm upgrade.
# Tests: hack/ci/guard-first-test.sh (fake kubectl, no cluster).
set -uo pipefail
K=${KUBECTL:-kubectl}
KC=(); [ -z "${KUBE_CONTEXT:-}" ] || KC=(--context "$KUBE_CONTEXT")
TRIES=${GUARD_TRIES:-60}; SLEEP=${GUARD_SLEEP:-2}; PASSES=${GUARD_PASSES:-3}
W=$(mktemp -d); trap 'rm -rf "$W"' EXIT
if [ -n "${1:-}" ]; then cp "$1" "$W/render" || { echo "ERROR: cannot read $1" >&2; exit 1; }; else cat > "$W/render"; fi
kc(){ $K ${KC[@]+"${KC[@]}"} "$@"; }

jq -c 'select(.kind=="ValidatingAdmissionPolicy")' "$W/render" > "$W/policies"
if [ ! -s "$W/policies" ]; then echo "Guard policies first: skipped (this render has no admission policy)"; exit 0; fi

# which of the rendered policies are stored already
: > "$W/live"
while IFS= read -r n; do
  if kc get validatingadmissionpolicy "$n" -o name >/dev/null 2>"$W/err"; then echo "$n" >> "$W/live"
  elif ! grep -q 'NotFound' "$W/err"; then
    echo "ERROR: cannot read the ValidatingAdmissionPolicy $n: $(head -c 300 "$W/err")" >&2
    echo "Nothing was changed." >&2; exit 1
  fi
done < <(jq -r '.metadata.name' "$W/policies")
if [ ! -s "$W/live" ]; then echo "Guard policies first: skipped (no policy of this render is stored yet: a first install has no old policy to wait for)"; exit 0; fi

# the policies and the bindings of those policies, as they are rendered
jq -c --slurpfile live <(jq -R . "$W/live") '
  select((.kind=="ValidatingAdmissionPolicy" and (.metadata.name|IN($live[])))
      or (.kind=="ValidatingAdmissionPolicyBinding" and (.spec.policyName|IN($live[]))))' "$W/render" > "$W/guards"
# the objects the policies match: by lower-case plural of the kind (Policy -> policies), or every object when a rule names "*" or "*/*"
jq -c --slurpfile live <(jq -R . "$W/live") '
  [select(.kind=="ValidatingAdmissionPolicy" and (.metadata.name|IN($live[])))|(.spec.matchConstraints.resourceRules//[])[]|(.resources//[])[]]' "$W/render" \
  | jq -s -c 'add//[]' > "$W/resources"
jq -c --slurpfile res "$W/resources" '
  def plural: (.kind|ascii_downcase) as $k|if ($k|endswith("y")) then ($k[0:-1]+"ies") else ($k+"s") end;
  select(.kind!="ValidatingAdmissionPolicy" and .kind!="ValidatingAdmissionPolicyBinding")
  | select(($res[0]|any(.=="*" or .=="*/*")) or (plural as $p|$res[0]|any(.==$p)))' "$W/render" > "$W/probe"

names=$(tr '\n' ' ' < "$W/live")
echo "Guard policies first: applying ${names}before helm (the policies stay on; nothing is removed or weakened)"
if ! kc apply --server-side --force-conflicts --field-manager=openagentix-install -f - < "$W/guards" >"$W/out" 2>&1; then
  echo "ERROR: could not apply the guard policies: $(head -c 400 "$W/out")" >&2; echo "Nothing else was changed." >&2; exit 1
fi

if [ ! -s "$W/probe" ]; then
  echo "Guard policies first: the render has no object these policies match, so there is nothing to probe"
  exit 0
fi
clean=0; last=""
for i in $(seq 1 "$TRIES"); do
  kc apply --server-side --force-conflicts --dry-run=server --field-manager=openagentix-install -f - < "$W/probe" >"$W/out" 2>&1
  hit=""
  while IFS= read -r n; do
    if grep -qF "ValidatingAdmissionPolicy '$n'" "$W/out"; then hit=$n; last=$(grep -F "ValidatingAdmissionPolicy '$n'" "$W/out" | head -1 | cut -c1-400); break; fi
  done < "$W/live"
  if [ -z "$hit" ]; then
    clean=$((clean+1))
    if [ "$clean" -ge "$PASSES" ]; then echo "Guard policies first: enforced (the rendered objects pass the stored policies, $PASSES probes in a row, after $i probes)"; exit 0; fi
  else
    clean=0
  fi
  sleep "$SLEEP"
done
echo "ERROR: the API server still refuses the rendered objects with the policy ${hit:-?} after $TRIES probes: $last" >&2
echo "Only the guard policies were changed. Run the installer again; if it persists the render is refused by the guard for a real reason." >&2
exit 1
