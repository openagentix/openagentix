#!/usr/bin/env bash
# Sourced by run.sh (it needs docs, q, eq, count, render_err, RC, RCDEMO, GKAPI). ADR 0024, issue #199: two replicas of the A2A gate and the console.
echo "# availability: two replicas of the gate and the console (ADR 0024, issue #199)"
AV_GATE='.[]|select(.kind=="Deployment" and .metadata.name=="a2a-gate")'
AV_CON='.[]|select(.kind=="Deployment" and .metadata.name=="openagentix-console")'
AV_FULL=$(docs "${RCDEMO[@]}" $GKAPI)
for W in "a2a-gate:$AV_GATE:165" "openagentix-console:$AV_CON:135"; do
  N=${W%%:*}; REST=${W#*:}; SEL=${REST%:*}; GRACE=${REST##*:}
  eq "full demo: $N has 2 replicas"                    "$(q "$AV_FULL" "$SEL|.spec.replicas")" 2
  eq "full demo: $N updates by RollingUpdate, maxSurge 1, maxUnavailable 0" "$(q "$AV_FULL" "$SEL|.spec.strategy|[.type,.rollingUpdate.maxSurge,.rollingUpdate.maxUnavailable]|map(tostring)|join(\",\")")" RollingUpdate,1,0
  eq "full demo: $N has a PodDisruptionBudget, maxUnavailable 1" "$(q "$AV_FULL" "[.[]|select(.kind==\"PodDisruptionBudget\" and .metadata.name==\"$N\")|.spec.maxUnavailable]|join(\",\")")" 1
  eq "full demo: $N spreads over hosts then zones, soft, by its own selector, per ReplicaSet" "$(q "$AV_FULL" "$SEL|.spec.template.spec.topologySpreadConstraints|map([.maxSkew,.topologyKey,.whenUnsatisfiable,(.labelSelector.matchLabels|tojson),(.matchLabelKeys|join(\"+\"))]|map(tostring)|join(\" \"))|join(\" | \")")" "1 kubernetes.io/hostname ScheduleAnyway {\"app\":\"$( [ "$N" = a2a-gate ] && echo a2a-gate || echo console )\"} pod-template-hash | 1 topology.kubernetes.io/zone ScheduleAnyway {\"app\":\"$( [ "$N" = a2a-gate ] && echo a2a-gate || echo console )\"} pod-template-hash"
  eq "full demo: $N has the preStop sleep of 5 s"      "$(q "$AV_FULL" "$SEL|.spec.template.spec.containers[0].lifecycle.preStop.sleep.seconds")" 5
  eq "full demo: $N has terminationGracePeriodSeconds $GRACE (preStop plus the drain of the server)" "$(q "$AV_FULL" "$SEL|.spec.template.spec.terminationGracePeriodSeconds")" "$GRACE"
done
eq "full demo: the spread is switched off by availability.topologySpread.enabled=false" "$(q "$(docs "${RCDEMO[@]}" $GKAPI --set availability.topologySpread.enabled=false)" '[.[]|select(.kind=="Deployment")|select(.spec.template.spec|has("topologySpreadConstraints"))|.metadata.name]|length')" 0
eq "full demo: only the gate and the console are spread (everything else has one replica)" "$(q "$AV_FULL" '[.[]|select(.kind=="Deployment" or .kind=="StatefulSet")|select(.spec.template.spec|has("topologySpreadConstraints"))|.metadata.name]|sort|join(",")')" "a2a-gate,openagentix-console"
eq "full demo: every other Deployment and StatefulSet has exactly one replica" "$(q "$AV_FULL" '[.[]|select(.kind=="Deployment" or .kind=="StatefulSet")|select(.metadata.name!="a2a-gate" and .metadata.name!="openagentix-console")|select(.spec.replicas!=1)|.metadata.name]|join(",")')" ""
eq "full demo: the other workloads keep their strategy (Recreate ones stay Recreate)" "$(q "$AV_FULL" '[.[]|select(.kind=="Deployment" and (.metadata.name|IN("openagentix-control-plane","telegram-bridge","notify","kb-embeddings","memory-embeddings","victoria-metrics","jaeger")))|.spec.strategy.type]|unique|join(",")')" Recreate
AV_QS=$(docs -f "$RC/quickstart/values.yaml")
eq "quick start: the gate and the console have 1 replica" "$(q "$AV_QS" "[($AV_GATE),($AV_CON)|.spec.replicas]|map(tostring)|join(\",\")")" "1,1"
eq "quick start: no spread constraint (one replica)"   "$(q "$AV_QS" "[($AV_GATE),($AV_CON)|select(.spec.template.spec|has(\"topologySpreadConstraints\"))]|length")" 0
eq "quick start: the gate and the console keep the preStop sleep and their budgets" "$(q "$AV_QS" "[($AV_GATE),($AV_CON)|.spec.template.spec.containers[0].lifecycle.preStop.sleep.seconds]|map(tostring)|join(\",\")")+$(q "$AV_QS" '[.[]|select(.kind=="PodDisruptionBudget" and (.metadata.name|IN("a2a-gate","openagentix-console")))]|length')" "5,5+2"
AV_MIN=$(docs -f "$RC/quickstart/values.yaml" -f "$RC/quickstart/minimal-values.yaml")
eq "minimal: the gate has 1 replica and no spread"     "$(q "$AV_MIN" "$AV_GATE|[.spec.replicas,(.spec.template.spec|has(\"topologySpreadConstraints\"))]|map(tostring)|join(\",\")")" "1,false"
eq "chart default (gate on, no profile): 2 replicas"   "$(q "$(docs --set governance.a2a.enabled=true)" "$AV_GATE|.spec.replicas")" 2
AV_BYO=$(docs -f "$RC/quickstart/values.yaml" -f "$RC/quickstart/byo-values.yaml")
eq "bring your own agent profile: the gate has 1 replica" "$(q "$AV_BYO" "$AV_GATE|.spec.replicas")" 1
eq "the replicas value raises the count: governance.a2a.replicas=3 and console.replicas=3" "$(q "$(docs "${RCDEMO[@]}" $GKAPI --set governance.a2a.replicas=3 --set console.replicas=3)" "[($AV_GATE),($AV_CON)|.spec.replicas]|map(tostring)|join(\",\")")" "3,3"
for P in governance.a2a.replicas console.replicas knowledge.kb.replicas; do
  for BAD in 0 -1 1.5; do
    E=$(render_err "${RCDEMO[@]}" $GKAPI --set "$P=$BAD")
    eq "$P=$BAD fails the render and names the value and the range" "$(printf '%s' "$E" | /usr/bin/grep -c "$P.*whole number.*at least 1")" 1
  done
  E=$(render_err "${RCDEMO[@]}" $GKAPI --set-string "$P=two")
  eq "$P=two fails the render and names the value and the range" "$(printf '%s' "$E" | /usr/bin/grep -c "$P.*whole number.*at least 1")" 1
done
AV_KB=$(docs "${RCDEMO[@]}" $GKAPI --set knowledge.kb.replicas=2)
eq "knowledge.kb.replicas=2 renders 2 replicas and the two spread constraints on the kb" "$(q "$AV_KB" '.[]|select(.kind=="Deployment" and .metadata.name=="kb")|[.spec.replicas,(.spec.template.spec.topologySpreadConstraints|length)]|map(tostring)|join(",")')" "2,2"
eq "knowledge.kb.replicas=1 (the default) renders no spread constraint on the kb" "$(q "$AV_FULL" '.[]|select(.kind=="Deployment" and .metadata.name=="kb")|.spec.template.spec|has("topologySpreadConstraints")')" false

echo "# availability: the Playground user id needs no extra Secret (ADR 0024, two replicas)"
AV_CP="$AV_CON|.spec.template.spec"
eq "playground on: no session key env, no key volume or mount and no Secret object (the key is derived from the console token)" "$(q "$AV_FULL" "$AV_CP|[(.containers[0].env[]|select(.name|test(\"SESSION|PLAYGROUND_KEY\"))),(.volumes[]|select(.name|test(\"key\"))),(.containers[0].volumeMounts[]|select(.name|test(\"key\")))]|length")+$(count "$AV_FULL" '.kind=="Secret"')" "0+0"
echo "# drain: console.drainSeconds, governance.a2a.drainSeconds, and the hard spread"
envv() { q "$1" "$2|[.spec.template.spec.containers[0].env[]|select(.name==\"$3\")|.value]|join(\",\")"; }
eq "default: the console drains for 120 s (CONSOLE_DRAIN_SECONDS) and the grace period is drain + 15 s" "$(envv "$AV_FULL" "$AV_CON" CONSOLE_DRAIN_SECONDS)+$(q "$AV_FULL" "$AV_CON|.spec.template.spec.terminationGracePeriodSeconds")" "120+135"
eq "default: the gate drains for 150 s (A2A_GATE_DRAIN_SECONDS) and the grace period is drain + 15 s" "$(envv "$AV_FULL" "$AV_GATE" A2A_GATE_DRAIN_SECONDS)+$(q "$AV_FULL" "$AV_GATE|.spec.template.spec.terminationGracePeriodSeconds")" "150+165"
AV_DR=$(docs "${RCDEMO[@]}" $GKAPI --set console.drainSeconds=60 --set governance.a2a.drainSeconds=90)
eq "the values are used: console 60 s (grace 75), gate 90 s (grace 105)" "$(envv "$AV_DR" "$AV_CON" CONSOLE_DRAIN_SECONDS) $(q "$AV_DR" "$AV_CON|.spec.template.spec.terminationGracePeriodSeconds") $(envv "$AV_DR" "$AV_GATE" A2A_GATE_DRAIN_SECONDS) $(q "$AV_DR" "$AV_GATE|.spec.template.spec.terminationGracePeriodSeconds")" "60 75 90 105"
eq "null values give the defaults" "$(helm template openagentix "$CHART" -n openagentix-system "${RCDEMO[@]}" $GKAPI --set console.drainSeconds=null --set governance.a2a.drainSeconds=null 2>&1 | shasum -a 256)" "$(helm template openagentix "$CHART" -n openagentix-system "${RCDEMO[@]}" $GKAPI 2>&1 | shasum -a 256)"
eq "the gate may drain for exactly the console's time plus 10 s" "$([ -z "$(render_err "${RCDEMO[@]}" $GKAPI --set console.drainSeconds=60 --set governance.a2a.drainSeconds=70)" ] && echo rendered || echo failed)" rendered
E=$(render_err "${RCDEMO[@]}" $GKAPI --set console.drainSeconds=100 --set governance.a2a.drainSeconds=105)
eq "a gate drain below the console's plus 10 s fails the render, with the numbers" "$(printf '%s' "$E" | /usr/bin/grep -c 'governance.a2a.drainSeconds (105) must be at least console.drainSeconds (100) plus 10')" 1
for P in console.drainSeconds governance.a2a.drainSeconds; do
  for BAD in -1 601 1.5; do
    eq "$P=$BAD fails the render and names the range" "$(render_err "${RCDEMO[@]}" $GKAPI --set "$P=$BAD" | /usr/bin/grep -c "$P must be 0 or a whole number from 1 to 600")" 1
  done
  eq "$P=long fails the render and names the range" "$(render_err "${RCDEMO[@]}" $GKAPI --set-string "$P=long" | /usr/bin/grep -c "$P must be 0 or a whole number from 1 to 600")" 1
done
AV_OLD=$(docs "${RCDEMO[@]}" $GKAPI --set console.drainSeconds=0 --set governance.a2a.drainSeconds=0)
eq "drainSeconds 0 on both gives back the earlier render: no drain variable, grace periods 30 s (console) and 35 s (gate)" "$(envv "$AV_OLD" "$AV_CON" CONSOLE_DRAIN_SECONDS)|$(envv "$AV_OLD" "$AV_GATE" A2A_GATE_DRAIN_SECONDS)|$(q "$AV_OLD" "$AV_CON|.spec.template.spec.terminationGracePeriodSeconds")|$(q "$AV_OLD" "$AV_GATE|.spec.template.spec.terminationGracePeriodSeconds")" "||30|35"
eq "drainSeconds 0 equals the default render with the two variables removed and the old grace periods, document by document" "$(jq -c 'map(if (.kind=="Deployment" and (.metadata.name=="a2a-gate" or .metadata.name=="openagentix-console")) then (.spec.template.spec.containers[0].env |= map(select(.name!="CONSOLE_DRAIN_SECONDS" and .name!="A2A_GATE_DRAIN_SECONDS"))) else . end)' <<<"$AV_FULL" | jq -c --argjson c 30 --argjson g 35 'map(if .kind=="Deployment" and .metadata.name=="openagentix-console" then .spec.template.spec.terminationGracePeriodSeconds=$c elif .kind=="Deployment" and .metadata.name=="a2a-gate" then .spec.template.spec.terminationGracePeriodSeconds=$g else . end)' | shasum -a 256)" "$(jq -c . <<<"$AV_OLD" | shasum -a 256)"
eq "drainSeconds 0 on only one of the two renders no relation check (the gate may drain less than the console)" "$([ -z "$(render_err "${RCDEMO[@]}" $GKAPI --set console.drainSeconds=100 --set governance.a2a.drainSeconds=0)" ] && echo rendered || echo failed)" rendered
eq "the preStop sleep stays 5 s" "$(q "$AV_DR" "$AV_CON|.spec.template.spec.containers[0].lifecycle.preStop.sleep.seconds")" 5
eq "the quick start renders the same drain values (it only runs one replica)" "$(envv "$AV_QS" "$AV_CON" CONSOLE_DRAIN_SECONDS) $(envv "$AV_QS" "$AV_GATE" A2A_GATE_DRAIN_SECONDS)" "120 150"
eq "default spread is soft (ScheduleAnyway) on both keys" "$(q "$AV_FULL" "$AV_GATE|.spec.template.spec.topologySpreadConstraints|map(.whenUnsatisfiable)|join(\",\")")" "ScheduleAnyway,ScheduleAnyway"
AV_HARD=$(docs "${RCDEMO[@]}" $GKAPI --set availability.topologySpread.whenUnsatisfiable=DoNotSchedule)
SPR='.spec.template.spec.topologySpreadConstraints'
eq "DoNotSchedule makes only the hostname key hard on the gate and the console; the zone key stays soft" "$(q "$AV_HARD" "[($AV_GATE),($AV_CON)|$SPR|map((.topologyKey|split(\"/\")|last)+\"=\"+.whenUnsatisfiable)|join(\",\")]|join(\" \")")" "hostname=DoNotSchedule,zone=ScheduleAnyway hostname=DoNotSchedule,zone=ScheduleAnyway"
eq "the hard hostname key honors node taints (a cordoned node does not count as a domain)" "$(q "$AV_HARD" "[($AV_GATE),($AV_CON)|$SPR|map(select(.topologyKey==\"kubernetes.io/hostname\")|.nodeTaintsPolicy)|.[]]|join(\",\")")" "Honor,Honor"
eq "the zone key has no nodeTaintsPolicy and the soft default render has none at all" "$(q "$AV_HARD" "[($AV_GATE),($AV_CON)|$SPR|map(select(.topologyKey==\"topology.kubernetes.io/zone\")|has(\"nodeTaintsPolicy\"))|.[]]|join(\",\")") $(q "$AV_FULL" "[$AV_GATE|$SPR|map(has(\"nodeTaintsPolicy\"))|.[]]|join(\",\")")" "false,false false,false"
eq "the hard spread changes nothing but the spread constraints" "$(diff <(echo "$AV_FULL" | jq -c 'walk(if type=="object" then del(.whenUnsatisfiable,.nodeTaintsPolicy) else . end)') <(echo "$AV_HARD" | jq -c 'walk(if type=="object" then del(.whenUnsatisfiable,.nodeTaintsPolicy) else . end)') >/dev/null && echo same || echo different)" same
eq "null gives the default (soft)" "$(helm template openagentix "$CHART" -n openagentix-system "${RCDEMO[@]}" $GKAPI --set availability.topologySpread.whenUnsatisfiable=null 2>&1 | shasum -a 256)" "$(helm template openagentix "$CHART" -n openagentix-system "${RCDEMO[@]}" $GKAPI 2>&1 | shasum -a 256)"
eq "an unknown value fails the render and says why" "$(render_err "${RCDEMO[@]}" $GKAPI --set availability.topologySpread.whenUnsatisfiable=Maybe | /usr/bin/grep -c 'availability.topologySpread.whenUnsatisfiable must be ScheduleAnyway or DoNotSchedule')" 1
eq "the hard spread is not rendered for one replica (the quick start)" "$(q "$(docs -f "$RC/quickstart/values.yaml" --set availability.topologySpread.whenUnsatisfiable=DoNotSchedule)" "[($AV_GATE),($AV_CON)|select(.spec.template.spec|has(\"topologySpreadConstraints\"))]|length")" 0
