# ADR 0018: how release artefacts are signed, described and verified

Status: Accepted. Owner delegated the decision, 2026-12-10.
Note, 2026-12-10: the decision was checked against `main` before it was accepted. Built and proven in the release workflow on the pre-release `v0.3.0-rc.2` (2026-12-09): keyless cosign signatures for every image and the chart, SPDX SBOMs, build provenance, the signed `SHA256SUMS`, clean builds with `no-cache`, `BUILDKIT_SYNTAX` set by digest, `id-token` and `attestations` write rights only in the signing jobs, and `hack/verify-release.sh` as the gate (see the proof note at the end and the row "Release signing, SBOM and provenance" in `docs/diary/what-works.md`). Not built or not proven: no admission policy is shipped; the git tag is not signed; nobody has run the verify commands outside the workflow; SLSA build level 3 is not reached; a tag by an unauthorised person was not tried against the `release-tags` ruleset; `BUILDKIT_SYNTAX` overriding the `# syntax=` line is untested. Nothing in the decision contradicts `main`.
Date: 2026-11-25
Issue: https://github.com/openagentix/openagentix/issues/7
Replaces: none

Every release image and the chart are signed with keyless cosign by the release workflow, each image carries an SPDX SBOM, everything gets SLSA build provenance, and the signer identity below becomes a public contract that users and admission policies check.

## Context

The release workflow (`.github/workflows/release.yml`, issue #6) pushes one image per service to `ghcr.io/openagentix/<name>`, the chart to `oci://ghcr.io/openagentix/charts/openagentix`, and creates a GitHub release. Nothing was signed and there was no SBOM. ADR 0011 lists signed artefacts and an SBOM as a foundation readiness item for 0.3, and they are inputs to the OpenSSF Scorecard checks.

The installer already checks a third party this way: `components/channels/kourier.sh` verifies Agent Kourier's chart and image with `cosign verify` against the identity `.../.github/workflows/release.yml@refs/tags/vX.Y.Z`. We follow the same pattern, so a user checks our artefacts the way we check theirs.

Facts read on 2026-11-25: cosign v3.1.4 (2026-10-20), sigstore/cosign-installer v4.1.3, actions/attest-build-provenance v4.2.2, syft v1.57.0. Newer releases from the last two days were not chosen.

## Options

| Option | What it gives | What it costs | Checked how |
|---|---|---|---|
| A. Keyless cosign (GitHub OIDC, public Sigstore) + syft SBOM as a cosign attestation + GitHub build provenance | No key to store, rotate or leak. Signatures in the public log. Same tooling as Kourier, Kyverno and policy-controller understand it. `gh attestation verify` works without cosign | Trust in GitHub's OIDC and in the public Sigstore instance. Two places for attestations (registry and GitHub) | `cosign verify` with the script's flags passed against Agent Kourier's real image and chart; wrong tag refused |
| B. cosign with a long-lived key in a repository secret | Verification needs only the public key | A secret to protect and rotate; a leak signs anything. The workflow uses no secret today | not built |
| C. buildx `--sbom` and `--provenance` | One step, BuildKit attestations | The pushed digest becomes an image index, so the digest in the release notes is not the image you pull; tools read these attestations less widely than cosign ones | rejected on reading |
| D. Do nothing | nothing to build | 0.3 foundation item not met | - |

## Decision

Option A.

1. **Signatures.** Each image digest and the OCI chart digest is signed with `cosign sign --yes` in the job that pushed it. The signer identity is the release workflow run for a tag:
   - certificate identity `https://github.com/openagentix/openagentix/.github/workflows/release.yml@refs/tags/vX.Y.Z`;
   - OIDC issuer `https://token.actions.githubusercontent.com`;
   - workflow trigger `push`.
   This identity is the public contract. Changing the workflow path, the repository or the tag pattern breaks every user's policy, so it needs a new ADR.
2. **SBOM.** syft makes an SPDX JSON SBOM of each pushed image (by digest). It is attached with `cosign attest --type spdxjson` and published as the release asset `sbom-<name>-<version>.spdx.json`. syft cannot see the npm packages of the console's web app inside its Go binary, so a second release file, `sbom-console-web-<version>.spdx.json`, is made from `console/pnpm-lock.yaml` (the whole lockfile, build tools included). The chart has no SBOM: it holds templates and no third-party code.
3. **Provenance.** `actions/attest-build-provenance` makes a SLSA v1 provenance statement for each image and the chart (stored with GitHub and pushed to the registry), and for each release asset.
4. **Release files.** `SHA256SUMS` lists the chart package, the SBOMs and the image digest list. It is signed with `cosign sign-blob` into `SHA256SUMS.sigstore.json`.
5. **Gate.** Before the release is created, the release job runs `hack/verify-release.sh` on every image, the chart, `SHA256SUMS` and the provenance of every file it lists. If one check fails, no release is created (images already pushed stay, as today).
6. **Clean, pinned build.** The release images are built with `no-cache: true` and no layer cache, because ordinary CI runs can write the cache. buildx is pinned by version, the BuildKit image and the Dockerfile frontend (`BUILDKIT_SYNTAX`, which replaces the floating `# syntax=docker/dockerfile:1` line) by digest.
7. **Least privilege.** `id-token: write` and `attestations: write` only in the three jobs that sign (`images`, `chart`, `assets`). The release job gets `packages: read` and `attestations: read` for the gate. All actions are pinned by commit SHA. syft is downloaded by `hack/ci/install-tools.sh` and checked by SHA-256.
8. **Dry run.** A manual run signs nothing. It still makes the SBOMs from the locally built images and `SHA256SUMS`, and prints what would be signed and the exact verify commands.

The guide for users is `docs/diary/guide/verify-release.md`.

## Consequences

- Users can check, before install, that an image or the chart came from this repository's release workflow for a given tag, and see what is inside an image.
- Admission policies (Kyverno, Sigstore policy-controller) can be written against the identity above. The project does not ship one yet.
- Security impact: the jobs that sign can get a signing certificate for the release workflow identity. Anyone who may push a `v*` tag, on any commit, gets a run of that commit's `release.yml` and a certificate with this identity. The check that the tag is on `main` is in the same workflow file, so it does not protect against a changed one. The control is a repository ruleset named `release-tags` for `refs/tags/v*`: only repository admins may create a tag, and update, delete and force-push are blocked. The repository owner set it on 2026-11-26. A protected `release` environment with required reviewers, used by the signing jobs, is a later hardening. Nothing secret is added; the only token is still `GITHUB_TOKEN`. Signatures and SBOMs are public (the Rekor log, the registry), and they hold no secret: package names, versions and the workflow identity.
- Compatibility: no change for users who do not verify. The image digests do not change (no image index).
- Tests: `hack/ci/verify-release-test.sh` (fake cosign and gh) in `make test-shell` and the `shell` job; `actionlint`. Proof needed before this counts as done: one real tag run, then the commands of the guide run against its output.

## Not checked / open points

- *Unverified*: no tag has run the signing steps. cosign v3 writes the new Sigstore bundle format through the OCI referrers API or its fallback tag; whether ghcr.io serves it to every verifier is untested here.
- *Unverified*: `gh attestation verify oci://...` for an OCI Helm chart.
- New ghcr.io packages may be private at first. The gate logs in read only, so it works, but users cannot pull or verify until a maintainer makes the packages public.
- The tag ruleset described above exists since 2026-11-26. Signing is still unproven until a real tag runs, so the ruleset has not been tested by a real release. The trust boundary is now "repository admins", plus anyone who can change `release.yml` on a tagged commit.
- Still floating in the signed build when this was written: the `golang:1.25` and `distroless/static:nonroot` images of most Dockerfiles were pinned by tag only. Checked on 2026-12-10: the service Dockerfiles now pin their Go, Node and distroless base images by digest.
- *Unverified*: `BUILDKIT_SYNTAX` overriding the `# syntax=` line was read in the BuildKit documentation, not run here.
- The git tag is not signed. A signed tag (`git tag -s`) is a separate step.
- The SBOM lists what syft finds. It is not a licence review; `THIRD-PARTY.md` stays the licence record.
- SLSA build level 3 (an isolated builder, for example the SLSA GitHub generator) is not reached and not planned for 0.3.

## Amendment 1: install from the release images

Status: Accepted. Owner delegated the decision, 2026-12-10. Issue: #207, step 4.

The release is of little use if installing still needs a Go and Node toolchain and a local image build. `install.sh` gets one option, `RELEASE_VERSION=vX.Y.Z` (or `vX.Y.Z-rc.1`). Not set, nothing changes and the default chart render is the same.

- **What it does.** Every platform image the chart would use from `openagentix/<name>:dev` is set to `ghcr.io/openagentix/<name>` with the tag `X.Y.Z` (the version without the `v`), through the chart's own `<path>.image.repository` and `.tag` values. Nothing is built, pushed or loaded (no `docker build`, `buildx`, `kind load` or `k3d image import`), so it works on kind, k3d and `CLUSTER_TYPE=remote`; the nodes pull. The names are those of the release workflow (`hack/ci/dockerfiles.sh` without `examples/`); a test checks that every image the installer uses is among them. An image the chart does not leave on the default (your own values) is left alone. The hashes of the local source (`*.sourceHash`) are not passed.
- **The chart** is the one in the checkout. Use the checkout of the same tag. Installing from the OCI chart is not part of this change.
- **Refused before anything changes:** a version that is not a semantic version tag with a leading `v` (no build metadata: it is not a valid image tag), `IMAGE_REGISTRY` (this also keeps `ghcr.io/openagentix` closed to developer pushes), `IMAGE_PLATFORM`, `IMAGE_REBUILD=1`, and `QUICKSTART_BYO=1` on remote.
- **Not covered.** The images are used by tag, not by digest: a tag in ghcr.io can be moved by someone with push rights, so verify the images as `docs/diary/guide/verify-release.md` says, or pin `<path>.image.digest` yourself. Pinning by the digests in the release asset `image-digests-X.Y.Z.txt` after checking `SHA256SUMS` is a later step. The images are linux/amd64 only. The packages must be public: the nodes pull without a login and the chart has no pull secret value. No release asset is needed (no digest list, no `SHA256SUMS`): the tag is enough. The sample agent and the use case `records` images are not released and still build locally on kind and k3d.
- **Proof.** Offline: `hack/ci/release-install-test.sh`. Live: the manual workflow `e2e-release.yml`, after a tag exists. Until it has run, `what-works.md` says unproven.

## Amendment 2 (2026-12-09), images for linux/amd64 and linux/arm64

Status: Accepted. Owner delegated the decision, 2026-12-10. Issue #7. Before this, release images were linux/amd64 only, so `RELEASE_VERSION=vX.Y.Z ./install.sh` could not run on arm64 nodes (Apple silicon with kind or k3d, arm64 cloud nodes).

- **Image index.** Each release image is an OCI image index with `linux/amd64` and `linux/arm64` under the one tag `X.Y.Z`. The digest that is recorded, listed in the release body and in `image-digests-<version>.txt` is the index digest. The Go stages cross-compile on the amd64 runner (`--platform=$BUILDPLATFORM`, `GOOS` and `GOARCH` from the target), so there is no emulation. Base images were already pinned by index digest.
- **Signature.** `cosign sign --recursive` on the index digest signs the index and every platform image in it. Why both: a user or policy that checks the digest it pulls by name finds a signature on the index, and a tool that resolves to one platform digest (a node's runtime, a policy on the resolved digest) finds one on that digest too.
- **SBOM.** An SBOM describes one platform image, so syft scans each platform digest and the SBOM is attached to that digest (`cosign attest --type spdxjson`). The index gets no SBOM. Release assets: `sbom-<name>-<version>-linux-amd64.spdx.json` and `-linux-arm64`. Nothing was removed for amd64.
- **Provenance.** `actions/attest-build-provenance` runs for the index digest and for each platform digest.
- **Verify.** `hack/verify-release.sh` takes the index digest, checks its signature and provenance, reads the index (always, also with `--no-sbom`, which skips only the SBOM check) (`docker buildx imagetools inspect --raw` or `crane manifest`, and `jq`), and checks signature, SBOM and provenance of each platform in `--platforms` (default both). A platform in the index that is not in `--platforms` (other than the unknown/unknown attestation entries) is a failure. A reference that is a single manifest (the amd64-only `v0.3.0-rc.1`) is checked as one image.
- **Dry run.** Builds both platforms into an OCI archive (nothing pushed) and makes both SBOMs from it. It cannot start the image: the job `arm64-start` runs after a real push only.
- **Not proven.** No tag has released these images. The dry run makes one SBOM file per platform from the OCI archive, but it does not check that the arm64 file describes arm64 packages, so it shows that both files are made, not that each holds its own platform. Only `stub-model` is started on arm64 (the `arm64` job in `ci.yml`, and `arm64-start` after a push).

## Proof note (2026-12-09)

This note records what ran. It changes no decision and no status. The statements above that say "unverified" or "no tag has released these images" were true when they were written.

- The tag `v0.3.0-rc.2` (commit `e612ee0`) went through `release.yml` green ([run 48271563595](https://github.com/openagentix/openagentix/actions/runs/48271563595)): one multi-platform image (linux/amd64 and linux/arm64) per service under `ghcr.io/openagentix/<name>:0.3.0-rc.2`, the OCI chart, keyless cosign signatures, SBOMs, build provenance, and `hack/verify-release.sh` as the gate before the GitHub pre-release was created. It has 23 assets. The cosign signature format and `gh attestation verify` on the chart therefore worked inside that run.
- The packages are public (an anonymous pull of every image and of the chart answers HTTP 200).
- Amendment 1 and 2, live: `e2e-release` installed the quick start from those images with `RELEASE_VERSION=v0.3.0-rc.2`, no build, no login, on a fresh kind cluster with the stub model. Smoke test 27 passed, 0 failed, on a linux/amd64 runner ([run 48275751603](https://github.com/openagentix/openagentix/actions/runs/48275751603)) and on a linux/arm64 runner ([run 48276845527](https://github.com/openagentix/openagentix/actions/runs/48276845527)).
- `v0.3.0-rc.1` built, pushed and signed its images and chart (linux/amd64 only), then failed at the release step (the body was too long, fixed in #311). It has no release page.
- Limits: quick start profile, stub model and kind on GitHub runners only. arm64 was proven on a GitHub arm64 runner, not on Apple silicon. The gate ran inside the workflow; running `hack/verify-release.sh` on a machine outside it was not done. The git tag is not signed. The full demo from release images is not proven. There is no final 0.3.0 release.
