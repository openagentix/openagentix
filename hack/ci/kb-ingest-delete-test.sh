#!/usr/bin/env bash
# Tests for the flag --delete of hack/kb-ingest.sh (a flag, never an environment variable: an exported variable must not turn the loads of the platform installer into deletes) (ADR 0030, section 9): it deletes the documents that the directory would load, by the same ids, and loads
# nothing. The use case installers use it to empty a collection that was loaded before its graph schema existed. A fake `curl` records the calls (no cluster).
# The admin token is a canary, so that every recorded call and every line of output can be searched for it.
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
mkdir -p "$D/bin" "$D/docs/sub"
CANARY=canary-admin-token-0123456789abcdef
printf '# Alpha\n\ntext\n' > "$D/docs/alpha.md"
printf '# Beta\n\ntext\n' > "$D/docs/sub/beta.md"
cat > "$D/bin/curl" <<EOS
#!/usr/bin/env bash
echo "curl \$*" >> "$D/calls"
out=""; want_code=0; prev=""
for a in "\$@"; do
  case "\$prev" in -o) out=\$a;; esac
  [ "\$a" = "%{http_code}" ] && want_code=1
  prev=\$a
done
case "\$*" in *"/readyz"*) exit 0;; esac
[ -z "\$out" ] || printf '{}' > "\$out"
if [ "\$want_code" = 1 ]; then printf '%s' "\${FAKE_CODE:-204}"; fi
exit 0
EOS
chmod +x "$D/bin/curl"
run() { : > "$D/calls"; PATH="$D/bin:$PATH" KB_URL=http://kb.test:8080 KB_ADMIN_TOKEN=$CANARY bash hack/kb-ingest.sh "$D/docs" kg --delete 2>&1; echo "exit=$?"; }

OUT=$(run)
t "it deletes each document by its id" "$(/usr/bin/grep -c -- '-X DELETE .*/v1/collections/kg/documents/alpha$' "$D/calls")/$(/usr/bin/grep -c -- '-X DELETE .*/v1/collections/kg/documents/sub%3Abeta$' "$D/calls")" 1/1
t "it puts nothing" "$(/usr/bin/grep -c -- '-X PUT' "$D/calls")" 0
t "it says what it did" "$(/usr/bin/grep -c 'deleted 2 document(s) of collection .kg., 0 failed' <<<"$OUT")" 1
t "exit 0" "$(/usr/bin/grep -c '^exit=0$' <<<"$OUT")" 1
t "the token is in no line of output and no argument" "$(/usr/bin/grep -c "$CANARY" <<<"$OUT")/$(/usr/bin/grep -c "$CANARY" "$D/calls")" 0/0
OUT=$(FAKE_CODE=404 run)
t "a document that is not there is not a failure" "$(/usr/bin/grep -c '^exit=0$' <<<"$OUT")" 1
OUT=$(FAKE_CODE=500 run)
t "any other answer is a failure, exit 1" "$(/usr/bin/grep -c '^exit=1$' <<<"$OUT")" 1
: > "$D/calls"; OUT=$(PATH="$D/bin:$PATH" KB_URL=http://kb.test:8080 KB_ADMIN_TOKEN=$CANARY bash hack/kb-ingest.sh "$D/docs" kg 2>&1)
t "without the variable it still puts" "$(/usr/bin/grep -c -- '-X PUT' "$D/calls")" 2
: > "$D/calls"; OUT=$(PATH="$D/bin:$PATH" KB_URL=http://kb.test:8080 KB_ADMIN_TOKEN=$CANARY KB_INGEST_DELETE=1 KB_GRAPH_LOAD_DELETE=1 bash hack/kb-ingest.sh "$D/docs" kg 2>&1)
t "an exported KB_INGEST_DELETE=1 does not delete: the loads of the platform installer still put" "$(/usr/bin/grep -c -- '-X PUT' "$D/calls")/$(/usr/bin/grep -c -- '-X DELETE' "$D/calls")" 2/0
exit "$F"
