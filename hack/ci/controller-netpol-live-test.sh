#!/usr/bin/env bash
# Offline test of hack/ci/controller-netpol-live.sh: a fake kubectl, curl and ask.sh play a cluster. Modes of the fake:
#   good       enforcing cluster: the named source reaches 8083 only; the other namespace reaches the API only
#   dnsbroken  the other namespace cannot resolve names, so every probe there fails: the refusals would look like a pass, the script must FAIL
#   noapi      the other namespace resolves but reaches nothing (not even the API): the positive control fails, the script must FAIL
#   open       the policy does not enforce: the other namespace reaches 8083: the script must FAIL
# Usage: hack/ci/controller-netpol-live-test.sh (exit 1 on a failure). Needs bash, jq, python3.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"; PASS=0; FAIL=0
ok(){ PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad(){ FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT; mkdir -p "$D/bin"
cat > "$D/bin/kubectl" <<'EOS'
#!/usr/bin/env bash
a="$*"
case "$a" in
  "config current-context") echo kind-fake ;;
  "get networkpolicy openagentix-kagent-controller"*) echo '{"spec":{"ingress":[{"from":[{"podSelector":{"matchLabels":{"app.kubernetes.io/component":"ui","app.kubernetes.io/name":"kagent"}}}],"ports":[{"port":8083,"protocol":"TCP"}]}]}}' ;;
  port-forward*) exec sleep 30 ;;
  apply*) cat >/dev/null ;;
  exec*)
    ns=$3; pod=$4
    case "$a" in
      *nslookup*) [ "$FAKE_MODE" = dnsbroken ] && [ "$ns" = default ] && exit 1; echo "Address: 10.0.0.5"; exit 0 ;;
      *kubernetes.default*) [ "$FAKE_MODE" = noapi ] && [ "$ns" = default ] && exit 1; [ "$FAKE_MODE" = dnsbroken ] && [ "$ns" = default ] && exit 1; exit 0 ;;
      *" 8083"*) if [ "$ns" = kagent ]; then exit 0; fi; [ "$FAKE_MODE" = open ] && exit 0; exit 1 ;;
      *" 8444"*) exit 1 ;;
    esac ;;
esac
exit 0
EOS
cat > "$D/bin/curl" <<'EOS'
#!/usr/bin/env bash
printf '404'
EOS
printf '#!/usr/bin/env bash\necho hello\n' > "$D/ask"
chmod +x "$D/bin/kubectl" "$D/bin/curl" "$D/ask"
run(){ PATH="$D/bin:$PATH" FAKE_MODE=$1 GITHUB_ACTIONS=true CONTROLLER_NETPOL_LIVE=1 KUBECTL="$D/bin/kubectl" CONTROLLER_NETPOL_ASK="$D/ask" bash "$HERE/controller-netpol-live.sh" >"$D/out.$1" 2>&1; echo $?; }
chk(){ rc=$(run "$1"); if [ "$rc" = "$2" ] && { [ -z "${4:-}" ] || grep -q -- "$4" "$D/out.$1"; }; then ok "$3"; else bad "$3" "exit $rc (want $2): $(tail -n 8 "$D/out.$1" | tr '\n' '|')"; fi; }
chk good 0 "an enforcing cluster passes, with both positive controls" "resolves the controller's name"
chk dnsbroken 1 "a DNS failure in the other namespace fails the script, not a pass" "resolves the controller's name"
chk noapi 1 "a probe that reaches nothing fails the positive control" "reaches an allowed target"
chk open 1 "a policy that does not enforce fails" "does not reach 8083"
echo; echo "passed=$PASS failed=$FAIL"; [ "$FAIL" -eq 0 ]
