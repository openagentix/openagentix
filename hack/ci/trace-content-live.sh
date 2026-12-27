#!/usr/bin/env bash
# Live check that a stored trace holds no message text when content capture is off (issue #419, ADR 0003). Opt-in: TRACE_CONTENT_LIVE=1. Two phases, one call each:
#   hack/ci/trace-content-live.sh off   content capture OFF (the default). The stored trace of one turn must hold neither marker, anywhere.
#   hack/ci/trace-content-live.sh on    content capture ON (the positive control, install with hack/ci/trace-content-on-values.yaml). The marker must be found.
# Run it after the quick start install with the bundled observability and the stub model's scenario hack/ci/trace-content-scenarios (STUB_SCENARIOS=hack/ci/trace-content-scenarios).
# No paid call: the answer is scripted by the stub model, so the run is a scripted run, not the behaviour of a model.
#
# What it does:
#   1. checks that the cluster is in the state the phase names (the chart's marker ConfigMap and the Jaeger config), so a phase cannot pass on the wrong install;
#   2. sends ONE turn through hack/ask.sh (the A2A gate). The user text holds a unique marker OA-MARKER-<random>; the scenario answers with OA-ANSWER-<same random>;
#   3. waits until the trace of THAT turn is in the store, found by time (it must start after the turn was sent), by service and by gen_ai.agent.name, never by the marker;
#   4. takes every trace that started after the turn, from every service, in two forms: the OTLP JSON of the search (/api/v3: resource, scope, spans, attributes, events,
#      links, status) and the classic JSON of each trace (/api/traces/<id>: tags, logs, processes). It searches the raw text of all of it for both markers and for the
#      random part alone, so a key, a value, an event, a process tag or a resource attribute is all the same to it;
#   5. off: fails when any of the three is found. on: fails when the user marker is NOT found.
# Controls (all required): zero traces fails; the trace must be of the agent asked, newer than the turn and have spans; the answer must hold the second marker (the
# scenario ran); the cluster state must match the phase; the search is tried on a made-up document that holds the marker in an event, a key, a process tag and a
# resource attribute before it is trusted.
# A find prints where it is (span name, the kind of place, the attribute key) and never the marker or the text around it: the log of a public run must not hold content.
# Env: KUBECTL, JAEGER_URL (query an existing Jaeger instead of a port-forward), OBS_NAMESPACE (openagentix-observability), TRACE_CONTENT_AGENT (quickstart),
# TRACE_CONTENT_ASK (the ask script), TRACE_CONTENT_POLL (seconds between polls, 5), TRACE_CONTENT_WAIT (seconds to wait for the trace, 150).
set -u
[ "${TRACE_CONTENT_LIVE:-0}" = 1 ] || { echo "trace-content-live: set TRACE_CONTENT_LIVE=1 to run this against the current cluster (it is opt-in)"; exit 0; }
K=${KUBECTL:-kubectl}
HERE="$(cd "$(dirname "$0")" && pwd)"
. "$HERE/lib/require-ci-context.sh"
KUBECTL=$K; export KUBECTL
require_ci_context trace-content-live TRACE_CONTENT_CI_CONTEXT
PHASE=${1:-}
case "$PHASE" in off|on) ;; *) echo "usage: hack/ci/trace-content-live.sh off|on" >&2; exit 2 ;; esac
for c in jq curl grep; do command -v "$c" >/dev/null || { echo "trace-content-live: $c is required" >&2; exit 2; }; done
OBS_NS=${OBS_NAMESPACE:-openagentix-observability}; AGENT=${TRACE_CONTENT_AGENT:-quickstart}
ASK=${TRACE_CONTENT_ASK:-$HERE/../ask.sh}; POLL=${TRACE_CONTENT_POLL:-5}; WAIT=${TRACE_CONTENT_WAIT:-150}
PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "got '$2', want '$3'"; fi; }
W=$(mktemp -d); PF=""
trap '[ -z "$PF" ] || kill "$PF" 2>/dev/null; rm -rf "$W"' EXIT

# --- the search -----------------------------------------------------------------------------------------------------------------
# found <needle> <dir>: the number of files of the corpus that hold the needle anywhere (case does not matter)
found() { grep -rliF -- "$1" "$2" 2>/dev/null | wc -l | tr -d ' '; }
# locate <needle> <file>: where the needle is in a JSON file, as lines "file= trace= span= where= key=". Never prints the needle or its neighbours: a name that holds it is hidden.
locate() {
  jq -r --arg m "$1" --arg f "$(basename "$2" | cut -c1-2)" '
    def hit: ascii_downcase | contains($m | ascii_downcase);
    def red: if (tostring | hit) then "<holds-marker>" else tostring end;
    . as $root
    | def at($q): $root | getpath($q);
      [paths(scalars)] | .[] as $p
    | select((at($p) | tostring | hit) or ($p | map(select(type == "string")) | any(hit)))
    | [range(($p | length); 0; -1) as $n | $p[:$n] | . as $q | select(at($q) | type == "object")] as $anc
    | ($anc | map(. as $q | select(at($q) | has("key"))) | first // null) as $kp
    | ($anc | map(. as $q | select(at($q) | (has("operationName") or has("spanId")))) | first // null) as $sp
    | "view=\($f) span=\(if $sp then (at($sp) | (.operationName // .name // "-") | red) else "-" end) where=\($p | map(select(type == "string") | red) | join(".")) key=\(if $kp then (at($kp) | .key | red) else "-" end)"
  ' "$2" 2>/dev/null | sort -u | head -n 12
}

# the search is tried on a made-up document before it is trusted: four places, two views
SELF="OA-SELFTEST-$(date +%s)"
mkdir -p "$W/self"
jq -n --arg m "$SELF" '{data:[{traceID:"t",spans:[{spanID:"s",operationName:"op",processID:"p1",tags:[{key:"k1",value:"v"},{key:("x."+$m),value:"v"}],logs:[{fields:[{key:"body",value:$m}]}]}],processes:{p1:{serviceName:"svc",tags:[{key:"t",value:$m}]}}}]}' > "$W/self/v1.json"
jq -n --arg m "$SELF" '{result:{resourceSpans:[{resource:{attributes:[{key:"note",value:{stringValue:$m}}]},scopeSpans:[{spans:[{spanId:"s",name:"op"}]}]}]}}' > "$W/self/v3.json"
SELF_N=$(( $(locate "$SELF" "$W/self/v1.json" | wc -l) + $(locate "$SELF" "$W/self/v3.json" | wc -l) ))
check "the search sees a marker in an attribute key, an event, a process tag and a resource attribute (4 places, 2 views)" "$SELF_N" 4
check "the search finds the made-up marker in both files and not in a clean corpus" "$(found "$SELF" "$W/self")/$(found "$SELF-NOT" "$W/self")" "2/0"
rm -rf "$W/self"

# --- the cluster is in the state the phase names ---------------------------------------------------------------------------------
echo "# phase $PHASE: content capture $([ "$PHASE" = off ] && echo OFF || echo ON)"
CAP=$($K get cm openagentix-observability -n "$OBS_NS" -o jsonpath='{.data.captureContent}' 2>/dev/null || true)
JCFG=$($K get cm jaeger-config -n "$OBS_NS" -o jsonpath='{.data.config\.yaml}' 2>/dev/null || true)
if [ "$PHASE" = off ]; then
  check "the chart says content capture is off (captureContent in the marker ConfigMap)" "$CAP" false
  check "the Jaeger config defines the content filter and the traces pipeline uses it (attributes/drop-content)" "$(grep -c '^  attributes/drop-content:' <<<"$JCFG")/$(grep -Ec 'processors: \[.*attributes/drop-content' <<<"$JCFG")" 1/1
else
  check "the chart says content capture is on (captureContent in the marker ConfigMap)" "$CAP" true
  check "the Jaeger config has no content filter" "$(grep -c 'attributes/drop-content' <<<"$JCFG")" 0
fi

# --- the store ----------------------------------------------------------------------------------------------------------------------
JAEGER=${JAEGER_URL:-}
if [ -z "$JAEGER" ]; then
  PORT=$(python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
  $K port-forward -n "$OBS_NS" svc/jaeger "$PORT:16686" >/dev/null 2>&1 &
  PF=$!; JAEGER="http://127.0.0.1:$PORT"
fi
up=no; for _ in $(seq 1 "${TRACE_CONTENT_UPWAIT:-60}"); do curl -fsS --max-time 5 "$JAEGER/api/v3/services" >/dev/null 2>&1 && { up=yes; break; }; sleep 1; done
check "the trace store answers (/api/v3/services)" "$up" yes
[ "$up" = yes ] || { echo; echo "trace-content-live[$PHASE]: passed=$PASS failed=$FAIL"; exit 1; }

# --- the agent is Ready (the documented signal of the runtime) ---------------------------------------------------------------------
# Not enough alone: in a failed run the installer's own wait on the AgentDefinition passed at once while `kubectl get agent` still said READY False. So the on phase also
# sends probe turns (below) until one of them shows that capture is in effect.
READY_WAIT=${TRACE_CONTENT_READY_WAIT:-300}
echo "       (agents before the wait: $($K get agent -n "${KAGENT_NS:-kagent}" --no-headers 2>/dev/null | awk '{printf "%s ready=%s  ", $1, $2}'))"
check "the agent is Ready (kubectl wait agent/$AGENT, up to ${READY_WAIT}s)" "$($K wait "agent/$AGENT" -n "${KAGENT_NS:-kagent}" --for=condition=Ready --timeout="${READY_WAIT}s" >/dev/null 2>&1 && echo yes || echo no)" yes

# --- a turn, and the wait until its trace is complete -------------------------------------------------------------------------
# The spans that carry content when capture is on are the model call span (generate_content ...) and the agent span (invoke_agent ...): both must be in the trace of the
# turn, and the number of spans of the trace must be unchanged over two polls, before anything is searched. An absence is only worth something on a complete trace.
collect() { # fills $W/c with the OTLP search of every service and the classic JSON of every trace found
  rm -rf "$W/c"; mkdir -p "$W/c"
  local to svc n=0 tid
  to=$(date -u -d '@'"$(( $(date +%s) + 120 ))" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "$(( $(date +%s) + 120 ))" +%Y-%m-%dT%H:%M:%SZ)
  for svc in $(curl -fsS --max-time 20 "$JAEGER/api/v3/services" 2>/dev/null | jq -r '.services[]?' 2>/dev/null); do
    n=$((n+1))
    curl -fsS --max-time 60 "$JAEGER/api/v3/traces?query.service_name=$(jq -rn --arg s "$svc" '$s|@uri')&query.start_time_min=$FROM&query.start_time_max=$to&query.num_traces=50" > "$W/c/v3.$n.json" 2>/dev/null || rm -f "$W/c/v3.$n.json"
  done
  for tid in $(cat "$W"/c/v3.*.json 2>/dev/null | jq -r '.result.resourceSpans[]?.scopeSpans[]?.spans[]?.traceId' 2>/dev/null | sort -u); do
    curl -fsS --max-time 60 "$JAEGER/api/traces/$tid" > "$W/c/v1.$tid.json" 2>/dev/null || rm -f "$W/c/v1.$tid.json"
  done
}
# the classic JSON files that are of the turn: a span of the agent asked that started after the turn, and at least one span
turn_files() {
  local f
  for f in "$W"/c/v1.*.json; do
    [ -f "$f" ] || continue
    jq -e --arg a "$AGENT" --argjson t0 "$T0US" '(.data[0].spans | length) > 0 and ([.data[0].spans[] | select(.startTime >= $t0) | select(any(.tags[]?; .key == "gen_ai.agent.name" and .value == $a))] | length) > 0' "$f" >/dev/null 2>&1 && echo "$f"
  done
}
# span_names <files>: the operation names of the spans, one a line
span_names() { [ $# -eq 0 ] || jq -r '.data[0].spans[]?.operationName' "$@" 2>/dev/null; }
turn() { # turn <label>: sends one turn and waits for its complete trace. Sets ID UM AM T0US FROM TF NT SP SIZE COMPLETE WHY WAITED
  local turnlabel=$1
  ID=$(LC_ALL=C tr -dc 'A-F0-9' </dev/urandom | head -c 14); UM="OA-MARKER-$ID"; AM="OA-ANSWER-$ID"
  local T0 ANS RC deadline prev=-1 stable=0 cur names have_model have_agent
  T0=$(date +%s); polls=0
  FROM=$(date -u -d "@$((T0 - 1))" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "$((T0 - 1))" +%Y-%m-%dT%H:%M:%SZ)
  T0US=$(( (T0 - 1) * 1000000 ))
  ANS=$("$ASK" "$AGENT" "oa-trace-content please reply. $UM" 2>/dev/null); RC=$?
  ASK_RC=$RC; ANS_HAS=$(grep -c -- "$AM" <<<"$ANS")
  COMPLETE=no; WHY="no trace of the turn in the store"; TF=""
  deadline=$(( $(date +%s) + WAIT ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    collect; TF=$(turn_files); polls=$((polls+1))
    if [ -n "$TF" ]; then
      # shellcheck disable=SC2086
      names=$(span_names $TF); cur=$(printf '%s\n' "$names" | grep -c . )
      have_model=$(printf '%s\n' "$names" | grep -c '^generate_content'); have_agent=$(printf '%s\n' "$names" | grep -c '^invoke_agent')
      if [ "$have_model" -eq 0 ]; then WHY="the model call span (generate_content) is not in the trace of the turn ($cur spans so far)"
      elif [ "$have_agent" -eq 0 ]; then WHY="the agent span (invoke_agent) is not in the trace of the turn ($cur spans so far)"
      elif [ "$cur" != "$prev" ]; then WHY="the trace of the turn is not yet stable ($([ "$prev" = -1 ] && echo "first reading" || echo "$prev ->") $cur spans)"; stable=0
      else stable=$((stable+1)); fi
      [ "$have_model" -gt 0 ] && [ "$have_agent" -gt 0 ] && [ "$stable" -ge 1 ] && { COMPLETE=yes; WHY=""; }
      prev=$cur
    fi
    # what the wait is for, in the log: this is the evidence of a trace that arrives in parts
    echo "       wait ($turnlabel, $(( $(date +%s) - T0 )) s, poll $polls): ${WHY:-complete}"
    [ "$COMPLETE" = yes ] && break
    sleep "$POLL"
  done
  WAITED=$(( $(date +%s) - T0 )); WPOLLS=$polls
  NT=$(ls "$W"/c/v1.*.json 2>/dev/null | wc -l | tr -d ' ')
  SP=$(cat "$W"/c/v1.*.json 2>/dev/null | jq -s '[.[].data[0].spans | length] | add // 0' 2>/dev/null || echo 0)
  SIZE=$(cat "$W"/c/* 2>/dev/null | wc -c | tr -d ' ')
}

if [ "$PHASE" = on ]; then
  # Probe turns until one of them shows that capture is in effect for what answers. A probe is a whole turn with its own marker. The wait is bounded.
  echo "# probe turns: capture is turned on by an install that restarts the runtime; the turn is sent only when a probe shows the setting in effect"
  pdeadline=$(( $(date +%s) + READY_WAIT )); probes=0; shown=no
  while [ "$(date +%s)" -lt "$pdeadline" ]; do
    probes=$((probes+1)); turn probe
    if [ "$COMPLETE" = yes ] && [ "$(found "$UM" "$W/c")" -gt 0 ]; then shown=yes; break; fi
    echo "       probe $probes: capture not in effect yet ($([ "$COMPLETE" = yes ] && echo "trace complete, no text" || echo "$WHY"))"
    sleep "$POLL"
  done
  check "capture is in effect for the runtime (probe turns sent: $probes)" "$shown" yes
  [ "$shown" = yes ] || echo "       the last probe: $([ "$COMPLETE" = yes ] && echo "the trace was complete and held no text" || echo "$WHY")"
  [ "$shown" = yes ] || { echo; echo "trace-content-live[$PHASE]: passed=$PASS failed=$FAIL"; exit 1; }
fi

turn real
check "hack/ask.sh $AGENT answers the turn (exit 0)" "$ASK_RC" 0
check "the answer holds the second marker: the stub model's scenario ran (a scripted run)" "$ANS_HAS" 1
check "the store has at least one trace that started after the turn (zero traces fails)" "$([ "$NT" -gt 0 ] && echo yes || echo no)" yes
check "the trace of the turn is found by time, service and agent name ($AGENT), with spans (the control that the search looked at the turn just sent)" "$([ -n "$TF" ] && [ "$SP" -gt 0 ] && echo yes || echo no)" yes
# shellcheck disable=SC2086
CENSUS=$(span_names $TF | sed -E 's/ .*//' | sort | uniq -c | awk '{printf "%s x%s  ", $2, $1}')
[ -z "$TF" ] || echo "       (the trace of the turn: $CENSUS)"
check "the trace of the turn is complete before it is searched: the model call span (generate_content) and the agent span (invoke_agent) are in it and its span count is unchanged over two polls" "$COMPLETE" yes
[ "$COMPLETE" = yes ] && echo "       (the trace was complete after $WAITED s and $WPOLLS polls)" || echo "       not complete: $WHY (waited up to ${WAIT}s)"
echo "       (searched $NT traces, $SP spans, $SIZE bytes of JSON in two views)"
check "the corpus searched is not empty" "$([ "$SIZE" -gt 100 ] && echo yes || echo no)" yes

# --- the search -----------------------------------------------------------------------------------------------------------------------
report() { local needle=$1 f; for f in $(grep -rliF -- "$needle" "$W/c" 2>/dev/null | head -n 3); do locate "$needle" "$f" | sed "s/^/       found: trace=$(basename "$f" | sed 's/^v[13]\.//; s/\.json$//' | cut -c1-8) /"; done; }
UN=$(found "$UM" "$W/c"); AN=$(found "$AM" "$W/c"); RN=$(found "$ID" "$W/c")
if [ "$PHASE" = off ]; then
  # "not found" is only asserted on a complete trace, and only when the spans that could hold text are in what was searched
  if [ "$COMPLETE" = yes ]; then
    [ "$UN" = 0 ] && ok "the user marker is nowhere in the stored traces (attributes, events, process tags, resource, any key or value)" || { bad "the user marker is in the stored traces ($UN files)" "where:"; report "$UM"; }
    [ "$AN" = 0 ] && ok "the answer marker (second marker) is nowhere in the stored traces" || { bad "the answer marker (second marker) is in the stored traces ($AN files)" "where:"; report "$AM"; }
    [ "$RN" = 0 ] && ok "the random part of the markers is nowhere in the stored traces" || { bad "the random part of the markers is in the stored traces ($RN files)" "where:"; report "$ID"; }
  else
    bad "no absence is asserted: the trace is not complete, so the search cannot say that text is not there" "$WHY"
    if [ "$UN$AN$RN" != 000 ]; then echo "       and a marker is already in it:"; report "$UM"; report "$AM"; fi
  fi
else
  if [ "$COMPLETE" != yes ]; then bad "the trace is not complete, the positive control cannot be read" "$WHY"
  elif [ "$UN" -gt 0 ]; then ok "the user marker IS in the stored traces with capture on: the search can see message text (the positive control)"; report "$UM"
  else bad "the user marker is not in the stored traces although capture is on (a complete trace): the search cannot see message text" "searched $NT traces"; fi
  echo "       (the answer marker was $([ "$AN" -gt 0 ] && echo found || echo not found) with capture on: information, not a check)"
fi
echo
echo "trace-content-live[$PHASE]: passed=$PASS failed=$FAIL"
[ "$FAIL" = 0 ]
