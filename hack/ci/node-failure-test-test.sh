#!/usr/bin/env bash
# Offline test of hack/ci/node-failure-test.sh (issue #204): a fake kubectl, docker, clock and smoke command. No cluster is touched.
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
mkdir -p "$D/bin"
echo 1800000000 > "$D/clock"
cat > "$D/sleep" <<EOS
echo \$(( \$(cat "$D/clock") + \${1:-1} )) > "$D/clock"
EOS
# mkpods <mode>: before | down | evicted | back. The victim node is oa-nf-worker (3 pods of the platform), oa-nf-worker2 has 1.
#   a-1 (Deployment a, can move), pg-0 (StatefulSet pg with a PVC, cannot move), agent-ds (DaemonSet, bound to the node), d-1 (Deployment d, on the other worker)
#   FAKE_STS_PROXY=1 adds a StatefulSet pod s-0 on the victim (no volume) and a Deployment pod of the same name on the other worker, as ToolHive makes for
#   a tool server (issue #307): both give the workload key kagent/s; the Deployment pod waits for the StatefulSet pod, which stays Terminating on the lost node.
#   FAKE_BARE=1 adds a pod without an owner on the victim. kube-system and local-path-storage pods are never counted.
cat > "$D/mkpods" <<'EOS'
jq -n --arg m "$1" --argjson bare "${FAKE_BARE:-0}" --argjson wait "${FAKE_WAITING:-0}" --argjson sts "${FAKE_STS_PROXY:-0}" '
 def pod($ns;$n;$node;$ok;$ownk;$own;$pvc;$del): {metadata:({namespace:$ns,name:$n}
     + (if $own=="" then {} else {ownerReferences:[{kind:$ownk,name:$own}]} end)
     + (if $del then {deletionTimestamp:"2030-01-01T00:00:00Z"} else {} end)),
   spec:({nodeName:$node,containers:[{name:"c"}]} + (if $pvc then {volumes:[{persistentVolumeClaim:{claimName:("data-"+$n)}}]} else {} end)),
   status:{phase:"Running",conditions:[{type:"Ready",status:(if $ok then "True" else "False" end)}]}};
 [ pod("kube-system";"etcd-cp";"oa-nf-control-plane";true;"";"";false;false),
   pod("local-path-storage";"lp-1";"oa-nf-worker";true;"ReplicaSet";"lp-7c9d8f5b6";false;false),
   pod("kagent";"d-1";"oa-nf-worker2";true;"ReplicaSet";"d-6d5f7c9b8";false;false),
   pod("kagent";"agent-ds-x";"oa-nf-worker";true;"DaemonSet";"agent-ds";false;false) ]
 + (if $m=="before" then [pod("kagent";"a-1";"oa-nf-worker";true;"ReplicaSet";"a-5b8c7d6f9";false;false), pod("kagent";"pg-0";"oa-nf-worker";true;"StatefulSet";"pg";true;false)] else [] end)
 + (if $m=="down" then [pod("kagent";"a-1";"oa-nf-worker";false;"ReplicaSet";"a-5b8c7d6f9";false;false), pod("kagent";"pg-0";"oa-nf-worker";false;"StatefulSet";"pg";true;false)] else [] end)
 + (if $m=="evicted" then [pod("kagent";"a-1";"oa-nf-worker";false;"ReplicaSet";"a-5b8c7d6f9";false;true), pod("kagent";"a-2";"oa-nf-worker2";true;"ReplicaSet";"a-5b8c7d6f9";false;false), pod("kagent";"pg-0";"oa-nf-worker";false;"StatefulSet";"pg";true;true)] else [] end)
 + (if $m=="back" then [pod("kagent";"a-2";"oa-nf-worker2";true;"ReplicaSet";"a-5b8c7d6f9";false;false), pod("kagent";"pg-0";"oa-nf-worker";true;"StatefulSet";"pg";true;false)] else [] end)
 + (if $wait==1 and ($m=="before" or $m=="down") then [pod("kagent";"w-1";"oa-nf-worker";($m=="before");"ReplicaSet";"w-5b8c7d6f9";false;false)] else [] end)
 + (if $wait==1 and $m=="evicted" then [pod("kagent";"w-1";"oa-nf-worker";false;"ReplicaSet";"w-5b8c7d6f9";false;true), pod("kagent";"w-2";"oa-nf-worker2";false;"ReplicaSet";"w-5b8c7d6f9";false;false)] else [] end)
 + (if $wait==1 and $m=="back" then [pod("kagent";"w-2";"oa-nf-worker2";true;"ReplicaSet";"w-5b8c7d6f9";false;false)] else [] end)
 + (if $sts==1 then [pod("kagent";"s-0";"oa-nf-worker";($m=="before" or $m=="back");"StatefulSet";"s";false;($m=="evicted")), pod("kagent";"s-p-1";"oa-nf-worker2";($m=="before" or $m=="back");"ReplicaSet";"s-5b8c7d6f9";false;false)] else [] end)
 + (if $bare==1 and $m!="back" then [pod("kagent";"bare-runner";"oa-nf-worker";($m=="before");"";"";false;($m=="evicted"))] else [] end)
 | {items:.}'
EOS
cat > "$D/mknodes" <<'EOS'
jq -n --arg r "$1" '
 def node($n;$cp;$r): {metadata:{name:$n,labels:(if $cp then {"node-role.kubernetes.io/control-plane":""} else {} end)}, status:{conditions:[{type:"Ready",status:$r}]}};
 {items:[node("oa-nf-control-plane";true;"True"), node("oa-nf-worker";false;$r), node("oa-nf-worker2";false;"True")]}'
EOS
cat > "$D/bin/kubectl" <<EOS
echo "kubectl \$*" >> "$D/calls"
bump(){ n=\$(cat "$D/\$1" 2>/dev/null || echo 0); n=\$((n+1)); echo \$n > "$D/\$1"; echo \$n; }
case "\$*" in
  "config current-context") echo kind-oa-nf;;
  "get nodes -o json")
    if [ -f "$D/started" ]; then "$D/mknodes" True
    elif [ -f "$D/stopped" ]; then n=\$(bump nodes); if [ "\$n" -le "\${FAKE_NOTREADY_AFTER:-2}" ]; then "$D/mknodes" True; else "$D/mknodes" Unknown; fi
    else "$D/mknodes" True; fi;;
  "get pods -A -o json")
    if [ -f "$D/started" ]; then n=\$(bump back); if [ "\$n" -le "\${FAKE_BACK_AFTER:-1}" ]; then "$D/mkpods" evicted; else "$D/mkpods" back; fi
    elif [ -f "$D/stopped" ]; then n=\$(bump pods)
      if [ "\$n" -le "\${FAKE_EVICT_AFTER:-3}" ]; then "$D/mkpods" down; else touch "$D/evicted"; "$D/mkpods" evicted; fi
    else "$D/mkpods" before; fi;;
esac
exit 0
EOS
cat > "$D/bin/docker" <<EOS
echo "docker \$*" >> "$D/calls"
case "\$1" in stop) touch "$D/stopped";; start) touch "$D/started";; esac
EOS
cat > "$D/smoke" <<EOS
echo "smoke" >> "$D/calls"
echo \$(( \$(cat "$D/clock") + 20 )) > "$D/clock"
[ -f "$D/stopped" ] || exit 0
[ -f "$D/evicted" ] || exit 1
n=\$(cat "$D/smoke-n" 2>/dev/null || echo 0); n=\$((n+1)); echo \$n > "$D/smoke-n"
[ "\$n" -gt "\${FAKE_SMOKE_FAIL:-0}" ]
EOS
chmod +x "$D/bin/"* "$D/sleep" "$D/mkpods" "$D/mknodes" "$D/smoke"

r(){ rm -f "$D/calls" "$D/stopped" "$D/started" "$D/evicted" "$D/nodes" "$D/pods" "$D/back" "$D/smoke-n" "$D/summary.md"; echo 1800000000 > "$D/clock"; : > "$D/calls"
  env -i PATH="$D/bin:$PATH" HOME="$HOME" GITHUB_ACTIONS=true CLUSTER=oa-nf NODEFAIL_NOW_CMD="cat $D/clock" NODEFAIL_SLEEP="$D/sleep" NODEFAIL_SMOKE_CMD="$D/smoke" \
    NODEFAIL_SUMMARY="$D/summary.md" NODEFAIL_ALLOW="$D/allow" NODEFAIL_POLL=10 NODEFAIL_SETTLE=30 NODEFAIL_RETURN_BUDGET=100 "$@" bash hack/ci/node-failure-test.sh 2>&1; echo "exit=$?"; }
calls(){ cat "$D/calls"; }
sum(){ cat "$D/summary.md" 2>/dev/null; }
echo "kagent/pg  # #199" > "$D/allow"

echo "# one movable and one fixed workload, the fixed one is allowlisted"
OUT=$(r)
[ -z "${SHOW:-}" ] || { sum; echo "$OUT" | tail -8; }
t "pass: exit 0" "$(grep -c '^exit=0$' <<<"$OUT")" 1
t "pass: the worker with the most platform pods is stopped (and only that container)" "$(calls | grep -c '^docker stop oa-nf-worker$')/$(calls | grep -c '^docker stop')" 1/1
t "pass: the smoke test ran before and after" "$(calls | grep -c '^smoke$')" 2
t "pass: summary says PASS" "$(sum | grep -c '| result | PASS |')" 1
t "pass: NotReady time is in the summary" "$(sum | grep -c 'node NotReady | [0-9]* s')" 1
t "pass: smoke time is in the summary" "$(sum | grep -c 'smoke test passes again | [0-9]* s')" 1
t "pass: the movable workload is listed as recovered" "$(sum | grep -c 'kagent/a .*oa-nf-worker2')" 1
t "pass: the fixed workload is listed as not recovered and allowlisted" "$(sum | grep 'kagent/pg' | grep -c 'allowlisted')" 1
t "pass: the PVC is named as the reason" "$(sum | grep 'kagent/pg' | grep -c 'data-pg-0')" 1
t "pass: a DaemonSet pod is not counted" "$(sum | grep -c 'agent-ds')" 0
t "pass: pods of kube-system and local-path-storage are not counted" "$(sum | grep -c 'etcd-cp\|lp-1\|local-path-storage')" 0
t "pass: the 300 s eviction delay is stated in the summary" "$(sum | grep -c 'tolerationSeconds')" 1
t "pass: the node is started again and the time is recorded" "$(calls | grep -c '^docker start oa-nf-worker$')/$(sum | grep -c 'after the node is started')" 1/1
OUT=$(r NODEFAIL_RETURN_BUDGET=0)
t "return budget 0: the node stays stopped" "$(calls | grep -c '^docker start')" 0

echo "# the fixed workload is not allowlisted, or the entry is bad"
: > "$D/allow"
OUT=$(r)
t "no allowlist: exit 1" "$(grep -c '^exit=1$' <<<"$OUT")" 1
t "no allowlist: the workload is named" "$(sum | grep -c 'did not recover and is not allowlisted: kagent/pg')" 1
echo "kagent/pg  # no issue number" > "$D/allow"
OUT=$(r)
t "entry without an issue number is ignored: exit 1" "$(grep -c '^exit=1$' <<<"$OUT")" 1
echo "kagent/pg  # #199" > "$D/allow"
OUT=$(r NODEFAIL_STRANDED_MAX=0)
t "more stranded workloads than the cap, even allowlisted: exit 1" "$(grep -c '^exit=1$' <<<"$OUT")/$(sum | grep -c 'more than the cap of 0')" 1/1
OUT=$(r FAKE_BARE=1)
t "a pod with no controller never moves: exit 1 and named" "$(grep -c '^exit=1$' <<<"$OUT")/$(sum | grep -c '^kagent/bare-runner')" 1/1

echo "# smoke test, NotReady and budget"
OUT=$(r FAKE_SMOKE_FAIL=2)
t "smoke fails twice then passes: exit 0, 3 attempts" "$(grep -c '^exit=0$' <<<"$OUT")/$(sum | grep -c 'attempts: 3')" 1/1
OUT=$(r FAKE_SMOKE_FAIL=999 NODEFAIL_BUDGET=400)
t "smoke never passes: exit 1" "$(grep -c '^exit=1$' <<<"$OUT")/$(sum | grep -c 'smoke test did not pass within 400s')" 1/1
OUT=$(r FAKE_SMOKE_FAIL=1 NODEFAIL_BUDGET=120)
t "smoke passes after the budget: exit 1" "$(grep -c '^exit=1$' <<<"$OUT")/$(sum | grep -c 'budget 120s')" 1/1
OUT=$(r FAKE_NOTREADY_AFTER=100000 NODEFAIL_BUDGET=200)
t "the node never turns NotReady: exit 1" "$(grep -c '^exit=1$' <<<"$OUT")/$(sum | grep -c 'did not become NotReady')" 1/1

echo "# the smoke test does not pass because a workload with a local volume was on the lost node"
echo "kagent/pg  smoke  # #199" > "$D/allow"
OUT=$(r FAKE_SMOKE_FAIL=999 NODEFAIL_BUDGET=400)
t "smoke never passes, stranded workload flagged smoke with an issue: exit 0" "$(grep -c '^exit=0$' <<<"$OUT")" 1
t "excused: the result line says so and names the workload" "$(sum | grep -c '| result | PASS (smoke test excused by kagent/pg')" 1
t "excused: the smoke row still says it did not pass" "$(sum | grep -c 'smoke test passes again | not reached')" 1
echo "kagent/pg  smoke" > "$D/allow"
OUT=$(r FAKE_SMOKE_FAIL=999 NODEFAIL_BUDGET=400)
t "smoke flag without an issue number is ignored: exit 1" "$(grep -c '^exit=1$' <<<"$OUT")" 1
echo "kagent/pg  # #199" > "$D/allow"
OUT=$(r FAKE_SMOKE_FAIL=999 NODEFAIL_BUDGET=400)
t "stranded but not flagged smoke: a smoke failure is not excused: exit 1" "$(grep -c '^exit=1$' <<<"$OUT")" 1
echo "kagent/pg  smoke  # #199" > "$D/allow"
OUT=$(r FAKE_SMOKE_FAIL=1 NODEFAIL_BUDGET=120)
t "a smoke test that passes too late is not excused: exit 1" "$(grep -c '^exit=1$' <<<"$OUT")" 1
echo "kagent/pg  # #199" > "$D/allow"

echo "# a workload moved but is not Ready: it waits for a database that cannot move"
echo "kagent/pg  smoke  # #199" > "$D/allow"
OUT=$(r FAKE_WAITING=1)
t "waiting workload, a smoke-flagged workload is stranded: exit 0" "$(grep -c '^exit=0$' <<<"$OUT")" 1
t "waiting workload: listed in its own section, with the node it waits on" "$(sum | grep -c '^kagent/w .*oa-nf-worker2')" 1
t "waiting workload: counted as not moved in the table" "$(sum | grep -c 'moved / did not move | 1 / 2')" 1
echo "kagent/pg  # #199" > "$D/allow"
OUT=$(r FAKE_WAITING=1)
t "waiting workload, no smoke-flagged entry: exit 1" "$(grep -c '^exit=1$' <<<"$OUT")/$(sum | grep -c 'kagent/w is not Ready on the other node')" 1/1
: > "$D/allow"
OUT=$(r FAKE_WAITING=1)
t "waiting workload, nothing allowlisted: exit 1, both named" "$(grep -c '^exit=1$' <<<"$OUT")/$(sum | grep -c 'is not allowlisted: kagent/pg')/$(sum | grep -c 'kagent/w is not Ready on the other node')" 1/1/1
echo "kagent/pg  # #199" > "$D/allow"

echo "# a StatefulSet without a volume that cannot move, with a Deployment of the same name that waits for it (the ToolHive tool server, issue #307)"
printf 'kagent/pg  # #199\nkagent/s  smoke  # #307\n' > "$D/allow"
OUT=$(r FAKE_STS_PROXY=1 FAKE_SMOKE_FAIL=999 NODEFAIL_BUDGET=400)
t "stranded StatefulSet and waiting Deployment under one name, flagged smoke: exit 0" "$(grep -c '^exit=0$' <<<"$OUT")" 1
t "that case: the smoke failure is excused by the workload" "$(sum | grep -c '| result | PASS (smoke test excused by kagent/s')" 1
printf 'kagent/pg  # #199\nkagent/s  # #307\n' > "$D/allow"
OUT=$(r FAKE_STS_PROXY=1 FAKE_SMOKE_FAIL=999 NODEFAIL_BUDGET=400)
t "the same, not flagged smoke: exit 1" "$(grep -c '^exit=1$' <<<"$OUT")" 1
echo "kagent/pg  # #199" > "$D/allow"

echo "# the test cannot start"
OUT=$(r NODEFAIL_SMOKE_CMD=false)
t "smoke fails before: exit 2, no docker stop" "$(grep -c '^exit=2$' <<<"$OUT")/$(calls | grep -c 'docker stop')" 1/0
OUT=$(r CLUSTER=openagentix)
t "CLUSTER=openagentix: exit 2, no docker, no smoke" "$(grep -c '^exit=2$' <<<"$OUT")/$(calls | grep -c 'docker\|smoke')" 1/0
rm -f "$D/calls"; : > "$D/calls"
OUT=$(env -i PATH="$D/bin:$PATH" HOME="$HOME" CLUSTER=oa-nf NODEFAIL_SMOKE_CMD="$D/smoke" bash hack/ci/node-failure-test.sh 2>&1; echo "exit=$?")
t "not CI and no NODEFAIL_CI_CONTEXT: exit 2, nothing called but the context read" "$(grep -c '^exit=2$' <<<"$OUT")/$(calls | grep -vc '^kubectl config current-context$')" 1/0
exit $F
