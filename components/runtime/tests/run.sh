#!/usr/bin/env bash
# Offline tests of the runtime bring-up helpers (components/runtime). No cluster, no network. Needs: bash, jq, yq (the Python jq wrapper).
#   - the Substrate API authentication file for an in-cluster and an external issuer (issue #164, auth-config.sh)
#   - the opt-in node-settings DaemonSet (issue #163, node-settings.yaml)
# Usage: components/runtime/tests/run.sh   (exit 1 on any failure)
set -u
HERE="$(cd "$(dirname "$0")/.." && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL %s\n       expected: %s\n       actual:   %s\n' "$1" "$2" "$3"; }
eq()  { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "$3" "$2"; fi; }   # eq desc actual expected
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT

echo "# Substrate API authentication (issue #164)"
# shellcheck source=../auth-config.sh
. "$HERE/auth-config.sh"
KIND_ISSUER=https://kubernetes.default.svc.cluster.local
# The file up.sh wrote before issue #164, byte for byte (kind and k3s have the in-cluster issuer above).
cat > "$D/before.yaml" <<EOF
jwtProviders:
- name: kubernetes
  issuer: $KIND_ISSUER
  audiences: [api.ate-system.svc]
  # in-cluster issuer (kind): these two lines are required; on GKE-style external issuers they must be omitted
  certificateAuthorityFile: /var/run/secrets/kubernetes.io/serviceaccount/ca.crt
  discoveryTokenFile: /var/run/secrets/kubernetes.io/serviceaccount/token
EOF
ate_auth_config "$KIND_ISSUER" > "$D/kind.yaml"
eq "in-cluster issuer: byte-identical to the file before" "$(cmp -s "$D/before.yaml" "$D/kind.yaml" && echo same || echo differs)" same
eq "in-cluster issuer without the cluster domain keeps both lines" "$(ate_auth_config https://kubernetes.default.svc | grep -cE '^  (certificateAuthorityFile|discoveryTokenFile):')" 2
GKE_ISSUER=https://container.googleapis.com/v1/projects/p/locations/us-central1-a/clusters/c
ate_auth_config "$GKE_ISSUER" > "$D/gke.yaml"
eq "external issuer: neither line" "$(grep -cE 'certificateAuthorityFile|discoveryTokenFile' "$D/gke.yaml")" 0
eq "external issuer: the issuer is written" "$(yq -r '.jwtProviders[0].issuer' "$D/gke.yaml")" "$GKE_ISSUER"
eq "external issuer: same audience" "$(yq -c '.jwtProviders[0].audiences' "$D/gke.yaml")" '["api.ate-system.svc"]'
eq "another cluster domain is still in-cluster" "$(ate_auth_config https://kubernetes.default.svc.corp.internal | grep -c certificateAuthorityFile)" 1
eq "a host that only starts with the name is not in-cluster" "$(ate_auth_config https://kubernetes.default.svcx | grep -c certificateAuthorityFile)" 0
ate_auth_config "" >/dev/null 2>&1; eq "an empty issuer is refused" "$?" 1
# the issuer comes from the cluster: a fake kubectl answers the discovery document
mkdir -p "$D/bin"
cat > "$D/bin/kubectl" <<EOS
#!/usr/bin/env bash
echo "kubectl \$*" >> "$D/calls"
[ "\$*" = "get --raw /.well-known/openid-configuration" ] && printf '%s' "\${FAKE_OIDC:-}"
EOS
chmod +x "$D/bin/kubectl"
OIDC=$(jq -nc --arg i "$GKE_ISSUER" '{issuer:$i,jwks_uri:"x"}')
eq "ate_issuer reads the discovery document" "$(PATH="$D/bin:$PATH" FAKE_OIDC=$OIDC ate_issuer)" "$GKE_ISSUER"
eq "ate_issuer asks the API server" "$(cat "$D/calls")" "kubectl get --raw /.well-known/openid-configuration"
PATH="$D/bin:$PATH" FAKE_OIDC='{}' ate_issuer >/dev/null 2>&1; eq "ate_issuer fails without an issuer" "$?" 1
eq "up.sh writes the file through ate_auth_config" "$(grep -c 'ate_auth_config "$ISSUER" > "$TMP/authentication.yaml"' "$HERE/up.sh")" 1
eq "up.sh has no heredoc for the file left" "$(grep -c 'cat > "$TMP/authentication.yaml"' "$HERE/up.sh")" 0

echo "# node-settings DaemonSet (issue #163)"
M="$HERE/node-settings.yaml"
DOCS=$(yq -c 'select(.!=null)' "$M")
kinds() { jq -r '.kind' <<<"$DOCS" | tr '\n' ' '; }
ds() { jq -c 'select(.kind=="DaemonSet")' <<<"$DOCS"; }
eq "a Namespace and a DaemonSet, nothing else" "$(kinds)" "Namespace DaemonSet "
eq "the namespace is its own" "$(jq -r 'select(.kind=="Namespace")|.metadata.name' <<<"$DOCS")" openagentix-node-settings
eq "privileged is allowed only in that namespace" "$(jq -r 'select(.kind=="Namespace")|.metadata.labels["pod-security.kubernetes.io/enforce"]' <<<"$DOCS")" privileged
eq "the DaemonSet is in that namespace" "$(ds | jq -r '.metadata.namespace+"/"+.metadata.name')" openagentix-node-settings/node-settings
eq "hostNetwork (the node's network namespace)" "$(ds | jq -r '.spec.template.spec.hostNetwork')" true
eq "one init container, privileged; it does the work" "$(ds | jq -r '[.spec.template.spec.initContainers[].securityContext.privileged]|tostring')" '[true]'
eq "the running container is not privileged and not root" "$(ds | jq -c '.spec.template.spec.containers[0].securityContext|[.privileged//false,.runAsNonRoot,.allowPrivilegeEscalation,.readOnlyRootFilesystem,.capabilities.drop]')" '[false,true,false,true,["ALL"]]'
eq "one running container only" "$(ds | jq -r '.spec.template.spec.containers|length')" 1
eq "no API token in the pod" "$(ds | jq -r '.spec.template.spec.automountServiceAccountToken')" false
CMD=$(ds | jq -r '.spec.template.spec.initContainers[0].args|join(" ")')
eq "it sets proxy_arp" "$(grep -c 'sysctl -w net.ipv4.conf.all.proxy_arp=1' <<<"$CMD")" 1
eq "it sets proxy_ndp" "$(grep -c 'sysctl -w net.ipv6.conf.all.proxy_ndp=1' <<<"$CMD")" 1
eq "then the running container only sleeps" "$(ds | jq -r '.spec.template.spec.containers[0].args|join(" ")' | grep -c '^exec sleep')" 1
eq "both images are pinned by digest" "$(ds | jq -r '.spec.template.spec|(.initContainers+.containers)[].image' | grep -cE '@sha256:[0-9a-f]{64}$')" 2
eq "no toleration: tainted (dedicated) nodes are left alone" "$(ds | jq -c '.spec.template.spec.tolerations // []')" '[]'
eq "the selector matches the pod labels" "$(ds | jq -r '(.spec.selector.matchLabels|to_entries) - (.spec.template.metadata.labels|to_entries) == []')" true
eq "nothing applies it by default (only cluster_node_settings, behind NODE_SETTINGS=daemonset)" "$(grep -lE '^[^#]*node-settings\.yaml' "$HERE/../../install.sh" "$HERE/up.sh" "$HERE/../../hack/cluster.sh" | sed 's|.*/||' | tr '\n' ' ')" "cluster.sh "

echo "# kagent database secrets: no password in a process argument"
# shellcheck source=../kagent-db.sh
. "$HERE/kagent-db.sh"
mkdir -p "$D/dbbin"
# The fake kubectl records every argument, the standard input of exec, and the files behind --from-file.
cat > "$D/dbbin/kubectl" <<EOS
#!/usr/bin/env bash
echo "ARGV: \$*" >> "$D/db-argv"
case "\$*" in *"get secret"*) exit 1;; esac
for a in "\$@"; do case "\$a" in --from-file=*) echo "FILE: \$(cat "\${a##*=}")" >> "$D/db-in";; esac; done
case "\$*" in *" exec "*) cat >> "$D/db-in";; esac
exit 0
EOS
# openssl gives a different canary on each call, so a leak of either password is found
cat > "$D/dbbin/openssl" <<EOS
#!/usr/bin/env bash
n=\$(cat "$D/dbn" 2>/dev/null || echo 0); n=\$((n+1)); echo "\$n" > "$D/dbn"
printf 'canary%02dcanary\n' "\$n"
EOS
chmod +x "$D/dbbin/kubectl" "$D/dbbin/openssl"
(cd "$HERE" && PATH="$D/dbbin:$PATH" KUBECTL="$D/dbbin/kubectl" kagent_pg_admin_secret && PATH="$D/dbbin:$PATH" KUBECTL="$D/dbbin/kubectl" kagent_db_secrets) >/dev/null 2>&1
eq "every kubectl call was recorded (2 gets, 3 creates, 1 exec)" "$(grep -c '^ARGV:' "$D/db-argv")" 6
eq "no password value in any argument" "$(grep -c 'canary' "$D/db-argv")" 0
eq "the admin password is passed as a file" "$(grep -c '^FILE: canary01canary$' "$D/db-in")" 1
eq "the owner password reaches psql on standard input" "$(grep -c "kagent_owner_password 'canary02canary'" "$D/db-in")" 1
eq "the read and write password reaches psql on standard input" "$(grep -c "kagent_readwrite_password 'canary03canary'" "$D/db-in")" 1
eq "the setup SQL follows on standard input" "$(grep -c 'kagent.setup_owner_password' "$D/db-in")" 2
eq "both connection strings are passed as files" "$(grep -cE '^FILE: postgresql://kagent_(owner|readwrite)_user:canary0[23]canary@' "$D/db-in")" 2
eq "no --from-literal is used" "$(grep -c -- '--from-literal' "$D/db-argv")" 0
eq "up.sh uses the helpers" "$(grep -cE '^kagent_(pg_admin_secret|db_secrets)$' "$HERE/up.sh")" 2

echo "# kagent controller waits for the Substrate API before it starts (issue #178)"
# kagent (1.0.1, and 1.1.1 by its source) gives the Substrate API 10 s at start-up (substrate.Dial, not configurable) and exits when it does not answer.
# The helm post-renderer adds an init container that waits for the API Service first. The fixture is the shape of the chart's output.
cat > "$D/rendered.yaml" <<'EOF'
---
# Source: kagent/templates/controller-configmap.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: kagent-controller
  namespace: kagent
data:
  controller.yaml: "substrate: {}"
---
# Source: kagent/templates/ui-deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: kagent-ui
  namespace: kagent
spec:
  selector: {matchLabels: {app: ui}}
  template:
    metadata: {labels: {app: ui}}
    spec:
      containers:
        - name: ui
          image: ghcr.io/kagent-dev/kagent/ui:1.0.1
---
# Source: kagent/templates/controller-deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: kagent-controller
  namespace: kagent
spec:
  selector: {matchLabels: {app: controller}}
  template:
    metadata: {labels: {app: controller}}
    spec:
      securityContext: {runAsNonRoot: true, seccompProfile: {type: RuntimeDefault}}
      containers:
        - name: controller
          image: ghcr.io/kagent-dev/kagent/controller:1.0.1
          args: ["--config=/etc/kagent/controller.yaml"]
---
# Source: kagent/templates/toolserver-api.yaml
apiVersion: kagent.dev/v1alpha3
kind: RemoteMCPServer
metadata:
  name: kagent-api
  namespace: kagent
  labels: {app.kubernetes.io/name: kagent}
spec:
  url: "http://kagent-controller.kagent:8083/mcp"
---
# Source: kagent/templates/toolserver-kagent.yaml
apiVersion: kagent.dev/v1alpha3
kind: RemoteMCPServer
metadata:
  name: kagent-tool-server
  namespace: kagent
spec:
  url: "http://kagent-tools.kagent:8084/mcp"
EOF
PR="$HERE/kagent-postrender.sh"
OUT=$(bash "$PR" < "$D/rendered.yaml" 2>"$D/pr-err"); RC=$?
eq "the post-renderer succeeds" "$RC" 0
PDOCS=$(yq -c 'select(.!=null)' <<<"$OUT" 2>/dev/null)
ctl() { jq -c 'select(.kind=="Deployment" and .metadata.name=="kagent-controller")' <<<"$PDOCS"; }
INIT=$(ctl | jq -c '.spec.template.spec.initContainers[0] // {}')
eq "every object is still there" "$(jq -r '.kind+"/"+.metadata.name' <<<"$PDOCS" | sort | tr '\n' ' ')" "ConfigMap/kagent-controller Deployment/kagent-controller Deployment/kagent-ui RemoteMCPServer/kagent-api RemoteMCPServer/kagent-tool-server "
eq "the controller gets one init container, wait-for-ate-api" "$(ctl | jq -r '[.spec.template.spec.initContainers[]?.name]|join(",")')" wait-for-ate-api
eq "it waits for the Substrate API Service address the controller dials" "$(jq -r '.command|join(" ")' <<<"$INIT" | grep -c 'nc -z -w 2 api.ate-system.svc 443')" 1
eq "it gives up after a bounded time (the pod then shows Init:Error, not a silent hang)" "$(jq -r '.command|join(" ")' <<<"$INIT" | grep -cE 'exit 1')" 1
eq "it also waits until the identity provider answers its discovery request (kagent gives it about 10 s, issue #203)" "$(jq -r '.command|join(" ")' <<<"$INIT" | grep -c 'wget .*https://idp.ate-system.svc/.well-known/openid-configuration')" 1
eq "both waits share one deadline of 660 s (the deadline is set once)" "$(jq -r '.command|join(" ")' <<<"$INIT" | grep -o 'end=' | wc -l | tr -d ' ')/$(jq -r '.command|join(" ")' <<<"$INIT" | grep -o '+ 660' | wc -l | tr -d ' ')" "1/1"
eq "it uses the image the install already pulls (substrate postgres), pinned by digest" "$(jq -r '.image' <<<"$INIT")" "$(grep -m1 -oE 'postgres:18-alpine@sha256:[0-9a-f]{64}' "$HERE/manifests/substrate-postgres/postgres.yaml")"
eq "it is not root, cannot escalate, has a read-only root and no capabilities" "$(jq -c '.securityContext|[.runAsNonRoot,.runAsUser,.allowPrivilegeEscalation,.readOnlyRootFilesystem,.capabilities.drop]' <<<"$INIT")" '[true,65532,false,true,["ALL"]]'
eq "it has small resource requests and limits" "$(jq -c '[.resources.requests.cpu,.resources.limits.memory]' <<<"$INIT")" '["5m","32Mi"]'
eq "the controller container is unchanged" "$(ctl | jq -c '.spec.template.spec.containers')" '[{"args":["--config=/etc/kagent/controller.yaml"],"image":"ghcr.io/kagent-dev/kagent/controller:1.0.1","name":"controller"}]'
eq "the UI is unchanged" "$(jq -c 'select(.metadata.name=="kagent-ui")|.spec.template.spec|has("initContainers")' <<<"$PDOCS")" false
sed '/^# Source: kagent\/templates\/controller-deployment.yaml/,/^---$/d' "$D/rendered.yaml" > "$D/no-ctl.yaml"
bash "$PR" < "$D/no-ctl.yaml" >/dev/null 2>&1; eq "without the controller Deployment it fails (a renamed object must not drop the wait silently)" "$?" 1
eq "kagent-helm.sh always passes the post-renderer" "$(grep -c -- '--post-renderer ./kagent-postrender.sh' "$HERE/kagent-helm.sh")" 1

echo "# the Substrate API waits for its PostgreSQL (issue #203, substrate-postrender.sh)"
cat > "$D/sub-rendered.yaml" <<'EOF'
# Source: substrate/templates/ate-api-server.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: ate-api-server
  namespace: ate-system
spec:
  replicas: 2
  selector: {matchLabels: {app: ate-api-server}}
  template:
    metadata: {labels: {app: ate-api-server}}
    spec:
      initContainers:
        - name: objectstore-plugin
          image: ghcr.io/example/objectstore-plugin:1.0.1
          restartPolicy: Always
      containers:
        - name: ate-api-server
          image: ghcr.io/example/ateapi:1.0.1
---
# Source: substrate/templates/ate-idp-server.yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: ate-idp-server
  namespace: ate-system
spec:
  selector: {matchLabels: {app: ate-idp-server}}
  template:
    metadata: {labels: {app: ate-idp-server}}
    spec:
      containers:
        - name: idp
          image: ghcr.io/example/idp:1.0.1
EOF
SPR="$HERE/substrate-postrender.sh"
SOUT=$(bash "$SPR" < "$D/sub-rendered.yaml" 2>"$D/spr-err"); RC=$?
eq "the substrate post-renderer succeeds" "$RC" 0
SDOCS=$(yq -c 'select(.!=null)' <<<"$SOUT" 2>/dev/null)
api() { jq -c 'select(.kind=="Deployment" and .metadata.name=="ate-api-server")' <<<"$SDOCS"; }
SINIT=$(api | jq -c '.spec.template.spec.initContainers[] | select(.name=="wait-for-postgres")')
eq "every object is still there" "$(jq -r '.kind+"/"+.metadata.name' <<<"$SDOCS" | sort | tr '\n' ' ')" "Deployment/ate-api-server Deployment/ate-idp-server "
eq "the API server keeps its own init container (the object store plugin) and gets wait-for-postgres" "$(api | jq -r '[.spec.template.spec.initContainers[].name]|sort|join(",")')" "objectstore-plugin,wait-for-postgres"
eq "the object store plugin is unchanged (still a sidecar that restarts always)" "$(api | jq -c '.spec.template.spec.initContainers[]|select(.name=="objectstore-plugin")')" '{"image":"ghcr.io/example/objectstore-plugin:1.0.1","name":"objectstore-plugin","restartPolicy":"Always"}'
eq "it waits for the address the API server dials (the headless Service has no DNS record until postgres-0 is Ready)" "$(jq -r '.command|join(" ")' <<<"$SINIT" | grep -c 'nc -z -w 2 postgres.ate-system.svc 5432')" 1
eq "it gives up after a bounded time (the pod then shows Init:Error, not a silent hang)" "$(jq -r '.command|join(" ")' <<<"$SINIT" | grep -cE 'exit 1')" 1
eq "the deadline is longer than the 60 s that the API server itself gives the database" "$(jq -r '.command|join(" ")' <<<"$SINIT" | sed -n 's/.*+ \([0-9][0-9]*\)).*/\1/p')" 660
eq "it uses the image the install already pulls (substrate postgres), pinned by digest" "$(jq -r '.image' <<<"$SINIT")" "$(grep -m1 -oE 'postgres:18-alpine@sha256:[0-9a-f]{64}' "$HERE/manifests/substrate-postgres/postgres.yaml")"
eq "it is not root, cannot escalate, has a read-only root and no capabilities" "$(jq -c '.securityContext|[.runAsNonRoot,.runAsUser,.allowPrivilegeEscalation,.readOnlyRootFilesystem,.capabilities.drop]' <<<"$SINIT")" '[true,65532,false,true,["ALL"]]'
eq "it has small resource requests and limits" "$(jq -c '[.resources.requests.cpu,.resources.limits.memory]' <<<"$SINIT")" '["5m","32Mi"]'
eq "the API server container and the replica count are unchanged" "$(api | jq -c '[.spec.replicas, .spec.template.spec.containers]')" '[2,[{"image":"ghcr.io/example/ateapi:1.0.1","name":"ate-api-server"}]]'
eq "no other Deployment is changed" "$(jq -c 'select(.metadata.name=="ate-idp-server")|.spec.template.spec|has("initContainers")' <<<"$SDOCS")" false
sed '/^# Source: substrate\/templates\/ate-api-server.yaml/,/^---$/d' "$D/sub-rendered.yaml" > "$D/sub-no-api.yaml"
bash "$SPR" < "$D/sub-no-api.yaml" >/dev/null 2>&1; eq "without the ate-api-server Deployment it fails (a renamed object must not drop the wait silently)" "$?" 1
eq "substrate-helm.sh always passes the post-renderer and the values file" "$(grep -c -- '--post-renderer ./substrate-postrender.sh' "$HERE/substrate-helm.sh")/$(grep -c -- '-f values/substrate.yaml' "$HERE/substrate-helm.sh")" "1/1"
eq "up.sh installs the substrate release through substrate-helm.sh and no longer by a helm command of its own" "$(grep -c 'substrate-helm.sh' "$HERE/up.sh")/$(grep -cE '^helm upgrade --install substrate \$SUB_OCI/substrate ' "$HERE/up.sh")" "1/0"
eq "the PostgreSQL of the Substrate is installed and Ready before the substrate release in up.sh" "$([ "$(grep -n 'rollout status statefulset/postgres' "$HERE/up.sh" | head -1 | cut -d: -f1)" -lt "$(grep -n 'substrate-helm.sh' "$HERE/up.sh" | head -1 | cut -d: -f1)" ] && echo yes)" yes

echo "# first-boot races: a database step is retried a bounded number of times (issue #100)"
# shellcheck source=../retry.sh
. "$HERE/retry.sh"
export OA_RETRY_DELAY=0
mkdir -p "$D/rbin"
# A fake kubectl whose exec fails the first FAILS times (the database restarts after its first boot), then works. It keeps what it read on standard input.
cat > "$D/rbin/kubectl" <<EOS
#!/usr/bin/env bash
case "\$*" in *" exec "*) ;; *) exit 0;; esac
n=\$(cat "$D/rn" 2>/dev/null || echo 0); n=\$((n+1)); echo "\$n" > "$D/rn"
cat > "$D/rin.\$n"
if [ "\$n" -le "\${FAKE_FAILS:-0}" ]; then echo "psql: error: connection to server on socket failed: No such file or directory" >&2; exit 2; fi
exit 0
EOS
chmod +x "$D/rbin/kubectl"
cnt() { cat "$D/rn" 2>/dev/null || echo 0; }
reset() { rm -f "$D"/rn "$D"/rin.*; }
echo 0 > "$D/c"
flaky() { local c; c=$(cat "$D/c"); echo $((c+1)) > "$D/c"; [ "$c" -ge "$FLAKY_FAILS" ]; }
FLAKY_FAILS=2; echo 0 > "$D/c"
oa_retry 5 0 "the thing" flaky 2> "$D/r.err"; eq "oa_retry: a command that fails twice then works returns 0" "$?" 0
eq "oa_retry: it ran three times" "$(cat "$D/c")" 3
eq "oa_retry: each failure says what it waited for and the attempt" "$(grep -c 'the thing failed (attempt [12] of 5)' "$D/r.err")" 2
FLAKY_FAILS=99; echo 0 > "$D/c"
oa_retry 4 0 "the thing" flaky 2> "$D/r.err"; eq "oa_retry: a command that never works returns 1 after the bound" "$?" 1
eq "oa_retry: it ran exactly 4 times, not more" "$(cat "$D/c")" 4
eq "oa_retry: the last line says it gave up and after how many attempts" "$(tail -1 "$D/r.err" | grep -c 'the thing still failing after 4 attempts')" 1
oa_retry 3 0 "quiet" true 2> "$D/r.err"; eq "oa_retry: a command that works at once prints nothing" "$(wc -c < "$D/r.err" | tr -d ' ')" 0

reset; FAKE_FAILS=2 PATH="$D/rbin:$PATH" KUBECTL="$D/rbin/kubectl" bash "$HERE/pgvector.sh" >/dev/null 2>"$D/pv.err"; rc=$?
eq "pgvector.sh: succeeds after two first-boot failures" "$rc" 0
eq "pgvector.sh: three attempts" "$(cnt)" 3
eq "pgvector.sh: the SQL is sent again on every attempt, not only the first" "$(grep -l 'CREATE EXTENSION' "$D"/rin.* | wc -l | tr -d ' ')" 3
reset; FAKE_FAILS=999 PATH="$D/rbin:$PATH" KUBECTL="$D/rbin/kubectl" bash "$HERE/pgvector.sh" >/dev/null 2>"$D/pv.err"; rc=$?
eq "pgvector.sh: a database that never answers fails (non-zero)" "$([ "$rc" -ne 0 ] && echo yes)" yes
eq "pgvector.sh: and the number of attempts is bounded" "$([ "$(cnt)" -le 30 ] && [ "$(cnt)" -ge 2 ] && echo yes)" yes

reset; rm -f "$D/db-argv" "$D/db-in" "$D/dbn"
cat > "$D/dbbin/kubectl" <<EOS
#!/usr/bin/env bash
case "\$*" in *"get secret"*) exit 1;; esac
case "\$*" in *" exec "*)
  n=\$(cat "$D/rn" 2>/dev/null || echo 0); n=\$((n+1)); echo "\$n" > "$D/rn"
  cat > "$D/rin.\$n"
  [ "\$n" -le 2 ] && exit 2;;
esac
exit 0
EOS
(cd "$HERE" && PATH="$D/dbbin:$PATH" KUBECTL="$D/dbbin/kubectl" kagent_db_secrets) >/dev/null 2>&1
eq "kagent_db_secrets: retries the setup when the database is not ready (3 attempts)" "$(cnt)" 3
eq "kagent_db_secrets: the same two passwords go in on every attempt, and the SQL follows" "$(grep -h "set kagent_owner_password" "$D"/rin.* | sort -u | wc -l | tr -d ' ')/$(grep -l 'kagent.setup_owner_password' "$D"/rin.* | wc -l | tr -d ' ')" "1/3"

# Structure: the scripts that use a database right after rollout status go through the helper.
eq "up.sh sources retry.sh" "$(grep -cE '^\. \./retry\.sh' "$HERE/up.sh")" 1
eq "up.sh: the Substrate database setup is retried" "$(grep -c 'oa_retry .*substrate_db_setup' "$HERE/up.sh")" 1
eq "up.sh: the wait for kagent's database no longer falls through silently after its loop" "$(grep -c 'seq 30); do \$K -n kagent exec kagent-pg-0' "$HERE/up.sh")" 0
eq "dl/install-postgres.sh retries the setup" "$(grep -c 'oa_retry' "$HERE/dl/install-postgres.sh")" 1

echo "# runtime versions and the upgrade of an existing install (issues #245 and the kagent 1.1.1 move)"
# shellcheck source=../versions.sh
( . "$HERE/versions.sh"; echo "$KAGENT_VERSION $SUBSTRATE_VERSION" ) > "$D/vers" 2>/dev/null
eq "versions.sh: kagent 1.1.1 and Substrate 1.1.0 (two versions, not one)" "$(cat "$D/vers")" "1.1.1 1.1.0"
eq "up.sh has no single VER for both products" "$(grep -cE '^VER=' "$HERE/up.sh")" 0
eq "kagent-helm.sh and substrate-helm.sh take their default from versions.sh" "$(grep -c '^\. \./versions.sh' "$HERE/kagent-helm.sh")/$(grep -c '^\. \./versions.sh' "$HERE/substrate-helm.sh")" "1/1"
eq "the worker image tag is the Substrate version" "$(yq -r '.substrateWorkerPool.workerImage' "$HERE/values/kagent.yaml")" "ghcr.io/kagent-dev/substrate/ateworker-gvisor:v1.1.0"

# A fake helm and kubectl: `helm list` answers from $FAKE/releases (lines: name namespace chart), `helm upgrade` is only logged.
FK="$D/up"; mkdir -p "$FK/bin"
cat > "$FK/bin/helm" <<'EOS'
#!/usr/bin/env bash
case "$1" in
  list) ns=""; while [ $# -gt 0 ]; do [ "$1" = -n ] && ns=$2; shift; done
        awk -v ns="$ns" '$2==ns{printf "%s{\"name\":\"%s\",\"namespace\":\"%s\",\"chart\":\"%s\"}", (n++?",":""), $1,$2,$3} BEGIN{printf "["} END{printf "]\n"}' "$FAKE/releases" ;;
  upgrade) echo "helm $*" >> "$FAKE/calls" ;;
  *) echo "fake helm: unexpected $*" >&2; exit 2 ;;
esac
EOS
cat > "$FK/bin/kubectl" <<'EOS'
#!/usr/bin/env bash
case "$*" in
  *"get deployment kagent-controller"*) printf '%s' "${FAKE_CTL_INIT-wait-for-ate-api}" ;;
  *"get deployment ate-api-server"*)    printf '%s' "${FAKE_API_INIT-objectstore-plugin wait-for-postgres}" ;;
  *"rollout status"*) echo "kubectl $*" >> "$FAKE/calls" ;;
  *) echo "kubectl $*" >> "$FAKE/calls" ;;
esac
EOS
chmod +x "$FK/bin/helm" "$FK/bin/kubectl"
mkreleases() { # kagent version, substrate version
  printf '%s\n' "kagent-crds kagent kagent-crds-$1" "kagent kagent kagent-$1" \
    "substrate-crds ate-system substrate-crds-$2" "substrate-atelet ate-system substrate-atelet-$2" "substrate ate-system substrate-$2" \
    "substrate-podcert podcertificate-controller-system substrate-podcert-$2" > "$FK/releases"; }
runup() { rm -f "$FK/calls"; : > "$FK/calls"; (cd "$HERE" && FAKE="$FK" PATH="$FK/bin:$PATH" KUBECTL="$FK/bin/kubectl" bash upgrade.sh "$@") > "$FK/out" 2>&1; echo $?; }
upcalls() { awk '/^helm upgrade/{ for(i=1;i<=NF;i++) if($i=="--install") {printf "%s ", $(i+1)} } ' "$FK/calls"; }

mkreleases 1.1.1 1.1.0
eq "upgrade.sh: nothing to do when every release is at the pinned version" "$(runup)/$(upcalls)" "0/"
eq "upgrade.sh: it says so" "$(grep -c 'already at kagent 1.1.1 and Substrate 1.1.0' "$FK/out")" 1

mkreleases 1.0.1 1.0.1
eq "upgrade.sh: from 1.0.1 it exits 0" "$(runup)" 0
eq "upgrade.sh: from 1.0.1 it upgrades the releases in the Substrate first, then kagent, order" "$(upcalls)" "substrate-crds substrate-podcert substrate-atelet substrate kagent-crds kagent "
eq "upgrade.sh: charts are installed at the right versions" "$(awk '/^helm upgrade/{for(i=1;i<=NF;i++) if($i=="--version") v=$(i+1); n=$0; sub(/.*--install /,"",n); split(n,a," "); printf "%s=%s ", a[1], v}' "$FK/calls")" "substrate-crds=1.1.0 substrate-podcert=1.1.0 substrate-atelet=1.1.0 substrate=1.1.0 kagent-crds=1.1.1 kagent=1.1.1 "
eq "upgrade.sh: the kagent upgrade carries values/kagent.yaml and the post-renderer (it goes through kagent-helm.sh)" "$(grep -c '^helm upgrade --install kagent .*-f values/kagent.yaml.*--post-renderer ./kagent-postrender.sh' "$FK/calls")" 1
eq "upgrade.sh: the Substrate upgrade carries the post-renderer (it goes through substrate-helm.sh)" "$(grep -c '^helm upgrade --install substrate .*--post-renderer ./substrate-postrender.sh' "$FK/calls")" 1
eq "upgrade.sh: it warns that the database migrations are one way" "$(grep -c 'cannot be rolled back' "$FK/out")" 1
eq "upgrade.sh: it warns that memory snapshots of suspended sessions are lost" "$(grep -ci 'memory snapshot' "$FK/out")" 1

mkreleases 1.1.1 1.1.0
eq "upgrade.sh: a controller without its init container is applied again (issue #245), nothing else" "$(FAKE_CTL_INIT= runup)/$(upcalls)" "0/kagent "
eq "upgrade.sh: an API server without its init container is applied again, nothing else" "$(FAKE_API_INIT=objectstore-plugin runup)/$(upcalls)" "0/substrate "
mkreleases 1.1.1 1.0.1
eq "upgrade.sh: only the drifted Substrate releases are upgraded" "$(runup)/$(upcalls)" "0/substrate-crds substrate-podcert substrate-atelet substrate "
mkreleases 1.1.1 1.1.0; grep -v '^kagent-crds' "$FK/releases" > "$FK/r2"; mv "$FK/r2" "$FK/releases"
eq "upgrade.sh: a missing release counts as drift" "$(runup)/$(upcalls)" "0/kagent-crds kagent "
mkreleases 1.0.1 1.0.1
eq "upgrade.sh: SKIP_RUNTIME_UPGRADE=1 changes nothing and says so" "$(SKIP_RUNTIME_UPGRADE=1 runup)/$(upcalls)/$(grep -c 'SKIP_RUNTIME_UPGRADE' "$FK/out")" "0//1"
mkreleases 1.1.1 1.1.0
eq "upgrade.sh --check: exit 0 and no helm upgrade when every release is at the pins" "$(runup --check)/$(upcalls)" "0/"
mkreleases 1.0.1 1.0.1
eq "upgrade.sh --check: exit 3 when a release differs, and it changes nothing" "$(runup --check)/$(upcalls)" "3/"
eq "upgrade.sh --check: it names the releases that differ" "$(grep -c 'kagent: .*1.0.1' "$FK/out")" 1
mkreleases 1.1.1 1.1.0
eq "upgrade.sh --check: a controller without its init container counts as different" "$(FAKE_CTL_INIT= runup --check)" 3
# install.sh: the move of an existing runtime is opt-in
eq "install.sh asks upgrade.sh --check first" "$(grep -c 'components/runtime/upgrade.sh --check' "$ROOT/install.sh")" 1
eq "install.sh: RUNTIME_UPGRADE=1 is the opt-in and the header names it" "$(grep -c 'RUNTIME_UPGRADE' "$ROOT/install.sh")/$(sed -n '1,120p' "$ROOT/install.sh" | grep -c 'RUNTIME_UPGRADE=1')" "$(grep -c 'RUNTIME_UPGRADE' "$ROOT/install.sh")/1"
eq "install.sh: without the opt-in it says an existing runtime was found and that a reinstall is needed" "$(grep -c 'needs a reinstall' "$ROOT/install.sh")" 1

eq "install.sh runs upgrade.sh only with RUNTIME_UPGRADE=1 (and the prerequisites not skipped)" "$(grep -c 'RUNTIME_UPGRADE:-0}" = 1 \]; then bash components/runtime/upgrade.sh$' "$ROOT/install.sh")" 1
eq "install.sh no longer names a runtime version of its own" "$(grep -c 'kagent 1\.0\.1\|Substrate 1\.0\.1' "$ROOT/install.sh")" 0

echo "# kagent 1.1: the controller waits for its serving certificate on port 8444"
# A fake kubectl whose rollout never finishes, and that lists the pod and the certificate requests.
mkdir -p "$D/rb"
cat > "$D/rb/kubectl" <<'EOS'
#!/usr/bin/env bash
case "$*" in
  *"rollout status"*) echo "error: timed out" >&2; exit 1 ;;
  *"get podcertificaterequests"*) echo "PCR-LIST-CALLED" ;;
  *"get pods"*) echo "PODS-LIST-CALLED" ;;
esac
exit 0
EOS
cat > "$D/rb/helm" <<'EOS'
#!/usr/bin/env bash
exit 0
EOS
chmod +x "$D/rb/kubectl" "$D/rb/helm"
(cd "$HERE" && PATH="$D/rb:$PATH" KUBECTL="$D/rb/kubectl" bash kagent-helm.sh) > "$D/rb/out" 2>&1; RBRC=$?
eq "kagent-helm.sh: a controller that does not become ready makes the script fail" "$RBRC" 1
eq "kagent-helm.sh: it names the serving certificate on 8444 as a cause and looks at the certificate requests" "$(grep -c 'PCR-LIST-CALLED' "$D/rb/out")/$(grep -c '8444' "$D/rb/out")/$(grep -q 'substrate-podcert' "$D/rb/out" && echo 1)" "1/1/1"

echo "# the CA pools use the key type of Substrate 1.1.0 (P-384, as its own installer creates them)"
eq "up.sh: five CA pools, all ECDSAP384 (one key type for the pools, as upstream 1.1.0)" "$(grep -E '^mkpool ' "$HERE/up.sh" | awk '{print $NF}' | sort | uniq -c | tr -s ' ' | tr '\n' ';')" " 5 ECDSAP384;"

echo "# the runtime takes an identity token and no identity header (ADR 0006 Amendment 6)"
eq "kagent values: the controller's auth mode is trusted-proxy" "$(yq -r '.config.server.auth.mode' "$HERE/values/kagent.yaml")" trusted-proxy
eq "kagent values: the user id claim is the default (sub), not changed" "$(yq -r '.config.server.auth.userIdClaim // "default"' "$HERE/values/kagent.yaml")" default
eq "kagent values: the ServiceAccount authority is not enabled (the principal would be the ServiceAccount)" "$(yq -r '.config.server.auth.serviceAccount // "off"' "$HERE/values/kagent.yaml")" off
eq "kagent values: the shell tool switch is not set here (kagent 1.1.1 has it for the whole install only, ADR 0006 Amendment 6)" "$(yq -r '.config.runtimeDefaults.builtinTools.disableBash // "unset"' "$HERE/values/kagent.yaml")" unset
# The pinned chart, rendered with our values. Needs the network (helm pulls the chart); without it the check says so and is skipped.
# shellcheck source=../versions.sh
. "$HERE/versions.sh"
if command -v helm >/dev/null 2>&1 && timeout 60 helm template kagent "$KAGENT_OCI/kagent" --version "$KAGENT_VERSION" -n kagent -f "$HERE/values/kagent.yaml" > "$D/kagent-render.yaml" 2> "$D/kagent-render.err"; then
  eq "the pinned kagent chart renders the controller with server.auth.mode trusted-proxy" "$(yq -r 'select(.kind=="ConfigMap" and .metadata.name=="kagent-controller")|.data["controller.yaml"]' "$D/kagent-render.yaml" | yq -r '.server.auth.mode')" trusted-proxy
else
  echo "  skip the pinned chart render (helm could not pull $KAGENT_OCI/kagent $KAGENT_VERSION: $(head -c 120 "$D/kagent-render.err"))"
fi
# the controller cannot send a token to itself: its own tool server's discovery is off, by the label the post-renderer sets
eq "kagent-api: discovery is switched off by label" "$(jq -r 'select(.kind=="RemoteMCPServer" and .metadata.name=="kagent-api")|.metadata.labels["kagent.dev/discovery"]' <<<"$PDOCS")" disabled
eq "kagent-api keeps its other labels" "$(jq -r 'select(.kind=="RemoteMCPServer" and .metadata.name=="kagent-api")|.metadata.labels["app.kubernetes.io/name"]' <<<"$PDOCS")" kagent
eq "the other tool server is untouched" "$(jq -c 'select(.kind=="RemoteMCPServer" and .metadata.name=="kagent-tool-server")|.metadata|has("labels")' <<<"$PDOCS")" false
sed '/^# Source: kagent\/templates\/toolserver-api.yaml/,/^---$/d' "$D/rendered.yaml" > "$D/no-api.yaml"
bash "$PR" < "$D/no-api.yaml" >/dev/null 2>&1; eq "without the kagent-api tool server the post-renderer fails (a renamed object must not leave discovery on)" "$?" 1

echo "# kubectl-ate: the pinned version is used, whatever is on the PATH (ADR 0006 Amendment 6)"
# shellcheck source=../kubectl-ate.sh
. "$HERE/kubectl-ate.sh"
mkdir -p "$D/ka/path-old" "$D/ka/path-new" "$D/ka/net" "$D/ka/tools"
mkfake() { # dir version
  printf '#!/bin/sh\n[ "$1" = "--version" ] && echo "kubectl-ate version v%s commit=abc built=x linux/amd64"\nexit 0\n' "$2" > "$1/kubectl-ate"; chmod +x "$1/kubectl-ate"; }
mkfake "$D/ka/path-old" 1.0.1
mkfake "$D/ka/path-new" 1.1.0
eq "version of a binary, read with --version" "$(ate_cli_version "$D/ka/path-new/kubectl-ate")" 1.1.0
eq "version of an old binary" "$(ate_cli_version "$D/ka/path-old/kubectl-ate")" 1.0.1
eq "version of something that is not kubectl-ate is empty" "$(ate_cli_version /bin/echo)" ""
mkdir -p "$D/ka/gnu"; printf '#!/bin/sh\necho "echo (GNU coreutils) 9.4"\necho "License GPLv3+: GNU GPL version 3 or later <https://gnu.org/licenses/gpl.html>."\n' > "$D/ka/gnu/echo"; chmod +x "$D/ka/gnu/echo"
eq "a tool that prints 'version 3' on a later line is not a kubectl-ate version" "$(ate_cli_version "$D/ka/gnu/echo")" ""
# a fake curl serves the pinned release asset (a script that says it is 1.1.0) and its checksum
cp "$D/ka/path-new/kubectl-ate" "$D/ka/net/asset"
ASSUM=$(shasum -a 256 "$D/ka/net/asset" | awk '{print $1}')
mkdir -p "$D/ka/bin"
cat > "$D/ka/bin/curl" <<EOS
#!/usr/bin/env bash
echo "curl \$*" >> "$D/ka/curl.log"
out=""; url=""
while [ \$# -gt 0 ]; do case "\$1" in -o) out=\$2; shift;; http*) url=\$1;; esac; shift; done
case "\$url" in
  *.sha256) printf '%s  asset\n' "\${FAKE_SUM:-$ASSUM}" > "\$out";;
  *) cp "$D/ka/net/asset" "\$out";;
esac
EOS
chmod +x "$D/ka/bin/curl"
run_ensure() { # dir-on-the-PATH ; prints the version of the kubectl-ate that the shell runs afterwards
  ( export PATH="$1:$D/ka/bin:/usr/bin:/bin" SUBSTRATE_VERSION=1.1.0 KUBECTL_ATE_DIR="$D/ka/tools"; ate_cli_ensure >"$D/ka/out" 2>&1; ate_cli_version "$(command -v kubectl-ate)" ); }
: > "$D/ka/curl.log"
eq "the right version on the PATH is used, nothing is downloaded" "$(run_ensure "$D/ka/path-new")/$(wc -l < "$D/ka/curl.log" | tr -d ' ')" "1.1.0/0"
eq "an older version on the PATH is not used: the pinned one is downloaded into the tool directory and runs" "$(run_ensure "$D/ka/path-old")/$(wc -l < "$D/ka/curl.log" | tr -d ' ')" "1.1.0/2"
eq "the message names both versions" "$(grep -c '1.0.1.*1.1.0' "$D/ka/out")" 1
eq "the copy is in the install's own directory, and the PATH binary was not changed" "$(ls "$D"/ka/tools/*/kubectl-ate 2>/dev/null | wc -l | tr -d ' ')/$(ate_cli_version "$D/ka/path-old/kubectl-ate")" "1/1.0.1"
: > "$D/ka/curl.log"
eq "a copy already in the tool directory is reused, nothing is downloaded" "$(run_ensure "$D/ka/path-old")/$(wc -l < "$D/ka/curl.log" | tr -d ' ')" "1.1.0/0"
rm -rf "$D/ka/tools"
eq "no kubectl-ate on the PATH: the pinned one is downloaded" "$(run_ensure /nonexistent)" 1.1.0
rm -rf "$D/ka/tools"
( export PATH="/nonexistent:$D/ka/bin:/usr/bin:/bin" SUBSTRATE_VERSION=1.1.0 KUBECTL_ATE_DIR="$D/ka/tools" FAKE_SUM=0000; ate_cli_ensure >"$D/ka/out" 2>&1 ); eq "a checksum that does not match stops the install" "$?" 1
eq "up.sh uses the helper and has no download of its own left" "$(grep -c '^ate_cli_ensure' "$HERE/up.sh")/$(grep -c 'releases/download' "$HERE/up.sh")" "1/0"

echo
echo "passed=$PASS failed=$FAIL"
[ "$FAIL" -eq 0 ]
