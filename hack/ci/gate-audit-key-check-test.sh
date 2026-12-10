#!/usr/bin/env bash
# Test for install.sh gate_audit_key_check with a fake `kubectl` (no cluster): when the gate requires the key (more than one replica) and the Secret has no
# data key `key`, the install stops before helm; when the key is not required it only warns. Only key names are read, never a value.
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
mkdir -p "$D/bin"
awk '/^gate_audit_key_check\(\)\{/{p=1} p{print} p&&/^}/{exit}' install.sh > "$D/fn.sh"
t "the function was found in install.sh" "$(grep -c '^gate_audit_key_check' "$D/fn.sh")" 1
# kubectl: `get secret ... -o json` answers with the data keys named in FAKE_KEYS (a Secret with no `key` entry by default)
cat > "$D/bin/kubectl" <<'EOS'
#!/usr/bin/env bash
echo "kubectl $*" >> "$FAKE_CALLS"
case "$*" in
  "get secret"*"-o json") printf '{"data":{%s}}\n' "$FAKE_KEYS";;
  *) exit 1;;
esac
EOS
chmod +x "$D/bin/kubectl"
run(){ : > "$D/calls"; ( export FAKE_CALLS="$D/calls"; K="$D/bin/kubectl"; PATH="$D/bin:$PATH"; die(){ printf 'ERROR: %s\n' "$*" >&2; exit 1; }; . "$D/fn.sh"; gate_audit_key_check gw a2a-gate-audit-key "$1" ) >"$D/out" 2>"$D/err"; echo $?; }

FAKE_KEYS='"key":"c2VjcmV0"'; export FAKE_KEYS
t "the key is there, required: go on" "$(run true)" 0
t "the key is there, not required: go on" "$(run false)" 0
FAKE_KEYS='"other":"eA=="'
t "no key entry, required: stop (exit 1)" "$(run true)" 1
t "no key entry, required: the message names the Secret and the command" "$(grep -c 'a2a-gate-audit-key -n gw --from-file=key=<(openssl rand -hex 32)' "$D/err")" 1
t "no key entry, required: the message says why" "$(grep -c 'refuses to start without the key' "$D/err")" 1
t "no key entry, not required: go on with a warning" "$(run false)" 0
t "no key entry, not required: WARN is printed" "$(grep -c '^WARN' "$D/out")" 1
t "only key names are asked for: no value is read (get secret -o json is the one call)" "$(grep -c '^kubectl get secret -n gw a2a-gate-audit-key -o json$' "$D/calls")" 1
t "nothing is written to the cluster" "$(grep -cE 'create|apply|patch|delete' "$D/calls")" 0
t "install.sh calls the check with the rendered requirement" "$(grep -c 'gate_audit_key_check "$GATE_NS" "$GATE_AUDIT_S" "$GATE_KEY_REQ"' install.sh)" 1
exit $F
