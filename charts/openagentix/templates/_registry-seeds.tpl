{{/* Chart seeding of the governed registry (ADR 0033 section 6 and Amendment 11). Used only with controlPlane.registry.enabled. */}}

{{/* The content hash of a version's spec (ADR 0033, "The hash"): sha256 of the text openagentix.io/registry-hash/v1, one newline byte and the JSON of the spec. Helm's
toJson writes what Go's encoding/json writes (keys sorted by their bytes, < > & as \u003c \u003e \u0026, no spaces), which is what the rule says. Only integers and
strings and booleans and lists and maps may be in a spec (the rule refuses a float and a null). A test (tests/registry-seeds.sh) compares every rendered hash with
the Go function of the controller (tools/oa-registry). Argument: the spec as a dict. */}}
{{- define "oa.regSeedHash" -}}
{{- printf "sha256:%s" (printf "openagentix.io/registry-hash/v1\n%s" (toJson .) | sha256sum) -}}
{{- end -}}

{{/* What the chart seeds, as JSON: {items, hashes, origins, profiles, skipped}.
items:   one entry for each seeded entry of mcp.servers, mcp.endpoints and mcp.profiles: the item (kind, name, description), its one version object (name, spec), the hash
         of that spec, the name of its approval, and where it came from.
hashes:  the full hashes of all versions, sorted (the seed list the controller reads, in the catalog).
origins: the origin of each seeded endpoint in the normal form of an origin (they go to the catalog's registry.seedOrigins, and never into the operator's allowedRemoteOrigins) (scheme, host, port unless it is the default of the scheme), sorted.
profiles: the names of the seeded tool profiles, sorted (the catalog's registry.seedProfiles: a string toolProfile of one of these names goes through the registry, ADR 0033 Amendment 12).
skipped: the entries that are not seeded, with the reason.
A tool server (an entry of mcp.servers or mcp.endpoints) is seeded when at least one profile lists a tool of it: a version must name at least one tool, and the chart
has no other list of tool names. The tool names of the version are the union over the profiles, as "unknown" effect. A profile is seeded when every backend it lists is a
seeded tool server (a profile that lists the knowledge base or notify is not seeded). The version string is chart- and the first 8 hex digits of the hash of the spec
WITHOUT its version field; publishedBy is the fixed name platform:chart (the chart cannot know who runs the installer, and the admission guard allows this one name
for a chart- version made by a platform approver identity in the platform namespace). */}}
{{- define "oa.regSeeds" -}}
{{- $_ := include "oa.regCheck" . -}}
{{- $root := . -}}
{{- $cpns := include "oa.cpNamespace" . -}}
{{- $m := .Values.mcp -}}
{{- $by := "platform:chart" -}}
{{- $names := dict -}}
{{- range $p := ($m.profiles | default list) -}}
{{- range $b, $l := $p.tools -}}
{{- $_ := set $names $b (concat (get $names $b | default list) $l) -}}
{{- end -}}
{{- end -}}
{{- $items := list -}}
{{- $hashes := list -}}
{{- $origins := list -}}
{{- $profiles := list -}}
{{- $skipped := list -}}
{{- $sv := dict -}}
{{- $digestRef := "^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)+@sha256:[0-9a-f]{64}$" -}}
{{- range $s := ($m.servers | default list) -}}
{{- $tl := get $names (toString $s.name) -}}
{{- if not $tl -}}
{{- $skipped = append $skipped (dict "from" (printf "mcp.servers[%s]" $s.name) "why" "no profile lists a tool of it, and a version names at least one tool") -}}
{{- else -}}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" (toString $s.name)) }}{{ fail (printf "controlPlane.registry.enabled seeds mcp.servers[%s] as a registry item, and an item name is a DNS label (lower case letters, digits and dashes)" $s.name) }}{{ end -}}
{{- if gt (len (toString $s.name)) 40 }}{{ fail (printf "controlPlane.registry.enabled seeds mcp.servers[%s] as a registry item, and an item name has at most 40 characters" $s.name) }}{{ end -}}
{{- if not (regexMatch $digestRef (toString $s.image)) }}{{ fail (printf "controlPlane.registry.enabled seeds mcp.servers[%s] into the registry, which takes an image by digest only: write image: <repository>@sha256:<64 hex> (a tag, or a tag with a digest, is refused; ADR 0033 Amendment 11). Got %q" $s.name (toString $s.image)) }}{{ end -}}
{{- $tools := list -}}
{{- range $t := ($tl | uniq | sortAlpha) }}{{ $tools = append $tools (dict "name" $t "effect" "unknown") }}{{ end -}}
{{- $sport := 8080 -}}{{- if hasKey $s "port" }}{{ $sport = $s.port }}{{ end -}}
{{- if not (and (or (kindIs "float64" $sport) (kindIs "int" $sport) (kindIs "int64" $sport)) (eq (float64 $sport) (floor (float64 $sport))) (ge (float64 $sport) 1.0) (le (float64 $sport) 65535.0)) }}{{ fail (printf "controlPlane.registry.enabled seeds mcp.servers[%s] into the registry, and its port must be a whole number from 1 to 65535 (it is %v)" $s.name $sport) }}{{ end -}}
{{- $base := dict "toolServer" (toString $s.name) "publishedBy" $by "source" (dict "image" (dict "reference" (toString $s.image) "port" (int64 $sport))) "tools" $tools -}}
{{- $ver := printf "chart-%s" (include "oa.regSeedHash" $base | trimPrefix "sha256:" | trunc 8) -}}
{{- $spec := merge (dict "version" $ver) $base -}}
{{- $h := include "oa.regSeedHash" $spec -}}
{{- $vn := printf "%s.%s" $s.name $ver -}}
{{- $_ := set $sv (toString $s.name) (dict "name" $vn "hash" $h) -}}
{{- $items = append $items (dict "from" (printf "mcp.servers[%s]" $s.name) "itemKind" "ToolServer" "itemName" (toString $s.name) "description" (printf "The tool server %s of mcp.servers. Seeded by the chart." $s.name) "versionKind" "ToolServerVersion" "versionName" $vn "spec" $spec "hash" $h "approvalName" (printf "chart-%s" (trimPrefix "sha256:" $h))) -}}
{{- $hashes = append $hashes $h -}}
{{- end -}}
{{- end -}}
{{- range $e := ($m.endpoints | default list) -}}
{{- $tl := get $names (toString $e.name) -}}
{{- if not $tl -}}
{{- $skipped = append $skipped (dict "from" (printf "mcp.endpoints[%s]" $e.name) "why" "no profile lists a tool of it, and a version names at least one tool") -}}
{{- else -}}
{{- $tools := list -}}
{{- range $t := ($tl | uniq | sortAlpha) }}{{ $tools = append $tools (dict "name" $t "effect" "unknown") }}{{ end -}}
{{- $remote := dict "url" (toString $e.url) "transport" (toString (default "streamable-http" $e.transport)) "credential" (dict "header" (toString $e.auth.header.name) "key" (toString $e.auth.header.secret.key)) -}}
{{- $base := dict "toolServer" (toString $e.name) "publishedBy" $by "source" (dict "remote" $remote) "tools" $tools -}}
{{- $ver := printf "chart-%s" (include "oa.regSeedHash" $base | trimPrefix "sha256:" | trunc 8) -}}
{{- $spec := merge (dict "version" $ver) $base -}}
{{- $h := include "oa.regSeedHash" $spec -}}
{{- $vn := printf "%s.%s" $e.name $ver -}}
{{- $_ := set $sv (toString $e.name) (dict "name" $vn "hash" $h) -}}
{{- $auth := regexReplaceAll "^https?://([^/]*).*$" (toString $e.url) "${1}" -}}
{{- $scheme := regexFind "^https?" (toString $e.url) -}}
{{- $host := regexReplaceAll ":[0-9]+$" $auth "" -}}
{{- $port := regexFind ":[0-9]+$" $auth | trimPrefix ":" -}}
{{- $origin := printf "%s://%s" $scheme $host -}}
{{- if and $port (not (regexMatch "^[1-9][0-9]*$" $port)) }}{{ fail (printf "controlPlane.registry.enabled seeds mcp.endpoints[%s] into the registry, and the port of its url must be plain decimal digits with no leading zero (it is %s): Helm and Go would read a leading zero in different ways" $e.name $port) }}{{ end -}}
{{- if and $port (gt (int $port) 65535) }}{{ fail (printf "controlPlane.registry.enabled seeds mcp.endpoints[%s] into the registry, and the port of its url must be from 1 to 65535 (it is %s)" $e.name $port) }}{{ end -}}
{{- if and $port (not (and (eq $scheme "http") (eq (int $port) 80))) (not (and (eq $scheme "https") (eq (int $port) 443))) }}{{ $origin = printf "%s:%d" $origin (int $port) }}{{ end -}}
{{- $origins = append $origins $origin -}}
{{- $items = append $items (dict "from" (printf "mcp.endpoints[%s]" $e.name) "itemKind" "ToolServer" "itemName" (toString $e.name) "description" (printf "The tool endpoint %s of mcp.endpoints. Seeded by the chart." $e.name) "versionKind" "ToolServerVersion" "versionName" $vn "spec" $spec "hash" $h "approvalName" (printf "chart-%s" (trimPrefix "sha256:" $h))) -}}
{{- $hashes = append $hashes $h -}}
{{- end -}}
{{- end -}}
{{- range $p := ($m.profiles | default list) -}}
{{- $ok := true -}}
{{- $servers := list -}}
{{- range $b := (keys $p.tools | sortAlpha) -}}
{{- $r := get $sv $b -}}
{{- if $r }}{{ $servers = append $servers (dict "toolServerVersion" (dict "namespace" $cpns "name" $r.name "hash" $r.hash) "tools" (index $p.tools $b)) }}{{ else }}{{ $ok = false }}{{ end -}}
{{- end -}}
{{- if not $ok -}}
{{- $skipped = append $skipped (dict "from" (printf "mcp.profiles[%s]" $p.name) "why" "it lists a backend that is not a seeded tool server (the knowledge base, notify, diagnostics, or a server that no profile gives a tool)") -}}
{{- else -}}
{{- $base := dict "toolProfile" (toString $p.name) "publishedBy" $by "codeMode" (eq (toString (default false $p.codeMode)) "true") "servers" $servers -}}
{{- $ver := printf "chart-%s" (include "oa.regSeedHash" $base | trimPrefix "sha256:" | trunc 8) -}}
{{- $spec := merge (dict "version" $ver) $base -}}
{{- $h := include "oa.regSeedHash" $spec -}}
{{- $vn := printf "%s.%s" $p.name $ver -}}
{{- $items = append $items (dict "from" (printf "mcp.profiles[%s]" $p.name) "itemKind" "ToolProfile" "itemName" (toString $p.name) "description" (printf "The tool profile %s of mcp.profiles. Seeded by the chart." $p.name) "versionKind" "ToolProfileVersion" "versionName" $vn "spec" $spec "hash" $h "approvalName" (printf "chart-%s" (trimPrefix "sha256:" $h))) -}}
{{- $hashes = append $hashes $h -}}
{{- $profiles = append $profiles (toString $p.name) -}}
{{- end -}}
{{- end -}}
{{- dict "items" $items "hashes" ($hashes | uniq | sortAlpha) "origins" ($origins | uniq | sortAlpha) "profiles" ($profiles | uniq | sortAlpha) "skipped" $skipped | toJson -}}
{{- end -}}

{{/* The labels of a seeded object. managed-by Helm is the label that ADR 0033 section 6 names; it means "chart-managed" only in the platform namespace. The chart version is left out on purpose, so that a new chart release changes no seeded object. */}}
{{- define "oa.regSeedLabels" -}}
app.kubernetes.io/part-of: openagentix
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}
