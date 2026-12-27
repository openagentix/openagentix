#!/usr/bin/env bash
# Offline test of hack/ci/trace-content-live.sh (issue #419): a fake kubectl, a fake ask.sh and a fake Jaeger (a fake curl) play the cluster. The script must FAIL on every
# fake trace store that hides or leaks text, and pass on an honest one. Modes of the fake store:
#   phase off (content capture off):
#     clean        no marker anywhere                                              pass
#     event        the user marker in a span event (log) and an OTLP event          FAIL
#     attrkey      the marker inside an unknown attribute KEY                       FAIL
#     proctag      the marker in a process tag (and the OTLP resource)              FAIL
#     v3only       the marker only in the OTLP view (a resource attribute)          FAIL
#     tagvalue     the marker in a plain span attribute value                       FAIL
#     answerevent  the SECOND marker (the scripted answer) in a span event          FAIL
#     suffix       only the random part of the marker, in an attribute value        FAIL
#     none         the store holds no trace of the turn                              FAIL
#     wrongagent   a trace in the window, but not of the agent asked                FAIL
#     stale        the only trace is older than the turn                            FAIL
#     nospans      the trace has no span                                            FAIL
#     noanswer     the stub's scenario is not installed (the answer has no marker)  FAIL
#     capturewrong the cluster says content capture is ON in the off phase          FAIL
#     nofilter     the collector config has no content filter in the off phase      FAIL
#     down         the store does not answer                                        FAIL
#     lateclean    (off, clean) the model call span arrives after a few polls       pass, after waiting
#     latemarker   the model call span arrives late and holds the marker             FAIL (the search waited for it)
#     nomodel      the model call span never arrives                                 FAIL (both phases)
#     notready     the agent is never Ready                                          FAIL
#     late         (on) the model call span arrives late and holds the marker       pass, after waiting
#     capdelay     (on) capture takes effect only from the third turn                pass, after probe turns
#     capnever     (on) capture never takes effect                                   FAIL
#   phase on (the positive control):
#     onfound      the marker is in the stored trace                                pass
#     onclean      the marker is not found though capture is on                     FAIL
#     oncapoff     the cluster says capture is OFF in the on phase                  FAIL
# Usage: hack/ci/trace-content-live-test.sh (exit 1 on a failure). Needs bash, jq.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"; PASS=0; FAIL=0
ok(){ PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad(){ FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT; mkdir -p "$D/bin"
cat > "$D/bin/kubectl" <<'EOS'
#!/usr/bin/env bash
case "$*" in
  "config current-context") echo kind-fake; exit 0 ;;
  wait*) [ "$FAKE_MODE" != notready ] || exit 1; exit 0 ;;
  *"get cm openagentix-observability"*)
    case "$FAKE_MODE" in capturewrong) echo true ;; oncapoff) echo false ;; on*|late|capdelay|capnever) echo true ;; *) echo false ;; esac; exit 0 ;;
  *"get cm jaeger-config"*)
    case "$FAKE_MODE" in
      nofilter) printf 'processors: [memory_limiter, batch]\n' ;;
      on*|late|capdelay|capnever) printf 'processors: [memory_limiter, batch]\n' ;;
      *) printf 'processors: [memory_limiter, attributes/drop-content, batch]\n  attributes/drop-content:\n    actions: []\n' ;;
    esac; exit 0 ;;
esac
exit 0
EOS
cat > "$D/ask" <<'EOS'
#!/usr/bin/env bash
m=$(printf '%s' "$2" | grep -o 'OA-MARKER-[0-9A-F]*' | head -1)
printf '%s\n' "${m#OA-MARKER-}" >> "$FAKE_DIR/ids"
case "$FAKE_MODE" in noanswer) echo "[stub model] I am a scripted stand-in." ;; *) echo "[stub model] Noted. OA-ANSWER-${m#OA-MARKER-}" ;; esac
EOS
cat > "$D/bin/curl" <<'EOS'
#!/usr/bin/env bash
# a fake Jaeger. One trace for each turn that was asked (ids file). The model call span (generate_content) holds text only when the mode says so for that turn.
url=""; for a in "$@"; do case "$a" in http*) url=$a ;; esac; done
[ "$FAKE_MODE" != down ] || exit 7
now=$(( $(date +%s) * 1000000 ))
st=$now; [ "$FAKE_MODE" != stale ] || st=1000
agent=quickstart; [ "$FAKE_MODE" != wrongagent ] || agent=other-agent
# how many times the script has listed the services = how many polls it has made
if [[ "$url" == */api/v3/services* ]]; then echo x >> "$FAKE_DIR/polls"; fi
polls=$(wc -l < "$FAKE_DIR/polls" 2>/dev/null | tr -d ' '); polls=${polls:-0}
# the model call span: never (nomodel), late (after 6 polls), else always
model=yes
case "$FAKE_MODE" in nomodel) model=no ;; late|lateclean|latemarker) [ "$polls" -ge 6 ] || model=no ;; esac
turn_doc() { # turn_doc <k> <id>: prints "<v1 json>" and "<v3 json>" on two lines
  local k=$1 id=$2 tid inj where=none
  tid=$(printf '%032x' "$k")
  case "$FAKE_MODE" in
    event|attrkey|proctag|v3only|tagvalue) inj="OA-MARKER-$id"; where=$FAKE_MODE ;;
    answerevent) inj="OA-ANSWER-$id"; where=event ;;
    suffix) inj=$id; where=tagvalue ;;
    onfound|late|latemarker) inj="OA-MARKER-$id"; where=model ;;
    capdelay) inj="OA-MARKER-$id"; [ "$k" -ge 3 ] && where=model ;;
  esac
  [ "$where" != event ] || where=event
  jq -nc --arg tid "$tid" --arg inj "${inj:-}" --arg where "$where" --arg model "$model" --arg mode "$FAKE_MODE" --arg agent "$agent" --argjson st "$st" '
    {data:[{traceID:$tid,
      spans:(if $mode=="nospans" then [] else (
        [{traceID:$tid,spanID:"s1",operationName:"a2a.request",startTime:$st,duration:5,processID:"p1",
          tags:([{key:"gen_ai.agent.name",type:"string",value:$agent},{key:"gen_ai.usage.input_tokens",type:"int64",value:12}]
                + (if ($where=="tagvalue") then [{key:"x.note",type:"string",value:$inj}] else [] end)
                + (if $where=="attrkey" then [{key:("x."+$inj),type:"string",value:"1"}] else [] end)),
          logs:(if $where=="event" then [{timestamp:$st,fields:[{key:"event",type:"string",value:"gen_ai.content"},{key:"body",type:"string",value:$inj}]}] else [] end)},
         {traceID:$tid,spanID:"s2",operationName:"invoke_agent quickstart",startTime:$st,duration:4,processID:"p1",tags:[],logs:[]}]
        + (if $model=="yes" then [{traceID:$tid,spanID:"s3",operationName:"generate_content quickstart-model",startTime:$st,duration:3,processID:"p1",
          tags:(if $where=="model" then [{key:"gen_ai.input.messages",type:"string",value:$inj}] else [] end),logs:[]}] else [] end)) end),
      processes:{p1:{serviceName:"quickstart",tags:([{key:"telemetry.sdk.name",type:"string",value:"opentelemetry"}]
        + (if $where=="proctag" then [{key:"host.note",type:"string",value:$inj}] else [] end))}}}]}'
  jq -nc --arg tid "$tid" --arg inj "${inj:-}" --arg where "$where" --arg model "$model" --arg mode "$FAKE_MODE" --arg agent "$agent" --argjson st "$st" '
    {resource:{attributes:([{key:"service.name",value:{stringValue:"quickstart"}}]
        + (if ($where=="proctag" or $where=="v3only") then [{key:"host.note",value:{stringValue:$inj}}] else [] end))},
     scopeSpans:[{scope:{name:"adk"},spans:(if $mode=="nospans" then [] else (
      [{traceId:$tid,spanId:"s1",name:"a2a.request",startTimeUnixNano:(($st*1000)|tostring),
        attributes:([{key:"gen_ai.agent.name",value:{stringValue:$agent}}]
          + (if ($where=="tagvalue") then [{key:"x.note",value:{stringValue:$inj}}] else [] end)
          + (if $where=="attrkey" then [{key:("x."+$inj),value:{stringValue:"1"}}] else [] end)),
        events:(if $where=="event" then [{name:"gen_ai.content",attributes:[{key:"body",value:{stringValue:$inj}}]}] else [] end)},
       {traceId:$tid,spanId:"s2",name:"invoke_agent quickstart",startTimeUnixNano:(($st*1000)|tostring),attributes:[]}]
      + (if $model=="yes" then [{traceId:$tid,spanId:"s3",name:"generate_content quickstart-model",startTimeUnixNano:(($st*1000)|tostring),
        attributes:(if $where=="model" then [{key:"gen_ai.input.messages",value:{stringValue:$inj}}] else [] end)}] else [] end)) end)}]}'
}
ids=(); [ ! -f "$FAKE_DIR/ids" ] || while read -r l; do ids+=("$l"); done < "$FAKE_DIR/ids"
case "$url" in
  */api/v3/services*) echo '{"services":["quickstart","model-gateway"]}' ;;
  */api/v3/traces*service_name=quickstart*)
    [ "$FAKE_MODE" != none ] || { echo '{}'; exit 0; }
    k=0; rs=()
    for id in ${ids[@]+"${ids[@]}"}; do k=$((k+1)); rs+=("$(turn_doc "$k" "$id" | sed -n 2p)"); done
    printf '%s\n' ${rs[@]+"${rs[@]}"} | jq -sc '{result:{resourceSpans:.}}' ;;
  */api/v3/traces*) echo '{}' ;;
  */api/traces/*)
    tid=${url##*/}; k=$((16#${tid:24})); id=${ids[$((k-1))]:-}
    turn_doc "$k" "$id" | sed -n 1p ;;
  *) echo "{}" ;;
esac
EOS
chmod +x "$D/bin/kubectl" "$D/bin/curl" "$D/ask"
run(){ # run <phase> <mode>
  rm -rf "$D/state"; mkdir -p "$D/state"
  PATH="$D/bin:$PATH" FAKE_MODE=$2 FAKE_DIR="$D/state" GITHUB_ACTIONS=true TRACE_CONTENT_LIVE=1 KUBECTL="$D/bin/kubectl" TRACE_CONTENT_ASK="$D/ask" JAEGER_URL=http://fake.invalid \
    TRACE_CONTENT_UPWAIT=2 TRACE_CONTENT_POLL=0.2 TRACE_CONTENT_WAIT=4 TRACE_CONTENT_READY_WAIT=6 bash "$HERE/trace-content-live.sh" "$1" >"$D/out.$1.$2" 2>&1; echo $?; }
chk(){ # chk <phase> <mode> <want exit> <name> [pattern in the output]
  rc=$(run "$1" "$2"); f="$D/out.$1.$2"
  if [ "$rc" = "$3" ] && { [ -z "${5:-}" ] || grep -q -- "$5" "$f"; }; then ok "$4"; else bad "$4" "exit $rc (want $3): $(tail -n 8 "$f" | tr '\n' '|')"; fi; }
chk off clean 0 "off: an honest store with the turn and no marker passes" "passed="
chk off event 1 "off: the marker inside a span event fails" "FAIL.*user marker"
chk off attrkey 1 "off: the marker inside an unknown attribute key fails" "FAIL.*user marker"
chk off proctag 1 "off: the marker in a process tag fails" "FAIL.*user marker"
chk off v3only 1 "off: the marker only in the OTLP view fails" "FAIL.*user marker"
chk off tagvalue 1 "off: the marker in a plain attribute value fails" "FAIL.*user marker"
chk off answerevent 1 "off: the answer marker in a span event fails" "FAIL.*answer marker"
chk off suffix 1 "off: only the random part of the marker fails" "FAIL.*random part"
chk off none 1 "off: no trace at all fails (it does not pass)" "FAIL.*trace of the turn"
chk off wrongagent 1 "off: a trace of another agent is not the turn" "FAIL.*trace of the turn"
chk off stale 1 "off: a trace older than the turn is not the turn" "FAIL.*trace of the turn"
chk off nospans 1 "off: a trace with no span fails" "FAIL.*trace of the turn"
chk off noanswer 1 "off: a scenario that did not answer with the second marker fails" "FAIL.*second marker"
chk off capturewrong 1 "off: a cluster with capture on is not the off phase" "FAIL.*capture"
chk off nofilter 1 "off: a collector with no content filter is not the off phase" "FAIL.*filter"
chk off down 1 "off: a store that does not answer fails" "FAIL"
chk off lateclean 0 "off: a model call span that arrives late is waited for, and the clean trace passes" "generate_content"
chk off latemarker 1 "off: text in a model call span that arrives late is found (the absence is not asserted on an incomplete trace)" "FAIL.*user marker"
chk off nomodel 1 "off: a store where the model call span never arrives fails with a clear message (absence on an incomplete trace is no proof)" "FAIL.*model call span"
chk off notready 1 "off: an agent that is not Ready fails" "FAIL.*Ready"
chk on late 0 "on: a model call span that arrives late is waited for, and the marker is found" "passed="
chk on nomodel 1 "on: a store where the model call span never arrives fails with a clear message" "model call span"
chk on capdelay 0 "on: capture that takes effect only for the third turn is waited for with probe turns, then the marker is found" "probe"
chk on capnever 1 "on: capture that never takes effect fails in bounded time and says so" "FAIL.*capture"
chk on onfound 0 "on: the marker found with capture on passes (the positive control)" "passed="
chk on onclean 1 "on: no marker with capture on fails (the search could not see text)" "FAIL.*capture is in effect"
chk on oncapoff 1 "on: a cluster with capture off is not the on phase" "FAIL.*capture"
# the output of a found marker names the place and never the text
rc=$(run off event); if ! grep -q "OA-MARKER-" "$D/out.off.event" && ! grep -q "$(head -1 "$D/state/ids")" "$D/out.off.event"; then ok "a failure prints where the marker is, and never the marker or the trace text"; else bad "no text in the output" "$(grep -n 'OA-' "$D/out.off.event" | head -3)"; fi
grep -q 'span=' "$D/out.off.event" && grep -q 'where=' "$D/out.off.event" && ok "a failure names the span and the place" || bad "a failure names the span and the place" "$(tail -n 6 "$D/out.off.event")"
# the guards
out=$(env -u GITHUB_ACTIONS -u TRACE_CONTENT_LIVE KUBECTL="$D/bin/kubectl" bash "$HERE/trace-content-live.sh" off 2>&1); rc=$?
if [ "$rc" = 0 ] && grep -q 'TRACE_CONTENT_LIVE=1' <<<"$out"; then ok "without TRACE_CONTENT_LIVE=1 it does nothing and exits 0"; else bad "without the opt-in it does nothing" "rc=$rc $out"; fi
out=$(env -u GITHUB_ACTIONS -u TRACE_CONTENT_CI_CONTEXT TRACE_CONTENT_LIVE=1 KUBECTL="$D/bin/kubectl" bash "$HERE/trace-content-live.sh" off 2>&1); rc=$?
if [ "$rc" = 2 ]; then ok "a kind context outside GitHub Actions is refused (exit 2)"; else bad "refused outside CI" "rc=$rc $out"; fi
out=$(PATH="$D/bin:$PATH" GITHUB_ACTIONS=true TRACE_CONTENT_LIVE=1 KUBECTL="$D/bin/kubectl" bash "$HERE/trace-content-live.sh" sideways 2>&1); rc=$?
if [ "$rc" = 2 ]; then ok "an unknown phase is refused (exit 2)"; else bad "unknown phase" "rc=$rc $out"; fi
if command -v shellcheck >/dev/null; then shellcheck -S warning "$HERE/trace-content-live.sh" "$HERE/trace-content-live-test.sh" && ok "shellcheck" || bad "shellcheck" ""; fi
echo; echo "passed=$PASS failed=$FAIL"; [ "$FAIL" -eq 0 ]
