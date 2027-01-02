#!/usr/bin/env bash
# Registry first (issue #434, ADR 0033 Amendment 11, point 9). Run by install.sh before `helm upgrade --install`, with the rendered chart on stdin (one JSON object
# for each line) or in the file named by $1. When the render holds an object of the registry kinds (a seeded tool server, version, profile or approval), this script
# makes the ground that Helm cannot make for itself, in this order:
#   1. the platform namespace (Helm makes it only with the release, and the seeded objects live in it);
#   2. the registry guard policies and their bindings (every ValidatingAdmissionPolicy of the render that matches a registry resource, and the bindings of those), and
#      a wait until the API server has seen them. A policy matches by resource name, so it can be stored before the kinds exist;
#   3. only then the five registry CRDs, and a wait until they are Established;
#   4. the registry quotas of the served namespaces, and a wait until the quota controller counts the registry kinds ("status unknown for quota" otherwise).
# Why: Helm builds every object of a release before it creates any, so an object of a kind that the same release creates fails with "no matches for kind"; and a
# quota that counts a new kind has no status for minutes. The order makes sure that the registry kinds never exist without their guard, and that a Helm that fails
# later finds the guard already in force. Everything is marked (label managed-by Helm, release annotations) so that Helm adopts it. Nothing here is removed or weakened.
# The window that is left: the status of a policy is written by the controller manager, and each API server starts to enforce a stored policy a short time after
# that. This script waits for the policy's status only; it does not wait for the bindings. So a short window is left, far shorter than the time a CRD needs to be
# served: the CRDs are applied after the wait, so no registry request can come before a CRD is served.
# Objects that exist already: a guard policy or binding that Helm (or anything else) owns under another release name or namespace is not taken over: the script stops
# and changes nothing. Only an object with the same release annotations, or with none, is applied again. Env: KUBECTL, KUBE_CONTEXT, RELEASE, RELEASE_NS, REGISTRY_FIRST_TRIES (60), REGISTRY_FIRST_SLEEP (2), REGISTRY_QUOTA_TRIES (120).
set -uo pipefail
K=${KUBECTL:-kubectl}
KC=(); [ -z "${KUBE_CONTEXT:-}" ] || KC=(--context "$KUBE_CONTEXT")
RELEASE=${RELEASE:-openagentix}; RELEASE_NS=${RELEASE_NS:-openagentix-system}
TRIES=${REGISTRY_FIRST_TRIES:-60}; SLEEP=${REGISTRY_FIRST_SLEEP:-2}; QTRIES=${REGISTRY_QUOTA_TRIES:-120}
W=$(mktemp -d); trap 'rm -rf "$W"' EXIT
if [ -n "${1:-}" ]; then cp "$1" "$W/render" || { echo "ERROR: cannot read $1" >&2; exit 1; }; else cat > "$W/render"; fi
kc(){ $K ${KC[@]+"${KC[@]}"} "$@"; }
fail(){ echo "ERROR: $*" >&2; exit 1; }
PLURALS='["toolservers","toolserverversions","toolprofiles","toolprofileversions","registryapprovals"]'
KINDS='["ToolServer","ToolServerVersion","ToolProfile","ToolProfileVersion","RegistryApproval"]'

REG_NS=$(jq -r --argjson k "$KINDS" 'select(.apiVersion|startswith("openagentix.io/"))|select(.kind|IN($k[]))|.metadata.namespace//empty' "$W/render" | sort -u | head -1)
if [ -z "$REG_NS" ]; then echo "Registry first: skipped (the render holds no object of the registry kinds)"; exit 0; fi

# shellcheck disable=SC2016  # a jq program: $r and $n are jq variables
mark='.metadata.labels=((.metadata.labels//{})+{"app.kubernetes.io/managed-by":"Helm"}) | .metadata.annotations=((.metadata.annotations//{})+{"meta.helm.sh/release-name":$r,"meta.helm.sh/release-namespace":$n})'
# the policies that match a registry resource, and their bindings
jq -c --argjson p "$PLURALS" 'select(.kind=="ValidatingAdmissionPolicy") | select([(.spec.matchConstraints.resourceRules//[])[] | select((.apiGroups//[])|any(.=="openagentix.io" or .=="*")) | (.resources//[])[] | select(.=="*" or IN($p[]))]|length>0)' "$W/render" > "$W/pol"
[ -s "$W/pol" ] || fail "the render holds registry objects and no admission policy of the registry: the kinds would exist without their guard. Nothing was changed."
jq -r '.metadata.name' "$W/pol" > "$W/polnames"
jq -c --slurpfile n <(jq -R . "$W/polnames") 'select(.kind=="ValidatingAdmissionPolicyBinding") | select(.spec.policyName|IN($n[]))' "$W/render" > "$W/bind"
[ -s "$W/bind" ] || fail "the registry admission policies have no binding in the render: they would enforce nothing. Nothing was changed."
jq -c --arg r "$RELEASE" --arg n "$RELEASE_NS" "$mark" "$W/pol" "$W/bind" > "$W/guards"
jq -c --argjson p "$PLURALS" --arg r "$RELEASE" --arg n "$RELEASE_NS" 'select(.kind=="CustomResourceDefinition" and .spec.group=="openagentix.io" and (.spec.names.plural|IN($p[])))|'"$mark" "$W/render" > "$W/crds"
[ "$(wc -l < "$W/crds" | tr -d ' ')" = 5 ] || fail "the render has $(wc -l < "$W/crds" | tr -d ' ') registry CRDs, not 5. Nothing was changed."
jq -c 'select(.kind=="ResourceQuota" and .metadata.name=="openagentix-registry")' "$W/render" > "$W/quotas"

echo "Registry first: the registry guards, then the kinds, then the quotas, before helm"

# A guard policy or binding that exists already under another Helm release (name or namespace) is not taken over: this script would overwrite the release
# annotations that Helm uses to tell whose object it is. It stops before it changes anything. The same release, or an object with no release annotation, goes on.
while IFS=$'\t' read -r gk gn; do
  [ -n "$gk" ] || continue
  gres=$(tr '[:upper:]' '[:lower:]' <<<"$gk")
  if cur=$(kc get "$gres" "$gn" -o json 2>"$W/err"); then
    own_r=$(jq -r '.metadata.annotations["meta.helm.sh/release-name"] // ""' <<<"$cur")
    own_n=$(jq -r '.metadata.annotations["meta.helm.sh/release-namespace"] // ""' <<<"$cur")
    if { [ -n "$own_r" ] && [ "$own_r" != "$RELEASE" ]; } || { [ -n "$own_n" ] && [ "$own_n" != "$RELEASE_NS" ]; }; then
      fail "the $gk $gn exists already and belongs to the Helm release ${own_r:-?} in the namespace ${own_n:-?}, not to $RELEASE in $RELEASE_NS. It was not changed. Nothing was changed: install with the same release name and namespace, or remove the object if it is not needed."
    fi
  elif ! grep -q NotFound "$W/err"; then
    fail "could not read the $gk $gn: $(head -c 300 "$W/err"). Nothing was changed."
  fi
done < <(jq -r '[.kind,.metadata.name]|@tsv' "$W/guards")
kc get namespace "$REG_NS" >/dev/null 2>&1 || kc create namespace "$REG_NS" >/dev/null || fail "could not create the platform namespace $REG_NS. Nothing was changed."
while IFS= read -r q; do
  [ -n "$q" ] || continue
  qns=$(jq -r '.metadata.namespace' <<<"$q")
  kc get namespace "$qns" >/dev/null 2>&1 || fail "the served registry namespace $qns does not exist: make it before the install (controlPlane.registry.namespaces). Nothing was changed."
done < "$W/quotas"

# 2. the guards
kc apply --server-side --force-conflicts --field-manager=openagentix-install -f - < "$W/guards" >"$W/out" 2>&1 || { echo "ERROR: could not apply the registry guard policies: $(head -c 400 "$W/out")" >&2; echo "Nothing else was changed." >&2; exit 1; }
while IFS= read -r n; do
  seen=""
  for _ in $(seq 1 "$TRIES"); do
    if kc get validatingadmissionpolicy "$n" -o json 2>/dev/null | jq -e '(.status.observedGeneration // -1) == (.metadata.generation // 0)' >/dev/null 2>&1; then seen=1; break; fi
    sleep "$SLEEP"
  done
  [ -n "$seen" ] || fail "the API server has not reported on the admission policy $n (status.observedGeneration). Only the guard policies were changed: no registry kind exists yet."
done < "$W/polnames"

# 3. the kinds
kc apply --server-side --force-conflicts --field-manager=openagentix-install -f - < "$W/crds" >"$W/out" 2>&1 || fail "could not apply the registry CRDs: $(head -c 400 "$W/out")"
for crd in $(jq -r '.metadata.name' "$W/crds"); do
  kc wait --for=condition=Established "crd/$crd" --timeout=120s >/dev/null 2>&1 || fail "the CRD $crd is not established"
done

# 4. the quotas
if [ -s "$W/quotas" ]; then
  kc apply -f - < "$W/quotas" >"$W/out" 2>&1 || fail "could not apply the registry quotas: $(head -c 400 "$W/out")"
  for qns in $(jq -r '.metadata.namespace' "$W/quotas"); do
    counted=""
    for i in $(seq 1 "$QTRIES"); do
      if [ "$(kc -n "$qns" get resourcequota openagentix-registry -o json 2>/dev/null | jq '(.status.used // {})|length')" = 5 ]; then counted=1; break; fi
      # the quota controller learns a new kind at its next discovery pass and can back off after a failed first sync: a change of the quota's spec makes it sync at once
      if [ $((i % 15)) = 0 ]; then
        hard=$(kc -n "$qns" get resourcequota openagentix-registry -o json 2>/dev/null | jq -r '.spec.hard["count/toolservers.openagentix.io"] // empty')
        if [[ "$hard" =~ ^[0-9]+$ ]]; then
          for v in $((hard + 1)) "$hard"; do
            kc -n "$qns" patch resourcequota openagentix-registry --type merge -p "{\"spec\":{\"hard\":{\"count/toolservers.openagentix.io\":\"$v\"}}}" >/dev/null 2>&1 || true
          done
        fi
      fi
      sleep "$SLEEP"
    done
    [ -n "$counted" ] || fail "the quota controller did not count the registry kinds in $qns in time: $K -n $qns get resourcequota openagentix-registry -o yaml"
  done
fi
echo "Registry first: guards in force, kinds established, quotas counted"
