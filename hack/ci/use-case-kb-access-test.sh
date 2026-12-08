#!/usr/bin/env bash
# Offline test of ADR 0030, slice 6: the bank and the equipment use case each own a collection of the shared knowledge base, and the full demo keeps what it reads.
# It renders the chart and runs hack/compose-values.sh, the way the installers do, and reads the ConfigMap kb-access (the lists the knowledge base enforces).
#   - standalone: each use case sets the mode to enforce and its profile lists its own collection; the two together keep two lists, each with its own collection only;
#   - beside the full demo: the use case files set no mode (ADR 0030 section 9). components/knowledge/access-demo-values.yaml (enforce) and access-demo-report-values.yaml
#     (report) set the mode and the shared group's collections, the ones the full demo reads today (openagentix, graph-canary);
#   - a use case that lists the collection of the other is refused when the values are composed.
# No cluster, no Docker, no network. Needs helm, jq and the Python yq. Usage: hack/ci/use-case-kb-access-test.sh   (exit 1 on any failure)
set -u
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
UC="$ROOT/examples/use-cases"; CHART="$ROOT/charts/openagentix"; COMPOSE="$ROOT/hack/compose-values.sh"
PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "$2"; }
check() { if eval "$2"; then ok "$1"; else bad "$1" "${3:-condition false: $2}"; fi; }
for t in helm jq yq; do command -v "$t" >/dev/null || { echo "ERROR: $t is required" >&2; exit 2; }; done
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
QS="$ROOT/components/quickstart/values.yaml"
APIS=(--set-json 'controlPlane.apiServerCIDRs=["172.18.0.0/24"]')
API_V=(--api-versions agentkourier.dev/v1alpha1)
# access <rendered yaml>: the mode and the lists of the callers, "enforce dealer=kestrel-service disputes=fernvale-disputes tools="
access() { yq -r 'select(.kind=="ConfigMap" and .metadata.name=="kb-access")|.data["access.json"]' "$1" | jq -r '.mode+" "+([.callers[]|.name+"="+(.collections|join("+"))]|sort|join(" "))'; }

BANK="$UC/bank"; EQ="$UC/equipment"
echo "# each use case alone: its profile lists its own collection, the mode is enforce, the schema is on"
for uc in bank equipment; do
  case $uc in bank) g=disputes; c=fernvale-disputes; p=disputes;; equipment) g=dealer; c=kestrel-service; p=dealer;; esac
  V="$UC/$uc/values.yaml"
  check "$uc: the profile $p lists only the collection $c" "[ \"\$(yq -c '.mcp.profiles[]|select(.name==\"$p\")|.knowledgeCollections' '$V')\" = '[\"$c\"]' ]"
  check "$uc: the profile $p lists the read tool kb_graph_schema" "yq -e '.mcp.profiles[]|select(.name==\"$p\")|.tools.knowledge|index(\"kb_graph_schema\")' '$V' >/dev/null"
  check "$uc: knowledge.access.mode is enforce, and graph schemas are on" "[ \"\$(yq -r '.knowledge.access.mode' '$V')\" = enforce ] && [ \"\$(yq -r '.knowledge.kb.graph.schemas.enabled' '$V')\" = true ]"
  helm template t "$CHART" -f "$QS" -f "$V" "${APIS[@]}" > "$T/$uc.yaml" 2> "$T/$uc.err"; rc=$?
  check "$uc: the quick start plus the values render" "[ $rc = 0 ]" "$(head -3 "$T/$uc.err")"
  A=$(access "$T/$uc.yaml")
  check "$uc: the knowledge base enforces, the group $g reads $c and nothing else" "[ \"\${A%% *}\" = enforce ] && printf '%s' '$A' | tr ' ' '\n' | grep -qx '$g=$c' && ! printf '%s' '$A' | tr ' ' '\n' | grep -E '^$g=' | grep -q '+'" "$A"
  check "$uc: no caller of the install reads the other use case's collection" "! printf '%s' '$A' | grep -Eq '(fernvale-disputes.*kestrel-service|kestrel-service.*fernvale-disputes)'" "$A"
  check "$uc: the tool group $g has the tool kb_graph_schema registered by the chart (the schema switch is on in the render)" "yq -r 'select(.kind==\"Deployment\" and .metadata.name==\"kb\")|.spec.template.spec.containers[0].env[]?|select(.name|test(\"SCHEMA\"))|.value' '$T/$uc.yaml' | grep -qi true"
  check "$uc: a schema file exists, and is valid JSON-able YAML with a version and entity types" "[ \"\$(yq -r '.version' '$UC/$uc/seed/graph/schema.yaml')\" -ge 1 ] && [ \"\$(yq -r '.entityTypes|length' '$UC/$uc/seed/graph/schema.yaml')\" -ge 5 ]"
  check "$uc: install.sh loads the collection through hack/kb-use-case-load.sh with the schema, and no longer calls the two loaders by hand" "grep -q 'kb-use-case-load' '$UC/$uc/install.sh' && grep -q 'seed/graph/schema.yaml' '$UC/$uc/install.sh' && ! grep -Eq '\"\$KB_INGEST\" \"\$HERE/seed|\"\$KB_GRAPH_LOAD\" \"\$COLLECTION\"' '$UC/$uc/install.sh'"
done

echo "# the software organisation use case has no knowledge tool: nothing changes for it (ADR 0030, section 9)"
SW="$UC/software-org"
check "software-org: no profile lists a knowledge tool, and none lists knowledgeCollections" "[ -z \"\$(yq -r '.mcp.profiles[]?|(.tools.knowledge // empty), (.knowledgeCollections // empty)|tojson' '$SW/values.yaml' '$SW/values-full-demo.yaml' 2>/dev/null)\" ]"
check "software-org: its values set no knowledge.access" "[ \"\$(yq -r '.knowledge.access // \"none\"' '$SW/values.yaml')\" = none ]"

echo "# the two together (the installers' own composition): two lists, each with its own collection"
"$COMPOSE" -o "$T/both.yaml" "$QS" "$BANK/values.yaml" "$EQ/values.yaml" 2> "$T/both.err"; rc=$?
check "the quick start, the bank and the equipment values compose with no refusal" "[ $rc = 0 ]" "$(head -5 "$T/both.err")"
helm template t "$CHART" -f "$T/both.yaml" "${APIS[@]}" > "$T/both-r.yaml" 2> "$T/both-r.err"; rc=$?
check "the composed values render" "[ $rc = 0 ]" "$(head -3 "$T/both-r.err")"
A=$(access "$T/both-r.yaml")
check "the knowledge base enforces: dealer reads kestrel-service only, disputes reads fernvale-disputes only" "printf '%s' '$A' | grep -q '^enforce ' && printf '%s' '$A' | tr ' ' '\n' | grep -qx 'dealer=kestrel-service' && printf '%s' '$A' | tr ' ' '\n' | grep -qx 'disputes=fernvale-disputes'" "$A"

echo "# a use case that lists the collection of the other is refused"
yq '(.mcp.profiles[]|select(.name=="dealer")|.knowledgeCollections) += ["fernvale-disputes"]' "$EQ/values.yaml" > "$T/eq-spy.yaml"
"$COMPOSE" -o "$T/spy.yaml" "$QS" "$BANK/values.yaml" "$T/eq-spy.yaml" > "$T/spy.out" 2>&1; rc=$?
check "the equipment profile that also lists fernvale-disputes is refused when composed after the bank, naming the collection" "[ $rc != 0 ] && grep -q 'fernvale-disputes' '$T/spy.out'" "rc=$rc $(head -5 "$T/spy.out")"
yq '(.mcp.profiles[]|select(.name=="disputes")|.knowledgeCollections) += ["kestrel-service"]' "$BANK/values.yaml" > "$T/bank-spy.yaml"
"$COMPOSE" -o "$T/spy2.yaml" "$QS" "$EQ/values.yaml" "$T/bank-spy.yaml" > "$T/spy2.out" 2>&1; rc=$?
check "the bank profile that also lists kestrel-service is refused when composed after the equipment, naming the collection" "[ $rc != 0 ] && grep -q 'kestrel-service' '$T/spy2.out'" "rc=$rc $(head -5 "$T/spy2.out")"

echo "# beside the full demo: the use case files set no mode, the access file does"
DEMO=(components/channels/demo-values.yaml components/schedules/demo-values.yaml components/notify/demo-values.yaml components/observability/demo-values.yaml components/knowledge/graph-demo-values.yaml components/governance/demo-values.yaml components/governance/profiles-demo-values.yaml components/governance/memory-demo-values.yaml components/control-plane/demo-values.yaml components/console/demo-values.yaml components/tools/own-service-accounts-values.yaml)
for f in "$UC/bank/values-full-demo.yaml" "$UC/equipment/values-full-demo.yaml"; do
  n=$(basename "$(dirname "$f")")
  check "$n: values-full-demo.yaml lists its collection on its profile, sets no mode and no shared list" "[ \"\$(yq -c '[.mcp.profiles[]|select(.name==\"disputes\" or .name==\"dealer\")|.knowledgeCollections]' '$f')\" != '[null]' ] && [ \"\$(yq -r '.knowledge.access // \"none\"' '$f')\" = none ]"
  check "$n: values-full-demo.yaml lists kb_graph_schema on its profile, and the same profile as values.yaml" "[ \"\$(yq -c '[.mcp.profiles[]|select(.name==\"disputes\" or .name==\"dealer\")]' '$f')\" = \"\$(yq -c '[.mcp.profiles[]|select(.name==\"disputes\" or .name==\"dealer\")]' '$UC/$n/values.yaml')\" ]"
done
for m in "" "-report"; do
  AF="$ROOT/components/knowledge/access-demo$m-values.yaml"
  want=enforce; [ -n "$m" ] && want=report
  check "access-demo$m-values.yaml exists: mode $want, the shared group reads openagentix and graph-canary" "[ \"\$(yq -r '.knowledge.access.mode' '$AF')\" = $want ] && [ \"\$(yq -c '.knowledge.access.sharedGroupCollections' '$AF')\" = '[\"openagentix\",\"graph-canary\"]' ]"
  : > "$T/demo.json"; DEMO_ARGS=()
  for f in "${DEMO[@]}"; do yq . "$ROOT/$f" >> "$T/demo.json"; done
  yq . "$AF" >> "$T/demo.json"
  jq -s 'reduce .[] as $x ({}; . * $x)' "$T/demo.json" > "$T/demo-merged$m.yaml"
  "$COMPOSE" -o "$T/beside$m.yaml" "$T/demo-merged$m.yaml" "$BANK/values-full-demo.yaml" "$EQ/values-full-demo.yaml" 2> "$T/beside$m.err"; rc=$?
  check "mode ${want}: the full demo, the access file and both use case files compose with no refusal" "[ $rc = 0 ]" "$(head -5 "$T/beside$m.err")"
  helm template t "$CHART" "${API_V[@]}" -f "$T/beside$m.yaml" "${APIS[@]}" > "$T/beside$m-r.yaml" 2> "$T/beside$m-r.err"; rc=$?
  check "mode ${want}: the composed values render" "[ $rc = 0 ]" "$(head -3 "$T/beside$m-r.err")"
  A=$(access "$T/beside$m-r.yaml")
  check "mode ${want}: the knowledge base is in mode $want" "[ \"\${A%% *}\" = $want ]" "$A"
  check "mode ${want}: disputes reads fernvale-disputes only, dealer reads kestrel-service only" "printf '%s' '$A' | tr ' ' '\n' | grep -qx 'disputes=fernvale-disputes' && printf '%s' '$A' | tr ' ' '\n' | grep -qx 'dealer=kestrel-service'" "$A"
  check "mode ${want}: the shared group (the tool group of the full demo agents) still reads openagentix and graph-canary: nothing the full demo reads is lost" "printf '%s' '$A' | tr ' ' '\n' | grep -qx 'tools=graph-canary+openagentix'" "$A"
done

echo; echo "passed=$PASS failed=$FAIL"
[ "$FAIL" -eq 0 ]
