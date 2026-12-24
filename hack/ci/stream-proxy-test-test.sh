#!/usr/bin/env bash
# Offline tests for hack/ci/lib/sse-analyze.sh (the parsing and the verdicts of hack/ci/stream-proxy-test.sh) with recorded, timestamped stream text, and a check that
# the live script refuses a context that is not a throwaway cluster. No cluster is used.
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
# shellcheck source=hack/ci/lib/sse-analyze.sh
. hack/ci/lib/sse-analyze.sh

# A good slow turn through a proxy: started at once, a heartbeat every 15 s, the tool at 25.4 s, final at 51.2 s.
cat > "$D/good.txt" <<'EOS'
100.00 #start
100.10 : hb
100.10
100.30 event: started
100.30 data: {"traceId":"t1"}
100.30
100.60 event: model
100.60 data: {"n":1}
100.60
115.10 : hb
115.10
125.40 event: tool
125.40 data: {"n":1,"name":"query_vulnerability","phase":"called"}
125.40
125.90 event: tool
125.90 data: {"n":1,"name":"query_vulnerability","phase":"done","outcome":"ok"}
125.90
130.10 : hb
130.10
145.10 : hb
145.10
151.20 event: final
151.20 data: {"state":"completed","text":"done"}
151.20
151.21 #exit 0
151.22 #end 200 text/event-stream
EOS
A=$(sse_analyze "$D/good.txt")
t "analysis of a good turn" "$A" "started=0.3 tool=25.4 final=51.2 hb=4 hb_late=3 last=final errcode=- events=5 exit=0 http=200 ctype=text/event-stream end=51.2 jsoncode=-"
t "a good turn has no failed check" "$(sse_verdict_through_proxy "$A" 35)" ""
t "a good turn ends in a defined way: final" "$(sse_end_state "$A")" "ok final"

# Buffered by a proxy: nothing arrives until the end, then everything at once.
cat > "$D/buffered.txt" <<'EOS'
100.00 #start
151.20 : hb
151.20 event: started
151.20 event: tool
151.20 event: tool
151.20 event: final
151.21 #exit 0
151.22 #end 200 text/event-stream
EOS
B=$(sse_analyze "$D/buffered.txt")
V=$(sse_verdict_through_proxy "$B" 35)
t "a buffered stream: started is late" "$(printf '%s\n' "$V" | /usr/bin/grep -c 'started arrived at 51.2 s')" 1
t "a buffered stream: the tool event is not 10 s before final" "$(printf '%s\n' "$V" | /usr/bin/grep -c 'held back')" 1

# Cut by an idle timeout of the proxy: curl exit 18 (partial transfer), no final.
cat > "$D/cut.txt" <<'EOS'
100.00 #start
100.10 : hb
100.30 event: started
100.60 event: model
160.00 #exit 18
160.01 #end 200 text/event-stream
EOS
C=$(sse_analyze "$D/cut.txt")
t "a cut stream is not through the proxy" "$(sse_verdict_through_proxy "$C" 35 | /usr/bin/grep -c 'does not end with final (last event: model)')" 1
t "a cut stream is a bad end state" "$(sse_end_state "$C")" "BAD curl exit code 18 (last event model)"

# Open streams during a rollout.
cat > "$D/shutdown.txt" <<'EOS'
100.00 #start
100.10 : hb
100.30 event: started
100.60 event: model
108.00 event: error
108.00 data: {"code":"server_shutdown","message":"The console is restarting."}
108.01 #exit 0
108.02 #end 200 text/event-stream
EOS
t "an error event server_shutdown is a defined end" "$(sse_end_state "$(sse_analyze "$D/shutdown.txt")")" "ok server_shutdown"
cat > "$D/othererr.txt" <<'EOS'
100.00 #start
100.30 event: started
101.00 event: error
101.00 data: {"code":"timeout","message":"x"}
101.01 #exit 0
101.02 #end 200 text/event-stream
EOS
t "another error code is not a defined end" "$(sse_end_state "$(sse_analyze "$D/othererr.txt")")" "BAD error event with code timeout, not server_shutdown"
cat > "$D/noevent.txt" <<'EOS'
100.00 #start
105.00 #exit 56
105.01 #end 200 text/event-stream
EOS
t "a transport error with no event is a bad end" "$(sse_end_state "$(sse_analyze "$D/noevent.txt")")" "BAD curl exit code 56 (no event)"
cat > "$D/clean-no-event.txt" <<'EOS'
100.00 #start
100.30 event: started
105.00 #exit 0
105.01 #end 200 text/event-stream
EOS
t "a clean close with no final and no error is a bad end" "$(sse_end_state "$(sse_analyze "$D/clean-no-event.txt")")" "BAD the stream ended after the event started, with no final and no error"
cat > "$D/hang.txt" <<'EOS'
100.00 #start
100.30 event: started
200.00 #exit 28
200.01 #end 200 text/event-stream
EOS
t "a hang that hit the time limit is a bad end" "$(sse_end_state "$(sse_analyze "$D/hang.txt")")" "BAD curl exit code 28 (last event started)"
cat > "$D/503.txt" <<'EOS'
100.00 #start
100.05 {"error":{"code":"shutting_down","message":"The console is restarting."}}
100.06 #exit 0
100.07 #end 503 application/json
EOS
t "a 503 for an open stream is a bad end" "$(sse_end_state "$(sse_analyze "$D/503.txt")")" "BAD HTTP status 503 (no stream)"
t "the JSON code of a 503 is read" "$(sse_get "$(sse_analyze "$D/503.txt")" jsoncode)" "shutting_down"
t "a 503 shutting_down for a new turn is a defined end that asks for a retry" "$(sse_end_state_new "$(sse_analyze "$D/503.txt")")" "ok retry (503 shutting_down)"
cat > "$D/503other.txt" <<'EOS'
100.00 #start
100.05 {"error":{"code":"busy","message":"x"}}
100.06 #exit 0
100.07 #end 429 application/json
EOS
t "a 429 for a new turn is a bad end" "$(sse_end_state_new "$(sse_analyze "$D/503other.txt")")" "BAD HTTP status 429 (no stream)"
t "a new turn cut with server_shutdown is a defined end" "$(sse_end_state_new "$(sse_analyze "$D/shutdown.txt")")" "ok server_shutdown"
t "a new turn that ends with final is a defined end" "$(sse_end_state_new "$A")" "ok final"
t "a new turn with a transport error is a bad end" "$(sse_end_state_new "$(sse_analyze "$D/noevent.txt")")" "BAD curl exit code 56 (no event)"
t "a JSON answer is not a stream through the proxy" "$(sse_verdict_through_proxy "$(sse_analyze "$D/503.txt")" 35 | /usr/bin/grep -c 'content type is application/json')" 1

# A turn that is too short proves nothing.
sed -e 's/^151\.20 /110.20 /' -e 's/^151\.21 /110.21 /' -e 's/^151\.22 /110.22 /' -e 's/^125\./105./' "$D/good.txt" > "$D/short.txt"
t "a short turn is refused as proof" "$(sse_verdict_through_proxy "$(sse_analyze "$D/short.txt")" 35 | /usr/bin/grep -c 'the turn was shorter than 35 s')" 1

# The timing checks of the drain (issue #336): a turn is judged against the SIGTERM time of its own pod. Times are epoch seconds.
# SIGTERM at 1000, drain 70: the end of the drain is 1070.
t "a long turn cut at the end of the drain is in the window" "$(drain_in_window 1071 1000 70 5 15 && echo yes || echo no)" yes
t "a long turn cut 20 s before the end of the drain is not in the window (no drain)" "$(drain_in_window 1050 1000 70 5 15 && echo yes || echo no)" no
t "a long turn that ran 40 s over the end of the drain is not in the window" "$(drain_in_window 1110 1000 70 5 15 && echo yes || echo no)" no
t "the edges of the window count (65 and 85)" "$(drain_in_window 1065 1000 70 5 15 && drain_in_window 1085 1000 70 5 15 && echo yes || echo no)" yes
t "a medium turn that ended 20 s after the SIGTERM ran past it" "$(ran_past_sigterm 1020 1000 2 && echo yes || echo no)" yes
t "a medium turn that ended before the SIGTERM proves nothing" "$(ran_past_sigterm 995 1000 2 && echo yes || echo no)" no
t "a medium turn that ended 1 s after the SIGTERM is not counted (slack 2 s)" "$(ran_past_sigterm 1001 1000 2 && echo yes || echo no)" no

# New turns started during a rollout (the strict check of part B). Old pods deleted at 1010 and 1012, preStop 5, drain 70: the SIGTERMs are 1015 and 1017, the drain ends at 1085 and 1087.
v(){ new_turn_verdict "$@"; }
t "a new turn that reached final is fine" "$(v 'ok final' 1000 1050 1010 1012 5 70)" ""
t "a turn started before the deletion and cut at the end of the drain is fine (the run of 2026-12-24: new-3 cut at 79 s)" "$(v 'ok server_shutdown' 1002 1086 1010 1012 5 70)" ""
t "a turn cut at the end of the drain of the other pod is fine" "$(v 'ok server_shutdown' 1011 1088 1010 1012 5 70)" ""
t "a turn started after the last old pod was deleted and cut is a failure" "$(v 'ok server_shutdown' 1013 1086 1010 1012 5 70 | /usr/bin/grep -c 'a pod took a turn after its deletion')" 1
t "a turn cut long before the end of any drain is a failure" "$(v 'ok server_shutdown' 1002 1040 1010 1012 5 70 | /usr/bin/grep -c 'not within the end of the drain')" 1
t "a turn cut long after the end of the drain is a failure" "$(v 'ok server_shutdown' 1002 1150 1010 1012 5 70 | /usr/bin/grep -c 'not within the end of the drain')" 1
t "a 503 shutting_down after a pod was deleted is fine (nothing ran)" "$(v 'ok retry (503 shutting_down)' 1011 1011 1010 1012 5 70)" ""
t "a 503 shutting_down before any pod was deleted is a failure" "$(v 'ok retry (503 shutting_down)' 1005 1005 1010 1012 5 70 | /usr/bin/grep -c 'before any old pod was deleted')" 1
t "a bad end state is a failure" "$(v 'BAD curl exit code 56 (no event)' 1002 1086 1010 1012 5 70 | /usr/bin/grep -c 'end state: BAD')" 1

# The live script refuses a context that is not a throwaway cluster, before it calls anything else.
mkdir -p "$D/bin"
cat > "$D/bin/kubectl" <<EOS
#!/usr/bin/env bash
echo "\$*" >> "$D/calls"
case "\$*" in "config current-context") echo gke_prod_cluster;; esac
EOS
chmod +x "$D/bin/kubectl"
out=$(env -u GITHUB_ACTIONS KUBECTL="$D/bin/kubectl" bash hack/ci/stream-proxy-test.sh 2>&1); rc=$?
t "the live script refuses a cloud context (exit 2)" "$rc" 2
t "the live script says nothing was changed" "$(printf '%s\n' "$out" | /usr/bin/grep -c 'Nothing was changed')" 1
t "the live script made no call but reading the context" "$(cat "$D/calls")" "config current-context"
out=$(env -u GITHUB_ACTIONS KUBECTL="$D/bin/kubectl" STREAM_CI_CONTEXT=kind-openagentix bash hack/ci/stream-proxy-test.sh 2>&1); rc=$?
t "the live script refuses kind-openagentix whatever the variable says (exit 2)" "$rc" 2

# Every Ingress host is waited for before it is used (the second host of a run answered 404 while the controller had not loaded its Ingress yet).
# shellcheck source=hack/ci/lib/wait-hosts.sh
. hack/ci/lib/wait-hosts.sh
: > "$D/probes"
probe_fake() { echo "$1" >> "$D/probes"; n=$(/usr/bin/grep -c "^$1\$" "$D/probes"); if [ "$1" = held.test ] && [ "$n" -lt 4 ]; then echo 404; else echo 200; fi; }
wait_hosts_answer probe_fake 10 0 plain.test held.test; rc=$?
t "wait_hosts_answer waits for the slow host until it answers" "$rc" 0
t "the first host was asked once, the second until it stopped answering 404" "$(tr '\n' ' ' < "$D/probes")" "plain.test held.test held.test held.test held.test "
: > "$D/probes"
probe_never() { echo "$1" >> "$D/probes"; echo 404; }
wait_hosts_answer probe_never 3 0 plain.test; rc=$?
t "wait_hosts_answer gives up after the tries and says so (exit 1)" "$rc" 1
t "...after exactly the tries it was given" "$(/usr/bin/grep -c . "$D/probes")" 3
probe_dead() { echo 000; }
wait_hosts_answer probe_dead 2 0 plain.test; t "a host that does not answer at all (000) is not an answer" "$?" 1
t "the live script waits for each of its hosts before section A" "$(/usr/bin/grep -c 'wait_hosts_answer .*"\$HOST_PLAIN" "\$HOST_HELD"' hack/ci/stream-proxy-test.sh)" 1

[ "$F" = 0 ] && echo "stream-proxy-test-test: all checks passed" || echo "stream-proxy-test-test: FAILED"
exit "$F"
