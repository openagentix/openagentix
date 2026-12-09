#!/usr/bin/env bash
# Sourced by run.sh (it needs docs, q, eq, render_err, RCDEMO, GKAPI, CHART). ADR 0007 Amendment 3: console.playground.stream, maxTurns, streamMemoryLimit.
echo "# playground stream: the streamed turn of the Playground (ADR 0007 Amendment 3)"
PS_CON='.[]|select(.kind=="Deployment" and .metadata.name=="openagentix-console")|.spec.template.spec.containers[0]'
PS_RULES='.[]|select(.kind=="ConfigMap" and .metadata.name=="a2a-gate-rules")|.data["rules.json"]|fromjson|.callers[]|select(.name=="console")'
PS_OFF=$(docs "${RCDEMO[@]}" $GKAPI)
PS_ON=$(docs "${RCDEMO[@]}" $GKAPI --set console.playground.stream=true)
envof() { q "$1" "$PS_CON|.env[]|select(.name==\"$2\")|.value"; }
H_OFF=$(helm template openagentix "$CHART" -n openagentix-system "${RCDEMO[@]}" $GKAPI 2>&1 | shasum -a 256)
eq "stream=false with maxTurns unset and the memory value set renders byte-identical to the default" "$(helm template openagentix "$CHART" -n openagentix-system "${RCDEMO[@]}" $GKAPI --set console.playground.stream=false --set console.playground.streamMemoryLimit=512Mi 2>&1 | shasum -a 256)" "$H_OFF"
eq "stream=null renders byte-identical to the default" "$(helm template openagentix "$CHART" -n openagentix-system "${RCDEMO[@]}" $GKAPI --set console.playground.stream=null 2>&1 | shasum -a 256)" "$H_OFF"
eq "off: the console caller has SendMessage only" "$(q "$PS_OFF" "$PS_RULES|.methods|join(\",\")")" SendMessage
eq "off: no stream env, no max turns env" "$(q "$PS_OFF" "$PS_CON|[.env[]|select(.name|test(\"PLAYGROUND_(STREAM|MAX_TURNS)\"))]|length")" 0
eq "off: the console memory limit is the chart's" "$(q "$PS_OFF" "$PS_CON|.resources.limits.memory")" 128Mi
eq "on: the console caller has SendMessage and SendStreamingMessage and not CancelTask" "$(q "$PS_ON" "$PS_RULES|.methods|join(\",\")")" "SendMessage,SendStreamingMessage"
eq "on: the console gets CONSOLE_PLAYGROUND_STREAM=1" "$(envof "$PS_ON" CONSOLE_PLAYGROUND_STREAM)" 1
eq "on: maxTurns defaults to 32" "$(envof "$PS_ON" CONSOLE_PLAYGROUND_MAX_TURNS)" 32
eq "on: the memory limit rises to 384Mi and the request stays" "$(q "$PS_ON" "$PS_CON|[.resources.limits.memory,.resources.requests.memory]|join(\",\")")" "384Mi,32Mi"
eq "on: the cpu limit is not touched" "$(q "$PS_ON" "$PS_CON|.resources.limits.cpu")" 250m
PS_MT=$(docs "${RCDEMO[@]}" $GKAPI --set console.playground.stream=true --set console.playground.maxTurns=64 --set console.playground.streamMemoryLimit=1Gi)
eq "maxTurns=64 and streamMemoryLimit=1Gi are used" "$(envof "$PS_MT" CONSOLE_PLAYGROUND_MAX_TURNS)+$(q "$PS_MT" "$PS_CON|.resources.limits.memory")" "64+1Gi"
PS_EMPTY=$(docs "${RCDEMO[@]}" $GKAPI --set console.playground.stream=true --set-string console.playground.streamMemoryLimit=)
eq "an empty streamMemoryLimit keeps console.resources" "$(q "$PS_EMPTY" "$PS_CON|.resources.limits.memory")" 128Mi
PS_MTOFF=$(docs "${RCDEMO[@]}" $GKAPI --set console.playground.maxTurns=8)
eq "maxTurns set with stream off: used, and the caller stays SendMessage only" "$(envof "$PS_MTOFF" CONSOLE_PLAYGROUND_MAX_TURNS)+$(q "$PS_MTOFF" "$PS_RULES|.methods|join(\",\")")" "8+SendMessage"
psfail() { # psfail <description> <expected text in the error> <helm args>
  local d=$1 want=$2; shift 2
  eq "$d" "$(render_err "${RCDEMO[@]}" $GKAPI "$@" | /usr/bin/grep -c "$want")" 1
}
psfail "stream must be a boolean" "console.playground.stream must be true or false" --set-string console.playground.stream=yes
psfail "maxTurns=0 is refused with a clear message" "console.playground.maxTurns must be a whole number from 1 to 1000" --set console.playground.stream=true --set console.playground.maxTurns=0
psfail "maxTurns=1001 is refused" "console.playground.maxTurns must be a whole number from 1 to 1000" --set console.playground.stream=true --set console.playground.maxTurns=1001
psfail "maxTurns=1.5 is refused" "console.playground.maxTurns must be a whole number" --set console.playground.stream=true --set console.playground.maxTurns=1.5
psfail "maxTurns=many is refused" "console.playground.maxTurns must be a whole number" --set console.playground.stream=true --set-string console.playground.maxTurns=many
psfail "a bad streamMemoryLimit is refused" "console.playground.streamMemoryLimit must be" --set console.playground.stream=true --set-string console.playground.streamMemoryLimit=lots
psfail "stream without the playground is refused" "console.playground.stream needs console.playground.enabled=true" --set console.playground.enabled=false --set console.playground.stream=true
