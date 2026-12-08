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
# 5. Ownership: a stored policy or binding is applied only when its annotations meta.helm.sh/release-name and meta.helm.sh/release-namespace are the release
#    this script runs for (RELEASE and RELEASE_NS). A stored one that belongs to another release or to nobody stops the script with exit 1 BEFORE anything is
#    applied (Helm would refuse it too). A binding that is not stored is left for Helm to create.
# It reads and applies the guard policies only. Helm still applies everything, and the guard is on the whole time: there is no window without it.
#
# Limits, stated plainly:
#  - A new policy that is WIDER than the old one is in force for the old workloads from the moment it is applied until Helm has finished, and it stays in
#    force if Helm then fails. A new policy that is NARROWER can refuse writes of the OLD controller for the length of the probe and of the Helm run.
#  - The objects to probe are found by the resource name of their kind (`kubectl api-resources`, one call; a plural guess when that call fails or does not
#    know the kind). A guard that matches only the controller's ServiceAccount (the control plane guards) is not exercised by this probe, which runs as
#    the person who runs the installer, so for such a guard the wait proves nothing; the policy is applied first all the same.
#
# Env: KUBECTL (default kubectl), KUBE_CONTEXT (optional, passed as --context), RELEASE (default openagentix), RELEASE_NS (default openagentix-system),
# GUARD_TRIES, GUARD_SLEEP, GUARD_PASSES.
# Chart-only users (no install.sh): RELEASE=<release> RELEASE_NS=<ns> hack/guard-first.sh <(helm template <release> <chart> -n <ns> -f <values>)   (needs jq and
# kubectl), or pipe the render on standard input; then helm upgrade. Set RELEASE and RELEASE_NS to the release you are upgrading: they decide which stored
# policies count as yours.
# Tests: hack/ci/guard-first-test.sh (fake kubectl, no cluster).
set -uo pipefail
K=${KUBECTL:-kubectl}
KC=(); [ -z "${KUBE_CONTEXT:-}" ] || KC=(--context "$KUBE_CONTEXT")
RELEASE=${RELEASE:-openagentix}; RELEASE_NS=${RELEASE_NS:-openagentix-system}
TRIES=${GUARD_TRIES:-60}; SLEEP=${GUARD_SLEEP:-2}; PASSES=${GUARD_PASSES:-3}
W=$(mktemp -d); trap 'rm -rf "$W"' EXIT
if [ -n "${1:-}" ]; then cp "$1" "$W/render" || { echo "ERROR: cannot read $1" >&2; exit 1; }; else cat > "$W/render"; fi
kc(){ $K ${KC[@]+"${KC[@]}"} "$@"; }

jq -c 'select(.kind=="ValidatingAdmissionPolicy")' "$W/render" > "$W/policies"
if [ ! -s "$W/policies" ]; then echo "Guard policies first: skipped (this render has no admission policy)"; exit 0; fi

# which of the rendered policies and bindings are stored already, and whose they are
: > "$W/live"; : > "$W/livebind"; : > "$W/bad"
owned(){ jq -e --arg r "$RELEASE" --arg n "$RELEASE_NS" '(.metadata.annotations["meta.helm.sh/release-name"]//"")==$r and (.metadata.annotations["meta.helm.sh/release-namespace"]//"")==$n' "$W/stored" >/dev/null 2>&1; }
# probe_stored <resource> <name>: 0 stored and ours, 1 not stored, 2 stored and not ours (recorded in $W/bad); a read error stops the script
probe_stored(){
  if kc get "$1" "$2" -o json >"$W/stored" 2>"$W/err"; then
    if owned; then return 0; fi
    echo "$1/$2" >> "$W/bad"; return 2
  elif grep -q 'NotFound' "$W/err"; then return 1
  else echo "ERROR: cannot read the $1 $2: $(head -c 300 "$W/err")" >&2; echo "Nothing was changed." >&2; exit 1
  fi
}
while IFS= read -r n; do
  if probe_stored validatingadmissionpolicy "$n"; then echo "$n" >> "$W/live"; fi
done < <(jq -r '.metadata.name' "$W/policies")
while IFS=$'\t' read -r n pol; do
  grep -qxF "$pol" "$W/live" || continue
  if probe_stored validatingadmissionpolicybinding "$n"; then echo "$n" >> "$W/livebind"; fi
done < <(jq -r 'select(.kind=="ValidatingAdmissionPolicyBinding")|[.metadata.name,.spec.policyName]|@tsv' "$W/render")
if [ -s "$W/bad" ]; then
  echo "ERROR: these objects are stored but do not belong to the release $RELEASE in $RELEASE_NS (annotations meta.helm.sh/release-name and meta.helm.sh/release-namespace): $(tr '\n' ' ' < "$W/bad")" >&2
  echo "Helm would refuse them too. Nothing was changed. Remove them or adopt them for the release, or set RELEASE and RELEASE_NS to the release that owns them." >&2
  exit 1
fi
if [ ! -s "$W/live" ]; then echo "Guard policies first: skipped (no policy of this render is stored yet: a first install has no old policy to wait for)"; exit 0; fi

# the policies and the bindings, as they are rendered, that are stored and ours
jq -c --slurpfile live <(jq -R . "$W/live") --slurpfile lb <(jq -R . "$W/livebind") '
  select((.kind=="ValidatingAdmissionPolicy" and (.metadata.name|IN($live[])))
      or (.kind=="ValidatingAdmissionPolicyBinding" and (.metadata.name|IN($lb[]))))' "$W/render" > "$W/guards"
# the resource name of every kind, from the server (one call); a kind it does not know falls back to a guess below
{ kc api-resources --no-headers 2>/dev/null || true; } \
  | awk 'NF>=3{v=$(NF-2); g=""; i=index(v,"/"); if (i>0) g=substr(v,1,i-1); printf "%s\t%s\t%s\n", $NF, g, $1}' \
  | jq -R -s -c 'split("\n")|map(select(length>0)|split("\t")|{k:.[0],g:.[1],n:.[2]})' > "$W/apires"
[ -s "$W/apires" ] || echo '[]' > "$W/apires"
# the objects the policies match: by the resource name of the kind, or every object when a rule names "*" or "*/*"
jq -c --slurpfile live <(jq -R . "$W/live") '
  [select(.kind=="ValidatingAdmissionPolicy" and (.metadata.name|IN($live[])))|(.spec.matchConstraints.resourceRules//[])[]|(.resources//[])[]]' "$W/render" \
  | jq -s -c 'add//[]' > "$W/resources"
jq -c --slurpfile res "$W/resources" --slurpfile ar "$W/apires" '
  def guess: (.kind|ascii_downcase) as $k|if ($k|endswith("y")) then ($k[0:-1]+"ies") else ($k+"s") end;
  def plural: (.kind as $k|(.apiVersion|if contains("/") then split("/")[0] else "" end) as $g|(($ar[0]|map(select(.k==$k and .g==$g))|first|.n)//null))//guess;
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
  kc apply -n "$RELEASE_NS" --server-side --force-conflicts --dry-run=server --field-manager=openagentix-install -f - < "$W/probe" >"$W/out" 2>&1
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
