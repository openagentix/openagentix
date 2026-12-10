#!/usr/bin/env bash
# Tests for hack/quota-ready.sh (issue #210) with a fake `kubectl` (no cluster).
# The fake serves the quota from a fixture whose status appears after N reads (STATUS_AFTER), and records patches.
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1"; echo "       got:  $2"; echo "       want: $3"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
mkdir -p "$D/bin"
cat > "$D/bin/kubectl" <<EOS
#!/usr/bin/env bash
echo "\$*" >> "$D/calls"
case "\$*" in
  *"get resourcequota openagentix-agentdefinitions"*)
    [ "\${FAKE:-}" != absent ] || { echo 'Error from server (NotFound): resourcequotas "openagentix-agentdefinitions" not found' >&2; exit 1; }
    c=\$(( \$(cat "$D/reads" 2>/dev/null || echo 0) + 1 )); echo \$c > "$D/reads"
    if [ \$c -ge \${STATUS_AFTER:-1} ]; then echo '{"spec":{"hard":{"count/agentdefinitions.openagentix.io":"50"}},"status":{"hard":{"count/agentdefinitions.openagentix.io":"50"},"used":{"count/agentdefinitions.openagentix.io":"0"}}}'
    else echo '{"spec":{"hard":{"count/agentdefinitions.openagentix.io":"50"}}}'; fi;;
  *"patch resourcequota "*) echo patched;;
  *) echo "unexpected call: \$*" >&2; exit 1;;
esac
EOS
chmod +x "$D/bin/kubectl"
export KUBECTL="$D/bin/kubectl" QUOTA_POLL=0
run(){ rm -f "$D/calls" "$D/reads"; env "$@" bash hack/quota-ready.sh 2>&1; echo "exit=$?"; }
patches(){ grep -c '^patch ' "$D/calls" 2>/dev/null || true; }

echo "# status present at once"
OUT=$(run STATUS_AFTER=1)
t "exit 0" "$(grep -c '^exit=0$' <<<"$OUT")" 1
t "says the count" "$(grep -c 'reports its count (0 of 50)' <<<"$OUT")" 1
t "no write" "$(patches)" 0

echo "# status appears after 4 reads"
OUT=$(run STATUS_AFTER=4 QUOTA_WAIT=20)
t "exit 0" "$(grep -c '^exit=0$' <<<"$OUT")" 1
t "no nudge before the 10th poll" "$(patches)" 0

echo "# status appears after 12 reads: nudged once (up by one and back)"
OUT=$(run STATUS_AFTER=12 QUOTA_WAIT=30)
t "exit 0" "$(grep -c '^exit=0$' <<<"$OUT")" 1
t "two patches" "$(patches)" 2
t "limit 51 then 50" "$(grep '^patch ' "$D/calls" | grep -o '"count[^}]*' | tr '\n' ' ')" '"count/agentdefinitions.openagentix.io":"51" "count/agentdefinitions.openagentix.io":"50" '

echo "# no status within the time: fails with a clear message"
OUT=$(run STATUS_AFTER=999 QUOTA_WAIT=5)
t "exit 1" "$(grep -c '^exit=1$' <<<"$OUT")" 1
t "names the message and the check" "$(grep -c 'no status for count/agentdefinitions.openagentix.io after 5s.*status unknown for quota.*kubectl describe resourcequota' <<<"$OUT")" 1

echo "# no quota (control plane off)"
OUT=$(run FAKE=absent)
t "exit 0 and says so" "$(grep -c 'nothing to wait for' <<<"$OUT")/$(grep -c '^exit=0$' <<<"$OUT")" 1/1

echo "# bad settings"
OUT=$(run QUOTA_WAIT=soon)
t "exit 2" "$(grep -c '^exit=2$' <<<"$OUT")" 1

echo "# install.sh waits before DONE"
t "install.sh calls the script before the DONE line" "$(awk '/hack\/quota-ready.sh/{a=NR} /^log "DONE"/{d=NR} END{print (a>0 && a<d)?"yes":"no"}' install.sh)" yes
exit $F
