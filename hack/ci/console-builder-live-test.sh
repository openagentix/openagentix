#!/usr/bin/env bash
# Offline test of hack/ci/console-builder-live.sh: fake kubectl, curl and pnpm play the cluster, the console and Playwright. Modes of the fake (FAKE_MODE):
#   good        the console answers 401 without the token and 200 with it, Playwright reports every stage passed, the AgentDefinition ends Ready at generation 4
#   stagefail   Playwright reports one stage failed: the script must FAIL
#   skipped     Playwright reports the last stage skipped (an earlier stage broke the serial run): the script must FAIL
#   missing     Playwright reports only six of the seven stages: the script must FAIL
#   zero        Playwright runs no test at all (an empty page, a wrong config): the script must FAIL
#   nojson      Playwright leaves no report file: the script must FAIL
#   pwexit      Playwright exits 1 but its report says every stage passed: the script must FAIL
#   noauth      the console answers 401 even with the token (a wrong token read from the Secret): the script must FAIL before Playwright runs
#   openapi     the console answers 200 without a token (no login): the script must FAIL before Playwright runs
#   unreach     the console cannot be reached at all (connect failure): the script must FAIL before Playwright runs
#   notoken     the Secret console-token is empty: the script must FAIL before Playwright runs
#   stuckgen    Playwright passes but the AgentDefinition is at generation 4 with status for generation 3: the script must FAIL
#   notready    Playwright passes but the AgentDefinition is not Ready at the end: the script must FAIL
#   shortgen    Playwright passes but the AgentDefinition is still at generation 1 (the edit, Pause and Resume never reached it): the script must FAIL
#   leak        Playwright prints the console token in its output and in its report: the script must hide it in everything it prints and keeps
# Also: outside a kind or k3d context the script exits 2 and calls nothing but a read of the context; without CONSOLE_BUILDER_LIVE=1 it does nothing.
# Usage: hack/ci/console-builder-live-test.sh (exit 1 on a failure). Needs bash, jq.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"; PASS=0; FAIL=0
ok(){ PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad(){ FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT; mkdir -p "$D/bin"
SECRET_TOKEN="fake-console-token-0123456789abcdefABCDEF"
cat > "$D/bin/kubectl" <<'EOS'
#!/usr/bin/env bash
echo "kubectl $*" >> "$FAKE_CALLS"
case "$*" in
  "config current-context") echo "${FAKE_CTX:-kind-fake}"; exit 0 ;;
  port-forward*) exec sleep 60 ;;
  *"get secret"*console-token*) [ "$FAKE_MODE" = notoken ] || printf '%s' "$FAKE_TOKEN" | base64 | tr -d '\n'; exit 0 ;;
  *"get agentdefinition"*)
    gen=4; obs=4; ready=True
    case "$FAKE_MODE" in stuckgen) obs=3 ;; notready) ready=False ;; shortgen) gen=1; obs=1 ;; esac
    jq -nc --argjson g "$gen" --argjson o "$obs" --arg r "$ready" '{metadata:{generation:$g},spec:{},status:{observedGeneration:$o,conditions:[{type:"Accepted",status:"True"},{type:"Ready",status:$r}]}}'
    exit 0 ;;
esac
exit 0
EOS
cat > "$D/bin/curl" <<'EOS'
#!/usr/bin/env bash
# fake console: /healthz ok; /api/v1/agents 401 without the token and 200 with it
echo "curl $*" >> "$FAKE_CALLS"
[ "$FAKE_MODE" != unreach ] || { for a in "$@"; do [ "$a" != -w ] || { printf '000'; exit 7; }; done; exit 7; }
cfg=$(cat 2>/dev/null </dev/stdin || true)
code=401
case "$cfg" in *"Bearer $FAKE_TOKEN"*) code=200 ;; esac
[ "$FAKE_MODE" != noauth ] || code=401
[ "$FAKE_MODE" != openapi ] || code=200
for a in "$@"; do case "$a" in http*healthz) exit 0 ;; esac; done
printf '%s' "$code"
exit 0
EOS
cat > "$D/bin/pnpm" <<'EOS'
#!/usr/bin/env bash
# fake Playwright: writes the JSON report to PLAYWRIGHT_JSON_OUTPUT_NAME
echo "pnpm $*" >> "$FAKE_CALLS"
[ -n "${CONSOLE_URL:-}" ] && [ -n "${CONSOLE_TOKEN:-}" ] || { echo "pnpm: no CONSOLE_URL or CONSOLE_TOKEN in the environment" >&2; exit 3; }
[ "$FAKE_MODE" != leak ] || echo "call log: fill(\"$CONSOLE_TOKEN\")"
stages='01 sign in|02 create|03 before the grant|04 grant|05 edit|06 pause|07 resume'
n=7; fstage=""; skipstage=""
case "$FAKE_MODE" in stagefail) fstage="04 grant" ;; skipped) skipstage="07 resume" ;; missing) n=6 ;; zero) n=0 ;; esac
out=${PLAYWRIGHT_JSON_OUTPUT_NAME:-}
if [ "$FAKE_MODE" != nojson ] && [ -n "$out" ]; then
  i=0; specs="[]"
  IFS='|' read -ra S <<< "$stages"
  for s in "${S[@]}"; do
    i=$((i+1)); [ "$i" -le "$n" ] || break
    st=expected; okv=true; res=passed
    [ "$s" != "$fstage" ] || { st=unexpected; okv=false; res=failed; }
    [ "$s" != "$skipstage" ] || { st=skipped; okv=true; res=skipped; }
    err=""; [ "$FAKE_MODE" != leak ] || err="fill(\"$CONSOLE_TOKEN\")"
    specs=$(jq -c --arg t "$s" --arg st "$st" --argjson ok "$okv" --arg res "$res" --arg err "$err" '. + [{title:$t,ok:$ok,tests:[{status:$st,results:[{status:$res,error:{message:$err}}]}]}]' <<<"$specs")
  done
  jq -nc --argjson specs "$specs" '{suites:[{title:"console-builder.spec.ts",specs:[],suites:[{title:"agent builder on a cluster",specs:$specs}]}]}' > "$out"
fi
for s in 01 02 03 04 05 06 07; do [ "$FAKE_MODE" = zero ] || echo "  ok  $s stage"; done
[ "$FAKE_MODE" != pwexit ] || exit 1
[ "$FAKE_MODE" != stagefail ] || exit 1
exit 0
EOS
chmod +x "$D/bin/"*
SCRIPT="$HERE/console-builder-live.sh"
# the stage titles the script waits for are the first words of each title in its own list; the fake uses the same first words
run() { # run <mode> [ctx] [live]: the script with the fakes; output in $D/out, calls in $D/calls
  local mode=$1 ctx=${2:-kind-fake} live=${3:-1}
  : > "$D/calls"; rm -f "$D"/report.json
  ( cd "$D" && env -u GITHUB_ACTIONS CONSOLE_BUILDER_LIVE="$live" CONSOLE_BUILDER_CI_CONTEXT="$ctx" FAKE_CTX="$ctx" FAKE_MODE="$mode" FAKE_TOKEN="$SECRET_TOKEN" FAKE_CALLS="$D/calls" \
      KUBECTL="$D/bin/kubectl" PNPM="$D/bin/pnpm" CURL="$D/bin/curl" PATH="$D/bin:$PATH" CONSOLE_BUILDER_REPORT="$D/report.json" CONSOLE_BUILDER_PORT=18999 CONSOLE_BUILDER_WAIT=2 \
      bash "$SCRIPT" > "$D/out" 2>&1 < /dev/null ); echo $? > "$D/rc"
}
rc() { cat "$D/rc"; }

if [ ! -f "$SCRIPT" ]; then bad "the script hack/ci/console-builder-live.sh exists" "missing"; echo; echo "console-builder-live-test: passed=$PASS failed=$FAIL"; exit 1; fi

echo "# the good run"
run good
[ "$(rc)" = 0 ] && ok "good: exit 0" || bad "good: exit 0" "exit $(rc): $(tail -5 "$D/out")"
grep -q 'passed=17 failed=0' "$D/out" && ok "good: prints passed=17 failed=0 (3 setup, 2 controls, 7 stages, 5 cluster checks)" || bad "good: prints passed=17 failed=0" "$(tail -5 "$D/out")"
grep -qF "$SECRET_TOKEN" "$D/out" && bad "good: the token is not in the output" "found" || ok "good: the token is not in the output"
grep -qF "$SECRET_TOKEN" "$D/calls" && bad "good: the token is not in any argument of any tool" "found in: $(grep -F "$SECRET_TOKEN" "$D/calls" | head -2)" || ok "good: the token is not in any argument of any tool"
grep -q '^pnpm .*playwright test' "$D/calls" && ok "good: runs playwright test" || bad "good: runs playwright test" "$(grep pnpm "$D/calls")"
grep -q -- '-c playwright.live.config.ts\|--config[ =]playwright.live.config.ts' "$D/calls" && ok "good: uses the live config, not the demo-mode one" || bad "good: uses the live config" "$(grep pnpm "$D/calls")"
grep -q 'kubectl delete agentdefinition' "$D/calls" && ok "good: removes the agent it made when it ends" || bad "good: removes the agent it made when it ends" "no delete call"
grep -q 'kubectl delete agentaccess' "$D/calls" && ok "good: removes the AgentAccess it made when it ends" || bad "good: removes the AgentAccess it made when it ends" "no delete call"

echo "# every way to a wrong pass must fail"
for m in stagefail skipped missing zero nojson pwexit noauth openapi unreach notoken stuckgen notready shortgen; do
  run "$m"
  [ "$(rc)" = 1 ] && ok "$m: exit 1" || bad "$m: exit 1" "exit $(rc): $(tail -4 "$D/out")"
  grep -q 'passed=[0-9]* failed=0' "$D/out" && bad "$m: does not print a clean pass line" "$(grep 'passed=' "$D/out")" || ok "$m: does not print a clean pass line"
done
for m in noauth openapi unreach notoken; do
  run "$m"; grep -q '^pnpm ' "$D/calls" && bad "$m: Playwright is not started on a console that failed the control" "pnpm was called" || ok "$m: Playwright is not started on a console that failed the control"
done

echo "# the token is hidden in everything Playwright prints and in the report that is kept"
run leak
grep -qF "$SECRET_TOKEN" "$D/out" && bad "leak: the token is not in the output" "found" || ok "leak: the token is not in the output"
[ -f "$D/report.json" ] && { grep -qF "$SECRET_TOKEN" "$D/report.json" && bad "leak: the token is not in the kept report" "found" || ok "leak: the token is not in the kept report"; } || bad "leak: the report is kept" "no file"

echo "# the guard"
for ctx in kind-openagentix prod gke_x_y_z; do
  run good "$ctx"
  [ "$(rc)" = 2 ] && ok "context $ctx: exit 2" || bad "context $ctx: exit 2" "exit $(rc)"
  [ -z "$(grep -v '^kubectl config current-context$' "$D/calls")" ] && ok "context $ctx: nothing but a read of the context was called" || bad "context $ctx: nothing but a read of the context was called" "$(grep -v '^kubectl config current-context$' "$D/calls" | head -3)"
done
run good kind-fake 0
[ "$(rc)" = 0 ] && [ ! -s "$D/calls" ] && ok "without CONSOLE_BUILDER_LIVE=1 it does nothing and calls nothing" || bad "without CONSOLE_BUILDER_LIVE=1 it does nothing and calls nothing" "exit $(rc), calls: $(head -2 "$D/calls")"

echo
echo "console-builder-live-test: passed=$PASS failed=$FAIL"
[ "$FAIL" = 0 ]
