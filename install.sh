#!/usr/bin/env bash
# OpenAgentix installer: one command, idempotent, ordered.
#   1. cluster, kind or k3s (optional)    4. build/load the bridge and kb images, build/push the example skill
#   2. prerequisites (upstream Helm)      5. helm upgrade --install openagentix charts/openagentix
#   3. Secrets from the environment       6. ingest the sample knowledge corpus (when knowledge.enabled)
#
# Required env (unless the Secret already exists in the cluster):
#   ANTHROPIC_API_KEY       provider key for the claude-haiku model (-> agentgateway-system/anthropic-api-key)
#   TELEGRAM_BOT_TOKEN      bot token for the bridge             (-> openagentix-gateway/telegram-bridge)
# Optional env:
#   TELEGRAM_ALLOWED_CHAT_IDS  comma-separated chat ids allowed to talk to the agent (the bridge refuses to start without it, unless bridge.allowlist.enabled=false)
#   GOOGLE_API_KEY             creates agentgateway-system/gemini-api-key (for a gemini model you add to values)
#   NOTIFY_TELEGRAM_CHAT_ID    only with notify.enabled: creates (when absent, never printed, kept on re-runs) the Secret holding the
#                              destination `owner-telegram` (this chat) and copies the bridge's bot token next to it. This is the opt-in:
#                              installing never creates a way for agents to message someone without it.
#   NOTIFY_OWNER_TELEGRAM=1    the same, using the FIRST id of TELEGRAM_ALLOWED_CHAT_IDS when NOTIFY_TELEGRAM_CHAT_ID is not set
# Switches (all optional):
#   CLUSTER=openagentix  CREATE_CLUSTER=1  KUBE_CONTEXT=<type>-$CLUSTER
#   CLUSTER_TYPE=kind    kind (default) or k3d (k3s in Docker; docs/diary/guide/install-k3s.md). K3D_NODE_IMAGE=rancher/k3s:v1.37.2-k3s1 picks the k3s version.
#   CLUSTER_TYPE=remote  an EXISTING cluster (for example GKE), run once on GKE with images built by hand (docs/diary/guide/install-gke.md).
#                        KUBE_CONTEXT is required and its API server must answer; no cluster is created, kind and k3d are not needed, nothing runs
#                        on a node (no docker exec, no ctr). The images are pushed to IMAGE_REGISTRY instead of loaded (ADR 0022). Refused, before
#                        anything changes: images to build without IMAGE_REGISTRY, CREATE_CLUSTER=1, the example skill without SKIP_SKILL=1, and
#                        MODEL_PROVIDER=ollama without MODEL_BASE_URL.
#   IMAGE_REGISTRY=host[:port]/path  CLUSTER_TYPE=remote only (refused on kind and k3d; needed when the installer builds an image). Every image is
#                        built with docker buildx for IMAGE_PLATFORM and pushed to IMAGE_REGISTRY/openagentix/<name>:dev-<hash of the source>-<arch>
#                        (a tag already there for that platform is reused, IMAGE_REBUILD=1 pushes again); the digest is checked in the registry and
#                        the chart gets <path>.image.repository, .tag and .digest, so the nodes pull by digest. Before helm upgrade every platform
#                        image must be qualified (never Docker Hub by default) and under IMAGE_REGISTRY; your own images by tag get a warning. Example:
#                        europe-west4-docker.pkg.dev/<project>/<repository>. Log in first yourself (Artifact Registry: gcloud auth configure-docker
#                        <region>-docker.pkg.dev); the installer never logs in and never handles a credential. The nodes pull with their own
#                        credentials (GKE, same project: roles/artifactregistry.reader on the node service account), no imagePullSecrets.
#                        ghcr.io/openagentix (the signed release images, ADR 0018) is refused. With QUICKSTART_BYO=1 the sample agent goes to
#                        IMAGE_REGISTRY/openagentix-examples/echo-a2a and only that prefix is allowed for container agents (an own prefix list in
#                        your values must name it). hack/images.sh.
#   RELEASE_VERSION=vX.Y.Z  install the release images (signed at release; not checked here), build nothing (ADR 0018 Amendment 1). Every platform image becomes
#                        ghcr.io/openagentix/<name>:X.Y.Z (the tag is the version without the v) and the nodes pull it: no docker build, no buildx, no
#                        kind or k3d image load, no Go or Node toolchain. Works on kind, k3d and remote. The chart is the one in this checkout. Example:
#                        RELEASE_VERSION=v0.3.0-rc.2 PROFILE=quickstart ./install.sh . Refused, before anything changes: a version that is not vX.Y.Z or
#                        vX.Y.Z-pre, IMAGE_REGISTRY, IMAGE_PLATFORM, IMAGE_REBUILD=1, and QUICKSTART_BYO=1 on remote. By tag, not by digest (the images are
#                        linux/amd64 and linux/arm64 since v0.3.0-rc.2; v0.3.0-rc.1 is linux/amd64 only and the installer warns on arm64 for it;
#                        the packages on ghcr.io are public). An image the chart does not set to openagentix/<name>:dev (your own
#                        values) is left alone. QUICKSTART_BYO=1 and the use case samples still build their own images with docker on kind and k3d.
#   IMAGE_PLATFORM=linux/amd64  CLUSTER_TYPE=remote only (the default there), or linux/arm64; one platform. On Apple silicon an amd64 build runs the
#                        Go compiler under emulation and is slow; BUILDX_BUILDER (read by buildx) can name a remote amd64 builder.
#   (PodDisruptionBudget check) Before helm upgrade, on every cluster type, hack/pdb-check.sh reads the budgets of the platform namespaces and stops with
#                        exit 1 when a budget that this release does not own selects a pod of the chart (ADR 0024). The remote preflight switch does not skip it;;
#                        availability.podDisruptionBudgets.enabled=false in your values does (no budgets of ours, nothing to clash with).
#   (Helm)               Helm 3.x only; the installer stops first, naming the version it found, with Helm 4 (issue #388). docker is needed on CLUSTER_TYPE=remote only when an image
#                        is built (not with RELEASE_VERSION, and not when every image comes from your own values and SKIP_*_IMAGE=1); it says so before anything changes.
#   (interrupted Helm)   Before it builds or applies anything, on a cluster that exists, the installer looks for releases it owns that an interrupted Helm step left in
#                        pending-install, pending-upgrade or pending-rollback (hack/helm-pending.sh). It says which release and state. A release with a deployed
#                        revision is rolled back to the last one (helm rollback), but only when the pending step is older than HELM_PENDING_MIN_AGE seconds (default 900);
#                        a younger one may still be running, and it stops and prints the command. A release with no deployed revision (a first install that was
#                        interrupted) stops the run with the exact `helm uninstall` command, unless HELM_CLEAR_PENDING_INSTALL=1 is set: then that one release is
#                        uninstalled and the install goes on. Nothing else is ever deleted. Releases of the prerequisites are looked at too, unless SKIP_PREREQS=1.
#   SKIP_PREFLIGHT=1     with CLUSTER_TYPE=remote, do not run hack/preflight.sh first. It reads the cluster (Kubernetes 1.37 or newer, the certificates and
#                        admission policy APIs, Gateway API CRD bundle, default StorageClass, nodes, Pod Security labels), prints PASS/WARN/FAIL with a fix
#                        for each, changes nothing, and stops the install on a FAIL. You can run it alone: KUBE_CONTEXT=<context> hack/preflight.sh
#                        It also prints INFO lines (not counted): Spot nodes, and on GKE that Autopilot is not supported (it cannot detect Autopilot).
#   SET_DEFAULT_STORAGECLASS=<name>  mark that StorageClass as the cluster default (any CLUSTER_TYPE; never done without this). For a cluster that
#                        has classes but no default, such as GKE 1.37 rapid (usual choice there: standard-rwo, pd-balanced). Checked (read only) before
#                        anything changes, changed in step 1 with one kubectl patch on KUBE_CONTEXT. Refused, with nothing changed, when the class does not exist
#                        or another class is the default; nothing to do when it already is. Prints what it changed and how to undo it.
#   SERVICE_ACCOUNT_ISSUER=https://...  the service account issuer the workload tool server trusts (container agents with a tool profile). Default: read
#                        from the cluster (/.well-known/openid-configuration, then the kube-apiserver flag) and passed only when the chart value is not
#                        set in a values file and differs from the chart default (kind and k3s), so the default render does not change (hack/sa-issuer.sh)
#   gateway.serviceType  (chart value, ADR 0023; set it in a values file) the type of the model gateway's Service: ClusterIP (default) or
#                        LoadBalancer. The default has no public IP on any cluster type. After a CLUSTER_TYPE=remote install, and after a failure once the
#                        chart was being applied, the installer reads the Services (read only) and warns about each LoadBalancer or NodePort one, or says it
#                        could not check (hack/gateway-service-type.sh). Not run on a cluster yet.
#   ALLOW_LOCAL_CONTEXT=1  with CLUSTER_TYPE=remote, accept a KUBE_CONTEXT that is the name of a local cluster (kind-*, k3d-*, docker-desktop, ...)
#   NODE_SETTINGS=daemonset  set the two node sysctls for gVisor pod networking (components/runtime/NOTES.md) with the privileged DaemonSet
#                        components/runtime/node-settings.yaml (its own namespace) instead of docker exec. Default: docker exec on kind and k3d,
#                        nothing on remote. Not proven necessary, and not run on GKE.
#   SKIP_PREREQS=1       never touch kagent/Substrate/agentgateway/ToolHive
#   RUNTIME_UPGRADE=1    move an EXISTING kagent + Substrate install to the pinned versions in place (components/runtime/upgrade.sh). Off by default: without it the
#                        installer stops when it finds a runtime that is not at the pinned versions and says that a reinstall is needed. One-way database migrations;
#                        memory snapshots of suspended sessions are not restored.
#   FORCE_PREREQS=1      re-run the upstream installers even if their Helm releases exist (this re-applies
#                        components/runtime/values/substrate.yaml and DROPS any Substrate additions made by spikes/ax)
#   SKIP_SKILL=1         do not build/push the example skill; use the digest in values.yaml
#   SKIP_BRIDGE_IMAGE=1  do not build/load the bridge image
#   SKIP_KB_IMAGE=1      do not build/load the knowledge base image (services/kb)
#   SKIP_A2A_CALL_IMAGE=1  do not build/load the schedule caller image (tools/a2a-call); it is only built when `schedules` is not empty
#   SKIP_KB_INGEST=1     do not ingest components/knowledge/sample into collection "openagentix"
#   SKIP_NOTIFY_IMAGE=1  do not build/load the notify image (services/notify); it is only built when notify.enabled is true
#   SKIP_A2A_GATE_IMAGE=1  do not build/load the A2A gate image (services/a2a-gate); it is only built when governance.a2a.enabled is true
#   SKIP_CONTROL_PLANE_IMAGE=1  do not build/load the control plane image (services/control-plane); it is only built when controlPlane.enabled is true
#   SKIP_DIAGNOSTICS_IMAGE=1  do not build/load the diagnostics image (services/diagnostics); it is only built when diagnostics.enabled and diagnostics.cluster.enabled are true
#   DIAGNOSTICS_APISERVER_CIDRS  the API server addresses cluster-read's NetworkPolicy lets it reach (a comma list, or found as for the control plane)
#   DIAG_VMCP_SETTLE=30   seconds to wait for the DiscoveredAuthConfig conditions of the diagnostics group's vMCPs (the install fails when one is False)
#   SKIP_CONSOLE_IMAGE=1  do not build/load the console image (services/console + console); it is only built when console.enabled is true
#   CONSOLE_APISERVER_CIDRS="10.0.0.0/24 ..."  the API server addresses the console's NetworkPolicy allows (comma or space separated);
#                        default: derived like the control plane's, unless console.apiServerCIDRs is set in a values file
#   CONTROL_PLANE_APISERVER_CIDRS="10.0.0.0/24 ..."  the API server addresses the control plane's NetworkPolicy allows (comma or space separated);
#                        default: derived like Agent Kourier's (components/channels/apiserver-cidrs.sh), unless controlPlane.apiServerCIDRs is set in a values file
#   VALUES_FILE="a.yaml b.yaml"  extra values files for the chart, space-separated, applied in order (maps are merged, lists
#                        such as agents[] or schedules[] are REPLACED by the later file) (e.g. more agents, schedules, networkPolicy.extraA2ACallers for a
#                        chat gateway of your own). Helm replaces rather than merges the release values, so pass the
#                        same files on every run, or the extras disappear.
#   STUB_SCENARIOS=<file or directory>  scenario files for the stub model (ADR 0026, B; services/stub-model/README.md). Each *.json file is passed to
#                        the chart with --set-file gateway.stubModel.scenarios.files.<name, dots escaped>=<path>, in name order; the chart makes the
#                        ConfigMap and the mount, and a changed file restarts the stub. Names: lowercase letters, digits, dashes, then .json; at most
#                        256 KiB in all. When the install uses a real model (the stub is off) it prints one line and passes nothing. Like VALUES_FILE
#                        it must be given on EVERY run, because Helm replaces release values. The stub is a test component: a run with scenarios
#                        is SCRIPTED, and a demo or a diary entry must say so and name the file.
#   KOURIER_VALUES_FILE="k.yaml"  extra values for the Agent Kourier release (see components/channels/kourier-values.yaml)
#   KOURIER_APISERVER_CIDRS="10.0.0.0/24 ..."  the API server addresses Kourier's NetworkPolicy allows (comma or space separated); default: on kind the
#                        /24 of the API server's node address, elsewhere the exact endpoint addresses (components/channels/apiserver-cidrs.sh)
# Observability is opt-in too: the ONE switch is the chart value observability.enabled (components/observability/demo-values.yaml). When the chart
# renders its marker ConfigMap (openagentix-observability) this script applies the same settings to what the chart does not own: the kagent
# controller and agent runtimes (components/runtime/kagent-helm.sh, only when they differ from the release) and the Agent Kourier release.
# Channels and triggers (Agent Kourier) are opt-in. The ONE switch is the chart value channels.kourier.enabled (default false), set
# in a VALUES_FILE, e.g. VALUES_FILE=components/channels/demo-values.yaml ./install.sh . When it is true this script installs the
# pinned Kourier release (components/channels/kourier.sh, cosign-verified when cosign exists) BEFORE the chart, generates the
# Secret of each webhook connection when absent (random, never printed), and the chart admits Kourier's pod to the kagent controller.
#   RELEASE_NS=openagentix-system  AGENT_WAIT=900s
#   mcp.virtual.ownServiceAccounts (ADR 0031): with it true (components/tools/own-service-accounts-values.yaml) the chart gives every tool server an account with no
#                        right on Secrets, and this script checks as each account that it cannot read a Secret or create a pod, StatefulSet or Deployment (a yes
#                        fails the install, naming the account), that every backend of each tool server is ready, and then deletes the operator's <name>-vmcp
#                        objects. Turning it from true to false on a live release is refused unless ALLOW_TOOL_SECRET_READ=1. With it false, and header
#                        credentials in the install, a warning names their Secrets (not their values).
#   mcp.serversNamespace (ADR 0031 Amendment 1): with a name set (components/tools/servers-namespace-values.yaml) the MCPServer objects of mcp.servers (fetch, osv) and their
#                        proxy runners live in a namespace of their own, so a runner that can create pods does so where no credential is. This script makes that namespace and
#                        labels it Pod Security restricted before the chart is applied, restarts every tool server whose group holds a moved server (every run with the value
#                        set, after the chart and before the checks: a tool server that ran through the move keeps calling the old proxy address), and fails the install when an
#                        MCPServer is left in the tools namespace, when a runner account can create pods there or read a Secret, or when the servers namespace holds a Secret.
#                        Setting it back to "" on a live release (read from the release; a read that fails stops the run) is refused unless ALLOW_SERVERS_IN_TOOLS_NAMESPACE=1.
#                        The namespace must be one this installer made (a label openagentix.io/servers-namespace=<release>) and nothing else may live in it: an existing
#                        namespace without the label is refused, and ALLOW_SERVERS_NAMESPACE_ADOPT=1 adopts only an EMPTY one (no pods, Secrets, RoleBindings, or
#                        ServiceAccounts other than default). Nothing in it may be borrowed: before the apply and after it, no Secret, no ServiceAccount or RoleBinding that is
#                        not a runner account of its servers. With networkPolicy.enabled=false a warning says that every pod can call the proxies.
#                        While it is empty and credentials sit in the tools namespace, a warning names their Secrets (not their values). Calls to the servers fail from the
#                        move until the restart: turn it on between runs.
#   ALLOW_VALUE_REMOVAL=1 Helm replaces the user-supplied values of the release on every run, so a shorter VALUES_FILE list than the one you installed
#                        with would drop whole features and agents without a word. Before anything is changed, hack/release-values-diff.sh compares the
#                        key paths and named list entries of the existing release with the values of this run and, when the release has some that this
#                        run lacks, lists them and stops (exit 1). ALLOW_VALUE_REMOVAL=1 prints the list and goes on. A first install and an unchanged
#                        list pass silently. A release that cannot be read stops the installer in every case. The keys the installer sets itself are
#                        not compared (hack/release-values-ignore.txt).
#   ALLOW_KB_ACCESS_OFF=1  knowledge base isolation (ADR 0030, chart value knowledge.access.mode) is opt-in. With a mode set, this script creates one value per tool
#                        group (Secrets kb-callers and kb-caller-<group>, only when absent, never printed) before the chart is applied, and after it checks that every
#                        vMCP of those groups keeps the knowledge base as a ready backend. A run that would turn mode "enforce" of the live release off (a values file
#                        left out of VALUES_FILE does that, because Helm replaces the release values) stops before anything is changed, unless ALLOW_KB_ACCESS_OFF=1.
#                        With the mode empty and profiles on two or more groups that list the knowledge tools, it prints the warning of the chart's NOTES.txt.
#   CHECK_NETPOL=1       after the install, run hack/netpol-check.sh: two throwaway pods in $RELEASE_NS, a deny-all ingress policy on one, and a PASS only
#                        when the other is cut off. It prints PASS, FAIL (the network plugin does not enforce NetworkPolicy, so the isolation claims do
#                        not hold on this cluster) or INCONCLUSIVE. Off by default. It says nothing about egress to the internet.
#   REQUIRE_NETPOL=1     with CHECK_NETPOL=1: a FAIL or INCONCLUSIVE makes the installer exit non-zero (after the install is done).
# Tool profiles and per-agent egress (ADR 0006, round 2) are opt-in too: mcp.profiles, agents[].toolProfile and agents[].egress.allow
# (components/governance/profiles-demo-values.yaml, which must come LAST in VALUES_FILE because it restates the agents list). This script
# only waits for the extra vMCP of each profile; there is nothing else to create, and no Secret.
# The A2A gate (ADR 0006, round 1) is opt-in too: the ONE switch is the chart value governance.a2a.enabled (components/governance/demo-values.yaml).
# When the chart renders the gate, this script builds and loads its image, creates one static key per Kourier binding (Secret a2a-key-<binding> in the
# channels namespace, only when absent, random, never printed) and writes the SHA-256 of each key into the gate's hash Secret (a2a-gate-keys) and makes the key of the audit user id hash (Secret a2a-gate-audit-key, only when absent), all
# BEFORE the single helm upgrade that also moves the callers to the gate, so no caller is ever cut off.
# The control plane (ADR 0007, slice 1) is opt-in too: the ONE switch is the chart value controlPlane.enabled (components/control-plane/demo-values.yaml,
# which needs components/governance/profiles-demo-values.yaml). When the chart renders the controller, this script builds and loads its image, passes
# the hash of its source and the API server addresses to the chart, and waits for the Deployment. It does nothing per agent: an AgentDefinition
# (components/control-plane/researcher.yaml) is applied by you, and the controller makes its key, its objects and its registration. The installer never touches
# the controller's key ConfigMap (llm-api-keys-control-plane) nor the Secrets of built agents; the CRD stays when the release is uninstalled.
# The web console (ADR 0007, slice 3) is opt-in too: the ONE switch is the chart value console.enabled (components/console/demo-values.yaml, which needs the control plane).
# When the chart renders it, this script builds its image with the REPOSITORY ROOT as the build context (docker build -f services/console/Dockerfile .: the
# Dockerfile builds the web app, so Docker and network access are needed), loads it into the cluster, passes the hash of both sources and the API server addresses to the
# chart, creates the login token Secret console-token (48 random characters, only when absent, never printed, kept on re-runs), waits for the Deployment and tells
# you how to open it (kubectl port-forward; the token is read with a command it prints, never echoed by the installer). Nobody can connect to the console
# inside the cluster, and there is no Ingress. With console.knowledge.enabled it also makes the console's own value for the knowledge base's stats route (Secrets
# kb-stats-reader and console-kb-reader, one random value, only when absent, never printed; hack/console-kb-reader.sh).
# Long-term memory (agents[].memory.enabled): needs pgvector in kagent's PostgreSQL; step 3b below enables it. The embedding
# ModelConfig's gateway key (Secret memory-virtual-key in the kagent namespace) is created like the agents' keys.
# The knowledge block creates (only when absent, never overwritten, so they stay stable across re-runs) the Secrets
# kb-admin, kb-postgres, kb-database and, for gateway-routed embeddings, kb-virtual-key (and, with knowledge.kb.graph.enabled, the extraction key kb-extract-key) in openagentix-knowledge.
# Secret values are never echoed, never put in argv or written to disk.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

CLUSTER=${CLUSTER:-openagentix}
# shellcheck source=hack/cluster.sh
. hack/cluster.sh   # CLUSTER_TYPE=kind (default) or k3d: what differs between the two (context, node, image load, creation)
cluster_check_type || exit 1
# shellcheck source=hack/images.sh
. hack/images.sh   # IMAGE_REGISTRY and IMAGE_PLATFORM (ADR 0022): build and push on remote; kind and k3d build and load as before
release_check || exit 1   # RELEASE_VERSION (ADR 0018 Amendment 1): before images_check, so its own message names what is wrong
images_check || exit 1
RELEASE_MODE=0; [ -z "${RELEASE_VERSION:-}" ] || RELEASE_MODE=1
if [ "$RELEASE_MODE" = 1 ]; then
  echo "RELEASE_VERSION=$RELEASE_VERSION: the platform images are ghcr.io/openagentix/<name>:$(release_tag), pulled by the nodes. Nothing is built."
  # v0.3.0-rc.1 is the one release whose images are linux/amd64 only; from v0.3.0-rc.2 on they are multi-platform indexes (ADR 0018 Amendment 2)
  case "$(uname -m)" in arm64|aarch64) { [ "$CLUSTER_TYPE" = remote ] || [ "$RELEASE_VERSION" != v0.3.0-rc.1 ]; } || echo "WARN: the release images of v0.3.0-rc.1 are linux/amd64 only and this machine is $(uname -m): a local cluster here has arm64 nodes that cannot pull them. Use v0.3.0-rc.2 or later, an amd64 host or a remote amd64 cluster." >&2;; esac
fi
if [ "$CLUSTER_TYPE" = remote ] && [ "${CREATE_CLUSTER:-}" = 1 ]; then echo "ERROR: CREATE_CLUSTER=1 with CLUSTER_TYPE=remote: the installer never creates a remote cluster. Create it with the cloud's own tool and unset CREATE_CLUSTER. Nothing was changed." >&2; exit 1; fi
CTX=${KUBE_CONTEXT:-$(cluster_ctx)}
export CLUSTER CLUSTER_TYPE KUBE_CONTEXT=$CTX   # the component scripts (runtime, gateway, tools) read all three
REMOTE=0; NODE=""; CLUSTER_NET=""
if [ "$CLUSTER_TYPE" = remote ]; then REMOTE=1; else NODE=$(cluster_node); CLUSTER_NET=$(cluster_network); fi   # remote: no node container, no Docker network
K=${KUBECTL:-kubectl}
RELEASE=openagentix
RELEASE_NS=${RELEASE_NS:-openagentix-system}
CHART=charts/openagentix
AGENT_WAIT=${AGENT_WAIT:-900s}
CRANE_IMAGE=${CRANE_IMAGE:-gcr.io/go-containerregistry/crane:latest}
GW_NS=agentgateway-system
BRIDGE_NS=openagentix-gateway
BRIDGE_SECRET=telegram-bridge
KAGENT_NS=kagent

t0=$(date +%s)
log(){ printf '\n=== %s (+%ss)\n' "$*" "$(( $(date +%s) - t0 ))"; }
# shellcheck source=hack/gateway-service-type.sh
. hack/gateway-service-type.sh
GW_CHECK_ON_DIE=0   # set to 1 just before the chart is applied: from then on a failed remote install also reports LoadBalancer and NodePort Services
die(){ printf '\nERROR: %s\n' "$*" >&2; [ "$GW_CHECK_ON_DIE" != 1 ] || { GW_CHECK_ON_DIE=0; gw_exposure_check "$K" "$CTX" || true; }; exit 1; }
gate_audit_key_check(){  # ns secret required(true|false): a Secret without the data key `key` stops the install when the gate requires the key
  local ns=$1 sec=$2 req=$3
  $K get secret -n "$ns" "$sec" -o json | jq -e '(.data // {}) | has("key")' >/dev/null && return 0
  if [ "$req" = true ]; then
    die "Secret $ns/$sec has no data key \"key\", and the gate refuses to start without the key (more than one replica, or governance.a2a.audit.requireKey=true). Add it before the install: $K create secret generic $sec -n $ns --from-file=key=<(openssl rand -hex 32) --dry-run=client -o yaml | $K apply -f -   (or set governance.a2a.audit.requireKey=false on a single replica)"
  fi
  echo "WARN: Secret $ns/$sec has no data key \"key\": the gate will use its own random key in each pod, so a conversation that lands on another pod starts again. Add the key ($K create secret generic $sec -n $ns --from-file=key=<(openssl rand -hex 32) --dry-run=client -o yaml | $K apply -f -) and run: $K rollout restart deploy/a2a-gate -n $ns"
}


# --- 0. preflight: tools and env, before anything is changed ----------------------------------------------
need=(docker "$CLUSTER_TYPE" kubectl helm jq yq openssl shasum)
[ "$REMOTE" = 0 ] || need=(kubectl helm jq yq openssl shasum)   # remote: no kind, no k3d, and docker only when an image is built (checked below, where the builds are known)
missing=(); for c in "${need[@]}"; do command -v "$c" >/dev/null || missing+=("$c"); done
[ ${#missing[@]} -eq 0 ] || die "missing tools on PATH: ${missing[*]}"
# Helm 3.x only (issue #388): Helm 4 refuses the scripts the runtime steps pass to --post-renderer. Before anything is read or changed.
# shellcheck source=hack/helm-version.sh
. hack/helm-version.sh
helm_require_v3 || exit 1

CLUSTER_UP=0; cluster_exists && CLUSTER_UP=1
# remote: an existing cluster only. Stop here when its API server does not answer (nothing is created, nothing was changed).
[ "$REMOTE" = 0 ] || [ "$CLUSTER_UP" = 1 ] || die "cannot reach the API server of kube context '$CTX' (CLUSTER_TYPE=remote never creates a cluster; check: kubectl --context $CTX get --raw /version). Nothing was changed."
# remote: read-only checks of the cluster (hack/preflight.sh, issue #168), before anything is created. A FAIL stops here; SKIP_PREFLIGHT=1 skips it.
if [ "$REMOTE" = 1 ] && [ "${SKIP_PREFLIGHT:-0}" != 1 ]; then log "preflight: the remote cluster"; KUBE_CONTEXT=$CTX bash hack/preflight.sh || die "the preflight found a problem in cluster '$CTX' (see the FAIL lines and their fixes above). Nothing was changed. SKIP_PREFLIGHT=1 skips the checks."; fi
# SET_DEFAULT_STORAGECLASS (opt-in): a read-only check now, when the cluster exists; the change is made in step 1.
if [ -n "${SET_DEFAULT_STORAGECLASS:-}" ] && [ "$CLUSTER_UP" = 1 ]; then KUBECTL=$K KUBE_CONTEXT=$CTX bash hack/default-storageclass.sh --check "$SET_DEFAULT_STORAGECLASS" || die "SET_DEFAULT_STORAGECLASS=$SET_DEFAULT_STORAGECLASS was refused (see above). Nothing was changed."; fi
secret_exists(){ [ "$CLUSTER_UP" = 1 ] && $K --context="$CTX" get secret -n "$1" "$2" >/dev/null 2>&1; }   # named context: this runs before the switch below

# The quick start (ADR 0014): PROFILE=quickstart ./install.sh, or ./install.sh --quickstart. VALUES_FILE still works and comes after the profile.
for arg in "$@"; do case "$arg" in --quickstart) PROFILE=quickstart;; --minimal) PROFILE=minimal;; *) die "unknown argument: $arg (use --quickstart, --minimal, or the environment variables in the README)";; esac; done
PROFILE=${PROFILE:-}
QS=0; QS_MODEL=""; QS_TMP=$(mktemp -d); BUILD_PID=""; trap '[ -z "$BUILD_PID" ] || kill "$BUILD_PID" 2>/dev/null; rm -rf "$QS_TMP"' EXIT
VALS=()
case "$PROFILE" in
  "") ;;
  quickstart) QS=1; VALS+=(-f components/quickstart/values.yaml) ;;
  minimal) QS=1; VALS+=(-f components/quickstart/values.yaml -f components/quickstart/minimal-values.yaml) ;;   # issue #29: no console, no observability
  *) die "unknown PROFILE '$PROFILE' (known: quickstart, minimal)" ;;
esac
# QUICKSTART_BYO=1 adds the sample container agent (examples/agents/echo-a2a, ADR 0015): the runtime is switched on, one registry prefix is allowed.
QS_BYO=0
if [ "${QUICKSTART_BYO:-0}" = 1 ]; then
  [ "$QS" = 1 ] || die "QUICKSTART_BYO=1 needs PROFILE=quickstart or PROFILE=minimal"
  QS_BYO=1
  if [ "$REMOTE" = 0 ]; then VALS+=(-f components/quickstart/byo-values.yaml)
  elif [ -n "${IMAGE_REGISTRY:-}" ]; then
    # remote (ADR 0022): the sample is pushed to IMAGE_REGISTRY/openagentix-examples/, and only that prefix is allowed (not the platform images
    # under IMAGE_REGISTRY/openagentix/). The pull policy stays the chart default (Always): IfNotPresent in byo-values.yaml is for kind only.
    yq 'del(.controlPlane.containerAgents.imagePullPolicy)' components/quickstart/byo-values.yaml > "$QS_TMP/byo-values.json"
    VALS+=(-f "$QS_TMP/byo-values.json")   # the prefix is set below, once every values file is known
  fi   # remote without IMAGE_REGISTRY: refused below, with the list of images it would build
fi
# ADR 0024, decision 1: the quick start keeps one gate and one console (one small node). On an EXISTING remote cluster it runs two of each when at least two nodes
# are Ready and schedulable, so a drain is never blocked by our default. The file comes before VALUES_FILE, so an operator's own count wins. Read-only.
if [ "$REMOTE" = 1 ] && [ "$PROFILE" = quickstart ] && [ "$CLUSTER_UP" = 1 ]; then
  QS_NODES=$($K --context="$CTX" get nodes -o json 2>/dev/null | jq -r '[.items[]?|select(.spec.unschedulable!=true)
    | select(any(.status.conditions[]?; .type=="Ready" and .status=="True"))
    | select(all(.spec.taints[]?; .effect!="NoSchedule" and .effect!="NoExecute"))]|length' 2>/dev/null || true)
  QS_REPLICAS=1; [ "${QS_NODES:-0}" -ge 2 ] 2>/dev/null && QS_REPLICAS=2
  printf 'governance:\n  a2a:\n    replicas: %s\nconsole:\n  replicas: %s\n' "$QS_REPLICAS" "$QS_REPLICAS" > "$QS_TMP/replicas-values.yaml"
  VALS+=(-f "$QS_TMP/replicas-values.yaml")
  echo "quick start on a remote cluster: ${QS_NODES:-0} Ready schedulable node(s), so $QS_REPLICAS replica(s) of the A2A gate and of the console (set governance.a2a.replicas and console.replicas in VALUES_FILE to change)"
fi
for f in ${VALUES_FILE:-}; do VALS+=(-f "$f"); done
if [ "$QS_BYO" = 1 ] && [ "$REMOTE" = 1 ] && [ -n "${IMAGE_REGISTRY:-}" ]; then
  # Helm replaces lists: the merged prefix list is the last one set (the chart default, then each values file in order). Only an empty list or
  # the quick start's own registry.local/oa/ is replaced; an operator's list must name the prefix itself.
  BYO_PREFIX=$(image_example_repo ""); BYO_LIST=$(yq -c '.controlPlane.policy.runtimes.container.images // empty' "$CHART/values.yaml")
  prev=""; for a in ${VALS[@]+"${VALS[@]}"}; do
    if [ "$prev" = -f ]; then l=$(yq -c '.controlPlane.policy.runtimes.container.images // empty' "$a" 2>/dev/null) || die "QUICKSTART_BYO=1: cannot read $a as YAML, so the install cannot tell which image prefixes it allows. Fix the file. Nothing was changed."; [ -z "$l" ] || BYO_LIST=$l; fi; prev=$a
  done
  case "${BYO_LIST:-[]}" in
    '[]'|'["registry.local/oa/"]') jq -n --arg p "$BYO_PREFIX" '{controlPlane:{policy:{runtimes:{container:{images:[$p]}}}}}' > "$QS_TMP/byo-prefix.json"; VALS+=(-f "$QS_TMP/byo-prefix.json");;
    *) jq -e --arg p "$BYO_PREFIX" 'index($p)!=null' <<<"$BYO_LIST" >/dev/null \
         || die "QUICKSTART_BYO=1: your values set runtimes.container.images; add $BYO_PREFIX to it yourself (controlPlane.policy.runtimes.container.images). Nothing was changed.";;
  esac
fi
if [ "$QS" = 1 ]; then
  . components/quickstart/model.sh
  QS_MODEL=$(qs_pick_model) || die "model configuration: see the line above"
  QS_OLLAMA_HOST=host.docker.internal
  if [ "$QS_MODEL" = ollama ] && [ "$REMOTE" = 0 ] && [ "$(uname -s)" = Linux ]; then   # no host.docker.internal on Linux: the cluster's Docker network gateway
    QS_OLLAMA_HOST=$(docker network inspect "$CLUSTER_NET" -f '{{(index .IPAM.Config 0).Gateway}}' 2>/dev/null || true); QS_OLLAMA_HOST=${QS_OLLAMA_HOST:-172.18.0.1}
  fi
  qs_model_values "$QS_MODEL" "$QS_OLLAMA_HOST" > "$QS_TMP/model-values.json"
  [ ! -s "$QS_TMP/model-values.json" ] || VALS+=(-f "$QS_TMP/model-values.json")
fi

# What is required is decided from what the chart renders, before anything is created.
render(){ helm template $RELEASE $CHART -n "$RELEASE_NS" --api-versions agentkourier.dev/v1alpha1 ${VALS[@]+"${VALS[@]}"} "$@" | yq -c 'select(.!=null)'; }
# (the planning renders accept the open API server egress of cluster-read: the addresses are found below, and the render that is applied refuses an empty list, review F6)
PLAN_EXTRA=(); EP_APISERVER_PLACEHOLDER=0
plan_render(){ render --set diagnostics.allowAnyApiServerAddress=true ${PLAN_EXTRA[@]+"${PLAN_EXTRA[@]}"}; }
RENDERED=$(plan_render 2>/dev/null) || {
  # mcp.endpoints (ADR 0026) refuses an empty controlPlane.apiServerCIDRs: this installer finds the addresses below. Plan once more with a stand-in
  # (an address of the documentation range) and render for real with the found addresses. Any other refusal of the chart fails this render too and is printed.
  PLAN_EXTRA=(--set-json 'controlPlane.apiServerCIDRs=["192.0.2.0/24"]'); EP_APISERVER_PLACEHOLDER=1
  RENDERED=$(plan_render) || die "chart does not render; run: helm template $RELEASE $CHART ${VALUES_FILE:+-f $VALUES_FILE}"
}
# STUB_SCENARIOS (ADR 0026, B): scenario files for the stub model. Each *.json file is passed with --set-file, in name order, with the dot of
# the name escaped; the chart renders the ConfigMap, the mount and the checksum that rolls the pod. Checked before anything is created.
if [ -n "${STUB_SCENARIOS:-}" ]; then
  SCEN_LIST=()
  if [ -d "$STUB_SCENARIOS" ]; then
    while IFS= read -r f; do SCEN_LIST+=("$f"); done < <(find "$STUB_SCENARIOS" -maxdepth 1 \( -type f -o -type l \) -name '*.json' | LC_ALL=C sort)
    [ ${#SCEN_LIST[@]} -gt 0 ] || die "STUB_SCENARIOS=$STUB_SCENARIOS has no *.json file. Nothing was changed."
  elif [ -f "$STUB_SCENARIOS" ]; then SCEN_LIST=("$STUB_SCENARIOS")
  else die "STUB_SCENARIOS=$STUB_SCENARIOS is not a file or a directory. Nothing was changed."
  fi
  for f in "${SCEN_LIST[@]}"; do
    [[ "$(basename "$f")" =~ ^[a-z0-9][a-z0-9-]{0,62}\.json$ ]] || die "STUB_SCENARIOS: the file name \"$(basename "$f")\" is not allowed: use lowercase letters, digits and dashes, at most 63 characters, then .json. Nothing was changed."
    case "$f" in *\\*) die "STUB_SCENARIOS: the path \"$f\" has a backslash, which Helm would read as an escape. Move the file. Nothing was changed.";; esac
    case "$f" in *,*) die "STUB_SCENARIOS: the path \"$f\" has a comma, which Helm would read as a separator. Move the file. Nothing was changed.";; esac
    [ -r "$f" ] || die "STUB_SCENARIOS: cannot read $f. Nothing was changed."
  done
  if jq -e 'select(.kind=="Deployment" and .metadata.name=="stub-model")' <<<"$RENDERED" >/dev/null; then
    for f in "${SCEN_LIST[@]}"; do n=$(basename "$f"); VALS+=(--set-file "gateway.stubModel.scenarios.files.${n//./\\.}=$f"); done
    RENDERED=$(plan_render) || die "chart does not render with STUB_SCENARIOS=$STUB_SCENARIOS (the chart's refusal is above). Nothing was changed."
    echo "NOTE: the stub model plays ${#SCEN_LIST[@]} scenario file(s) from $STUB_SCENARIOS. Runs with them are scripted by the stub, not the behaviour of a model: say so in any demo, diary entry or report."
  else
    echo "STUB_SCENARIOS is set, but the stub model is off in this install: no scenario file is passed."
  fi
fi
. components/quickstart/preflight.sh
problems=()
while IFS= read -r p; do [ -z "$p" ] || problems+=("$p"); done < <(preflight_secret_problems "$RENDERED" secret_exists; preflight_skill_problems "$RENDERED" "${SKIP_SKILL:-0}")
if [ ${#problems[@]} -gt 0 ]; then
  printf '\nERROR: cannot start, required configuration is missing:\n' >&2
  for p in "${problems[@]}"; do printf '  - %s\n' "$p" >&2; done
  printf 'Nothing was changed.\n' >&2; exit 1
fi
# PodDisruptionBudgets (ADR 0024): a budget that this release does not own and that selects one of our pods would make that pod impossible to
# evict. Read-only, on every cluster type, not skipped by the remote preflight switch; it is not run when availability.podDisruptionBudgets.enabled is false.
# The cluster may not exist yet (a fresh kind or k3d install): then there is nothing to find.
if [ "$CLUSTER_UP" = 1 ]; then
  printf '%s\n' "$RENDERED" | KUBECTL=$K KUBE_CONTEXT=$CTX RELEASE=$RELEASE bash hack/pdb-check.sh || exit 1
fi
# Helm replaces the user-supplied values of the release on every run (issue #212). When the release holds a key path or a named list entry that this run's
# values (VALS: the -f files and the --set-file scenarios) lack, a run with a shorter VALUES_FILE list would remove whole features and agents without a word.
# Read only; it stops here, before anything is changed, unless ALLOW_VALUE_REMOVAL=1. A first install (no release) and an unchanged list pass silently.
# Tool server accounts (ADR 0031): with mcp.virtual.ownServiceAccounts off, say which header credentials every tool server can read; and refuse to turn it from
# true to false on a live release (a values file left out of the list would give the reach back) unless ALLOW_TOOL_SECRET_READ=1. This comes before the check of
# the release values below, so that the refusal names this switch; with ALLOW_TOOL_SECRET_READ=1 that check does not report this one key as lost (one override
# for the one decision). hack/tool-accounts-check.sh, tested without a cluster. Read only; before anything is changed.
# shellcheck source=hack/tool-accounts-check.sh
. hack/tool-accounts-check.sh
ta_warn_off <<<"$RENDERED"
# shellcheck disable=SC2086   # $K is a command, as everywhere in this script
if [ "$CLUSTER_UP" = 1 ]; then ta_refuse_off $K <<<"$RENDERED" || exit 1; fi
# The MCP servers in a namespace of their own (ADR 0031 Amendment 1): a warning while it is off, and the refusal to turn it off on a live release. The live release is
# read with helm, and a read that fails stops the run. hack/servers-namespace-check.sh, tested without a cluster.
# shellcheck source=hack/servers-namespace-check.sh
. hack/servers-namespace-check.sh
SN_NS=$(sn_ns <<<"$RENDERED")
sn_warn_off <<<"$RENDERED"
sn_note_noservers <<<"$RENDERED"
sn_warn_nonetpol <<<"$RENDERED"
if [ "$CLUSTER_UP" = 1 ]; then sn_refuse_off helm "$RELEASE" "$RELEASE_NS" "$CTX" "$SN_NS" || exit 1; fi
RVD_IGNORE=()
if [ "${ALLOW_TOOL_SECRET_READ:-0}" = 1 ] || [ "${ALLOW_SERVERS_IN_TOOLS_NAMESPACE:-0}" = 1 ]; then
  {
    grep -vE '^[[:space:]]*(#|$)' hack/release-values-ignore.txt
    [ "${ALLOW_TOOL_SECRET_READ:-0}" != 1 ] || echo mcp.virtual.ownServiceAccounts
    [ "${ALLOW_SERVERS_IN_TOOLS_NAMESPACE:-0}" != 1 ] || echo mcp.serversNamespace
  } > "$QS_TMP/release-values-ignore.txt"
  RVD_IGNORE=(--ignore-file "$QS_TMP/release-values-ignore.txt")
fi
if [ "$CLUSTER_UP" = 1 ]; then
  bash hack/release-values-diff.sh --enforce --release "$RELEASE" --namespace "$RELEASE_NS" --kube-context "$CTX" ${RVD_IGNORE[@]+"${RVD_IGNORE[@]}"} ${VALS[@]+"${VALS[@]}"} || exit 1
fi
# Knowledge base isolation (ADR 0030). The mode of this run is read from what the chart renders (the ConfigMap kb-access exists only with a mode). A live release
# that enforces is not turned off by a run that lacks the values file (Helm replaces the release values on every run) unless ALLOW_KB_ACCESS_OFF=1.
# shellcheck source=hack/kb-callers.sh
. hack/kb-callers.sh
KB_ACCESS_JSON=$(jq -rs '[.[]|select(.kind=="ConfigMap" and .metadata.name=="kb-access")|.data["access.json"]]|first // ""' <<<"$RENDERED")
KB_ACCESS_MODE=""; [ -z "$KB_ACCESS_JSON" ] || KB_ACCESS_MODE=$(jq -r '.mode' <<<"$KB_ACCESS_JSON")
KB_PLAN_NS=$(jq -rs '[.[]|select(.kind=="Deployment" and .metadata.name=="kb")|.metadata.namespace]|first // ""' <<<"$RENDERED")
if [ "$KB_ACCESS_MODE" != enforce ] && [ "$CLUSTER_UP" = 1 ]; then
  # The live mode is read where the live release keeps the knowledge base (helm get values), not where this run would put it. A run that turns the knowledge base off, or
  # moves it, is compared too. Only "no release" and "no ConfigMap" mean no mode; any other failure stops the run (hack/kb-callers.sh kb_live_mode).
  KB_LIVE_MODE=$(kb_live_mode helm "$RELEASE" "$RELEASE_NS" "$CTX" "$K") || die "cannot tell whether the live release enforces the isolation of the knowledge base (see above). Nothing was changed."
  kb_access_guard "$KB_LIVE_MODE" "$KB_ACCESS_MODE" "${ALLOW_KB_ACCESS_OFF:-}" || exit 1
fi
# With the mode empty and profiles on two or more tool groups that list the knowledge tools, nothing isolates them from each other's collections: a warning, not a
# refusal (ADR 0030 section 6). The groups are read from what the chart renders: a vMCP whose policy lists a tool of the knowledge entry (named knowledge, or
# knowledge-<group> on a group of its own). The chart's NOTES.txt prints the same sentence for installs with Helm alone.
if [ -z "$KB_ACCESS_MODE" ] && [ -n "$KB_PLAN_NS" ]; then
  KB_LISTING=$(jq -rs '[.[]|select(.kind=="VirtualMCPServer")|select([.spec|..|strings|select(test("Tool::\"knowledge[-a-z0-9]*_kb_"))]|length>0)|.spec.groupRef.name]|unique|join(", ")' <<<"$RENDERED")
  if [ "$(tr ',' '\n' <<<"$KB_LISTING" | grep -c '[a-z]')" -ge 2 ]; then
    echo "WARNING: no isolation in the knowledge base. knowledge.access.mode is empty, so every tool group reads every collection, and profiles on the tool groups ($KB_LISTING) list the knowledge tools. Set knowledge.access.mode to \"report\" and then \"enforce\", and list the collections of each group (knowledge.access.sharedGroupCollections, mcp.profiles[].knowledgeCollections). See docs/decisions/0030-knowledge-base-isolation-and-graph-schema.md."
  fi
fi
if jq -e 'select(.kind=="Deployment" and .metadata.name=="telegram-bridge")' <<<"$RENDERED" >/dev/null && [ -z "${TELEGRAM_ALLOWED_CHAT_IDS:-}" ]; then
  echo "WARN: TELEGRAM_ALLOWED_CHAT_IDS not set. The bridge refuses to start without an allowlist (unless the Secret already has one, or you set bridge.allowlist.enabled=false in your values, which opens the bot to anyone)."
fi

# --- 0b. images: the builds start now and run while the cluster and the prerequisites are installed (finish_builds, below, waits) ---
# (the Deployments that decide which images are needed, from what the chart renders)
BRIDGE_IMAGE=$(jq -r 'select(.kind=="Deployment" and .metadata.name=="telegram-bridge")|.spec.template.spec.containers[0].image' <<<"$RENDERED")
KB_DEP=$(jq -c 'select(.kind=="Deployment" and .metadata.name=="kb")' <<<"$RENDERED")   # empty when knowledge.enabled=false
NOTIFY_DEP=$(jq -c 'select(.kind=="Deployment" and .metadata.name=="notify")' <<<"$RENDERED")   # empty when notify.enabled=false
A2A_GATE_DEP=$(jq -c 'select(.kind=="Deployment" and .metadata.name=="a2a-gate")' <<<"$RENDERED")   # empty when governance.a2a.enabled=false
CP_DEP=$(jq -c 'select(.kind=="Deployment" and .metadata.name=="openagentix-control-plane")' <<<"$RENDERED")   # empty when controlPlane.enabled=false
CN_DEP=$(jq -c 'select(.kind=="Deployment" and .metadata.name=="openagentix-console")' <<<"$RENDERED")   # empty when console.enabled=false
DIAG_DEP=$(jq -c 'select(.kind=="Deployment" and .metadata.name=="cluster-read")' <<<"$RENDERED")   # empty unless diagnostics.enabled and diagnostics.cluster.enabled (ADR 0025)

# --- 5. images ----------------------------------------------------------------------------------------------
SET=()
# Images are queued here and built in parallel by run_builds (BUILD_JOBS at a time, default 3; 1 = one after the other).
BUILD_Q=()
queue_build(){ [ "$RELEASE_MODE" = 0 ] || [ -z "${4:-}" ] || return 0; BUILD_Q+=("$1|$2|${3:-}|${4:-}"); }   # image | context | optional Dockerfile | chart value path (remote: gets .image.digest)
# tag_image <image var> <chart value path> <source dir>...: retag the image with dev-<hash of its source> and hand the tag to the chart.
# kind load and k3d image import keep an existing tag on the node, so a fixed ":dev" would leave the OLD image running after a source change (hack/image-tag.sh).
# shellcheck source=hack/image-tag.sh
. hack/image-tag.sh
# shellcheck source=hack/key-entry.sh
. hack/key-entry.sh
# remote (ADR 0022): the repository becomes IMAGE_REGISTRY/openagentix/<name>, <name> the last part of the first source dir (hack/ci/dockerfiles.sh),
# and the tag dev-<hash>-<arch>, so two installs for different platforms never share a tag.
tag_image(){
  local v=$1 path=$2 t r; shift 2
  if [ "$RELEASE_MODE" = 1 ]; then   # RELEASE_VERSION: the signed release image, pulled by the nodes (nothing is built: queue_build skips it)
    r=$(release_repo "$(basename "$1")"); t=$(release_tag)
    SET+=(--set-string "$path.image.repository=$r" --set-string "$path.image.tag=$t"); printf -v "$v" '%s:%s' "$r" "$t"; return 0
  fi
  t=$(src_tag "$@"); r=${!v%:*}
  if [ "$REMOTE" = 1 ] && [ -n "${IMAGE_REGISTRY:-}" ]; then r=$(image_repo "$(basename "$1")"); t=$(image_remote_tag "$t"); SET+=(--set-string "$path.image.repository=$r"); fi
  printf -v "$v" '%s:%s' "$r" "$t"; SET+=(--set-string "$path.image.tag=$t")
}
# The builds do not need the cluster, so start_builds runs them in the background right away (BUILD_JOBS at a time) while the cluster and the
# prerequisites are installed (issue #29: the builds were about 100 s of a serial install). finish_builds waits for them and loads the images.
BUILD_PID=""; BUILD_STATUS="$QS_TMP/build.status"; BUILT_PATHS=()
start_builds(){
  [ ${#BUILD_Q[@]} -gt 0 ] || return 0
  local jobs=${BUILD_JOBS:-3}
  log "building ${#BUILD_Q[@]} image(s), $jobs at a time, in the background"
  (
    local spec img ctx df path running=0 pids=() p fail=0 i=0   # no `wait -n`: macOS ships bash 3.2
    for spec in "${BUILD_Q[@]}"; do
      IFS='|' read -r img ctx df path <<<"$spec"; i=$((i+1))
      ( image_build "$img" "$ctx" "$df" "$QS_TMP/build-$i.json" ) &   # hack/images.sh: docker build, or buildx --push on remote
      pids+=($!); running=$((running+1))
      if [ "$running" -ge "$jobs" ]; then for p in "${pids[@]}"; do wait "$p" || fail=1; done; pids=(); running=0; fi
    done
    for p in ${pids[@]+"${pids[@]}"}; do wait "$p" || fail=1; done
    echo "$fail" > "$BUILD_STATUS"
  ) &
  BUILD_PID=$!
}
finish_builds(){
  [ ${#BUILD_Q[@]} -gt 0 ] || return 0
  local spec img ctx df path imgs=() fail=0 i=0 d
  log "images: waiting for the background builds"
  wait "$BUILD_PID" || fail=1
  BUILD_PID=""
  [ "$(cat "$BUILD_STATUS" 2>/dev/null || echo 1)" = 0 ] || fail=1
  for spec in "${BUILD_Q[@]}"; do imgs+=("${spec%%|*}"); done
  if [ "$REMOTE" = 1 ]; then
    [ "$fail" = 0 ] || die "an image build, push or check for $IMAGE_REGISTRY failed (see the ERROR lines above; BUILD_JOBS=1 builds one at a time; is docker logged in to the registry?). The chart was not applied."
    # the pushed digest of each image goes to the chart, so the nodes pull exactly what was built (ADR 0022)
    for spec in "${BUILD_Q[@]}"; do
      IFS='|' read -r img ctx df path <<<"$spec"; i=$((i+1))
      d=$(image_digest "$QS_TMP/build-$i.json") || die "no digest for $img after the push (see the line above). The chart was not applied."
      echo "pushed ${img%:*}@$d ($img)"
      if [ -n "$path" ]; then SET+=(--set-string "$path.image.digest=$d"); BUILT_PATHS+=("$path"); else BYO_REF="${img%:*}@$d"; fi
    done
    return 0
  fi
  for img in "${imgs[@]}"; do docker image inspect "$img" >/dev/null 2>&1 || fail=1; done
  [ "$fail" = 0 ] || die "an image build failed: re-run with BUILD_JOBS=1 to see which one"
  cluster_load_images "${imgs[@]}"
}
if [ "${SKIP_BRIDGE_IMAGE:-0}" != 1 ] && [[ "$BRIDGE_IMAGE" == openagentix/telegram-bridge:* ]]; then
  tag_image BRIDGE_IMAGE bridge bridges/telegram
  log "bridge image $BRIDGE_IMAGE"
  queue_build "$BRIDGE_IMAGE" bridges/telegram "" bridge
fi
# Schedules: the CronJobs run tools/a2a-call. The image is built only when the chart renders a CronJob for it (empty `schedules` = no
# build, no namespace, no pods), then keyed on the source hash like the bridge and the kb.
A2A_CALL_IMAGE=$(jq -r 'select(.kind=="CronJob")|.spec.jobTemplate.spec.template.spec.containers[0].image' <<<"$RENDERED" | sort -u | head -1)
if [ "${SKIP_A2A_CALL_IMAGE:-0}" != 1 ] && [[ "$A2A_CALL_IMAGE" == openagentix/a2a-call:* ]]; then
  tag_image A2A_CALL_IMAGE scheduling tools/a2a-call
  log "a2a-call image $A2A_CALL_IMAGE (schedules)"
  queue_build "$A2A_CALL_IMAGE" tools/a2a-call "" scheduling
fi
KB_IMAGE=$(jq -r '.spec.template.spec.containers[0].image' <<<"${KB_DEP:-null}" 2>/dev/null || true)
if [ "${SKIP_KB_IMAGE:-0}" != 1 ] && [[ "$KB_IMAGE" == openagentix/kb:* ]]; then
  tag_image KB_IMAGE knowledge.kb services/kb
  log "kb image $KB_IMAGE"
  queue_build "$KB_IMAGE" services/kb "" knowledge.kb
fi
NOTIFY_IMAGE=$(jq -r '.spec.template.spec.containers[0].image' <<<"${NOTIFY_DEP:-null}" 2>/dev/null || true)
if [ "${SKIP_NOTIFY_IMAGE:-0}" != 1 ] && [[ "$NOTIFY_IMAGE" == openagentix/notify:* ]]; then
  tag_image NOTIFY_IMAGE notify services/notify
  log "notify image $NOTIFY_IMAGE"
  queue_build "$NOTIFY_IMAGE" services/notify "" notify
fi
A2A_GATE_IMAGE=$(jq -r '.spec.template.spec.containers[0].image' <<<"${A2A_GATE_DEP:-null}" 2>/dev/null || true)
if [ "${SKIP_A2A_GATE_IMAGE:-0}" != 1 ] && [[ "$A2A_GATE_IMAGE" == openagentix/a2a-gate:* ]]; then
  tag_image A2A_GATE_IMAGE governance.a2a services/a2a-gate
  log "a2a-gate image $A2A_GATE_IMAGE"
  queue_build "$A2A_GATE_IMAGE" services/a2a-gate "" governance.a2a
fi
STUB_IMAGE=$(jq -r 'select(.kind=="Deployment" and .metadata.name=="stub-model")|.spec.template.spec.containers[0].image' <<<"$RENDERED")   # empty when gateway.stubModel.enabled=false
if [ "${SKIP_STUB_MODEL_IMAGE:-0}" != 1 ] && [[ "$STUB_IMAGE" == openagentix/stub-model:* ]]; then
  tag_image STUB_IMAGE gateway.stubModel services/stub-model
  log "stub-model image $STUB_IMAGE"
  queue_build "$STUB_IMAGE" services/stub-model "" gateway.stubModel
fi
CP_IMAGE=$(jq -r '.spec.template.spec.containers[0].image' <<<"${CP_DEP:-null}" 2>/dev/null || true)
if [ "${SKIP_CONTROL_PLANE_IMAGE:-0}" != 1 ] && [[ "$CP_IMAGE" == openagentix/control-plane:* ]]; then
  tag_image CP_IMAGE controlPlane services/control-plane
  log "control-plane image $CP_IMAGE"
  queue_build "$CP_IMAGE" services/control-plane "" controlPlane
fi
CN_IMAGE=$(jq -r '.spec.template.spec.containers[0].image' <<<"${CN_DEP:-null}" 2>/dev/null || true)
if [ "${SKIP_CONSOLE_IMAGE:-0}" != 1 ] && [[ "$CN_IMAGE" == openagentix/console:* ]]; then
  tag_image CN_IMAGE console services/console console
  log "console image $CN_IMAGE (build context: the repository root; it builds the web app inside Docker)"
  queue_build "$CN_IMAGE" . services/console/Dockerfile console
fi
DIAG_IMAGE=$(jq -r '.spec.template.spec.containers[0].image' <<<"${DIAG_DEP:-null}" 2>/dev/null || true)
if [ "${SKIP_DIAGNOSTICS_IMAGE:-0}" != 1 ] && [[ "$DIAG_IMAGE" == openagentix/diagnostics:* ]]; then
  tag_image DIAG_IMAGE diagnostics services/diagnostics
  log "diagnostics image $DIAG_IMAGE"
  queue_build "$DIAG_IMAGE" services/diagnostics "" diagnostics
fi
if [ "$QS_BYO" = 1 ]; then
  BYO_REPO=registry.local/oa/echo-a2a; BYO_REF=""
  [ "$REMOTE" = 0 ] || [ -z "${IMAGE_REGISTRY:-}" ] || BYO_REPO=$(image_example_repo echo-a2a)   # remote: BYO_REF comes from the push (finish_builds)
  BYO_IMAGE="$BYO_REPO:$(src_tag examples/agents/echo-a2a)"
  [ "$REMOTE" = 0 ] || [ -z "${IMAGE_REGISTRY:-}" ] || BYO_IMAGE="$BYO_REPO:$(image_remote_tag "${BYO_IMAGE##*:}")"
  queue_build "$BYO_IMAGE" examples/agents/echo-a2a
  log "sample container agent image $BYO_IMAGE"
fi
# Fail before the builds start, not after: no cluster and no permission to make one.
if [ "$REMOTE" = 1 ]; then   # remote: no step that needs the local Docker network or a node shell (issue #161)
  if [ "${SKIP_SKILL:-0}" != 1 ] && jq -e 'select(.kind=="AgentTemplate")|.spec.skills[]?|select(.source.oci|test("/skills/openagentix-canary@"))' <<<"$RENDERED" >/dev/null; then
    die "CLUSTER_TYPE=remote: the example skill is pushed to a registry container on the local Docker network, which a remote cluster cannot reach. Push it to a registry yourself, set skills.openagentix-canary.oci in a values file and SKIP_SKILL=1, or leave the skill out. Nothing was changed."
  fi
  if [ ${#BUILD_Q[@]} -gt 0 ] && [ -z "${IMAGE_REGISTRY:-}" ]; then
    rimgs=(); for spec in "${BUILD_Q[@]}"; do rimgs+=("${spec%%|*}"); done
    die "CLUSTER_TYPE=remote needs IMAGE_REGISTRY (host[:port]/path, for example europe-west4-docker.pkg.dev/<project>/<repository>) to push the images it builds: a remote cluster cannot get locally built images (ADR 0022). These would be built: ${rimgs[*]}. Or set the matching SKIP_*_IMAGE=1 and point the chart's image values at a registry the nodes can pull from. Nothing was changed."
  fi
fi
if [ "$REMOTE" = 1 ] && [ ${#BUILD_Q[@]} -gt 0 ]; then
  command -v docker >/dev/null || die "CLUSTER_TYPE=remote needs docker to build and push the images (${#BUILD_Q[@]} to build), and docker is not on PATH. Install it, or build nothing: RELEASE_VERSION=vX.Y.Z pulls the signed release images, and a values file with your own images plus the matching SKIP_*_IMAGE=1 (hack/gke/up.sh writes one) needs no docker. Nothing was changed."
fi
if [ "$REMOTE" = 1 ] && [ ${#BUILD_Q[@]} -gt 0 ]; then docker buildx version >/dev/null 2>&1 || die "CLUSTER_TYPE=remote needs docker buildx to build and push the images (docker buildx version fails). Nothing was changed."; fi
[ "$CLUSTER_UP" = 1 ] || [ "${CREATE_CLUSTER:-1}" = 1 ] || die "$CLUSTER_TYPE cluster '$CLUSTER' does not exist and CREATE_CLUSTER=0"
# An interrupted Helm step leaves its release in pending-install, pending-upgrade or pending-rollback, and every later Helm call on it fails (issue #388). Say which
# release, roll back to the last deployed revision when there is one, and stop with the exact command when there is not (hack/helm-pending.sh). Only the releases
# this installer owns, and only on a cluster that exists; a new cluster has none.
if [ "$CLUSTER_UP" = 1 ]; then
  # shellcheck source=hack/helm-pending.sh
  . hack/helm-pending.sh
  HELM_OWNED=("$RELEASE" "$RELEASE_NS")
  [ "${SKIP_PREREQS:-0}" = 1 ] || HELM_OWNED+=(kagent-crds "$KAGENT_NS" kagent "$KAGENT_NS" substrate-crds ate-system substrate ate-system substrate-podcert podcertificate-controller-system
    substrate-atelet ate-system toolhive-operator-crds toolhive-system toolhive-operator toolhive-system agentgateway-crds "$GW_NS" agentgateway "$GW_NS" agent-kourier agent-kourier)
  helm_pending_check "$CTX" "${HELM_OWNED[@]}" || die "a Helm release is still pending after an interrupted step (see above). Nothing else was changed."
fi
start_builds

# --- 1. cluster (kind, or k3s through k3d) ------------------------------------------------------------------------------------
log "cluster $CLUSTER"
if [ "$CLUSTER_UP" = 0 ]; then
  [ "${CREATE_CLUSTER:-1}" = 1 ] || die "$CLUSTER_TYPE cluster '$CLUSTER' does not exist and CREATE_CLUSTER=0"
  cluster_create "$ROOT"
fi
$K config use-context "$CTX" >/dev/null || die "kube context $CTX not found"
if [ -n "${SET_DEFAULT_STORAGECLASS:-}" ]; then KUBECTL=$K KUBE_CONTEXT=$CTX bash hack/default-storageclass.sh "$SET_DEFAULT_STORAGECLASS" || die "could not mark StorageClass $SET_DEFAULT_STORAGECLASS as the default (see above)"; fi
# gVisor pod networking (components/runtime/NOTES.md): kind and k3d set two node sysctls with docker exec; remote skips them, or uses the
# DaemonSet components/runtime/node-settings.yaml with NODE_SETTINGS=daemonset (hack/cluster.sh)
cluster_node_settings "$ROOT"

# --- 2. prerequisites: reuse the component scripts, pinned versions live in those scripts ---------------------
helm_has(){ helm status "$1" -n "$2" >/dev/null 2>&1; }
want(){ [ "${SKIP_PREREQS:-0}" != 1 ] && { [ "${FORCE_PREREQS:-0}" = 1 ] || ! "$@"; }; }
log "prerequisites"
# kagent + Substrate, agentgateway and ToolHive do not depend on each other, so by default (PREREQS_PARALLEL=1; 0 = one after the other) the
# last two are installed in the background while kagent + Substrate (the longest) is installed in the foreground. Each background job has its
# own copy of the kubeconfig (two kubectl calls that switch the context at the same time can fail on the kubeconfig lock file) and its own
# log, which is printed when the job ends. A failed job stops the install.
PQ_PIDS=(); PQ_NAMES=()
prereq_bg(){   # name, then the command: run it in the background with a private kubeconfig and log
  local name=$1; shift; local kc="$QS_TMP/kubeconfig-$name"
  $K config view --raw --minify --flatten > "$kc"
  ( KUBECONFIG="$kc" "$@" ) > "$QS_TMP/prereq-$name.log" 2>&1 &
  PQ_PIDS+=($!); PQ_NAMES+=("$name")
}
prereq_wait(){
  local n=0 name fail=0
  for pid in ${PQ_PIDS[@]+"${PQ_PIDS[@]}"}; do
    name=${PQ_NAMES[$n]}; n=$((n+1))
    if wait "$pid"; then echo "-> $name finished"; else echo "ERROR: $name failed" >&2; fail=1; fi
    cat "$QS_TMP/prereq-$name.log"
  done
  PQ_PIDS=(); PQ_NAMES=()
  [ "$fail" = 0 ] || die "a prerequisite failed (see its log above); re-run with PREREQS_PARALLEL=0 to run them one after the other"
}
PARALLEL=0; [ "${PREREQS_PARALLEL:-1}" = 1 ] && PARALLEL=1
if want bash -c "$(declare -f helm_has); helm_has agentgateway $GW_NS"; then
  if [ "$PARALLEL" = 1 ]; then
    echo "-> Gateway API CRDs + agentgateway v1.8.1 (components/model-gateway/install.sh), in the background"
    prereq_bg agentgateway env PREREQS_ONLY=1 bash components/model-gateway/install.sh
  fi
  RUN_GW=1
else echo "agentgateway: present or skipped"; RUN_GW=0; fi
if want bash -c "$(declare -f helm_has); helm_has toolhive-operator toolhive-system"; then
  if [ "$PARALLEL" = 1 ]; then
    echo "-> ToolHive 0.67.1 (components/tools/install.sh), in the background"
    prereq_bg toolhive env PREREQS_ONLY=1 bash components/tools/install.sh
  fi
  RUN_TH=1
else echo "ToolHive: present or skipped"; RUN_TH=0; fi
if want bash -c "$(declare -f helm_has); helm_has kagent $KAGENT_NS && helm_has substrate ate-system"; then
  echo "-> kagent + Agent Substrate (components/runtime/up.sh; versions in components/runtime/versions.sh)"
  SKIP_FIRST_AGENT=1 bash components/runtime/up.sh
elif [ "${SKIP_PREREQS:-0}" != 1 ]; then
  # present: nothing to do when it is at the pinned versions. Moving an existing runtime is opt-in (RUNTIME_UPGRADE=1), see the header (issue #245).
  if bash components/runtime/upgrade.sh --check; then :
  elif [ "${RUNTIME_UPGRADE:-0}" = 1 ]; then bash components/runtime/upgrade.sh
  else
    die "an existing kagent + Agent Substrate install was found (above) and it is not at the versions this release pins. This change needs a reinstall (uninstall.sh, then install.sh again). To move the existing runtime in place instead, run again with RUNTIME_UPGRADE=1: kagent 1.1 runs database migrations that cannot be rolled back, and memory snapshots of suspended sessions from the old Substrate cannot be restored. Nothing was changed. SKIP_PREREQS=1 leaves the runtime alone."
  fi
else echo "kagent + Substrate: present or skipped"; fi
if [ "$PARALLEL" = 1 ]; then
  prereq_wait
else
  if [ "$RUN_GW" = 1 ]; then
    echo "-> Gateway API CRDs + agentgateway v1.8.1 (components/model-gateway/install.sh)"
    PREREQS_ONLY=1 bash components/model-gateway/install.sh
  fi
  if [ "$RUN_TH" = 1 ]; then
    echo "-> ToolHive 0.67.1 (components/tools/install.sh)"
    PREREQS_ONLY=1 bash components/tools/install.sh
  fi
fi
$K config use-context "$CTX" >/dev/null

# --- 3. what will the chart render? (agents, namespaces, images) -------------------------------------------
# --api-versions: the Agent Kourier CRDs are installed later in this run, but the objects they define must be planned now.
AGENT_KEYS=$(jq -r 'select(.kind=="ModelConfig")|[.metadata.annotations["openagentix.io/agent"],.spec.apiKeySecret,.metadata.namespace]|@tsv' <<<"$RENDERED")
# (not the namespaces the chart renders itself as a Namespace object, such as the container agents' workload namespace: Helm must create those, or it cannot adopt them)
NAMESPACES=$(jq -rs '[.[]|select(.kind=="Namespace")|.metadata.name] as $own | [.[]|select(.metadata.namespace!=null)|.metadata.namespace]|unique|.[]|select(. as $n|($own|index($n))|not)' <<<"$RENDERED")
# Consumers other than agents that need their own gateway virtual key (the kb, for embeddings): "user<TAB>secret<TAB>ns"
# A Deployment asks for one key per annotation SET: openagentix.io/gateway-user<sfx> (the user id), gateway-key-secret<sfx> (the Secret) and,
# optionally, gateway-key-name<sfx> (the Secret key, default OPENAI_API_KEY); <sfx> is empty for the first set, "-extract" for the kb's
# extraction key. Annotation names are unique per object, so a second key on one Deployment needs a second suffix: the earlier one-pair lookup
# is the same expression with an empty suffix.
KB_KEY=$(jq -r 'select(.kind=="Deployment")|.metadata as $m|($m.annotations//{})|to_entries[]|select(.key|test("^openagentix.io/gateway-user(-.+)?$"))|select(.value!="")|(.key|ltrimstr("openagentix.io/gateway-user")) as $sfx|[.value,$m.annotations["openagentix.io/gateway-key-secret"+$sfx],$m.namespace,($m.annotations["openagentix.io/gateway-key-name"+$sfx]//"OPENAI_API_KEY")]|@tsv' <<<"$RENDERED")
[ -z "$KB_KEY" ] || AGENT_KEYS=$(printf '%s\n%s' "$AGENT_KEYS" "$KB_KEY")

# --- 3b. long-term memory needs pgvector in kagent's PostgreSQL and config.database.vectorEnabled=true ------------------
# Only when some agent opts in (Harness spec.kagent.memory). Fresh installs get both from components/runtime/up.sh; this step
# brings an existing cluster up to date with the SAME scripts (pgvector.sh is idempotent, kagent-helm.sh is the one
# helm command that always carries values/kagent.yaml). It never touches kagent data. SKIP_PREREQS=1 skips it.
if [ "${SKIP_PREREQS:-0}" != 1 ] && jq -e -s 'any(.[]; .kind=="Harness" and (.spec.kagent.memory!=null))' <<<"$RENDERED" >/dev/null; then
  log "kagent long-term memory prerequisites (pgvector)"
  bash components/runtime/pgvector.sh
  if [ "$(helm get values kagent -n $KAGENT_NS -a -o json | jq -r '.config.database.vectorEnabled // false')" = true ]; then
    echo "kagent release: config.database.vectorEnabled already true"
  else
    echo "-> enabling config.database.vectorEnabled (components/runtime/kagent-helm.sh)"
    bash components/runtime/kagent-helm.sh
  fi
fi

# --- 3c. observability: kagent controller + agent runtimes, from the chart's marker ConfigMap ----------------------------------
# Desired state is computed from the same values the chart used (one switch). The kagent release is only touched when its
# telemetry settings differ from that state, in either direction (off removes them), so a re-run changes nothing.
OBS_CM=$(jq -c 'select(.kind=="ConfigMap" and .metadata.name=="openagentix-observability")' <<<"$RENDERED")
OBS_KOURIER_FILE=""
if [ "${SKIP_PREREQS:-0}" != 1 ] && helm_has kagent $KAGENT_NS; then
  if [ -n "$OBS_CM" ]; then
    O_EP=$(jq -r '.data.otlpEndpoint' <<<"$OBS_CM"); O_PROTO=$(jq -r '.data.otlpProtocol' <<<"$OBS_CM")
    O_TRACES=$(jq -r '.data.runtimeTraces' <<<"$OBS_CM"); O_CAP=$(jq -r '.data.captureContent' <<<"$OBS_CM"); O_BAG=$(jq -r '.data.baggage' <<<"$OBS_CM")
    O_PROP=$(jq -r '.data.propagators' <<<"$OBS_CM")
    # kagent: an http/protobuf FILE endpoint carries the signal path; grpc takes host:port as is.
    if [ "$O_PROTO" = grpc ]; then O_FILE_EP="$O_EP"; else O_FILE_EP="${O_EP%/}/v1/traces"; fi
    OBS_WANT=$(jq -nc --arg ep "$O_FILE_EP" --arg proto "$O_PROTO" --argjson on "$O_TRACES" --argjson cap "$O_CAP" --argjson bag "$O_BAG" --arg prop "$O_PROP" '
      if $on then {config:{telemetry:{traces:{endpoint:$ep,protocol:$proto}},
                           runtimeDefaults:{telemetry:{traces:{endpoint:$ep,protocol:$proto},captureContent:$cap}}}}
                  + (if $bag then {controller:{env:[{name:"OTEL_PROPAGATORS",value:$prop}]}} else {} end)
      else {} end')
  else
    OBS_WANT='{}'
  fi
  OBS_NORM='{t:(.config.telemetry//{}), r:(.config.runtimeDefaults.telemetry//{}), e:([.controller.env[]?|select(.name=="OTEL_PROPAGATORS")])}'
  OBS_HAVE=$(helm get values kagent -n $KAGENT_NS -o json | jq -cS "$OBS_NORM")
  OBS_WANT_N=$(jq -cS "$OBS_NORM" <<<"$OBS_WANT")
  if [ "$OBS_HAVE" = "$OBS_WANT_N" ]; then
    echo "kagent release: telemetry settings already as wanted"
  else
    log "kagent telemetry settings (components/runtime/kagent-helm.sh)"
    OBS_T=$(mktemp -d)
    jq -c . <<<"$OBS_WANT" > "$OBS_T/telemetry.json"
    if [ "$OBS_WANT" = '{}' ]; then bash components/runtime/kagent-helm.sh; else KAGENT_EXTRA_VALUES="$OBS_T/telemetry.json" bash components/runtime/kagent-helm.sh; fi
    rm -rf "$OBS_T"
  fi
fi
if [ -n "$OBS_CM" ]; then   # Agent Kourier: OTLP env and who may scrape / be reached (merged into its release values by kourier.sh)
  OBS_T=$(mktemp -d)
  jq -n --argjson env "$(jq -c '.data.kourierEnv|fromjson' <<<"$OBS_CM")" --argjson from "$(jq -c '.data.kourierMetricsFrom|fromjson' <<<"$OBS_CM")" --argjson eg "$(jq -c '.data.kourierEgress|fromjson' <<<"$OBS_CM")" \
    '(if ($env|length)>0 then {extraEnv:$env} else {} end) + (if ($from|length)>0 then {networkPolicy:{metricsFrom:$from}} else {} end)' > "$OBS_T/kourier-obs.json"
  # extraEgress is set by kourier.sh from the chart (KOURIER_EGRESS); add the OTLP rule to that same list.
  OBS_KOURIER_EGRESS=$(jq -c '.data.kourierEgress|fromjson' <<<"$OBS_CM")
  OBS_KOURIER_FILE="$OBS_T/kourier-obs.json"
fi

for ns in $RELEASE_NS $NAMESPACES; do
  [ "$ns" != "${SN_NS:-}" ] || continue   # the servers namespace is made below, with a marker, by sn_prepare_ns
  $K get namespace "$ns" >/dev/null 2>&1 || $K create namespace "$ns" >/dev/null
done
if [ -n "$SN_NS" ]; then   # the namespace of the MCP servers (ADR 0031 Amendment 1): one this installer made (marker label), Pod Security `restricted`, nothing else in it
  sn_prepare_ns "$K" "$SN_NS" "$RELEASE" || die "the namespace $SN_NS for the MCP servers is not usable (see above). Nothing was applied."
  # shellcheck disable=SC2046   # one word per server
  sn_check_borrow "$K" "$SN_NS" $(jq -rs '[.[]|select(.kind=="MCPServer" and ((.spec.groupRef // null) == null))|.metadata.name]|.[]' <<<"$RENDERED") || die "the namespace $SN_NS holds something that the servers must not share it with (see above). Nothing was applied."
fi
if [ -n "$DIAG_DEP" ]; then   # the namespace of the diagnostics servers: Pod Security `restricted` (ADR 0025 section 1). The bearer Secret must exist before the pod, so the installer makes the namespace.
  DIAG_NS=$(jq -r '.metadata.namespace' <<<"$DIAG_DEP")
  $K label namespace "$DIAG_NS" pod-security.kubernetes.io/enforce=restricted pod-security.kubernetes.io/enforce-version=latest pod-security.kubernetes.io/audit=restricted pod-security.kubernetes.io/warn=restricted --overwrite >/dev/null
fi

# --- 4. secrets (values from env only) ------------------------------------------------------------------------
# put_secret ns name key ENVVAR: server-side apply with one field manager per key, so keys do not clobber each
# other and no last-applied annotation (which would contain the value) is written. Skipped when ENVVAR is unset.
put_secret(){
  local ns=$1 name=$2 key=$3 var=$4
  [ -n "${!var:-}" ] || return 0
  $K create secret generic "$name" -n "$ns" --from-file="$key"=<(printf '%s' "${!var}") --dry-run=client -o yaml \
    | $K apply --server-side --force-conflicts --field-manager="openagentix-$key" -f - >/dev/null
  echo "secret $ns/$name key $key applied from \$$var"
}
log "secrets"
put_secret $GW_NS anthropic-api-key Authorization ANTHROPIC_API_KEY    # key name must be 'Authorization'
put_secret $GW_NS gemini-api-key Authorization GOOGLE_API_KEY
put_secret $GW_NS openai-api-key Authorization OPENAI_API_KEY
put_secret $GW_NS quickstart-model-key Authorization MODEL_API_KEY
put_secret $BRIDGE_NS $BRIDGE_SECRET TELEGRAM_BOT_TOKEN TELEGRAM_BOT_TOKEN
put_secret $BRIDGE_NS $BRIDGE_SECRET TELEGRAM_ALLOWED_CHAT_IDS TELEGRAM_ALLOWED_CHAT_IDS

mk_random_secret(){  # ns name key [bytes]: created only if absent, value from openssl (hex, 2 digits per byte), never printed, never traced. A missing or odd value is refused
  local val="" rc=0 xt=0 n="${4:-24}"
  case $- in *x*) xt=1; set +x ;; esac   # the value must not reach a `bash -x` trace
  if $K get secret -n "$1" "$2" >/dev/null 2>&1; then
    echo "secret $1/$2: kept"
  else
    val=$(openssl rand -hex "$n") || val=""
    if [[ ! "$val" =~ ^[0-9a-f]+$ ]] || [ "${#val}" -ne $((2 * n)) ]; then
      echo "ERROR: openssl gave no usable value for the secret $1/$2" >&2; rc=1
    elif $K create secret generic "$2" -n "$1" --from-file="$3"=<(printf '%s' "$val") >/dev/null; then
      echo "secret $1/$2 key $3: generated"
    else
      rc=1
    fi
  fi
  val=""
  [ "$xt" = 0 ] || set -x
  return $rc
}

# Knowledge base Secrets: each is created only if absent (so re-runs never rotate a password or token), values come
# from openssl and are never printed. kb-database is built from the kb-postgres password.
if [ -n "$KB_DEP" ]; then
  KB_NS=$(jq -r '.metadata.namespace' <<<"$KB_DEP")
  kb_secret_ref(){ jq -r --arg v "$1" '.spec.template.spec.containers[0].env[]|select(.name==$v)|.valueFrom.secretKeyRef|[.name,.key]|@tsv' <<<"$KB_DEP"; }
  IFS=$'\t' read -r ADM_S ADM_K <<<"$(kb_secret_ref KB_ADMIN_TOKEN)"
  IFS=$'\t' read -r DB_S DB_K <<<"$(kb_secret_ref KB_DATABASE_URL)"
  mk_random_secret "$KB_NS" "$ADM_S" "$ADM_K"
  PG_SS=$(jq -c 'select(.kind=="StatefulSet" and .metadata.name=="kb-postgres")' <<<"$RENDERED")
  if [ -n "$PG_SS" ]; then
    PG_S=$(jq -r '.spec.template.spec.containers[0].env[]|select(.name=="POSTGRES_PASSWORD")|.valueFrom.secretKeyRef.name' <<<"$PG_SS")
    PG_K=$(jq -r '.spec.template.spec.containers[0].env[]|select(.name=="POSTGRES_PASSWORD")|.valueFrom.secretKeyRef.key' <<<"$PG_SS")
    PG_U=$(jq -r '.spec.template.spec.containers[0].env[]|select(.name=="POSTGRES_USER")|.value' <<<"$PG_SS")
    PG_D=$(jq -r '.spec.template.spec.containers[0].env[]|select(.name=="POSTGRES_DB")|.value' <<<"$PG_SS")
    mk_random_secret "$KB_NS" "$PG_S" "$PG_K"
    if $K get secret -n "$KB_NS" "$DB_S" >/dev/null 2>&1; then echo "secret $KB_NS/$DB_S: kept"; else
      PGPW=$($K get secret -n "$KB_NS" "$PG_S" -o jsonpath="{.data.$PG_K}" | base64 -d)
      $K create secret generic "$DB_S" -n "$KB_NS" --from-file="$DB_K"=<(printf 'postgres://%s:%s@kb-postgres.%s.svc.cluster.local:5432/%s?sslmode=disable' "$PG_U" "$PGPW" "$KB_NS" "$PG_D") >/dev/null
      unset PGPW; echo "secret $KB_NS/$DB_S key $DB_K: generated"
    fi
  else
    $K get secret -n "$KB_NS" "$DB_S" >/dev/null 2>&1 || echo "WARN: knowledge.postgres.enabled=false and Secret $KB_NS/$DB_S does not exist: create it with the URL of your PostgreSQL (pgvector)"
  fi
fi

# One virtual key per agent (and per other gateway consumer, the kb), so gateway logs/metrics/budgets are attributed per agent. The raw key lives only in
# Secret <ns>/<agent>-virtual-key; the gateway ConfigMap llm-api-keys holds SHA-256 hashes.
NOTIFY_NO_DEST=0
if [ -n "$NOTIFY_DEP" ]; then
  log "notify destinations"
  N_NS=$(jq -r '.metadata.namespace' <<<"$NOTIFY_DEP")
  N_DEST_S=$(jq -r '.spec.template.spec.volumes[]|select(.name=="destinations")|.secret.secretName' <<<"$NOTIFY_DEP")
  N_DEST_K=$(jq -r '.spec.template.spec.volumes[]|select(.name=="destinations")|.secret.items[0].key' <<<"$NOTIFY_DEP")
  IFS=$'\t' read -r N_TOK_S N_TOK_K <<<"$(jq -r '.spec.template.spec.containers[0].env[]|select(.name=="NOTIFY_TELEGRAM_TOKEN")|.valueFrom.secretKeyRef|[.name,.key]|@tsv' <<<"$NOTIFY_DEP")"
  # The owner's chat id is personal data: it goes only into the destinations Secret, from the environment, never to output or files.
  # Creating a way for agents to message someone is deliberate: an explicit NOTIFY_TELEGRAM_CHAT_ID, or NOTIFY_OWNER_TELEGRAM=1
  # (use the first id of TELEGRAM_ALLOWED_CHAT_IDS). Without either, nothing is created.
  N_CREATED=0
  if $K get secret -n "$N_NS" "$N_DEST_S" >/dev/null 2>&1; then
    echo "secret $N_NS/$N_DEST_S: kept"
  else
    N_CHAT=${NOTIFY_TELEGRAM_CHAT_ID:-}
    if [ -z "$N_CHAT" ] && [ "${NOTIFY_OWNER_TELEGRAM:-0}" = 1 ]; then
      N_CHAT=${TELEGRAM_ALLOWED_CHAT_IDS:-$($K get secret -n $BRIDGE_NS $BRIDGE_SECRET -o jsonpath='{.data.TELEGRAM_ALLOWED_CHAT_IDS}' 2>/dev/null | base64 -d 2>/dev/null || true)}
      N_CHAT=${N_CHAT%%,*}; N_CHAT=${N_CHAT// /}
    fi
    if [ -z "$N_CHAT" ]; then
      echo "notify: no destination configured (set NOTIFY_TELEGRAM_CHAT_ID, or NOTIFY_OWNER_TELEGRAM=1 to use the first TELEGRAM_ALLOWED_CHAT_IDS entry). The service runs and refuses every notify call."
    elif [ -z "$N_TOK_S" ]; then
      echo "WARN: notify has no NOTIFY_TELEGRAM_TOKEN env var in these values (notify.tokens): not creating the owner-telegram destination"
    else
      [[ "$N_CHAT" =~ ^-?[0-9]+$ ]] || die "the notify chat id must be a number (NOTIFY_TELEGRAM_CHAT_ID)"
      $K create secret generic "$N_DEST_S" -n "$N_NS" --from-file="$N_DEST_K"=<(printf 'destinations:\n  - name: owner-telegram\n    description: "The platform owner'"'"'s Telegram chat"\n    platform: telegram\n    chatId: "%s"\n    tokenEnv: NOTIFY_TELEGRAM_TOKEN\n' "$N_CHAT") >/dev/null \
        && { echo "secret $N_NS/$N_DEST_S key $N_DEST_K: created with destination owner-telegram"; N_CREATED=1; }
    fi
    unset N_CHAT
  fi
  # The bot token is copied (a Secret cannot be mounted across namespaces) when this run created the destination, or when an
  # existing destinations file has owner-telegram and the copy is missing. Never printed.
  N_DEST_YAML=$($K get secret -n "$N_NS" "$N_DEST_S" -o json 2>/dev/null | jq -r --arg k "$N_DEST_K" '.data[$k]//""' | base64 -d 2>/dev/null || true)
  if [ -n "$N_TOK_S" ] && ! $K get secret -n "$N_NS" "$N_TOK_S" >/dev/null 2>&1 \
     && { [ "$N_CREATED" = 1 ] || yq -e '.destinations[]|select(.name=="owner-telegram")' >/dev/null 2>&1 <<<"$N_DEST_YAML"; }; then
    N_TOKEN=$($K get secret -n $BRIDGE_NS $BRIDGE_SECRET -o jsonpath='{.data.TELEGRAM_BOT_TOKEN}' | base64 -d)
    $K create secret generic "$N_TOK_S" -n "$N_NS" --from-file="$N_TOK_K"=<(printf '%s' "$N_TOKEN") >/dev/null && echo "secret $N_NS/$N_TOK_S key $N_TOK_K: copied from $BRIDGE_NS/$BRIDGE_SECRET"
    unset N_TOKEN
  fi
  [ "$(yq '.destinations|length' <<<"${N_DEST_YAML:-}" 2>/dev/null || echo 0)" -gt 0 ] 2>/dev/null || NOTIFY_NO_DEST=1
  unset N_DEST_YAML
fi

CM_ARGS=()
while IFS=$'\t' read -r agent secret ns vkey; do
  [ -n "$agent" ] || continue
  vkey=${vkey:-OPENAI_API_KEY}
  $K get secret -n "$ns" "$secret" >/dev/null 2>&1 || \
    $K create secret generic "$secret" -n "$ns" --from-file="$vkey"=<(printf 'vk-%s' "$(openssl rand -hex 16)") >/dev/null
  h=$($K get secret -n "$ns" "$secret" -o jsonpath="{.data.${vkey//./\\.}}" | base64 -d | shasum -a 256 | awk '{print "sha256:"$1}')
  # ADR 0029: the budget class of a chart agent is the annotation openagentix.io/budget-class of its ModelConfig (the chart checked it); none: no member.
  bclass=$(jq -r --arg a "$agent" 'select(.kind=="ModelConfig" and .metadata.annotations["openagentix.io/agent"]==$a)|.metadata.annotations["openagentix.io/budget-class"]//empty' <<<"$RENDERED")
  entry=$(key_entry "$agent" "$h" "$bclass") || die "no key entry for agent '$agent'"
  CM_ARGS+=(--from-literal="$agent=$entry")
  echo "virtual key for agent '$agent': Secret $ns/$secret${bclass:+ (budget class $bclass)}"
done <<<"$AGENT_KEYS"
if [ ${#CM_ARGS[@]} -gt 0 ]; then
  $K create configmap llm-api-keys -n $GW_NS "${CM_ARGS[@]}" --dry-run=client -o yaml \
    | $K label --local -f - agentgateway.dev/apikey=true -o yaml | $K apply -f - >/dev/null
  echo "ConfigMap $GW_NS/llm-api-keys: ${#CM_ARGS[@]} hashed key(s)"
fi

# --- 4b. trust anchor for the vMCP's OIDC validation -------------------------------------------------------------
# The vMCP verifies Substrate actor JWTs against https://idp.ate-system.svc, whose TLS certificate is signed by
# Substrate's service-dns CA. Copy that CA (public certificate, not a key) into the ConfigMap the chart references.
CA_REF=$(jq -r 'select(.kind=="MCPOIDCConfig")|.spec.inline.caBundleRef.configMapRef|[.name,.key]|@tsv' <<<"$RENDERED" | head -1)
if [ -n "$CA_REF" ]; then
  log "IdP CA bundle for the vMCP"
  IFS=$'\t' read -r CA_CM CA_KEY <<<"$CA_REF"
  CA_NS=$(jq -r 'select(.kind=="MCPOIDCConfig")|.metadata.namespace' <<<"$RENDERED" | head -1)
  CTB=${IDP_CTB:-servicedns.podcert.ate.dev:identity:primary-bundle}
  CA_PEM=$($K get clustertrustbundle "$CTB" -o jsonpath='{.spec.trustBundle}' 2>/dev/null) || CA_PEM=""
  [ -n "$CA_PEM" ] || die "ClusterTrustBundle $CTB not found or empty (is Substrate installed?). Set mcp.virtual.incomingAuth.type=anonymous to skip OIDC."
  $K create configmap "$CA_CM" -n "$CA_NS" --from-file="$CA_KEY"=<(printf '%s\n' "$CA_PEM") --dry-run=client -o yaml | $K apply -f - >/dev/null
  echo "ConfigMap $CA_NS/$CA_CM key $CA_KEY from ClusterTrustBundle $CTB"
fi

# --- 4c. channels and triggers (Agent Kourier), only when the chart renders the marker (channels.kourier.enabled) ------------
CH_CM=$(jq -c 'select(.kind=="ConfigMap" and .metadata.name=="openagentix-channels")' <<<"$RENDERED")
if [ -n "$CH_CM" ]; then
  log "channels and triggers (Agent Kourier)"
  CH_NS=$(jq -r '.data.namespace' <<<"$CH_CM"); CH_BROKER_NS=$(jq -r '.data.brokerNamespace' <<<"$CH_CM")
  # Webhook connections: the Secret key follows the verify scheme (hmac-sha256: webhookSecret, token: token). Slack Secrets hold the
  # operator's own tokens: only checked, never created here.
  while IFS=$'\t' read -r cplat csec cscheme; do
    [ -n "$csec" ] || continue
    if [ "$cplat" = webhook ]; then
      case "$cscheme" in token) ckey=token;; *) ckey=webhookSecret;; esac
      mk_random_secret "$CH_NS" "$csec" "$ckey" 32
    else
      $K get secret -n "$CH_NS" "$csec" >/dev/null 2>&1 || echo "WARN: Secret $CH_NS/$csec for the $cplat connection does not exist: create it first (README \"Channels and triggers\", keys botToken and appToken)"
    fi
  done < <(jq -r 'select(.kind=="ChatConnection")|[.spec.platform,.spec.credentialsSecretRef.name,(.spec.webhook.verify.scheme//"")]|@tsv' <<<"$RENDERED")
  KOURIER_EGRESS_ALL=$(jq -c --argjson more "${OBS_KOURIER_EGRESS:-[]}" '.data.brokerEgress|fromjson + $more' <<<"$CH_CM")
  KOURIER_TEAM_NS="$CH_NS" KOURIER_NS="$CH_BROKER_NS" KOURIER_EGRESS="$KOURIER_EGRESS_ALL" KOURIER_VALUES_FILE="${KOURIER_VALUES_FILE:-}${OBS_KOURIER_FILE:+ $OBS_KOURIER_FILE}" \
    CLUSTER="$CLUSTER" KUBE_CONTEXT="$CTX" KUBECTL="$K" bash components/channels/kourier.sh install
elif helm status agent-kourier -n agent-kourier >/dev/null 2>&1; then
  echo "NOTE: Agent Kourier is installed but channels.kourier.enabled is false in these values: this run removes its connections and bindings. Pass the same VALUES_FILE as before to keep them, or ./uninstall.sh to remove Kourier."
fi

[ -z "$OBS_KOURIER_FILE" ] || rm -rf "$(dirname "$OBS_KOURIER_FILE")"

# --- 4d. A2A gate keys (only when the chart renders the gate) ---------------------------------------------------------
# One static key per Kourier binding: Secret <ns>/<name> key <key> (the chart's tokenSecretRef) holds the key, created only when absent. The gate's hash
# Secret holds SHA-256(key) per caller, applied with one field manager per key so a key never clobbers another and nothing else in the Secret is
# touched. The hash is derived from the key Secret on every run, so the two always agree. Values never reach output, argv or disk.
if [ -n "$A2A_GATE_DEP" ]; then
  log "A2A gate keys"
  GATE_NS=$(jq -r '.metadata.namespace' <<<"$A2A_GATE_DEP")
  GATE_KEYS_S=$(jq -r '.spec.template.spec.volumes[]|select(.name=="keys")|.secret.secretName' <<<"$A2A_GATE_DEP")
  GATE_KEYS_N=0
  while IFS=$'\t' read -r gcaller gns gsec gkey; do
    [ -n "$gcaller" ] || continue
    mk_random_secret "$gns" "$gsec" "$gkey" 32
    gh=$($K get secret -n "$gns" "$gsec" -o jsonpath="{.data.${gkey//./\\.}}" | base64 -d | shasum -a 256 | cut -d' ' -f1)
    $K create secret generic "$GATE_KEYS_S" -n "$GATE_NS" --from-file="$gcaller"=<(printf '%s' "$gh") --dry-run=client -o yaml \
      | $K apply --server-side --force-conflicts --field-manager="openagentix-a2a-key-$gcaller" -f - >/dev/null
    unset gh; GATE_KEYS_N=$((GATE_KEYS_N+1))
  done < <(jq -r 'select(.kind=="Binding" and .spec.identity.tokenSecretRef!=null)|[.metadata.annotations["openagentix.io/a2a-caller"],.metadata.namespace,.spec.identity.tokenSecretRef.name,(.spec.identity.tokenSecretRef.key//"token")]|@tsv' <<<"$RENDERED")
  echo "Secret $GATE_NS/$GATE_KEYS_S: $GATE_KEYS_N key hash(es) (one per Kourier binding)"
  # The key of the audit user id hash (ADR 0006, Amendment 2): one random value, only when absent, so a re-run keeps it and every replica and
  # restart gives one hash per user. Rotating it on purpose is in the gate guide. The chart mounts it only in hash mode.
  GATE_AUDIT_S=$(jq -r '.spec.template.spec.volumes[]|select(.name=="audit-key")|.secret.secretName' <<<"$A2A_GATE_DEP")
  if [ -n "$GATE_AUDIT_S" ]; then
    mk_random_secret "$GATE_NS" "$GATE_AUDIT_S" key 32
    # a Secret that exists without the data key `key` (made by hand) is not replaced. Only the key names are read, never a value.
    GATE_KEY_REQ=$(jq -r '[.spec.template.spec.containers[0].env[]|select(.name=="A2A_GATE_AUDIT_KEY_REQUIRED")|.value]|first // "false"' <<<"$A2A_GATE_DEP")
    gate_audit_key_check "$GATE_NS" "$GATE_AUDIT_S" "$GATE_KEY_REQ"
  fi
fi

# --- 4e. console login token (only when the chart renders the console) ----------------------------------------------------
# Secret <console ns>/<tokenSecret.name> key <tokenSecret.key>: 48 random characters (the console refuses fewer than 32), created only when absent, so a re-run
# never signs anybody out. The value never reaches output, argv or disk.
if [ -n "$CN_DEP" ]; then
  log "console token"
  CN_NS=$(jq -r '.metadata.namespace' <<<"$CN_DEP")
  CN_TOKEN_S=$(jq -r '.spec.template.spec.volumes[]|select(.name=="token")|.secret.secretName' <<<"$CN_DEP")
  CN_TOKEN_K=$(jq -r '.spec.template.spec.volumes[]|select(.name=="token")|.secret.items[0].key' <<<"$CN_DEP")
  mk_random_secret "$CN_NS" "$CN_TOKEN_S" "$CN_TOKEN_K" 24
  # The Knowledge page (console.knowledge.enabled, ADR 0007 Amendment 2): the console's own value for the knowledge base's stats route, in two Secrets
  # (kb-stats-reader in the knowledge namespace, console-kb-reader in the console namespace). Only when the chart renders the volume. hack/console-kb-reader.sh,
  # tested without a cluster. The value is created only when absent, never printed, and is not the admin token or a caller's value.
  if [ -n "$(jq -r '.spec.template.spec.volumes[]|select(.name=="kb-stats")|.name' <<<"$CN_DEP")" ]; then
    log "console reader value for the knowledge base"
    # shellcheck source=hack/console-kb-reader.sh
    . hack/console-kb-reader.sh
    CKR_KB_NS=$(jq -rs '[.[]|select(.kind=="Deployment" and .metadata.name=="kb")|.metadata.namespace]|first' <<<"$RENDERED")
    ckr_ensure "$K" "$CKR_KB_NS" "$CN_NS" || die "could not create the console's value for the knowledge base (see above). The chart was not applied."
  fi
fi

# --- 4f. diagnostics: the bearer value between the tool gateway and cluster-read (ADR 0025 section 5) ---------------------------------------------
# Two Secrets with the same random value, created only when absent, never printed: cluster-read-bearer in the server's namespace (the server mounts it
# as a file) and diagnostics-bearer-cluster-read in the tools namespace (the MCPServerEntry sends it). hack/diagnostics-bearer.sh, tested without a cluster.
if [ -n "$DIAG_DEP" ]; then
  log "diagnostics bearer value"
  # shellcheck source=hack/diagnostics-bearer.sh
  . hack/diagnostics-bearer.sh
  DIAG_MCP_NS=$(jq -r 'select(.kind=="MCPServerEntry" and .metadata.name=="cluster-read")|.metadata.namespace' <<<"$RENDERED")
  diag_bearer_ensure "$K" "$DIAG_MCP_NS" "$DIAG_NS" cluster-read || die "could not create the bearer Secrets of cluster-read (see above). The chart was not applied."
fi

# --- 4g. mcp.endpoints (ADR 0026): the header Secret of each endpoint must exist before the chart is applied ---------------------------------------
# The chart renders only the reference. A vMCP pod that names a missing Secret as an environment value does not start, and Helm would wait for it. The Secret is the
# operator's or the use case installer's to make; nothing is created or printed here. hack/endpoints-check.sh, tested without a cluster.
EP_ENTRIES=$(jq -c 'select(.kind=="MCPServerEntry" and ((.metadata.annotations["openagentix.io/endpoint"]//"")!=""))' <<<"$RENDERED")
if [ -n "$EP_ENTRIES" ]; then
  log "mcp.endpoints: the header Secrets"
  # shellcheck source=hack/endpoints-check.sh
  . hack/endpoints-check.sh
  jq -r '.metadata.namespace as $ns | .spec.headerForward.addHeadersFromSecret[]? | [$ns, .valueSecretRef.name, .valueSecretRef.key] | @tsv' <<<"$EP_ENTRIES" | ep_check_secrets "$K" || die "a header Secret of mcp.endpoints is missing (see above). The chart was not applied."
fi

# --- 4h. knowledge base isolation (ADR 0030): the value of each tool group, in two Secrets, before the chart is applied ---------------------------------
# kb-callers (key <group>) in the knowledge namespace is mounted as files in the knowledge base; kb-caller-<group> (key value) in the tools namespace is what the
# MCPServerEntry sends. One random value per group, whole header value, created only when absent, never printed, never in an argument. hack/kb-callers.sh,
# tested without a cluster. The chart renders only the references: a vMCP pod or the knowledge base pod that names a missing Secret does not start.
KB_CALLER_GROUPS=""
if [ -n "$KB_ACCESS_JSON" ]; then
  log "knowledge base isolation: mode $KB_ACCESS_MODE"
  KB_CALLER_GROUPS=$(jq -r '.callers[].name' <<<"$KB_ACCESS_JSON")
  KB_NS=$(jq -rs '[.[]|select(.kind=="ConfigMap" and .metadata.name=="kb-access")|.metadata.namespace]|first' <<<"$RENDERED")
  KB_TOOLS_NS=$(jq -rs '[.[]|select(.kind=="MCPServerEntry" and ((.spec.headerForward.addHeadersFromSecret[0].valueSecretRef.name//"")|startswith("kb-caller-")))|.metadata.namespace]|first' <<<"$RENDERED")
  # shellcheck disable=SC2086   # one word per group
  kb_callers_ensure "$K" "$KB_NS" "$KB_TOOLS_NS" $KB_CALLER_GROUPS || die "could not create the values of the knowledge base callers (see above). The chart was not applied."
  # the vMCPs that run now: after a rotation or a repair of a value they hold the old one as an environment value and are restarted once the chart is applied
  KB_VMCPS_BEFORE=$(kb_callers_running "$K" "$RENDERED")
fi

finish_builds   # wait for the background builds, then load the images into the cluster in one call
if [ -n "$STUB_IMAGE" ]; then
  STUB_HASH=$(cd services/stub-model && find . -type f ! -path './bin/*' ! -name '*.md' ! -name '*.test' ! -name '*_test.go' ! -name 'coverage*' -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256 | shasum -a 256 | cut -c1-16)
  SET+=(--set-string "gateway.stubModel.sourceHash=$STUB_HASH")
fi
if [ -n "$BRIDGE_IMAGE" ]; then
  # Same for the bridge (image tag "dev"): the pod template carries a hash of bridges/telegram, so changed code replaces the pod.
  BRIDGE_HASH=$(cd bridges/telegram && find . -type f ! -path './bin/*' ! -name '*.md' ! -name '*.test' ! -name 'coverage*' -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256 | shasum -a 256 | cut -c1-16)
  SET+=(--set-string "bridge.sourceHash=$BRIDGE_HASH")
fi
if [ -n "$A2A_CALL_IMAGE" ]; then
  A2A_HASH=$(cd tools/a2a-call && find . -type f ! -path './bin/*' ! -name '*.md' ! -name '*.test' ! -name 'coverage*' -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256 | shasum -a 256 | cut -c1-16)
  SET+=(--set-string "scheduling.sourceHash=$A2A_HASH")
fi
if [ -n "$KB_DEP" ]; then
  # The image tag is "dev" and image ids change with every build, so key the rollout on the source content instead:
  # unchanged code = identical pod template = no restart; changed code = new hash = the pod is replaced.
  KB_HASH=$(cd services/kb && find . -type f ! -path './bin/*' ! -name '*.test' ! -name 'coverage*' -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256 | shasum -a 256 | cut -c1-16)
  SET+=(--set-string "knowledge.kb.sourceHash=$KB_HASH")
fi
if [ -n "$NOTIFY_DEP" ]; then
  # Same for notify: a hash of services/notify rolls the pod on a code change although the tag stays "dev".
  NOTIFY_HASH=$(cd services/notify && find . -type f ! -path './bin/*' ! -name '*.md' ! -name '*.test' ! -name '*_test.go' ! -name 'coverage*' -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256 | shasum -a 256 | cut -c1-16)
  SET+=(--set-string "notify.sourceHash=$NOTIFY_HASH")
  # No destination yet: the service is not Ready by design (it fails closed), and `helm --wait` must not wait for that.
  [ "$NOTIFY_NO_DEST" = 0 ] || SET+=(--set notify.requireReady=false)
fi
if [ -n "$A2A_GATE_DEP" ]; then
  # Same for the gate: a hash of services/a2a-gate rolls the pod on a code change although the tag stays "dev".
  A2A_GATE_HASH=$(cd services/a2a-gate && find . -type f ! -path './bin/*' ! -name '*.md' ! -name '*.test' ! -name '*_test.go' ! -name 'coverage*' -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256 | shasum -a 256 | cut -c1-16)
  SET+=(--set-string "governance.a2a.sourceHash=$A2A_GATE_HASH")
fi
if [ -n "$CP_DEP" ]; then
  # Same for the control plane: a hash of services/control-plane rolls the pod on a code change although the tag stays "dev".
  CP_HASH=$(cd services/control-plane && find . -type f ! -path './bin/*' ! -name '*.md' ! -name '*.test' ! -name '*_test.go' ! -name 'coverage*' -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256 | shasum -a 256 | cut -c1-16)
  SET+=(--set-string "controlPlane.sourceHash=$CP_HASH")
  # The API server addresses its NetworkPolicy lets it reach: found the way Agent Kourier's are. A values file that sets them (a real cluster) wins;
  # with the policy off there is nothing to set.
  if jq -e -s 'any(.[]; .kind=="NetworkPolicy" and .metadata.name=="openagentix-control-plane" and ([.spec.egress[]?.to[]?|select(has("ipBlock"))]|length)==0)' <<<"$RENDERED" >/dev/null; then
    # shellcheck source=components/channels/apiserver-cidrs.sh
    . components/channels/apiserver-cidrs.sh
    CP_EPS=""; CP_NODES=""
    if [ -z "$(printf '%s' "${CONTROL_PLANE_APISERVER_CIDRS:-}" | tr -d '[:space:],')" ]; then
      CP_EPS=$($K get endpointslices.discovery.k8s.io -n default -l kubernetes.io/service-name=kubernetes -o json)
      CP_NODES=$($K get nodes -o json 2>/dev/null || echo '{"items":[]}')   # only used to recognise kind
    fi
    CP_CIDRS=$(kourier_apiserver_cidrs "${CONTROL_PLANE_APISERVER_CIDRS:-}" "$CP_EPS" "$CP_NODES") || die "could not find the API server address for the control plane's NetworkPolicy; set CONTROL_PLANE_APISERVER_CIDRS"
    echo "control plane: its NetworkPolicy lets it reach the API server at $CP_CIDRS"
    SET+=(--set-json "controlPlane.apiServerCIDRs=$CP_CIDRS")
  fi
fi
if [ -n "$DIAG_DEP" ]; then
  # Same for cluster-read: a hash of services/diagnostics rolls the pod on a code change although the tag stays "dev".
  DIAG_HASH=$(cd services/diagnostics && find . -type f ! -path './bin/*' ! -name '*.md' ! -name '*.test' ! -name '*_test.go' ! -name 'coverage*' -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256 | shasum -a 256 | cut -c1-16)
  SET+=(--set-string "diagnostics.sourceHash=$DIAG_HASH")
  # The API server addresses its NetworkPolicy lets it reach: found the way the control plane's are. A values file that sets them wins.
  if jq -e -s 'any(.[]; .kind=="NetworkPolicy" and .metadata.name=="cluster-read-egress" and ([.spec.egress[]?.to[]?|select(has("ipBlock"))]|length)==0)' <<<"$RENDERED" >/dev/null; then
    # shellcheck source=components/channels/apiserver-cidrs.sh
    . components/channels/apiserver-cidrs.sh
    DG_EPS=""; DG_NODES=""
    if [ -z "$(printf '%s' "${DIAGNOSTICS_APISERVER_CIDRS:-}" | tr -d '[:space:],')" ]; then
      DG_EPS=$($K get endpointslices.discovery.k8s.io -n default -l kubernetes.io/service-name=kubernetes -o json)
      DG_NODES=$($K get nodes -o json 2>/dev/null || echo '{"items":[]}')   # only used to recognise kind
    fi
    DG_CIDRS=$(kourier_apiserver_cidrs "${DIAGNOSTICS_APISERVER_CIDRS:-}" "$DG_EPS" "$DG_NODES") || die "could not find the API server address for cluster-read's NetworkPolicy; set DIAGNOSTICS_APISERVER_CIDRS"
    echo "diagnostics: cluster-read's NetworkPolicy lets it reach the API server at $DG_CIDRS"
    SET+=(--set-json "diagnostics.apiServerCIDRs=$DG_CIDRS")
  fi
fi
if [ "$EP_APISERVER_PLACEHOLDER" = 1 ]; then
  # mcp.endpoints (ADR 0026): the egress policy of the vMCPs of each endpoint group lets them reach the API server at controlPlane.apiServerCIDRs. Found the way the
  # control plane's are. A values file that sets them wins (then the planning render did not need the stand-in). The control plane block above may have set them already.
  EP_HAVE=0; for a in ${SET[@]+"${SET[@]}"}; do case "$a" in controlPlane.apiServerCIDRs=*) EP_HAVE=1;; esac; done
  if [ "$EP_HAVE" = 0 ]; then
    # shellcheck source=components/channels/apiserver-cidrs.sh
    . components/channels/apiserver-cidrs.sh
    EP_EPS=""; EP_NODES=""
    if [ -z "$(printf '%s' "${ENDPOINTS_APISERVER_CIDRS:-}" | tr -d '[:space:],')" ]; then
      EP_EPS=$($K get endpointslices.discovery.k8s.io -n default -l kubernetes.io/service-name=kubernetes -o json)
      EP_NODES=$($K get nodes -o json 2>/dev/null || echo '{"items":[]}')   # only used to recognise kind
    fi
    EP_CIDRS=$(kourier_apiserver_cidrs "${ENDPOINTS_APISERVER_CIDRS:-}" "$EP_EPS" "$EP_NODES") || die "could not find the API server address for the NetworkPolicy of the endpoint groups' vMCPs; set ENDPOINTS_APISERVER_CIDRS"
    echo "mcp.endpoints: the vMCPs of the endpoint groups may reach the API server at $EP_CIDRS"
    SET+=(--set-json "controlPlane.apiServerCIDRs=$EP_CIDRS")
  fi
fi
if jq -e -s 'any(.[]; .kind=="MCPOIDCConfig" and .metadata.name=="openagentix-workload-sa")' <<<"$RENDERED" >/dev/null; then
  # The workload tool server (ADR 0019, container agents with a tool profile) trusts one service account issuer. The chart default is kind's
  # and k3s's; another cluster (GKE: a container.googleapis.com URL) has its own. Read it from the cluster and pass it, but only when the chart
  # default is what renders (a values file that sets the issuer wins) and the cluster's differs (so the default render stays byte-identical).
  # shellcheck source=hack/sa-issuer.sh
  . hack/sa-issuer.sh
  SA_DISC=$($K --context="$CTX" get --raw /.well-known/openid-configuration 2>/dev/null || true)
  SA_PODS=""; [ -n "$SA_DISC" ] || SA_PODS=$($K --context="$CTX" get pods -n kube-system -l component=kube-apiserver -o json 2>/dev/null || true)
  SA_DEFAULT=$(yq -r .controlPlane.containerAgents.serviceAccountTokens.issuer "$CHART/values.yaml")
  SA_RENDERED=$(jq -r -s '.[]|select(.kind=="MCPOIDCConfig" and .metadata.name=="openagentix-workload-sa")|.spec.kubernetesServiceAccount.issuer' <<<"$RENDERED")
  if SA_CLUSTER=$(sa_issuer "${SERVICE_ACCOUNT_ISSUER:-}" "$SA_DISC" "$SA_PODS"); then
    SA_SET=$(sa_issuer_set_value "$SA_CLUSTER" "$SA_RENDERED" "$SA_DEFAULT")
    if [ -n "$SA_SET" ]; then
      echo "workload tool server: the cluster's service account issuer is $SA_SET"
      SET+=(--set-string "controlPlane.containerAgents.serviceAccountTokens.issuer=$SA_SET")
    fi
  else
    echo "WARNING: could not read the cluster's service account issuer; the workload tool server keeps '$SA_RENDERED'. Set SERVICE_ACCOUNT_ISSUER or controlPlane.containerAgents.serviceAccountTokens.issuer if it is wrong." >&2
  fi
fi
if [ -n "$CN_DEP" ]; then
  # Same for the console: a hash of services/console AND console (the web app) rolls the pod on a code change although the tag stays "dev".
  # Build outputs (node_modules, console/build, .svelte-kit, web/dist) are left out: they follow from the sources.
  CN_HASH=$( {
    (cd services/console && find . -type f ! -path './bin/*' ! -path './web/dist/*' ! -name '*.md' ! -name '*.test' ! -name '*_test.go' ! -name 'coverage*' -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256); \
    (cd console && find . -type f ! -path './node_modules/*' ! -path './build/*' ! -path './.svelte-kit/*' ! -path './test-results/*' ! -path './playwright-report/*' ! -path './.vite/*' ! -name '*.md' -print0 | LC_ALL=C sort -z | xargs -0 shasum -a 256); } | shasum -a 256 | cut -c1-16)
  SET+=(--set-string "console.sourceHash=$CN_HASH")
  if jq -e -s 'any(.[]; .kind=="NetworkPolicy" and .metadata.name=="openagentix-console" and ([.spec.egress[]?.to[]?|select(has("ipBlock"))]|length)==0)' <<<"$RENDERED" >/dev/null; then
    # shellcheck source=components/channels/apiserver-cidrs.sh
    . components/channels/apiserver-cidrs.sh
    CN_EPS=""; CN_NODES=""
    if [ -z "$(printf '%s' "${CONSOLE_APISERVER_CIDRS:-}" | tr -d '[:space:],')" ]; then
      CN_EPS=$($K get endpointslices.discovery.k8s.io -n default -l kubernetes.io/service-name=kubernetes -o json)
      CN_NODES=$($K get nodes -o json 2>/dev/null || echo '{"items":[]}')   # only used to recognise kind
    fi
    CN_CIDRS=$(kourier_apiserver_cidrs "${CONSOLE_APISERVER_CIDRS:-}" "$CN_EPS" "$CN_NODES") || die "could not find the API server address for the console's NetworkPolicy; set CONSOLE_APISERVER_CIDRS"
    echo "console: its NetworkPolicy lets it reach the API server at $CN_CIDRS"
    SET+=(--set-json "console.apiServerCIDRs=$CN_CIDRS")
  fi
fi
if [ "${SKIP_SKILL:-0}" != 1 ] && jq -e 'select(.kind=="AgentTemplate")|.spec.skills[]?|select(.source.oci|test("/skills/openagentix-canary@"))' <<<"$RENDERED" >/dev/null; then
  log "example skill openagentix-canary"
  # A registry:2 container of our own on the cluster's docker network (NOT in the node's network namespace: that dies
  # with the node and breaks on cluster recreation). The node pulls from its IP over plain HTTP (RFC1918 address).
  # The IP is looked up on every run and written into the skill ref, so nothing hard-codes it.
  REGISTRY=${REGISTRY_NAME:-openagentix-registry}
  if ! docker inspect "$REGISTRY" >/dev/null 2>&1; then
    docker run -d --name "$REGISTRY" --restart unless-stopped --network "$CLUSTER_NET" registry:2 >/dev/null
  else
    [ "$(docker inspect -f '{{.State.Running}}' "$REGISTRY")" = true ] || docker start "$REGISTRY" >/dev/null
    docker inspect -f '{{json .NetworkSettings.Networks}}' "$REGISTRY" | jq -e --arg n "$CLUSTER_NET" 'has($n)' >/dev/null || docker network connect "$CLUSTER_NET" "$REGISTRY"
  fi
  REG_IP=""
  for _ in $(seq 1 30); do
    REG_IP=$(docker inspect -f '{{with index .NetworkSettings.Networks "'"$CLUSTER_NET"'"}}{{.IPAddress}}{{end}}' "$REGISTRY")
    [ -n "$REG_IP" ] && break; sleep 1
  done
  [ -n "$REG_IP" ] || die "registry container $REGISTRY has no address on the $CLUSTER_NET network"
  REG="$REG_IP:5000"
  ARCH=$(docker exec "$NODE" uname -m); case "$ARCH" in aarch64) ARCH=arm64;; x86_64) ARCH=amd64;; esac
  T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
  docker build -q --platform "linux/$ARCH" -t openagentix-canary-skill:1.0.0 -f components/tools/skills/Dockerfile components/tools/skills >/dev/null
  docker save -o "$T/skill.tar" openagentix-canary-skill:1.0.0
  DIGEST=$(docker run --rm --network "$CLUSTER_NET" -v "$T:/w" "$CRANE_IMAGE" push /w/skill.tar "$REG/skills/openagentix-canary:1.0.0" --insecure 2>&1 \
    | grep -Eo 'sha256:[0-9a-f]{64}' | tail -1)
  [ -n "$DIGEST" ] || die "could not push the skill image to $REG (is $REGISTRY reachable on the $CLUSTER_NET docker network?)"
  SET+=(--set-string "skills.openagentix-canary.oci=$REG/skills/openagentix-canary@$DIGEST")
  echo "skill pinned at $REG/skills/openagentix-canary@$DIGEST"
fi

# --- 5b. the registry: its CRDs and its quotas before the chart, when the chart seeds objects of those kinds (ADR 0033 Amendment 11) ----
# Helm builds every object of a release before it creates any, so it cannot create a tool server in the release that creates the tool server kind ("no matches for
# kind"). And a quota that counts a kind has no status for a while after its CRD appears ("status unknown for quota"), so every create of that kind is refused. So, when
# the render holds a registry object, the five CRDs are applied and established first, with the marks that make Helm take them over (as for agentdefinitions below), and
# the quotas of the served namespaces are applied and counted. The chart then creates the objects (the guard admits the user who runs this script only when it is listed
# in controlPlane.policy.registry.platformApproverIdentities: the chart refuses the render otherwise). Nothing here runs with the registry off.
REG_SEEDED=$(jq -r 'select(.apiVersion=="openagentix.io/v1alpha1" and (.kind|test("^(ToolServer|ToolProfile|ToolServerVersion|ToolProfileVersion|RegistryApproval)$")))|.metadata.namespace' <<<"$RENDERED" | sort -u | head -1)
if [ -n "$REG_SEEDED" ]; then
  log "registry: CRDs and quotas first (the chart seeds objects of these kinds)"
  REG_CRD_JSON=$(jq -c 'select(.kind=="CustomResourceDefinition" and .spec.group=="openagentix.io" and (.spec.names.plural|test("^(toolservers|toolserverversions|toolprofiles|toolprofileversions|registryapprovals)$")))' <<<"$RENDERED")
  [ "$(printf '%s\n' "$REG_CRD_JSON" | jq -s length)" = 5 ] || die "the render has $(printf '%s\n' "$REG_CRD_JSON" | jq -s length) registry CRDs, not 5"
  $K get namespace "$REG_SEEDED" >/dev/null 2>&1 || $K create namespace "$REG_SEEDED" >/dev/null || die "could not create the platform namespace $REG_SEEDED"
  printf '%s\n' "$REG_CRD_JSON" | $K apply --server-side --force-conflicts -f - >/dev/null || die "could not apply the registry CRDs"
  for crd in $(printf '%s\n' "$REG_CRD_JSON" | jq -r '.metadata.name'); do
    $K wait --for=condition=Established "crd/$crd" --timeout=120s >/dev/null || die "the CRD $crd is not established"
    $K label crd "$crd" app.kubernetes.io/managed-by=Helm --overwrite >/dev/null
    $K annotate crd "$crd" meta.helm.sh/release-name=$RELEASE meta.helm.sh/release-namespace="$RELEASE_NS" --overwrite >/dev/null
  done
  for rqns in $(jq -r 'select(.kind=="ResourceQuota" and .metadata.name=="openagentix-registry")|.metadata.namespace' <<<"$RENDERED"); do
    $K get namespace "$rqns" >/dev/null 2>&1 && continue
    die "the served registry namespace $rqns does not exist: make it before the install (controlPlane.registry.namespaces)"
  done
  jq -c 'select(.kind=="ResourceQuota" and .metadata.name=="openagentix-registry")' <<<"$RENDERED" | $K apply -f - >/dev/null || die "could not apply the registry quotas"
  for rqns in $(jq -r 'select(.kind=="ResourceQuota" and .metadata.name=="openagentix-registry")|.metadata.namespace' <<<"$RENDERED"); do
    for rq_try in $(seq 1 120); do
      [ "$($K -n "$rqns" get resourcequota openagentix-registry -o json 2>/dev/null | jq '(.status.used // {})|length')" = 5 ] && break
      # the quota controller learns a new kind at its next discovery pass and can back off after a failed first sync: a change of the quota's spec makes it sync at once
      if [ $((rq_try % 15)) = 0 ]; then
        rq_hard=$($K -n "$rqns" get resourcequota openagentix-registry -o json 2>/dev/null | jq -r '.spec.hard["count/toolservers.openagentix.io"] // empty')
        if [[ "$rq_hard" =~ ^[0-9]+$ ]]; then
          for rq_v in $((rq_hard + 1)) "$rq_hard"; do
            $K -n "$rqns" patch resourcequota openagentix-registry --type merge -p "{\"spec\":{\"hard\":{\"count/toolservers.openagentix.io\":\"$rq_v\"}}}" >/dev/null 2>&1 || true
          done
        fi
      fi
      sleep 3
    done
    [ "$($K -n "$rqns" get resourcequota openagentix-registry -o json 2>/dev/null | jq '(.status.used // {})|length')" = 5 ] || die "the quota controller did not count the registry kinds in $rqns in six minutes: $K -n $rqns get resourcequota openagentix-registry -o yaml"
  done
  log "registry: CRDs established, quotas counted"
fi

# --- 6a. adopt hand-applied objects the chart now owns (label + annotations; nothing is deleted or recreated) ----
# PodDisruptionBudgets are never adopted (ADR 0024): no earlier chart had them, so one that exists is someone else's, and Helm stops on a same-name budget
# instead of overwriting it. hack/pdb-check.sh (above) already stopped the install for one that selects our pods.
adopted=0
while IFS=$'\t' read -r res name ns; do
  [ -n "$res" ] || continue
  $K get "$res" "$name" -n "$ns" >/dev/null 2>&1 || continue
  [ "$($K get "$res" "$name" -n "$ns" -o jsonpath='{.metadata.annotations.meta\.helm\.sh/release-name}')" = "$RELEASE" ] && continue
  $K label "$res" "$name" -n "$ns" app.kubernetes.io/managed-by=Helm --overwrite >/dev/null
  $K annotate "$res" "$name" -n "$ns" meta.helm.sh/release-name=$RELEASE meta.helm.sh/release-namespace="$RELEASE_NS" --overwrite >/dev/null
  echo "adopted $res/$name ($ns)"; adopted=$((adopted+1))
done < <(jq -r 'select(.metadata.namespace!=null and .kind!="PodDisruptionBudget")|[((.kind|ascii_downcase)+(if (.apiVersion|contains("/")) then "."+(.apiVersion|split("/")[0]) else "" end)),.metadata.name,.metadata.namespace]|@tsv' <<<"$RENDERED")
# The one cluster-scoped object the chart keeps on uninstall: the CRD of the control plane (helm.sh/resource-policy: keep). A later install finds it
# without Helm's ownership marks and would refuse it as foreign, so it is adopted like the namespaced objects above.
if [ -n "$CP_DEP" ] && $K get crd agentdefinitions.openagentix.io >/dev/null 2>&1 \
   && [ "$($K get crd agentdefinitions.openagentix.io -o jsonpath='{.metadata.annotations.meta\.helm\.sh/release-name}')" != "$RELEASE" ]; then
  $K label crd agentdefinitions.openagentix.io app.kubernetes.io/managed-by=Helm --overwrite >/dev/null
  $K annotate crd agentdefinitions.openagentix.io meta.helm.sh/release-name=$RELEASE meta.helm.sh/release-namespace="$RELEASE_NS" --overwrite >/dev/null
  echo "adopted crd/agentdefinitions.openagentix.io"; adopted=$((adopted+1))
fi

# RELEASE_VERSION: the hashes of the local source say nothing about the release images, so they are not passed (the tag rolls the pods)
if [ "$RELEASE_MODE" = 1 ]; then
  RSET=(); i=0
  while [ "$i" -lt ${#SET[@]} ]; do   # SET is a list of flag and value pairs
    case "${SET[$((i+1))]:-}" in *.sourceHash=*) ;; *) RSET+=("${SET[$i]}" "${SET[$((i+1))]}");; esac
    i=$((i+2))
  done
  SET=(${RSET[@]+"${RSET[@]}"})
fi

# --- 6. the chart ---------------------------------------------------------------------------------------------
if [ "$REMOTE" = 1 ]; then   # ADR 0022: no unqualified image, all under IMAGE_REGISTRY when set, built ones by digest; the operator's by tag with a warning
  FINAL=$(render ${SET[@]+"${SET[@]}"}) || die "the chart does not render with the image values (see above). The chart was not applied."
  images_render_check "$FINAL" ${BUILT_PATHS[@]+"${BUILT_PATHS[@]}"} || die "an image of the platform cannot be used on a remote cluster (see the ERROR lines above). The chart was not applied."
fi
# Guard policies first (issue #317). On an upgrade that widens an object and the admission policy that guards it, Helm applies both in one pass, and the API server
# still enforces the OLD policy for a moment after the new one is stored: the first helm upgrade then fails with "denied request". So the policies that are
# already stored are applied first and the script waits until the rendered objects pass them. The guard is never weakened and never off. A first install has no old policy.
if helm_has "$RELEASE" "$RELEASE_NS"; then
  GUARD_RENDER=$(render ${SET[@]+"${SET[@]}"}) || die "the chart does not render with the final values (see above). The chart was not applied."
  printf '%s\n' "$GUARD_RENDER" | KUBECTL=$K KUBE_CONTEXT=$CTX RELEASE=$RELEASE RELEASE_NS=$RELEASE_NS bash hack/guard-first.sh || die "the guard policies are not enforced yet by the API server (see above). Only the guard policies were changed: run the installer again."
fi
log "helm upgrade --install $RELEASE"  # (adoption happens just above)
[ "$REMOTE" = 0 ] || GW_CHECK_ON_DIE=1
helm upgrade --install $RELEASE $CHART -n "$RELEASE_NS" --create-namespace ${VALS[@]+"${VALS[@]}"} ${SET[@]+"${SET[@]}"} --wait --timeout 5m || die "helm upgrade --install $RELEASE failed or timed out (see above). The chart may be partly applied: run the installer again, or check helm status $RELEASE -n $RELEASE_NS"

if [ -n "$CH_CM" ]; then   # the broker's CRDs must have been there: the chart skips Kourier objects silently without them
  helm get manifest $RELEASE -n "$RELEASE_NS" | yq -e 'select(.kind=="AgentBackend")' >/dev/null || die "Agent Kourier CRDs were not found by Helm: the AgentBackend was not installed (kubectl get crd agentbackends.agentkourier.dev)"
fi

# Helm does not patch objects it merely adopted when old and new manifests are equal, so converge them once with
# server-side apply (no-op for objects Helm just created).
helm get manifest $RELEASE -n "$RELEASE_NS" | $K apply --server-side --force-conflicts --field-manager=openagentix-install -f - >/dev/null
[ "$adopted" -eq 0 ] || echo "reconciled $adopted adopted object(s) to the chart's desired state"

# --- 6a2. the MCP servers in a namespace of their own (ADR 0031 Amendment 1) ---------------------------------------------------------------------
# A tool server that ran through the move keeps calling the old proxy address until it restarts, and the status of the operator does not show it (the spike saw the
# backends `ready` while calls failed). So every tool server whose group holds a moved server is restarted, on every run with the value set, after the servers are Ready
# and before any check below. hack/servers-namespace-check.sh.
if [ -n "$SN_NS" ]; then
  log "MCP servers in the namespace $SN_NS: wait for the servers, restart the tool servers that call them"
  # shellcheck disable=SC2046   # one word per server
  sn_wait_servers "$K" "$SN_NS" "${SN_SETTLE:-300}" $(jq -rs '[.[]|select(.kind=="MCPServer" and ((.spec.groupRef // null) == null))|.metadata.name]|.[]' <<<"$RENDERED") || die "an MCP server in $SN_NS is not Ready (see above)."
  SN_ROWS=$(sn_restart_rows <<<"$RENDERED")
  # shellcheck disable=SC2086   # one word per tool server
  sn_restart "$K" $SN_ROWS || die "a tool server did not restart after the move of the MCP servers (see above)."
  echo "restarted the tool server(s) of the groups that hold an MCP server: $(tr '\n' ' ' <<<"$SN_ROWS")"
fi

# --- 6b. knowledge base: wait, then ingest the sample corpus (idempotent PUTs, token read from the Secret) -------
if [ -n "$KB_DEP" ]; then
  log "knowledge base"
  for w in $(jq -r 'select((.kind=="Deployment" or .kind=="StatefulSet") and .metadata.namespace=="'"$KB_NS"'")|.kind+"/"+.metadata.name' <<<"$RENDERED"); do
    $K rollout status "$w" -n "$KB_NS" --timeout=600s
  done
  if [ "${SKIP_KB_INGEST:-0}" != 1 ]; then
    KUBECTL=$K KUBE_CONTEXT=$CTX KB_NAMESPACE=$KB_NS KB_ADMIN_SECRET=$ADM_S KB_ADMIN_KEY=$ADM_K bash hack/kb-ingest.sh components/knowledge/sample openagentix
  fi
fi

# --- 7. wait for the agents ---------------------------------------------------------------------------------
if [ -n "$NOTIFY_DEP" ]; then
  log "notify"
  $K rollout status deployment/notify -n "$N_NS" --timeout=180s
  [ "$NOTIFY_NO_DEST" = 0 ] || echo "notify has no destination: calls are refused until you create Secret $N_NS/$N_DEST_S (README "Notifications") and run: $K rollout restart deployment/notify -n $N_NS"
fi

if [ -n "$A2A_GATE_DEP" ]; then
  log "A2A gate"
  $K rollout status deployment/a2a-gate -n "$GATE_NS" --timeout=180s
fi

if [ -n "$CP_DEP" ]; then
  log "control plane"
  $K rollout status deployment/openagentix-control-plane -n "$(jq -r '.metadata.namespace' <<<"$CP_DEP")" --timeout=180s
  echo "AgentDefinitions: kubectl apply -f components/control-plane/researcher.yaml (the controller does the rest); $K get agentdefinitions -n $KAGENT_NS"
fi

if [ -n "$CN_DEP" ]; then
  log "console"
  $K rollout status deployment/openagentix-console -n "$CN_NS" --timeout=180s
  CN_VIEWER=""; jq -e '.spec.template.spec.containers[0].env[]?|select(.name=="CONSOLE_VIEWER")' <<<"$CN_DEP" >/dev/null 2>&1 && CN_VIEWER=" (read-only: console.viewer is true)"
  cat <<EOT
Console$CN_VIEWER: nobody can connect to it inside the cluster; open it from your machine:
  $K port-forward -n $CN_NS svc/openagentix-console 8080:8080        then open http://127.0.0.1:8080
Sign in with the token in Secret $CN_NS/$CN_TOKEN_S. This script does not print it; read it yourself (it lands in your terminal only):
  $K get secret -n $CN_NS $CN_TOKEN_S -o jsonpath='{.data.$CN_TOKEN_K}' | base64 -d; echo
EOT
fi

# Tool profiles (mcp.profiles, ADR 0006 round 2): each is one more vMCP pod; an agent on a profile finds no tools until its vMCP is Ready.
for row in $(jq -r 'select(.kind=="VirtualMCPServer" and (.metadata.annotations["openagentix.io/tool-profile"]//"")!="")|.metadata.namespace+"/"+.metadata.name' <<<"$RENDERED"); do
  log "tool profile vMCP ${row##*/}"
  $K wait "virtualmcpserver/${row##*/}" -n "${row%%/*}" --for=condition=Ready --timeout=300s || echo "WARN: ${row##*/} not Ready yet: $K get virtualmcpserver ${row##*/} -n ${row%%/*} -o yaml"
done

# shellcheck source=hack/diagnostics-check.sh
. hack/diagnostics-check.sh   # diag_check_vmcps: the condition check on DiscoveredAuthConfig-*, used for the diagnostics group and for the groups of mcp.endpoints
# Diagnostics (ADR 0025): the server is Ready only while its rights check passes (the Helm wait above already needed that). Then every vMCP of the
# diagnostics group is read: ToolHive keeps a vMCP Ready when it drops a backend whose auth it cannot use, so the install fails on a DiscoveredAuthConfig-*
# condition that is False. hack/diagnostics-check.sh, tested without a cluster.
if [ -n "$DIAG_DEP" ]; then
  log "diagnostics: cluster-read"
  $K rollout status deployment/cluster-read -n "$DIAG_NS" --timeout=180s \
    || die "cluster-read is not Ready: its rights check does not pass, or the Secret is missing. Its log says why (no secret in it): $K logs -n $DIAG_NS deploy/cluster-read --tail=30"
  DIAG_ENTRIES=$(jq -rs '[.[]|select(.kind=="MCPServerEntry" and .spec.groupRef.name=="diagnostics")]|length' <<<"$RENDERED")
  DIAG_VMCPS=$(jq -r 'select(.kind=="VirtualMCPServer" and .spec.groupRef.name=="diagnostics")|.metadata.namespace+"/"+.metadata.name' <<<"$RENDERED")
  # A repaired or rotated bearer value: the vMCP pods of the group hold the old one as an environment value until they restart (review F4)
  if [ "${DIAG_BEARER_CHANGED:-0}" = 1 ]; then
    diag_bearer_wait_server "$K" "$DIAG_NS" cluster-read 150 || true
    # shellcheck disable=SC2086   # one word per vMCP
    diag_bearer_restart "$K" $DIAG_VMCPS || die "could not restart the vMCPs of the diagnostics group after the bearer value changed (see above)."
  fi
  # shellcheck disable=SC2086   # one word per vMCP
  diag_check_vmcps "$K" "${DIAG_VMCP_SETTLE:-30}" "$DIAG_ENTRIES" $DIAG_VMCPS || die "a vMCP of the diagnostics group dropped a backend (see above)."
fi

# mcp.endpoints (ADR 0026): ToolHive keeps a vMCP Ready when it drops a backend, so every vMCP of a group that holds an endpoint is read: no condition
# DiscoveredAuthConfig-<entry> is False, and every endpoint and mirror entry of the group is in status.discoveredBackends with status ready.
# hack/endpoints-check.sh and hack/diagnostics-check.sh, tested without a cluster.
if [ -n "$EP_ENTRIES" ]; then
  log "mcp.endpoints: the vMCPs of the endpoint groups"
  for g in $(jq -r '.spec.groupRef.name' <<<"$EP_ENTRIES" | sort -u); do
    EP_BACKENDS=$(jq -rs --arg g "$g" '[.[]|select(.kind=="MCPServerEntry" and .spec.groupRef.name==$g)|.metadata.name]|sort|join(" ")' <<<"$RENDERED")
    EP_VMCPS=$(jq -r --arg g "$g" 'select(.kind=="VirtualMCPServer" and .spec.groupRef.name==$g)|.metadata.namespace+"/"+.metadata.name' <<<"$RENDERED")
    for row in $EP_VMCPS; do
      $K wait "virtualmcpserver/${row##*/}" -n "${row%%/*}" --for=condition=Ready --timeout=300s || die "the vMCP ${row##*/} of the group $g is not Ready: $K get virtualmcpserver ${row##*/} -n ${row%%/*} -o yaml"
      DIAG_CHECK_WHAT="the group $g of mcp.endpoints" diag_check_vmcps "$K" "${EP_VMCP_SETTLE:-30}" "$(wc -w <<<"$EP_BACKENDS" | tr -d ' ')" "$row" || die "a vMCP of the group $g dropped a backend (see above)."
      # shellcheck disable=SC2086   # one word per backend
      ep_check_backends "$K" "${EP_VMCP_SETTLE:-60}" "$row" $EP_BACKENDS || die "a vMCP of the group $g does not list every backend as ready (see above)."
    done
  done
fi

# Knowledge base isolation (ADR 0030): a vMCP of a group that holds a knowledge base entry drops the entry from its backends, with the condition
# DiscoveredAuthConfig-<entry> False or the backend not ready, when the entry's header is refused. Both are read for every vMCP of every caller group, and the install
# fails. A value that was repaired is held by the vMCP pods as an environment value: they are restarted first. hack/kb-callers.sh, with the checks of
# hack/diagnostics-check.sh and hack/endpoints-check.sh.
if [ -n "$KB_CALLER_GROUPS" ]; then
  log "knowledge base isolation: the vMCPs of the groups that hold a knowledge base entry"
  # shellcheck disable=SC2086   # one word per group
  kb_callers_verify "$K" "$RENDERED" "$KB_NS" "${KB_CALLERS_TOUCHED:-}" "${KB_VMCPS_BEFORE:-}" $KB_CALLER_GROUPS || die "a vMCP of a knowledge base caller group dropped the knowledge base (see above)."
fi

# The MCP servers in a namespace of their own (ADR 0031 Amendment 1): no MCPServer is left in the tools namespace (a hand-made one gets a runner that can create pods there),
# no runner account can create a pod, a StatefulSet or a Deployment, or read a Secret, in the tools namespace, the servers namespace holds no Secret, and every backend of
# every tool server that holds a moved server is ready and shows no DiscoveredAuthConfig condition that is False (the check of ADR 0026 A4, over the entries that stand for
# the servers). A status that says `ready` does not show a stale address: the live proof makes real calls.
if [ -n "$SN_NS" ]; then
  log "MCP servers in the namespace $SN_NS: the install check"
  sn_check_left "$K" "$(jq -rs '[.[]|select(.kind=="MCPGroup")|.metadata.namespace]|first' <<<"$RENDERED")" "${SN_SETTLE_LEFT:-120}" || die "an MCPServer is left in the tools namespace (see above)."
  for sn_n in $(jq -rs '[.[]|select(.kind=="MCPServer" and ((.spec.groupRef // null) == null))|.metadata.name]|.[]' <<<"$RENDERED"); do
    sn_check_runner "$K" "$SN_NS" "$(jq -rs '[.[]|select(.kind=="MCPGroup")|.metadata.namespace]|first' <<<"$RENDERED")" "$sn_n" || die "the runner account of the MCP server $sn_n has a right it must not have (see above)."
  done
  # shellcheck disable=SC2046   # one word per server
  sn_check_borrow "$K" "$SN_NS" $(jq -rs '[.[]|select(.kind=="MCPServer" and ((.spec.groupRef // null) == null))|.metadata.name]|.[]' <<<"$RENDERED") || die "the servers namespace is not clean (see above)."
  sn_check_tools_accounts "$K" "$(jq -rs '[.[]|select(.kind=="MCPGroup")|.metadata.namespace]|first' <<<"$RENDERED")" || die "an account in the tools namespace can create pods, StatefulSets or Deployments (see above)."
  # shellcheck source=hack/endpoints-check.sh
  source hack/endpoints-check.sh   # ep_check_backends
  for sn_row in $SN_ROWS; do
    sn_ns_=${sn_row%%/*}; sn_name=${sn_row##*/}
    sn_grp=$(jq -r --arg n "$sn_name" 'select(.kind=="VirtualMCPServer" and .metadata.name==$n)|.spec.groupRef.name' <<<"$RENDERED")
    sn_backends=$(jq -rs --arg g "$sn_grp" '[.[]|select((.kind=="MCPServer" or .kind=="MCPServerEntry") and .spec.groupRef.name==$g)|.metadata.name]|sort|join(" ")' <<<"$RENDERED")
    $K wait "virtualmcpserver/$sn_name" -n "$sn_ns_" --for=condition=Ready --timeout=300s || die "the tool server $sn_name is not Ready after the move: $K get virtualmcpserver $sn_name -n $sn_ns_ -o yaml"
    DIAG_CHECK_WHAT="the group $sn_grp, with the MCP servers in $SN_NS" diag_check_vmcps "$K" "${SN_SETTLE_CONDITIONS:-30}" 0 "$sn_row" || die "the tool server $sn_name dropped a backend after the move (see above)."
    # shellcheck disable=SC2086   # one word per backend
    ep_check_backends "$K" "${SN_SETTLE_BACKENDS:-90}" "$sn_row" $sn_backends || die "the tool server $sn_name does not list every backend as ready after the move (see above)."
  done
  echo "MCP servers in $SN_NS: no MCPServer is left in the tools namespace, no runner account can create a pod there or read a Secret, $SN_NS holds no Secret, every backend is ready"
fi

# Tool server accounts (ADR 0031, mcp.virtual.ownServiceAccounts): every tool server the chart renders now runs under an account of the chart. The tool server is
# not asked for its word: as each account, can-i get and list secrets, create pods, statefulsets and deployments must all answer no, and the install fails on a yes,
# naming the account. A right the Role lacks shows up as a dropped backend, not as a tool server that is not Ready, so every backend of each tool server's group
# must be ready (the check of ADR 0026 A4). Only then are the operator's old <name>-vmcp objects deleted (nothing runs as them). hack/tool-accounts-check.sh.
TA_ROWS=$(ta_vmcp_rows <<<"$RENDERED")
if [ -n "$TA_ROWS" ]; then
  log "tool server accounts: the tool servers cannot read Secrets"
  # shellcheck source=hack/endpoints-check.sh
  source hack/endpoints-check.sh   # ep_check_backends (also sourced above when mcp.endpoints is on)
  while IFS=$'\t' read -r ta_ns ta_name ta_sa; do
    ta_wait_running "$K" "$ta_ns" "$ta_name" "$ta_sa" "${TA_SETTLE:-240}" || die "the tool server $ta_name does not run under $ta_sa (see above)."
    $K wait "virtualmcpserver/$ta_name" -n "$ta_ns" --for=condition=Ready --timeout=300s || die "the tool server $ta_name is not Ready under the account $ta_sa: $K get virtualmcpserver $ta_name -n $ta_ns -o yaml"
    ta_check_account "$K" "$ta_ns" "$ta_sa" || die "the tool server account $ta_sa has a right it must not have (see above). The operator's old objects were not deleted."
    ta_grp=$(jq -r --arg n "$ta_name" 'select(.kind=="VirtualMCPServer" and .metadata.name==$n)|.spec.groupRef.name' <<<"$RENDERED")
    ta_backends=$(jq -rs --arg g "$ta_grp" '[.[]|select((.kind=="MCPServer" or .kind=="MCPServerEntry") and .spec.groupRef.name==$g)|.metadata.name]|sort|join(" ")' <<<"$RENDERED")
    if [ -n "$ta_backends" ]; then
      if ! DIAG_CHECK_WHAT="the group $ta_grp, under the account $ta_sa" diag_check_vmcps "$K" "${TA_SETTLE_CONDITIONS:-30}" 0 "$ta_ns/$ta_name"; then
        die "the tool server $ta_name dropped a backend under the account $ta_sa (see above): a right is missing in its Role."
      fi
      # shellcheck disable=SC2086   # one word per backend
      if ! ep_check_backends "$K" "${TA_SETTLE_BACKENDS:-90}" "$ta_ns/$ta_name" $ta_backends; then
        die "the tool server $ta_name does not list every backend as ready under the account $ta_sa (see above): a right is missing in its Role."
      fi
    fi
  done <<<"$TA_ROWS"
  while IFS=$'\t' read -r ta_ns ta_name ta_sa; do
    ta_cleanup "$K" "$ta_ns" "$ta_name" "$ta_sa" || die "could not remove the operator's objects of the tool server $ta_name (see above). They stay until deleted; nothing runs as them."
  done <<<"$TA_ROWS"
  echo "tool server accounts: $(wc -l <<<"$TA_ROWS" | tr -d ' ') tool server(s) run under accounts of the chart, none can read a Secret or create a pod, the operator's <name>-vmcp objects are removed"
fi

log "waiting for agents (first start builds a golden snapshot, ~1-2 min each)"
for a in $(jq -r 'select(.kind=="Agent")|.metadata.name' <<<"$RENDERED"); do
  $K wait "agent/$a" -n $KAGENT_NS --for=condition=Ready --timeout="$AGENT_WAIT" || echo "WARN: agent $a not Ready yet: $K get agent $a -n $KAGENT_NS -o yaml"
done
# Only the RemoteMCPServers this chart renders (the vMCPs): kagent's own built-in ones (kagent-api, kagent-tool-server) are not ours to wait for,
# and when one of them cannot connect, `wait --all` used to hold the install for the whole 120 s (seen in CI, issue #29).
for rm in $(jq -r 'select(.kind=="RemoteMCPServer")|.metadata.name' <<<"$RENDERED"); do
  $K wait "remotemcpserver/$rm" -n $KAGENT_NS --for=condition=Accepted --timeout=120s >/dev/null 2>&1 || echo "WARN: RemoteMCPServer $rm is not Accepted yet (vMCP may still be starting): $K get remotemcpserver $rm -n $KAGENT_NS"
done

if [ -n "$CH_CM" ]; then
  log "waiting for the Kourier bindings"
  $K wait bindings.agentkourier.dev --all -n "$CH_NS" --for=condition=Ready --timeout=180s || echo "WARN: a Binding is not Ready yet: $K get bindings.agentkourier.dev -n $CH_NS"
  $K get bindings.agentkourier.dev -n "$CH_NS"
fi

# The first AgentDefinition of a user (kubectl, console) is refused with "status unknown for quota" until the quota on definitions has a status
# (issue #210). Wait for it before the install says DONE; no silent pass.
log "waiting for the quotas on definitions and on access rules to report their count"
KUBECTL=$K NS=$KAGENT_NS bash hack/quota-ready.sh || die "a quota on definitions or on access rules has no status yet (see above): an object created now would be refused. Wait and check: $K describe resourcequota -n $KAGENT_NS"

if [ "$QS" = 1 ]; then
  log "quick start agent"
  $K create serviceaccount quickstart-ask -n "$RELEASE_NS" --dry-run=client -o yaml | $K apply -f - >/dev/null   # the identity hack/ask.sh uses (the A2A gate rule is in the profile)
  QS_DESC="Looks up known vulnerabilities of a package. Model: $(qs_model_label "$QS_MODEL")"
  yq --arg d "$QS_DESC" '.spec.description=$d' components/quickstart/agent.yaml > "$QS_TMP/agent.json"
  # the ResourceQuota on definitions has no status for a moment after the chart is installed ("status unknown for quota"): retry
  for qs_try in $(seq 1 40); do
    $K apply -f "$QS_TMP/agent.json" >/dev/null 2>"$QS_TMP/apply.err" && break
    [ "$qs_try" -lt 40 ] && /usr/bin/grep -q "status unknown for quota" "$QS_TMP/apply.err" || { cat "$QS_TMP/apply.err" >&2; $K get resourcequota -n $KAGENT_NS -o yaml >&2 2>&1 || true; die "could not create the quickstart AgentDefinition"; }
    # The quota controller learns the new CRD only at its next discovery pass (30 s) and backs off after the failed first sync, so the
    # status can stay unknown for minutes. A change of the quota's spec makes it sync again at once: set the limit up by one and back.
    if [ $((qs_try % 10)) = 0 ]; then
      qs_hard=$($K get resourcequota openagentix-agentdefinitions -n $KAGENT_NS -o json 2>/dev/null | jq -r '.spec.hard["count/agentdefinitions.openagentix.io"] // empty')
      if [[ "$qs_hard" =~ ^[0-9]+$ ]]; then
        for qs_v in $((qs_hard + 1)) "$qs_hard"; do
          $K patch resourcequota openagentix-agentdefinitions -n $KAGENT_NS --type merge -p "{\"spec\":{\"hard\":{\"count/agentdefinitions.openagentix.io\":\"$qs_v\"}}}" >/dev/null 2>&1 || true
        done
      fi
    fi
    sleep 3
  done
  $K wait agentdefinition/quickstart -n $KAGENT_NS --for=condition=Ready --timeout="$AGENT_WAIT" \
    || { echo "WARN: the quickstart agent is not Ready yet: $K get agentdefinition quickstart -n $KAGENT_NS -o yaml" >&2; QS_NOT_READY=1; $K get agentdefinition quickstart -n $KAGENT_NS -o jsonpath='{.status}' >&2; echo >&2; }
  [ -n "${QS_NOT_READY:-}" ] || log "quick start agent Ready"   # a marker for hack/ci/phases.sh (time to first working agent)
  if [ "$QS_BYO" = 1 ]; then
    log "sample container agent (bring your own agent)"
    [ "$REMOTE" = 1 ] || BYO_REF=$(hack/kind-image-digest.sh "$CLUSTER" "$BYO_REPO" "${BYO_IMAGE##*:}") || die "no digest for the sample image: see the line above"
    [ -n "$BYO_REF" ] || die "no digest for the sample image"   # remote: from the push (finish_builds)
    echo "image $BYO_REF"
    # the quick start opens the profile lookup to container agents (components/quickstart/byo-values.yaml, ADR 0019)
    yq --arg i "$BYO_REF" '.spec.runtime.container.image=$i | .spec.toolProfile="lookup"' examples/agents/echo-a2a/agent.yaml > "$QS_TMP/byo.json"
    $K apply -f "$QS_TMP/byo.json" >/dev/null || die "could not create the echo-go AgentDefinition"
    $K wait agentdefinition/echo-go -n $KAGENT_NS --for=condition=Ready --timeout="$AGENT_WAIT" \
      || { echo "WARN: the echo-go agent is not Ready yet: $K get agentdefinition echo-go -n $KAGENT_NS -o yaml" >&2; QS_NOT_READY=1; $K get agentdefinition echo-go -n $KAGENT_NS -o jsonpath='{.status}' >&2; echo >&2; }
  fi
fi

if [ "${CHECK_NETPOL:-0}" = 1 ]; then   # issue #212: does the network plugin enforce NetworkPolicy? Off by default; REQUIRE_NETPOL=1 turns FAIL and INCONCLUSIVE into an exit status
  echo
  KUBECTL=$K KUBE_CONTEXT=$CTX NETPOL_NAMESPACE="$RELEASE_NS" bash hack/netpol-check.sh || exit 1
fi

log "DONE"
if [ "$REMOTE" = 1 ]; then   # a LoadBalancer on a managed cloud is a public IP, a firewall rule and a charge: say so (read only)
  gw_exposure_check "$K" "$CTX"
fi
if jq -e 'select(.kind=="Deployment" and .metadata.name=="telegram-bridge")' <<<"$RENDERED" >/dev/null; then $K get pods -n $BRIDGE_NS; fi
$K get agent -n $KAGENT_NS
if [ "$QS" = 1 ]; then
  QS_SECS=$(( $(date +%s) - t0 ))
  cat <<EOT

============================================================================
OpenAgentix quick start is up in $((QS_SECS/60)) min $((QS_SECS%60)) s.${QS_NOT_READY:+  (The agent was not Ready yet when the wait ended: see the WARN above.)}

  MODEL: $(qs_model_label "$QS_MODEL")
EOT
  if [ "$QS_MODEL" = stub ]; then cat <<EOT
         The stub is for trying the platform's controls (tool profile, egress, budgets, the gate). It is NOT a language model and its
         answers are canned. For real answers, run the same command with a model:
           ANTHROPIC_API_KEY=sk-ant-... PROFILE=quickstart ./install.sh        (or OPENAI_API_KEY, GOOGLE_API_KEY, MODEL_BASE_URL + MODEL_NAME [+ MODEL_API_KEY],
           MODEL_PROVIDER=ollama MODEL_NAME=<model>  for a local Ollama; see README "Try it in 10 minutes")
EOT
  fi
  cat <<EOT

  Ask the agent (no chat app needed):
    hack/ask.sh quickstart "Look up known vulnerabilities of lodash 4.17.20 (npm)"
EOT
  if [ -n "$CN_DEP" ]; then cat <<EOT
  Open the console:
    $K port-forward -n $CN_NS svc/openagentix-console 8080:8080       then open http://127.0.0.1:8080
    sign-in token (read it yourself; this script does not print it):
    $K get secret -n $CN_NS $CN_TOKEN_S -o jsonpath='{.data.$CN_TOKEN_K}' | base64 -d; echo
EOT
  fi
  cat <<EOT
  Remove everything:
    $(cluster_delete_hint)
============================================================================
EOT
fi
[ -z "${QS_NOT_READY:-}" ] || { echo "ERROR: the quickstart agent did not become Ready" >&2; exit 1; }
