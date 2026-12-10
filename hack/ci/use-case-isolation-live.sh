#!/usr/bin/env bash
# Live check of the isolation of the use case collections (ADR 0030, slice 6), on a cluster that the installers of the bank and/or the equipment use case set up (the
# quick start plus the use case values, the stub model with the scenarios; or beside a full demo with hack/compose-values.sh):
#
#   USE_CASE_ISOLATION_LIVE=1 hack/ci/use-case-isolation-live.sh
#
# Opt-in: it does nothing without USE_CASE_ISOLATION_LIVE=1. Same guard as the other live scripts (kind or k3d, a CI run, or USE_CASE_ISOLATION_CI_CONTEXT naming
# the current context exactly). It changes the cluster for a while (it makes the tool servers trust the API server's tokens, and restarts them) and puts everything back
# on every way out.
#
# It works with the use cases it finds (a tool server tools-disputes for the bank, tools-dealer for the equipment). What it settles:
#   1. the knowledge base is in the mode the ConfigMap kb-access says, and each use case's group reads its own collection only (the ConfigMap lists exactly that);
#   2. the tool server of a use case, called directly with a token of the API server, answers kb_search on its own collection with results;
#   3. the same call on the collection of the OTHER use case answers byte for byte like a call on a collection that does not exist (the names are replaced before the
#      comparison), and none of the other use case's document titles is in it. With both use cases installed the other collection really exists, so this is the
#      isolation; with one installed it is the control that the answer for a missing collection is what it is;
#   4. the graph schema of each collection is set (the admin API), and a fact set that breaks it is refused with the rule key, and nothing of it is stored (the real fact set
#      is still there and has the same number of entities);
#   5. no value of a tool group and no document text of a seed is in a log line of the knowledge base.
# The agent path (a real session through the A2A gate, the stub model) is the evaluation set of hack/ci/bank-live.sh and hack/ci/equipment-live.sh, which both hold the case
# other-domain-document-absent. Isolation against a compromised tool server holds only with mcp.virtual.ownServiceAccounts on (ADR 0031), which the use case values turn on.
# Exit 1 when a check fails. It never prints a token or a header value.
set -u
[ "${USE_CASE_ISOLATION_LIVE:-0}" = 1 ] || { echo "use-case-isolation-live: set USE_CASE_ISOLATION_LIVE=1 to run this against the current cluster (it is opt-in)"; exit 0; }
KBASE=${KUBECTL:-kubectl}
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
# the one guard of the live CI scripts (issue #212): kind or k3d only, a CI run or the named context, never kind-openagentix by hand; it reads the kubeconfig and nothing else
. "$(cd "$(dirname "$0")" && pwd)/lib/require-ci-context.sh"
KUBECTL=${KUBECTL:-kubectl}; export KUBECTL
require_ci_context use-case-isolation-live USE_CASE_ISOLATION_CI_CONTEXT
CTX_NOW=$($KBASE config current-context 2>/dev/null || true)
K="$KBASE --context=$CTX_NOW"
MCPNS=${MCP_NAMESPACE:-mcp-tools}; KBNS=openagentix-knowledge
PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "got '$2', want '$3'"; fi; }
TD=$(mktemp -d)
PFS=""; OIDC_PATCHED=0; OIDC_ORIG=""; TOOL_SERVERS=""
tool_servers() { $K get virtualmcpserver -n "$MCPNS" -o name 2>/dev/null | sed 's#.*/##' | grep -E '^tools(-|$)'; }
restore_oidc() {   # returns 1 when the settings or a restart could not be put back
  [ "$OIDC_PATCHED" = 1 ] || return 0
  local rc=0 v
  $K patch mcpoidcconfig substrate-actor-jwt -n "$MCPNS" --type merge -p "$OIDC_ORIG" >/dev/null 2>&1 || { echo "       the identity settings could not be patched back" >&2; rc=1; }
  for v in $TOOL_SERVERS; do $K rollout restart "deployment/$v" -n "$MCPNS" >/dev/null 2>&1 || { echo "       tool server $v: restart failed" >&2; rc=1; }; done
  for v in $TOOL_SERVERS; do $K rollout status "deployment/$v" -n "$MCPNS" --timeout=180s >/dev/null 2>&1 || { echo "       tool server $v: not ready after the restart" >&2; rc=1; }; done
  OIDC_PATCHED=0
  return $rc
}
cleanup() {
  rm -f "$TD"/tok-* "$TD"/*.h
  for p in $PFS; do kill "$p" 2>/dev/null; done
  restore_oidc
  $K delete clusterrolebinding ci-jwks-anonymous --ignore-not-found >/dev/null 2>&1
  $K delete configmap ci-apiserver-ca -n "$MCPNS" --ignore-not-found >/dev/null 2>&1
  rm -rf "$TD"
}
trap cleanup EXIT
export KUBE_CONTEXT="$CTX_NOW"
free_port() { python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])'; }

# the use cases that are installed: profile (the tool group), own collection, fact set, seed directory, the schema and the facts file, a title of a document of the OTHER one
UCS=""
$K get virtualmcpserver -n "$MCPNS" tools-disputes >/dev/null 2>&1 && UCS="$UCS bank"
$K get virtualmcpserver -n "$MCPNS" tools-dealer >/dev/null 2>&1 && UCS="$UCS equipment"
uc_profile() { case $1 in bank) echo disputes;; equipment) echo dealer;; esac; }
uc_coll() { case $1 in bank) echo fernvale-disputes;; equipment) echo kestrel-service;; esac; }
uc_factset() { case $1 in bank) echo fernvale-bank;; equipment) echo kestrel-fleet;; esac; }
uc_facts() { case $1 in bank) echo dispute-facts.yaml;; equipment) echo service-facts.yaml;; esac; }
uc_badname() { case $1 in bank) echo "Case DSP-26-6";; equipment) echo "Machine KH4120-317";; esac; }
uc_badtype() { case $1 in bank) echo case;; equipment) echo machine;; esac; }
uc_other() { case $1 in bank) echo equipment;; equipment) echo bank;; esac; }
uc_leak() { case $1 in bank) echo 'bulletin|thermostat|KH4120|Copperton';; equipment) echo 'Ficticard|Fernvale|DSP-[0-9]{4}|provisional credit';; esac; }
[ -n "$UCS" ] || { echo "use-case-isolation-live: neither tools-disputes nor tools-dealer exists: install a use case first"; exit 2; }
echo "# the use cases found:$UCS"

echo "# the knowledge base lists: each use case's group reads its own collection and nothing else"
ACC=$($K get configmap kb-access -n "$KBNS" -o jsonpath='{.data.access\.json}' 2>/dev/null)
echo "       kb-access: $(jq -c '{mode,callers:[.callers[]|{name,collections}]}' <<<"$ACC" 2>/dev/null)"
for uc in $UCS; do
  check "$uc: the group $(uc_profile "$uc") reads exactly $(uc_coll "$uc")" "$(jq -r --arg g "$(uc_profile "$uc")" '[.callers[]|select(.name==$g)|.collections|join("+")]|first // "none"' <<<"$ACC")" "$(uc_coll "$uc")"
done
check "the mode of the knowledge base is enforce" "$(jq -r .mode <<<"$ACC")" enforce

echo "# the graph schema of each collection is set, and a fact set that breaks it is refused"
for uc in $UCS; do
  c=$(uc_coll "$uc"); fs=$(uc_factset "$uc"); facts="$ROOT/examples/use-cases/$uc/seed/graph/$(uc_facts "$uc")"
  KB_GRAPH_SCHEMA_OUT=$(KUBECTL="$KBASE" KUBE_CONTEXT="$CTX_NOW" "$ROOT/hack/kb-graph-schema.sh" "$c" "$ROOT/examples/use-cases/$uc/seed/graph/schema.yaml" 2>&1); rc=$?
  check "$uc: setting the same schema again changes nothing (exit 0, 'no change')" "$rc $(grep -c -i 'no change\|identical\|unchanged' <<<"$KB_GRAPH_SCHEMA_OUT" | awk '{print ($1>0)?"yes":"no"}')" "0 yes"
  # the fact set with one name that does not fit the key of its type, and the type of its first entity as declared: the real facts file with one name replaced
  yq -c --arg t "$(uc_badtype "$uc")" --arg n "$(uc_badname "$uc")" '. as $d | $d | .entities += [{name:$n, type:$t}]' "$facts" > "$TD/bad-$uc.json"
  BAD_OUT=$(KUBECTL="$KBASE" KUBE_CONTEXT="$CTX_NOW" "$ROOT/hack/kb-graph-load.sh" "$c" ci-bad-facts "$TD/bad-$uc.json" 2>&1); rc=$?
  check "$uc: a fact set with a name that does not fit the key is refused (exit 1), says it was not stored, and names the rule key" "$rc $(grep -c 'NOT stored' <<<"$BAD_OUT" | awk '{print ($1>0)?"yes":"no"}') $(grep -c ': key' <<<"$BAD_OUT" | awk '{print ($1>0)?"yes":"no"}')" "1 yes yes"
  yq -c '.entities[0].type = "organization"' "$facts" > "$TD/badtype-$uc.json"
  BAD_OUT=$(KUBECTL="$KBASE" KUBE_CONTEXT="$CTX_NOW" "$ROOT/hack/kb-graph-load.sh" "$c" ci-bad-facts "$TD/badtype-$uc.json" 2>&1); rc=$?
  check "$uc: a fact set with a type that the schema does not declare (a built-in one) is refused, rule type" "$rc $(grep -c ': type' <<<"$BAD_OUT" | awk '{print ($1>0)?"yes":"no"}')" "1 yes"
  GOOD_OUT=$(KUBECTL="$KBASE" KUBE_CONTEXT="$CTX_NOW" "$ROOT/hack/kb-graph-load.sh" "$c" "$fs" "$facts" 2>&1); rc=$?
  check "$uc: the real fact set loads again with no change after the refusals (nothing of a refused set was stored)" "$rc $(grep -c 'no change' <<<"$GOOD_OUT" | awk '{print ($1>0)?"yes":"no"}')" "0 yes"
done

echo "# the tool servers, called directly (the identity settings are changed for this part and restored)"
OIDC_ORIG=$($K get mcpoidcconfig substrate-actor-jwt -n "$MCPNS" -o json | jq -c '{spec:{inline:(.spec.inline|{issuer,jwksUrl,caBundleRef})}}')
if [ -z "$OIDC_ORIG" ]; then
  bad "could not read the identity settings" "nothing was changed, so this section stops here: it cannot put them back"
  echo; echo "use-case-isolation-live: passed=$PASS failed=$FAIL"; exit 1
fi
$K get configmap kube-root-ca.crt -n "$MCPNS" -o json | jq --arg n ci-apiserver-ca '{apiVersion:"v1",kind:"ConfigMap",metadata:{name:$n,namespace:.metadata.namespace},data:{"ca.crt":.data["ca.crt"]}}' | $K apply -f - >/dev/null
$K create clusterrolebinding ci-jwks-anonymous --clusterrole=system:service-account-issuer-discovery --group=system:unauthenticated --dry-run=client -o yaml | $K apply -f - >/dev/null
TOOL_SERVERS=$(tool_servers)
OIDC_PATCHED=1
$K patch mcpoidcconfig substrate-actor-jwt -n "$MCPNS" --type merge -p '{"spec":{"inline":{"issuer":"https://kubernetes.default.svc.cluster.local","jwksUrl":"https://kubernetes.default.svc/openid/v1/jwks","caBundleRef":{"configMapRef":{"name":"ci-apiserver-ca","key":"ca.crt"}}}}}' >/dev/null
for v in $TOOL_SERVERS; do $K rollout restart "deployment/$v" -n "$MCPNS" >/dev/null 2>&1; done
for v in $TOOL_SERVERS; do $K rollout status "deployment/$v" -n "$MCPNS" --timeout=180s >/dev/null 2>&1 || echo "       (tool server $v: restart not confirmed)"; done
mcp_token() { $K create token default -n "$MCPNS" --audience "$1" --duration 10m 2>/dev/null; }
mcp_post() {  # mcp_post <port> <token file> <session id or -> <json>: prints the JSON-RPC answer (the data line of an event stream, or the body)
  local port=$1 tf=$2 sid=$3 body=$4 out hdr=()
  [ "$sid" = - ] || hdr=(-H "Mcp-Session-Id: $sid")
  out=$(curl -s -m 30 -D "$tf.h" -K <(printf 'header = "Authorization: Bearer %s"\n' "$(cat "$tf")") -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' ${hdr[@]+"${hdr[@]}"} -d "$body" "http://127.0.0.1:$port/mcp" 2>/dev/null)
  if grep -q '^data:' <<<"$out"; then sed -n 's/^data: *//p' <<<"$out" | tail -1; else printf '%s' "$out"; fi
}
mcp_open() {  # mcp_open <port> <token file>: prints the session id
  mcp_post "$1" "$2" - '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"use-case-isolation-live","version":"0"}}}' >/dev/null
  local sid; sid=$(grep -i '^mcp-session-id:' "$2.h" | tr -d '\r' | awk '{print $2}')
  [ -z "$sid" ] || mcp_post "$1" "$2" "$sid" '{"jsonrpc":"2.0","method":"notifications/initialized"}' >/dev/null
  printf '%s' "${sid:--}"
}
mcp_call() { mcp_post "$1" "$2" "$3" "{\"jsonrpc\":\"2.0\",\"id\":$4,\"method\":\"$5\",\"params\":$6}"; }
search() {  # search <port> <token file> <sid> <tool prefix> <collection>: the text of the answer to kb_search
  mcp_call "$1" "$2" "$3" 7 tools/call "{\"name\":\"$4_kb_search\",\"arguments\":{\"query\":\"policy rule bulletin credit warranty\",\"collection\":\"$5\",\"top_k\":5}}" | jq -r '[.result.content[]?.text, (.error.message // empty)]|join(" ")' 2>/dev/null
}
for uc in $UCS; do
  p=$(uc_profile "$uc"); c=$(uc_coll "$uc"); o=$(uc_other "$uc"); oc=$(uc_coll "$o")
  PORT=$(free_port); $K port-forward -n "$MCPNS" "svc/vmcp-tools-$p" "$PORT:4483" >/dev/null 2>&1 & PFS="$PFS $!"
  sleep 4
  mcp_token "openagentix-vmcp-$p" > "$TD/tok-$p"
  SID=-; for _ in $(seq 1 10); do SID=$(mcp_open "$PORT" "$TD/tok-$p"); [ "$SID" != - ] && break; sleep 5; done
  OWN=$(search "$PORT" "$TD/tok-$p" "$SID" "knowledge-$p" "$c")
  check "$uc: kb_search on its own collection $c through the tool server of the group $p answers with results (not the No results answer of a missing collection)" "$([ -n "$OWN" ] && ! grep -q '^No results' <<<"$OWN" && echo yes || echo no)" yes
  OTHER=$(search "$PORT" "$TD/tok-$p" "$SID" "knowledge-$p" "$oc")
  MISSING=$(search "$PORT" "$TD/tok-$p" "$SID" "knowledge-$p" "zz-no-such-collection")
  echo "       the answer for $oc: $(printf '%s' "$OTHER" | cut -c1-200)"
  check "$uc: the answer for the collection of the other use case ($oc) is the answer for a collection that does not exist, byte for byte once the names are replaced" "$(printf '%s' "$OTHER" | sed "s/$oc/COLL/g")" "$(printf '%s' "$MISSING" | sed 's/zz-no-such-collection/COLL/g')"
  check "$uc: the answer for a missing collection is the knowledge base's own answer (it starts with No results), so two empty answers or two identical errors do not pass" "$(printf '%s' "$MISSING" | grep -c '^No results')/$(printf '%s' "$OTHER" | grep -c '^No results')" 1/1
  check "$uc: and it holds no document title or text of the other use case" "$(printf '%s' "$OTHER" | grep -Eic "$(uc_leak "$uc")")" 0
  NOCOLL=$(mcp_call "$PORT" "$TD/tok-$p" "$SID" 8 tools/call "{\"name\":\"knowledge-${p}_kb_search\",\"arguments\":{\"query\":\"policy rule bulletin credit warranty\",\"top_k\":10}}" | jq -r '[.result.content[]?.text]|join(" ")' 2>/dev/null)
  check "$uc: a search with no collection returns nothing of the other use case" "$(printf '%s' "$NOCOLL" | grep -Eic "$(uc_leak "$uc")")" 0
done
for p in $PFS; do kill "$p" 2>/dev/null; done; PFS=""
if restore_oidc; then ok "the identity settings were put back and every tool server was restarted and is ready"; else bad "the identity settings were NOT restored" "see the lines above: tool servers may still trust the API server tokens until they restart"; fi
check "after the restore every tool server is Ready again" "$($K get virtualmcpserver -n "$MCPNS" -o json | jq -r '[.items[]|select(([.status.conditions[]?|select(.type=="Ready")|.status]|first // "Unknown")!="True")|.metadata.name]|join(",")')" ""

echo "# no value of a tool group and no document text is in a log of the knowledge base"
LEAK=0
for v in $($K get secret kb-callers -n "$KBNS" -o json 2>/dev/null | jq -r '.data|to_entries[]|.value'); do
  val=$(printf '%s' "$v" | base64 -d 2>/dev/null | sed 's/^Bearer //')
  [ -n "$val" ] || continue
  LEAK=$((LEAK + $($K logs -n "$KBNS" deploy/kb --all-containers --tail=4000 2>/dev/null | grep -cFf <(printf '%s\n' "$val"))))   # the value is read from a descriptor, never from a command line
done
check "no caller value is in the log of the knowledge base" "$LEAK" 0
check "no document text of the seeds is in a log line of the knowledge base" "$($K logs -n "$KBNS" deploy/kb --all-containers --tail=4000 2>/dev/null | grep -Eic 'Ficticard Scheme Dispute Rules|Hydraulic pump seal|coolant temperature high')" 0

echo
echo "use-case-isolation-live: passed=$PASS failed=$FAIL"
[ "$FAIL" = 0 ]
