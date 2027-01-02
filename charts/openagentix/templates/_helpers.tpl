{{- define "oa.labels" -}}
app.kubernetes.io/part-of: openagentix
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/instance: {{ .Release.Name }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
{{- end -}}

{{/* Base URL of the model gateway as seen from kagent sandboxes (FQDN: sandboxes do not apply search domains). */}}
{{- define "oa.gatewayBaseUrl" -}}
{{- if .Values.kagent.gatewayBaseUrl -}}{{ .Values.kagent.gatewayBaseUrl }}
{{- else -}}http://{{ .Values.gateway.name }}.{{ .Values.gateway.namespace }}.svc.cluster.local{{ if ne (int .Values.gateway.port) 80 }}:{{ .Values.gateway.port }}{{ end }}/v1
{{- end -}}
{{- end -}}

{{- define "oa.modelConfigName" -}}
{{- default (printf "gateway-%s" .name) .modelConfigName -}}
{{- end -}}

{{- define "oa.virtualKeySecret" -}}
{{- default (printf "%s-virtual-key" .name) .virtualKeySecret -}}
{{- end -}}

{{/* Tool names of the knowledge base as the vMCP exposes them: <prefix of the entry><kb tool>. JSON list. */}}
{{- define "oa.knowledgeTools" -}}
{{- $pfx := replace "{workload}" .Values.knowledge.mcp.entryName .Values.mcp.virtual.prefixFormat -}}
{{- $l := list (printf "%skb_search" $pfx) (printf "%skb_get_document" $pfx) (printf "%skb_list_collections" $pfx) -}}
{{- if .Values.knowledge.kb.graph.enabled }}{{ $l = concat $l (list (printf "%skb_graph_search" $pfx) (printf "%skb_graph_entity" $pfx) (printf "%skb_graph_paths" $pfx)) }}{{ end -}}
{{- /* ADR 0030: the schema tool comes last, so the positions of the other names do not move */ -}}
{{- if and .Values.knowledge.kb.graph.enabled ((.Values.knowledge.kb.graph.schemas | default dict).enabled) }}{{ $l = append $l (printf "%skb_graph_schema" $pfx) }}{{ end -}}
{{- $l | toJson -}}
{{- end -}}

{{- define "oa.knowledgeAgentPrompt" -}}
{{- $t := include "oa.knowledgeTools" . | fromJsonArray -}}
{{- $p := .Values.knowledge.agentPrompt | replace "{search}" (index $t 0) | replace "{get}" (index $t 1) -}}
{{- if .Values.knowledge.kb.graph.enabled }}{{ $p = printf "%s\n%s" (trim $p) (.Values.knowledge.kb.graph.agentPrompt | replace "{graph_search}" (index $t 3) | replace "{graph_entity}" (index $t 4) | replace "{graph_paths}" (index $t 5) | replace "{get}" (index $t 1) | trim) }}{{ end -}}
{{- $p -}}
{{- end -}}

{{/* "true" when at least one agent has long-term memory enabled (and kagent is deployed). */}}
{{- define "oa.memoryEnabled" -}}
{{- $on := false -}}
{{- if .Values.kagent.enabled }}{{ range .Values.agents }}{{ if and .memory .memory.enabled }}{{ $on = true }}{{ end }}{{ end }}{{ end -}}
{{- if $on -}}true{{- end -}}
{{- end -}}

{{/* Gateway base URL for the embedding ModelConfig: same gateway, different (alias) Service name, so a different origin. */}}
{{- define "oa.memoryBaseUrl" -}}
http://{{ .Values.memory.gatewayAlias }}.{{ .Values.gateway.namespace }}.svc.cluster.local{{ if ne (int .Values.gateway.port) 80 }}:{{ .Values.gateway.port }}{{ end }}/v1
{{- end -}}

{{/* JSON list: the distinct Secrets named by channels.connections[], sorted. */}}
{{- define "oa.channelSecrets" -}}
{{- $s := list -}}{{- range .Values.channels.connections }}{{ $s = append $s .existingSecret }}{{ end -}}
{{- if include "oa.a2aGateOn" . }}{{ range .Values.channels.bindings }}{{ $s = append $s (printf "a2a-key-%s" .name) }}{{ end }}{{ end -}}
{{- $s | uniq | sortAlpha | toJson -}}
{{- end -}}

{{/* Fails the render when .cron is not a 5-field cron expression (minute hour day-of-month month day-of-week) with in-range
numbers, month/weekday names, ranges, steps and lists. The API server validates again when the CronJob is applied. */}}
{{- define "oa.validateCron" -}}
{{- $fields := regexSplit "\\s+" (trim .cron) -1 -}}
{{- if ne (len $fields) 5 -}}{{ fail (printf "schedule %q: schedule %q must have 5 fields (minute hour day-of-month month day-of-week)" .name .cron) }}{{- end -}}
{{- $min := list 0 0 1 1 0 -}}
{{- $max := list 59 23 31 12 7 -}}
{{- $names := list "" "" "" "jan feb mar apr may jun jul aug sep oct nov dec" "sun mon tue wed thu fri sat" -}}
{{- range $i, $f := $fields -}}
{{- range $e := splitList "," $f -}}
{{- if not (regexMatch "^(\\*|([0-9]+|[A-Za-z]{3})(-([0-9]+|[A-Za-z]{3}))?)(/[1-9][0-9]*)?$" $e) -}}{{ fail (printf "schedule %q: field %d (%q) of schedule %q is not valid cron syntax" $.name (add $i 1) $e $.cron) }}{{- end -}}
{{- $base := regexReplaceAll "/.*$" $e "" -}}
{{- range $n := regexFindAll "[0-9]+" $base -1 -}}
{{- if or (lt (int $n) (index $min $i)) (gt (int $n) (index $max $i)) -}}{{ fail (printf "schedule %q: %s in schedule %q is out of range %d-%d for field %d" $.name $n $.cron (index $min $i) (index $max $i) (add $i 1)) }}{{- end -}}
{{- end -}}
{{- range $w := regexFindAll "[A-Za-z]+" $base -1 -}}
{{- if not (has (lower $w) (splitList " " (index $names $i))) -}}{{ fail (printf "schedule %q: %q is not valid in field %d of schedule %q" $.name $w (add $i 1) $.cron) }}{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* Tool names of the notify service as the vMCP exposes them: <prefix of the entry><service tool>. JSON list. */}}
{{- define "oa.notifyTools" -}}
{{- $pfx := replace "{workload}" .Values.notify.mcp.entryName .Values.mcp.virtual.prefixFormat -}}
{{- list (printf "%snotify_send" $pfx) (printf "%snotify_list_destinations" $pfx) | toJson -}}
{{- end -}}

{{- define "oa.notifyAgentPrompt" -}}
{{- $t := include "oa.notifyTools" . | fromJsonArray -}}
{{- .Values.notify.agentPrompt | replace "{send}" (index $t 0) | replace "{list}" (index $t 1) -}}
{{- end -}}

{{/* "true" when observability is switched on (the block may be absent: `observability: null`). */}}
{{- define "oa.obsOn" -}}
{{- $o := .Values.observability | default dict -}}
{{- if $o.enabled -}}true{{- end -}}
{{- end -}}

{{/* OTLP endpoint every component exports to: observability.otlp.endpoint, else the bundled Jaeger; fails when neither exists. */}}
{{- define "oa.obsEndpoint" -}}
{{- $o := .Values.observability -}}
{{- if $o.otlp.endpoint -}}
{{- if regexMatch "^[A-Za-z][A-Za-z0-9+.-]*://[^/?#]*@" (toString $o.otlp.endpoint) }}{{ fail "observability.otlp.endpoint must not contain a user name or password (scheme://user:password@host): collector credentials are not supported, and the value is copied into a ConfigMap and the gateway policy" }}{{ end -}}
{{ $o.otlp.endpoint }}
{{- else if $o.bundled.enabled -}}http://jaeger.{{ $o.namespace }}.svc.cluster.local:{{ if eq $o.otlp.protocol "grpc" }}4317{{ else }}4318{{ end }}
{{- else -}}{{ fail "observability.enabled needs observability.otlp.endpoint or observability.bundled.enabled" }}
{{- end -}}
{{- end -}}

{{/* Checked once per render when observability is on. */}}
{{- define "oa.obsValidate" -}}
{{- $o := .Values.observability -}}
{{- if not (has $o.otlp.protocol (list "http/protobuf" "grpc")) }}{{ fail (printf "observability.otlp.protocol must be http/protobuf or grpc, got %q" $o.otlp.protocol) }}{{ end -}}
{{- $r := float64 $o.tracing.samplingRate -}}
{{- if or (lt $r 0.0) (gt $r 1.0) }}{{ fail (printf "observability.tracing.samplingRate must be between 0 and 1, got %v" $o.tracing.samplingRate) }}{{ end -}}
{{- $_ := include "oa.obsEndpoint" . -}}
{{- end -}}

{{/* The metrics port of our own services ("knowledge" for the kb, "notify"), checked. Prints nothing while observability is off. Call: include "oa.obsMetricsPort" (dict "root" . "svc" "knowledge") */}}
{{- define "oa.obsMetricsPort" -}}
{{- if include "oa.obsOn" .root -}}
{{- $m := dict -}}
{{- if eq .svc "knowledge" }}{{ $m = .root.Values.knowledge.kb.metrics }}{{ else }}{{ $m = .root.Values.notify.metrics }}{{ end -}}
{{- $key := ternary "knowledge.kb.metrics.port" "notify.metrics.port" (eq .svc "knowledge") -}}
{{- if not (regexMatch "^[0-9]+$" (toString $m.port)) }}{{ fail (printf "%s must be a port number, got %v" $key $m.port) }}{{ end -}}
{{- $p := int $m.port -}}
{{- if or (lt $p 1024) (gt $p 65535) (eq $p 8080) }}{{ fail (printf "%s must be 1024..65535 and different from the API port 8080, got %d" $key $p) }}{{ end -}}
{{- $p -}}
{{- end -}}
{{- end -}}

{{/* Propagators: tracecontext only (no baggage) unless observability.baggage. */}}
{{- define "oa.obsPropagators" -}}
{{- if .Values.observability.baggage -}}tracecontext,baggage{{- else -}}tracecontext{{- end -}}
{{- end -}}

{{/* The single content switch. Prints "true" or "false". */}}
{{- define "oa.obsCapture" -}}
{{- if .Values.observability.capture.content -}}true{{- else -}}false{{- end -}}
{{- end -}}

{{/* {a: b, c: d} -> "a=b,c=d" (label selector string, keys sorted). */}}
{{- define "oa.selectorString" -}}
{{- $l := list -}}{{- range $k := keys . | sortAlpha }}{{ $l = append $l (printf "%s=%s" $k (get $ $k)) }}{{ end -}}
{{- join "," $l -}}
{{- end -}}

{{/* Jaeger v2 configuration of the bundled profile (used for the ConfigMap AND for the pod template hash, so a changed drop list restarts Jaeger). */}}
{{- define "oa.jaegerConfig" -}}
{{- $o := .Values.observability -}}
{{- $b := $o.bundled -}}
# Jaeger v2: OTLP in, in-memory store (capped), query UI. Nothing is persisted; a restart loses all traces.
service:
  extensions: [jaeger_storage, jaeger_query, healthcheckv2]
  pipelines:
    traces:
      receivers: [otlp]
      processors: [memory_limiter, {{ if not $o.capture.content }}attributes/drop-content, {{ end }}batch]
      exporters: [jaeger_storage_exporter]
  telemetry:
    resource: {service.name: jaeger}
    metrics: {level: none}
    logs: {level: info}
extensions:
  healthcheckv2:
    use_v2: true
    http: {endpoint: "0.0.0.0:13133"}
  jaeger_query:
    storage: {traces: memstore}
  jaeger_storage:
    backends:
      memstore:
        memory: {max_traces: {{ $b.traces.maxTraces }}}
receivers:
  otlp:
    protocols:
      grpc: {endpoint: "0.0.0.0:4317"}
      http: {endpoint: "0.0.0.0:4318"}
processors:
  memory_limiter: {check_interval: 1s, limit_mib: 150, spike_limit_mib: 30}
  batch: {}
  {{- if not $o.capture.content }}
  # The Go ADK writes tool arguments and results into spans whatever the capture setting (google/adk-go#1634), the vMCP writes
  # mcp.tool.arguments, and
  # the GenAI content keys exist only when capture is on, and user.id carries the caller's id. They are deleted here, before storage. Only
  # observability.capture.content=true removes this processor.
  attributes/drop-content:
    actions:
      - {key: gcp.vertex.agent.tool_call_args, action: delete}
      - {key: gcp.vertex.agent.tool_response, action: delete}
      - {key: gcp.vertex.agent.llm_request, action: delete}
      - {key: gcp.vertex.agent.llm_response, action: delete}
      - {key: gen_ai.input.messages, action: delete}
      - {key: gen_ai.output.messages, action: delete}
      - {key: gen_ai.system_instructions, action: delete}
      - {key: gen_ai.tool.call.arguments, action: delete}
      - {key: gen_ai.tool.call.result, action: delete}
      - {key: mcp.tool.arguments, action: delete}
      # user.id is the caller id the platform forwards (for the Telegram bridge: telegram:<chat id>), personal data that is
      # not needed to follow a request: the conversation id is the key. Kept only with capture.content=true.
      - {key: user.id, action: delete}
      - {key: enduser.id, action: delete}
      {{- range $o.bundled.traces.extraDropAttributes }}
      - {key: {{ . | quote }}, action: delete}
      {{- end }}
  {{- end }}
exporters:
  jaeger_storage_exporter: {trace_storage: memstore}
{{- end -}}

{{- define "oa.a2aGateOn" -}}
{{- $g := .Values.governance | default dict -}}
{{- $a := $g.a2a | default dict -}}
{{- if $a.enabled -}}true{{- end -}}
{{- end -}}

{{- /* The Knowledge page of the console (ADR 0007, Amendment 2): the console reads the knowledge base's stats route (counts and times, never text) with its own
       value, a file from a Secret that install.sh makes. On only when the console and the knowledge base are both on; with the console off the value changes nothing. */ -}}
{{- define "oa.consoleKnowledgeOn" -}}
{{- $c := .Values.console | default dict -}}
{{- $k := $c.knowledge | default dict -}}
{{- if hasKey $k "enabled" }}{{ if not (kindIs "bool" $k.enabled) }}{{ fail "console.knowledge.enabled must be true or false" }}{{ end }}{{ end -}}
{{- if and $c.enabled $k.enabled -}}
{{- if not .Values.knowledge.enabled }}{{ fail "console.knowledge.enabled needs knowledge.enabled=true: the Knowledge page reads the knowledge base, and it is off" }}{{ end -}}
true
{{- end -}}
{{- end -}}

{{- define "oa.a2aGateUrl" -}}
http://a2a-gate.{{ .Values.governance.a2a.namespace }}.svc.cluster.local:8080
{{- end -}}

{{- /* "ok" when .v is a whole number (not a string, not 1.5) from .min to .max, else empty. Used for the event block (ADR 0027). */ -}}
{{- define "oa.wholeBetween" -}}
{{- $v := .v -}}
{{- if and (or (kindIs "float64" $v) (kindIs "int64" $v) (kindIs "int" $v)) (eq (float64 $v) (float64 (int64 $v))) (ge (int64 $v) (int64 .min)) (le (int64 $v) (int64 .max)) -}}ok{{- end -}}
{{- end -}}

{{- /* The agents the console's Playground may call, as a JSON list of namespace/name (uniq, in the order of allChartAgents then console.playground.agents).
       ONE source: the gate rule of the caller console (oa.a2aRules) and the console's own env CONSOLE_PLAYGROUND_AGENTS (console.yaml) both use it, so the
       page offers exactly the agents the gate lets the console call. [] when the console or the Playground is off. Fails for a bad entry. */ -}}
{{- define "oa.playgroundAgents" -}}
{{- $kns := .Values.kagent.namespace -}}
{{- $agents := list -}}{{- range .Values.agents }}{{ $agents = append $agents .name }}{{ end -}}
{{- $cnr := .Values.console | default dict -}}
{{- $cpg := $cnr.playground | default dict -}}
{{- $pl := list -}}
{{- if and $cnr.enabled $cpg.enabled -}}
{{- if $cpg.allChartAgents }}{{ range $agents }}{{ $pl = append $pl (printf "%s/%s" $kns .) }}{{ end }}{{ end -}}
{{- range ($cpg.agents | default list) -}}
{{- if not (kindIs "string" .) }}{{ fail "console.playground.agents entries must be strings (an agents[] name or namespace/name)" }}{{ end -}}
{{- if contains "/" . -}}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9.]*[a-z0-9])?/[a-z0-9]([-a-z0-9.]*[a-z0-9])?$" .) }}{{ fail (printf "console.playground.agents entry %q is not namespace/name" .) }}{{ end -}}
{{- $pl = append $pl . -}}
{{- else -}}
{{- if not (has . $agents) }}{{ fail (printf "console.playground.agents: %q is not in agents[] (have: %s). For an agent built in the console write namespace/name, for example %s/%s" . (join ", " $agents) $kns .) }}{{ end -}}
{{- $pl = append $pl (printf "%s/%s" $kns .) -}}
{{- end -}}
{{- end -}}
{{- $pl = uniq $pl -}}
{{- if not $pl }}{{ fail "console.playground.enabled needs at least one agent: list them in console.playground.agents or set console.playground.allChartAgents=true (the gate refuses every agent that has no rule)" }}{{ end -}}
{{- end -}}
{{- $pl | toJson -}}
{{- end -}}

{{- /* The caller rules of the A2A gate, as JSON. Derived from the bridge, the schedules and the Kourier bindings, plus
       governance.a2a.callers. Each caller lists the JSON-RPC methods it may use: what the chart's own callers really send
       (the bridge and the schedules: SendMessage; Kourier: send, stream, read, subscribe, cancel). It holds no secret.
       Used for the rules ConfigMap and its checksum. */ -}}
{{- define "oa.a2aRules" -}}
{{- $a := .Values.governance.a2a -}}
{{- $kns := .Values.kagent.namespace -}}
{{- $agents := list -}}{{- range .Values.agents }}{{ $agents = append $agents .name }}{{ end -}}
{{- $callers := list -}}
{{- if .Values.bridge.enabled -}}
{{- $b := .Values.bridge -}}
{{- $bridge := dict "name" "bridge" "serviceAccount" (dict "namespace" $b.namespace "name" "telegram-bridge") "agents" (list (printf "%s/%s" $b.agentNamespace $b.agent)) "userId" (dict "prefix" (default "telegram:" $b.userIdPrefix)) "methods" (list "SendMessage") -}}
{{- if $b.memoryCommands }}{{ $_ := set $bridge "memory" true }}{{ end -}}
{{- $callers = append $callers $bridge -}}
{{- end -}}
{{- range .Values.schedules -}}
{{- $callers = append $callers (dict "name" (printf "schedule-%s" .name) "serviceAccount" (dict "namespace" $.Values.scheduling.namespace "name" (printf "schedule-%s" .name)) "agents" (list (printf "%s/%s" $kns .agent)) "userId" (dict "exact" (default (printf "schedule:%s" .name) .userId)) "methods" (list "SendMessage")) -}}
{{- end -}}
{{- if .Values.channels.kourier.enabled -}}
{{- range .Values.channels.bindings -}}
{{- $callers = append $callers (dict "name" (printf "kourier-%s" .name) "key" true "agents" (list (printf "%s/%s" $kns .agent)) "userId" (dict "fixed" (default (printf "kourier:%s" .name) .userId)) "methods" (list "SendMessage" "SendStreamingMessage" "GetTask" "SubscribeToTask" "CancelTask")) -}}
{{- end -}}
{{- end -}}
{{- /* The Playground of the console (ADR 0007): one caller, the console's own ServiceAccount, user ids console:<session>, SendMessage only, and only the agents
       console.playground names (deny by default). The console's checks in console.yaml run when the console renders; the checks that need the agents list are here. */ -}}
{{- $cnr := .Values.console | default dict -}}
{{- $cpg := $cnr.playground | default dict -}}
{{- if and $cnr.enabled $cpg.enabled -}}
{{- $pl := include "oa.playgroundAgents" . | fromJsonArray -}}
{{- $callers = append $callers (dict "name" "console" "serviceAccount" (dict "namespace" (default $.Release.Namespace $cnr.namespace) "name" "openagentix-console") "agents" $pl "userId" (dict "prefix" "console:") "methods" (ternary (list "SendMessage" "SendStreamingMessage") (list "SendMessage") (eq (toString $cpg.stream) "true"))) -}}
{{- end -}}
{{- $seen := list -}}
{{- $evCount := 0 -}}
{{- range $i, $c := $a.callers -}}
{{- if not (kindIs "map" $c) }}{{ fail (printf "governance.a2a.callers[%d]: must be an object" $i) }}{{ end -}}
{{- if not $c.name }}{{ fail (printf "governance.a2a.callers[%d]: name is required" $i) }}{{ end -}}
{{- if not (regexMatch "^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$" (toString $c.name)) }}{{ fail (printf "governance.a2a.callers[%d]: name %q must be letters, digits, '.', '_' or '-' (at most 63)" $i (toString $c.name)) }}{{ end -}}
{{- if or (eq $c.name "bridge") (eq $c.name "console") (hasPrefix "schedule-" $c.name) (hasPrefix "kourier-" $c.name) }}{{ fail (printf "governance.a2a.callers[%d]: name %q is reserved for the callers the chart derives (bridge, console, schedule-*, kourier-*)" $i $c.name) }}{{ end -}}
{{- if has $c.name $seen }}{{ fail (printf "governance.a2a.callers: name %q is used twice" $c.name) }}{{ end -}}
{{- $seen = append $seen $c.name -}}
{{- /* only the keys this helper reads: a misspelt key (evnet, userid, agent) must fail here, not be dropped and leave a caller with the defaults (ADR 0027) */ -}}
{{- if and (hasKey $c "event") (hasKey $c "key") }}{{ fail (printf "governance.a2a.callers[%s]: an event caller authenticates with a ServiceAccount: the key is not allowed" $c.name) }}{{ end -}}
{{- range $k, $v := $c -}}
{{- if not (has $k (list "name" "serviceAccount" "agents" "userId" "methods" "memory" "maxInFlight" "taskIds" "event")) }}{{ fail (printf "governance.a2a.callers[%s]: unknown key %q (allowed: name, serviceAccount, agents, userId, methods, memory, maxInFlight, taskIds, event)" $c.name $k) }}{{ end -}}
{{- end -}}
{{- if not (and $c.serviceAccount $c.serviceAccount.namespace $c.serviceAccount.name) }}{{ fail (printf "governance.a2a.callers[%s]: serviceAccount needs namespace and name" $c.name) }}{{ end -}}
{{- if not $c.agents }}{{ fail (printf "governance.a2a.callers[%s]: agents must list at least one agent" $c.name) }}{{ end -}}
{{- $full := list -}}
{{- range $c.agents -}}
{{- if contains "/" (toString .) -}}{{- $full = append $full (toString .) -}}
{{- else -}}
{{- if not (has . $agents) }}{{ fail (printf "governance.a2a.callers[%s]: agent %q is not in agents[] (have: %s)" $c.name (toString .) (join ", " $agents)) }}{{ end -}}
{{- $full = append $full (printf "%s/%s" $kns .) -}}
{{- end -}}
{{- end -}}
{{- $u := $c.userId | default dict -}}
{{- /* ADR 0027: the event block. Every field is required, every key is checked, and the user id is fixed (default event:<name>). */ -}}
{{- $evEntry := dict -}}
{{- if hasKey $c "event" -}}
{{- $ev := $c.event -}}
{{- $where := printf "governance.a2a.callers[%s]" $c.name -}}
{{- if not (kindIs "map" $ev) }}{{ fail (printf "%s: event must be an object with text, rate and maxInFlight" $where) }}{{ end -}}
{{- range $k, $v := $ev -}}
{{- if not (has $k (list "text" "rate" "maxInFlight")) }}{{ fail (printf "%s: event has an unknown key %q (allowed: text, rate, maxInFlight)" $where $k) }}{{ end -}}
{{- end -}}
{{- if hasKey $c "methods" }}{{ fail (printf "%s: an event caller has no methods: it sends SendMessage only" $where) }}{{ end -}}
{{- if hasKey $c "maxInFlight" }}{{ fail (printf "%s: an event caller sets event.maxInFlight, not maxInFlight" $where) }}{{ end -}}
{{- if hasKey $c "taskIds" }}{{ fail (printf "%s: an event caller sends no task id" $where) }}{{ end -}}
{{- if hasKey $c "memory" }}{{ fail (printf "%s: an event caller may not have memory (the memory service is not for event callers)" $where) }}{{ end -}}
{{- if not $u -}}
{{- $u = dict "fixed" (printf "event:%s" $c.name) -}}
{{- else if or (not (kindIs "string" (get $u "fixed"))) (not (get $u "fixed")) (get $u "exact") (get $u "prefix") (gt (len (toString (get $u "fixed"))) 256) -}}
{{- fail (printf "%s: an event caller's userId must be {fixed: \"...\"} (default event:%s): an event sender never chooses its user id" $where $c.name) -}}
{{- end -}}
{{- if not (kindIs "string" $ev.text) }}{{ fail (printf "%s: event.text is required and must be a string" $where) }}{{ end -}}
{{- $t := $ev.text -}}
{{- if eq (len $t) 0 }}{{ fail (printf "%s: event.text must not be empty" $where) }}{{ end -}}
{{- if gt (len $t) 256 }}{{ fail (printf "%s: event.text must be at most 256 characters" $where) }}{{ end -}}
{{- if not (regexMatch "^[ -~]+$" $t) }}{{ fail (printf "%s: event.text must be printable ASCII" $where) }}{{ end -}}
{{- /* tokens the gate's grammar refuses (the gate is the authority and re-checks the tree; this is stricter on purpose) */ -}}
{{- $bare := regexReplaceAll "\\\\." $t "E" -}}
{{- $bare = regexReplaceAll "\\[[^\\]]*\\]" $bare "C" -}}
{{- $bare = regexReplaceAll "\\{[0-9]+(,[0-9]+)?\\}" $bare "R" -}}
{{- range $tok := list "|" "*" "+" "(?" "[^" "^" "$" -}}
{{- if contains $tok $t }}{{ fail (printf "%s: event.text %q uses %q: alternation, * and +, flags and groups with (?, negated classes and anchors are refused (one identifier, bounded)" $where $t $tok) }}{{ end -}}
{{- end -}}
{{- if or (contains "{" $bare) (contains "}" $bare) }}{{ fail (printf "%s: event.text %q has a brace that is not a repeat {n} or {n,m}" $where $t) }}{{ end -}}
{{- if contains "." $bare }}{{ fail (printf "%s: event.text %q has an unescaped '.': it matches any character; write \\. or put it in a class" $where $t) }}{{ end -}}
{{- if regexMatch "\\\\[A-Za-z0-9]" $t }}{{ fail (printf "%s: event.text %q uses an escape class or a letter escape (\\s \\S \\w \\W \\d \\D \\p ...): use a character class such as [0-9]" $where $t) }}{{ end -}}
{{- if regexMatch "\\{[0-9]+,\\}" $t }}{{ fail (printf "%s: event.text %q has an open repeat {n,}: bound it with {n,m}" $where $t) }}{{ end -}}
{{- /* parity with the gate's grammar, so a rendered values file can never stop the gate from starting: only the gate's alphabet, escapes only of . - : _, classes only inside it, repeats of at most 64, no word repeats */ -}}
{{- if regexMatch "\\\\([^._:-]|$)" $t }}{{ fail (printf "%s: event.text %q has a backslash that is not before one of . - : _ (the only escapes the gate allows)" $where $t) }}{{ end -}}
{{- range $cls := regexFindAll "\\[[^\\]]*\\]" $t -1 -}}
{{- if not (regexMatch "^\\[-?([A-Z]-[A-Z]|[a-z]-[a-z]|[0-9]-[0-9]|[A-Za-z0-9_.:]|\\\\[._:-])+-?\\]$" $cls) }}{{ fail (printf "%s: event.text %q has the character class %s: members may only be letters, digits and _ . : - (ranges A-Z, a-z, 0-9)" $where $t $cls) }}{{ end -}}
{{- end -}}
{{- if regexMatch "[^A-Za-z0-9_:() ?RCE-]" $bare }}{{ fail (printf "%s: event.text %q has a character outside the gate's alphabet (letters, digits and _ . : - and the space)" $where $t) }}{{ end -}}
{{- range $rep := regexFindAll "\\{[0-9]+(,[0-9]+)?\\}" $t -1 -}}
{{- range $num := regexFindAll "[0-9]+" $rep -1 -}}
{{- if or (gt (len $num) 2) (gt (int $num) 64) }}{{ fail (printf "%s: event.text %q repeats more than 64 times (%s)" $where $t $rep) }}{{ end -}}
{{- end -}}
{{- end -}}
{{- if or (regexMatch "\\(.* .*\\)" $t) (regexMatch " [?{]" $t) }}{{ fail (printf "%s: event.text %q has a space inside a group (also a nested one) or before ? or {: that lets words repeat. Keep spaces as fixed text, for example 'Work case CASE-[0-9]{4}'" $where $t) }}{{ end -}}
{{- if or (regexMatch "[?}][?]" $t) (regexMatch "\\(\\)" $t) }}{{ fail (printf "%s: event.text %q has a lazy repeat (?? or }?) or an empty group ()" $where $t) }}{{ end -}}
{{- if gt (len (regexFindAll " " $t -1)) 3 }}{{ fail (printf "%s: event.text %q has more than 3 spaces: fixed words would make a sentence. Use an identifier, for example 'Work case CASE-[0-9]{4}'" $where $t) }}{{ end -}}
{{- if gt (len (regexFindAll "\\[[^\\]]*[A-Za-z][^\\]]*\\]" $t -1)) 2 }}{{ fail (printf "%s: event.text %q has more than 2 character classes with letters: variable-length words would make a sentence. Digits are the safe variable part" $where $t) }}{{ end -}}
{{- /* plain regexMatch hides a compile error, so the pattern is compiled with mustRegexMatch, anchored the way the gate anchors it */ -}}
{{- $_ := mustRegexMatch (printf "^(?:%s)$" $t) "" -}}
{{- /* the gate parses the pattern on its own, before it anchors it: a ")" that only closes the wrapper (a)(b) would compile here and not there */ -}}
{{- $depth := 0 -}}
{{- range $par := regexFindAll "[()]" $bare -1 -}}
{{- if eq $par "(" }}{{ $depth = add1 $depth }}{{ else }}{{ $depth = sub $depth 1 }}{{ end -}}
{{- if lt (int $depth) 0 }}{{ fail (printf "%s: event.text %q closes a group that was not opened" $where $t) }}{{ end -}}
{{- end -}}
{{- if ne (int $depth) 0 }}{{ fail (printf "%s: event.text %q has a group that is not closed" $where $t) }}{{ end -}}
{{- if regexMatch (printf "^(?:%s)$" $t) "" }}{{ fail (printf "%s: event.text %q matches the empty text" $where $t) }}{{ end -}}
{{- if not (kindIs "map" $ev.rate) }}{{ fail (printf "%s: event.rate is required: {perMinute: 1..600, burst: 1..60}" $where) }}{{ end -}}
{{- range $k, $v := $ev.rate -}}
{{- if not (has $k (list "perMinute" "burst")) }}{{ fail (printf "%s: event.rate has an unknown key %q (allowed: perMinute, burst)" $where $k) }}{{ end -}}
{{- end -}}
{{- if not (include "oa.wholeBetween" (dict "v" $ev.rate.perMinute "min" 1 "max" 600)) }}{{ fail (printf "%s: event.rate.perMinute is required and must be a whole number from 1 to 600" $where) }}{{ end -}}
{{- if not (include "oa.wholeBetween" (dict "v" $ev.rate.burst "min" 1 "max" 60)) }}{{ fail (printf "%s: event.rate.burst is required and must be a whole number from 1 to 60" $where) }}{{ end -}}
{{- if not (include "oa.wholeBetween" (dict "v" $ev.maxInFlight "min" 1 "max" 32)) }}{{ fail (printf "%s: event.maxInFlight is required and must be a whole number from 1 to 32" $where) }}{{ end -}}
{{- $evEntry = dict "text" $t "rate" (dict "perMinute" (int $ev.rate.perMinute) "burst" (int $ev.rate.burst)) "maxInFlight" (int $ev.maxInFlight) -}}
{{- $evCount = add1 $evCount -}}
{{- if gt (int $evCount) 16 }}{{ fail "governance.a2a.callers: at most 16 callers may have an event block" }}{{ end -}}
{{- /* an event caller may not reach an agent with long-term memory (all its events share one user id and so one memory scope), nor a container agent (0.3) */ -}}
{{- $cag := (($.Values.controlPlane | default dict).containerAgents | default dict) -}}
{{- range $full -}}
{{- $ns := first (splitList "/" .) -}}{{- $nm := last (splitList "/" .) -}}
{{- if and $cag.namespace (eq $ns $cag.namespace) }}{{ fail (printf "%s: agent %q is a container agent: an event caller may not reach container agents in this release" $where .) }}{{ end -}}
{{- if not (and (eq $ns $kns) (has $nm $agents)) }}{{ fail (printf "%s: agent %q is not an agent of agents[]: an event caller may name only agents of agents[] by name, so the chart can check that none has long-term memory" $where .) }}{{ end -}}
{{- if eq $ns $kns }}{{ range $.Values.agents }}{{ if and (eq .name $nm) .memory .memory.enabled }}{{ fail (printf "%s: agent %q has long-term memory on: all events of one caller share one user id, so one memory scope. An event caller may not reach it" $where $nm) }}{{ end }}{{ end }}{{ end -}}
{{- end -}}
{{- end -}}
{{- $set := 0 -}}{{- range $k := list "exact" "prefix" "fixed" }}{{ if get $u $k }}{{ $set = add $set 1 }}{{ end }}{{ end -}}
{{- if ne (int $set) 1 }}{{ fail (printf "governance.a2a.callers[%s]: userId needs exactly one of exact, prefix and fixed" $c.name) }}{{ end -}}
{{- $methods := list -}}
{{- if hasKey $c "methods" -}}
{{- if or (not (kindIs "slice" $c.methods)) (not $c.methods) }}{{ fail (printf "governance.a2a.callers[%s]: methods must be a non-empty list (leave it out for the gate's default: SendMessage, SendStreamingMessage)" $c.name) }}{{ end -}}
{{- range $c.methods -}}
{{- if not (regexMatch "^[A-Za-z][A-Za-z0-9_./:-]{0,63}$" (toString .)) }}{{ fail (printf "governance.a2a.callers[%s]: method %q is not a valid method name" $c.name (toString .)) }}{{ end -}}
{{- if has (toString .) $methods }}{{ fail (printf "governance.a2a.callers[%s]: method %q is listed twice" $c.name (toString .)) }}{{ end -}}
{{- $methods = append $methods (toString .) -}}
{{- end -}}
{{- end -}}
{{- $entry := dict "name" $c.name "serviceAccount" (dict "namespace" $c.serviceAccount.namespace "name" $c.serviceAccount.name) "agents" $full "userId" (pick $u "exact" "prefix" "fixed") -}}
{{- if $methods }}{{ $_ := set $entry "methods" $methods }}{{ end -}}
{{- if hasKey $c "memory" -}}
{{- if not (kindIs "bool" $c.memory) }}{{ fail (printf "governance.a2a.callers[%s]: memory must be true or false" $c.name) }}{{ end -}}
{{- if $c.memory }}{{ $_ := set $entry "memory" true }}{{ end -}}
{{- end -}}
{{- if hasKey $c "taskIds" -}}
{{- if not (kindIs "bool" $c.taskIds) }}{{ fail (printf "governance.a2a.callers[%s]: taskIds must be true or false" $c.name) }}{{ end -}}
{{- if $c.taskIds }}{{ $_ := set $entry "taskIds" true }}{{ end -}}
{{- end -}}
{{- if hasKey $c "maxInFlight" -}}
{{- if or (not (or (kindIs "float64" $c.maxInFlight) (kindIs "int64" $c.maxInFlight))) (lt (int $c.maxInFlight) 1) (gt (int $c.maxInFlight) 1024) (ne (float64 $c.maxInFlight) (float64 (int $c.maxInFlight))) }}{{ fail (printf "governance.a2a.callers[%s]: maxInFlight must be a whole number from 1 to 1024" $c.name) }}{{ end -}}
{{- $_ := set $entry "maxInFlight" (int $c.maxInFlight) -}}
{{- end -}}
{{- if $evEntry }}{{ $_ := set $entry "event" $evEntry }}{{ end -}}
{{- $callers = append $callers $entry -}}
{{- end -}}
{{- /* an event caller's fixed user id belongs to it alone: no other rule (extra or derived) may equal it or cover it with a prefix, so no other caller can take its message ids */ -}}
{{- range $e := $callers -}}
{{- if hasKey $e "event" -}}
{{- $id := get $e.userId "fixed" -}}
{{- range $o := $callers -}}
{{- if ne $o.name $e.name -}}
{{- $ou := $o.userId -}}
{{- if or (eq (get $ou "exact") $id) (eq (get $ou "fixed") $id) (and (get $ou "prefix") (hasPrefix (get $ou "prefix") $id)) }}{{ fail (printf "governance.a2a.callers: the user id rule of caller %q covers %q, the user id of the event caller %q, which belongs to that caller alone" $o.name $id $e.name) }}{{ end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- /* ADR 0016: the user ids that start with "access:" belong to AgentAccess grants (each starts with its own caller). No chart caller may hold one, or a prefix that covers them */ -}}
{{- if include "oa.aaOn" $ -}}
{{- range $e := $callers -}}
{{- range $k, $v := $e.userId -}}
{{- if or (hasPrefix "access:" (toString $v)) (and (eq $k "prefix") (hasPrefix (toString $v) "access:")) }}{{ fail (printf "governance.a2a.callers: the user id rule of caller %q (%q) is in the namespace access:, which belongs to AgentAccess grants when controlPlane.agentAccess.enabled is true" $e.name (toString $v)) }}{{ end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- /* a caller of the controller's port that was admitted by networkPolicy.extraA2ACallers must have a rule, or it would be cut off silently */ -}}
{{- range $x := .Values.networkPolicy.extraA2ACallers -}}
{{- $has := false -}}
{{- range $a.callers }}{{ if eq .serviceAccount.namespace $x.namespace }}{{ $has = true }}{{ end }}{{ end -}}
{{- /* ADR 0016: a namespace in access.callerNamespaces has its callers in AgentAccess resources, which need no chart rule */ -}}
{{- if and (include "oa.aaOn" $) (has $x.namespace ((($.Values.controlPlane.policy).access).callerNamespaces | default list)) }}{{ $has = true }}{{ end -}}
{{- if not $has }}{{ fail (printf "networkPolicy.extraA2ACallers: namespace %q has no matching entry in governance.a2a.callers (serviceAccount.namespace). With the A2A gate on every caller needs a rule." $x.namespace) }}{{ end -}}
{{- end -}}
{{- toJson (dict "callers" $callers) -}}
{{- end -}}

{{/* bridge.memoryCommands (ADR 0006, round 3): fails the render when the switch is not usable. Prints nothing.
Needs the A2A gate (the only way to the MemoryService), the bridge, and the bridge's agent in agents[] with memory on. */}}
{{- define "oa.bridgeMemoryCheck" -}}
{{- $b := .Values.bridge -}}
{{- if not (kindIs "bool" $b.memoryCommands) }}{{ fail "bridge.memoryCommands must be true or false" }}{{ end -}}
{{- if $b.memoryCommands -}}
{{- if not $b.enabled }}{{ fail "bridge.memoryCommands needs bridge.enabled=true" }}{{ end -}}
{{- if not (include "oa.a2aGateOn" .) }}{{ fail "bridge.memoryCommands needs governance.a2a.enabled=true: the gate is the only way to the memory service, and it decides who may list or delete" }}{{ end -}}
{{- $found := false -}}{{- $mem := false -}}
{{- if eq $b.agentNamespace .Values.kagent.namespace }}{{ range .Values.agents }}{{ if eq .name $b.agent }}{{ $found = true }}{{ if and .memory .memory.enabled }}{{ $mem = true }}{{ end }}{{ end }}{{ end }}{{ end -}}
{{- if not $found }}{{ fail (printf "bridge.memoryCommands needs bridge.agent %q to be in agents[] in the namespace %q" $b.agent .Values.kagent.namespace) }}{{ end -}}
{{- if not $mem }}{{ fail (printf "bridge.memoryCommands needs memory.enabled on the agent %q (agents[].memory.enabled): without memory there is nothing to list or forget" $b.agent) }}{{ end -}}
{{- end -}}
{{- end -}}

{{/* ---- Tool profiles (ADR 0006, round 2): mcp.profiles ------------------------------------------------------ */}}

{{/* JSON list of the backends (workloads) a profile may name: mcp.servers, plus the knowledge and notify MCPServerEntry when enabled. */}}
{{- define "oa.profileWorkloads" -}}
{{- $w := list -}}
{{- range .Values.mcp.servers }}{{ $w = append $w .name }}{{ end -}}
{{- if .Values.knowledge.enabled }}{{ $w = append $w .Values.knowledge.mcp.entryName }}{{ end -}}
{{- if .Values.notify.enabled }}{{ $w = append $w .Values.notify.mcp.entryName }}{{ end -}}
{{- if include "oa.diagOn" . }}{{ $w = append $w "cluster-read" }}{{ end -}}
{{- range $n := (include "oa.epNames" . | fromJsonArray) }}{{ $w = append $w $n }}{{ end -}}
{{- $w | toJson -}}
{{- end -}}

{{/* Names of the tools a profile advertises, as the agent sees them (prefixFormat applied), plus execute_tool_script with code mode. JSON list.
Argument: dict "root" <top-level context> "profile" <one mcp.profiles entry>. */}}
{{- define "oa.profileToolNames" -}}
{{- $root := .root -}}
{{- $names := list -}}
{{- range $w := (keys .profile.tools | sortAlpha) -}}
{{- $pfx := replace "{workload}" (include "oa.groupWorkload" (dict "root" $root "profile" $.profile "w" $w)) $root.Values.mcp.virtual.prefixFormat -}}
{{- range $t := (index $.profile.tools $w) }}{{ $names = append $names (printf "%s%s" $pfx $t) }}{{ end -}}
{{- end -}}
{{- if .profile.codeMode }}{{ $names = append $names "execute_tool_script" }}{{ end -}}
{{- $names | toJson -}}
{{- end -}}

{{/* Fails the render when mcp.profiles is malformed. Prints nothing. Safe to include from several templates. */}}
{{- define "oa.profilesCheck" -}}
{{- $m := .Values.mcp -}}
{{- if $m.profiles -}}
{{- if not (kindIs "slice" $m.profiles) }}{{ fail "mcp.profiles must be a list" }}{{ end -}}
{{- if ne $m.virtual.incomingAuth.type "oidc" }}{{ fail "mcp.profiles needs mcp.virtual.incomingAuth.type oidc: a profile is told apart by its own audience, and an anonymous vMCP has none" }}{{ end -}}
{{- $workloads := include "oa.profileWorkloads" . | fromJsonArray -}}
{{- $seen := list -}}
{{- $auds := list $m.virtual.incomingAuth.oidc.audience -}}
{{- range $p := $m.profiles -}}
{{- if not (kindIs "map" $p) }}{{ fail "every mcp.profiles entry must be a map with name and tools" }}{{ end -}}
{{- if not (and (kindIs "string" $p.name) (regexMatch "^[a-z][a-z0-9]*(-[a-z0-9]+)*$" $p.name) (le (len $p.name) 20)) }}{{ fail (printf "profile name %q is not valid: use lower case letters, digits and single dashes, starting with a letter, at most 20 characters" (toString $p.name)) }}{{ end -}}
{{- if has $p.name $seen }}{{ fail (printf "duplicate profile name %q in mcp.profiles" $p.name) }}{{ end -}}
{{- $seen = append $seen $p.name -}}
{{- $aud := printf "%s-%s" $m.virtual.incomingAuth.oidc.audience $p.name -}}
{{- if has $aud $auds }}{{ fail (printf "profile %q would use the audience %q, which another vMCP already has: audiences must be unique" $p.name $aud) }}{{ end -}}
{{- $auds = append $auds $aud -}}
{{- if and (hasKey $p "codeMode") (not (kindIs "bool" $p.codeMode)) }}{{ fail (printf "profile %q: codeMode must be true or false" $p.name) }}{{ end -}}
{{- if or (not (kindIs "map" $p.tools)) (not $p.tools) }}{{ fail (printf "profile %q needs a non-empty tools map (backend name: list of tool names)" $p.name) }}{{ end -}}
{{- range $w, $l := $p.tools -}}
{{- if not (has $w $workloads) }}{{ fail (printf "profile %q: workload %q is not a backend of the tool group (%s)" $p.name $w (join ", " $workloads)) }}{{ end -}}
{{- if or (not (kindIs "slice" $l)) (not $l) }}{{ fail (printf "profile %q: workload %q needs a non-empty tools list" $p.name $w) }}{{ end -}}
{{- range $t := $l }}{{ if not (and (kindIs "string" $t) (regexMatch "^[A-Za-z0-9_.-]+$" $t)) }}{{ fail (printf "profile %q: workload %q lists a tool name that is not valid: %v" $p.name $w $t) }}{{ end }}{{ end -}}
{{- if ne (len $l) (len (uniq $l)) }}{{ fail (printf "profile %q: workload %q lists a tool twice" $p.name $w) }}{{ end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $_ := include "oa.epCheck" . -}}
{{- end -}}

{{/* The agent's tool profile as JSON ({} when it has none). Fails for a profile that does not exist. Argument: dict "root" <top> "agent" <agent>. */}}
{{- define "oa.agentProfile" -}}
{{- $a := .agent -}}
{{- $found := dict -}}
{{- if $a.toolProfile -}}
{{- if not (kindIs "string" $a.toolProfile) }}{{ fail (printf "agent %q: toolProfile must be a profile name (a string)" $a.name) }}{{ end -}}
{{- if not .root.Values.mcp.enabled }}{{ fail (printf "agent %q uses toolProfile %q but mcp.enabled is false" $a.name $a.toolProfile) }}{{ end -}}
{{- if not .root.Values.kagent.remoteMCPServer.enabled }}{{ fail (printf "agent %q uses toolProfile %q but kagent.remoteMCPServer.enabled is false: a profile is reached through its own RemoteMCPServer" $a.name $a.toolProfile) }}{{ end -}}
{{- $names := list -}}
{{- range $p := .root.Values.mcp.profiles }}{{ $names = append $names $p.name }}{{ if eq $p.name $a.toolProfile }}{{ $found = $p }}{{ end }}{{ end -}}
{{- if not $found }}{{ fail (printf "agent %q: toolProfile %q is not defined in mcp.profiles (defined: %s)" $a.name $a.toolProfile (join ", " $names)) }}{{ end -}}
{{- end -}}
{{- $found | toJson -}}
{{- end -}}

{{/* Fails the render when agents[].egress is malformed; returns the allow list as JSON ([] when there is none).
Argument: dict "root" <top> "agent" <agent>. The entries follow kagent's EgressPolicy origin pattern: scheme, lower case DNS name
(a wildcard replaces one leftmost label), optional port, no path. Names inside the MCP tools namespace are refused: they would
reach a vMCP or an unauthenticated backend proxy around the profile. */}}
{{- define "oa.agentEgress" -}}
{{- $a := .agent -}}
{{- $m := .root.Values.mcp -}}
{{- $allow := list -}}
{{- if $a.egress -}}
{{- if not (kindIs "map" $a.egress) }}{{ fail (printf "agent %q: egress must be a map with an allow list" $a.name) }}{{ end -}}
{{- if hasKey $a.egress "allow" -}}
{{- if not (kindIs "slice" $a.egress.allow) }}{{ fail (printf "agent %q: egress.allow must be a list of origins" $a.name) }}{{ end -}}
{{- if gt (len $a.egress.allow) 64 }}{{ fail (printf "agent %q: egress.allow has %d origins; at most 64 are allowed" $a.name (len $a.egress.allow)) }}{{ end -}}
{{- range $o := $a.egress.allow -}}
{{- if not (and (kindIs "string" $o) (regexMatch "^https?://(\\*\\.([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\\.)+|([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\\.)*)[a-z]([-a-z0-9]{0,61}[a-z0-9])?(:([1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5]))?$" $o) (le (len $o) 270)) }}{{ fail (printf "agent %q: egress.allow entry %v is not an origin: use https://host[:port] or http://host[:port], a lower case DNS name (a wildcard replaces exactly one leftmost label, as in https://*.example.com), no path, no query, no address" $a.name $o) }}{{ end -}}
{{- if has $o $allow }}{{ fail (printf "agent %q: egress.allow lists %q twice" $a.name $o) }}{{ end -}}
{{- $host := regexReplaceAll "^https?://([^:/]+).*$" $o "${1}" | trimPrefix "*." -}}
{{- $ns := $m.namespace -}}
{{- $sns := include "oa.serversNs" $.root -}}
{{- if and $sns (or (eq $host $sns) (eq $host (printf "%s.svc" $sns)) (eq $host (printf "%s.svc.cluster.local" $sns)) (hasSuffix (printf ".%s" $sns) $host) (hasSuffix (printf ".%s.svc" $sns) $host) (hasSuffix (printf ".%s.svc.cluster.local" $sns) $host)) }}{{ fail (printf "agent %q: egress.allow entry %q is inside the servers namespace %q (mcp.serversNamespace): that would reach an unauthenticated tool server proxy around the profile" $a.name $o $sns) }}{{ end -}}
{{- if or (eq $host $ns) (eq $host (printf "%s.svc" $ns)) (eq $host (printf "%s.svc.cluster.local" $ns)) (hasSuffix (printf ".%s" $ns) $host) (hasSuffix (printf ".%s.svc" $ns) $host) (hasSuffix (printf ".%s.svc.cluster.local" $ns) $host) }}{{ fail (printf "agent %q: egress.allow entry %q is inside the tools namespace %q: that would reach a vMCP or a tool server around the profile" $a.name $o $ns) }}{{ end -}}
{{- /* The runtime's own names (ADR 0006 Amendment 6): a name of the agents namespace in any form under any cluster domain, a pod name (".pod." label, or ending in ".pod"), a wildcard over service or pod names. Same rule as catalog.ForbiddenEgressHost and the admission guard. */ -}}
{{- /* Never the controller's own ports (A2A, and the TLS port 8444), whatever the host. */ -}}
{{- $oport := regexReplaceAll "^https?://[^:/]+:?([0-9]*)$" $o "${1}" -}}
{{- if or (eq $oport (toString $.root.Values.networkPolicy.controllerPort)) (eq $oport "8444") }}{{ fail (printf "agent %q: egress.allow entry %q uses port %s, a port of the agents runtime controller. No egress entry may use it, whatever the host" $a.name $o $oport) }}{{ end -}}
{{- $an := $.root.Values.kagent.namespace -}}
{{- $hp := printf ".%s." $host -}}
{{- $wild := hasPrefix "*." (regexReplaceAll "^https?://([^:/]+).*$" $o "${1}") -}}
{{- if or (hasSuffix (printf ".%s" $an) $host) (contains (printf ".%s.svc." $an) $hp) (contains (printf ".%s.pod." $an) $hp) (contains ".pod." $host) (hasSuffix ".pod" $host) (and $wild (or (eq $host "svc") (eq $host "pod") (hasPrefix "svc." $host) (hasPrefix "pod." $host))) }}{{ fail (printf "agent %q: egress.allow entry %q names a service or a pod of the cluster (a name inside the agents namespace %q, a pod name, or a wildcard over service or pod names). An agent reaches platform services only through the platform, never by an egress rule" $a.name $o $an) }}{{ end -}}
{{- if include "oa.epHostNamed" (dict "host" (regexReplaceAll "^https?://([^:/]+).*$" $o "${1}") "forms" (include "oa.epHosts" $.root | fromJsonArray)) }}{{ fail (printf "agent %q: egress.allow entry %q names the host of an entry of mcp.endpoints (in any form: <service>.<namespace>, .svc or .svc.cluster.local, or a wildcard that covers it): that would reach the endpoint around its tool profile" $a.name $o) }}{{ end -}}
{{- $allow = append $allow $o -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $allow | toJson -}}
{{- end -}}

{{/* ---- Control plane (ADR 0007, slice 1): controlPlane ------------------------------------------------------- */}}

{{/* "true" when the control plane is switched on (the block may be absent: `controlPlane: null`). */}}
{{- define "oa.cpOn" -}}
{{- $c := .Values.controlPlane | default dict -}}
{{- if $c.enabled -}}true{{- end -}}
{{- end -}}

{{/* "true" when container agents (bring your own agent, ADR 0015) are switched on. Needs the control plane. */}}
{{- define "oa.caOn" -}}
{{- $c := .Values.controlPlane | default dict -}}
{{- $ca := $c.containerAgents | default dict -}}
{{- if and $c.enabled $ca.enabled -}}true{{- end -}}
{{- end -}}

{{/* "true" when AgentAccess (ADR 0016) is switched on. Needs the control plane and the A2A gate (oa.aaCheck fails the render otherwise). */}}
{{- define "oa.aaOn" -}}
{{- $c := .Values.controlPlane | default dict -}}
{{- $a := $c.agentAccess | default dict -}}
{{- if and $c.enabled $a.enabled -}}true{{- end -}}
{{- end -}}

{{/* "true" when the governed registry (ADR 0033, slice 1) is switched on. Needs the control plane (oa.regCheck fails the render otherwise). */}}
{{- define "oa.regOn" -}}
{{- $c := .Values.controlPlane | default dict -}}
{{- $r := $c.registry | default dict -}}
{{- if and $c.enabled $r.enabled -}}true{{- end -}}
{{- end -}}

{{/* The namespaces whose registry objects the controller serves, as a JSON list: controlPlane.registry.namespaces, or the controller's namespace. */}}
{{- define "oa.regNamespaces" -}}
{{- $r := (.Values.controlPlane | default dict).registry | default dict -}}
{{- $l := $r.namespaces | default list -}}
{{- /* the platform namespace (the controller's own) is always served: the controller reads it before it judges any other namespace (ADR 0033 Amendment 4) */ -}}
{{- if not (has (include "oa.cpNamespace" .) $l) }}{{ $l = concat (list (include "oa.cpNamespace" .)) $l }}{{ end -}}
{{- $l | toJson -}}
{{- end -}}

{{/* The registry policy of the platform team (controlPlane.policy.registry) as JSON: {defaultMode, namespaces, platform, breakGlass}. The identity lists are the lists the admission guard has rendered in. */}}
{{- define "oa.regPolicy" -}}
{{- $r := ((.Values.controlPlane | default dict).policy | default dict).registry | default dict -}}
{{- $a := $r.approval | default dict -}}
{{- dict "defaultMode" ($a.defaultMode | default "self") "namespaces" ($a.namespaces | default dict) "platform" ($r.platformApproverIdentities | default list) "breakGlass" ($r.breakGlassIdentities | default list) | toJson -}}
{{- end -}}

{{/* The registry block of the policy file the controller reads (only with the registry on; catalog.PolicyRegistry): the served namespaces, the modes, the identity lists and the deny list. */}}
{{- define "oa.regPolicyFile" -}}
{{- $r2 := (((.Values.controlPlane | default dict).registry) | default dict) -}}
{{- $r := ((.Values.controlPlane | default dict).policy | default dict).registry | default dict -}}
{{- $a := $r.approval | default dict -}}
{{- $b := $r.blocked | default dict -}}
{{- dict "platformNamespace" (include "oa.cpNamespace" .) "namespaces" (include "oa.regNamespaces" . | fromJsonArray) "approval" (dict "defaultMode" ($a.defaultMode | default "self") "namespaces" ($a.namespaces | default dict)) "platformApproverIdentities" ($r.platformApproverIdentities | default list) "breakGlassIdentities" ($r.breakGlassIdentities | default list) "gitOpsIdentities" ($r.gitOpsIdentities | default list) "blocked" (dict "digests" ($b.digests | default list) "origins" ($b.origins | default list)) "allowedRemoteOrigins" ($r.allowedRemoteOrigins | default list) "quota" (include "oa.regQuota" . | fromJson) "gateways" (include "oa.regGatewayCaps" . | fromJson) "agentStatusRate" (int64 (default 20 $r2.agentStatusRate)) | toJson -}}
{{- end -}}

{{/* The caps of the tool gateways the controller renders (ADR 0033 Amendment 7, point 4), as JSON {maxPerNamespace, max}. The defaults are the design targets of section 7. */}}
{{- define "oa.regGatewayCaps" -}}
{{- $r := (((.Values.controlPlane | default dict).registry) | default dict) -}}
{{- dict "maxPerNamespace" (int64 (default 20 $r.maxGatewaysPerNamespace)) "max" (int64 (default 200 $r.maxGateways)) | toJson -}}
{{- end -}}

{{/* The settings of the tool gateways of the registry for the catalog (tools.toolhive.registryGateways, ADR 0033 Amendment 7), as JSON: the one Role of every gateway, the
chart's shared identity settings, the port, the prefix and the two callers a gateway admits (the same two peers as openagentix-vmcp-ingress in networkpolicy.yaml). */}}
{{- define "oa.regGatewaySettings" -}}
{{- $n := .Values.networkPolicy -}}
{{- $peers := list (dict "namespace" $n.substrate.namespace "podLabels" $n.substrate.egressPodLabels) -}}
{{- if .Values.kagent.enabled }}{{ $peers = append $peers (dict "namespace" .Values.kagent.namespace "podLabels" $n.controllerPodLabels) }}{{ end -}}
{{- dict "role" "openagentix-registry-gateway" "identityConfig" .Values.mcp.virtual.incomingAuth.oidc.name "port" (int .Values.mcp.virtual.port) "prefixFormat" .Values.mcp.virtual.prefixFormat "linkTimeout" (toString .Values.kagent.remoteMCPServer.timeout) "linkTokenSeconds" (int .Values.mcp.virtual.incomingAuth.oidc.tokenExpirationSeconds) "peers" $peers | toJson -}}
{{- end -}}

{{/* The object counts of the ResourceQuota of a served namespace (controlPlane.registry.quota), as JSON {toolServers, toolServerVersions, toolProfiles, toolProfileVersions, registryApprovals}. The defaults are the design targets of ADR 0033 section 7. */}}
{{- define "oa.regQuota" -}}
{{- $q := (((.Values.controlPlane | default dict).registry) | default dict).quota | default dict -}}
{{- $out := dict -}}
{{- range $k, $d := dict "toolServers" 1000 "toolServerVersions" 10000 "toolProfiles" 2000 "toolProfileVersions" 10000 "registryApprovals" 50000 -}}
{{- $_ := set $out $k (int64 (default $d (get $q $k))) -}}
{{- end -}}
{{- $out | toJson -}}
{{- end -}}

{{/* Fails the render when controlPlane.registry is not usable. Prints nothing. Called by control-plane-registry.yaml. */}}
{{- define "oa.regCheck" -}}
{{- $c := .Values.controlPlane | default dict -}}
{{- $r := $c.registry | default dict -}}
{{- if and (hasKey $r "enabled") (not (kindIs "bool" $r.enabled)) }}{{ fail "controlPlane.registry.enabled must be true or false" }}{{ end -}}
{{- if and $r.enabled (not $c.enabled) }}{{ fail "controlPlane.registry.enabled needs controlPlane.enabled=true (the controller serves the registry)" }}{{ end -}}
{{- if $r.enabled -}}
{{- /* ADR 0033, section 4: without both switches of ADR 0031 every tool gateway pod can read every team's credential Secret, and a derived Secret name would isolate nothing */ -}}
{{- if not (and .Values.mcp.enabled .Values.mcp.virtual.ownServiceAccounts) }}{{ fail "controlPlane.registry.enabled needs mcp.enabled=true and mcp.virtual.ownServiceAccounts=true (ADR 0033, section 4: otherwise every tool gateway pod could read every team's credential Secret)" }}{{ end -}}
{{- if not .Values.mcp.serversNamespace }}{{ fail "controlPlane.registry.enabled needs mcp.serversNamespace to be set (ADR 0033, section 4; ADR 0031 Amendment 1): image servers and their runners must live apart from the tool gateways' Secrets" }}{{ end -}}
{{- /* ADR 0033 Amendment 7: the audience of a registry gateway is its own name, so the shared identity settings must be oidc */ -}}
{{- if ne (toString .Values.mcp.virtual.incomingAuth.type) "oidc" }}{{ fail "controlPlane.registry.enabled needs mcp.virtual.incomingAuth.type=oidc (ADR 0033 Amendment 7: each registry tool gateway takes calls only with its own audience)" }}{{ end -}}
{{- range $k := list "maxGatewaysPerNamespace" "maxGateways" -}}
{{- if hasKey $r $k -}}
{{- $v := get $r $k -}}
{{- if not (and (or (kindIs "float64" $v) (kindIs "int64" $v) (kindIs "int" $v)) (eq (float64 (int64 $v)) (float64 $v)) (ge (int64 $v) 1) (le (int64 $v) 100000)) }}{{ fail (printf "controlPlane.registry.%s must be a whole number from 1 to 100000, got %v" $k $v) }}{{ end -}}
{{- end -}}
{{- end -}}
{{- if gt (int64 (index (include "oa.regGatewayCaps" . | fromJson) "maxPerNamespace")) (int64 (index (include "oa.regGatewayCaps" . | fromJson) "max")) }}{{ fail "controlPlane.registry.maxGatewaysPerNamespace must not be more than controlPlane.registry.maxGateways" }}{{ end -}}
{{- if hasKey $r "agentStatusRate" -}}
{{- if not (and (or (kindIs "float64" $r.agentStatusRate) (kindIs "int64" $r.agentStatusRate) (kindIs "int" $r.agentStatusRate)) (eq (float64 (int64 $r.agentStatusRate)) (float64 $r.agentStatusRate)) (ge (int64 $r.agentStatusRate) 1) (le (int64 $r.agentStatusRate) 1000)) }}{{ fail (printf "controlPlane.registry.agentStatusRate must be a whole number from 1 to 1000, got %v" $r.agentStatusRate) }}{{ end -}}
{{- end -}}
{{- $qt := $r.quota | default dict -}}
{{- if not (kindIs "map" $qt) }}{{ fail "controlPlane.registry.quota must be a map of the five counts: toolServers, toolServerVersions, toolProfiles, toolProfileVersions, registryApprovals" }}{{ end -}}
{{- range $k, $v := $qt -}}
{{- if not (has $k (list "toolServers" "toolServerVersions" "toolProfiles" "toolProfileVersions" "registryApprovals")) }}{{ fail (printf "controlPlane.registry.quota: unknown key %q (toolServers, toolServerVersions, toolProfiles, toolProfileVersions and registryApprovals only)" $k) }}{{ end -}}
{{- if not (and (or (kindIs "float64" $v) (kindIs "int64" $v) (kindIs "int" $v)) (eq (float64 (int64 $v)) (float64 $v)) (ge (int64 $v) 1) (le (int64 $v) 1000000)) }}{{ fail (printf "controlPlane.registry.quota.%s must be a whole number from 1 to 1000000, got %v" $k $v) }}{{ end -}}
{{- end -}}
{{- $ns := $r.namespaces | default list -}}
{{- if not (kindIs "slice" $ns) }}{{ fail "controlPlane.registry.namespaces must be a list of namespace names (empty: the controller's namespace)" }}{{ end -}}
{{- if gt (len $ns) 50 }}{{ fail "controlPlane.registry.namespaces lists more than 50 namespaces (slice 1 serves at most 50, one Role each)" }}{{ end -}}
{{- if ne (len $ns) (len (uniq $ns)) }}{{ fail "controlPlane.registry.namespaces lists a namespace twice" }}{{ end -}}
{{- range $n := $ns -}}
{{- if not (and (kindIs "string" $n) (regexMatch "^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$" $n)) }}{{ fail (printf "controlPlane.registry.namespaces entry %v is not a namespace name" $n) }}{{ end -}}
{{- end -}}
{{- $p := ((($c.policy | default dict).registry) | default dict) -}}
{{- $a := $p.approval | default dict -}}
{{- $modes := list "self" "two-person" -}}
{{- /* an empty defaultMode is a mistake, not the default: only the two modes are accepted, and a missing key means self */ -}}
{{- $dm := "self" -}}
{{- if hasKey $a "defaultMode" }}{{ $dm = $a.defaultMode }}{{ end -}}
{{- if eq (toString $dm) "policy" }}{{ fail "controlPlane.policy.registry.approval.defaultMode: the mode policy follows in release 0.5 (ADR 0033); use self or two-person" }}{{ end -}}
{{- if not (has (toString $dm) $modes) }}{{ fail (printf "controlPlane.policy.registry.approval.defaultMode %q must be self or two-person" (toString $dm)) }}{{ end -}}
{{- $nm := $a.namespaces | default dict -}}
{{- if not (kindIs "map" $nm) }}{{ fail "controlPlane.policy.registry.approval.namespaces must be a map of namespace name to {mode, approverContact}" }}{{ end -}}
{{- range $n, $v := $nm -}}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$" $n) }}{{ fail (printf "controlPlane.policy.registry.approval.namespaces key %q is not a namespace name" $n) }}{{ end -}}
{{- if not (kindIs "map" $v) }}{{ fail (printf "controlPlane.policy.registry.approval.namespaces.%s must be {mode, approverContact}" $n) }}{{ end -}}
{{- range $k, $_ := $v }}{{ if not (has $k (list "mode" "approverContact" "strictFrom")) }}{{ fail (printf "controlPlane.policy.registry.approval.namespaces.%s: unknown key %q (mode, approverContact and strictFrom only)" $n $k) }}{{ end }}{{ end -}}
{{- if and $v.strictFrom (not (and (kindIs "string" $v.strictFrom) (regexMatch "^[0-9]{4}-[0-9]{2}-[0-9]{2}(T[0-9:.]+(Z|[+-][0-9]{2}:[0-9]{2}))?$" $v.strictFrom))) }}{{ fail (printf "controlPlane.policy.registry.approval.namespaces.%s.strictFrom %v must be a date such as 2027-01-15 (UTC) or an RFC 3339 time, in quotes" $n $v.strictFrom) }}{{ end -}}
{{- if eq (toString $v.mode) "policy" }}{{ fail (printf "controlPlane.policy.registry.approval.namespaces.%s.mode: the mode policy follows in release 0.5 (ADR 0033); use self or two-person" $n) }}{{ end -}}
{{- if not (has (toString $v.mode) $modes) }}{{ fail (printf "controlPlane.policy.registry.approval.namespaces.%s.mode %q must be self or two-person" $n (toString $v.mode)) }}{{ end -}}
{{- if and $v.approverContact (not (and (kindIs "string" $v.approverContact) (regexMatch "^[^\\x00-\\x1f]{1,128}$" $v.approverContact))) }}{{ fail (printf "controlPlane.policy.registry.approval.namespaces.%s.approverContact must be a team or group name of at most 128 characters" $n) }}{{ end -}}
{{- end -}}
{{- $served := include "oa.regNamespaces" $ | fromJsonArray -}}
{{- range $f := list "platformApproverIdentities" "breakGlassIdentities" "gitOpsIdentities" -}}
{{- $l := (get $p $f) | default list -}}
{{- if not (kindIs "slice" $l) }}{{ fail (printf "controlPlane.policy.registry.%s must be a list of user names" $f) }}{{ end -}}
{{- if ne (len $l) (len (uniq $l)) }}{{ fail (printf "controlPlane.policy.registry.%s lists an identity twice" $f) }}{{ end -}}
{{- if gt (len $l) 32 }}{{ fail (printf "controlPlane.policy.registry.%s lists more than 32 identities" $f) }}{{ end -}}
{{- range $i := $l -}}
{{- if not (and (kindIs "string" $i) (regexMatch "^[^\\s\"'\\\\]{1,256}$" $i)) }}{{ fail (printf "controlPlane.policy.registry.%s entry %v must be a user name of at most 256 characters with no space, quote or backslash" $f $i) }}{{ end -}}
{{- /* a listed GitOps applier may publish and approve alone (ADR 0033 Amendment 5): a ServiceAccount of a served namespace is refused, because whoever can run a pod as it there could do both */ -}}
{{- if and (eq $f "gitOpsIdentities") (regexMatch "^system:serviceaccount:[^:]+:[^:]*$" $i) (has (index (splitList ":" $i) 2) $served) }}{{ fail (printf "controlPlane.policy.registry.gitOpsIdentities entry %s is a ServiceAccount of the served namespace %s: list an applier that lives outside the served namespaces" $i (index (splitList ":" $i) 2)) }}{{ end -}}
{{- end -}}
{{- end -}}
{{- /* The deny list (ADR 0033 Amendment 3, point 5). The render refuses what a simple shape rule can check and names the entry; the controller is the authority and refuses to start on an entry that has no normal form. An entry that has none blocks nothing, so it is never a warning. */ -}}
{{- $bl := $p.blocked | default dict -}}
{{- if not (kindIs "map" $bl) }}{{ fail "controlPlane.policy.registry.blocked must be {digests: [], origins: []}" }}{{ end -}}
{{- range $k, $_ := $bl }}{{ if not (has $k (list "digests" "origins")) }}{{ fail (printf "controlPlane.policy.registry.blocked: unknown key %q (digests and origins only)" $k) }}{{ end }}{{ end -}}
{{- range $f := list "digests" "origins" -}}
{{- $l := (get $bl $f) | default list -}}
{{- if not (kindIs "slice" $l) }}{{ fail (printf "controlPlane.policy.registry.blocked.%s must be a list" $f) }}{{ end -}}
{{- if gt (len $l) 1000 }}{{ fail (printf "controlPlane.policy.registry.blocked.%s lists more than 1000 entries" $f) }}{{ end -}}
{{- if ne (len $l) (len (uniq $l)) }}{{ fail (printf "controlPlane.policy.registry.blocked.%s lists an entry twice" $f) }}{{ end -}}
{{- range $e := $l -}}
{{- if eq $f "digests" -}}
{{- if not (and (kindIs "string" $e) (regexMatch "^sha256:[0-9a-f]{64}$" $e)) }}{{ fail (printf "controlPlane.policy.registry.blocked.digests entry %v must be an image digest: sha256: and 64 lower case hex characters. An entry in another form could never match, so it is refused" $e) }}{{ end -}}
{{- else -}}
{{- if not (and (kindIs "string" $e) (regexMatch "^https?://([A-Za-z0-9.-]+|\\[[0-9A-Fa-f:.]+\\])(:([1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5]))?$" $e)) }}{{ fail (printf "controlPlane.policy.registry.blocked.origins entry %v must be an origin: http:// or https://, a host, and a port from 1 to 65535 if any; ASCII only, no wildcard, no path, no user name (an international name as punycode). Only http and https origins can match a source, and an entry in any other form could never match, so it is refused" $e) }}{{ end -}}
{{- /* a host of digits and dots must be an IPv4 address in its plain form: no leading zero, no short form, no part above 255 */ -}}
{{- if and (kindIs "string" $e) (regexMatch "^https?://[0-9.]+(:[0-9]+)?$" $e) (not (regexMatch "^https?://((0|[1-9][0-9]?|1[0-9]{2}|2[0-4][0-9]|25[0-5])[.]){3}(0|[1-9][0-9]?|1[0-9]{2}|2[0-4][0-9]|25[0-5])(:[0-9]+)?$" $e)) }}{{ fail (printf "controlPlane.policy.registry.blocked.origins entry %v has an IPv4 host that is not in its plain form (four parts from 0 to 255, no leading zero), so it could never match and is refused" $e) }}{{ end -}}
{{- if and (kindIs "string" $e) (or (regexMatch "^https?://([^/:\\[]*[.][.]|[.])" $e) (and (regexMatch "^https?://([^/:\\[]*[.])?([0-9]+|0[xX][^.:]*)[.]?(:[0-9]+)?$" $e) (not (regexMatch "^https?://[0-9.]+(:[0-9]+)?$" $e)))) }}{{ fail (printf "controlPlane.policy.registry.blocked.origins entry %v has an empty label (two dots in a row, or a dot first) or a last label that is a number or starts with 0x (a host name that looks like an address), so it could never match and is refused" $e) }}{{ end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- /* The origin allow-list for remote servers (ADR 0033 Amendment 6, point 3): the shape of the deny list's origins, and http only for a host inside the cluster. */ -}}
{{- $al := $p.allowedRemoteOrigins | default list -}}
{{- if not (kindIs "slice" $al) }}{{ fail "controlPlane.policy.registry.allowedRemoteOrigins must be a list of origins" }}{{ end -}}
{{- if gt (len $al) 1000 }}{{ fail "controlPlane.policy.registry.allowedRemoteOrigins lists more than 1000 entries" }}{{ end -}}
{{- if ne (len $al) (len (uniq $al)) }}{{ fail "controlPlane.policy.registry.allowedRemoteOrigins lists an entry twice" }}{{ end -}}
{{- range $e := $al -}}
{{- if not (and (kindIs "string" $e) (regexMatch "^https?://([A-Za-z0-9.-]+|\\[[0-9A-Fa-f:.]+\\])(:([1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5]))?$" $e)) }}{{ fail (printf "controlPlane.policy.registry.allowedRemoteOrigins entry %v must be an origin: http:// or https://, a host, and a port from 1 to 65535 if any; ASCII only, no wildcard, no path, no user name (an international name as punycode). An entry in another form could never match, so it is refused" $e) }}{{ end -}}
{{- if and (kindIs "string" $e) (regexMatch "^https?://[0-9.]+(:[0-9]+)?$" $e) (not (regexMatch "^https?://((0|[1-9][0-9]?|1[0-9]{2}|2[0-4][0-9]|25[0-5])[.]){3}(0|[1-9][0-9]?|1[0-9]{2}|2[0-4][0-9]|25[0-5])(:[0-9]+)?$" $e)) }}{{ fail (printf "controlPlane.policy.registry.allowedRemoteOrigins entry %v has an IPv4 host that is not in its plain form (four parts from 0 to 255, no leading zero), so it is refused" $e) }}{{ end -}}
{{- if and (kindIs "string" $e) (or (regexMatch "^https?://([^/:\\[]*[.][.]|[.])" $e) (and (regexMatch "^https?://([^/:\\[]*[.])?([0-9]+|0[xX][^.:]*)[.]?(:[0-9]+)?$" $e) (not (regexMatch "^https?://[0-9.]+(:[0-9]+)?$" $e)))) }}{{ fail (printf "controlPlane.policy.registry.allowedRemoteOrigins entry %v has an empty label (two dots in a row, or a dot first) or a last label that is a number or starts with 0x (a host name that looks like an address), so it could never match and is refused" $e) }}{{ end -}}
{{- if and (kindIs "string" $e) (hasPrefix "http://" $e) (not (regexMatch "^http://[A-Za-z0-9-]+([.][A-Za-z0-9-]+)*[.]svc([.]cluster[.]local)?[.]?(:[0-9]+)?$" $e)) }}{{ fail (printf "controlPlane.policy.registry.allowedRemoteOrigins entry %v is http for a host outside the cluster. http is allowed only for a host that ends in .svc or .svc.cluster.local; use https for any other host" $e) }}{{ end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* "true" when the console's Playground takes AgentAccess grants (controlPlane.agentAccess.consolePlayground). */}}
{{- define "oa.aaConsoleOn" -}}
{{- $a := (.Values.controlPlane | default dict).agentAccess | default dict -}}
{{- if and (include "oa.aaOn" .) $a.consolePlayground -}}true{{- end -}}
{{- end -}}

{{/* The namespaces this chart installs anything into, as a JSON list. A rule of AgentAccess may never name a ServiceAccount there (ADR 0016). */}}
{{- define "oa.chartNamespaces" -}}
{{- $v := .Values -}}
{{- $l := list "kube-system" .Release.Namespace (include "oa.cpNamespace" .) -}}
{{- range $x := list (($v.kagent).namespace) (($v.gateway).namespace) ((($v.governance).a2a).namespace) (($v.bridge).namespace) (($v.bridge).agentNamespace) (($v.scheduling).namespace) (($v.mcp).namespace) (($v.mcp).serversNamespace) (($v.knowledge).namespace) (($v.notify).namespace) (($v.memory).namespace) (($v.observability).namespace) (($v.channels).namespace) (((($v.channels).kourier).broker).namespace) (($v.console).namespace) ((($v.controlPlane).containerAgents).namespace) -}}
{{- if $x }}{{ $l = append $l (toString $x) }}{{ end -}}
{{- end -}}
{{- $l | uniq | sortAlpha | toJson -}}
{{- end -}}

{{/* Fails the render when controlPlane.agentAccess is not usable. Prints nothing. Called by control-plane.yaml. */}}
{{- define "oa.aaCheck" -}}
{{- $c := .Values.controlPlane | default dict -}}
{{- $a := $c.agentAccess | default dict -}}
{{- $p := (($c.policy | default dict).access) | default dict -}}
{{- range $f := list "enabled" "consolePlayground" -}}
{{- if and (hasKey $a $f) (not (kindIs "bool" (get $a $f))) }}{{ fail (printf "controlPlane.agentAccess.%s must be true or false" $f) }}{{ end -}}
{{- end -}}
{{- if and $a.enabled (not $c.enabled) }}{{ fail "controlPlane.agentAccess.enabled needs controlPlane.enabled=true (the controller writes the access list)" }}{{ end -}}
{{- if $a.enabled -}}
{{- if not (include "oa.a2aGateOn" .) }}{{ fail "controlPlane.agentAccess.enabled needs governance.a2a.enabled=true (the gate enforces the rules)" }}{{ end -}}
{{- $m := $a.maxObjects -}}
{{- if not (or (kindIs "float64" $m) (kindIs "int64" $m) (kindIs "int" $m)) }}{{ fail "controlPlane.agentAccess.maxObjects must be a whole number" }}{{ end -}}
{{- $mg := $p.maxGrants -}}
{{- if not (or (kindIs "float64" $mg) (kindIs "int64" $mg) (kindIs "int" $mg)) }}{{ fail "controlPlane.policy.access.maxGrants must be a whole number" }}{{ end -}}
{{- if or (lt (int $mg) 1) (gt (int $mg) 31) }}{{ fail (printf "controlPlane.policy.access.maxGrants must be 1 to 31, got %v (maxGrants times 16 agents per rule may not pass the 500 entries of the access list)" $mg) }}{{ end -}}
{{- if lt (int $m) (int $mg) }}{{ fail "controlPlane.agentAccess.maxObjects must be at least controlPlane.policy.access.maxGrants" }}{{ end -}}
{{- $cn := $p.callerNamespaces | default list -}}
{{- if not (kindIs "slice" $cn) }}{{ fail "controlPlane.policy.access.callerNamespaces must be a list of namespace names (an empty list refuses every rule)" }}{{ end -}}
{{- $chartNs := include "oa.chartNamespaces" . | fromJsonArray -}}
{{- range $n := $cn -}}
{{- if not (and (kindIs "string" $n) (regexMatch "^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$" $n)) }}{{ fail (printf "controlPlane.policy.access.callerNamespaces entry %v is not a namespace name" $n) }}{{ end -}}
{{- if has $n $chartNs }}{{ fail (printf "controlPlane.policy.access.callerNamespaces lists %q, a namespace this chart installs into (or kube-system): any pod there would be a caller. Use a namespace of your own" $n) }}{{ end -}}
{{- end -}}
{{- if ne (len $cn) (len ($cn | uniq)) }}{{ fail "controlPlane.policy.access.callerNamespaces lists a namespace twice" }}{{ end -}}
{{- $am := $p.allowedMethods | default list -}}
{{- if or (not (kindIs "slice" $am)) (not $am) }}{{ fail "controlPlane.policy.access.allowedMethods must be a list of at least one method" }}{{ end -}}
{{- range $x := $am -}}
{{- if not (has $x (list "SendMessage" "SendStreamingMessage" "GetTask" "CancelTask" "SubscribeToTask")) }}{{ fail (printf "controlPlane.policy.access.allowedMethods entry %v is not a method a rule may list (SendMessage, SendStreamingMessage, GetTask, CancelTask, SubscribeToTask; never ListTasks or a push notification method)" $x) }}{{ end -}}
{{- end -}}
{{- if ne (len $am) (len ($am | uniq)) }}{{ fail "controlPlane.policy.access.allowedMethods lists a method twice" }}{{ end -}}
{{- if $a.consolePlayground -}}
{{- $cn2 := .Values.console | default dict -}}
{{- if not (and $cn2.enabled (($cn2.playground | default dict).enabled)) }}{{ fail "controlPlane.agentAccess.consolePlayground needs console.enabled=true and console.playground.enabled=true" }}{{ end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* The access block of the controller's policy file (ADR 0016) as JSON: the operator's three keys and what the chart derives from its own caller rules. */}}
{{- define "oa.aaPolicy" -}}
{{- $a := .Values.controlPlane.agentAccess -}}
{{- $p := .Values.controlPlane.policy.access -}}
{{- $rules := include "oa.a2aRules" . | fromJson -}}
{{- $sas := list -}}
{{- $uids := list -}}
{{- range $r := $rules.callers -}}
{{- $owner := printf "key:%s" $r.name -}}
{{- if $r.serviceAccount -}}
{{- $owner = printf "%s/%s" $r.serviceAccount.namespace $r.serviceAccount.name -}}
{{- $sas = append $sas $owner -}}
{{- end -}}
{{- $u := $r.userId -}}
{{- $e := dict "owner" $owner -}}
{{- range $k := list "exact" "prefix" "fixed" -}}{{ if get $u $k }}{{ $_ := set $e $k (get $u $k) }}{{ end }}{{- end -}}
{{- $uids = append $uids $e -}}
{{- end -}}
{{- $grantees := list -}}
{{- if include "oa.aaConsoleOn" . -}}
{{- range $r := $rules.callers -}}
{{- if eq $r.name "console" -}}
{{- $grantees = append $grantees (dict "name" "console" "serviceAccount" (dict "namespace" $r.serviceAccount.namespace "name" $r.serviceAccount.name) "userId" (dict "prefix" $r.userId.prefix) "methods" ($r.methods | default (list "SendMessage" "SendStreamingMessage"))) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- dict "callerNamespaces" ($p.callerNamespaces | default list) "allowedMethods" $p.allowedMethods "maxGrants" (int $p.maxGrants) "gateNamespace" .Values.governance.a2a.namespace "grantees" $grantees "reserved" (dict "serviceAccounts" ($sas | sortAlpha) "userIds" $uids) | toJson -}}
{{- end -}}

{{/* The workload namespace of container agents. */}}
{{- define "oa.caNamespace" -}}
{{- .Values.controlPlane.containerAgents.namespace -}}
{{- end -}}

{{/* Tools for container agents (ADR 0019): the profiles opened to them, as a JSON list of {name, server, audience, url, port}. [] unless container
agents are on and controlPlane.containerAgents.toolProfiles lists a profile. Fails the render for a malformed list. Safe to include from several templates. */}}
{{- define "oa.caToolProfiles" -}}
{{- $out := list -}}
{{- if include "oa.caOn" . -}}
{{- $ca := .Values.controlPlane.containerAgents -}}
{{- $l := $ca.toolProfiles | default list -}}
{{- if not (kindIs "slice" $l) }}{{ fail "controlPlane.containerAgents.toolProfiles must be a list of mcp.profiles names" }}{{ end -}}
{{- if $l -}}
{{- if not .Values.mcp.enabled }}{{ fail "controlPlane.containerAgents.toolProfiles needs mcp.enabled=true: the profiles live on the tool gateway" }}{{ end -}}
{{- $_ := include "oa.profilesCheck" . -}}
{{- $m := .Values.mcp -}}
{{- $sat := $ca.serviceAccountTokens | default dict -}}
{{- range $f := list "issuer" "jwksUrl" -}}
{{- if not (regexMatch "^https://[a-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._~/-]*)?$" (toString (get $sat $f))) }}{{ fail (printf "controlPlane.containerAgents.serviceAccountTokens.%s must be an https URL without user, query or fragment" $f) }}{{ end -}}
{{- end -}}
{{- if ne (len $l) (len (uniq $l)) }}{{ fail "controlPlane.containerAgents.toolProfiles lists a profile twice" }}{{ end -}}
{{- $names := list -}}{{- range $p := ($m.profiles | default list) }}{{ $names = append $names $p.name }}{{ end -}}
{{- range $x := $l -}}
{{- if not (and (kindIs "string" $x) (has $x $names)) }}{{ fail (printf "controlPlane.containerAgents.toolProfiles lists %q, which is not in mcp.profiles (%s)" (toString $x) (join ", " $names)) }}{{ end -}}
{{- $srv := printf "%s-%s-workload" $m.virtual.name $x -}}
{{- range $n := $names }}{{ if eq (printf "%s-%s" $m.virtual.name $n) $srv }}{{ fail (printf "the workload tool server %q of profile %q collides with the server of profile %q: rename that profile" $srv $x $n) }}{{ end }}{{ end -}}
{{- $out = append $out (dict "name" $x "server" $srv "audience" (printf "%s-%s-workload" $m.virtual.incomingAuth.oidc.audience $x) "url" (printf "http://vmcp-%s.%s.svc.cluster.local:%d/mcp" $srv $m.namespace (int $m.virtual.port)) "port" (int $m.virtual.port)) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $out | toJson -}}
{{- end -}}

{{/* Namespace of the controller: controlPlane.namespace, else the release namespace. */}}
{{- define "oa.cpNamespace" -}}
{{- default .Release.Namespace .Values.controlPlane.namespace -}}
{{- end -}}

{{/* The platform catalog the controller reads (services/control-plane/README.md, "The catalog"), as pretty JSON. It is derived from the
SAME values and helpers that render the chart agents (kagent.yaml), so the two cannot drift. What only one adapter needs is in that
adapter's own section (runtime.kagent, tools.toolhive). It holds no secret: names, URLs, tool names, prompts and digest-pinned skill references only. Fails the render for a skill that is not digest-pinned (the controller refuses the file). */}}
{{- define "oa.cpCatalog" -}}
{{- $k := .Values.kagent -}}
{{- $models := list -}}{{- range .Values.gateway.models }}{{ $models = append $models .name }}{{ end -}}
{{- $profiles := list -}}
{{- $chartProfiles := list -}}
{{- if and .Values.mcp.enabled $k.remoteMCPServer.enabled -}}
{{- $_ := include "oa.profilesCheck" . -}}
{{- $wl := dict -}}{{- range $w := (include "oa.caToolProfiles" . | fromJsonArray) }}{{ $_ := set $wl $w.name $w }}{{ end -}}
{{- range $p := (.Values.mcp.profiles | default list) -}}
{{- /* a diagnostics profile is left out of the catalog, and so of the AgentTemplate guard, unless definitions may use it (ADR 0025) */ -}}
{{- /* a profile that lists an endpoint tool is left out too, unless every endpoint has allowDefinitions (ADR 0026 A6) */ -}}
{{- /* A profile left out is listed under chartProfiles instead: the console shows it (chart agents use it), the controller never resolves it, so what a definition may select does not change. */ -}}
{{- $e := dict "name" $p.name "toolServer" (printf "%s-%s" $k.remoteMCPServer.name $p.name) "codeMode" (eq (toString (default false $p.codeMode)) "true") "tools" (include "oa.profileToolNames" (dict "root" $ "profile" $p) | fromJsonArray) -}}
{{- /* issue 389: the profile's own tool server object and the backends it draws its tools from, so the controller can say whether it is ready */ -}}
{{- $bk := list -}}{{- range $w := (keys $p.tools | sortAlpha) }}{{ $bk = append $bk (include "oa.groupWorkload" (dict "root" $ "profile" $p "w" $w)) }}{{ end -}}
{{- $_ := set $e "virtualServer" (printf "%s-%s" $.Values.mcp.virtual.name $p.name) -}}
{{- $_ := set $e "backends" $bk -}}
{{- if and (or (not (include "oa.diagProfile" (dict "root" $ "profile" $p))) (($.Values.diagnostics | default dict).allowDefinitions)) (include "oa.epOpen" (dict "root" $ "profile" $p)) -}}
{{- with (get $wl $p.name) }}{{ $_ := set $e "workload" (dict "url" .url "audience" .audience "namespace" $.Values.mcp.namespace "podSelector" (dict "app" "virtualmcpserver" "toolhive-name" .server) "port" (int .port)) }}{{ end -}}
{{- $profiles = append $profiles $e -}}
{{- else -}}
{{- $chartProfiles = append $chartProfiles $e -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $knOn := and .Values.knowledge.enabled .Values.mcp.enabled -}}
{{- $knowledge := dict "available" false "tools" (list) "prompt" "" -}}
{{- if $knOn }}{{ $knowledge = dict "available" true "tools" (include "oa.knowledgeTools" . | fromJsonArray) "prompt" (include "oa.knowledgeAgentPrompt" . | trim) }}{{ end -}}
{{- $ntOn := and .Values.notify.enabled .Values.mcp.enabled -}}
{{- $notify := dict "available" false "tools" (list) "prompt" "" -}}
{{- if $ntOn }}{{ $notify = dict "available" true "tools" (include "oa.notifyTools" . | fromJsonArray) "prompt" (include "oa.notifyAgentPrompt" . | trim) }}{{ end -}}
{{- $memory := dict "available" (eq (include "oa.memoryEnabled" .) "true") "expiryEnabled" (ternary true false (and .Values.memory.expiry.enabled $k.enabled)) "defaultTtlDays" (int .Values.controlPlane.memoryDefaultTtlDays) "prompt" (trim .Values.memory.agentPrompt) -}}
{{- $skills := dict -}}
{{- range $n, $s := (.Values.skills | default dict) -}}
{{- if not (regexMatch "@sha256:[0-9a-f]{64}$" (toString $s.oci)) }}{{ fail (printf "skill %q must be a digest-pinned OCI ref (...@sha256:<64 hex>), got %q: the control plane catalog lists every skill" $n (toString $s.oci)) }}{{ end -}}
{{- $_ := set $skills $n $s.oci -}}
{{- end -}}
{{- $env := list -}}
{{- if and (include "oa.obsOn" .) .Values.observability.baggage }}{{ $env = append $env (dict "name" "OTEL_PROPAGATORS" "value" (include "oa.obsPropagators" .)) }}{{ end -}}
{{- $gate := "" -}}
{{- if include "oa.a2aGateOn" . }}{{ $gate = include "oa.a2aGateUrl" . }}{{ end -}}
{{- $reserved := list -}}
{{- range .Values.agents }}{{ $reserved = append $reserved .name }}{{ end -}}
{{- /* Names a definition may not take IN THE AGENTS NAMESPACE (the controller applies this list to namespaces.agents only), because its objects would
collide with chart objects. A definition's gateway user is "<namespace>.<name>", which can never equal a chart user (a plain name), so the gateway users
are no longer a reason; the list still covers every user the installer registers (ModelConfig annotation openagentix.io/agent: every agent and "memory";
Deployment annotations openagentix.io/gateway-user*: "kb" and "kb-extract"), because those names belong to the platform's services; tests/run.sh derives
the users from the render and fails if one is missing. */ -}}
{{- $reserved = concat $reserved (list "kb" "kb-extract" "memory") -}}
{{- /* the base name of every virtualKeySecret override (<base>-virtual-key; a name without that ending counts whole), memory's key included */ -}}
{{- range .Values.agents }}{{ if .virtualKeySecret }}{{ $reserved = append $reserved (trimSuffix "-virtual-key" (toString .virtualKeySecret)) }}{{ end }}{{ end -}}
{{- if eq (include "oa.memoryEnabled" .) "true" }}{{ $reserved = append $reserved (trimSuffix "-virtual-key" (toString .Values.memory.modelConfig.virtualKeySecret)) }}{{ end -}}
{{- /* the suffix (after gateway-) of every ModelConfig name that is not gateway-<agent>: a definition of that name would get that ModelConfig */ -}}
{{- range .Values.agents }}{{ if and .modelConfigName (ne (toString .modelConfigName) (printf "gateway-%s" .name)) }}{{ $reserved = append $reserved (trimPrefix "gateway-" (toString .modelConfigName)) }}{{ end }}{{ end -}}
{{- if eq (include "oa.memoryEnabled" .) "true" }}{{ $reserved = append $reserved (trimPrefix "gateway-" (toString .Values.memory.modelConfig.name)) }}{{ end -}}
{{- $reserved = uniq $reserved -}}
{{- $cat := dict
    "adapters" (dict "runtime" "kagent" "modelGateway" "agentgateway" "tools" "toolhive")
    "namespaces" (dict "agents" $k.namespace "gateway" .Values.gateway.namespace "tools" .Values.mcp.namespace)
    "gatewayBaseUrl" (include "oa.gatewayBaseUrl" .)
    "models" $models
    "runtime" (dict "kagent" (dict "harnessImage" $k.harnessImage "workerPool" $k.workerPool "snapshotLocation" $k.snapshotLocation "harnessEnv" $env "memoryModelConfig" .Values.memory.modelConfig.name))
    "tools" (dict "toolhive" (dict "codeModeTool" "execute_tool_script" "profiles" $profiles))
    "knowledge" $knowledge
    "notify" $notify
    "memory" $memory
    "skills" $skills
    "gateUrl" $gate
    "reservedNames" $reserved -}}
{{- if include "oa.epOn" . }}{{ $_ := set $cat.namespaces "endpoints" (include "oa.epNamespaces" . | fromJsonArray) }}{{ end -}}
{{- if $chartProfiles }}{{ $_ := set $cat.tools.toolhive "chartProfiles" $chartProfiles }}{{ end -}}
{{- if include "oa.regOn" . }}{{ $_ := set $cat.tools.toolhive "registryGateways" (include "oa.regGatewaySettings" . | fromJson) }}{{ $_ := set $cat "registry" (dict "seedHashes" (index (include "oa.regSeeds" . | fromJson) "hashes") "seedOrigins" (index (include "oa.regSeeds" . | fromJson) "origins") "seedProfiles" (index (include "oa.regSeeds" . | fromJson) "profiles")) }}{{ end -}}
{{- if include "oa.serversNs" . }}{{ $_ := set $cat.namespaces "servers" (include "oa.serversNs" .) }}{{ end -}}
{{- if include "oa.caOn" . -}}
{{- $ca := .Values.controlPlane.containerAgents -}}
{{- $gp := int $ca.gatewayPodPort | default (int .Values.gateway.port) -}}
{{- $_ := set $cat.adapters "runtimes" (dict "builtin" "kagent" "container" "container") -}}
{{- $_ := set $cat.runtime "container" (dict "namespace" $ca.namespace "runtimeClassName" $ca.runtimeClassName "imagePullPolicy" ($ca.imagePullPolicy | default "Always") "gatewayNamespace" .Values.gateway.namespace "gatewayPodSelector" (dict "gateway.networking.k8s.io/gateway-name" .Values.gateway.name) "gatewayPort" $gp "gateNamespace" .Values.governance.a2a.namespace "gatePodSelector" (dict "app" "a2a-gate") "dnsNamespace" "kube-system") -}}
{{- $dnsX := include "oa.dnsExtraCIDRs" . | fromJsonArray -}}
{{- if $dnsX }}{{ $_ := set $cat.runtime.container "dnsExtraCIDRs" $dnsX }}{{ end -}}
{{- end -}}
{{- $cat | toPrettyJson -}}
{{- end -}}

{{/* The policy file the controller reads (README, "The policy"), as pretty JSON, from controlPlane.policy. */}}
{{- define "oa.cpPolicy" -}}
{{- $p := .Values.controlPlane.policy -}}
{{- $m := $p.memory | default dict -}}
{{- $e := $p.egress | default dict -}}
{{- $pol := dict
    "maxAgents" (int $p.maxAgents)
    "allowedModels" ($p.allowedModels | default list)
    "requireToolProfile" $p.requireToolProfile
    "allowedProfiles" ($p.allowedProfiles | default list)
    "allowKnowledge" $p.allowKnowledge
    "allowNotify" $p.allowNotify
    "allowedSkills" ($p.allowedSkills | default list)
    "memory" (dict "allowed" $m.allowed "maxTtlDays" (int $m.maxTtlDays) "requireExpiry" $m.requireExpiry)
    "egress" (dict "allowedOrigins" ($e.allowedOrigins | default list) "inClusterDestinations" ($e.inClusterDestinations | default list))
    "reservedNames" ($p.reservedNames | default list)
    "suspendAll" (default false $p.suspendAll) -}}
{{- /* ADR 0029: the one budget class of definitions; the key is absent when there is none, so the file is what it was */ -}}
{{- $def := (($p.budgetClasses | default dict).definitions | default "") -}}
{{- if $def }}{{ $_ := set $pol "budgetClass" $def }}{{ end -}}
{{- /* ADR 0016: the access block exists only with the switch on, so with it off the file is exactly what it was */ -}}
{{- if include "oa.aaOn" . }}{{ $_ := set $pol "access" (include "oa.aaPolicy" . | fromJson) }}{{ end -}}
{{- /* ADR 0033 Amendment 4: the registry block exists only with the registry on, so with it off the file is exactly what it was */ -}}
{{- if include "oa.regOn" . }}{{ $_ := set $pol "registry" (include "oa.regPolicyFile" . | fromJson) }}{{ end -}}
{{- if include "oa.caOn" . -}}
{{- $c := $p.runtimes.container -}}
{{- $_ := set $pol "allowedRuntimes" ($p.allowedRuntimes | default (list "builtin")) -}}
{{- $_ := set $pol "runtimes" (dict "container" (dict "images" ($c.images | default list) "defaultResources" $c.defaultResources "maxResources" $c.maxResources "maxAgents" (int $c.maxAgents))) -}}
{{- end -}}
{{- $pol | toPrettyJson -}}
{{- end -}}

{{/* Fails the render when controlPlane is malformed or the catalog makes it meaningless. Prints nothing. */}}
{{- define "oa.cpCheck" -}}
{{- $c := .Values.controlPlane -}}
{{- $p := $c.policy | default dict -}}
{{- $m := $p.memory | default dict -}}
{{- $e := $p.egress | default dict -}}
{{- if not .Values.kagent.enabled }}{{ fail "controlPlane.enabled needs kagent.enabled=true (it writes kagent objects)" }}{{ end -}}
{{- if not .Values.gateway.enabled }}{{ fail "controlPlane.enabled needs gateway.enabled=true (every built agent gets a key at the model gateway)" }}{{ end -}}
{{- if not .Values.gateway.models }}{{ fail "controlPlane.enabled needs at least one entry in gateway.models: the catalog would have no model to offer" }}{{ end -}}
{{- if eq .Values.kagent.namespace .Values.gateway.namespace }}{{ fail "controlPlane.enabled needs kagent.namespace and gateway.namespace to differ: the controller's Roles are one per namespace" }}{{ end -}}
{{- range $f := list "requireToolProfile" "allowKnowledge" "allowNotify" "suspendAll" }}
{{- if not (kindIs "bool" (get $p $f)) }}{{ fail (printf "controlPlane.policy.%s must be true or false" $f) }}{{ end }}
{{- end }}
{{- if not (kindIs "bool" $m.allowed) }}{{ fail "controlPlane.policy.memory.allowed must be true or false" }}{{ end }}
{{- if not (kindIs "bool" $m.requireExpiry) }}{{ fail "controlPlane.policy.memory.requireExpiry must be true or false" }}{{ end }}
{{- range $f := list (dict "n" "maxAgents" "v" $p.maxAgents "min" 0) (dict "n" "memory.maxTtlDays" "v" $m.maxTtlDays "min" 0) (dict "n" "memoryDefaultTtlDays (controlPlane level)" "v" $c.memoryDefaultTtlDays "min" 1) }}
{{- if not (or (kindIs "float64" $f.v) (kindIs "int64" $f.v) (kindIs "int" $f.v)) }}{{ fail (printf "controlPlane %s must be a whole number" $f.n) }}{{ end }}
{{- if lt (int $f.v) $f.min }}{{ fail (printf "controlPlane %s must be at least %d, got %v" $f.n $f.min $f.v) }}{{ end }}
{{- end }}
{{- if and $m.allowed (lt (int $m.maxTtlDays) 1) }}{{ fail "controlPlane.policy.memory.maxTtlDays must be at least 1 when memory.allowed is true" }}{{ end }}
{{- $models := list -}}{{- range .Values.gateway.models }}{{ $models = append $models .name }}{{ end -}}
{{- $profiles := list -}}{{- range $x := (.Values.mcp.profiles | default list) }}{{ $profiles = append $profiles $x.name }}{{ end -}}
{{- $skills := keys (.Values.skills | default dict) -}}
{{- range $f := list (dict "n" "allowedModels" "have" $models "what" "a gateway.models name") (dict "n" "allowedProfiles" "have" $profiles "what" "an mcp.profiles name") (dict "n" "allowedSkills" "have" $skills "what" "a name of the top-level skills") }}
{{- $l := (get $p $f.n) | default list }}
{{- if not (kindIs "slice" $l) }}{{ fail (printf "controlPlane.policy.%s must be a list (an empty list allows nothing, the single entry \"*\" allows everything)" $f.n) }}{{ end }}
{{- range $x := $l }}
{{- /* with the registry on, allowedProfiles also takes namespace/name and namespace/* of a served registry namespace (ADR 0033 Amendment 6, point 7) */ -}}
{{- $regForm := and (eq $f.n "allowedProfiles") (include "oa.regOn" $) (kindIs "string" $x) (contains "/" $x) -}}
{{- if $regForm -}}
{{- $parts := splitList "/" $x -}}
{{- if or (ne (len $parts) 2) (not (has (index $parts 0) (include "oa.regNamespaces" $ | fromJsonArray))) (not (or (eq (index $parts 1) "*") (and (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" (index $parts 1)) (le (len (index $parts 1)) 40)))) }}{{ fail (printf "controlPlane.policy.allowedProfiles lists %v, which is not namespace/name or namespace/* of a served registry namespace (served: %s; a name is a DNS label of at most 40 characters). A typo here would silently allow nothing" $x (join ", " (include "oa.regNamespaces" $ | fromJsonArray))) }}{{ end }}
{{- else -}}
{{- if not (and (kindIs "string" $x) (or (eq $x "*") (has $x $f.have))) }}{{ fail (printf "controlPlane.policy.%s lists %v, which is not %s (have: %s). A typo here would silently allow nothing" $f.n $x $f.what (join ", " $f.have)) }}{{ end }}
{{- end -}}
{{- end }}
{{- end }}
{{- if not (kindIs "slice" ($p.reservedNames | default list)) }}{{ fail "controlPlane.policy.reservedNames must be a list of names" }}{{ end }}
{{- $o := $e.allowedOrigins | default list -}}
{{- if not (kindIs "slice" $o) }}{{ fail "controlPlane.policy.egress.allowedOrigins must be a list of origins (an empty list allows no egress)" }}{{ end -}}
{{- /* the controller and the guard refuse the whole namespace of an endpoint of mcp.endpoints, so the render refuses a host in it too (the endpoint's own host forms are refused with their own sentence in oa.agentEgress) */ -}}
{{- $epNs := include "oa.epNamespaces" . | fromJsonArray -}}
{{- if $epNs -}}
{{- range $x := $o }}
{{- if kindIs "string" $x -}}
{{- $oh := regexReplaceAll "^https?://([^:/]+).*$" $x "${1}" -}}
{{- $in := include "oa.epInNs" (dict "host" $oh "nss" $epNs) -}}
{{- if and $in (not (include "oa.epHostNamed" (dict "host" $oh "forms" (include "oa.epHosts" $ | fromJsonArray)))) }}{{ fail (printf "controlPlane.policy.egress.allowedOrigins entry %s is inside the namespace %q of an entry of mcp.endpoints: the controller and the admission guard refuse every host of that namespace, and the controller would not start. Take it out of the list" $x $in) }}{{ end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $_ := include "oa.agentEgress" (dict "root" . "agent" (dict "name" "controlPlane.policy.egress.allowedOrigins" "egress" (dict "allow" $o))) -}}
{{- $ic := $e.inClusterDestinations | default list -}}
{{- if not (kindIs "slice" $ic) }}{{ fail "controlPlane.policy.egress.inClusterDestinations must be a list of host:port (an empty list allows no in-cluster destination)" }}{{ end -}}
{{- range $x := $ic }}
{{- if not (and (kindIs "string" $x) (regexMatch "^[a-z]([-a-z0-9]{0,61}[a-z0-9])?([.][a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)+:([1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5])$" $x)) }}{{ fail (printf "controlPlane.policy.egress.inClusterDestinations entry %v must be host:port with a namespace-qualified service name (service.namespace.svc:5000) and a numeric port: no scheme, no wildcard, no address" $x) }}{{ end }}
{{- $h := first (splitList ":" $x) }}
{{- if regexMatch "^[0-9.]+$" $h }}{{ fail (printf "controlPlane.policy.egress.inClusterDestinations entry %v is an address, not a service name" $x) }}{{ end }}
{{- /* never listable, whatever the operator wants: a name inside the tools, agents or gateway namespace or kube-system (it would reach a platform service around its own controls), or the Kubernetes API service. The controller refuses the same at start-up and the admission guard refuses them too. */ -}}
{{- $sns := include "oa.serversNs" $ -}}
{{- range $what, $fn := (dict "tools" $.Values.mcp.namespace "agents" $.Values.kagent.namespace "gateway" $.Values.gateway.namespace "kube-system" "kube-system" "servers" (default "kube-system" $sns)) }}
{{- if or (hasSuffix (printf ".%s" $fn) $h) (hasSuffix (printf ".%s.svc" $fn) $h) (hasSuffix (printf ".%s.svc.cluster.local" $fn) $h) }}{{ fail (printf "controlPlane.policy.egress.inClusterDestinations entry %v is inside the %s namespace %q: that would reach a platform service around its own controls and can never be listed" $x $what $fn) }}{{ end }}
{{- end }}
{{- if or (eq $h "kubernetes") (eq $h "kubernetes.default") (hasPrefix "kubernetes.default." $h) }}{{ fail (printf "controlPlane.policy.egress.inClusterDestinations entry %v is the Kubernetes API service and can never be listed" $x) }}{{ end }}
{{- if include "oa.epHostNamed" (dict "host" $h "forms" (include "oa.epHosts" $ | fromJsonArray)) }}{{ fail (printf "controlPlane.policy.egress.inClusterDestinations entry %v names the host of an entry of mcp.endpoints (in any form): that would reach the endpoint around its tool profile and can never be listed" $x) }}{{ end }}
{{- $inEp := include "oa.epInNs" (dict "host" $h "nss" (include "oa.epNamespaces" $ | fromJsonArray)) }}
{{- if $inEp }}{{ fail (printf "controlPlane.policy.egress.inClusterDestinations entry %v is inside the namespace %q of an entry of mcp.endpoints: the controller and the admission guard refuse every host of that namespace, and the controller would not start. Take it out of the list" $x $inEp) }}{{ end }}
{{- end }}
{{- if ne (len $ic) (len (uniq $ic)) }}{{ fail "controlPlane.policy.egress.inClusterDestinations lists an entry twice" }}{{ end -}}
{{- if and $p.allowNotify (not (and .Values.notify.enabled .Values.mcp.enabled)) }}{{ fail "controlPlane.policy.allowNotify needs notify.enabled=true and mcp.enabled=true: the catalog has no notify tools, so every definition asking for notify would be refused" }}{{ end -}}
{{- if $m.allowed -}}
{{- if not (include "oa.memoryEnabled" .) }}{{ fail "controlPlane.policy.memory.allowed needs the memory stack: it is installed only when a chart agent has memory.enabled (agents[].memory.enabled), see README Memory. Without it every definition asking for memory would be refused" }}{{ end -}}
{{- if and $m.requireExpiry (not .Values.memory.expiry.enabled) }}{{ fail "controlPlane.policy.memory.allowed with requireExpiry needs memory.expiry.enabled=true: without the expiry job the time limit of a memory is not enforced. Enable the job or set requireExpiry=false on purpose" }}{{ end -}}
{{- end -}}
{{- $ca := $c.containerAgents | default dict -}}
{{- if $ca.enabled -}}
{{- if not .Values.governance.a2a.enabled }}{{ fail "controlPlane.containerAgents.enabled needs governance.a2a.enabled=true: clients reach a container agent only through the A2A gate" }}{{ end -}}
{{- if not (regexMatch "^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$" (toString $ca.namespace)) }}{{ fail "controlPlane.containerAgents.namespace must be a namespace name" }}{{ end -}}
{{- range $what, $n := (dict "agents" .Values.kagent.namespace "gateway" .Values.gateway.namespace "tools" .Values.mcp.namespace "gate" .Values.governance.a2a.namespace "controller" (include "oa.cpNamespace" .) "kube-system" "kube-system" "release" .Release.Namespace) }}
{{- if eq $n $ca.namespace }}{{ fail (printf "controlPlane.containerAgents.namespace %q is the %s namespace: foreign code needs a namespace of its own" $ca.namespace $what) }}{{ end }}
{{- end }}
{{- $ar := $p.allowedRuntimes | default list -}}
{{- if not (kindIs "slice" $ar) }}{{ fail "controlPlane.policy.allowedRuntimes must be a list (builtin, container)" }}{{ end -}}
{{- range $x := $ar }}{{ if not (has $x (list "builtin" "container")) }}{{ fail (printf "controlPlane.policy.allowedRuntimes lists %v, which is not a runtime type (builtin, container)" $x) }}{{ end }}{{ end -}}
{{- range $x := (($p.runtimes | default dict).container | default dict).images | default list }}
{{- if not (regexMatch "^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+/$" (toString $x)) }}{{ fail (printf "controlPlane.policy.runtimes.container.images entry %v must be a registry prefix with a path and a trailing slash, for example ghcr.io/acme/agents/" $x) }}{{ end }}
{{- end }}
{{- end -}}
{{- if not (kindIs "slice" ($c.apiServerCIDRs | default list)) }}{{ fail "controlPlane.apiServerCIDRs must be a list of CIDRs" }}{{ end -}}
{{- range $x := ($c.apiServerCIDRs | default list) }}
{{- if not (and (kindIs "string" $x) (or (regexMatch "^([0-9]{1,3}[.]){3}[0-9]{1,3}/([0-9]|[12][0-9]|3[0-2])$" $x) (regexMatch "^[0-9a-fA-F:]*:[0-9a-fA-F:.]*/([0-9]{1,2}|1[01][0-9]|12[0-8])$" $x))) }}{{ fail (printf "controlPlane.apiServerCIDRs entry %v is not a CIDR (for example 10.0.0.0/24)" $x) }}{{ end }}
{{- end }}
{{- if not (or (kindIs "float64" $c.maxDefinitions) (kindIs "int64" $c.maxDefinitions) (kindIs "int" $c.maxDefinitions)) }}{{ fail "controlPlane.maxDefinitions must be a whole number" }}{{ end -}}
{{- if lt (int $c.maxDefinitions) 1 }}{{ fail (printf "controlPlane.maxDefinitions must be at least 1, got %v" $c.maxDefinitions) }}{{ end -}}
{{- if and $c.minRecreateInterval (not (regexMatch "^([0-9]+(\\.[0-9]+)?(ms|s|m|h))+$" (toString $c.minRecreateInterval))) }}{{ fail (printf "controlPlane.minRecreateInterval must be a duration with a unit, such as 90s or 5m (empty: the controller's default, 2m), got %v" $c.minRecreateInterval) }}{{ end -}}
{{- if and $c.minInterval (not (regexMatch "^([0-9]+(\\.[0-9]+)?(ms|s|m|h))+$" (toString $c.minInterval))) }}{{ fail (printf "controlPlane.minInterval must be a duration with a unit, such as 500ms or 2s (empty: the controller's default), got %v" $c.minInterval) }}{{ end -}}
{{- if not (kindIs "slice" $c.apiServerPorts) }}{{ fail "controlPlane.apiServerPorts must be a list of port numbers" }}{{ end -}}
{{- range $x := $c.apiServerPorts }}
{{- if not (and (or (kindIs "float64" $x) (kindIs "int64" $x) (kindIs "int" $x)) (ge (int $x) 1) (le (int $x) 65535)) }}{{ fail (printf "controlPlane.apiServerPorts entry %v is not a port number" $x) }}{{ end }}
{{- end }}
{{- end -}}

{{/* A string map as a CEL map literal: {"a": "b", ...} (used by the guard of the container runtime). */}}
{{- define "oa.celMap" -}}
{{- $p := list -}}{{- range $k, $v := . }}{{ $p = append $p (printf "%s: %s" (toJson $k) (toJson $v)) }}{{ end -}}
{ {{- join ", " $p -}} }
{{- end -}}

{{/* The platform the chart renders for: "" or "kubernetes" (the default) or "openshift". Anything else fails the render. */}}
{{- define "oa.platform" -}}
{{- $p := .Values.platform | default "" -}}
{{- if not (and (kindIs "string" $p) (has $p (list "" "kubernetes" "openshift"))) }}{{ fail (printf "platform must be empty, kubernetes or openshift, not %v" $p) }}{{ end -}}
{{- $p -}}
{{- end -}}

{{/* networkPolicy.dnsExtraCIDRs (ADR 0006 Amendment 4, issue #387): extra DNS destinations, as CIDRs, for a cluster whose pods ask an address that the cluster DNS
pod rule does not cover (a NodeLocal DNSCache address, or the kube-dns Service address). Returns the list as JSON ("[]" when empty). Port 53 to an address is a network path
to whatever listens there, so the list is narrow: at most 8 entries, no duplicate, each an IPv4 address with a prefix of /24 or longer or an IPv6 address with a prefix of /120
or longer, never an unspecified, multicast or IPv4-mapped address, never a /0. The Go loader (services/control-plane/internal/catalog, DNSExtraCIDRErrors) applies the same
rules, and charts/openagentix/tests/dns-extra-vectors.txt holds the vectors that both test suites run. The IPv6 syntax is checked by a regular expression because Sprig has no
CIDR parser; it is stricter than Go's (no embedded IPv4 form), so an entry that renders is never refused by the controller. */}}
{{- define "oa.dnsExtraCIDRs" -}}
{{- $v := .Values.networkPolicy.dnsExtraCIDRs | default list -}}
{{- if not (kindIs "slice" $v) }}{{ fail (printf "networkPolicy.dnsExtraCIDRs must be a list of CIDRs, got %v" $v) }}{{ end -}}
{{- if gt (len $v) 8 }}{{ fail (printf "networkPolicy.dnsExtraCIDRs has %d entries, at most 8 are allowed: port 53 to an address is a path to whatever listens there, so list only the cache or DNS addresses" (len $v)) }}{{ end -}}
{{- if ne (len $v) (len (uniq $v)) }}{{ fail "networkPolicy.dnsExtraCIDRs lists an entry twice" }}{{ end -}}
{{- $o := "(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])" -}}
{{- $v4 := printf "^(%s[.]){3}%s" $o $o -}}
{{- $h := "[0-9a-fA-F]{1,4}" -}}
{{- $v6 := "(H:){7}H|(H:){1,7}:|(H:){1,6}:H|(H:){1,5}(:H){1,2}|(H:){1,4}(:H){1,3}|(H:){1,3}(:H){1,4}|(H:){1,2}(:H){1,5}|H:(:H){1,6}|:((:H){1,7}|:)" | replace "H" $h -}}
{{- range $v }}
{{- if not (kindIs "string" .) }}{{ fail (printf "networkPolicy.dnsExtraCIDRs entry %v is not a string: write each as address/prefix, for example 10.96.0.10/32" .) }}{{ end -}}
{{- if or (hasSuffix "/0" .) (eq . "0.0.0.0/0") (eq . "::/0") }}{{ fail (printf "networkPolicy.dnsExtraCIDRs entry %q must not be 0.0.0.0/0, ::/0 or any other /0 prefix: it would open DNS egress to every address" .) }}{{ end -}}
{{- $is4 := regexMatch (printf "%s/([1-9]|[12][0-9]|3[0-2])$" $v4) . -}}
{{- $is6 := regexMatch (printf "^(%s)/([1-9]|[1-9][0-9]|1[01][0-9]|12[0-8])$" $v6) . -}}
{{- if not (or $is4 $is6) }}{{ fail (printf "networkPolicy.dnsExtraCIDRs entry %q is not a CIDR: write address/prefix, for example 10.96.0.10/32" .) }}{{ end -}}
{{- if and $is4 (not (regexMatch "/(2[4-9]|3[0-2])$" .)) }}{{ fail (printf "networkPolicy.dnsExtraCIDRs entry %q must have a prefix of /24 or longer (IPv4): port 53 to a wider range is a path to every host in it" .) }}{{ end -}}
{{- if and $is6 (not (regexMatch "/12[0-8]$" .)) }}{{ fail (printf "networkPolicy.dnsExtraCIDRs entry %q must have a prefix of /120 or longer (IPv6): port 53 to a wider range is a path to every host in it" .) }}{{ end -}}
{{- if or (and $is4 (regexMatch "^0[.]" .)) (and $is6 (regexMatch "^[0:]+/" .)) }}{{ fail (printf "networkPolicy.dnsExtraCIDRs entry %q must not be an unspecified address (0.0.0.0/8 or ::)" .) }}{{ end -}}
{{- if or (and $is4 (regexMatch "^(22[4-9]|23[0-9])[.]" .)) (and $is6 (regexMatch "^[fF]{2}[0-9a-fA-F]{2}:" .)) }}{{ fail (printf "networkPolicy.dnsExtraCIDRs entry %q must not be a multicast address" .) }}{{ end -}}
{{- if and $is6 (regexMatch (printf "(?i)^[0:]+ffff:%s:%s/" $h $h) .) }}{{ fail (printf "networkPolicy.dnsExtraCIDRs entry %q must not be an IPv4-mapped IPv6 address (write the IPv4 address)" .) }}{{ end -}}
{{- end -}}
{{- toJson $v -}}
{{- end -}}

{{/* networkPolicy.dnsExtraPodLabels (ADR 0006 Amendment 7, issue #387): extra DNS pods in kube-system, chosen by label (NodeLocal DNSCache: k8s-app=node-local-dns).
On GKE Dataplane V2 an ipBlock rule did not match traffic to the cache pods, a namespace and pod selector did. Returns the list of label maps as JSON ("[]" when empty).
The list is narrow: at most 4 entries, no duplicate, each a non-empty map of at most 3 labels that follow Kubernetes label syntax (key: optional DNS-subdomain prefix and a name; name and value at most 63 characters, alphanumeric at both ends; the value is not empty). An empty map would select every pod of kube-system. */}}
{{- define "oa.dnsExtraPodLabels" -}}
{{- $v := .Values.networkPolicy.dnsExtraPodLabels | default list -}}
{{- if not (kindIs "slice" $v) }}{{ fail (printf "networkPolicy.dnsExtraPodLabels must be a list of label maps, got %v" $v) }}{{ end -}}
{{- if gt (len $v) 4 }}{{ fail (printf "networkPolicy.dnsExtraPodLabels has %d entries, at most 4 are allowed" (len $v)) }}{{ end -}}
{{- if ne (len $v) (len (uniq $v)) }}{{ fail "networkPolicy.dnsExtraPodLabels lists an entry twice" }}{{ end -}}
{{- range $v }}
{{- if not (kindIs "map" .) }}{{ fail (printf "networkPolicy.dnsExtraPodLabels entry %v is not a map: write the labels of the DNS pods, for example {k8s-app: node-local-dns}" .) }}{{ end -}}
{{- if eq (len .) 0 }}{{ fail "networkPolicy.dnsExtraPodLabels entry is empty: it would select every pod of kube-system" }}{{ end -}}
{{- if gt (len .) 3 }}{{ fail (printf "networkPolicy.dnsExtraPodLabels entry %v has more than 3 labels" .) }}{{ end -}}
{{- range $k, $l := . }}
{{- if or (not (kindIs "string" $l)) (eq $l "") }}{{ fail (printf "networkPolicy.dnsExtraPodLabels label %s must have a non-empty string value" $k) }}{{ end -}}
{{- /* Kubernetes label syntax: key = optional DNS-subdomain prefix (at most 253) and "/" and a name; name and value at most 63 characters, alphanumeric at both ends */ -}}
{{- $nameRe := "^[A-Za-z0-9]([A-Za-z0-9_.-]*[A-Za-z0-9])?$" -}}
{{- $parts := splitList "/" $k -}}
{{- if gt (len $parts) 2 }}{{ fail (printf "networkPolicy.dnsExtraPodLabels key %q has more than one slash" $k) }}{{ end -}}
{{- $name := last $parts -}}
{{- if or (gt (len $name) 63) (not (regexMatch $nameRe $name)) }}{{ fail (printf "networkPolicy.dnsExtraPodLabels key %q is not a label key: the name after the optional prefix is 1 to 63 letters, digits, - _ . and starts and ends with a letter or digit" $k) }}{{ end -}}
{{- if eq (len $parts) 2 }}
{{- $prefix := first $parts -}}
{{- if or (eq $prefix "") (gt (len $prefix) 253) (not (regexMatch "^[a-z0-9]([a-z0-9-]*[a-z0-9])?([.][a-z0-9]([a-z0-9-]*[a-z0-9])?)*$" $prefix)) }}{{ fail (printf "networkPolicy.dnsExtraPodLabels key %q has a prefix that is not a DNS name (lower case, at most 253 characters)" $k) }}{{ end -}}
{{- end }}
{{- if or (gt (len $l) 63) (not (regexMatch $nameRe $l)) }}{{ fail (printf "networkPolicy.dnsExtraPodLabels label %s has a value that is not a label value: 1 to 63 letters, digits, - _ . and starts and ends with a letter or digit" $k) }}{{ end -}}
{{- end }}
{{- end -}}
{{- toJson $v -}}
{{- end -}}

{{/* The peers of the extra DNS rule, as a JSON list: ipBlock peers for networkPolicy.dnsExtraCIDRs, then kube-system pod selector peers for networkPolicy.dnsExtraPodLabels. */}}
{{- define "oa.dnsExtraPeers" -}}
{{- $peers := list -}}
{{- range (include "oa.dnsExtraCIDRs" . | fromJsonArray) }}{{ $peers = append $peers (dict "ipBlock" (dict "cidr" .)) }}{{ end -}}
{{- range (include "oa.dnsExtraPodLabels" . | fromJsonArray) }}{{ $peers = append $peers (dict "namespaceSelector" (dict "matchLabels" (dict "kubernetes.io/metadata.name" "kube-system")) "podSelector" (dict "matchLabels" .)) }}{{ end -}}
{{- toJson $peers -}}
{{- end -}}

{{/* One egress rule for networkPolicy.dnsExtraCIDRs and networkPolicy.dnsExtraPodLabels: UDP and TCP port 53 and nothing else, to those peers. Empty when both lists are empty, so a render without the values does not change.
Call it as: with (include "oa.dnsExtraRule" $) then nindent the result into the egress list. */}}
{{- define "oa.dnsExtraRule" -}}
{{- $c := include "oa.dnsExtraCIDRs" . | fromJsonArray -}}
{{- $l := include "oa.dnsExtraPodLabels" . | fromJsonArray -}}
{{- if or $c $l -}}
# DNS to the extra destinations of networkPolicy.dnsExtraCIDRs and networkPolicy.dnsExtraPodLabels (for example the node-local cache): port 53 only
- to:
{{- range $c }}
    - ipBlock: {cidr: {{ . | quote }}}
{{- end }}
{{- range $l }}
    - namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: kube-system}}
      podSelector: {matchLabels: {{ toJson . }}}
{{- end }}
  ports:
    - {protocol: UDP, port: 53}
    - {protocol: TCP, port: 53}
{{- end -}}
{{- end -}}

{{/* "true" on OpenShift, empty otherwise. On OpenShift no pod pins runAsUser, runAsGroup or fsGroup: the restricted-v2 SCC assigns them from the namespace range. */}}
{{- define "oa.openshift" -}}
{{- if eq (include "oa.platform" .) "openshift" }}true{{ end -}}
{{- end -}}

{{/* The image of a component the installer builds (ADR 0022): "repository:tag", "repository:tag@digest" when image.digest is set,
     "repository@digest" with an empty tag; an empty tag without a digest fails.
     image.digest must be sha256:<64 hex>; the render fails with the value path otherwise. Usage: include "oa.image" (list $x.image "bridge") */}}
{{- define "oa.image" -}}
{{- $i := index . 0 -}}{{- $path := index . 1 -}}
{{- $d := toString ($i.digest | default "") -}}{{- $t := toString ($i.tag | default "") -}}
{{- if $d -}}
{{- if not (regexMatch "^sha256:[0-9a-f]{64}$" $d) -}}{{- fail (printf "%s.image.digest must be sha256: followed by 64 lower case hex characters, got %q" $path $d) -}}{{- end -}}
{{- if $t -}}{{- printf "%s:%s@%s" $i.repository $t $d -}}{{- else -}}{{- printf "%s@%s" $i.repository $d -}}{{- end -}}
{{- else -}}
{{- if not $t -}}{{- fail (printf "%s.image.tag is empty and %s.image.digest is not set: set one of them" $path $path) -}}{{- end -}}
{{- printf "%s:%s" $i.repository $t -}}
{{- end -}}
{{- end -}}

{{/* ADR 0024: the PodDisruptionBudget of one Deployment or StatefulSet. Call it on its own line right after a "---" (or at the top of a file), with
dict "root" $ "name" <workload name> "app" <the app label of its selector> "ns" <its namespace>. It prints nothing when
availability.podDisruptionBudgets.enabled is false, so the render is then byte-identical to a render without it. The selector is the workload's own
selector plus the release and part-of labels, so a pod of another team with the same app label in the same namespace is not covered. */}}
{{- define "oa.pdb" -}}
{{- if .root.Values.availability.podDisruptionBudgets.enabled }}
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: {{ .name }}
  namespace: {{ .ns }}
  labels:
    app: {{ .app }}
    {{- include "oa.labels" .root | nindent 4 }}
spec:
  maxUnavailable: 1
  unhealthyPodEvictionPolicy: AlwaysAllow
  selector:
    matchLabels:
      app: {{ .app }}
      app.kubernetes.io/instance: {{ .root.Release.Name }}
      app.kubernetes.io/part-of: openagentix
---
{{- end }}
{{- end -}}

{{/* ADR 0024: availability.priorityClassName for a pod template ("" when unset). Fails the render when it is not a DNS-1123 subdomain.
Used in each pod template as: with (include "oa.priorityClass" $), then the field priorityClassName. */}}
{{- define "oa.priorityClass" -}}
{{- $n := toString .Values.availability.priorityClassName -}}
{{- if $n -}}
{{- if or (gt (len $n) 253) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$" $n)) }}{{ fail (printf "availability.priorityClassName %q must be empty or a DNS-1123 subdomain (lower-case letters, digits, '-' and '.', at most 253 characters)" $n) }}{{ end -}}
{{- $n -}}
{{- end -}}
{{- end -}}

{{/* ADR 0024: a replica count that an operator may set (governance.a2a.replicas, console.replicas, knowledge.kb.replicas). It must be a whole number of at
least 1; anything else (0, a negative number, a fraction, a string, nothing) fails the render with the value path and the range. Zero is refused because it
looks like "off" and is not: the enabled switches turn a workload off. Usage: include "oa.replicas" (dict "v" $x.replicas "path" "console.replicas") */}}
{{- define "oa.replicas" -}}
{{- $v := .v -}}
{{- if not (or (kindIs "float64" $v) (kindIs "int64" $v) (kindIs "int" $v)) }}{{ fail (printf "%s must be a whole number of at least 1, got %s" .path (toString $v)) }}{{ end -}}
{{- $f := float64 $v -}}
{{- if or (lt $f 1.0) (ne $f (floor $f)) }}{{ fail (printf "%s must be a whole number of at least 1, got %s" .path (toString $v)) }}{{ end -}}
{{- int $v -}}
{{- end -}}

{{/* ADR 0024 Amendment 2 (issue #336): how long a stopping pod lets the turns and streams in flight run on (console.drainSeconds,
governance.a2a.drainSeconds). A whole number from 1 to 600, 0 (the earlier behaviour: no drain setting is rendered and the grace period is the old fixed one), or null
(the default). Usage: include "oa.drainSeconds" (dict "v" $x.drainSeconds "path" "console.drainSeconds" "def" 120) */}}
{{- define "oa.drainSeconds" -}}
{{- $v := .v -}}
{{- if kindIs "invalid" $v }}{{ .def }}{{ else -}}
{{- if not (or (kindIs "float64" $v) (kindIs "int64" $v) (kindIs "int" $v)) }}{{ fail (printf "%s must be 0 or a whole number from 1 to 600 (seconds), got %s" .path (toString $v)) }}{{ end -}}
{{- $f := float64 $v -}}
{{- if or (lt $f 0.0) (gt $f 600.0) (ne $f (floor $f)) }}{{ fail (printf "%s must be 0 or a whole number from 1 to 600 (seconds), got %s" .path (toString $v)) }}{{ end -}}
{{- int $v -}}
{{- end -}}
{{- end -}}

{{/* ADR 0024: the spread of a workload with more than one replica over nodes and zones. The zone key is always soft (a score, never a filter: on a node without a zone
label, and on one node, every replica still schedules). The hostname key is soft by default and a filter with availability.topologySpread.whenUnsatisfiable=DoNotSchedule,
then with nodeTaintsPolicy Honor, so that a cordoned node does not count as an empty domain and a drain can move a replica. Prints nothing for one replica or with availability.topologySpread.enabled=false. matchLabelKeys counts the pods of one ReplicaSet only, so a
rollout does not skew the new pods. Usage, in a pod spec:  with (include "oa.spread" (dict "root" $ "app" "a2a-gate" "replicas" $n)), then nindent 6 */}}
{{- define "oa.spreadMode" -}}
{{- $m := .Values.availability.topologySpread.whenUnsatisfiable | default "ScheduleAnyway" -}}
{{- if not (has $m (list "ScheduleAnyway" "DoNotSchedule")) }}{{ fail "availability.topologySpread.whenUnsatisfiable must be ScheduleAnyway or DoNotSchedule" }}{{ end -}}
{{- $m -}}
{{- end -}}

{{- define "oa.spread" -}}
{{- if and (gt (int .replicas) 1) .root.Values.availability.topologySpread.enabled -}}
topologySpreadConstraints:
{{- range $key := list "kubernetes.io/hostname" "topology.kubernetes.io/zone" }}
  - maxSkew: 1
    topologyKey: {{ $key }}
    {{- if eq $key "kubernetes.io/hostname" }}
    whenUnsatisfiable: {{ include "oa.spreadMode" $.root }}
    {{- if eq (include "oa.spreadMode" $.root) "DoNotSchedule" }}
    nodeTaintsPolicy: Honor
    {{- end }}
    {{- else }}
    whenUnsatisfiable: ScheduleAnyway
    {{- end }}
    labelSelector:
      matchLabels:
        app: {{ $.app }}
    matchLabelKeys: [pod-template-hash]
{{- end }}
{{- end -}}
{{- end -}}

{{/* ADR 0024: a stopping pod keeps serving for 5 s while the Service endpoints drop it, so a rollout does not refuse new connections. The built-in sleep action
needs no shell in the image (Kubernetes 1.30 or newer). Used in the container of the gate and of the console. */}}
{{- define "oa.preStop" -}}
lifecycle:
  preStop:
    sleep: {seconds: 5}
{{- end -}}

{{/* ADR 0029: the budget classes of the one gateway policy. Validates gateway.policy.budgetClasses, the budgetClass of each chart agent and
controlPlane.policy.budgetClasses.definitions, and prints the classes as a JSON list ("[]" when there are none). Any fault fails the render.
Used by gateway.yaml (the conditional entries), kagent.yaml (the class of each chart agent, also with the gateway off) and
control-plane-guard.yaml (the class of definitions). */}}
{{- define "oa.budgetClasses" -}}
{{- $raw := .Values.gateway.policy.budgetClasses | default list -}}
{{- if not (kindIs "slice" $raw) }}{{ fail (printf "gateway.policy.budgetClasses must be a list, got %s" (kindOf $raw)) }}{{ end -}}
{{- if gt (len $raw) 15 }}{{ fail (printf "gateway.policy.budgetClasses has %d entries, at most 15 are allowed (the classes and the fallback must fit the 16 conditional entries of the gateway policy)" (len $raw)) }}{{ end -}}
{{- $names := dict -}}
{{- $out := list -}}
{{- range $i, $c := $raw -}}
{{- $at := printf "gateway.policy.budgetClasses[%d]" $i -}}
{{- if not (kindIs "map" $c) }}{{ fail (printf "%s must be a map with name, tokens, unit and per" $at) }}{{ end -}}
{{- range $k, $v := $c }}{{ if not (has $k (list "name" "tokens" "unit" "per")) }}{{ fail (printf "%s has an unknown field %q (the fields are name, tokens, unit and per)" $at $k) }}{{ end }}{{ end -}}
{{- $n := $c.name -}}
{{- if not (kindIs "string" $n) }}{{ fail (printf "%s.name must be a string (a DNS label of at most 40 characters)" $at) }}{{ end -}}
{{- if or (gt (len $n) 40) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $n)) }}{{ fail (printf "%s.name %q must be a DNS label of at most 40 characters (lower-case letters, digits and '-', starting and ending with a letter or digit)" $at $n) }}{{ end -}}
{{- if eq $n "default" }}{{ fail (printf "%s.name: \"default\" is reserved for the budget of a key with no class (gateway.policy.tokenBudget)" $at) }}{{ end -}}
{{- if hasKey $names $n }}{{ fail (printf "%s.name %q is a duplicate" $at $n) }}{{ end -}}
{{- $_ := set $names $n true -}}
{{- $t := $c.tokens -}}
{{- if not (or (kindIs "float64" $t) (kindIs "int64" $t) (kindIs "int" $t)) }}{{ fail (printf "%s.tokens must be a whole number from 1 to 2147483647" $at) }}{{ end -}}
{{- if or (lt (float64 $t) 1.0) (gt (float64 $t) 2147483647.0) (ne (float64 $t) (floor (float64 $t))) }}{{ fail (printf "%s.tokens must be a whole number from 1 to 2147483647, got %v" $at $t) }}{{ end -}}
{{- if not (and (kindIs "string" $c.unit) (has $c.unit (list "Hours" "Minutes" "Seconds"))) }}{{ fail (printf "%s.unit must be Hours, Minutes or Seconds (case matters), got %v" $at $c.unit) }}{{ end -}}
{{- if not (and (kindIs "string" $c.per) (has $c.per (list "agent" "class"))) }}{{ fail (printf "%s.per is required and must be agent (one bucket per key) or class (one bucket for every key of the class), got %v" $at $c.per) }}{{ end -}}
{{- $out = append $out (dict "name" $n "tokens" (int64 $t) "unit" $c.unit "per" $c.per) -}}
{{- end -}}
{{- $known := ternary (join ", " (keys $names | sortAlpha)) "none defined" (gt (len $names) 0) -}}
{{- range $a := (.Values.agents | default list) -}}
{{- $bc := $a.budgetClass -}}
{{- if and (hasKey $a "budgetClass") (not (kindIs "invalid" $bc)) -}}
{{- if not (kindIs "string" $bc) }}{{ fail (printf "agents[%s]: budgetClass must be a string, the name of a class in gateway.policy.budgetClasses" $a.name) }}{{ end -}}
{{- if $bc -}}
{{- if eq $bc "default" }}{{ fail (printf "agents[%s]: budgetClass \"default\" is reserved: leave budgetClass out to get the default budget" $a.name) }}{{ end -}}
{{- if not (hasKey $names $bc) }}{{ fail (printf "agents[%s]: budgetClass %q is not in gateway.policy.budgetClasses (%s)" $a.name $bc $known) }}{{ end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $cp := .Values.controlPlane | default dict -}}
{{- $cpp := $cp.policy | default dict -}}
{{- $bcd := $cpp.budgetClasses | default dict -}}
{{- $def := $bcd.definitions | default "" -}}
{{- if not (kindIs "string" $def) }}{{ fail "controlPlane.policy.budgetClasses.definitions must be a string: empty, or the name of a class with per: agent" }}{{ end -}}
{{- if $def -}}
{{- if eq $def "default" }}{{ fail "controlPlane.policy.budgetClasses.definitions: \"default\" is reserved: leave it empty to give definitions the default budget" }}{{ end -}}
{{- if not (hasKey $names $def) }}{{ fail (printf "controlPlane.policy.budgetClasses.definitions %q is not in gateway.policy.budgetClasses (%s)" $def $known) }}{{ end -}}
{{- range $c := $out }}{{ if and (eq $c.name $def) (ne $c.per "agent") }}{{ fail (printf "controlPlane.policy.budgetClasses.definitions %q must be a class with per: agent: a shared class would let one definition spend the budget of the others" $def) }}{{ end }}{{ end -}}
{{- end -}}
{{- $out | toJson -}}
{{- end -}}

{{/* ADR 0031: the switch mcp.virtual.ownServiceAccounts must be a boolean. Empty output; fails the render otherwise. A null or a string never turns the reach back on silently. */}}
{{- define "oa.toolAccountsCheck" -}}
{{- if not (kindIs "bool" .Values.mcp.virtual.ownServiceAccounts) }}{{ fail (printf "mcp.virtual.ownServiceAccounts must be true or false, got %v (%s)" .Values.mcp.virtual.ownServiceAccounts (kindOf .Values.mcp.virtual.ownServiceAccounts)) }}{{ end -}}
{{- end -}}

{{/* ADR 0031 Amendment 1: the namespace of the mcp.servers[] MCPServer objects. "" (the default) keeps them in mcp.namespace. Empty output when off; the name when on.
     Fails the render for anything that is not a string, a name that is not a namespace name, a name that is another namespace of the platform, a system namespace
     or the namespace of an endpoint, and a value with mcp.enabled false. The namespace is made and labelled by install.sh, never by the chart. */}}
{{- define "oa.serversNs" -}}
{{- $v := .Values.mcp.serversNamespace -}}
{{- if not (kindIs "string" $v) }}{{ if not (kindIs "invalid" $v) }}{{ fail (printf "mcp.serversNamespace must be a namespace name or empty, got %v (%s)" $v (kindOf $v)) }}{{ end }}{{ if kindIs "invalid" $v }}{{ fail "mcp.serversNamespace must be a namespace name or empty, got null" }}{{ end }}{{ end -}}
{{- if $v -}}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$" $v) }}{{ fail (printf "mcp.serversNamespace %q is not a namespace name (lower case letters, digits and dashes, at most 63 characters)" $v) }}{{ end -}}
{{- if not .Values.mcp.enabled }}{{ fail "mcp.serversNamespace needs mcp.enabled=true" }}{{ end -}}
{{- $vals := deepCopy .Values -}}
{{- $_ := set $vals.mcp "serversNamespace" "" -}}
{{- $acc := dict "l" (list "default" "kube-system" "kube-public" "kube-node-lease" .Release.Namespace) -}}
{{- $_ := include "oa.walkNs" (dict "v" $vals "acc" $acc "rel" .Release.Namespace) -}}
{{- if has $v $acc.l }}{{ fail (printf "mcp.serversNamespace %q is %s: the servers need a namespace of their own that holds no other platform object, no credential and no endpoint (ADR 0031 Amendment 1)" $v (ternary "the tools namespace (mcp.namespace)" "a platform or system namespace (the namespaces of this chart's values, default, kube-system, kube-public, kube-node-lease, the release namespace)" (eq $v .Values.mcp.namespace))) }}{{ end -}}
{{- /* hardening: namespaces that hold workload identities (the callers of the A2A gate) or that the diagnostics tools read are not namespaces for the servers either */ -}}
{{- $idns := list -}}
{{- range $c := (($.Values.governance).a2a).callers | default list }}{{ if kindIs "map" $c }}{{ if kindIs "map" $c.serviceAccount }}{{ if $c.serviceAccount.namespace }}{{ $idns = append $idns (toString $c.serviceAccount.namespace) }}{{ end }}{{ end }}{{ end }}{{ end -}}
{{- range $c := ($.Values.networkPolicy).extraA2ACallers | default list }}{{ if kindIs "map" $c }}{{ if $c.namespace }}{{ $idns = append $idns (toString $c.namespace) }}{{ end }}{{ end }}{{ end -}}
{{- range $n := ((($.Values.diagnostics).cluster).logNamespaces | default list) }}{{ $idns = append $idns (toString $n) }}{{ end -}}
{{- range $n := ((($.Values.diagnostics).cluster).statusNamespaces | default list) }}{{ $idns = append $idns (toString $n) }}{{ end -}}
{{- if has $v $idns }}{{ fail (printf "mcp.serversNamespace %q holds workload identities or is read by the diagnostics tools (a namespace of governance.a2a.callers, networkPolicy.extraA2ACallers, diagnostics.cluster.logNamespaces or statusNamespaces): the servers need a namespace that holds nothing else (ADR 0031 Amendment 1)" $v) }}{{ end -}}
{{- if hasPrefix "kube-" $v }}{{ fail (printf "mcp.serversNamespace %q is a system namespace" $v) }}{{ end -}}
{{- if has $v (include "oa.epNamespaces" . | fromJsonArray) }}{{ fail (printf "mcp.serversNamespace %q is the namespace of an entry of mcp.endpoints: the servers need a namespace that holds no endpoint" $v) }}{{ end -}}
{{- range $s := (.Values.mcp.servers | default list) }}
{{- if not (has (toString (default "streamable-http" $s.transport)) (list "streamable-http" "sse")) }}{{ fail (printf "mcp.serversNamespace is set and mcp.servers[%s].transport is %q: the entry that reaches the proxy needs streamable-http or sse" $s.name (toString $s.transport)) }}{{ end }}
{{- end -}}
{{- $v -}}
{{- end -}}
{{- end -}}

{{/* ADR 0031 Amendment 1: the tool server pods (vMCP names) that call the proxy of the server $backend. The shared group's: the shared one, each profile on it and
     their -workload variants. A profile on the diagnostics group is added only for a backend of diagnostics.allowWith (the entry <backend>-diagnostics points at the
     same proxy). Argument: dict "root" <top> "backend" <mcp.servers name>. JSON list, sorted. */}}
{{- define "oa.serversNsPeers" -}}
{{- $r := .root -}}{{- $m := $r.Values.mcp -}}
{{- $wl := list -}}{{- range $w := (include "oa.caToolProfiles" $r | fromJsonArray) }}{{ $wl = append $wl $w.name }}{{ end -}}
{{- $aw := (($r.Values.diagnostics | default dict).allowWith | default dict) -}}
{{- $out := list $m.virtual.name -}}
{{- range $p := ($m.profiles | default list) -}}
{{- $g := include "oa.profileGroup" (dict "root" $r "profile" $p) -}}
{{- if or (eq $g "") (and (eq $g "diagnostics") (hasKey $aw $.backend)) -}}
{{- $out = append $out (printf "%s-%s" $m.virtual.name $p.name) -}}
{{- if has $p.name $wl }}{{ $out = append $out (printf "%s-%s-workload" $m.virtual.name $p.name) }}{{ end -}}
{{- end -}}
{{- end -}}
{{- $out | uniq | sortAlpha | toJson -}}
{{- end -}}

{{/* ADR 0031: the ServiceAccount, the Role and the RoleBinding of one tool server (a VirtualMCPServer). Call with (dict "root" $ "name" <tool server name>).
     The Role is the rules the tool server reads at run time in discovered mode (ToolHive 0.67.1, ADR 0031 "What ToolHive 0.67.1 does") and no more:
     no rule on secrets; the get of the VirtualMCPServer and the update of its status are limited to its own object. */}}
{{- define "oa.toolServerAccount" -}}
{{- $m := .root.Values.mcp -}}
{{- $n := printf "openagentix-%s" .name }}
{{- if eq $n "openagentix-control-plane" }}{{ fail (printf "mcp.virtual.ownServiceAccounts: the tool server %q would get a Role named openagentix-control-plane in the tools namespace, which is the name of the control plane's own Role there. Rename the tool server (mcp.virtual.name or the profile)." .name) }}{{ end }}
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: {{ $n }}
  namespace: {{ $m.namespace }}
  labels: {{- include "oa.labels" .root | nindent 4 }}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: {{ $n }}
  namespace: {{ $m.namespace }}
  labels: {{- include "oa.labels" .root | nindent 4 }}
rules:
  - apiGroups: [toolhive.stacklok.dev]
    resources: [mcpgroups, mcpservers, mcpremoteproxies, mcpserverentries, mcpexternalauthconfigs, mcptoolconfigs]
    verbs: [get, list, watch]
  - apiGroups: [toolhive.stacklok.dev]
    resources: [virtualmcpservers]
    verbs: [get]
    resourceNames: [{{ .name | quote }}]
  - apiGroups: [toolhive.stacklok.dev]
    resources: [virtualmcpservers/status]
    verbs: [update, patch]
    resourceNames: [{{ .name | quote }}]
  - apiGroups: [""]
    resources: [configmaps]
    verbs: [get, list, watch]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: {{ $n }}
  namespace: {{ $m.namespace }}
  labels: {{- include "oa.labels" .root | nindent 4 }}
subjects:
  - kind: ServiceAccount
    name: {{ $n }}
    namespace: {{ $m.namespace }}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: {{ $n }}
{{- end -}}

{{- /* The size in Mi of a whole-number quantity written in Mi or Gi; 0 for anything else. */ -}}
{{- define "oa.miOf" -}}
{{- $q := toString . -}}
{{- if regexMatch "^[1-9][0-9]*Mi$" $q -}}{{ trimSuffix "Mi" $q }}
{{- else if regexMatch "^[1-9][0-9]*Gi$" $q -}}{{ mul (int (trimSuffix "Gi" $q)) 1024 }}
{{- else -}}0
{{- end -}}
{{- end -}}

{{- /* The step-aside of the other guards (ADR 0033 Amendment 7): true for a request that the registry gateway guard judges, and for no other. It names the exact kind
(no subresource), the tools namespace, and an object that carries the controller's two labels; every other request stays under the other guards, whatever its
kind or subresource (serviceaccounts/token and virtualmcpservers/status, for one, are still judged there). The expression is a CEL text that is true when the
other guard must look at the request. */ -}}
{{- /* The seven kinds of a registry tool gateway, each paired with its API group: ONE list. The gateway guard's resourceRules and the step-aside of the other
guards are both made from it, so a kind cannot be released by the step-aside and be missing from the guard that judges it (a same-named resource of another
group was, in the first version). It is a JSON list of {group, resources}. */ -}}
{{- define "oa.regGatewayKinds" -}}
{{- $t := .Values.mcp.namespace -}}
{{- toJson (list (dict "group" "toolhive.stacklok.dev" "namespace" $t "resources" (list "virtualmcpservers" "mcpgroups" "mcpserverentries" "mcpexternalauthconfigs")) (dict "group" "" "namespace" $t "resources" (list "serviceaccounts")) (dict "group" "rbac.authorization.k8s.io" "namespace" $t "resources" (list "rolebindings")) (dict "group" "networking.k8s.io" "namespace" $t "resources" (list "networkpolicies")) (dict "group" "api.kagent.dev" "namespace" .Values.kagent.namespace "link" true "resources" (list "remotemcpservers"))) -}}
{{- end -}}

{{- /* The operations the gateway guard matches, as a JSON list: ONE list. The guard's resourceRules and the step-aside are both made from it, so an operation that the
gateway guard does not judge (a CONNECT) is never released from the other guards. */ -}}
{{- define "oa.regGatewayOperations" -}}
{{- toJson (list "CREATE" "UPDATE" "DELETE") -}}
{{- end -}}

{{- define "oa.regGatewayMine" -}}
{{- $o := "dyn(request.operation == 'DELETE' ? oldObject : object)" -}}
{{- $pairs := list -}}
{{- range $k := (include "oa.regGatewayKinds" . | fromJsonArray) -}}
{{- $rs := list -}}{{- range $r := $k.resources -}}{{- $rs = append $rs (printf "'%s'" $r) -}}{{- end -}}
{{- $pairs = append $pairs (printf "(request.namespace == %s && request.resource.group == '%s' && request.resource.resource in [%s])" ($k.namespace | toJson) $k.group (join ", " $rs)) -}}
{{- end -}}
{{- $ops := list -}}{{- range $op := (include "oa.regGatewayOperations" . | fromJsonArray) -}}{{- $ops = append $ops (printf "'%s'" $op) -}}{{- end -}}
{{- printf "!((!has(request.subResource) || request.subResource == '') && request.operation in [%s] && (%s) && has(%s.metadata.labels) && 'openagentix.io/registry-gateway' in %s.metadata.labels && 'app.kubernetes.io/managed-by' in %s.metadata.labels && %s.metadata.labels['app.kubernetes.io/managed-by'] == 'openagentix-control-plane')" (join ", " $ops) (join " || " $pairs) $o $o $o $o -}}
{{- end -}}

{{- /* Where the identity policy looks: each kind of oa.regGatewayKinds in its own namespace (the tools namespace, and the agents namespace for the link). */ -}}
{{- define "oa.regGatewayPlaces" -}}
{{- $pairs := list -}}
{{- range $k := (include "oa.regGatewayKinds" . | fromJsonArray) -}}
{{- $rs := list -}}{{- range $r := $k.resources -}}{{- $rs = append $rs (printf "'%s'" $r) -}}{{- end -}}
{{- $pairs = append $pairs (printf "(request.namespace == %s && request.resource.group == '%s' && request.resource.resource in [%s])" ($k.namespace | toJson) $k.group (join ", " $rs)) -}}
{{- end -}}
{{- join " || " $pairs -}}
{{- end -}}
