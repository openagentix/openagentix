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
eq "off equals the shape before the feature: with the stream, maxTurns and streamMemoryLimit keys absent the render is byte-identical to the default" "$(helm template openagentix "$CHART" -n openagentix-system "${RCDEMO[@]}" $GKAPI --set console.playground.stream=null --set console.playground.maxTurns=null --set console.playground.streamMemoryLimit=null 2>&1 | shasum -a 256)" "$H_OFF"
eq "stream=null renders byte-identical to the default" "$(helm template openagentix "$CHART" -n openagentix-system "${RCDEMO[@]}" $GKAPI --set console.playground.stream=null 2>&1 | shasum -a 256)" "$H_OFF"
eq "off: the console caller has SendMessage only" "$(q "$PS_OFF" "$PS_RULES|.methods|join(\",\")")" SendMessage
eq "off: no stream env, no max turns env" "$(q "$PS_OFF" "$PS_CON|[.env[]|select(.name|test(\"PLAYGROUND_(STREAM|MAX_TURNS)\"))]|length")" 0
eq "off: the console memory limit is the chart's" "$(q "$PS_OFF" "$PS_CON|.resources.limits.memory")" 128Mi
eq "on: the console caller has SendMessage and SendStreamingMessage and not CancelTask" "$(q "$PS_ON" "$PS_RULES|.methods|join(\",\")")" "SendMessage,SendStreamingMessage"
eq "on: the console gets CONSOLE_PLAYGROUND_STREAM=1" "$(envof "$PS_ON" CONSOLE_PLAYGROUND_STREAM)" 1
eq "on: maxTurns defaults to 32" "$(envof "$PS_ON" CONSOLE_PLAYGROUND_MAX_TURNS)" 32
eq "on: the memory limit follows maxTurns (32 turns: 128Mi + 32 x 3Mi = 224Mi, rounded up to 256Mi) and the request stays" "$(q "$PS_ON" "$PS_CON|[.resources.limits.memory,.resources.requests.memory]|join(\",\")")" "256Mi,32Mi"
eq "on: the cpu limit is not touched" "$(q "$PS_ON" "$PS_CON|.resources.limits.cpu")" 250m
PS_MT=$(docs "${RCDEMO[@]}" $GKAPI --set console.playground.stream=true --set console.playground.maxTurns=64 --set console.playground.streamMemoryLimit=1Gi)
eq "maxTurns=64 and streamMemoryLimit=1Gi are used" "$(envof "$PS_MT" CONSOLE_PLAYGROUND_MAX_TURNS)+$(q "$PS_MT" "$PS_CON|.resources.limits.memory")" "64+1Gi"
eq "maxTurns=64 computes 128Mi + 64 x 3Mi = 320Mi" "$(q "$(docs "${RCDEMO[@]}" $GKAPI --set console.playground.stream=true --set console.playground.maxTurns=64)" "$PS_CON|.resources.limits.memory")" 320Mi
eq "maxTurns=1 computes 131Mi, rounded up to 192Mi" "$(q "$(docs "${RCDEMO[@]}" $GKAPI --set console.playground.stream=true --set console.playground.maxTurns=1)" "$PS_CON|.resources.limits.memory")" 192Mi
eq "a console limit above the computed one is kept" "$(q "$(docs "${RCDEMO[@]}" $GKAPI --set console.playground.stream=true --set console.resources.limits.memory=1Gi)" "$PS_CON|.resources.limits.memory")" 1Gi
eq "a console limit below the need is raised to the computed one" "$(q "$(docs "${RCDEMO[@]}" $GKAPI --set console.playground.stream=true --set console.resources.limits.memory=64Mi)" "$PS_CON|.resources.limits.memory")" 256Mi
PS_MTOFF=$(docs "${RCDEMO[@]}" $GKAPI --set console.playground.maxTurns=8)
eq "maxTurns set with stream off: used, and the caller stays SendMessage only" "$(envof "$PS_MTOFF" CONSOLE_PLAYGROUND_MAX_TURNS)+$(q "$PS_MTOFF" "$PS_RULES|.methods|join(\",\")")" "8+SendMessage"
psfail() { # psfail <description> <expected text in the error> <helm args>
  local d=$1 want=$2; shift 2
  eq "$d" "$(render_err "${RCDEMO[@]}" $GKAPI "$@" | /usr/bin/grep -c "$want")" 1
}
psfail "stream must be a boolean" "console.playground.stream must be true or false" --set-string console.playground.stream=yes
psfail "maxTurns=0 is refused with a clear message" "console.playground.maxTurns must be a whole number from 1 to 128" --set console.playground.stream=true --set console.playground.maxTurns=0
psfail "maxTurns=129 is refused" "console.playground.maxTurns must be a whole number from 1 to 128" --set console.playground.stream=true --set console.playground.maxTurns=129
psfail "maxTurns=1.5 is refused" "console.playground.maxTurns must be a whole number" --set console.playground.stream=true --set console.playground.maxTurns=1.5
psfail "maxTurns=many is refused" "console.playground.maxTurns must be a whole number" --set console.playground.stream=true --set-string console.playground.maxTurns=many
psfail "a bad streamMemoryLimit is refused" "console.playground.streamMemoryLimit must be" --set console.playground.stream=true --set-string console.playground.streamMemoryLimit=lots
psfail "stream without the playground is refused" "console.playground.stream needs console.playground.enabled=true" --set console.playground.enabled=false --set console.playground.stream=true
psfail "maxTurns=129 is above the bound and the message says so" "console.playground.maxTurns must be a whole number from 1 to 128" --set console.playground.stream=true --set console.playground.maxTurns=129
psfail "console replicas x maxTurns above the gate's in-flight limit is refused, with the numbers" "2 console replicas x 100 turns = 200 is more than 128 in flight x 1 gate replicas = 128" --set console.playground.stream=true --set console.playground.maxTurns=100 --set governance.a2a.replicas=1
psfail "more console replicas raise the need: 3 x 100 = 300 against 2 x 128 = 256" "3 console replicas x 100 turns = 300 is more than 128 in flight x 2 gate replicas = 256" --set console.playground.stream=true --set console.playground.maxTurns=100 --set console.replicas=3
eq "the gate's own limit counts: governance.a2a.maxInFlight=256 lets 2 x 100 through with one gate replica" "$([ -z "$(render_err "${RCDEMO[@]}" $GKAPI --set console.playground.stream=true --set console.playground.maxTurns=100 --set governance.a2a.replicas=1 --set governance.a2a.maxInFlight=256)" ] && echo rendered || echo failed)" rendered
eq "the default (2 console replicas x 32 turns against 2 gate replicas x 128) renders" "$([ -z "$(render_err "${RCDEMO[@]}" $GKAPI --set console.playground.stream=true)" ] && echo rendered || echo failed)" rendered
psfail "a streamMemoryLimit below the need is refused and names the number" "needs 224Mi" --set console.playground.stream=true --set console.playground.streamMemoryLimit=200Mi
echo "# console.trustedProxies and console.hsts"
TP_ENV() { q "$1" "$PS_CON|[.env[]|select(.name==\"$2\")|.value]|join(\",\")"; }
eq "trustedProxies and hsts null render byte-identical to the default" "$(helm template openagentix "$CHART" -n openagentix-system "${RCDEMO[@]}" $GKAPI --set 'console.trustedProxies=null' --set 'console.hsts=null' 2>&1 | shasum -a 256)" "$H_OFF"
eq "default: no CONSOLE_TRUSTED_PROXIES and no CONSOLE_HSTS" "$(TP_ENV "$PS_OFF" CONSOLE_TRUSTED_PROXIES)|$(TP_ENV "$PS_OFF" CONSOLE_HSTS)" "|"
TP_ON=$(docs "${RCDEMO[@]}" $GKAPI --set 'console.trustedProxies={10.244.0.0/16,192.0.2.7,fd00::/16}' --set console.hsts=true)
eq "trustedProxies is passed as a comma list" "$(TP_ENV "$TP_ON" CONSOLE_TRUSTED_PROXIES)" "10.244.0.0/16,192.0.2.7,fd00::/16"
eq "hsts=true sets CONSOLE_HSTS=1" "$(TP_ENV "$TP_ON" CONSOLE_HSTS)" 1
eq "trustedProxies changes no object other than the console Deployment" "$(diff <(echo "$PS_OFF" | jq -c '.[]|select(.kind!="Deployment" or .metadata.name!="openagentix-console")') <(echo "$TP_ON" | jq -c '.[]|select(.kind!="Deployment" or .metadata.name!="openagentix-console")') >/dev/null && echo same || echo different)" same
psfail "a trusted proxy that is not a CIDR is refused" "console.trustedProxies entry" --set 'console.trustedProxies={ingress}'
psfail "a prefix length above 32 is refused" "console.trustedProxies entry" --set 'console.trustedProxies={10.0.0.0/33}'
psfail "0.0.0.0/0 is refused (it trusts every address)" "console.trustedProxies entry" --set 'console.trustedProxies={0.0.0.0/0}'
psfail "::/0 is refused" "console.trustedProxies entry" --set 'console.trustedProxies={::/0}'
psfail "an IPv4 octet above 255 is refused" "console.trustedProxies entry" --set 'console.trustedProxies={999.1.1.1}'
psfail "a lone colon is refused" "console.trustedProxies entry" --set 'console.trustedProxies={:}'
psfail "three colons in a row are refused" "console.trustedProxies entry" --set 'console.trustedProxies={2001:::1}'
psfail "an IPv4-mapped IPv6 range is refused (it never matches)" "console.trustedProxies entry" --set 'console.trustedProxies={::ffff:10.0.0.0/104}'
psfail "an IPv4 range shorter than /8 is refused" "console.trustedProxies entry" --set 'console.trustedProxies={0.0.0.0/1}'
psfail "an IPv6 range shorter than /16 is refused" "console.trustedProxies entry" --set 'console.trustedProxies={fe00::/8}'
eq "narrow entries are accepted (/8, /32, a host, /16 IPv6, /128)" "$([ -z "$(render_err "${RCDEMO[@]}" $GKAPI --set 'console.trustedProxies={10.0.0.0/8,192.0.2.7/32,198.51.100.4,2001:db8::/32,fd00::5/128,::1}')" ] && echo rendered || echo failed)" rendered
# One shared list with the console Go test: accepted by both or refused by both.
TPLIST="$(dirname "${BASH_SOURCE[0]}")/../../../services/console/internal/config/testdata/trusted-proxies.txt"
while read -r verb entry; do
  case "$verb" in accept|refuse) ;; *) continue ;; esac
  if [ "$verb" = refuse ]; then
    psfail "shared list: $entry is refused" "console.trustedProxies entry" --set-json "console.trustedProxies=[\"$entry\"]"
  else
    eq "shared list: $entry is accepted" "$(render_err "${RCDEMO[@]}" $GKAPI --set-json "console.trustedProxies=[\"$entry\"]" | /usr/bin/grep -c 'console.trustedProxies')" 0
  fi
done < "$TPLIST"
psfail "a comma inside an entry is refused" "console.trustedProxies entry" --set 'console.trustedProxies={10.0.0.0/8\,11.0.0.0/8}'
psfail "a string instead of a list is refused" "console.trustedProxies must be a list" --set-string console.trustedProxies=10.0.0.0/8
psfail "more than 64 entries are refused" "console.trustedProxies has more than 64" --set "console.trustedProxies={$(for i in $(seq 1 65); do printf '10.0.%d.0/24,' "$i"; done | sed 's/,$//')}"
psfail "hsts must be true or false" "console.hsts must be true or false" --set-string console.hsts=yes

# console.ingressNamespaces (ADR 0007 Amendment 3, note of 2026-12-10): the namespaces whose pods may reach the console on 8080, so an ingress controller can.
echo "# console.ingressNamespaces: the console policy for an ingress controller"
IN_POL='.[]|select(.kind=="NetworkPolicy" and .metadata.name=="openagentix-console")|.spec.ingress'
eq "ingressNamespaces null renders byte-identical to the default" "$(helm template openagentix "$CHART" -n openagentix-system "${RCDEMO[@]}" $GKAPI --set 'console.ingressNamespaces=null' 2>&1 | shasum -a 256)" "$H_OFF"
eq "default: the console policy admits no ingress" "$(q "$PS_OFF" "$IN_POL|tostring")" '[]'
IN_ON=$(docs "${RCDEMO[@]}" $GKAPI --set 'console.ingressNamespaces={ingress-nginx}')
eq "one namespace: the console policy admits that namespace on 8080 only" "$(q "$IN_ON" "$IN_POL|map(.ports|=map([.protocol,.port]))|tostring")" '[{"from":[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"ingress-nginx"}}}],"ports":[["TCP",8080]]}]'
IN_TWO=$(docs "${RCDEMO[@]}" $GKAPI --set 'console.ingressNamespaces={ingress-nginx,edge}')
eq "two namespaces: two from entries in one rule" "$(q "$IN_TWO" "$IN_POL|length") $(q "$IN_TWO" "$IN_POL|.[0].from|map(.namespaceSelector.matchLabels[\"kubernetes.io/metadata.name\"])|join(\",\")")" "1 ingress-nginx,edge"
eq "the console policy egress does not change" "$(q "$IN_ON" '.[]|select(.kind=="NetworkPolicy" and .metadata.name=="openagentix-console")|.spec.egress|tostring')" "$(q "$PS_OFF" '.[]|select(.kind=="NetworkPolicy" and .metadata.name=="openagentix-console")|.spec.egress|tostring')"
psfail "a namespace name with a slash is refused" "console.ingressNamespaces entry" --set 'console.ingressNamespaces={a/b}'
psfail "an upper case namespace name is refused" "console.ingressNamespaces entry" --set 'console.ingressNamespaces={Ingress}'
psfail "a string instead of a list is refused" "console.ingressNamespaces must be a list" --set-string console.ingressNamespaces=ingress-nginx
psfail "a 64 character namespace name is refused" "console.ingressNamespaces entry" --set "console.ingressNamespaces={$(printf 'a%.0s' $(seq 1 64))}"
eq "a 63 character namespace name is accepted" "$([ -z "$(render_err "${RCDEMO[@]}" $GKAPI --set "console.ingressNamespaces={$(printf 'a%.0s' $(seq 1 63))}")" ] && echo rendered || echo failed)" rendered
psfail "an empty namespace name is refused" "console.ingressNamespaces entry" --set 'console.ingressNamespaces={""}'
psfail "a star (every namespace) is refused" "console.ingressNamespaces entry" --set 'console.ingressNamespaces={*}'
