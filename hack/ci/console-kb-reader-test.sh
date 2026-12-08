#!/usr/bin/env bash
# Tests for hack/console-kb-reader.sh with a fake `kubectl` and a fake `openssl` (no cluster): the console's own value for the knowledge base's
# stats route (ADR 0007, Amendment 2). The value is a canary here, so that every recorded call, every line of output and every state file can be
# searched for it. Nothing may carry it except the two Secrets.
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
mkdir -p "$D/bin" "$D/state"
CANARY=canary0123456789abcdef0123456789abcdef0123456789abcdef0123456789ab
cat > "$D/bin/openssl" <<EOS
#!/usr/bin/env bash
echo "openssl \$*" >> "$D/openssl-calls"
echo $CANARY
EOS
# kubectl: Secrets are files state/<ns>__<name>/<key> (the plain value). Every call is recorded, with its arguments.
cat > "$D/bin/kubectl" <<EOS
#!/usr/bin/env bash
echo "kubectl \$*" >> "$D/calls"
S="$D/state"
case "\$*" in
  "get secret -n "*)
    ns=\$4; name=\$5; key=\${7#jsonpath=\{.data.}; key=\${key%\}}
    [ "\${FAKE_GET_FAIL:-0}" != 1 ] || { echo "Unable to connect to the server: dial tcp: i/o timeout" >&2; exit 1; }
    f="\$S/\${ns}__\${name}/\$key"; [ -f "\$f" ] || { echo "Error from server (NotFound): secrets \"\$name\" not found" >&2; exit 1; }
    base64 < "\$f" | tr -d '\n'; exit 0;;
  "create secret generic "*)
    name=\$4; ns=\$6; spec=\${7#--from-file=}; key=\${spec%%=*}; path=\${spec#*=}
    printf 'name=%s\nns=%s\nkey=%s\nvalue=%s\n' "\$name" "\$ns" "\$key" "\$(base64 < "\$path" | tr -d '\n')"; exit 0;;
  "apply "*)
    [ "\${FAKE_APPLY_FAIL:-0}" != 1 ] || { echo "error: the value CANARY-NOT-REAL is refused" >&2; exit 1; }
    in=\$(cat); name=\$(sed -n 's/^name=//p' <<<"\$in"); ns=\$(sed -n 's/^ns=//p' <<<"\$in"); key=\$(sed -n 's/^key=//p' <<<"\$in"); v=\$(sed -n 's/^value=//p' <<<"\$in")
    mkdir -p "\$S/\${ns}__\${name}"; printf '%s' "\$v" | base64 -d > "\$S/\${ns}__\${name}/\$key"; exit 0;;
esac
exit 0
EOS
chmod +x "$D/bin/"*
run() { : > "$D/calls"; PATH="$D/bin:$PATH" bash -c '. hack/console-kb-reader.sh; ckr_ensure kubectl openagentix-knowledge openagentix-system; exit $?' 2>&1; echo "exit=$?"; }
KB="$D/state/openagentix-knowledge__kb-stats-reader/token"
CN="$D/state/openagentix-system__console-kb-reader/token"
: > "$D/openssl-calls"

echo "# a fresh install creates both Secrets with one value"
OUT=$(run)
t "exit 0" "$(grep -c '^exit=0$' <<<"$OUT")" 1
t "the knowledge base's Secret holds the value alone" "$(cat "$KB" 2>/dev/null)" "$CANARY"
t "the console's Secret holds the same value" "$(cat "$CN" 2>/dev/null)" "$CANARY"
t "the value was made once, with openssl rand -hex 32" "$(cat "$D/openssl-calls")" "openssl rand -hex 32"
t "the output says created, twice" "$(grep -c 'created$' <<<"$OUT")" 2
t "no line of output holds the value" "$(grep -c "$CANARY" <<<"$OUT")" 0
t "no kubectl call holds the value, in any argument" "$(grep -c "$CANARY" "$D/calls")" 0
t "the Secrets are written with server-side apply" "$(grep -c '^kubectl apply --server-side --force-conflicts --field-manager=openagentix-console-kb-reader -f -$' "$D/calls")" 2
t "the Secrets are never made with --from-literal" "$(grep -c 'from-literal' "$D/calls")" 0

echo "# a second run keeps both and writes nothing"
: > "$D/openssl-calls"
OUT=$(run)
t "kept, twice" "$(grep -c 'kept$' <<<"$OUT")" 2
t "no apply, no new value" "$(grep -c '^kubectl apply' "$D/calls")/$(wc -l < "$D/openssl-calls" | tr -d ' ')" 0/0

echo "# a missing Secret is made again from the other one, and the value does not change"
rm -rf "$D/state/openagentix-system__console-kb-reader"; : > "$D/openssl-calls"
OUT=$(run)
t "repaired" "$(grep -c 'repaired$' <<<"$OUT")" 1
t "same value" "$(cat "$CN")" "$CANARY"
t "no new value was made" "$(wc -l < "$D/openssl-calls" | tr -d ' ')" 0
rm -rf "$D/state/openagentix-knowledge__kb-stats-reader"
OUT=$(run)
t "the other direction: repaired" "$(grep -c 'repaired$' <<<"$OUT")" 1
t "same value again" "$(cat "$KB")" "$CANARY"

echo "# two different values: the knowledge base's wins, the console's is overwritten"
printf '%s' "other0123456789abcdef0123456789abcdef0123456789abcdef0123456789ab" > "$CN"
: > "$D/openssl-calls"
OUT=$(run)
t "the console's Secret now holds the knowledge base's value" "$(cat "$CN")" "$CANARY"
t "the knowledge base's Secret is unchanged" "$(cat "$KB")" "$CANARY"
t "reported as repaired, once" "$(grep -c 'repaired$' <<<"$OUT")" 1
t "no new value was made" "$(wc -l < "$D/openssl-calls" | tr -d ' ')" 0
t "the other value is in no output line and no call" "$(grep -c 'other0123' <<<"$OUT")/$(grep -c 'other0123' "$D/calls")" 0/0

echo "# a read error that is not NotFound writes nothing"
printf '%s' "other0123456789abcdef0123456789abcdef0123456789abcdef0123456789ab" > "$CN"
OUT=$(FAKE_GET_FAIL=1 run)
t "exit 1" "$(grep -c '^exit=1$' <<<"$OUT")" 1
t "no apply call was made" "$(grep -c '^kubectl apply' "$D/calls")" 0
t "no value was made" "$(wc -l < "$D/openssl-calls" | tr -d ' ')" 0
t "both Secrets are as they were" "$(cat "$KB")/$(cat "$CN")" "$CANARY/other0123456789abcdef0123456789abcdef0123456789abcdef0123456789ab"
printf '%s' "$CANARY" > "$CN"

echo "# failures stop the run, change nothing and never print the value"
OUT=$(FAKE_GET_FAIL=1 run)
t "an API server that cannot be asked is an error" "$(grep -c '^exit=1$' <<<"$OUT")" 1
t "and it says nothing was changed" "$(grep -c 'Nothing was changed' <<<"$OUT")" 1
rm -rf "$D/state"; mkdir -p "$D/state"
OUT=$(FAKE_APPLY_FAIL=1 run)
t "a failed write is an error" "$(grep -c '^exit=1$' <<<"$OUT")" 1
t "and no output line holds the value or the tool's own text" "$(grep -c "$CANARY\|CANARY-NOT-REAL" <<<"$OUT")" 0
exit $F
