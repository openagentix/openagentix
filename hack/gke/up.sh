#!/usr/bin/env bash
# Make a NEW, throwaway Google Cloud project with a small GKE Standard cluster (NODES) and the quick start images, the way
# the first GKE run of issue 31 was done (docs/diary/guide/install-gke.md). Then run hack/gke/install.sh, and at the end
# hack/gke/down.sh, which deletes the whole project.
#
# It never uses an existing project: the project id is generated (<PROJECT_PREFIX>-<MMDD>-<4 hex>), it stops if that id
# exists, and every later call names the new project. It prints the teardown command before it creates anything.
# It prints no credential, no billing account and no organisation id.
#
# Required (it refuses to start without them):
#   PROJECT_PREFIX    3 to 20 lowercase letters, digits or hyphens, starting with a letter (for example oa-test)
#   ORG_ID            the numeric id of the organisation the project goes under
#   BILLING_ACCOUNT   the billing account to link (XXXXXX-XXXXXX-XXXXXX)
#   MAX_HOURS         1 to 24: the deadline written in the state file and the project label; install.sh refuses after it.
#                     Nothing deletes the project for you at the deadline. Run down.sh.
#   AUTHORIZED_CIDR   the only address range that may reach the cluster's control plane, for example <your IP>/32
# Optional (defaults are those of the first run):
#   REGION=us-central1 ZONE=us-central1-a CLUSTER=oa-gke MACHINE_TYPE=c3-standard-4 SPOT=1 DISK_GB=60 BUDGET_USD=10
#   IMAGE_TAG=gke1 CLUSTER_VERSION=(empty: the rapid channel default) STATE_ROOT=$HOME/.openagentix/gke
#   NODES=1           the number of nodes, 1 to 5 (Spot unless SPOT=0). Three is what a run with two replicas of the gate and the console needs.
#   NODE_LOCAL_DNS=0  1 turns on the NodeLocal DNSCache addon of the cluster (--addons=NodeLocalDNS). It is written to the state file and
#                     hack/gke/install.sh then adds hack/gke/values-nodelocal-dns.yaml by itself (issue #387). Off by default.
#   IMAGES=quickstart (default) Cloud Build makes the four quick start images from the current commit (hack/gke/cloudbuild.yaml)
#   IMAGES=all        Cloud Build makes all nine images the installer can build, from the current commit (hack/gke/cloudbuild-all.yaml), for
#                     a profile or values files that turn on more than the quick start
#   RELEASE_VERSION=vX.Y.Z  no build at all: install.sh uses the signed release images from ghcr.io/openagentix (the installer's
#                     RELEASE_VERSION). Does not go with IMAGES=all or GKE_IMAGES=installer. No Artifact Registry repository, no Cloud Build.
#   GKE_IMAGES=installer  no Cloud Build: hack/gke/install.sh builds and pushes with the installer's IMAGE_REGISTRY
# The mode is written to the state file (IMAGE_MODE, RELEASE_VERSION) and hack/gke/install.sh follows it.
#   BUDGET_TRIES=5 BUDGET_RETRY_DELAY=5  the budget is made seconds after its API is enabled, and the first call can be refused. It is tried up to
#                     BUDGET_TRIES times (1 to 10), waiting BUDGET_RETRY_DELAY seconds (0 to 60) after the first refusal and twice as long after each
#                     next one (never more than 60). If every try is refused, up.sh stops, says the new project is empty, and prints the command
#                     that deletes it. It deletes nothing itself.
#
# Needs: gcloud (logged in, allowed to create projects in the organisation and to link the billing account), git, jq.
# A budget only sends alerts. It does not stop spending. Only down.sh stops it.
set -euo pipefail
cd "$(dirname "$0")/../.."
# shellcheck source=hack/gke/lib.sh
. hack/gke/lib.sh

[ -z "${PROJECT:-}" ] || die "PROJECT is not an input. up.sh always makes a new project and never touches an existing one; unset PROJECT."
for v in PROJECT_PREFIX ORG_ID BILLING_ACCOUNT MAX_HOURS AUTHORIZED_CIDR; do
  [ -n "${!v:-}" ] || die "$v is required (see the header of hack/gke/up.sh). Nothing was changed."
done
[[ "$PROJECT_PREFIX" =~ ^[a-z][a-z0-9-]{1,18}[a-z0-9]$ ]] || die "PROJECT_PREFIX must be 3 to 20 lowercase letters, digits or hyphens, starting with a letter"
[[ "$ORG_ID" =~ ^[0-9]{6,20}$ ]] || die "ORG_ID must be the numeric organisation id"
[[ "$BILLING_ACCOUNT" =~ ^[0-9A-F]{6}-[0-9A-F]{6}-[0-9A-F]{6}$ ]] || die "BILLING_ACCOUNT must look like XXXXXX-XXXXXX-XXXXXX"
[[ "$MAX_HOURS" =~ ^[0-9]+$ ]] && [ "$MAX_HOURS" -ge 1 ] && [ "$MAX_HOURS" -le 24 ] || die "MAX_HOURS must be a whole number from 1 to 24"
[[ "$AUTHORIZED_CIDR" =~ ^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})/([0-9]{1,2})$ ]] || die "AUTHORIZED_CIDR must be an IPv4 range like 192.0.2.10/32"
for o in "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}" "${BASH_REMATCH[4]}"; do [ "$o" -le 255 ] || die "AUTHORIZED_CIDR $AUTHORIZED_CIDR is not an IPv4 address"; done
PFX=${BASH_REMATCH[5]}
[ "$PFX" -le 32 ] || die "AUTHORIZED_CIDR $AUTHORIZED_CIDR has a prefix over 32"
[ "$PFX" -ge 8 ] || die "AUTHORIZED_CIDR $AUTHORIZED_CIDR is too wide (/0 to /7 open the control plane to most of the internet); use your own address, for example <your IP>/32"

REGION=${REGION:-us-central1} ZONE=${ZONE:-us-central1-a} CLUSTER=${CLUSTER:-oa-gke}
MACHINE_TYPE=${MACHINE_TYPE:-c3-standard-4} SPOT=${SPOT:-1} DISK_GB=${DISK_GB:-60} BUDGET_USD=${BUDGET_USD:-10}
IMAGE_TAG=${IMAGE_TAG:-gke1} CLUSTER_VERSION=${CLUSTER_VERSION:-} STATE_ROOT=${STATE_ROOT:-$HOME/.openagentix/gke}
[[ "$REGION" =~ $RE_REGION ]] || die "REGION must look like us-central1"
[[ "$ZONE" =~ $RE_ZONE ]] || die "ZONE must look like us-central1-a"
[[ "$CLUSTER" =~ $RE_CLUSTER ]] || die "CLUSTER must be 2 to 40 lowercase letters, digits or hyphens, starting with a letter"
[[ "$STATE_ROOT" =~ $RE_PATH ]] || die "STATE_ROOT must be an absolute path of letters, digits and . _ / - (no spaces)"
[[ "$MACHINE_TYPE" =~ ^[a-z0-9-]+$ ]] || die "MACHINE_TYPE has characters a machine type cannot have"
[[ "$SPOT" =~ ^[01]$ ]] || die "SPOT must be 0 or 1"
NODE_LOCAL_DNS=${NODE_LOCAL_DNS-0}
[[ "$NODE_LOCAL_DNS" =~ ^[01]$ ]] || die "NODE_LOCAL_DNS must be 0 or 1"
[[ -z "$CLUSTER_VERSION" || "$CLUSTER_VERSION" =~ ^[0-9a-z.-]+$ ]] || die "CLUSTER_VERSION has characters a version cannot have"
[[ "$BUDGET_USD" =~ ^[0-9]+$ ]] || die "BUDGET_USD must be a whole number"
BUDGET_TRIES=${BUDGET_TRIES-5} BUDGET_RETRY_DELAY=${BUDGET_RETRY_DELAY-5}
[[ "$BUDGET_TRIES" =~ ^[0-9]+$ ]] && [ "$BUDGET_TRIES" -ge 1 ] && [ "$BUDGET_TRIES" -le 10 ] || die "BUDGET_TRIES must be a whole number from 1 to 10"
[[ "$BUDGET_RETRY_DELAY" =~ ^[0-9]+$ ]] && [ "$BUDGET_RETRY_DELAY" -le 60 ] || die "BUDGET_RETRY_DELAY must be a whole number of seconds from 0 to 60"
[[ "$DISK_GB" =~ ^[0-9]+$ ]] || die "DISK_GB must be a whole number"
[[ "$IMAGE_TAG" =~ ^[a-zA-Z0-9_.-]+$ ]] || die "IMAGE_TAG has characters a tag cannot have"
NODES=${NODES-1}
[[ "$NODES" =~ ^[1-5]$ ]] || die "NODES must be a whole number from 1 to 5"
GKE_IMAGES=${GKE_IMAGES:-cloudbuild}
case "$GKE_IMAGES" in cloudbuild|installer) ;; *) die "GKE_IMAGES must be cloudbuild (default: up.sh builds the four images with Cloud Build) or installer (hack/gke/install.sh builds and pushes them)";; esac
IMAGES=${IMAGES-quickstart}
case "$IMAGES" in quickstart|all) ;; *) die "IMAGES must be quickstart (default: the four quick start images) or all (all nine images the installer can build)";; esac
RELEASE_VERSION=${RELEASE_VERSION:-}
[[ -z "$RELEASE_VERSION" || "$RELEASE_VERSION" =~ $RE_RELEASE ]] || die "RELEASE_VERSION must look like v0.3.0 or v0.3.0-rc.2"
if [ -n "$RELEASE_VERSION" ] && { [ "$IMAGES" = all ] || [ "$GKE_IMAGES" = installer ]; }; then
  die "RELEASE_VERSION (the signed release images, nothing is built) and IMAGES=all or GKE_IMAGES=installer do not go together; set only one"
fi
if [ "$IMAGES" = all ] && [ "$GKE_IMAGES" = installer ]; then die "IMAGES=all (Cloud Build builds the images) and GKE_IMAGES=installer (install.sh builds them) do not go together; set only one"; fi
if [ -n "$RELEASE_VERSION" ]; then IMAGE_MODE=release
elif [ "$GKE_IMAGES" = installer ]; then IMAGE_MODE=installer
elif [ "$IMAGES" = all ]; then IMAGE_MODE=cloudbuild-all
else IMAGE_MODE=cloudbuild; fi
for c in gcloud git jq; do command -v "$c" >/dev/null || die "$c is not installed"; done

RAND=$(od -An -N2 -tx1 /dev/urandom | tr -d ' \n')
PROJECT="$PROJECT_PREFIX-$(date -u +%m%d)-$RAND"
NOW=$(date -u +%s); DEADLINE=$(( NOW + MAX_HOURS * 3600 ))
DELETE_AFTER=$(date -u -d "@$DEADLINE" +%Y%m%dt%H%Mz 2>/dev/null || date -u -r "$DEADLINE" +%Y%m%dt%H%Mz)
STATE_DIR="$STATE_ROOT/$PROJECT"
REPO="$REGION-docker.pkg.dev/$PROJECT/oa"
KCFG="$STATE_DIR/kubeconfig" VALUES="$STATE_DIR/gke-images.yaml" STATE="$STATE_DIR/state.env"

if gcloud projects describe "$PROJECT" --format='value(projectId)' >/dev/null 2>&1; then
  die "project $PROJECT already exists; up.sh never touches an existing project. Run it again for a new id. Nothing was changed."
fi
mkdir -p "$STATE_DIR"; chmod 700 "$STATE_DIR"
cat > "$STATE" <<EOF
# written by hack/gke/up.sh; read by hack/gke/install.sh and hack/gke/down.sh
PROJECT=$PROJECT
REGION=$REGION
ZONE=$ZONE
CLUSTER=$CLUSTER
CREATED=$NOW
DEADLINE=$DEADLINE
NODES=$NODES
IMAGE_MODE=$IMAGE_MODE
EOF
[ "$NODE_LOCAL_DNS" = 1 ] && echo "NODE_LOCAL_DNS=1" >> "$STATE"
if [ "$IMAGE_MODE" = release ]; then echo "RELEASE_VERSION=$RELEASE_VERSION" >> "$STATE"; else echo "REPO=$REPO" >> "$STATE"; fi
echo "new project: $PROJECT (state: $STATE)"
teardown_line "$STATE" "$DEADLINE"
on_fail(){ echo "up.sh stopped. The project may exist and may cost money:" >&2; teardown_line "$STATE" "$DEADLINE" >&2; }
fail(){ trap - ERR; on_fail; die "$*"; }
trap 'on_fail' ERR
trap 'echo "interrupted" >&2; on_fail; kill "${CPID:-}" 2>/dev/null; exit 130' INT TERM HUP
GLOG="$STATE_DIR/gcloud.log"   # the calls that carry the organisation or billing id write their errors here, not to the terminal


step(){ echo "== $*"; }
step "project (under the organisation, labelled created-by=$GKE_LABEL, delete-after=$DELETE_AFTER)"
gcloud projects create "$PROJECT" --organization="$ORG_ID" --labels="created-by=$GKE_LABEL,delete-after=$DELETE_AFTER" --quiet >/dev/null 2>>"$GLOG" \
  || fail "project create failed (see $GLOG)"
step "billing link"
gcloud billing projects link "$PROJECT" --billing-account="$BILLING_ACCOUNT" >/dev/null 2>>"$GLOG" || fail "billing link failed (see $GLOG)"
step "APIs"
if [ "$IMAGE_MODE" = release ]; then APIS=(container.googleapis.com compute.googleapis.com billingbudgets.googleapis.com)   # no build, no registry
else APIS=(container.googleapis.com compute.googleapis.com artifactregistry.googleapis.com cloudbuild.googleapis.com billingbudgets.googleapis.com); fi
gcloud services enable "${APIS[@]}" --project="$PROJECT" >/dev/null
step "budget alert: $BUDGET_USD USD (alerts only; it does not stop spending)"
# --billing-project: without it gcloud bills the budget API call to whatever quota project is configured, often another project
# The budget API was enabled seconds ago and the first call is often refused (issue #388): try again, waiting longer each time, a bounded number of times.
budget_try=1; budget_wait=$BUDGET_RETRY_DELAY
until gcloud billing budgets create --billing-account="$BILLING_ACCOUNT" --display-name="$PROJECT" --budget-amount="${BUDGET_USD}USD" \
  --filter-projects="projects/$PROJECT" --threshold-rule=percent=0.5 --threshold-rule=percent=0.9 --threshold-rule=percent=1.0 \
  --threshold-rule=percent=1.0,basis=forecasted-spend --billing-project="$PROJECT" >/dev/null 2>>"$GLOG"; do
  if [ "$budget_try" -ge "$BUDGET_TRIES" ]; then
    trap - ERR
    echo "up.sh stopped: the budget was refused $BUDGET_TRIES times (the error is in $GLOG)." >&2
    echo "The new project $PROJECT is empty: it has no cluster and no images, only the billing link and the enabled APIs. Nothing was deleted." >&2
    echo "To delete it: hack/gke/down.sh $STATE" >&2
    teardown_line "$STATE" "$DEADLINE" >&2
    exit 1
  fi
  echo "budget create was refused (try $budget_try of $BUDGET_TRIES); a new project can need a minute after its API is enabled. Waiting ${budget_wait}s, then trying again."
  sleep "$budget_wait"
  budget_try=$((budget_try + 1)); budget_wait=$((budget_wait * 2)); [ "$budget_wait" -le 60 ] || budget_wait=60
done
step "IAM: grants for the default compute service account (Cloud Build and the nodes use it in a new project)"
NUM=$(gcloud projects describe "$PROJECT" --format='value(projectNumber)')
[[ "$NUM" =~ ^[0-9]+$ ]] || fail "could not read the project number"
SA="$NUM-compute@developer.gserviceaccount.com"
# storage.objectViewer: Cloud Build reads its source bucket (403 without it); artifactregistry.writer: push the images;
# logging.logWriter: build logs; container.defaultNodeServiceAccount: what GKE nodes need (also pulls from the repository)
ROLES=(roles/storage.objectViewer roles/artifactregistry.writer roles/logging.logWriter roles/container.defaultNodeServiceAccount)
[ "$IMAGE_MODE" != release ] || ROLES=(roles/container.defaultNodeServiceAccount)   # release images: nothing is built or pushed, only the nodes need a role
for role in "${ROLES[@]}"; do
  gcloud projects add-iam-policy-binding "$PROJECT" --member="serviceAccount:$SA" --role="$role" --condition=None --quiet >/dev/null
done
if [ "$IMAGE_MODE" != release ]; then
  step "Artifact Registry repository oa in $REGION"
  gcloud artifacts repositories create oa --repository-format=docker --location="$REGION" --project="$PROJECT" --quiet >/dev/null
fi

step "cluster create in the background (log: $STATE_DIR/cluster-create.log)"
SPOT_FLAG=(); [ "$SPOT" = 1 ] && SPOT_FLAG=(--spot)
DNS_FLAG=(); [ "$NODE_LOCAL_DNS" = 1 ] && DNS_FLAG=(--addons=NodeLocalDNS)
VER_FLAG=(); [ -n "$CLUSTER_VERSION" ] && VER_FLAG=(--cluster-version="$CLUSTER_VERSION")
( KUBECONFIG="$KCFG" gcloud container clusters create "$CLUSTER" --project="$PROJECT" --zone="$ZONE" --release-channel=rapid ${VER_FLAG[@]+"${VER_FLAG[@]}"} \
    --machine-type="$MACHINE_TYPE" --num-nodes="$NODES" ${SPOT_FLAG[@]+"${SPOT_FLAG[@]}"} ${DNS_FLAG[@]+"${DNS_FLAG[@]}"} --image-type=COS_CONTAINERD --enable-dataplane-v2 \
    --disk-type=pd-balanced --disk-size="$DISK_GB" --enable-master-authorized-networks --master-authorized-networks="$AUTHORIZED_CIDR" \
    --no-enable-managed-prometheus --labels="created-by=$GKE_LABEL" --quiet > "$STATE_DIR/cluster-create.log" 2>&1 ) &
CPID=$!

if [ "$IMAGE_MODE" = cloudbuild ] || [ "$IMAGE_MODE" = cloudbuild-all ]; then
  SRC=(services/a2a-gate services/stub-model services/control-plane services/console console .dockerignore); BUILD_CFG=hack/gke/cloudbuild.yaml; NIMG=four
  if [ "$IMAGE_MODE" = cloudbuild-all ]; then SRC+=(bridges/telegram tools/a2a-call services/kb services/notify services/diagnostics); BUILD_CFG=hack/gke/cloudbuild-all.yaml; NIMG=nine; fi
  step "Cloud Build: $NIMG images for linux/amd64, pushed to $REPO with tag $IMAGE_TAG (log: $STATE_DIR/build.log)"
  # Only the committed files the images need travel (git archive of HEAD): no local .env, no uncommitted change.
  git archive --format=tar.gz -o "$STATE_DIR/source.tgz" HEAD -- "${SRC[@]}"
  B0=$(date +%s)
  if ! gcloud builds submit "$STATE_DIR/source.tgz" --project="$PROJECT" --config="$BUILD_CFG" \
        --substitutions="_REPO=$REPO,_TAG=$IMAGE_TAG" > "$STATE_DIR/build.log" 2>&1; then
    wait "$CPID" || true
    fail "Cloud Build failed (see $STATE_DIR/build.log)"
  fi
  echo "   images built and pushed in $(( $(date +%s) - B0 )) s"
  rm -f "$STATE_DIR/source.tgz"
elif [ "$IMAGE_MODE" = release ]; then
  echo "== no Cloud Build (RELEASE_VERSION=$RELEASE_VERSION): hack/gke/install.sh installs the signed release images from ghcr.io/openagentix"
else
  echo "== no Cloud Build (GKE_IMAGES=installer): hack/gke/install.sh builds and pushes the images with IMAGE_REGISTRY=$REPO"
fi

step "waiting for the cluster"
if ! wait "$CPID"; then fail "cluster create failed (see $STATE_DIR/cluster-create.log)"; fi
echo "   cluster ready $(( $(date +%s) - NOW )) s after the start"
KUBECONFIG="$KCFG" gcloud container clusters get-credentials "$CLUSTER" --zone="$ZONE" --project="$PROJECT" >/dev/null 2>&1
chmod 600 "$KCFG" 2>/dev/null || true

if [ "$IMAGE_MODE" = cloudbuild ] || [ "$IMAGE_MODE" = cloudbuild-all ]; then
cat > "$VALUES" <<EOF
# written by hack/gke/up.sh: the images from Artifact Registry instead of local builds
governance:
  a2a:
    image: {repository: $REPO/a2a-gate, tag: "$IMAGE_TAG"}
gateway:
  stubModel:
    image: {repository: $REPO/stub-model, tag: "$IMAGE_TAG"}
controlPlane:
  image: {repository: $REPO/control-plane, tag: "$IMAGE_TAG"}
console:
  image: {repository: $REPO/console, tag: "$IMAGE_TAG"}
EOF
fi
if [ "$IMAGE_MODE" = cloudbuild-all ]; then
cat >> "$VALUES" <<EOF
# IMAGES=all: the five more images the installer can build (named as the installer names them: the last part of the source directory)
bridge:
  image: {repository: $REPO/telegram, tag: "$IMAGE_TAG"}
scheduling:
  image: {repository: $REPO/a2a-call, tag: "$IMAGE_TAG"}
knowledge:
  kb:
    image: {repository: $REPO/kb, tag: "$IMAGE_TAG"}
notify:
  image: {repository: $REPO/notify, tag: "$IMAGE_TAG"}
diagnostics:
  image: {repository: $REPO/diagnostics, tag: "$IMAGE_TAG"}
EOF
fi
trap - ERR
echo
echo "next: hack/gke/install.sh $STATE"
teardown_line "$STATE" "$DEADLINE"
