#!/usr/bin/env bash
# Parsing of a recorded, timestamped server-sent-event stream, for hack/ci/stream-proxy-test.sh (ADR 0007 Amendment 3, issue #1).
# Source this file. It has no cluster calls, so hack/ci/stream-proxy-test-test.sh tests it offline with recorded text.
#
# The recording is made by the client script inside the cluster (stream.sh of stream-proxy-test.sh). One line per line of the response, each with the
# seconds since the boot of the client pod (/proc/uptime) in front, and four marker lines:
#   <t> #start                      the request is about to be sent
#   <t> #exit <curl exit code>      after curl ended (0: the response ended cleanly, 18 or 56: a transport error, 28: the time limit)
#   <t> #end <http code> <content type>
#   <t> <line of the response>      "event: <kind>", "data: <json>", ": hb" (a heartbeat comment) or an empty line
#
# sse_analyze <file> prints one line of key=value words (times in seconds after #start, "-" when it did not happen):
#   started tool final   time of the first "event: started", the first "event: tool", the first "event: final"
#   hb hb_late           heartbeat comments seen, and those that came 10 s or more after the start (not the first one, which is sent at once)
#   last                 type of the last event ("-" when none)
#   errcode              code of the last error event ("-" when none)
#   events               number of events
#   exit http ctype end  curl's exit code, the HTTP status, the content type, and the time of the end of the transfer
#   jsoncode             code of a JSON error answer (the console answers 503 shutting_down to a new turn on a pod that is draining), "-" when none
sse_analyze() {
  awk '
    function rel(t) { return sprintf("%.1f", t - start) }
    {
      t = $1; $1 = ""; sub(/^ /, ""); line = $0
      if (line == "#start") { start = t; next }
      if (line ~ /^#exit /) { split(line, a, " "); ex = a[2]; next }
      if (line ~ /^#end /) { split(line, a, " "); http = a[2]; ctype = a[3]; endt = t; next }
      if (line ~ /^: hb/) { hb++; if (t - start >= 10) hb_late++; next }
      if (line ~ /^event: /) {
        ek = substr(line, 8); cur = ek; last = ek; events++
        if (ek == "started" && st == "") st = t
        if (ek == "tool" && tl == "") tl = t
        if (ek == "final" && fi == "") fi = t
        next
      }
      if (line !~ /^(data|event): / && jc == "" && match(line, /"code":"[^"]*"/)) jc = substr(line, RSTART + 8, RLENGTH - 9)   # the code of a JSON error answer (no stream)
      if (line ~ /^data: / && cur == "error") {
        if (match(line, /"code":"[^"]*"/)) errcode = substr(line, RSTART + 8, RLENGTH - 9)
      }
    }
    END {
      printf "started=%s tool=%s final=%s hb=%d hb_late=%d last=%s errcode=%s events=%d exit=%s http=%s ctype=%s end=%s jsoncode=%s\n",
        (st == "" ? "-" : rel(st)), (tl == "" ? "-" : rel(tl)), (fi == "" ? "-" : rel(fi)), hb, hb_late,
        (last == "" ? "-" : last), (errcode == "" ? "-" : errcode), events, (ex == "" ? "-" : ex), (http == "" ? "-" : http),
        (ctype == "" ? "-" : ctype), (endt == "" ? "-" : rel(endt)), (jc == "" ? "-" : jc)
    }' "$1"
}

# sse_get "<analysis line>" <key> prints the value of a key.
sse_get() { printf '%s\n' "$1" | tr ' ' '\n' | sed -n "s/^$2=//p" | head -1; }

# num_lt <a> <b>: true when a < b, both numbers ("-" is never less than anything).
num_lt() { case "$1$2" in *-*) return 1 ;; esac; awk -v a="$1" -v b="$2" 'BEGIN{exit !(a+0 < b+0)}'; }
num_ge() { case "$1$2" in *-*) return 1 ;; esac; awk -v a="$1" -v b="$2" 'BEGIN{exit !(a+0 >= b+0)}'; }

# sse_verdict_through_proxy "<analysis line>" prints one reason per failed check (nothing when all hold). The claim A of issue #1: the stream works through an
# ingress. minturn is the shortest turn that proves the scripted delay was in effect (seconds).
sse_verdict_through_proxy() {
  local a=$1 minturn=${2:-35} v
  [ "$(sse_get "$a" http)" = 200 ] || echo "HTTP status is $(sse_get "$a" http), not 200"
  case "$(sse_get "$a" ctype)" in text/event-stream*) ;; *) echo "content type is $(sse_get "$a" ctype), not text/event-stream" ;; esac
  v=$(sse_get "$a" started); num_lt "$v" 5 || echo "started arrived at $v s, not within 5 s"
  v=$(sse_get "$a" hb_late); [ "${v:-0}" -ge 1 ] || echo "no heartbeat comment arrived 10 s or more after the start"
  local tl fn; tl=$(sse_get "$a" tool); fn=$(sse_get "$a" final)
  if [ "$tl" = - ] || [ "$fn" = - ]; then echo "tool at $tl, final at $fn: one of them did not arrive"
  elif ! awk -v t="$tl" -v f="$fn" 'BEGIN{exit !(f - t >= 10)}'; then echo "the tool event came $(awk -v t="$tl" -v f="$fn" 'BEGIN{printf "%.1f", f - t}') s before final, less than 10 s: the events were held back"; fi
  num_ge "$fn" "$minturn" || echo "final at $fn s: the turn was shorter than $minturn s, so the scripted delay was not in effect and the test proves nothing"
  [ "$(sse_get "$a" last)" = final ] || echo "the stream does not end with final (last event: $(sse_get "$a" last))"
  [ "$(sse_get "$a" exit)" = 0 ] || echo "curl exit code $(sse_get "$a" exit), not 0 (a transport error or a time limit)"
}

# sse_end_state "<analysis line>" prints "ok final", "ok server_shutdown" or "BAD <reason>". The claim B of issue #1: every open stream ends in a defined way.
sse_end_state() {
  local a=$1 last ec ex
  last=$(sse_get "$a" last); ec=$(sse_get "$a" errcode); ex=$(sse_get "$a" exit)
  if [ "$(sse_get "$a" http)" != 200 ]; then echo "BAD HTTP status $(sse_get "$a" http) (no stream)"; return; fi
  if [ "$ex" != 0 ]; then echo "BAD curl exit code $ex ($( [ "$last" = - ] && echo 'no event' || echo "last event $last"))"; return; fi
  case "$last:$ec" in
    final:*) echo "ok final" ;;
    error:server_shutdown) echo "ok server_shutdown" ;;
    error:*) echo "BAD error event with code $ec, not server_shutdown" ;;
    -:*) echo "BAD the stream ended with no event" ;;
    *) echo "BAD the stream ended after the event $last, with no final and no error" ;;
  esac
}

# sse_end_state_new "<analysis line>": the end state of a NEW turn started during a rollout. As sse_end_state, and a 503 with the code shutting_down (the pod was already
# draining, nothing was started) is also a defined end: "ok retry (503 shutting_down)". Both "ok server_shutdown" and that one ask the client to send the turn again.
sse_end_state_new() {
  local a=$1
  if [ "$(sse_get "$a" http)" = 503 ] && [ "$(sse_get "$a" jsoncode)" = shutting_down ] && [ "$(sse_get "$a" exit)" = 0 ]; then echo "ok retry (503 shutting_down)"; return; fi
  sse_end_state "$a"
}

# Timing checks of the drain (issue #336, ADR 0024 Amendment 2). A turn is judged against the SIGTERM time of the pod that holds it. All times are epoch seconds.
# drain_in_window <end> <sigterm> <drain> <before> <after>: success when the turn ended no earlier than <before> s before the end of the drain (<sigterm> plus <drain>)
# and no later than <after> s after it. A long turn that was cut at the end of the drain is in the window; one cut at the SIGTERM (no drain) or left to run on is not.
drain_in_window() { awk -v e="$1" -v s="$2" -v d="$3" -v lo="$4" -v hi="$5" 'BEGIN{exit !(e + 0 >= s + d - lo && e + 0 <= s + d + hi)}'; }
# ran_past_sigterm <end> <sigterm> <slack>: success when the turn ended at least <slack> s after the SIGTERM, so it was open when the pod was told to stop.
ran_past_sigterm() { awk -v e="$1" -v s="$2" -v k="$3" 'BEGIN{exit !(e + 0 >= s + k)}'; }

# new_turn_verdict <end state> <start> <end> <first deletion> <last deletion> <preStop> <drain>
# Judges a new turn that was started during a rollout, against the deletion times of the old pods (epoch seconds). Prints nothing when the turn is as the drain says, and the reason when it is not.
#  - "ok final": fine.
#  - 503 shutting_down: a pod that already drains refused the turn and nothing ran; fine only if some pod had been deleted by then (start >= first deletion).
#  - cut with server_shutdown: a turn that a pod accepted before its deletion (start <= last deletion) and that outlived the drain. The cut must come at the end of the drain
#    of an old pod (SIGTERM = deletion + preStop, plus the drain; from 5 s before to 15 s after). A turn that started after every old pod was deleted is never cut by design: a failure.
new_turn_verdict() {
  local st=$1 s=$2 e=$3 dmin=$4 dmax=$5 pre=$6 drain=$7
  case "$st" in
    "ok final") ;;
    "ok retry"*) awk -v s="$s" -v d="$dmin" 'BEGIN{exit !(s + 0 >= d + 0)}' || echo "refused with 503 shutting_down at $s, before any old pod was deleted ($dmin)" ;;
    "ok server_shutdown")
      awk -v s="$s" -v d="$dmax" 'BEGIN{exit !(s + 0 <= d + 0)}' || { echo "cut at $e but started at $s, after the deletion of the last old pod ($dmax): a pod took a turn after its deletion"; return; }
      awk -v e="$e" -v a="$dmin" -v b="$dmax" -v p="$pre" -v d="$drain" 'BEGIN{exit !(e + 0 >= a + p + d - 5 && e + 0 <= b + p + d + 15)}' || echo "cut at $e, not within the end of the drain of an old pod (deleted $dmin to $dmax, preStop $pre, drain $drain)" ;;
    *) echo "end state: $st" ;;
  esac
}
