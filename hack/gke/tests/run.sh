#!/usr/bin/env bash
# Offline tests of hack/gke/up.sh, install.sh and down.sh with a fake `gcloud` and `kubectl` (no cloud call, no cluster).
# They check what each script refuses, the order (teardown printed before anything is created), the exact gcloud calls,
# the files written, and that no billing account or organisation id is printed.
set -u
cd "$(dirname "$0")/../../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
mkdir -p "$D/bin"
# gcloud: every call is recorded in calls and echoed as "FAKE gcloud ..." on stderr, so the output shows the order.
# `projects describe` fails until `projects create` ran (FAKE_EXISTS=1: it exists from the start); it then answers the
# number, the label and the state that the --format asks for. FAKE_LABEL overrides the label, FAKE_CLUSTER_FAIL=1 fails the create.
cat > "$D/bin/gcloud" <<EOS
#!/usr/bin/env bash
echo "gcloud \$*" >> "$D/calls"
echo "FAKE gcloud \$1 \$2" >&2
case "\$*" in
  "projects describe "*)
    [ -f "$D/created" ] || [ "\${FAKE_EXISTS:-0}" = 1 ] || exit 1
    case "\$*" in
      *projectNumber*) echo 123456789012;;
      *labels.created-by*) echo "\${FAKE_LABEL-openagentix-gke-up}";;
      *lifecycleState*) if [ -f "$D/deleted" ]; then echo DELETE_REQUESTED; else echo ACTIVE; fi;;
    esac;;
  "projects create "*) touch "$D/created"; ls "$D"/state/*/state.env >/dev/null 2>&1 && touch "$D/state-before-create";;
  "billing projects link "*) if [ "\${FAKE_LINK_FAIL:-0}" = 1 ]; then echo "ERROR: (gcloud) cannot link \$*" >&2; exit 1; fi;;
  "billing budgets create "*) bn=\$(( \$(cat "$D/budget-n" 2>/dev/null || echo 0) + 1 )); echo "\$bn" > "$D/budget-n"
    if [ "\$bn" -le "\${FAKE_BUDGET_FAILS:-0}" ]; then echo "ERROR: (gcloud.billing.budgets.create) PERMISSION_DENIED: the caller does not have permission (billing account 0A0A0A-1B1B1B-2C2C2C)" >&2; exit 1; fi;;
  "projects delete "*) [ "\${FAKE_DELETE_NOOP:-0}" = 1 ] || touch "$D/deleted";;
  "container clusters create "*) [ "\${FAKE_CLUSTER_FAIL:-0}" = 1 ] && exit 1;;
  "container clusters get-credentials "*) [ -n "\${KUBECONFIG:-}" ] && touch "\$KUBECONFIG";;
esac
exit 0
EOS
# kubectl: storage classes from FAKE_SC (a JSON file); patch is recorded
cat > "$D/bin/kubectl" <<EOS
#!/usr/bin/env bash
echo "kubectl \$*" >> "$D/calls"
case "\$*" in *"get storageclass"*) cat "\${FAKE_SC:-/dev/null}";; esac
exit 0
EOS
cat > "$D/fake-install.sh" <<EOS
#!/usr/bin/env bash
env | grep -E '^(CLUSTER_TYPE|PROFILE|KUBE_CONTEXT|KUBECONFIG|NODE_SETTINGS|SET_DEFAULT_STORAGECLASS|SKIP_[A-Z0-9_]+|VALUES_FILE|IMAGE_[A-Z]+|RELEASE_VERSION)=' | sort > "$D/install-env"
# the key is checked, never written: yes when it equals what the test expects, no when it is set and different, none when unset
if [ -z "\${ANTHROPIC_API_KEY+x}" ]; then echo none > "$D/key-seen"; elif [ "\$ANTHROPIC_API_KEY" = "\${FAKE_EXPECT_KEY:-}" ]; then echo yes > "$D/key-seen"; else echo no > "$D/key-seen"; fi
echo "\$*" > "$D/install-args"
EOS
# sleep: recorded, never waits (the budget retry of up.sh sleeps between tries)
cat > "$D/bin/sleep" <<EOS
#!/usr/bin/env bash
echo "\$*" >> "$D/sleeps"
EOS
chmod +x "$D/bin/"* "$D/fake-install.sh"
calls(){ cat "$D/calls" 2>/dev/null; }
verbs(){ calls | awk '{print $2,$3}' | sort | tr '\n' ';'; }   # the first two words of every gcloud call, sorted (the cluster create and the build run at the same time)
mode(){ stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1"; }   # GNU stat first, then BSD stat
reset(){ : > "$D/calls"; : > "$D/sleeps"; rm -f "$D/created" "$D/deleted" "$D/state-before-create" "$D/budget-n"; }
BA=0A0A0A-1B1B1B-2C2C2C; ORG=987654321098
OK_ENV=(PROJECT_PREFIX=oa-test "ORG_ID=$ORG" "BILLING_ACCOUNT=$BA" MAX_HOURS=2 AUTHORIZED_CIDR=192.0.2.10/32)
# up <VAR=value>...: up.sh with only these variables and the fakes first on PATH; prints its output and exit=<code>
up(){ reset; env -i PATH="$D/bin:$PATH" HOME="$D/home" STATE_ROOT="$D/state" "$@" bash hack/gke/up.sh 2>&1; echo "exit=$?"; }

echo "# up.sh refuses without the four required inputs and the CIDR, before any call"
for v in PROJECT_PREFIX ORG_ID BILLING_ACCOUNT MAX_HOURS AUTHORIZED_CIDR; do
  args=(); for a in "${OK_ENV[@]}"; do [ "${a%%=*}" = "$v" ] || args+=("$a"); done
  OUT=$(up "${args[@]}")
  t "no $v: refused, names it" "$(grep -c "ERROR: .*$v" <<<"$OUT")/$(grep -c '^exit=1$' <<<"$OUT")" 1/1
  t "no $v: no gcloud call" "$(calls)" ""
done
OUT=$(up PROJECT_PREFIX=Bad_Prefix ORG_ID=$ORG BILLING_ACCOUNT=$BA MAX_HOURS=2 AUTHORIZED_CIDR=192.0.2.10/32)
t "bad prefix refused" "$(grep -c '^exit=1$' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
OUT=$(up PROJECT_PREFIX=oa-test ORG_ID=$ORG BILLING_ACCOUNT=$BA MAX_HOURS=48 AUTHORIZED_CIDR=192.0.2.10/32)
t "MAX_HOURS over 24 refused" "$(grep -c '^exit=1$' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
OUT=$(up PROJECT_PREFIX=oa-test ORG_ID=$ORG BILLING_ACCOUNT=$BA MAX_HOURS=2 AUTHORIZED_CIDR=0.0.0.0/0)
t "an open control plane (0.0.0.0/0) refused" "$(grep -c '^exit=1$' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
OUT=$(up PROJECT_PREFIX=oa-test ORG_ID=12ab BILLING_ACCOUNT=$BA MAX_HOURS=2 AUTHORIZED_CIDR=192.0.2.10/32)
t "non-numeric ORG_ID refused" "$(grep -c '^exit=1$' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
for cidr in 1.2.3.4/0 10.0.0.0/7 300.1.1.1/32 192.0.2.10; do
  OUT=$(up PROJECT_PREFIX=oa-test "ORG_ID=$ORG" "BILLING_ACCOUNT=$BA" MAX_HOURS=2 AUTHORIZED_CIDR=$cidr)
  t "AUTHORIZED_CIDR $cidr refused" "$(grep -c '^exit=1$' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
done
for bad in CLUSTER=Bad_Name "CLUSTER=$(printf 'a%.0s' $(seq 1 45))" ZONE=us-central1 REGION=US "STATE_ROOT=$D/with space" STATE_ROOT=relative/path; do
  OUT=$(up "${OK_ENV[@]}" "$bad")
  t "bad ${bad%%=*} refused before any call" "$(grep -c '^exit=1$' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
done
OUT=$(up PROJECT=existing-one "${OK_ENV[@]}")
t "PROJECT is not an input (never an existing project)" "$(grep -c 'ERROR: .*PROJECT is not an input' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0

echo "# up.sh never touches a project that exists"
OUT=$(up FAKE_EXISTS=1 "${OK_ENV[@]}")
t "existing project id: refused" "$(grep -c 'already exists' <<<"$OUT")/$(grep -c '^exit=1$' <<<"$OUT")" 1/1
t "existing project id: nothing created or changed" "$(calls | grep -cvE '^gcloud projects describe ')" 0
t "existing project id: no state file left" "$(find "$D/state" -name state.env 2>/dev/null | wc -l | tr -d " ")" 0

echo "# up.sh: the whole run"
OUT=$(up "${OK_ENV[@]}")
t "exit 0" "$(grep -c '^exit=0$' <<<"$OUT")" 1
STATE=$(find "$D/state" -name state.env | head -1)
t "state file written" "$([ -f "$STATE" ] && echo yes)" yes
P=$(sed -n 's/^PROJECT=//p' "$STATE")
t "project id: prefix, date, random part, at most 30 characters" "$(grep -cE '^oa-test-[0-9]{4}-[0-9a-f]{4}$' <<<"$P")/$([ ${#P} -le 30 ] && echo short)" 1/short
td=$(grep -n "hack/gke/down.sh $STATE" <<<"$OUT" | head -1 | cut -d: -f1)
first=$(grep -n '^== project' <<<"$OUT" | head -1 | cut -d: -f1)
t "teardown command printed before anything is created" "$([ -n "$td" ] && [ -n "$first" ] && [ "$td" -lt "$first" ] && echo yes)" yes
t "state file (for down.sh) written before the project create" "$([ -f "$D/state-before-create" ] && echo yes)" yes
t "no billing account in the output" "$(grep -c "$BA" <<<"$OUT")" 0
t "no organisation id in the output" "$(grep -c "$ORG" <<<"$OUT")" 0
t "no billing account in the state file" "$(grep -c "$BA" "$STATE")" 0
t "state directory is private (700)" "$(mode "$(dirname "$STATE")")" 700
c(){ calls | grep -c -- "$1"; }
t "project created under the organisation, with the label" "$(c "^gcloud projects create $P --organization=$ORG --labels=created-by=openagentix-gke-up,delete-after=")" 1
t "billing linked" "$(c "^gcloud billing projects link $P --billing-account=$BA")" 1
t "APIs enabled" "$(c "^gcloud services enable container.googleapis.com compute.googleapis.com artifactregistry.googleapis.com cloudbuild.googleapis.com billingbudgets.googleapis.com --project=$P")" 1
t "budget on this project, quota billed to it" "$(calls | grep '^gcloud billing budgets create ' | grep -- "--filter-projects=projects/$P" | grep -- "--billing-project=$P" | grep -c -- '--budget-amount=10USD')" 1
for r in roles/storage.objectViewer roles/artifactregistry.writer roles/logging.logWriter roles/container.defaultNodeServiceAccount; do
  t "grant $r to the default compute service account" "$(c "^gcloud projects add-iam-policy-binding $P --member=serviceAccount:123456789012-compute@developer.gserviceaccount.com --role=$r ")" 1
done
t "Artifact Registry repository" "$(c "^gcloud artifacts repositories create oa --repository-format=docker --location=us-central1 --project=$P")" 1
CC=$(calls | grep '^gcloud container clusters create ')
for f in "--project=$P" --zone=us-central1-a --release-channel=rapid --machine-type=c3-standard-4 --num-nodes=1 --spot --image-type=COS_CONTAINERD \
         --enable-dataplane-v2 --disk-type=pd-balanced --disk-size=60 --enable-master-authorized-networks --master-authorized-networks=192.0.2.10/32 \
         --no-enable-managed-prometheus; do
  t "cluster create has $f" "$(grep -c -- " $f\( \|$\)" <<<"$CC")" 1
done
t "Cloud Build with the recipe and the repository path" "$(calls | grep '^gcloud builds submit ' | grep -- '--config=hack/gke/cloudbuild.yaml' | grep -c -- "--substitutions=_REPO=us-central1-docker.pkg.dev/$P/oa,_TAG=gke1")" 1
t "Cloud Build starts before the cluster create returns (both started)" "$(c '^gcloud builds submit ')/$(c '^gcloud container clusters create ')" 1/1
t "credentials fetched into the separate kubeconfig" "$(c "^gcloud container clusters get-credentials oa-gke --zone=us-central1-a --project=$P")" 1
t "kubeconfig is private (600)" "$(mode "$(dirname "$STATE")/kubeconfig")" 600
V="$(dirname "$STATE")/gke-images.yaml"
t "state file names no file path (paths come from its own directory)" "$(grep -cE '^(KUBECONFIG|VALUES_FILE)=' "$STATE")" 0
for k in .governance.a2a.image .gateway.stubModel.image .controlPlane.image .console.image; do
  t "values: $k from Artifact Registry, tag gke1" "$(yq -r "$k | .repository + \":\" + .tag" "$V" | grep -cE "^us-central1-docker.pkg.dev/$P/oa/[a-z0-9-]+:gke1$")" 1
done
t "next step printed" "$(grep -c "hack/gke/install.sh $STATE" <<<"$OUT")" 1
OUT=$(up GKE_IMAGES=installer "${OK_ENV[@]}")
t "GKE_IMAGES=installer: up.sh exit 0, no Cloud Build, cluster still created" "$(grep -c '^exit=0$' <<<"$OUT")/$(calls | grep -c '^gcloud builds submit ')/$(calls | grep -c '^gcloud container clusters create ')" 1/0/1
OUT=$(up GKE_IMAGES=bogus "${OK_ENV[@]}")
t "GKE_IMAGES=bogus: up.sh refuses before any call" "$(grep -c 'GKE_IMAGES must be' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
echo "# up.sh: the budget is created seconds after its API is enabled and can be refused (issue #388)"
OUT=$(up FAKE_BUDGET_FAILS=2 "${OK_ENV[@]}")
t "two refusals, then success: exit 0, three budget calls, the rest of the run follows" "$(grep -c '^exit=0$' <<<"$OUT")/$(calls | grep -c '^gcloud billing budgets create ')/$(calls | grep -c '^gcloud container clusters create ')" 1/3/1
t "waits 5 then 10 seconds, and says it is retrying" "$(tr '\n' ' ' < "$D/sleeps")/$(grep -c 'trying again' <<<"$OUT")" "5 10 /2"
t "the gcloud error text (it can carry the billing account) is not printed" "$(grep -c "$BA" <<<"$OUT")" 0
OUT=$(up FAKE_BUDGET_FAILS=99 "${OK_ENV[@]}")
SF=$(sed -n 's/^To delete it: hack\/gke\/down.sh //p' <<<"$OUT")
t "always refused: five tries, waits 5 10 20 40, then exit 1" "$(calls | grep -c '^gcloud billing budgets create ')/$(tr '\n' ' ' < "$D/sleeps")/$(grep -c '^exit=1$' <<<"$OUT")" "5/5 10 20 40 /1"
t "it says the new project is empty, names it, and prints the command that deletes it" "$(grep -c 'is empty' <<<"$OUT")/$([ -f "$SF" ] && grep -c '^PROJECT=oa-test-' "$SF")" 1/1
t "it does not delete the project and goes no further (no cluster, no build)" "$(calls | grep -c '^gcloud projects delete ')/$(calls | grep -c '^gcloud container clusters create \|^gcloud builds submit ')" 0/0
t "no billing account and no organisation id in the output" "$(grep -c "$BA\|$ORG" <<<"$OUT")" 0
OUT=$(up FAKE_BUDGET_FAILS=99 BUDGET_TRIES=2 BUDGET_RETRY_DELAY=1 "${OK_ENV[@]}")
t "BUDGET_TRIES=2 BUDGET_RETRY_DELAY=1: two calls, one wait of 1 second" "$(calls | grep -c '^gcloud billing budgets create ')/$(tr '\n' ' ' < "$D/sleeps")" "2/1 "
OUT=$(up FAKE_BUDGET_FAILS=99 BUDGET_TRIES=8 BUDGET_RETRY_DELAY=20 "${OK_ENV[@]}")
t "the wait doubles but never passes 60 seconds" "$(tr '\n' ' ' < "$D/sleeps")" "20 40 60 60 60 60 60 "
for bad in BUDGET_TRIES=0 BUDGET_TRIES=11 BUDGET_TRIES=x BUDGET_RETRY_DELAY=-1 BUDGET_RETRY_DELAY=61 BUDGET_RETRY_DELAY=x; do
  OUT=$(up "$bad" "${OK_ENV[@]}")
  t "$bad refused before any call" "$(grep -c "${bad%%=*}" <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
done
OUT=$(up "${OK_ENV[@]}")
t "no refusal: one budget call, no wait" "$(calls | grep -c '^gcloud billing budgets create ')/$(wc -l < "$D/sleeps" | tr -d ' ')" 1/0

echo "# up.sh: NODES"
for n in 0 6 abc 2.5 -1; do
  OUT=$(up NODES=$n "${OK_ENV[@]}")
  t "NODES=$n refused before any call" "$(grep -c 'NODES must be' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
done
for n in 1 3 5; do
  OUT=$(up NODES=$n "${OK_ENV[@]}")
  t "NODES=$n: exit 0, --num-nodes=$n, Spot still on" "$(grep -c '^exit=0$' <<<"$OUT")/$(calls | grep '^gcloud container clusters create ' | grep -c -- " --num-nodes=$n \(.*\)--spot")" 1/1
done
OUT=$(up "${OK_ENV[@]}"); t "NODES not set: one node" "$(calls | grep '^gcloud container clusters create ' | grep -c -- ' --num-nodes=1 ')" 1
OUT=$(up NODES=3 SPOT=0 "${OK_ENV[@]}"); t "NODES=3 SPOT=0: three nodes, no --spot" "$(calls | grep '^gcloud container clusters create ' | grep -c -- ' --num-nodes=3 ')/$(calls | grep -c -- ' --spot')" 1/0
OUT=$(up NODES=3 "${OK_ENV[@]}")
S3=$(sed -n "s/^new project: .* (state: \(.*\))$/\1/p" <<<"$OUT")
t "state records NODES=3 and the default image mode" "$(grep -cx NODES=3 "$S3")/$(grep -cx IMAGE_MODE=cloudbuild "$S3")" 1/1
# the recorded gcloud calls (verb words only, in order) for three nodes equal those of one node: only a flag differs
V3=$(verbs)
up "${OK_ENV[@]}" >/dev/null; V1=$(verbs)
t "NODES=3: same call sequence as one node" "$V3" "$V1"
t "call sequence (default)" "$V1" "artifacts repositories;billing budgets;billing projects;builds submit;container clusters;container clusters;projects add-iam-policy-binding;projects add-iam-policy-binding;projects add-iam-policy-binding;projects add-iam-policy-binding;projects create;projects describe;projects describe;services enable;"

echo "# up.sh: NODE_LOCAL_DNS (NodeLocal DNSCache addon, issue #387)"
for bad in 2 yes x ""; do
  OUT=$(up NODE_LOCAL_DNS=$bad "${OK_ENV[@]}")
  t "NODE_LOCAL_DNS='$bad' refused before any call" "$(grep -c 'NODE_LOCAL_DNS must be' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
done
OUT=$(up "${OK_ENV[@]}")
SN0=$(sed -n "s/^new project: .* (state: \(.*\))$/\1/p" <<<"$OUT")
t "default: no addon flag on the cluster create, no NODE_LOCAL_DNS in the state" "$(calls | grep '^gcloud container clusters create ' | grep -c -- '--addons')/$(grep -c '^NODE_LOCAL_DNS=' "$SN0")" 0/0
OUT=$(up NODE_LOCAL_DNS=0 "${OK_ENV[@]}")
t "NODE_LOCAL_DNS=0: same as the default" "$(calls | grep '^gcloud container clusters create ' | grep -c -- '--addons')" 0
OUT=$(up NODE_LOCAL_DNS=1 "${OK_ENV[@]}")
SN1=$(sed -n "s/^new project: .* (state: \(.*\))$/\1/p" <<<"$OUT")
t "NODE_LOCAL_DNS=1: exit 0, --addons=NodeLocalDNS on the cluster create, state says so" "$(grep -c '^exit=0$' <<<"$OUT")/$(calls | grep '^gcloud container clusters create ' | grep -c -- '--addons=NodeLocalDNS')/$(grep -cx NODE_LOCAL_DNS=1 "$SN1")" 1/1/1

echo "# up.sh: image modes (quickstart images, IMAGES=all, RELEASE_VERSION)"
for bad in IMAGES=bogus IMAGES= RELEASE_VERSION=0.3.0 RELEASE_VERSION=v0.3 "RELEASE_VERSION=v0.3.0;x" RELEASE_VERSION=latest; do
  OUT=$(up "$bad" "${OK_ENV[@]}")
  t "bad $bad refused before any call" "$(grep -c '^exit=1$' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
done
OUT=$(up IMAGES=all RELEASE_VERSION=v0.3.0 "${OK_ENV[@]}"); t "IMAGES=all with RELEASE_VERSION refused" "$(grep -c 'do not go together' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
OUT=$(up GKE_IMAGES=installer RELEASE_VERSION=v0.3.0 "${OK_ENV[@]}"); t "GKE_IMAGES=installer with RELEASE_VERSION refused" "$(grep -c 'do not go together' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
OUT=$(up IMAGES=all GKE_IMAGES=installer "${OK_ENV[@]}"); t "IMAGES=all with GKE_IMAGES=installer refused" "$(grep -c 'do not go together' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0

OUT=$(up IMAGES=all "${OK_ENV[@]}")
SA=$(sed -n "s/^new project: .* (state: \(.*\))$/\1/p" <<<"$OUT"); PA=$(sed -n 's/^PROJECT=//p' "$SA"); VA="$(dirname "$SA")/gke-images.yaml"
t "IMAGES=all: exit 0, state says cloudbuild-all" "$(grep -c '^exit=0$' <<<"$OUT")/$(grep -cx IMAGE_MODE=cloudbuild-all "$SA")" 1/1
t "IMAGES=all: one Cloud Build with cloudbuild-all.yaml" "$(calls | grep '^gcloud builds submit ' | grep -- '--config=hack/gke/cloudbuild-all.yaml' | grep -c -- "--substitutions=_REPO=us-central1-docker.pkg.dev/$PA/oa,_TAG=gke1")" 1
t "IMAGES=all: same call sequence as the default" "$(verbs)" "$V1"
for k in .governance.a2a .gateway.stubModel .controlPlane .console .bridge .scheduling .knowledge.kb .notify .diagnostics; do
  t "IMAGES=all values: $k from Artifact Registry" "$(yq -r "$k.image | .repository + \":\" + .tag" "$VA" | grep -cE "^us-central1-docker.pkg.dev/$PA/oa/[a-z0-9-]+:gke1$")" 1
done
# every image of cloudbuild-all.yaml is one the installer can build, and the file matches the values file
CB=hack/gke/cloudbuild-all.yaml
t "cloudbuild-all.yaml: nine images pushed" "$(yq -r '.images | length' $CB)" 9
t "cloudbuild-all.yaml: nine build steps, all start at once" "$(yq -r '[.steps[] | select(.waitFor == ["-"])] | length' $CB)" 9
t "cloudbuild.yaml: still four images" "$(yq -r '.images | length' hack/gke/cloudbuild.yaml)" 4
for img in a2a-gate stub-model control-plane console telegram a2a-call kb notify diagnostics; do
  t "cloudbuild-all.yaml pushes $img" "$(yq -r '.images[]' $CB | grep -c "/$img:")" 1
done

OUT=$(up RELEASE_VERSION=v0.3.0 "${OK_ENV[@]}")
SR=$(sed -n "s/^new project: .* (state: \(.*\))$/\1/p" <<<"$OUT"); PR=$(sed -n 's/^PROJECT=//p' "$SR")
t "RELEASE_VERSION: exit 0, state says release and the version" "$(grep -c '^exit=0$' <<<"$OUT")/$(grep -cx IMAGE_MODE=release "$SR")/$(grep -cx RELEASE_VERSION=v0.3.0 "$SR")" 1/1/1
t "RELEASE_VERSION: no Cloud Build, no repository, no build API, no source archive" "$(calls | grep -c '^gcloud builds ')/$(calls | grep -c '^gcloud artifacts ')/$(calls | grep -c 'cloudbuild.googleapis.com')/$(calls | grep -c 'artifactregistry.googleapis.com')/$(find "$(dirname "$SR")" -name source.tgz | wc -l | tr -d ' ')" 0/0/0/0/0
t "RELEASE_VERSION: cluster created, project label, budget, grant for the nodes" "$(c '^gcloud container clusters create ')/$(c "^gcloud projects create $PR .*created-by=openagentix-gke-up")/$(c '^gcloud billing budgets create ')/$(c 'role=roles/container.defaultNodeServiceAccount ')" 1/1/1/1
t "RELEASE_VERSION: no image values file, no REPO in the state" "$([ -e "$(dirname "$SR")/gke-images.yaml" ] && echo yes || echo no)/$(grep -c '^REPO=' "$SR")" no/0
t "RELEASE_VERSION: call sequence" "$(verbs)" "billing budgets;billing projects;container clusters;container clusters;projects add-iam-policy-binding;projects create;projects describe;projects describe;services enable;"
t "no billing account or organisation id in that output" "$(grep -c -e "$BA" -e "$ORG" <<<"$OUT")" 0
OUT=$(up RELEASE_VERSION=v0.3.0-rc.2 NODES=3 "${OK_ENV[@]}"); t "a pre-release version and three nodes are accepted" "$(grep -c '^exit=0$' <<<"$OUT")" 1
OUT=$(up FAKE_CLUSTER_FAIL=1 "${OK_ENV[@]}")
t "cluster create fails: exit 1 and the teardown is printed again" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'hack/gke/down.sh' <<<"$OUT")" 1/2

OUT=$(up FAKE_LINK_FAIL=1 "${OK_ENV[@]}")
t "a gcloud error that echoes the billing account: exit 1, teardown printed, the id not shown" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'hack/gke/down.sh' <<<"$OUT")/$(grep -c "$BA" <<<"$OUT")" 1/2/0

echo "# install.sh: wraps ./install.sh with the values of the run"
inst(){ : > "$D/calls"; rm -f "$D/install-env"; env -i PATH="$D/bin:$PATH" HOME="$D/home" OA_INSTALL_SH="$D/fake-install.sh" "$@" bash hack/gke/install.sh "$STATE" 2>&1; echo "exit=$?"; }
echo '{"items":[{"metadata":{"name":"premium-rwo"}},{"metadata":{"name":"standard-rwo"}}]}' > "$D/sc-none.json"
echo '{"items":[{"metadata":{"name":"standard-rwo","annotations":{"storageclass.kubernetes.io/is-default-class":"true"}}}]}' > "$D/sc-ok.json"
OUT=$(inst FAKE_SC="$D/sc-none.json")
t "exit 0" "$(grep -c '^exit=0$' <<<"$OUT")" 1
t "no default StorageClass: asks the installer to mark standard-rwo (SET_DEFAULT_STORAGECLASS), no patch of its own" "$(grep -cx SET_DEFAULT_STORAGECLASS=standard-rwo "$D/install-env")/$(calls | grep -c ' patch ')" 1/0
CTX="gke_${P}_us-central1-a_oa-gke"
for kv in CLUSTER_TYPE=remote PROFILE=quickstart "KUBE_CONTEXT=$CTX" NODE_SETTINGS= SKIP_SKILL=1 SKIP_A2A_GATE_IMAGE=1 SKIP_STUB_MODEL_IMAGE=1 \
          SKIP_CONTROL_PLANE_IMAGE=1 SKIP_CONSOLE_IMAGE=1 "VALUES_FILE=$V" "KUBECONFIG=$(dirname "$STATE")/kubeconfig"; do
  t "install env $kv" "$(grep -cx -- "$kv" "$D/install-env")" 1
done
t "install env: no IMAGE_REGISTRY by default (the Cloud Build images)" "$(grep -c '^IMAGE_REGISTRY=' "$D/install-env")" 0
inst FAKE_SC="$D/sc-ok.json" GKE_IMAGES=installer >/dev/null
t "GKE_IMAGES=installer: IMAGE_REGISTRY is the run's Artifact Registry repository, linux/amd64" "$(grep -cx "IMAGE_REGISTRY=us-central1-docker.pkg.dev/$P/oa" "$D/install-env")/$(grep -cx IMAGE_PLATFORM=linux/amd64 "$D/install-env")" 1/1
t "GKE_IMAGES=installer: no SKIP_*_IMAGE and not the Cloud Build values file" "$(grep -c '^SKIP_[A-Z_]*_IMAGE=' "$D/install-env")/$(grep -c "^VALUES_FILE=.*gke-images.yaml" "$D/install-env")" 0/0
OUT=$(inst FAKE_SC="$D/sc-ok.json" GKE_IMAGES=bogus); t "GKE_IMAGES=bogus is refused" "$(grep -c "GKE_IMAGES must be" <<<"$OUT")/$(grep -c '^exit=1$' <<<"$OUT")" 1/1
inst FAKE_SC="$D/sc-ok.json" >/dev/null
t "a default StorageClass exists: SET_DEFAULT_STORAGECLASS not set" "$(grep -c '^SET_DEFAULT_STORAGECLASS=' "$D/install-env")" 0
inst FAKE_SC="$D/sc-none.json" GKE_KEEP_STORAGECLASS=1 >/dev/null
t "GKE_KEEP_STORAGECLASS=1: SET_DEFAULT_STORAGECLASS not set" "$(grep -c '^SET_DEFAULT_STORAGECLASS=' "$D/install-env")" 0
inst FAKE_SC="$D/sc-ok.json" NODE_SETTINGS=none >/dev/null
t "NODE_SETTINGS=none reaches install.sh as empty (the installer skips the DaemonSet; for the A/B run)" "$(grep -cx NODE_SETTINGS= "$D/install-env")" 1
inst FAKE_SC="$D/sc-ok.json" >/dev/null
t "default: NODE_SETTINGS reaches install.sh empty, so no privileged DaemonSet is asked for (issue #184)" "$(grep -cx NODE_SETTINGS= "$D/install-env")/$(grep -c daemonset "$D/install-env")" 1/0
OUT=$(inst FAKE_SC="$D/sc-ok.json"); t "default: the banner says NODE_SETTINGS=none" "$(grep -c 'NODE_SETTINGS=none' <<<"$OUT")" 1
OUT=$(inst FAKE_SC="$D/sc-ok.json" NODE_SETTINGS=daemonset); t "NODE_SETTINGS=daemonset is passed through to install.sh (opt in)" "$(grep -cx NODE_SETTINGS=daemonset "$D/install-env")/$(grep -c 'NODE_SETTINGS=daemonset' <<<"$OUT")" 1/1
OUT=$(inst FAKE_SC="$D/sc-ok.json" NODE_SETTINGS=bogus); t "an unknown NODE_SETTINGS is left to install.sh (passed as given)" "$(grep -cx NODE_SETTINGS=bogus "$D/install-env")" 1
echo "# install.sh: profile, values files, the model key file, image modes"
KEY=sk-ant-TESTKEY-0123456789abcdefXYZ
OUT=$(inst FAKE_SC="$D/sc-ok.json")
t "default: PROFILE=quickstart, no key seen by the installer (stub model)" "$(grep -cx PROFILE=quickstart "$D/install-env")/$(cat "$D/key-seen")" 1/none
OUT=$(inst FAKE_SC="$D/sc-ok.json" PROFILE=minimal)
t "PROFILE=minimal passed on" "$(grep -c '^exit=0$' <<<"$OUT")/$(grep -cx PROFILE=minimal "$D/install-env")" 1/1
for bad in PROFILE=bogus "PROFILE=quickstart;x" PROFILE=; do
  OUT=$(inst FAKE_SC="$D/sc-ok.json" "$bad"); t "bad $bad refused, installer not run" "$(grep -c '^exit=1$' <<<"$OUT")/$([ -f "$D/install-env" ] && echo ran || echo no)" 1/no
done
OUT=$(inst FAKE_SC="$D/sc-ok.json" "VALUES_FILE=hack/gke/values-two-replicas.yaml components/console/demo-values.yaml")
t "VALUES_FILE list: after the image values, in order" "$(grep -cx "VALUES_FILE=$V hack/gke/values-two-replicas.yaml components/console/demo-values.yaml" "$D/install-env")" 1
# shellcheck disable=SC2016  # the single quotes keep a command substitution literal on purpose
for bad in "VALUES_FILE=no/such/file.yaml" "VALUES_FILE=hack/gke/values-two-replicas.yaml;id" 'VALUES_FILE=$(id).yaml' "VALUES_FILE=../../etc/passwd"; do
  OUT=$(inst FAKE_SC="$D/sc-ok.json" "$bad"); t "bad $bad refused, installer not run" "$(grep -c '^exit=1$' <<<"$OUT")/$([ -f "$D/install-env" ] && echo ran || echo no)" 1/no
done
t "values-two-replicas.yaml: two replicas, requireKey, stream, spread off" "$(yq -r '[.governance.a2a.replicas, .console.replicas, .governance.a2a.audit.requireKey, .console.playground.stream, .availability.topologySpread.enabled] | map(tostring) | join(",")' hack/gke/values-two-replicas.yaml)" 2,2,true,true,false
# the key file
printf '%s\n' "$KEY" > "$D/key600"; chmod 600 "$D/key600"
printf '%s' "$KEY" > "$D/key400"; chmod 400 "$D/key400"
cp "$D/key600" "$D/key644"; chmod 644 "$D/key644"
cp "$D/key600" "$D/key640"; chmod 640 "$D/key640"
: > "$D/keyempty"; chmod 600 "$D/keyempty"
OUT=$(inst FAKE_SC="$D/sc-ok.json" ANTHROPIC_API_KEY_FILE="$D/key600" FAKE_EXPECT_KEY=$KEY)
t "key file (600): the installer gets the key in its environment, once, without the newline" "$(grep -c '^exit=0$' <<<"$OUT")/$(cat "$D/key-seen")" 1/yes
t "key file: nothing with the key anywhere in the run's files or output" "$( (printf '%s\n' "$OUT"; cat "$D/install-args" "$D/calls" "$STATE" "$D/install-env"; find "$(dirname "$STATE")" -type f ! -name 'key*' -exec cat {} +) | grep -c -e "$KEY")" 0
t "key file: the output says a real model is used, not the value" "$(grep -c 'model key read from ANTHROPIC_API_KEY_FILE' <<<"$OUT")" 1
OUT=$(inst FAKE_SC="$D/sc-ok.json" ANTHROPIC_API_KEY_FILE="$D/key400" FAKE_EXPECT_KEY=$KEY); t "key file (400) accepted" "$(grep -c '^exit=0$' <<<"$OUT")/$(cat "$D/key-seen")" 1/yes
for f in key644 key640 nokey keyempty; do
  rm -f "$D/key-seen"; OUT=$(inst FAKE_SC="$D/sc-ok.json" ANTHROPIC_API_KEY_FILE="$D/$f" FAKE_EXPECT_KEY=$KEY)
  t "key file $f refused, installer not run" "$(grep -c '^exit=1$' <<<"$OUT")/$([ -f "$D/install-env" ] && echo ran || echo no)/$(grep -c -e "$KEY" <<<"$OUT")" 1/no/0
done
OUT=$(inst FAKE_SC="$D/sc-ok.json" ANTHROPIC_API_KEY_FILE="$D/key600" ANTHROPIC_API_KEY=other); t "a key file and ANTHROPIC_API_KEY together refused, nothing echoed" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c other <<<"$OUT" | tr -d ' ')" 1/0
OUT=$(inst FAKE_SC="$D/sc-ok.json" ANTHROPIC_API_KEY_FILE="relative/key"); t "a relative key path refused" "$(grep -c '^exit=1$' <<<"$OUT")" 1
ln -sf "$D/key600" "$D/keylink"; OUT=$(inst FAKE_SC="$D/sc-ok.json" ANTHROPIC_API_KEY_FILE="$D/keylink"); t "a symlink as key file refused" "$(grep -c '^exit=1$' <<<"$OUT")" 1
# image modes from the state file
instm(){ local st=$1; shift; : > "$D/calls"; rm -f "$D/install-env" "$D/key-seen"; env -i PATH="$D/bin:$PATH" HOME="$D/home" OA_INSTALL_SH="$D/fake-install.sh" FAKE_SC="$D/sc-ok.json" "$@" bash hack/gke/install.sh "$st" 2>&1; echo "exit=$?"; }
OUT=$(instm "$SA")
t "IMAGES=all state: nine SKIP_*_IMAGE and the image values file" "$(grep -c '^SKIP_[A-Z0-9_]*_IMAGE=1$' "$D/install-env")/$(grep -cx "VALUES_FILE=$VA" "$D/install-env")" 9/1
OUT=$(instm "$SR")
t "release state: RELEASE_VERSION passed, no image values, no SKIP_*_IMAGE, no IMAGE_REGISTRY" "$(grep -cx RELEASE_VERSION=v0.3.0 "$D/install-env")/$(grep -c 'gke-images' "$D/install-env")/$(grep -c '^SKIP_[A-Z0-9_]*_IMAGE=' "$D/install-env")/$(grep -c '^IMAGE_' "$D/install-env")" 1/0/0/0
t "release state: still remote, quickstart, SKIP_SKILL" "$(grep -cx CLUSTER_TYPE=remote "$D/install-env")/$(grep -cx PROFILE=quickstart "$D/install-env")/$(grep -cx SKIP_SKILL=1 "$D/install-env")" 1/1/1
OUT=$(instm "$SR" "VALUES_FILE=hack/gke/values-two-replicas.yaml"); t "release state with VALUES_FILE: only the user's files" "$(grep -cx "VALUES_FILE=hack/gke/values-two-replicas.yaml" "$D/install-env")" 1
OUT=$(instm "$SR" GKE_IMAGES=installer); t "release state with GKE_IMAGES=installer refused" "$(grep -c '^exit=1$' <<<"$OUT")/$([ -f "$D/install-env" ] && echo ran || echo no)" 1/no
# NodeLocal DNSCache: the state file decides, so a user cannot forget the values file (issue #387)
NLV=hack/gke/values-nodelocal-dns.yaml
OUT=$(instm "$SN1"); t "NODE_LOCAL_DNS=1 state: the values file of the cache comes after the image values" "$(grep -c '^exit=0$' <<<"$OUT")/$(grep -cE "^VALUES_FILE=.*gke-images.yaml $NLV\$" "$D/install-env")" 1/1
OUT=$(instm "$SN1" "VALUES_FILE=hack/gke/values-two-replicas.yaml"); t "NODE_LOCAL_DNS=1 state with VALUES_FILE: the cache file first, then the user's files" "$(grep -cE "^VALUES_FILE=.*gke-images.yaml $NLV hack/gke/values-two-replicas.yaml\$" "$D/install-env")" 1
OUT=$(instm "$SN1" "VALUES_FILE=$NLV"); t "the user lists the cache file too: it is not added twice" "$(grep -o "$NLV" "$D/install-env" | wc -l | tr -d ' ')" 1
OUT=$(instm "$SN0"); t "no NODE_LOCAL_DNS in the state: the cache file is not added" "$(grep -c 'nodelocal' "$D/install-env")" 0
sed 's/^NODE_LOCAL_DNS=.*/NODE_LOCAL_DNS=2/' "$SN1" > "$(dirname "$SN1")/bad-nld.env"; OUT=$(instm "$(dirname "$SN1")/bad-nld.env"); t "a bad NODE_LOCAL_DNS in the state file is refused, installer not run" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'bad NODE_LOCAL_DNS' <<<"$OUT")/$([ -f "$D/install-env" ] && echo ran || echo no)" 1/1/no
cp "$STATE" "$D/past.env"; sed -i.bak 's/^DEADLINE=.*/DEADLINE=1000/' "$D/past.env"
OUT=$(: > "$D/calls"; rm -f "$D/install-env"; env -i PATH="$D/bin:$PATH" HOME="$D/home" OA_INSTALL_SH="$D/fake-install.sh" bash hack/gke/install.sh "$D/past.env" 2>&1; echo "exit=$?")
t "past the deadline: refused, teardown printed, install not run" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'hack/gke/down.sh' <<<"$OUT")/$([ -f "$D/install-env" ] && echo ran || echo no)" 1/1/no
OUT=$(inst FAKE_SC="$D/sc-none.json" FAKE_LABEL=something-else)
t "project without the up.sh label: refused, no patch, install not run" "$(grep -c '^exit=1$' <<<"$OUT")/$(calls | grep -c '^kubectl ')/$([ -f "$D/install-env" ] && echo ran || echo no)" 1/0/no
printf 'PROJECT=x; rm -rf /\n' > "$D/evil.env"
OUT=$(: > "$D/calls"; env -i PATH="$D/bin:$PATH" HOME="$D/home" OA_INSTALL_SH="$D/fake-install.sh" bash hack/gke/install.sh "$D/evil.env" 2>&1; echo "exit=$?")
t "a state file with a bad value is refused" "$(grep -c '^exit=1$' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0

echo "# down.sh: deletes only the project that up.sh made"
dn(){ : > "$D/calls"; env -i PATH="$D/bin:$PATH" HOME="$D/home" "$@" bash hack/gke/down.sh "${STATE_ARG:-$STATE}" 2>&1; echo "exit=$?"; }
OUT=$(dn FAKE_LABEL=something-else)
t "project without the up.sh label: refused, not deleted" "$(grep -c '^exit=1$' <<<"$OUT")/$(calls | grep -c '^gcloud projects delete ')" 1/0
OUT=$(STATE_ARG="$D/evil.env" dn)
t "bad state file: refused, no call" "$(grep -c '^exit=1$' <<<"$OUT")/$(calls | wc -l | tr -d ' ')" 1/0
mkdir -p "$D/evilkc"; cp "$STATE" "$D/evilkc/state.env"; echo "KUBECONFIG=$D/victim" >> "$D/evilkc/state.env"; touch "$D/victim"
OUT=$(STATE_ARG="$D/evilkc/state.env" dn)
t "a state file that names another kubeconfig: refused, that file kept" "$(grep -c '^exit=1$' <<<"$OUT")/$([ -e "$D/victim" ] && echo kept || echo removed)/$(calls | grep -c '^gcloud projects delete ')" 1/kept/0
OUT=$(dn FAKE_DELETE_NOOP=1)
t "delete not confirmed by the project state: exit 1" "$(grep -c '^exit=1$' <<<"$OUT")/$(grep -c 'not DELETE_REQUESTED' <<<"$OUT")" 1/1
rm -f "$D/deleted"; touch "$(dirname "$STATE")/kubeconfig"
OUT=$(dn FAKE_NONE=1)
t "exit 0" "$(grep -c '^exit=0$' <<<"$OUT")" 1
t "project deleted, quietly, by id" "$(calls | grep -cx "gcloud projects delete $P --quiet")" 1
t "state checked after the delete" "$(grep -c 'DELETE_REQUESTED after' <<<"$OUT")" 1
t "final verification line: the project is DELETE_REQUESTED" "$(grep -c "^verified: project $P is DELETE_REQUESTED" <<<"$OUT")/$(grep -n '^verified: ' <<<"$OUT" | tail -1 | cut -d: -f1)" "1/$(grep -c '' <<<"$OUT" | awk '{print $1-1}')"
t "the separate kubeconfig removed" "$([ -e "$(dirname "$STATE")/kubeconfig" ] && echo still || echo gone)" gone
t "state file records the deletion" "$(grep -c '^DELETED_AT=' "$STATE")" 1
t "no kubectl call (only the project is deleted)" "$(calls | grep -c '^kubectl ')" 0
OUT=$(dn FAKE_NONE=1)
t "second run: already deleted, exit 0, no second delete, still verified" "$(grep -c '^exit=0$' <<<"$OUT")/$(calls | grep -c '^gcloud projects delete ')/$(grep -c '^verified: ' <<<"$OUT")" 1/0/1

echo "# shellcheck"
if command -v shellcheck >/dev/null; then
  t "shellcheck clean" "$(shellcheck -x hack/gke/*.sh hack/gke/tests/run.sh >/dev/null 2>&1 && echo clean || echo findings)" clean
else echo "  skip shellcheck (not installed)"; fi

if [ "$F" = 0 ]; then echo "hack/gke tests passed"; else echo "hack/gke tests FAILED"; exit 1; fi
