#!/usr/bin/env bash
# Chart tests of ADR 0006 Amendment (issue #387): networkPolicy.dnsExtraCIDRs, extra DNS destinations for clusters that answer DNS from a node-local address (NodeLocal DNSCache).
# Sourced by run.sh (it shares eq, q, count, docs, render_err and the variables CHART, REPO, RC, RCDEMO, GKAPI). Every check was written before the chart code and failed first.
echo "# DNS extra CIDRs (issue #387): networkPolicy.dnsExtraCIDRs, empty by default"
DXV="$(dirname "$0")/.dx-values.yaml"
# One render in which every NetworkPolicy of the chart that has a DNS rule exists: console, control plane, notify, schedules and the vMCPs of an endpoint group.
cat > "$DXV" <<YAML
controlPlane:
  enabled: true
  apiServerCIDRs: [172.18.0.0/24]
mcp:
  endpoints:
    - name: records
      url: http://records.records-ns.svc.cluster.local:8080/mcp
      group: disputes
      auth:
        header: {name: Authorization, secret: {name: records-mcp-auth, key: value}}
      ingress:
        podSelector: {app: records}
        port: 8080
  profiles:
    - name: disputes
      codeMode: false
      tools:
        records: [get_case]
    - name: lookup
      codeMode: true
      tools:
        osv: [query_vulnerability, get_vulnerability]
        knowledge: [kb_search]
YAML
DXA=("${RCDEMO[@]}" $GKAPI -f "$DXV")
DXCIDRS='networkPolicy.dnsExtraCIDRs={169.254.20.10/32,fd00:10::a/128}'
dh256() { helm template openagentix "$CHART" -n openagentix-system "$@" 2>&1 | shasum -a 256; }

eq "default: dnsExtraCIDRs is an empty list" "$(yq -c '.networkPolicy.dnsExtraCIDRs' "$CHART/values.yaml")" '[]'
eq "default render = render with the value empty" "$(dh256 --set-json 'networkPolicy.dnsExtraCIDRs=[]')" "$(dh256)"
eq "quick start render = render with the value empty" "$(dh256 -f "$RC/quickstart/values.yaml" --set-json 'networkPolicy.dnsExtraCIDRs=[]')" "$(dh256 -f "$RC/quickstart/values.yaml")"
eq "full demo render = render with the value empty" "$(dh256 "${DXA[@]}" --set-json 'networkPolicy.dnsExtraCIDRs=[]')" "$(dh256 "${DXA[@]}")"

# A DNS rule is an egress rule that has port 53 or 5353 (OpenShift). An extra rule has only ipBlock peers, no "except", ports UDP 53 and TCP 53 and nothing else.
DXHAS='[.spec.egress[]?|select(any(.ports[]?; .port==53 or .port==5353))]|length>0'
DXEXTRA='[.spec.egress[]?|select((.to|length)>0 and all(.to[]; has("ipBlock") and (.ipBlock|has("except")|not)) and ([.ports[]|[.protocol,.port]]|sort)==[["TCP",53],["UDP",53]] and ([.to[].ipBlock.cidr]|sort)==["169.254.20.10/32","fd00:10::a/128"])]|length'
DXOFF=$(docs "${DXA[@]}")
DXON=$(docs "${DXA[@]}" --set "$DXCIDRS")
DXNAMES='notify-egress,openagentix-console,openagentix-control-plane,openagentix-schedules-egress,openagentix-vmcp-egress-disputes'
eq "off: the policies with a DNS rule are the five of the chart" "$(q "$DXOFF" '[.[]|select(.kind=="NetworkPolicy" and ('"$DXHAS"'))|.metadata.name]|sort|join(",")')" "$DXNAMES"
eq "off: no egress rule has an ipBlock peer on port 53" "$(q "$DXOFF" '[.[]|select(.kind=="NetworkPolicy")|.spec.egress[]?|select(any(.ports[]?; .port==53) and any(.to[]?; has("ipBlock")))]|length')" 0
eq "on: the same five policies have a DNS rule" "$(q "$DXON" '[.[]|select(.kind=="NetworkPolicy" and ('"$DXHAS"'))|.metadata.name]|sort|join(",")')" "$DXNAMES"
eq "on: no policy has a DNS rule without the extra destinations" "$(q "$DXON" '[.[]|select(.kind=="NetworkPolicy" and ('"$DXHAS"') and (('"$DXEXTRA"')!=1))|.metadata.name]|join(",")')" ""
eq "on: the extra rules allow port 53 and no other port" "$(q "$DXON" '[.[]|select(.kind=="NetworkPolicy")|.spec.egress[]?|select(any(.to[]?; has("ipBlock") and (.ipBlock.cidr=="169.254.20.10/32")))|[.ports[]|.port]|sort]|unique|tojson')" '[[53,53]]'
eq "on: the kube-dns rule of the console is still there" "$(q "$DXON" '.[]|select(.kind=="NetworkPolicy" and .metadata.name=="openagentix-console")|[.spec.egress[]|select(any(.to[]?; .podSelector.matchLabels["k8s-app"]=="kube-dns"))]|length')" 1
# the catalog of the control plane (and the checksum of it on the Deployment) is the one other thing that follows the value, for container agents
# The Kourier broker rules are carried as a JSON string in an annotation-like field (brokerEgress); the extra DNS rule in it is taken out the same way (checked on its own below).
DXN='[.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog"|not)|if .kind=="Deployment" then del(.spec.template.metadata.annotations["checksum/catalog"]) else . end|walk(if type=="object" and has("brokerEgress") and (.brokerEgress|type)=="string" then .brokerEgress=(.brokerEgress|fromjson|map(select(any(.to[]?; has("ipBlock") and (.ipBlock.cidr=="169.254.20.10/32"))|not))|tojson) else . end)'
eq "on: nothing but the extra DNS rules differs from the off render" "$(q "$DXON" "$DXN"'|if .kind=="NetworkPolicy" and (.spec|has("egress")) then .spec.egress=([.spec.egress[]?|select(any(.to[]?; has("ipBlock") and (.ipBlock.cidr=="169.254.20.10/32"))|not)]) else . end]|tojson' | shasum -a 256)" "$(q "$DXOFF" "$DXN"']|tojson' | shasum -a 256)"
# OpenShift: the DNS pods listen on 5353; the node-local address is on 53 (the extra rule is still port 53 only)
DXOS=$(docs "${DXA[@]}" --set platform=openshift --set "$DXCIDRS")
eq "on, openshift: the policies with a DNS rule are the same and all have the extra destinations" "$(q "$DXOS" '[.[]|select(.kind=="NetworkPolicy" and ('"$DXHAS"') and (('"$DXEXTRA"')!=1))|.metadata.name]|join(",")')" ""
# the controller's catalog carries the value for the per-agent NetworkPolicy of container agents
DXCA=(-f "$DXV" --set governance.a2a.enabled=true --set controlPlane.containerAgents.enabled=true --set 'controlPlane.policy.allowedRuntimes={builtin,container}' --set 'controlPlane.policy.runtimes.container.images={registry.local/oa/}')
dxcat() { docs "${DXCA[@]}" "$@" | jq -r '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-control-plane-catalog")|.data["catalog.json"]' | jq -c '.runtime.container.dnsExtraCIDRs'; }
eq "catalog: no dnsExtraCIDRs for container agents by default" "$(dxcat)" null
eq "catalog: dnsExtraCIDRs follows the value" "$(dxcat --set "$DXCIDRS")" '["169.254.20.10/32","fd00:10::a/128"]'

# Agent Kourier's own policy has a DNS rule for the cluster DNS pods only; the chart hands it the extra rule in brokerEgress
DXK=(--api-versions=agentkourier.dev/v1alpha1 -f "$RC/channels/demo-values.yaml")
dxbe() { docs "${DXK[@]}" "$@" | jq -c '.[]|select(.kind=="ConfigMap" and .metadata.name=="openagentix-channels")|.data.brokerEgress|fromjson|[.[]|select(any(.ports[]?; .port==53))]|map([(.to|map(.ipBlock.cidr)|join(",")),([.ports[]|"\(.protocol)/\(.port)"]|sort|join(","))])'; }
eq "channels: no DNS rule in the broker egress by default" "$(dxbe)" '[]'
eq "channels: the broker egress gets the extra DNS rule (port 53 only)" "$(dxbe --set "$DXCIDRS")" '[["169.254.20.10/32,fd00:10::a/128","TCP/53,UDP/53"]]'

echo "# DNS extra CIDRs: render-time failures"
dxfail() { local d=$1 v=$2 s=$3; eq "$d" "$(render_err "${DXA[@]}" --set-json "networkPolicy.dnsExtraCIDRs=$v" | /usr/bin/grep -cF -- "$s")" 1; }
dxfail "not an address is refused" '["not-a-cidr"]' "networkPolicy.dnsExtraCIDRs"
dxfail "an address without a prefix length is refused" '["169.254.20.10"]' "networkPolicy.dnsExtraCIDRs"
dxfail "a prefix length above 32 is refused" '["10.0.0.0/33"]' "networkPolicy.dnsExtraCIDRs"
dxfail "an octet above 255 is refused" '["300.1.1.1/24"]' "networkPolicy.dnsExtraCIDRs"
dxfail "0.0.0.0/0 is refused" '["0.0.0.0/0"]' "must not be 0.0.0.0/0"
dxfail "::/0 is refused" '["::/0"]' "must not be 0.0.0.0/0"
dxfail "any /0 prefix is refused" '["10.0.0.0/0"]' "must not be 0.0.0.0/0"
dxfail "a list entry that is not a string is refused" '[5]' "networkPolicy.dnsExtraCIDRs"
dxfail "a value that is not a list is refused" '"169.254.20.10/32"' "networkPolicy.dnsExtraCIDRs"
dxfail "an IPv6 prefix above 128 is refused" '["fd00::/129"]' "networkPolicy.dnsExtraCIDRs"
eq "a bad value fails the render even when nothing uses it (default values)" "$(render_err --set-json 'networkPolicy.dnsExtraCIDRs=["garbage"]' | /usr/bin/grep -cF networkPolicy.dnsExtraCIDRs)" 1
eq "a valid IPv4 and a valid IPv6 CIDR render" "$([ -z "$(render_err "${DXA[@]}" --set "$DXCIDRS")" ] && echo rendered || echo failed)" rendered

# Against main: with the value unset, the renders must be byte for byte those of main (OA_BASELINE_CHART, see servers-namespace.sh for how to make the copy).
echo "# DNS extra CIDRs: the vectors shared with the Go loader (charts/openagentix/tests/dns-extra-vectors.txt)"
# A throwaway chart that holds only the helper, so each vector costs one small render. The helper reads .Values.networkPolicy.dnsExtraCIDRs and nothing else.
DXT=$(mktemp -d)
mkdir -p "$DXT/templates"
printf 'apiVersion: v2\nname: dxvec\nversion: 0.0.1\n' > "$DXT/Chart.yaml"
cp "$CHART/templates/_helpers.tpl" "$DXT/templates/_helpers.tpl"
printf '{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"x"},"data":{"v":{{ include "oa.dnsExtraCIDRs" . | quote }}}}\n' > "$DXT/templates/t.yaml"
DXVEC="$(dirname "$0")/dns-extra-vectors.txt"
DXBAD=""; DXN=0
while IFS=$'\t' read -r verdict value; do
  case "$verdict" in ''|'#'*) continue;; esac
  case "$verdict" in ok|bad) json=$(jq -cn --arg v "$value" '[$v]');; listok|listbad) json=$value;; *) DXBAD="$DXBAD [unknown verdict $verdict]"; continue;; esac
  DXN=$((DXN+1))
  if helm template x "$DXT" --set-json "networkPolicy.dnsExtraCIDRs=$json" >/dev/null 2>&1; then got=ok; else got=bad; fi
  want=${verdict#list}
  [ "$got" = "$want" ] || DXBAD="$DXBAD [$verdict '$value': the chart says $got]"
done < "$DXVEC"
rm -rf "$DXT"
eq "every shared vector gets the same verdict from the chart as from the Go loader's file (read $DXN)" "$DXBAD" ""
eq "the vectors file is not empty" "$([ "$DXN" -ge 50 ] && echo yes || echo no)" yes

echo "# DNS extra CIDRs: the render without the value is the render of main (golden)"
# Every DNS rule is a NetworkPolicy, so the claim "with the value unset nothing changes" is: the NetworkPolicy objects of these renders have not changed since main before
# this feature. The golden hashes were made from main's chart (git archive of the commit before the change) and are kept by OA_UPDATE_GOLDEN=1 when a NetworkPolicy changes
# for another reason. Quick start and the full demo with container agents are the two renders that carry every DNS rule.
DXG="$(dirname "$0")/golden/dns-extra-networkpolicies.sha256"
dnp() { docs "$@" | jq -S '[.[]|select(.kind=="NetworkPolicy")]|sort_by(.metadata.namespace,.metadata.name)' | shasum -a 256 | cut -d' ' -f1; }
DXCT=(--set controlPlane.containerAgents.enabled=true --set 'controlPlane.policy.allowedRuntimes={builtin,container}' --set 'controlPlane.policy.runtimes.container.images={registry.local/oa/}')
DXNOW="default $(dnp)
quickstart $(dnp -f "$RC/quickstart/values.yaml")
demo-container-agents $(dnp "${RCDEMO[@]}" $GKAPI "${DXCT[@]}")"
if [ "${OA_UPDATE_GOLDEN:-0}" = 1 ]; then mkdir -p "$(dirname "$DXG")"; printf '%s\n' "$DXNOW" > "$DXG"; echo "  golden written: $DXG"; fi
eq "NetworkPolicy objects of the default, quick start and full demo renders equal the golden (made from main)" "$DXNOW" "$(cat "$DXG" 2>/dev/null)"

if [ -n "${OA_BASELINE_CHART:-}" ]; then
  bh() { local c=$1; shift; helm template openagentix "$c" -n openagentix-system "$@" 2>&1 | shasum -a 256; }
  eq "default render is byte for byte the render of the baseline chart (OA_BASELINE_CHART)" "$(bh "$CHART")" "$(bh "$OA_BASELINE_CHART")"
  eq "full demo with container agents is byte for byte the render of the baseline chart (OA_BASELINE_CHART)" "$(bh "$CHART" "${RCDEMO[@]}" $GKAPI "${DXCT[@]}")" "$(bh "$OA_BASELINE_CHART" "${RCDEMO[@]}" $GKAPI "${DXCT[@]}")"
fi
# shellcheck source=charts/openagentix/tests/dns-extra-labels.sh
. "$(dirname "$0")/dns-extra-labels.sh"   # ADR 0006 Amendment 7: networkPolicy.dnsExtraPodLabels (issue #387); needs DXV, so it runs before the rm below
rm -f "$DXV"
