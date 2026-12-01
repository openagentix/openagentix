#!/usr/bin/env bash
# Tests for hack/kb-use-case-load.sh (ADR 0030, section 9): the order in which a use case installer fills its collection. The graph schema comes first, then the
# documents, then the facts. A collection that was loaded before the schema existed refuses the schema (the facts it holds carry other types): then the fact set
# and the documents of the use case are deleted, the schema is set again, and everything is loaded again. Fake scripts record the calls (no cluster).
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
mkdir -p "$D/docs"
fake() {  # <name> <fail-pattern-env>: records "name env-delete args" and fails when the named variable is 1 (the first N times)
  cat > "$D/$1" <<EOS
#!/usr/bin/env bash
echo "$1 \$*" >> "$D/calls"
if [ "\${$2:-}" = once ] && [ ! -e "$D/$1.failed" ]; then touch "$D/$1.failed"; echo "ERROR: http 409: the schema was NOT stored: existing facts do not fit" >&2; exit 3; fi
[ "\${$2:-}" = always ] && { echo "ERROR: http 409: the schema was NOT stored: existing facts do not fit" >&2; exit 3; }
[ "\${$2:-}" = other ] && { echo "ERROR: http 409: the version is not higher than the stored one" >&2; exit 1; }
[ "\${$3:-}" = fail ] && exit 1
exit 0
EOS
  chmod +x "$D/$1"
}
fake schema SCHEMA_FAILS NOPE
fake ingest INGEST_FAILS INGEST_FAILS
fake load LOAD_FAILS LOAD_FAILS
run() { : > "$D/calls"; rm -f "$D"/*.failed; KB_GRAPH_SCHEMA="$D/schema" KB_INGEST="$D/ingest" KB_GRAPH_LOAD="$D/load" bash hack/kb-use-case-load.sh kc fs "$D/docs" "$D/facts.yaml" "$D/schema.yaml" 2>&1; echo "exit=$?"; }
calls() { sed -E 's#'"$D"'#D#g' "$D/calls" | tr '\n' ';'; }

OUT=$(run)
t "a new collection: schema, then documents, then facts" "$(calls)" "schema kc D/schema.yaml;ingest D/docs kc;load kc fs D/facts.yaml;"
t "exit 0" "$(/usr/bin/grep -c '^exit=0$' <<<"$OUT")" 1
OUT=$(SCHEMA_FAILS=once run)
t "a collection loaded before the schema: fact set and documents are deleted, the schema is set again, then everything is loaded" "$(calls)" "schema kc D/schema.yaml;load kc fs D/facts.yaml --delete;ingest D/docs kc --delete;schema kc D/schema.yaml;ingest D/docs kc;load kc fs D/facts.yaml;"
t "and says why" "$(/usr/bin/grep -c 'was loaded before its schema' <<<"$OUT")" 1
t "exit 0" "$(/usr/bin/grep -c '^exit=0$' <<<"$OUT")" 1
OUT=$(SCHEMA_FAILS=always run)
t "a schema that is refused after the delete stops the load, with exit 1" "$(/usr/bin/grep -c '^exit=1$' <<<"$OUT")/$(/usr/bin/grep -c '^ingest D/docs kc$' "$D/calls")/$(/usr/bin/grep -c '^load kc fs D/facts.yaml$' "$D/calls")" 1/0/0
t "and says nothing was loaded" "$(/usr/bin/grep -c 'Nothing was loaded' <<<"$OUT")" 1
OUT=$(SCHEMA_FAILS=other run)
t "a schema failure that is not 'existing facts do not fit' (a version, a 404, a 401, the kb not ready) stops WITHOUT deleting anything: exit 1, no delete call" "$(/usr/bin/grep -c '^exit=1$' <<<"$OUT")/$(/usr/bin/grep -c -- '--delete' "$D/calls")/$(/usr/bin/grep -c '^ingest\|^load' "$D/calls")" 1/0/0
OUT=$(INGEST_FAILS=fail run)
t "documents that fail to load: exit 1, no facts" "$(/usr/bin/grep -c '^exit=1$' <<<"$OUT")/$(/usr/bin/grep -c '^load ' "$D/calls")" 1/0
OUT=$(LOAD_FAILS=fail run)
t "facts that fail to load: exit 1" "$(/usr/bin/grep -c '^exit=1$' <<<"$OUT")" 1
OUT=$(bash hack/kb-use-case-load.sh kc fs 2>&1; echo "exit=$?")
t "a missing argument is a usage error, exit 2" "$(/usr/bin/grep -c '^exit=2$' <<<"$OUT")" 1
exit "$F"
