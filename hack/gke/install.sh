#!/usr/bin/env bash
# Install the quick start on the cluster that hack/gke/up.sh made, with the settings of the first GKE run (issue 31):
#   hack/gke/install.sh <state file>
# It uses the separate kubeconfig of the run (never your default one), refuses after the deadline in the state file,
# sets SET_DEFAULT_STORAGECLASS=standard-rwo when the cluster has no default StorageClass, so the installer marks it (a new
# GKE cluster had none in the first run; GKE_KEEP_STORAGECLASS=1 skips that), then runs ./install.sh with:
#   CLUSTER_TYPE=remote PROFILE=quickstart NODE_SETTINGS empty (no node settings DaemonSet, issue #184) SKIP_SKILL=1 and the four SKIP_*_IMAGE=1, because the
#   images come from Artifact Registry through the values file up.sh wrote (built by Cloud Build).
#   GKE_IMAGES=installer instead lets ./install.sh build and push them itself (IMAGE_REGISTRY=<the run's repository>, ADR 0022):
#   no SKIP_*_IMAGE and no image values file; docker must be logged in to the repository. Not run on GKE yet.
# NODE_SETTINGS and other installer variables you set are passed on. The default is none: no privileged node settings DaemonSet (issue #184; the quick start
# was Ready with the same smoke result without it on GKE Standard with Dataplane V2, one cluster). NODE_SETTINGS=daemonset asks for it.
# The image mode is the one up.sh wrote to the state file (IMAGE_MODE): cloudbuild (four images), cloudbuild-all (nine images, IMAGES=all),
# installer (GKE_IMAGES=installer) or release (RELEASE_VERSION=vX.Y.Z: the signed ghcr.io/openagentix images, nothing built, no image values file).
# Optional inputs:
#   PROFILE=quickstart (default) or minimal.
#   VALUES_FILE="a.yaml b.yaml"  more values files for the chart, space separated, paths of letters, digits and . _ / - that exist, relative to the
#       repository root or absolute. They come after the image values file, in this order. Example: hack/gke/values-two-replicas.yaml
#       (two replicas of the gate and the console, the audit key required, streaming Playground). Helm replaces the release values on every
#       run, so give the same list each time.
#   ANTHROPIC_API_KEY_FILE=/abs/path  a file with the model key (mode 600 or stricter, a regular file, not a link). The script reads it and puts
#       the key in the environment of ./install.sh only: never in an argument, the state file, a log or the terminal. Without it the stub model
#       answers. It does not go with ANTHROPIC_API_KEY set in your environment (one source only).
set -euo pipefail
cd "$(dirname "$0")/../.."
# shellcheck source=hack/gke/lib.sh
. hack/gke/lib.sh
[ $# -eq 1 ] || die "usage: hack/gke/install.sh <state file written by hack/gke/up.sh>"
ENV_RELEASE_VERSION=${RELEASE_VERSION:-}
read_state "$1"
STATE=$STATE_DIR/$(basename "$1")
if [ -n "$ENV_RELEASE_VERSION" ] && [ "$ENV_RELEASE_VERSION" != "$RELEASE_VERSION" ]; then
  die "RELEASE_VERSION in your environment is not the one of this run (the state file decides: ${RELEASE_VERSION:-none}); the images were chosen in up.sh"
fi
[ -z "$DELETED_AT" ] || die "project $PROJECT was deleted (state file says so)"
if [ "$(date -u +%s)" -ge "$DEADLINE" ]; then
  echo "ERROR: the deadline of this run ($(utc "$DEADLINE")) has passed. Delete the project:" >&2
  teardown_line "$STATE" "$DEADLINE" >&2
  exit 1
fi
command -v gcloud >/dev/null || die "gcloud is not installed"

# Inputs checked before the project is read or anything runs.
PROFILE=${PROFILE-quickstart}
case "$PROFILE" in quickstart|minimal) ;; *) die "PROFILE must be quickstart (default) or minimal";; esac
MODE=$IMAGE_MODE
if [ -n "${GKE_IMAGES:-}" ]; then   # an older way to ask for the installer's own build; the state file's mode wins for release
  case "$GKE_IMAGES" in
    cloudbuild) ;;
    installer) [ "$MODE" != release ] || die "this run uses the release images (RELEASE_VERSION=$RELEASE_VERSION); GKE_IMAGES=installer does not go with it"; MODE=installer;;
    *) die "GKE_IMAGES must be cloudbuild (default: the images up.sh built) or installer (IMAGE_REGISTRY: install.sh builds and pushes)";;
  esac
fi
USER_VALUES=()
if [ -n "${VALUES_FILE:-}" ]; then
  read -r -a vf <<<"$VALUES_FILE"
  for f in "${vf[@]}"; do
    [[ "$f" =~ ^[A-Za-z0-9._/-]+$ ]] || die "VALUES_FILE entry '$f' has characters the script does not accept (letters, digits and . _ / - only; separate files with a space)"
    case "/$f/" in */../*) die "VALUES_FILE entry '$f' has a '..' part";; esac
    [ -f "$f" ] || die "VALUES_FILE entry '$f' is not a file (paths are relative to the repository root)"
    USER_VALUES+=("$f")
  done
fi
# NodeLocal DNSCache (issue #387): the state file says the addon is on, so the values file with the DNS selector rule is added by itself, first in the
# list of user files and only once. The chart's own DNS rules do not admit the cache pods.
if [ "$NODE_LOCAL_DNS" = 1 ]; then
  NLV=hack/gke/values-nodelocal-dns.yaml
  [ -f "$NLV" ] || die "$NLV is missing"
  NEW=("$NLV"); for f in ${USER_VALUES[@]+"${USER_VALUES[@]}"}; do [ "$f" = "$NLV" ] || NEW+=("$f"); done
  USER_VALUES=("${NEW[@]}")
  echo "== NodeLocal DNSCache is on in this run: adding $NLV"
fi
MODEL_KEY=""
if [ -n "${ANTHROPIC_API_KEY_FILE:-}" ]; then
  [ -z "${ANTHROPIC_API_KEY:-}" ] || die "ANTHROPIC_API_KEY_FILE and ANTHROPIC_API_KEY are both set; use one"
  KF=$ANTHROPIC_API_KEY_FILE
  [[ "$KF" =~ $RE_PATH ]] || die "ANTHROPIC_API_KEY_FILE must be an absolute path of letters, digits and . _ / - (no spaces)"
  [ ! -L "$KF" ] || die "ANTHROPIC_API_KEY_FILE is a symbolic link; give the real file"
  [ -f "$KF" ] || die "ANTHROPIC_API_KEY_FILE is not a file"
  KMODE=$(stat -c %a "$KF" 2>/dev/null || stat -f %Lp "$KF")
  [[ "$KMODE" =~ ^[0-7]+$ ]] || die "cannot read the mode of ANTHROPIC_API_KEY_FILE"
  [ $(( 8#$KMODE & 8#077 )) -eq 0 ] || die "ANTHROPIC_API_KEY_FILE has mode $KMODE; it must be 600 or stricter (chmod 600 <file>). Nothing was read."
  MODEL_KEY=$(tr -d '\r\n' < "$KF")
  [ -n "$MODEL_KEY" ] || die "ANTHROPIC_API_KEY_FILE is empty"
fi
project_is_ours || die "project $PROJECT does not carry created-by=$GKE_LABEL (or cannot be read); hack/gke/install.sh installs only into a project up.sh made"
[ -f "$KUBECONFIG_FILE" ] || die "no kubeconfig at $KUBECONFIG_FILE (up.sh did not finish?)"
export KUBECONFIG=$KUBECONFIG_FILE
CTX="gke_${PROJECT}_${ZONE}_${CLUSTER}"
teardown_line "$STATE" "$DEADLINE"

SC=$(kubectl --context="$CTX" get storageclass -o json 2>/dev/null || true)
DEF=$(jq -r '[.items[]? | select(.metadata.annotations["storageclass.kubernetes.io/is-default-class"] == "true") | .metadata.name] | first // empty' <<<"$SC" 2>/dev/null || true)
if [ -z "$DEF" ] && [ "${GKE_KEEP_STORAGECLASS:-0}" != 1 ]; then
  if jq -e '.items[]? | select(.metadata.name == "standard-rwo")' <<<"$SC" >/dev/null 2>&1; then
    echo "== no default StorageClass: the installer will mark standard-rwo (SET_DEFAULT_STORAGECLASS=standard-rwo; GKE_KEEP_STORAGECLASS=1 skips this)"
    export SET_DEFAULT_STORAGECLASS=standard-rwo
  else
    echo "WARN: no default StorageClass and no standard-rwo; the preflight will stop the install" >&2
  fi
fi

NS=${NODE_SETTINGS:-none}; [ "$NS" = none ] && NS=""   # none (the default, issue #184): the installer skips the node settings; daemonset opts in
export CLUSTER_TYPE=remote KUBE_CONTEXT="$CTX" PROFILE NODE_SETTINGS="$NS" SKIP_SKILL=1
UV=${USER_VALUES[*]:-}
case "$MODE" in
  cloudbuild) export SKIP_A2A_GATE_IMAGE=1 SKIP_STUB_MODEL_IMAGE=1 SKIP_CONTROL_PLANE_IMAGE=1 SKIP_CONSOLE_IMAGE=1 \
                VALUES_FILE="$VALUES_FILE_GKE${UV:+ $UV}";;
  # IMAGES=all: Cloud Build made all nine; the values file names each, and none is built here
  cloudbuild-all) export SKIP_A2A_GATE_IMAGE=1 SKIP_STUB_MODEL_IMAGE=1 SKIP_CONTROL_PLANE_IMAGE=1 SKIP_CONSOLE_IMAGE=1 SKIP_BRIDGE_IMAGE=1 \
                SKIP_A2A_CALL_IMAGE=1 SKIP_KB_IMAGE=1 SKIP_NOTIFY_IMAGE=1 SKIP_DIAGNOSTICS_IMAGE=1 \
                VALUES_FILE="$VALUES_FILE_GKE${UV:+ $UV}";;
  # RELEASE_VERSION: the installer pulls ghcr.io/openagentix/<name>:X.Y.Z on the nodes and builds nothing; no IMAGE_REGISTRY, no image values
  release) export RELEASE_VERSION; if [ -n "$UV" ]; then export VALUES_FILE="$UV"; else unset VALUES_FILE; fi;;
  # the installer builds with docker buildx on this machine and pushes to the run's repository (ADR 0022); log in first:
  # gcloud auth configure-docker <region>-docker.pkg.dev. On Apple silicon the amd64 build is slow (emulation).
  installer) export IMAGE_REGISTRY="$REPO" IMAGE_PLATFORM=linux/amd64
             [ -z "$UV" ] || export VALUES_FILE="$UV";;
  *) die "unknown image mode '$MODE' in the state file";;
esac
if [ -n "$MODEL_KEY" ]; then
  export ANTHROPIC_API_KEY=$MODEL_KEY   # this process and ./install.sh only; the installer takes the key from the environment and never prints it
  echo "== model key read from ANTHROPIC_API_KEY_FILE (the value is not shown): a real model answers"
else
  echo "== model: the stub model (no key given)"
fi
unset MODEL_KEY
echo "== ./install.sh on $CTX (profile $PROFILE, images: $MODE, NODE_SETTINGS=${NODE_SETTINGS:-none})"
exec "${OA_INSTALL_SH:-./install.sh}"   # OA_INSTALL_SH exists for the offline tests
