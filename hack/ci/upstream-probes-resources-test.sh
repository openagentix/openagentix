#!/usr/bin/env bash
# Tests for hack/ci/upstream-probes-resources.sh (issue #211) with a recorded workload dump and a fake `kubectl` (no cluster).
set -u
cd "$(dirname "$0")/../.." || exit 1
S=hack/ci/upstream-probes-resources.sh
FX=hack/ci/testdata/upstream-workloads.json
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1"; echo "       got:  $2"; echo "       want: $3"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
: > "$D/empty"
printf 'kube-system/kindnet/cni  kind own CNI\ndemo/*/app  a wildcard\n# comment\n\nstale/none/x  no longer exists\n' > "$D/allow"

echo "# no allowlist: every gap is listed, and the exit code is 1"
OUT=$(bash $S --file $FX --allowlist "$D/empty" 2>&1); RC=$?
t "exit 1" "$RC" 1
t "no probe is named" "$(grep -c '^bad/Deployment/noprobe/app: no probe$' <<<"$OUT")" 1
t "no requests is named" "$(grep -c '^bad/Deployment/noreq/app: no requests$' <<<"$OUT")" 1
t "both gaps on one line" "$(grep -c '^bad/StatefulSet/nothing/db: no probe, no requests$' <<<"$OUT")" 1
t "a container with a startup probe and requests passes" "$(grep -c 'sidecar' <<<"$OUT")" 0
t "init containers are not read" "$(grep -c 'init' <<<"$OUT")" 0
t "a complete container passes" "$(grep -c 'good/' <<<"$OUT")" 0
t "requests need cpu and memory" "$(grep -c '^mem/Deployment/onlycpu/app: no requests$' <<<"$OUT")" 1

echo "# with an allowlist: listed entries and wildcards are skipped, the rest still fails"
OUT=$(bash $S --file $FX --allowlist "$D/allow" 2>&1); RC=$?
t "exit 1 (bad/* is not listed)" "$RC" 1
t "an allowlisted entry is shown as allowed" "$(grep -c '^allowed: kube-system/DaemonSet/kindnet/cni' <<<"$OUT")" 1
t "the wildcard covers both demo workloads" "$(grep -c '^allowed: demo/' <<<"$OUT")" 2
t "the reason is printed" "$(grep -c 'kind own CNI' <<<"$OUT")" 1
t "a stale allowlist line is reported, not failed" "$(grep -c '^stale allowlist entry: stale/none/x' <<<"$OUT")" 1

echo "# everything allowed: exit 0"
printf 'bad/*/*  test\nmem/*/*  test\n' >> "$D/allow"
OUT=$(bash $S --file $FX --allowlist "$D/allow" 2>&1); RC=$?
t "exit 0" "$RC" 0
t "the summary says none" "$(grep -c 'not allowed: 0' <<<"$OUT")" 1

echo "# a line of the allowlist without a reason is refused"
printf 'bad/x/y\n' > "$D/noreason"
OUT=$(bash $S --file $FX --allowlist "$D/noreason" 2>&1); RC=$?
t "exit 2" "$RC" 2

echo "# live mode reads with get only"
cat > "$D/kubectl" <<EOS
#!/usr/bin/env bash
echo "\$*" >> "$D/calls"
cat "$PWD/$FX"
EOS
chmod +x "$D/kubectl"
KUBECTL="$D/kubectl" bash $S --context kind-x --allowlist "$D/allow" >/dev/null 2>&1; RC=$?
t "exit 0 on the dump" "$RC" 0
t "one call, read only, with the context" "$(cat "$D/calls")" "--context kind-x get deploy,sts,ds -A -o json"
exit $F
