#!/usr/bin/env bash
# Record one streamed A2A turn (SendStreamingMessage) through the gate and write it as a sanitised fixture.
#
#   RECORD_A2A_STREAM=1 KUBE_CONTEXT=kind-<name> hack/record-a2a-stream.sh <agent> "<message>" <out.sse>
#
# It uses the same caller and path as hack/ask.sh: a short-lived ServiceAccount token (never printed, never in an argument list, handed to
# curl through a file descriptor) and a port-forward to the gate. Options:
#   RECORD_SA        caller ServiceAccount, namespace/name (default openagentix-system/quickstart-ask, as ask.sh)
#   RECORD_USER      the X-User-Id the caller's rule accepts (default quickstart:ask)
#   RECORD_NAMESPACE the agent's namespace (default kagent)
#   RECORD_OFFSETS   a file for the arrival time of each line (seconds since the request, bytes, first 60 characters); the 60 characters
#                    can hold real text, so the file is for you and is never to be committed
#
# The raw stream is written to a private temporary directory and removed; only the output of hack/sanitise-a2a-stream.py reaches <out.sse>.
# A turn can write to the agent's tools, so the script needs two things from you: RECORD_A2A_STREAM=1 (you know it runs a real turn) and a
# context named kind-<name>. The agent and the namespace must be DNS labels (they go into a URL).
set -euo pipefail
[ $# -eq 3 ] || { echo 'usage: RECORD_A2A_STREAM=1 KUBE_CONTEXT=kind-<name> hack/record-a2a-stream.sh <agent> "<message>" <out.sse>' >&2; exit 2; }
AGENT=$1; Q=$2; OUT=$3
[ "${RECORD_A2A_STREAM:-}" = 1 ] || { echo "record-a2a-stream: this runs a real turn of the agent, which may write through its tools. Set RECORD_A2A_STREAM=1 to go on." >&2; exit 1; }
CTX=${KUBE_CONTEXT:-}
case "$CTX" in kind-*) ;; *) echo "record-a2a-stream: set KUBE_CONTEXT to a kind cluster (kind-<name>); got '${CTX:-nothing}'" >&2; exit 1 ;; esac
dns_label() { [[ $1 =~ ^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$ ]]; }
dns_label "$AGENT" || { echo "record-a2a-stream: the agent name is not a DNS label" >&2; exit 1; }
dns_label "${RECORD_NAMESPACE:-kagent}" || { echo "record-a2a-stream: RECORD_NAMESPACE is not a DNS label" >&2; exit 1; }
HERE=$(cd "$(dirname "$0")" && pwd)
K=(kubectl --context "$CTX")
NS=${RECORD_NAMESPACE:-kagent}
SA=${RECORD_SA:-openagentix-system/quickstart-ask}
USER_ID=${RECORD_USER:-quickstart:ask}
GATE_NS=${GATE_NAMESPACE:-openagentix-gateway}
OFFSETS=${RECORD_OFFSETS:-/dev/null}

TMP=$(mktemp -d); chmod 700 "$TMP"
PF=
cleanup() { if [ -n "$PF" ]; then kill "$PF" 2>/dev/null || true; wait "$PF" 2>/dev/null || true; fi; rm -rf "$TMP"; }
trap cleanup EXIT

"${K[@]}" get serviceaccount "${SA##*/}" -n "${SA%%/*}" >/dev/null
TOKEN=$("${K[@]}" create token "${SA##*/}" -n "${SA%%/*}" --audience openagentix-a2a --duration 10m)
PORT=$(python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
"${K[@]}" port-forward -n "$GATE_NS" svc/a2a-gate "$PORT:8080" >/dev/null 2>&1 &
PF=$!
for _ in $(seq 1 50); do curl -fsS -o /dev/null "http://127.0.0.1:$PORT/healthz" 2>/dev/null && break; sleep 0.2; done

BODY=$(jq -nc --arg q "$Q" --arg id "rec-$(date +%s)-$$" '{jsonrpc:"2.0",id:1,method:"SendStreamingMessage",params:{message:{messageId:$id,role:"ROLE_USER",parts:[{text:$q}]}}}')
curl -sS -N --max-time 300 -D "$TMP/headers" -X POST "http://127.0.0.1:$PORT/agents/$NS/$AGENT" \
  -K <(printf 'header = "Authorization: Bearer %s"\n' "$TOKEN") \
  -H 'Content-Type: application/json' -H 'Accept: text/event-stream' -H 'A2A-Version: 1.0' -H "X-User-Id: $USER_ID" -d "$BODY" \
  | python3 -I -u -c '
import sys, time
t0 = time.time()
with open(sys.argv[1], "wb") as raw, open(sys.argv[2], "w") as off:
    for line in sys.stdin.buffer:
        raw.write(line)
        off.write("%.3f %d %s\n" % (time.time() - t0, len(line), line[:60].decode("utf8", "replace").rstrip()))
        off.flush()
' "$TMP/raw.sse" "$OFFSETS"
unset TOKEN
head -1 "$TMP/headers" | tr -d '\r' >&2
[ -s "$TMP/raw.sse" ] || { echo "record-a2a-stream: no stream came back (see the status above)" >&2; exit 1; }
python3 -I "$HERE/sanitise-a2a-stream.py" --out "$OUT" <"$TMP/raw.sse"
echo "wrote $OUT ($(grep -c '^data:' "$OUT") data frames)" >&2
