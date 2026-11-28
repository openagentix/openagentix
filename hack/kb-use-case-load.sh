#!/usr/bin/env bash
# Fill the collection of a use case in the order that ADR 0030 (section 9) asks for: the graph schema, then the documents, then the hand-written facts.
#
#   hack/kb-use-case-load.sh <collection> <factset-id> <docs-dir> <facts-file> <schema-file>
#
# - The schema is set first, so that a fact set that does not fit it is refused and no document is extracted under another set of types.
# - A collection that was loaded before the schema existed refuses the schema (the facts it holds carry the built-in types). Then the fact set and the documents of
#   this use case are deleted (KB_GRAPH_LOAD_DELETE=1, KB_INGEST_DELETE=1), the schema is set again, and everything is loaded again. The seed data is synthetic
#   and the installer loads it on every run anyway. If the schema is still refused (the collection holds documents this script did not load), it stops and
#   loads nothing: delete those documents yourself, or use another collection.
# - The three scripts are hack/kb-graph-schema.sh, hack/kb-ingest.sh and hack/kb-graph-load.sh. Tests give fakes in KB_GRAPH_SCHEMA, KB_INGEST and KB_GRAPH_LOAD.
#   KUBECTL and KUBE_CONTEXT go through to them as they are.
# Exit: 0 done, 1 a step failed, 2 usage.
set -uo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
COLL=${1:-}; FS=${2:-}; DOCS=${3:-}; FACTS=${4:-}; SCHEMA=${5:-}
[ -n "$COLL" ] && [ -n "$FS" ] && [ -n "$DOCS" ] && [ -n "$FACTS" ] && [ -n "$SCHEMA" ] || { echo "usage: $0 <collection> <factset-id> <docs-dir> <facts-file> <schema-file>" >&2; exit 2; }
KB_GRAPH_SCHEMA=${KB_GRAPH_SCHEMA:-$HERE/kb-graph-schema.sh}
KB_INGEST=${KB_INGEST:-$HERE/kb-ingest.sh}
KB_GRAPH_LOAD=${KB_GRAPH_LOAD:-$HERE/kb-graph-load.sh}

echo "setting the graph schema of the collection $COLL, before any document or fact is loaded"
if ! "$KB_GRAPH_SCHEMA" "$COLL" "$SCHEMA"; then
  echo "the collection $COLL was loaded before its schema existed (or holds facts the schema refuses): deleting the fact set $FS and the documents of this use case, then setting the schema again"
  # a fact set that is not there is not a failure here: the schema step below decides
  KB_GRAPH_LOAD_DELETE=1 "$KB_GRAPH_LOAD" "$COLL" "$FS" "$FACTS" || true
  KB_INGEST_DELETE=1 "$KB_INGEST" "$DOCS" "$COLL" || { echo "ERROR: could not delete the documents of $COLL. Nothing was loaded." >&2; exit 1; }
  "$KB_GRAPH_SCHEMA" "$COLL" "$SCHEMA" || { echo "ERROR: the schema is still refused by $COLL (it holds facts or documents that this script did not load). Nothing was loaded." >&2; exit 1; }
fi
echo "loading the documents into the collection $COLL"
"$KB_INGEST" "$DOCS" "$COLL" || { echo "ERROR: the documents did not load. The facts were not loaded." >&2; exit 1; }
echo "loading the graph facts into the fact set $FS"
"$KB_GRAPH_LOAD" "$COLL" "$FS" "$FACTS" || { echo "ERROR: the facts did not load." >&2; exit 1; }
