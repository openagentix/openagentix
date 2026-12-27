#!/usr/bin/env bash
# Live check of the console's agent builder and Playground in a real browser against a real cluster (issue #1). Run it on a cluster that ./install.sh set up
# with the quick start plus hack/ci/console-builder-ci-values.yaml (stub model, no key, no token), after `pnpm install` in console/ and
# `pnpm exec playwright install --with-deps chromium`:
#   PROFILE=quickstart VALUES_FILE=hack/ci/console-builder-ci-values.yaml ./install.sh
#   CONSOLE_BUILDER_LIVE=1 hack/ci/console-builder-live.sh
# Opt-in: it does nothing without CONSOLE_BUILDER_LIVE=1. It refuses any cluster that is not a kind or k3d CI cluster (hack/ci/lib/require-ci-context.sh).
# What it does:
#   1. reads the console token from the Secret console-token (never printed, never an argument of a tool) and port-forwards the console;
#   2. controls: the console answers 401 without the token and 200 with it, so a dead port, an open console or a wrong token fails here, not as a green browser run;
#   3. runs console/e2e-live/console-builder.spec.ts in Chromium (config console/playwright.live.config.ts, no web server): seven stages, one test each, in order:
#      sign in, create an agent in the builder, a refused Playground call before the grant, an AgentAccess for the console and an answer, an edit, Pause, Resume;
#   4. reads the Playwright report: every stage must be there and passed (zero tests, a skipped stage or a missing one fails);
#   5. reads the AgentDefinition itself: Ready, and the status is for the generation (4 after create, edit, Pause and Resume).
# The grant is the product path of the guide "Let the console call an agent you built": an AgentAccess resource for the console's ServiceAccount, made by an operator
# (kubectl). The builder has no grant control: the console never writes gate rules. The agent and the AgentAccess it made are deleted when the script ends.
# Everything Playwright prints and the report it keeps go through a filter that replaces the console token. Nothing here calls a paid model. Exit 1 on a failure.
set -u
[ "${CONSOLE_BUILDER_LIVE:-0}" = 1 ] || { echo "console-builder-live: set CONSOLE_BUILDER_LIVE=1 to run this against the current cluster (it is opt-in)"; exit 0; }
HERE="$(cd "$(dirname "$0")" && pwd)"; ROOT="$(cd "$HERE/../.." && pwd)"
K=${KUBECTL:-kubectl}
# the one guard of the live CI scripts (issue #212): kind or k3d only, a CI run or the named context, never kind-openagentix by hand; it reads the kubeconfig and nothing else
. "$HERE/lib/require-ci-context.sh"
KUBECTL=${KUBECTL:-kubectl}; export KUBECTL
require_ci_context console-builder-live CONSOLE_BUILDER_CI_CONTEXT
PNPM=${PNPM:-pnpm}; CURL=${CURL:-curl}
CNS=${CONSOLE_NAMESPACE:-openagentix-system}; AGENTS_NS=${AGENTS_NAMESPACE:-kagent}
AGENT=${BUILDER_AGENT:-live-builder}; RULE="console-$AGENT"
WANT_GEN=${BUILDER_WANT_GENERATION:-4}     # create 1, edit 2, Pause 3, Resume 4
WAIT=${CONSOLE_BUILDER_WAIT:-30}           # seconds to wait for the port-forward
PORT=${CONSOLE_BUILDER_PORT:-$(python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')}
REPORT=${CONSOLE_BUILDER_REPORT:-console-builder-report.json}
STAGES=("01 sign in" "02 create" "03 before the grant" "04 grant" "05 edit" "06 pause" "07 resume")
PASS=0; FAIL=0; PF=""; TD=$(mktemp -d)
ok()  { PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "got '$2', want '$3'"; fi; }
finish() { echo; echo "console-builder-live: passed=$PASS failed=$FAIL"; [ "$FAIL" = 0 ]; exit $?; }
cleanup() {
  [ -z "$PF" ] || { kill "$PF" 2>/dev/null; wait "$PF" 2>/dev/null; }
  $K delete agentaccess "$RULE" -n "$AGENTS_NS" --ignore-not-found --wait=false >/dev/null 2>&1
  $K delete agentdefinition "$AGENT" -n "$AGENTS_NS" --ignore-not-found --wait=false >/dev/null 2>&1
  rm -rf "$TD"
}
trap cleanup EXIT
# redact: replaces the console token (read from the environment, not from an argument) in a stream
redact() { awk 'BEGIN{t=ENVIRON["CONSOLE_TOKEN"]} { if (t != "") { while ((i = index($0, t)) > 0) $0 = substr($0, 1, i-1) "[token]" substr($0, i+length(t)) } print }'; }

echo "# setup: the token, the port-forward, the controls"
CONSOLE_TOKEN=$($K get secret -n "$CNS" console-token -o jsonpath='{.data.token}' 2>/dev/null | base64 -d 2>/dev/null)
export CONSOLE_TOKEN
if [ -z "$CONSOLE_TOKEN" ]; then bad "the console token is in the Secret console-token" "empty or missing (is the console installed?)"; finish; fi
ok "the console token was read from the Secret (not printed)"
# an agent of an earlier run is gone before this one starts
$K delete agentaccess "$RULE" -n "$AGENTS_NS" --ignore-not-found >/dev/null 2>&1
$K delete agentdefinition "$AGENT" -n "$AGENTS_NS" --ignore-not-found >/dev/null 2>&1
$K port-forward -n "$CNS" svc/openagentix-console "$PORT:8080" >/dev/null 2>&1 & PF=$!
UP=""
for _ in $(seq 1 $((WAIT * 5))); do
  if $CURL -fsS -o /dev/null "http://127.0.0.1:$PORT/healthz" </dev/null 2>/dev/null; then UP=1; break; fi
  sleep 0.2
done
if [ -z "$UP" ]; then bad "the console answers /healthz through the port-forward" "no answer within ${WAIT}s"; finish; fi
ok "the console answers /healthz through the port-forward"
API="http://127.0.0.1:$PORT/api/v1/agents"
C0=$($CURL -s -o /dev/null -w '%{http_code}' "$API" </dev/null 2>/dev/null || echo 000)
C1=$(printf 'header = "Authorization: Bearer %s"\n' "$CONSOLE_TOKEN" | $CURL -s -K - -o /dev/null -w '%{http_code}' "$API" 2>/dev/null || echo 000)
check "control: the agent list without the token is 401" "$C0" 401
check "control: the agent list with the token from the Secret is 200" "$C1" 200
if [ "$FAIL" != 0 ]; then echo "  the controls failed: the browser run is not started"; finish; fi

echo "# the browser run (Chromium, the console on 127.0.0.1:$PORT)"
RAW="$TD/report.raw.json"
set -o pipefail
( cd "$ROOT" && CONSOLE_URL="http://127.0.0.1:$PORT" BUILDER_AGENT="$AGENT" BUILDER_NAMESPACE="$AGENTS_NS" CONSOLE_NAMESPACE="$CNS" KUBECTL="$K" \
    PLAYWRIGHT_JSON_OUTPUT_NAME="$RAW" $PNPM --dir console exec playwright test -c playwright.live.config.ts ) 2>&1 | redact
PW=${PIPESTATUS[0]}
set +o pipefail
check "Playwright exits 0" "$PW" 0
if [ -s "$RAW" ]; then redact < "$RAW" > "$REPORT"; else rm -f "$REPORT"; fi

echo "# the report: every stage is there, and passed"
if [ ! -s "$REPORT" ] || ! jq -e . "$REPORT" >/dev/null 2>&1; then
  bad "Playwright left a readable report" "no report at $REPORT"
else
  jq -c '[.. | objects | select(has("specs")) | .specs[]] | map({title, ok, status: ([.tests[]?.results[]?.status] | last // "none")})' "$REPORT" > "$TD/specs.json"
  check "the report holds exactly ${#STAGES[@]} tests" "$(jq 'length' "$TD/specs.json")" "${#STAGES[@]}"
  for s in "${STAGES[@]}"; do
    got=$(jq -r --arg s "$s" '[.[] | select(.title | startswith($s))] | if length == 1 then (.[0] | if .ok and .status == "passed" then "passed" else "status=" + .status + " ok=" + (.ok | tostring) end) else "found " + (length | tostring) + " tests" end' "$TD/specs.json")
    if [ "$got" = passed ]; then ok "stage $s passed"; else bad "stage $s passed" "$got"; fi
  done
fi

echo "# the AgentDefinition itself, after the run"
AD=$($K get agentdefinition "$AGENT" -n "$AGENTS_NS" -o json 2>/dev/null)
cond() { jq -r --arg t "$1" '[.status.conditions[]? | select(.type == $t) | .status] | first // "none"' <<<"$AD" 2>/dev/null || echo error; }
check "the agent is Ready" "$(cond Ready)" True
check "the agent is Accepted" "$(cond Accepted)" True
check "the generation is $WANT_GEN (create, edit, Pause, Resume)" "$(jq -r '.metadata.generation' <<<"$AD" 2>/dev/null || echo error)" "$WANT_GEN"
check "the status is for the current generation" "$(jq -r '.status.observedGeneration == .metadata.generation' <<<"$AD" 2>/dev/null || echo error)" true
finish
