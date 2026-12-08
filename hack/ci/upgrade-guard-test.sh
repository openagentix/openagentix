#!/usr/bin/env bash
# Upgrade test of a release that has diagnostics.clusterRead on, across the widening of a guarded ClusterRole (issue #317).
#   1. extract an old commit (default the full SHA ceb73025bb7f5ddbfa25c3cda5d111a634ce7b6d, before PR 297 widened openagentix-cluster-read and its admission policy openagentix-diagnostics-rbac) with
#      `git archive` and run ITS ./install.sh with ITS hack/ci/diagnostics-ci-values.yaml (quick start, stub model, no key, no token).
#   2. check what the old release holds: the role has no `services`, the policy does not name services.
#   3. run this checkout's ./install.sh with ITS values. ONE run must pass: before the fix, Helm patched the ClusterRole first (Helm applies the kinds it
#      knows in its install order, the ValidatingAdmissionPolicy comes after the ClusterRole) while the stored policy was still the old one, and the first
#      helm upgrade failed with "denied request: openagentix-cluster-read may hold only get and list on pods, events".
#   4. check the result: the role has services and endpointslices, the policy names services, the Helm history has no failed revision (a failed first run
#      that a second run repairs would show as `failed`), and the installer said it applied the guard policies first.
# Needs: git, kubectl, helm, jq, yq (the Python wrapper), docker and kind (the installers use them). Env: UPGRADE_GUARD_FROM, UPGRADE_GUARD_LOG_DIR.
# Refuses a cluster that is not a CI cluster (hack/ci/lib/require-ci-context.sh). Prints one line per check; exit 1 when any failed. Never prints a Secret value.
set -uo pipefail
export LC_ALL=C
cd "$(dirname "$0")/../.." || exit 1
K=${KUBECTL:-kubectl}; HELM=${HELM:-helm}
. hack/ci/lib/require-ci-context.sh
KUBECTL=$K; export KUBECTL
require_ci_context upgrade-guard-test UPGRADE_GUARD_CI_CONTEXT allow-none   # the installer of the old commit makes the cluster
FROM=${UPGRADE_GUARD_FROM:-ceb73025bb7f5ddbfa25c3cda5d111a634ce7b6d}
RELEASE=${RELEASE:-openagentix}; RELEASE_NS=${RELEASE_NS:-openagentix-system}
POLICY=openagentix-diagnostics-rbac; ROLE=openagentix-cluster-read
W=$(mktemp -d); trap 'rm -rf "$W"' EXIT
pass=0; fail=0
ok(){ pass=$((pass+1)); printf 'ok    %s\n' "$1"; }
bad(){ fail=$((fail+1)); printf 'FAIL  %s\n' "$1" >&2; [ -z "${2:-}" ] || printf '%s\n' "$2" | sed 's/^/      /' >&2; }
summary(){ echo; echo "upgrade-guard: $pass ok, $fail failed"; [ "$fail" = 0 ] && exit 0 || exit 1; }
log(){ [ -z "${UPGRADE_GUARD_LOG_DIR:-}" ] || { mkdir -p "$UPGRADE_GUARD_LOG_DIR"; cp "$1" "$UPGRADE_GUARD_LOG_DIR/$2.log"; }; }
role_resources(){ $K get clusterrole "$ROLE" -o json | jq -r '[.rules[].resources[]]|sort|join(",")'; }
policy_says_services(){ $K get validatingadmissionpolicy "$POLICY" -o json | jq -r '[.spec.validations[].message]|map(select(test("services")))|length'; }

echo "# 1. install $FROM with its own installer and its own diagnostics values"
git rev-parse -q --verify "$FROM^{commit}" >/dev/null || { bad "commit $FROM is not in this checkout (fetch it, for example with fetch-depth: 0)"; summary; }
# the installer of that commit is run: it must be a full SHA and part of the history of what is checked out (the history of main, plus this change)
case "$FROM" in [0-9a-f]????????????????????????????????????????) ;; *) bad "UPGRADE_GUARD_FROM must be a full 40-character commit SHA, not '$FROM'"; summary;; esac
[ "$(git rev-parse "$FROM^{commit}")" = "$FROM" ] || { bad "$FROM does not name a commit"; summary; }
git merge-base --is-ancestor "$FROM" HEAD && ok "$FROM is in the history of the checked-out commit" || { bad "$FROM is not an ancestor of the checked-out commit: its installer is not run"; summary; }
OLD="$W/old"; mkdir -p "$OLD"; git archive "$FROM" | tar -x -C "$OLD" || { bad "git archive $FROM failed"; summary; }
ok "extracted $(git rev-parse --short "$FROM^{commit}") with git archive"
( cd "$OLD" && env PROFILE=quickstart VALUES_FILE=hack/ci/diagnostics-ci-values.yaml AGENT_WAIT=300s ./install.sh ) >"$W/old.log" 2>&1; rc=$?
log "$W/old.log" old-install
if [ $rc = 0 ]; then ok "the old install passed"; else bad "the old install failed (exit $rc): last lines" "$(tail -n 40 "$W/old.log")"; summary; fi
OLDRES=$(role_resources)
case ",$OLDRES," in *,services,*|*,endpointslices,*) bad "the old role already has services or endpointslices ($OLDRES): the test cannot show the widening";; *) ok "old role resources: $OLDRES";; esac
[ "$(policy_says_services)" = 0 ] && ok "the old policy does not name services" || bad "the old policy already names services"
REV_OLD=$($HELM status "$RELEASE" -n "$RELEASE_NS" -o json | jq -r '.version')
echo "      helm revision on $FROM: $REV_OLD"

echo "# 2. upgrade: ./install.sh of this checkout, its values, no second run allowed"
env PROFILE=quickstart VALUES_FILE=hack/ci/diagnostics-ci-values.yaml AGENT_WAIT=300s ./install.sh >"$W/new.log" 2>&1; rc=$?
log "$W/new.log" new-install
if [ $rc = 0 ]; then ok "ONE installer run of this checkout passed on the old release"
else bad "the installer failed on its first run (exit $rc): this is issue 317" "$(grep -E 'denied request|UPGRADE FAILED|Guard policies first|ERROR' "$W/new.log" | head -n 8 | cut -c1-400; tail -n 12 "$W/new.log")"; fi
grep -E 'Guard policies first' "$W/new.log" | sed 's/^/      | /'
grep -q 'Guard policies first: enforced' "$W/new.log" && ok "the installer applied the guard policies first and saw them enforced" || bad "the installer did not report that the guard policies were enforced before helm"

echo "# 3. the result"
NEWRES=$(role_resources)
case ",$NEWRES," in *,services,*) ok "the role now has services";; *) bad "the role has no services after the upgrade ($NEWRES)";; esac
case ",$NEWRES," in *,endpointslices,*) ok "the role now has endpointslices";; *) bad "the role has no endpointslices after the upgrade ($NEWRES)";; esac
[ "$(policy_says_services)" -ge 1 ] && ok "the policy now names services" || bad "the policy was not updated"
HIST=$($HELM history "$RELEASE" -n "$RELEASE_NS" -o json)
FAILED=$(jq -r '[.[]|select(.status=="failed")]|length' <<<"$HIST")
echo "      helm history: $(jq -r '[.[]|"\(.revision):\(.status)"]|join(" ")' <<<"$HIST")"
[ "$FAILED" = 0 ] && ok "no failed Helm revision (nothing was repaired by a second run)" || bad "$FAILED failed Helm revision(s): a first run failed and a later run repaired it"
[ "$($HELM status "$RELEASE" -n "$RELEASE_NS" -o json | jq -r '.info.status')" = deployed ] && ok "the release is deployed" || bad "the release is not deployed"
# the guard still works: a role with a right the policy does not list is refused by the API server (server-side dry run, nothing is written)
cat > "$W/bad-role.yaml" <<EOS
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: $ROLE}
rules:
  - {apiGroups: [""], resources: [secrets], verbs: [get]}
EOS
if $K apply --server-side --force-conflicts --dry-run=server -f "$W/bad-role.yaml" >"$W/bad.log" 2>&1; then bad "the guard accepted a role that holds get on secrets"
else grep -q "ValidatingAdmissionPolicy '$POLICY'" "$W/bad.log" && ok "the guard still refuses a role with get on secrets" || bad "the dry run failed for another reason" "$(head -c 400 "$W/bad.log")"; fi
summary
