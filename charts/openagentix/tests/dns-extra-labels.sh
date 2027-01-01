#!/usr/bin/env bash
# Chart tests of ADR 0006 Amendment 7 (issue #387): networkPolicy.dnsExtraPodLabels, extra DNS pods in kube-system chosen by label.
# Sourced by run.sh after dns-extra.sh (it shares eq, q, docs, render_err and the variables CHART, RC, DXA, DXV, DXK, dh256). Every check was written before the chart code and failed first.
# Why a selector: on GKE Dataplane V2 an ipBlock rule did not match traffic to the node-local-dns pods; a namespace and pod selector did.
echo "# DNS extra pod labels (issue #387): networkPolicy.dnsExtraPodLabels, empty by default"
DLV='networkPolicy.dnsExtraPodLabels=[{"k8s-app":"node-local-dns"}]'
eq "default: dnsExtraPodLabels is an empty list" "$(yq -c '.networkPolicy.dnsExtraPodLabels' "$CHART/values.yaml")" '[]'
eq "default render = render with the value empty" "$(dh256 --set-json 'networkPolicy.dnsExtraPodLabels=[]')" "$(dh256)"
eq "full demo render = render with the value empty" "$(dh256 "${DXA[@]}" --set-json 'networkPolicy.dnsExtraPodLabels=[]')" "$(dh256 "${DXA[@]}")"

DLHAS='[.spec.egress[]?|select(any(.ports[]?; .port==53 or .port==5353))]|length>0'
# an extra selector rule: only selector peers in kube-system, the labels asked for, ports UDP 53 and TCP 53 and nothing else
DLEXTRA='[.spec.egress[]?|select((.to|length)==1 and (.to[0]|has("ipBlock")|not) and .to[0].namespaceSelector==({matchLabels:{"kubernetes.io/metadata.name":"kube-system"}}) and .to[0].podSelector==({matchLabels:{"k8s-app":"node-local-dns"}}) and ([.ports[]|[.protocol,.port]]|sort)==[["TCP",53],["UDP",53]])]|length'
DLOFF=$(docs "${DXA[@]}")
DLON=$(docs "${DXA[@]}" --set-json "$DLV")
eq "the renders are not empty (a failed render would make every check below pass by accident)" "$(q "$DLOFF" '[.[]|select(.kind=="NetworkPolicy")]|length>5')/$(q "$DLON" '[.[]|select(.kind=="NetworkPolicy")]|length>5')" "true/true"
DLNAMES='notify-egress,openagentix-console,openagentix-control-plane,openagentix-schedules-egress,openagentix-vmcp-egress-disputes'
eq "on: the five policies with a DNS rule are still the same" "$(q "$DLON" '[.[]|select(.kind=="NetworkPolicy" and ('"$DLHAS"'))|.metadata.name]|sort|join(",")')" "$DLNAMES"
eq "on: every policy with a DNS rule has the selector rule" "$(q "$DLON" '[.[]|select(.kind=="NetworkPolicy" and ('"$DLHAS"') and (('"$DLEXTRA"')!=1))|.metadata.name]|join(",")')" ""
eq "on: the kube-dns rule of the console is still there" "$(q "$DLON" '.[]|select(.kind=="NetworkPolicy" and .metadata.name=="openagentix-console")|[.spec.egress[]|select(any(.to[]?; .podSelector.matchLabels["k8s-app"]=="kube-dns"))]|length')" 1
# the broker rules of Agent Kourier are a JSON string in a ConfigMap; the selector rule in it is taken out the same way (checked on its own below)
DLSEL='any(.to[]?; .podSelector.matchLabels["k8s-app"]=="node-local-dns")'
DLN='[.[]|if .kind=="NetworkPolicy" and (.spec|has("egress")) then .spec.egress=([.spec.egress[]?|select('"$DLSEL"'|not)]) else . end|walk(if type=="object" and has("brokerEgress") and (.brokerEgress|type)=="string" then .brokerEgress=(.brokerEgress|fromjson|map(select('"$DLSEL"'|not))|tojson) else . end)]|tojson'
eq "on: nothing but the selector rules differs from the off render" "$(q "$DLON" "$DLN" | shasum -a 256)" "$(q "$DLOFF" "$DLN" | shasum -a 256)"
# both values together: one rule, ipBlock peers and selector peers
DLBOTH=$(docs "${DXA[@]}" --set-json "$DLV" --set 'networkPolicy.dnsExtraCIDRs={169.254.20.10/32}')
eq "both values: the console has one extra rule with both kinds of peer" "$(q "$DLBOTH" '.[]|select(.kind=="NetworkPolicy" and .metadata.name=="openagentix-console")|[.spec.egress[]|select(any(.to[]?; has("ipBlock")) and any(.to[]?; has("podSelector") and .podSelector.matchLabels["k8s-app"]=="node-local-dns"))|[.ports[]|.port]|sort]|tojson')" '[[53,53]]'
# OpenShift: the value is the same on any platform; the extra rule is port 53 only
DLOS=$(docs "${DXA[@]}" --set platform=openshift --set-json "$DLV")
eq "on, openshift: every policy with a DNS rule has the selector rule" "$(q "$DLOS" '[.[]|select(.kind=="NetworkPolicy" and ('"$DLHAS"') and (('"$DLEXTRA"')!=1))|.metadata.name]|join(",")')" ""
# Agent Kourier's broker egress
dlbe() { docs "${DXK[@]}" | jq -c '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-channels")|.data.brokerEgress|fromjson|[.[]|select(any(.ports[]?; .port==53))]|length'; }
eq "channels: one DNS rule in the broker egress by default is not there with no extra" "$(dlbe)" 0
eq "channels: the broker egress gets the selector rule (port 53 only)" "$(docs "${DXK[@]}" --set-json "$DLV" | jq -c '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-channels")|.data.brokerEgress|fromjson|[.[]|select(any(.to[]?; .podSelector.matchLabels["k8s-app"]=="node-local-dns"))|[.ports[]|"\(.protocol)/\(.port)"]|sort]')" '[["TCP/53","UDP/53"]]'

echo "# DNS extra pod labels: render-time failures"
dlfail() { local d=$1 v=$2; eq "$d" "$(render_err "${DXA[@]}" --set-json "networkPolicy.dnsExtraPodLabels=$v" | /usr/bin/grep -cF -- "networkPolicy.dnsExtraPodLabels")" 1; }
dlfail "a value that is not a list is refused" '"k8s-app=node-local-dns"'
dlfail "an entry that is not a map is refused" '["node-local-dns"]'
dlfail "an empty map is refused (it would select every pod of kube-system)" '[{}]'
dlfail "a label value that is not a string is refused" '[{"k8s-app":5}]'
dlfail "an empty label value is refused" '[{"k8s-app":""}]'
dlfail "an entry twice is refused" '[{"k8s-app":"node-local-dns"},{"k8s-app":"node-local-dns"}]'
dlfail "more than 4 entries are refused" '[{"a":"1"},{"a":"2"},{"a":"3"},{"a":"4"},{"a":"5"}]'
dlfail "more than 3 labels in an entry are refused" '[{"a":"1","b":"2","c":"3","d":"4"}]'
# Kubernetes label syntax: key = optional DNS-subdomain prefix (max 253) + "/" + name; name and value max 63 chars, alphanumeric at both ends; value non-empty here
dlfail "an empty key is refused" '[{"":"x"}]'
dlfail "a key with a space is refused" '[{"a b":"x"}]'
dlfail "a key with two slashes is refused" '[{"a/b/c":"x"}]'
dlfail "a key with a quote is refused" '[{"a\"b":"x"}]'
dlfail "a key that starts with a dash is refused" '[{"-a":"x"}]'
dlfail "a key name above 63 characters is refused" "[{\"$(printf 'a%.0s' $(seq 1 64))\":\"x\"}]"
dlfail "a key prefix above 253 characters is refused" "[{\"$(printf 'a%.0s' $(seq 1 254))/name\":\"x\"}]"
dlfail "a key prefix with upper case is refused" '[{"Example.com/name":"x"}]'
dlfail "a key with an empty name is refused" '[{"example.com/":"x"}]'
dlfail "a value with a space is refused" '[{"k8s-app":"a b"}]'
dlfail "a value with a newline is refused" '[{"k8s-app":"a\nb"}]'
dlfail "a value with a quote is refused" '[{"k8s-app":"a\"b"}]'
dlfail "a value that ends with a dash is refused" '[{"k8s-app":"a-"}]'
dlfail "a value above 63 characters is refused" "[{\"k8s-app\":\"$(printf 'a%.0s' $(seq 1 64))\"}]"
dlfail "a value of 100000 characters is refused" "[{\"k8s-app\":\"$(head -c 100000 /dev/zero | tr '\0' a)\"}]"
for ok in '[{"k8s-app":"node-local-dns"}]' '[{"example.com/name":"a_b.c-d"}]' '[{"a":"A"}]' "[{\"k8s-app\":\"$(printf 'a%.0s' $(seq 1 63))\"}]"; do
  eq "valid labels render: ${ok:0:50}" "$([ -z "$(render_err --set-json "networkPolicy.dnsExtraPodLabels=$ok")" ] && echo rendered || echo failed)" rendered
done
eq "a bad value fails the render even when nothing uses it (default values)" "$(render_err --set-json 'networkPolicy.dnsExtraPodLabels=[{}]' | /usr/bin/grep -cF networkPolicy.dnsExtraPodLabels)" 1
eq "a valid entry renders" "$([ -z "$(render_err "${DXA[@]}" --set-json "$DLV")" ] && echo rendered || echo failed)" rendered

echo "# hack/gke/values-nodelocal-dns.yaml sets the selector (issue #387)"
GKV="$REPO/hack/gke/values-nodelocal-dns.yaml"
eq "the GKE values file names the node-local-dns pods" "$(yq -c '.networkPolicy.dnsExtraPodLabels' "$GKV")" '[{"k8s-app":"node-local-dns"}]'
eq "the GKE values file does not set dnsExtraCIDRs (an ipBlock did not work on Dataplane V2)" "$(yq -c '.networkPolicy.dnsExtraCIDRs // []' "$GKV")" '[]'
eq "the GKE values file renders with the chart and every DNS rule has the selector rule" "$(q "$(docs "${DXA[@]}" -f "$GKV")" '[.[]|select(.kind=="NetworkPolicy" and ('"$DLHAS"') and (('"$DLEXTRA"')!=1))|.metadata.name]|join(",")')" ""
