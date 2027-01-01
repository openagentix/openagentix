# hack/gke: a throwaway GKE run of the quick start

Three scripts and two Cloud Build recipes that repeat the first GKE run of [issue 31](https://github.com/openagentix/openagentix/issues/31) in a new Google Cloud project, and delete the whole project at the end. The run itself, its timings and its limits are on [Install on GKE](../../docs/diary/guide/install-gke.md).

**Status:** the first GKE run (2026-11-26) was done by hand with the same commands. These scripts were written from it afterwards and are tested offline with a fake `gcloud` and `kubectl` (`hack/gke/tests/run.sh`). They have since run against a real project: on 2027-01-01 (the 2026-12-19 run was done by hand, see the guide). The 2027-01-01 run used `NODES=3 GKE_IMAGES=installer hack/gke/up.sh`, `hack/gke/install.sh` with `NODE_SETTINGS=none` and with `daemonset`, a values file list that included `values-two-replicas.yaml`, and `hack/gke/down.sh` (project `DELETE_REQUESTED` after 6 s, verified). The installer built and pushed the images itself (`GKE_IMAGES=installer`, run from a VM in the project). That run did not use `RELEASE_VERSION`, `IMAGES=all` or `PROFILE=minimal`, so those stay tested offline only. The second run of 2027-01-01 (three Spot nodes, about 29 minutes, project deleted) used `NODE_LOCAL_DNS=1 hack/gke/up.sh`: see the row for `NODE_LOCAL_DNS=1` below. Results and limits are on [Install on GKE](../../docs/diary/guide/install-gke.md), "Clusters tested".

| Script | What it does |
|---|---|
| `up.sh` | Makes a **new** project under your organisation, links billing, adds a budget alert, enables the APIs, grants the default compute service account what Cloud Build and the nodes need, makes an Artifact Registry repository, starts the cluster create in the background (`NODES` nodes, 1 to 5) and builds the images in Cloud Build at the same time (four, or nine with `IMAGES=all`; none with `RELEASE_VERSION`). Writes a state file (with the node count and the image mode), a separate kubeconfig and a values file. Prints the teardown command before it creates anything. |
| `install.sh <state file>` | Sets `SET_DEFAULT_STORAGECLASS=standard-rwo` if the cluster has no default StorageClass (the installer then marks it), then runs `./install.sh` in remote mode with the profile and values files you name, the model you choose (the stub by default) and the images of the run's mode. With `GKE_IMAGES=installer` (set it for `up.sh` too, which then skips Cloud Build) the installer builds and pushes the images itself (`IMAGE_REGISTRY`, ADR 0022; log in with `gcloud auth configure-docker <region>-docker.pkg.dev` first; run once on GKE on 2027-01-01; the VM needs a docker buildx plugin). |
| `down.sh <state file>` | Deletes the project (only one with the label `created-by=openagentix-gke-up`), checks that it is `DELETE_REQUESTED`, removes the separate kubeconfig. |
| `cloudbuild.yaml` | The Cloud Build recipe: four parallel `docker build` steps on `E2_HIGHCPU_8`, pushed with one tag. |
| `cloudbuild-all.yaml` | The same four steps plus the Telegram bridge, the schedule caller, the knowledge base, notify and diagnostics (nine in all). Used with `IMAGES=all`. |
| `values-two-replicas.yaml` | Values for a three node run: two replicas of the gate and the console, `governance.a2a.audit.requireKey: true`, `console.playground.stream: true`, `availability.topologySpread.enabled: false`. |

## Use

```sh
export PROJECT_PREFIX=oa-test ORG_ID=<organisation id> BILLING_ACCOUNT=<billing account> MAX_HOURS=2 AUTHORIZED_CIDR=<your IP>/32
hack/gke/up.sh                                   # about 7 to 8 minutes; prints the state file path
hack/gke/install.sh ~/.openagentix/gke/<project>/state.env
KUBECONFIG=~/.openagentix/gke/<project>/kubeconfig hack/ci/smoke.sh
hack/gke/down.sh ~/.openagentix/gke/<project>/state.env
```

## Nodes and image modes

| Input to `up.sh` | Meaning |
|---|---|
| `NODES=1` (default, 1 to 5) | Node count of the cluster. Spot stays the default (`SPOT=0` for on-demand). Cost rises with the count; `up.sh` prints no price. |
| `NODE_LOCAL_DNS=1` (default `0`) | Turns on the NodeLocal DNSCache addon of the cluster (`--addons=NodeLocalDNS`). The state file records `NODE_LOCAL_DNS=1`, and `install.sh` then adds `hack/gke/values-nodelocal-dns.yaml` by itself (the chart's DNS rules do not admit the cache pods without it; issue #387). Ran once on a real project (the second run of 2027-01-01): the addon came up with the cluster, `install.sh` added the values file itself, no DNS value or policy was made by hand, and the smoke test passed 32 of 32 (container agent checks skipped). One run; the per-agent policy of container agents is not covered (issue #463). |
| (default) | Cloud Build builds the four quick start images from the current commit. State: `IMAGE_MODE=cloudbuild`. |
| `IMAGES=all` | Cloud Build builds all nine images the installer can build (`cloudbuild-all.yaml`), also from the current commit; the values file names each. Use it when `PROFILE` or `VALUES_FILE` turns on the bridge, schedules, the knowledge base, notify or diagnostics. Only committed files travel. State: `IMAGE_MODE=cloudbuild-all`. |
| `RELEASE_VERSION=vX.Y.Z` | No build, no Artifact Registry repository, no Cloud Build API. `install.sh` runs the installer with `RELEASE_VERSION`, so the nodes pull the public, signed `ghcr.io/openagentix/<name>:X.Y.Z` images. The chart is the one in this checkout. State: `IMAGE_MODE=release` and the version. Does not go with `IMAGES=all` or `GKE_IMAGES=installer`. |
| `GKE_IMAGES=installer` | No Cloud Build; `install.sh` builds and pushes with `IMAGE_REGISTRY` (not run on GKE yet). State: `IMAGE_MODE=installer`. |

`install.sh` follows the mode in the state file. Its own inputs: `PROFILE=quickstart` (default) or `minimal`; `VALUES_FILE="a.yaml b.yaml"` (existing files, safe characters, after the image values, in order); `ANTHROPIC_API_KEY_FILE=/abs/path` (a regular file, not a link, mode 600 or stricter, else refused before anything is read). The key goes into the environment of `./install.sh` only: not into an argument, the state file, a log or the terminal. Without the file the stub model answers. Do not also set `ANTHROPIC_API_KEY` (refused). A real model run costs the provider's charges.

## Live proof run (three nodes, two replicas, optional real model)

A recipe for one time-boxed run that proves more than the quick start. The commands are in [Install on GKE](../../docs/diary/guide/install-gke.md), "Live proof run".

```sh
export PROJECT_PREFIX=oa-proof ORG_ID=<organisation id> BILLING_ACCOUNT=<billing account> MAX_HOURS=4 AUTHORIZED_CIDR=<your IP>/32
NODES=3 RELEASE_VERSION=v0.3.0 hack/gke/up.sh                    # or: NODES=3 hack/gke/up.sh   (images of this commit)   or: NODES=3 IMAGES=all hack/gke/up.sh
VALUES_FILE=hack/gke/values-two-replicas.yaml hack/gke/install.sh ~/.openagentix/gke/<project>/state.env
#   with a real model: ANTHROPIC_API_KEY_FILE=$HOME/.config/oa/anthropic.key VALUES_FILE=hack/gke/values-two-replicas.yaml hack/gke/install.sh <state file>
KUBECONFIG=~/.openagentix/gke/<project>/kubeconfig hack/ci/smoke.sh
hack/gke/down.sh ~/.openagentix/gke/<project>/state.env           # last line: "verified: project ... is DELETE_REQUESTED"
```

Limits: two replicas need the nodes to have the room (three `c3-standard-4` nodes are enough in the plan; not measured). Spot nodes can be taken away, which also makes a good test, but a run can then end early. Compose more values files in the same list (for example `components/console/demo-values.yaml`); the same list must be given on every run because Helm replaces the release values. Nothing here is proven on Google Cloud until a real run is recorded in `docs/diary/what-works.md`.

Run `hack/ci/smoke.sh`, `hack/ci/netpol-test.sh` and `hack/demo.sh` with the same `KUBECONFIG`. Its current context is the new cluster.

## Safety rules the scripts keep

- Never an existing project. The project id is made by the script (`<prefix>-<MMDD>-<4 hex>`), `PROJECT` is refused as an input, and the script stops if the id exists. `install.sh` and `down.sh` act only on a project with the label `created-by=openagentix-gke-up`. The kubeconfig and values paths are never read from the state file; they are always files in the state file's own directory.
- Refuses to start without `PROJECT_PREFIX`, `ORG_ID`, `BILLING_ACCOUNT`, `MAX_HOURS` (1 to 24) and `AUTHORIZED_CIDR` (an IPv4 range of /8 or narrower). Every other input is checked before the first call.
- Prints no credential, no billing account and no organisation id. The state file holds neither. Errors of the three calls that carry them go to `gcloud.log` in the state directory, not to the terminal.
- Your default kubeconfig is not touched. The cluster's credentials go to a separate file with mode 600, in a directory with mode 700.
- Only committed files travel to Cloud Build (`git archive HEAD` of the images' directories).
- `NODES` is 1 to 5, `IMAGES` is `quickstart` or `all`, `RELEASE_VERSION` is `vX.Y.Z` or `vX.Y.Z-pre`; each is checked before the first call. Release mode grants the compute service account only the node role.
- `down.sh` ends with a fresh read of the project and the line `verified: project <id> is DELETE_REQUESTED`; it exits 1 if the project is in another state.
- On a failure or Ctrl-C after the project exists, `up.sh` prints the teardown command again.
- `install.sh` refuses after the deadline. **Nothing deletes the project at the deadline. Only `down.sh` does.** A budget only sends alerts; it does not stop spending.

## Limits

- The four roles go to the default compute service account, which is also the node identity. So pods on the node can push to the project's Artifact Registry and read its buckets. That is acceptable for a throwaway project with only this install in it; do not reuse the project.
- The budget lives on the billing account and stays after `down.sh`.
- The budget API is enabled seconds before the budget is made, and the first call can be refused. `up.sh` tries up to `BUDGET_TRIES` times (default 5, 1 to 10) and waits `BUDGET_RETRY_DELAY` seconds (default 5, 0 to 60), doubling, never more than 60. If every try is refused it stops, says that the new project is empty and prints the `hack/gke/down.sh <state file>` command that deletes it. It deletes nothing itself.
- `install.sh` needs `docker` (with `buildx`) only when it builds an image. With `RELEASE_VERSION` or the images that `up.sh` built in Cloud Build, it needs none.

## Optional settings

`REGION=us-central1`, `ZONE=us-central1-a`, `CLUSTER=oa-gke`, `MACHINE_TYPE=c3-standard-4`, `SPOT=1` (`0` for on-demand), `DISK_GB=60`, `BUDGET_USD=10`, `IMAGE_TAG=gke1`, `NODES=1`, `NODE_LOCAL_DNS=0`, `IMAGES=quickstart`, `RELEASE_VERSION` (empty), `CLUSTER_VERSION` (empty: the rapid channel default), `STATE_ROOT=$HOME/.openagentix/gke`. For `install.sh`: `NODE_SETTINGS` defaults to `none` (issue #184): no privileged node settings DaemonSet; `NODE_SETTINGS=daemonset` asks for it (it sets `proxy_arp` and `proxy_ndp` on every node), `GKE_KEEP_STORAGECLASS=1` does not set `SET_DEFAULT_STORAGECLASS`, `PROFILE=quickstart`, `ANTHROPIC_API_KEY_FILE`, `VALUES_FILE` (a list) is added after the image values, `GKE_IMAGES=installer` lets `./install.sh` build and push the images (default `cloudbuild`: the images `up.sh` built).

## Test

```sh
hack/gke/tests/run.sh      # fake gcloud and kubectl, no cloud call; also runs shellcheck if it is installed
```
