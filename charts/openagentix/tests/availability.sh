#!/usr/bin/env bash
# Sourced by run.sh (it needs docs, q, eq, count, render_err, RC, RCDEMO, GKAPI). ADR 0024, issue #199: two replicas of the A2A gate and the console.
echo "# availability: two replicas of the gate and the console (ADR 0024, issue #199)"
AV_GATE='.[]|select(.kind=="Deployment" and .metadata.name=="a2a-gate")'
AV_CON='.[]|select(.kind=="Deployment" and .metadata.name=="openagentix-console")'
AV_FULL=$(docs "${RCDEMO[@]}" $GKAPI)
for W in "a2a-gate:$AV_GATE:35" "openagentix-console:$AV_CON:30"; do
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

echo "# availability: the console's shared session key (ADR 0024, two replicas)"
AV_PG=$AV_FULL   # the full demo values turn the Playground on
AV_CP="$AV_CON|.spec.template.spec"
eq "playground on: the console reads the session key from /etc/console/session/key" "$(q "$AV_PG" "$AV_CP|.containers[0].env[]|select(.name==\"CONSOLE_SESSION_KEY_FILE\")|.value")" /etc/console/session/key
eq "playground on: the key is one optional Secret key, console-playground-key, mounted read-only, mode 0440" "$(q "$AV_PG" "$AV_CP|[(.volumes[]|select(.name==\"playground-key\")|[.secret.secretName,.secret.optional,.secret.defaultMode,(.secret.items|map(.key+\">\"+.path)|join(\",\"))]),(.containers[0].volumeMounts[]|select(.name==\"playground-key\")|[.mountPath,.readOnly])]|tostring")" '[["console-playground-key",true,288,"key>key"],["/etc/console/session",true]]'
eq "playground on: the Secret is not rendered by the chart (the installer makes it)" "$(count "$AV_PG" '.kind=="Secret"')" 0
eq "playground off: no session key env, volume or mount" "$(q "$(docs "${RCDEMO[@]}" $GKAPI --set console.playground.enabled=false)" "$AV_CP|[(.containers[0].env[]|select(.name==\"CONSOLE_SESSION_KEY_FILE\")),(.volumes[]|select(.name==\"playground-key\")),(.containers[0].volumeMounts[]|select(.name==\"playground-key\"))]|length")" 0
