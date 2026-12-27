#!/usr/bin/env bash
# Offline test of hack/ci/registry-spike-live.sh (issue #431): a fake kubectl, curl and helm model a small cluster, and the script must pass on the good model and FAIL
# on each model where one thing is wrong (a right it must not have, an object that stays, a changed chart gateway, a guard that lets a write through, a leaked value).
# No cluster, no network. Usage: hack/ci/registry-spike-live-test.sh   (exit 1 on any failure)
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"; PASS=0; FAIL=0
ok(){ PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad(){ FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT; mkdir -p "$D/bin"
cat > "$D/bin/kubectl" <<'EOS'
#!/usr/bin/env bash
# the fake: state in $FAKE_STATE, one behaviour switch in $FAKE_MODE
S=$FAKE_STATE; NS=mcp-tools
args=(); AS=admin
for a in "$@"; do
  case "$a" in
    --context=*) ;;
    --as=*) case "$a" in *:spike-registry-controller) AS=ctrl ;; *:tools-lookup-vmcp) AS=opsa ;; *) AS=gw ;; esac ;;
    *) args+=("$a") ;;
  esac
done
a="${args[*]}"
gw() { cat "$S/gw" 2>/dev/null; }
entry() { cat "$S/entry" 2>/dev/null; }
sec() { cat "$S/sec" 2>/dev/null; }
n=0; [ -f "$S/snaps" ] && n=$(cat "$S/snaps")
case "$a" in
  "config current-context") echo kind-fake; exit 0 ;;
  "get virtualmcpserver -n $NS -o json")
    n=$((n+1)); echo "$n" > "$S/snaps"; r=0; { [ "$FAKE_MODE" = snap-changed ] && [ "$n" -ge 2 ]; } && r=1
    jq -n --argjson r "$r" '{items:[{metadata:{name:"tools",uid:"u1",generation:1},status:{observedGeneration:1,phase:"Ready",conditions:[{type:"Ready",status:"True"}],discoveredBackends:[{name:"osv",status:"ready"}]}},{metadata:{name:"tools-lookup",uid:"u2",generation:1},status:{observedGeneration:1,phase:"Ready",conditions:[{type:"Ready",status:"True"}],discoveredBackends:[{name:"osv",status:"ready"}]}}]}'
    # the restart count rides in the pods list below
    echo "$r" > "$S/restarts"; exit 0 ;;
  "get pods -n $NS -l app=virtualmcpserver -o json")
    jq -n --arg r "$(cat "$S/restarts" 2>/dev/null || echo 0)" '{items:[{metadata:{name:"tools-lookup-x",labels:{"toolhive-name":"tools-lookup"}},status:{containerStatuses:[{restartCount:($r|tonumber)}]}}]}'; exit 0 ;;
  "get mcpgroup tools -n $NS -o json") echo '{"metadata":{"uid":"g1"},"status":{"entries":[],"servers":["osv"]}}'; exit 0 ;;
  "get mcpgroup "*" -n $NS -o json") jq -n --arg e "$(entry)" '{status:{entries:[$e]}}'; exit 0 ;;
  "get virtualmcpserver tools-lookup -n $NS -o json") echo '{"status":{"discoveredBackends":[{"name":"osv","status":"ready"}]}}'; exit 0 ;;
  "get service -A --field-selector metadata.name=mcp-osv-proxy -o jsonpath={.items[0].metadata.namespace}") echo mcp-tools; exit 0 ;;
  "get --raw /.well-known/openid-configuration") echo '{"issuer":"https://kubernetes.default.svc.cluster.local"}'; exit 0 ;;
  apply*) case "$a" in *"-f -") cat >/dev/null 2>&1 ;; esac; case "$a" in *guard.yaml) touch "$S/guard" ;; esac; exit 0 ;;
  "create secret generic "*) echo "${args[3]}" > "$S/sec"; f=${a##*--from-file=value=}; f=${f%% *}; cp "$f" "$S/val" 2>/dev/null; exit 0 ;;
  "label secret "*) exit 0 ;;
  "create token default -n $NS --audience "*) echo "tok-${args[6]}"; exit 0 ;;
  port-forward*) exec sleep 60 ;;
  wait*) exit 0 ;;
  "auth can-i "*)
    verb=${args[2]}; res=${args[3]}
    case "$AS" in
      ctrl) case "$verb $res" in
          "bind roles.rbac.authorization.k8s.io/spike-registry-gateway") echo yes ;;
          bind*|escalate*) echo no ;;
          "get secrets"|"list secrets"|"create secrets") [ "$FAKE_MODE" = secrets-open ] && echo yes || echo no ;;
          "create pods"|"create deployments.apps"|"create roles.rbac.authorization.k8s.io") echo no ;;
          *) echo yes ;;
        esac ;;
      opsa) echo yes ;;
      gw) case "$verb $res" in "get virtualmcpservers.toolhive.stacklok.dev") echo yes ;; *) echo no ;; esac ;;
      *) echo yes ;;
    esac; exit 0 ;;
  "create rolebinding "*)
    if [ "$AS" = ctrl ]; then case "$a" in *--role=spike-registry-gateway*) exit 0 ;; *) echo "Error from server (Forbidden): rolebindings is forbidden: user is attempting to grant RBAC permissions not currently held" >&2; exit 1 ;; esac; fi; exit 0 ;;
  "create -f - --dry-run=server")
    j=$(cat); kind=$(jq -r .kind <<<"$j"); name=$(jq -r .metadata.name <<<"$j")
    if [ "$kind" = Role ] && [ "$AS" = ctrl ]; then echo "Error from server (Forbidden): roles is forbidden: user is attempting to grant RBAC permissions not currently held" >&2; exit 1; fi
    if [ "$AS" = ctrl ] && [ -f "$S/guard" ] && [ "$FAKE_MODE" != vap-open ]; then
      deny=$(jq -r '
        if .kind=="ServiceAccount" then (.metadata.name|test("^tp-")|not)
        elif .kind=="VirtualMCPServer" then ((.metadata.name|test("^tp-")|not) or (.spec.serviceAccount!=.metadata.name) or (.spec.podTemplateSpec!=null))
        elif .kind=="MCPServerEntry" then ((.spec.headerForward.addHeadersFromSecret[0].valueSecretRef.name|test("^toolserver[.]")|not) or (.spec.groupRef.name|test("^tp-")|not))
        elif .kind=="RoleBinding" then (.subjects[0].name!=.metadata.name)
        elif .kind=="NetworkPolicy" then ((.spec.podSelector.matchLabels|length)<2)
        else false end' <<<"$j")
      [ "$deny" = true ] && { echo "Error from server (Invalid): admission webhook: ValidatingAdmissionPolicy 'openagentix-spike-registry-gateway-guard' with binding denied request: the write is not allowed" >&2; exit 1; }
    fi
    exit 0 ;;
  "create -f -")
    j=$(cat); kind=$(jq -r .kind <<<"$j")
    [ "$kind" = ServiceAccount ] && jq -r .metadata.name <<<"$j" > "$S/gw"
    [ "$kind" = NetworkPolicy ] && touch "$S/np"
    exit 0 ;;
  "create -f "*objs.json)
    f=${args[2]}; jq -r '.items[]|select(.kind=="MCPServerEntry")|.metadata.name' "$f" > "$S/entry"; exit 0 ;;
  patch*) exit 0 ;;
  "get virtualmcpserver "*" -n $NS -o jsonpath={.metadata.uid}") echo uid-vmcp; exit 0 ;;
  "get virtualmcpserver "*" -n $NS -o json")
    st=True; [ "$FAKE_MODE" = not-ready ] && st=False
    jq -n --arg e "$(entry)" --arg st "$st" '{metadata:{generation:1},status:{observedGeneration:1,phase:"Ready",conditions:[{type:"Ready",status:$st}],discoveredBackends:[{name:$e,status:"ready"}]}}'; exit 0 ;;
  "get secret "*" -n $NS -o name") echo "secret/$(sec)"; exit 0 ;;
  "get secret "*)
    [ "$AS" = ctrl ] && { echo "Error from server (Forbidden): secrets is forbidden" >&2; exit 1; }; exit 0 ;;
  "get deployments -n $NS -o json") jq -n --arg g "$(gw)" '{items:[{metadata:{name:$g,ownerReferences:[{uid:"uid-vmcp"}]}}]}'; exit 0 ;;
  "get services -n $NS -o json") jq -n --arg g "$(gw)" '{items:[{metadata:{name:("vmcp-"+$g),ownerReferences:[{uid:"uid-vmcp"}]}}]}'; exit 0 ;;
  "get configmaps -n $NS -o json") jq -n --arg g "$(gw)" '{items:[{metadata:{name:($g+"-vmcp-config"),ownerReferences:[{uid:"uid-vmcp"}]}}]}'; exit 0 ;;
  "get secrets -n $NS -o json") jq -n --arg g "$(gw)" '{items:[{metadata:{name:($g+"-hmac-secret"),ownerReferences:[{uid:"uid-vmcp"}]}}]}'; exit 0 ;;
  "get serviceaccount,role,rolebinding -n $NS -o name") echo "serviceaccount/$(gw)"; echo "rolebinding.rbac.authorization.k8s.io/$(gw)"; exit 0 ;;
  "get serviceaccount tools-lookup-vmcp -n $NS -o name") echo serviceaccount/tools-lookup-vmcp; exit 0 ;;
  "get deployment "*" -n $NS -o jsonpath="*) gw; exit 0 ;;
  "get pods -n $NS -l app=virtualmcpserver,toolhive-name="*" -o json")
    jq -n --arg s "$(sec)" '{items:[{spec:{volumes:[{name:"x",emptyDir:{}}],containers:[{env:[{name:"TOOLHIVE_SECRET_HEADER_FORWARD_AUTHORIZATION_X",valueFrom:{secretKeyRef:{name:$s,key:"value"}}},{name:"TOOLHIVE_HEADER_FORWARD_X",value:"{}"}]}]}}]}'; exit 0 ;;
  "get pods -n $NS -o json")
    jq -n --arg g "$(gw)" '{items:[{metadata:{labels:{"toolhive-name":"tools-lookup"}},spec:{containers:[{name:"vmcp"}]}},{metadata:{labels:{"toolhive-name":$g}},spec:{containers:[{name:"vmcp"}]}}]}'; exit 0 ;;
  "get virtualmcpserver,mcpserverentry,"*) echo "{\"secretName\":\"$(sec)\"}"; exit 0 ;;
  "get events -n $NS -o json") echo '{}'; exit 0 ;;
  "logs "*) if [ "$FAKE_MODE" = leak ]; then cat "$S/val"; echo; else echo "gateway started"; fi; exit 0 ;;
  "delete virtualmcpserver "*) [ "$AS" = ctrl ] && touch "$S/deleted"; exit 0 ;;
  delete*) exit 0 ;;
  "get deployment,service,configmap,secret,serviceaccount,rolebinding,networkpolicy,mcpgroup,mcpserverentry,mcpexternalauthconfig,virtualmcpserver -n $NS -o name")
    if [ ! -f "$S/deleted" ]; then for k in deployment service configmap secret serviceaccount rolebinding mcpgroup mcpexternalauthconfig virtualmcpserver; do echo "$k/$(gw)"; done; echo "mcpserverentry/$(entry)"
    elif [ "$FAKE_MODE" = left ]; then echo "deployment/$(gw)"; echo "mcpserverentry/$(entry)"; fi; exit 0 ;;
  exec*)
    ns=${args[2]}; pod=${args[3]}
    if [ "$ns" = "$NS" ]; then echo 401; exit 0; fi
    if [ "$FAKE_MODE" = ingress-open ]; then echo 401; exit 0; fi
    if [ -f "$S/np" ] && [ "$pod" = sp-probe-def-ok ]; then echo 401; exit 0; fi
    echo 000; exit 0 ;;
esac
echo "fake kubectl: unhandled: $a" >> "$S/unhandled"
exit 0
EOS
cat > "$D/bin/curl" <<'EOS'
#!/usr/bin/env bash
# the fake MCP endpoint of the gateway: a token of the gateway's audience opens a session; anything else is 401
S=$FAKE_STATE
body=""; hfile=""; cfg=""; want_code=0; prev=""
for a in "$@"; do
  case "$prev" in -d) body=$a ;; -D) hfile=$a ;; -K) cfg=$a ;; esac
  [ "$a" = "%{http_code}" ] && want_code=1
  prev=$a
done
tok=""; [ -n "$cfg" ] && tok=$(sed -n 's/.*Bearer \(.*\)".*/\1/p' "$cfg")
good=0; case "$tok" in tok-spike-registry-tp-*) good=1 ;; esac
if [ "$good" = 0 ]; then if [ "$want_code" = 1 ]; then printf 401; fi; exit 0; fi
if [ "$want_code" = 1 ]; then printf 200; exit 0; fi
m=$(jq -r .method <<<"$body" 2>/dev/null)
e=$(cat "$S/entry")
case "$m" in
  initialize) [ -n "$hfile" ] && printf 'HTTP/1.1 200 OK\r\nmcp-session-id: sess1\r\n\r\n' > "$hfile"; echo '{"result":{}}' ;;
  tools/list) jq -nc --arg e "$e" '{result:{tools:[{name:($e+"_query_vulnerability")}]}}' ;;
  tools/call) case "$body" in *get_vulnerability*) echo '{"result":{"isError":true}}' ;; *) echo '{"result":{"content":[{"type":"text","text":"ok"}]}}' ;; esac ;;
esac
exit 0
EOS
printf '#!/usr/bin/env bash\necho "[]"\n' > "$D/bin/helm"
printf '#!/usr/bin/env bash\necho "the answer calls osv_query_vulnerability"\n' > "$D/ask"
chmod +x "$D/bin/kubectl" "$D/bin/curl" "$D/bin/helm" "$D/ask"
run() { rm -rf "$D/state.$1"; mkdir -p "$D/state.$1"
  ( cd "$HERE/../.." && PATH="$D/bin:$PATH" FAKE_MODE=$1 FAKE_STATE="$D/state.$1" GITHUB_ACTIONS=true REGISTRY_SPIKE_LIVE=1 KUBECTL="$D/bin/kubectl" REGISTRY_SPIKE_ASK="$D/ask" REGISTRY_SPIKE_WAIT=2 REGISTRY_SPIKE_NAP=0 bash hack/ci/registry-spike-live.sh >"$D/out.$1" 2>&1 ); echo $?; }
chk() { rc=$(run "$1"); if [ "$rc" = "$2" ] && { [ -z "${4:-}" ] || grep -q -- "$4" "$D/out.$1"; }; then ok "$3"; else bad "$3" "exit $rc (want $2): $(grep -E 'FAIL|unhandled' "$D/out.$1" | head -n 4 | tr '\n' '|')"; fi; }
chk good 0 "the good model passes every check" "failed=0"
[ ! -s "$D/state.good/unhandled" ] && ok "the fake knew every kubectl call the script makes" || bad "the fake knew every kubectl call the script makes" "$(sort -u "$D/state.good/unhandled" | head -n 5 | tr '\n' '|')"
chk secrets-open 1 "a controller that may read Secrets fails" "FAIL can not: get, list or create secrets"
chk vap-open 1 "a guard that lets a write by the controller through fails" "FAIL refused by the guard"
chk snap-changed 1 "a change in the chart's gateways while the spike runs fails" "FAIL the chart's gateways, their backends, their pods and their group are exactly as before"
chk leak 1 "a credential value in a log fails" "FAIL the credential value is in no object"
chk not-ready 1 "a gateway that never reports Ready fails" "FAIL the gateway reports a current status"
chk left 1 "an object left after the delete fails" "FAIL after the delete none of the 11 objects"
chk ingress-open 0 "a network plugin that does not enforce ingress is reported, not counted as a pass of the policy" "does not enforce ingress"
echo; echo "passed=$PASS failed=$FAIL"; [ "$FAIL" -eq 0 ]
