#!/usr/bin/env bash
# Offline tests (fake `helm`, no cluster) of two checks that the installer runs before it applies anything (issue #388):
#   hack/helm-version.sh  Helm 3.x only; Helm 4 (and anything else) stops with a message that names the version found.
#   hack/helm-pending.sh  a release left in pending-install, pending-upgrade or pending-rollback by an interrupted Helm step: say which one, roll back to the
#                         last deployed revision when there is one and the step is old enough to be dead, otherwise stop with the exact command; uninstall a
#                         pending first install only with HELM_CLEAR_PENDING_INSTALL=1. Only the releases the installer owns; nothing else is ever changed.
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1"; echo "       got:  $2"; echo "       want: $3"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
mkdir -p "$D/bin" "$D/fx"
# fake helm: `version --short` prints $FAKE_HELM_VERSION; `list` prints fx/list.json; `history <name>` prints fx/history-<name>.json; rollback and uninstall are
# recorded (and fail with FAKE_FAIL=rollback or FAKE_FAIL=uninstall); every call is recorded in calls.
cat > "$D/bin/helm" <<EOS
#!/usr/bin/env bash
echo "helm \$*" >> "$D/calls"
case "\$1" in
  version) [ -n "\${FAKE_HELM_VERSION:-}" ] || exit 1; echo "\$FAKE_HELM_VERSION";;
  list) [ -f "$D/fx/list.json" ] || exit 1; cat "$D/fx/list.json";;
  history) cat "$D/fx/history-\$2.json" 2>/dev/null || exit 1;;
  rollback) [ "\${FAKE_FAIL:-}" != rollback ] || { echo "Error: rollback failed" >&2; exit 1; };;
  uninstall) [ "\${FAKE_FAIL:-}" != uninstall ] || { echo "Error: uninstall failed" >&2; exit 1; };;
esac
exit 0
EOS
chmod +x "$D/bin/helm"
for c in jq python3; do ln -sf "$(command -v $c)" "$D/bin/$c"; done   # the checks need jq; the tests need python3 (the PATH of each run is the fakes and /usr/bin:/bin)
calls(){ cat "$D/calls" 2>/dev/null; }
reset(){ : > "$D/calls"; rm -f "$D"/fx/*; }

echo "# hack/helm-version.sh: Helm 3.x only"
ver(){ env -i PATH="$D/bin:/usr/bin:/bin" FAKE_HELM_VERSION="$1" bash hack/helm-version.sh 2>&1; echo "exit=$?"; }
OUT=$(ver "v3.22.0+g144ca65"); t "Helm 3.22 passes, says nothing" "$OUT" "exit=0"
OUT=$(ver "v3.0.0"); t "Helm 3.0 passes" "$OUT" "exit=0"
OUT=$(ver "v4.2.1+gd591a19"); t "Helm 4 stops: exit 1" "$(grep -c '^exit=1$' <<<"$OUT")" 1
t "Helm 4: the message names the supported Helm and the version found" "$(grep -c 'Helm 3.x is required, found v4.2.1+gd591a19' <<<"$OUT")" 1
t "Helm 4: the message says where Helm 4 breaks (post-renderer) and how to fix it" "$(grep -c 'post-renderer' <<<"$OUT")/$(grep -c 'first on PATH' <<<"$OUT")" 1/1
OUT=$(ver "v2.17.0"); t "Helm 2 stops, names it" "$(grep -c 'found v2.17.0' <<<"$OUT")/$(grep -c '^exit=1$' <<<"$OUT")" 1/1
OUT=$(ver "garbage"); t "an unreadable version stops" "$(grep -c 'Helm 3.x is required' <<<"$OUT")/$(grep -c '^exit=1$' <<<"$OUT")" 1/1
OUT=$(env -i PATH="/usr/bin:/bin" bash hack/helm-version.sh 2>&1; echo "exit=$?"); t "no helm on PATH stops" "$(grep -c 'helm is not on PATH' <<<"$OUT")/$(grep -c '^exit=1$' <<<"$OUT")" 1/1
# the Makefile target stops at once, before it lints or renders anything
cat > "$D/bin/yq" <<EOS
#!/usr/bin/env bash
echo "yq 3.4.3"
EOS
chmod +x "$D/bin/yq"
OUT=$(env PATH="$D/bin:$PATH" FAKE_HELM_VERSION="v4.2.1+gd591a19" make test-chart 2>&1; echo "exit=$?")
t "make test-chart with Helm 4: stops with the message, exit non-zero" "$(grep -c 'Helm 3.x is required, found v4.2.1' <<<"$OUT")/$(grep -c '^exit=0$' <<<"$OUT")" 1/0
t "make test-chart with Helm 4: nothing was linted or rendered" "$(calls | grep -vc '^helm version')" 0

echo "# hack/helm-pending.sh"
# ts <minutes ago> [offset]: an ISO time the way Helm prints it in `helm history` (fraction of a second, offset)
ts(){ python3 -I - "$1" "${2:-+00:00}" <<'PY'
import sys, datetime as d
m=int(sys.argv[1]); off=sys.argv[2]; sign=1 if off[0]=='+' else -1
delta=d.timedelta(hours=int(off[1:3]), minutes=int(off[4:6]))*sign
t=d.datetime.now(d.timezone.utc)-d.timedelta(minutes=m)+delta
print(t.strftime('%Y-%m-%dT%H:%M:%S.123456789')+off.replace('+00:00','Z') if off=='+00:00' else t.strftime('%Y-%m-%dT%H:%M:%S.123456789')+off)
PY
}
# hist <name> <json array of "revision:status:minutes-ago[:offset]">
hist(){ local n=$1 out="" e; shift; for e in "$@"; do IFS=: read -r rev st ago off <<<"$e"; out="${out:+$out,}{\"revision\":$rev,\"updated\":\"$(ts "$ago" "${off:-+00:00}")\",\"status\":\"$st\",\"chart\":\"x-1\",\"description\":\"d\"}"; done; echo "[$out]" > "$D/fx/history-$n.json"; }
plist(){ local out="" e; for e in "$@"; do IFS=: read -r n ns st rev <<<"$e"; out="${out:+$out,}{\"name\":\"$n\",\"namespace\":\"$ns\",\"revision\":\"$rev\",\"status\":\"$st\"}"; done; echo "[$out]" > "$D/fx/list.json"; }
chk(){ env -i PATH="$D/bin:/usr/bin:/bin" "$@" bash -c '. hack/helm-pending.sh; helm_pending_check gke-ctx openagentix openagentix-system kagent kagent substrate ate-system; echo "rc=$?"' 2>&1; }

reset; plist
OUT=$(chk); t "nothing pending: silent, rc 0, one list call, no change" "$(grep -c '^rc=0$' <<<"$OUT")/$(wc -l <<<"$OUT" | tr -d ' ')/$(calls | wc -l | tr -d ' ')" 1/1/1
t "the list is read for the named context, across namespaces, pending only" "$(calls | head -1)" "helm list --all-namespaces --pending --kube-context gke-ctx -o json"

reset; plist "foo:other-ns:pending-upgrade:3"
OUT=$(chk); t "a pending release the installer does not own is left alone and not mentioned as a problem" "$(grep -c '^rc=0$' <<<"$OUT")/$(calls | grep -c 'rollback\|uninstall\|history')" 1/0

reset; plist "kagent:kagent:pending-upgrade:4"; hist kagent "3:deployed:60" "4:pending-upgrade:45"
OUT=$(chk); t "pending-upgrade, a deployed revision, old step: rolled back to revision 3" "$(calls | grep -c '^helm rollback kagent 3 -n kagent --kube-context gke-ctx')/$(grep -c '^rc=0$' <<<"$OUT")" 1/1
t "the message names the release, namespace and state, and what it did" "$(grep -c 'Helm release kagent in namespace kagent is in state pending-upgrade' <<<"$OUT")/$(grep -c 'rolling back to revision 3' <<<"$OUT")" 1/1
t "no uninstall" "$(calls | grep -c uninstall)" 0

reset; plist "kagent:kagent:pending-rollback:6"; hist kagent "3:superseded:200" "4:deployed:100" "5:failed:90" "6:pending-rollback:45"
OUT=$(chk); t "pending-rollback: rolled back to the LAST deployed revision (4)" "$(calls | grep -c '^helm rollback kagent 4 ')/$(grep -c '^rc=0$' <<<"$OUT")" 1/1

reset; plist "kagent:kagent:pending-upgrade:4"; hist kagent "3:deployed:60" "4:pending-upgrade:3"
OUT=$(chk); t "a step that is only 3 minutes old may still be running: nothing is changed, rc 1" "$(calls | grep -c 'rollback\|uninstall')/$(grep -c '^rc=1$' <<<"$OUT")/$(grep -c 'may still be running' <<<"$OUT")" 0/1/1
t "...and the message gives the exact command to run later" "$(grep -c 'helm rollback kagent 3 -n kagent --kube-context gke-ctx' <<<"$OUT")" 1
reset; plist "kagent:kagent:pending-upgrade:4"; hist kagent "3:deployed:600" "4:pending-upgrade:3"
OUT=$(chk HELM_PENDING_MIN_AGE=60); t "HELM_PENDING_MIN_AGE (seconds) lowers the limit: 3 minutes is old enough at 60 s" "$(calls | grep -c '^helm rollback kagent 3 ')/$(grep -c '^rc=0$' <<<"$OUT")" 1/1

reset; plist "kagent:kagent:pending-upgrade:4"; hist kagent "3:deployed:600" "4:pending-upgrade:45:+05:30"
OUT=$(chk); t "a time with an offset (+05:30) is read correctly: 45 minutes old, rolled back" "$(calls | grep -c '^helm rollback kagent 3 ')/$(grep -c '^rc=0$' <<<"$OUT")" 1/1
reset; plist "kagent:kagent:pending-upgrade:4"; hist kagent "3:deployed:600" "4:pending-upgrade:3:-08:00"
OUT=$(chk); t "a time with an offset (-08:00) is read correctly: 3 minutes old, kept" "$(calls | grep -c 'rollback')/$(grep -c '^rc=1$' <<<"$OUT")" 0/1
reset; plist "kagent:kagent:pending-upgrade:4"; echo '[{"revision":3,"updated":"yesterday","status":"deployed"},{"revision":4,"updated":"yesterday","status":"pending-upgrade"}]' > "$D/fx/history-kagent.json"
OUT=$(chk); t "an unreadable time: no automatic change, rc 1, exact command printed" "$(calls | grep -c 'rollback\|uninstall')/$(grep -c '^rc=1$' <<<"$OUT")/$(grep -c 'helm rollback kagent 3 ' <<<"$OUT")" 0/1/1

reset; plist "openagentix:openagentix-system:pending-install:1"; hist openagentix "1:pending-install:45"
OUT=$(chk); t "pending-install, no deployed revision: nothing is changed, rc 1" "$(calls | grep -c 'rollback\|uninstall')/$(grep -c '^rc=1$' <<<"$OUT")" 0/1
t "...the message names release, namespace, state and the exact uninstall command" "$(grep -c 'Helm release openagentix in namespace openagentix-system is in state pending-install' <<<"$OUT")/$(grep -c 'nothing was changed' <<<"$OUT")/$(grep -c 'run: helm uninstall openagentix -n openagentix-system --kube-context gke-ctx' <<<"$OUT")" 1/1/1
t "...and names the opt-in variable" "$(grep -c 'HELM_CLEAR_PENDING_INSTALL=1' <<<"$OUT")" 1
reset; plist "openagentix:openagentix-system:pending-install:2"; hist openagentix "1:failed:90" "2:pending-install:45"
OUT=$(chk); t "an earlier failed revision is not a deployed one: still stops" "$(calls | grep -c 'rollback\|uninstall')/$(grep -c '^rc=1$' <<<"$OUT")" 0/1
reset; plist "openagentix:openagentix-system:pending-install:1"; hist openagentix "1:pending-install:45"
OUT=$(chk HELM_CLEAR_PENDING_INSTALL=1); t "with HELM_CLEAR_PENDING_INSTALL=1 that one release is uninstalled, rc 0" "$(calls | grep -c '^helm uninstall openagentix -n openagentix-system --kube-context gke-ctx$')/$(grep -c '^rc=0$' <<<"$OUT")" 1/1
t "...and nothing else is uninstalled or rolled back" "$(calls | grep -c 'rollback')/$(calls | grep -c '^helm uninstall')" 0/1
reset; plist "openagentix:openagentix-system:pending-install:1"; hist openagentix "1:pending-install:45"
OUT=$(chk HELM_CLEAR_PENDING_INSTALL=0); t "HELM_CLEAR_PENDING_INSTALL=0 is not an opt-in" "$(calls | grep -c uninstall)/$(grep -c '^rc=1$' <<<"$OUT")" 0/1
reset; plist "openagentix:openagentix-system:pending-install:1"; hist openagentix "1:pending-install:45"
OUT=$(chk HELM_CLEAR_PENDING_INSTALL=1 FAKE_FAIL=uninstall); t "a failed uninstall is reported, rc 1" "$(grep -c '^rc=1$' <<<"$OUT")/$(grep -c 'could not clear openagentix' <<<"$OUT")" 1/1
reset; plist "kagent:kagent:pending-upgrade:4"; hist kagent "3:deployed:600" "4:pending-upgrade:45"
OUT=$(chk HELM_CLEAR_PENDING_INSTALL=1); t "the opt-in never turns an upgrade into an uninstall (a deployed revision exists: roll back)" "$(calls | grep -c uninstall)/$(calls | grep -c '^helm rollback kagent 3 ')" 0/1
reset; plist "kagent:kagent:pending-upgrade:4"; hist kagent "3:deployed:600" "4:pending-upgrade:45"
OUT=$(chk FAKE_FAIL=rollback); t "a failed rollback is reported, rc 1, the command is given" "$(grep -c '^rc=1$' <<<"$OUT")/$(grep -c 'Fix the cause or run it yourself: helm rollback kagent 3 ' <<<"$OUT")" 1/1

reset; plist "kagent:kagent:pending-upgrade:4" "substrate:ate-system:pending-install:1" "openagentix:openagentix-system:pending-upgrade:2"
hist kagent "3:deployed:600" "4:pending-upgrade:45"; hist substrate "1:pending-install:45"; hist openagentix "1:deployed:600" "2:pending-upgrade:45"
OUT=$(chk); t "three pending releases: both recoverable ones are rolled back, the first install is reported, rc 1" "$(calls | grep -c '^helm rollback')/$(calls | grep -c uninstall)/$(grep -c '^rc=1$' <<<"$OUT")/$(grep -c 'helm uninstall substrate -n ate-system' <<<"$OUT")" 2/0/1/1
reset; plist "kagent:other-ns:pending-upgrade:4"
OUT=$(chk); t "a release of the same name in another namespace is not ours" "$(calls | grep -c 'rollback\|uninstall\|history')/$(grep -c '^rc=0$' <<<"$OUT")" 0/1
reset
OUT=$(chk); t "helm list unreadable: a warning, rc 0 (the next step shows the real error)" "$(grep -c 'WARN' <<<"$OUT")/$(grep -c '^rc=0$' <<<"$OUT")" 1/1
exit $F
