#!/usr/bin/env bash
# Tests for hack/verify-release.sh with a fake cosign and a fake gh (nothing is fetched, nothing is signed).
# The fakes log their arguments, one call per line, and fail when FAKE_FAIL is a substring of the call.
set -u
cd "$(dirname "$0")/../.." || exit 1
S=hack/verify-release.sh
[ -x "$S" ] || { echo "FAIL $S missing or not executable"; exit 1; }
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
mkdir -p "$D/bin"
for tool in cosign gh; do
  cat > "$D/bin/$tool" <<EOT
#!/usr/bin/env bash
echo "$tool \$*" >> "\$FAKE_LOG"
if [ -n "\${FAKE_FAIL:-}" ]; then case "$tool \$*" in *"\$FAKE_FAIL"*) echo "fake $tool: no matching signature" >&2; exit 1 ;; esac; fi
exit 0
EOT
  chmod +x "$D/bin/$tool"
done
# fake docker: `buildx version` works, `buildx imagetools inspect --raw <ref>` prints the manifest in $FAKE_MANIFEST
cat > "$D/bin/docker" <<'EOT'
#!/usr/bin/env bash
echo "docker $*" >> "$FAKE_LOG"
case "$*" in
  "buildx version") echo "github.com/docker/buildx v0.39.0"; exit 0 ;;
  "buildx imagetools inspect --raw "*) [ -f "${FAKE_MANIFEST:-}" ] || { echo "fake docker: no manifest" >&2; exit 1; }; cat "$FAKE_MANIFEST"; exit 0 ;;
esac
exit 1
EOT
chmod +x "$D/bin/docker"
export PATH="$D/bin:$PATH" FAKE_LOG="$D/log" FAKE_MANIFEST="$D/manifest.json"
run(){ : > "$FAKE_LOG"; out=$("$S" "$@" 2>&1); rc=$?; }
calls(){ grep -c -- "$1" "$FAKE_LOG"; }

H=$(printf 'a%.0s' $(seq 64))
IMG="ghcr.io/openagentix/kb@sha256:$H"
CHART="ghcr.io/openagentix/charts/openagentix@sha256:$H"
HA=$(printf 'b%.0s' $(seq 64)); HB=$(printf 'c%.0s' $(seq 64)); HX=$(printf 'd%.0s' $(seq 64))
# an image index with two platforms and an attestation entry (unknown/unknown) that must be ignored
cat > "$D/manifest.json" <<EOT
{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[
 {"digest":"sha256:$HA","platform":{"architecture":"amd64","os":"linux"}},
 {"digest":"sha256:$HB","platform":{"architecture":"arm64","os":"linux","variant":"v8"}},
 {"digest":"sha256:$HX","platform":{"architecture":"unknown","os":"unknown"}}]}
EOT
IMGA="ghcr.io/openagentix/kb@sha256:$HA"; IMGB="ghcr.io/openagentix/kb@sha256:$HB"
ISSUER="--certificate-oidc-issuer https://token.actions.githubusercontent.com"
ID_TAG="https://github.com/openagentix/openagentix/.github/workflows/release.yml@refs/tags/v1.2.3"
ID_RE='^https://github\.com/openagentix/openagentix/\.github/workflows/release\.yml@refs/tags/v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'

# one image, pinned tag: signature, SBOM attestation, provenance, exact identity
run --tag v1.2.3 "$IMG"
t "image with tag: exit 0" "$rc" 0
TRIG="--certificate-github-workflow-trigger push"
t "cosign verify called once with the exact identity and the push trigger" "$(calls "cosign verify --certificate-identity $ID_TAG $ISSUER $TRIG --certificate-github-workflow-repository openagentix/openagentix $IMG")" 1
t "SBOM attestation checked as spdxjson, once per platform image" "$(calls "cosign verify-attestation --type spdxjson --certificate-identity $ID_TAG $ISSUER $TRIG")" 2
t "SBOM attestation of the amd64 platform image" "$(calls "cosign verify-attestation --type spdxjson .* $IMGA")" 1
t "SBOM attestation of the arm64 platform image" "$(calls "cosign verify-attestation --type spdxjson .* $IMGB")" 1
t "no SBOM attestation asked of the index itself" "$(calls "cosign verify-attestation .* $IMG")" 0
t "signature of each platform image" "$(calls "cosign verify --certificate-identity $ID_TAG $ISSUER $TRIG --certificate-github-workflow-repository openagentix/openagentix ghcr.io/openagentix/kb@sha256:[bc]")" 2
t "provenance of each platform image" "$(calls "gh attestation verify oci://ghcr.io/openagentix/kb@sha256:[bc]")" 2
t "the index was read once" "$(calls "docker buildx imagetools inspect --raw $IMG")" 1
t "the attestation entry (unknown/unknown) is not checked" "$(calls "sha256:$HX")" 0
t "provenance: gh with the exact identity and the tag ref" "$(calls "gh attestation verify oci://$IMG --repo openagentix/openagentix --cert-identity $ID_TAG --source-ref refs/tags/v1.2.3")" 1
t "provenance: no --signer-workflow (gh refuses it with --cert-identity)" "$(calls 'signer-workflow')" 0
t "summary says all checks passed" "$(printf '%s\n' "$out" | grep -c '^all 8 checks passed')" 1

# no tag: identity regexp for any release tag of the workflow, no --source-ref
run "$IMG"
t "no tag: exit 0" "$rc" 0
t "no tag: identity regexp (index and both platforms)" "$(grep -cF -- "cosign verify --certificate-identity-regexp $ID_RE" "$FAKE_LOG")" 3
t "no tag: no exact identity" "$(calls 'certificate-identity https')" 0
t "no tag: no source-ref" "$(calls 'source-ref')" 0
t "no tag: gh uses the same identity regexp" "$(grep -cF -- "gh attestation verify oci://$IMG --repo openagentix/openagentix --cert-identity-regex $ID_RE" "$FAKE_LOG")" 1

# another repository (a fork that releases): identity and repo follow, dots escaped in the regexp
run --repo some-org/open.agentix "$IMG"
t "repo flag: regexp escapes the dot (signature, SBOM, provenance)" "$(grep -cF 'some-org/open\.agentix/\.github' "$FAKE_LOG")" 8
t "repo flag: gh gets the repo" "$(calls 'gh attestation verify .* --repo some-org/open.agentix ')" 3

# the chart has no SBOM: --no-sbom skips that check only
# a chart is one OCI manifest, not an index
printf '{"schemaVersion":2,"config":{},"layers":[]}\n' > "$D/manifest-chart.json"
FAKE_MANIFEST="$D/manifest-chart.json" run --tag v1.2.3 --no-sbom "$CHART"
t "chart: exit 0" "$rc" 0
t "chart: no verify-attestation" "$(calls 'verify-attestation')" 0
t "chart: signature still checked" "$(calls "cosign verify .*$CHART")" 1
t "chart: 2 checks" "$(printf '%s\n' "$out" | grep -c '^all 2 checks passed')" 1
# --no-sbom skips the SBOM check and nothing else: an image index is still read and every platform checked
run --tag v1.2.3 --no-sbom "$IMG"
t "no-sbom on an image: exit 0" "$rc" 0
t "no-sbom on an image: the index is read" "$(calls "docker buildx imagetools inspect --raw $IMG")" 1
t "no-sbom on an image: signature of each platform" "$(calls "cosign verify .*ghcr.io/openagentix/kb@sha256:[bc]")" 2
t "no-sbom on an image: provenance of each platform" "$(calls "gh attestation verify oci://ghcr.io/openagentix/kb@sha256:[bc]")" 2
t "no-sbom on an image: no SBOM check" "$(calls 'verify-attestation')" 0
t "no-sbom on an image: 6 checks" "$(printf '%s\n' "$out" | grep -c '^all 6 checks passed')" 1
FAKE_FAIL="sha256:$HB" run --tag v1.2.3 --no-sbom "$IMG"
t "no-sbom: an unsigned arm64 platform image still fails" "$rc" 1
FAKE_MANIFEST="$D/manifest-amd64.json" run --tag v1.2.3 --no-sbom "$IMG"
t "no-sbom: an index without arm64 still fails" "$rc" 1
run --dry-run --tag v1.2.3 --no-sbom "$IMG"
t "no-sbom dry run: platform signatures are printed" "$(printf '%s\n' "$out" | grep -c 'would run: cosign verify .*digest of linux/arm64')" 1
t "no-sbom dry run: no SBOM command" "$(printf '%s\n' "$out" | grep -c 'verify-attestation')" 0

# --no-provenance skips gh (for a user without a GitHub login)
run --tag v1.2.3 --no-provenance "$IMG"
t "no-provenance: gh not called" "$(calls '^gh ')" 0

# several references: every one is checked, and a failure in one is reported and fails the run
FAKE_FAIL="ghcr.io/openagentix/notify" run --tag v1.2.3 "$IMG" "ghcr.io/openagentix/notify@sha256:$H"
t "a missing signature fails the run" "$rc" 1
t "both references were checked (index and two platforms each)" "$(calls '^cosign verify --certificate')" 6
t "the failure names the reference" "$(printf '%s\n' "$out" | grep -c "FAIL .*ghcr.io/openagentix/notify")" 8
t "the good reference is ok" "$(printf '%s\n' "$out" | grep -c "ok .*ghcr.io/openagentix/kb@")" 8
FAKE_FAIL="verify-attestation" run --tag v1.2.3 "$IMG"
t "a missing SBOM attestation fails" "$rc" 1
FAKE_FAIL="attestation verify" run --tag v1.2.3 "$IMG"
t "a missing provenance attestation fails" "$rc" 1

# two platforms: each is checked on its own, and a missing or unsigned one fails the run
FAKE_FAIL="sha256:$HB" run --tag v1.2.3 "$IMG"
t "arm64 platform image without a signature fails" "$rc" 1
t "arm64 failure is named" "$(printf '%s\n' "$out" | grep -c "FAIL signature \[linux/arm64\] .*sha256:$HB")" 1
t "amd64 still ok" "$(printf '%s\n' "$out" | grep -c "ok .*\[linux/amd64\]")" 3
FAKE_FAIL="verify-attestation --type spdxjson --certificate-identity $ID_TAG $ISSUER $TRIG --certificate-github-workflow-repository openagentix/openagentix ghcr.io/openagentix/kb@sha256:$HB" run --tag v1.2.3 "$IMG"
t "arm64 platform image without an SBOM attestation fails" "$rc" 1
t "arm64 SBOM failure is named" "$(printf '%s\n' "$out" | grep -c "FAIL SBOM attestation (SPDX) \[linux/arm64\]")" 1
FAKE_FAIL="attestation verify oci://ghcr.io/openagentix/kb@sha256:$HB" run --tag v1.2.3 "$IMG"
t "arm64 platform image without provenance fails" "$rc" 1
cat > "$D/manifest-amd64.json" <<EOT
{"schemaVersion":2,"manifests":[{"digest":"sha256:$HA","platform":{"architecture":"amd64","os":"linux"}}]}
EOT
FAKE_MANIFEST="$D/manifest-amd64.json" run --tag v1.2.3 "$IMG"
t "an index without arm64 fails" "$rc" 1
t "an index without arm64 says which platform" "$(printf '%s\n' "$out" | grep -c 'FAIL platform linux/arm64 is not in the image index')" 1
FAKE_MANIFEST="$D/manifest-amd64.json" run --tag v1.2.3 --platforms linux/amd64 "$IMG"
t "--platforms linux/amd64 accepts an amd64-only index" "$rc" 0
run --tag v1.2.3 --platforms linux/arm64 "$IMG"
t "--platforms linux/arm64 checks arm64 only" "$(calls "cosign verify-attestation .* $IMGB")$(calls "cosign verify-attestation .* $IMGA")" 10
for bad in linux "linux/" "a b/c" ""; do run --tag v1.2.3 --platforms "$bad" "$IMG"; t "refuses platforms '$bad'" "$rc" 2; done
# an index with a platform that is not asked for fails (an unknown/unknown attestation entry is ignored)
cat > "$D/manifest-extra.json" <<EOT
{"schemaVersion":2,"manifests":[
 {"digest":"sha256:$HA","platform":{"architecture":"amd64","os":"linux"}},
 {"digest":"sha256:$HB","platform":{"architecture":"arm64","os":"linux","variant":"v8"}},
 {"digest":"sha256:$HX","platform":{"architecture":"s390x","os":"linux"}},
 {"digest":"sha256:$HX","platform":{"architecture":"unknown","os":"unknown"}}]}
EOT
FAKE_MANIFEST="$D/manifest-extra.json" run --tag v1.2.3 "$IMG"
t "an index with an extra platform fails" "$rc" 1
t "the extra platform is named" "$(printf '%s\n' "$out" | grep -c 'FAIL platform linux/s390x is in the image index .* but not in --platforms')" 1
FAKE_MANIFEST="$D/manifest-extra.json" run --tag v1.2.3 --platforms linux/amd64,linux/arm64,linux/s390x "$IMG"
t "--platforms that lists it accepts it" "$(printf '%s\n' "$out" | grep -c 'FAIL platform')" 0
# one image manifest, not an index (a release made before multi-platform images): checked as one image
printf '{"schemaVersion":2,"config":{},"layers":[]}\n' > "$D/manifest-single.json"
FAKE_MANIFEST="$D/manifest-single.json" run --tag v1.2.3 "$IMG"
t "a single manifest is checked as one image" "$rc" 0
t "a single manifest: 3 checks" "$(printf '%s\n' "$out" | grep -c '^all 3 checks passed')" 1
# the manifest cannot be read: a failure, not a pass
FAKE_MANIFEST="$D/none.json" run --tag v1.2.3 "$IMG"
t "an unreadable index fails" "$rc" 1
t "an unreadable index says so" "$(printf '%s\n' "$out" | grep -c 'FAIL read the manifest of')" 1
FAKE_MANIFEST="$D/none.json" run --tag v1.2.3 --no-sbom "$CHART"
t "chart: an unreadable manifest fails too" "$rc" 1
# neither docker buildx nor crane: a clear error, not a pass
# (a PATH with only the tools the script needs: a hosted runner has a real docker in /usr/bin, which must not be found)
mkdir -p "$D/nodocker"; for x in cosign gh jq bash env sed grep mktemp rm tail cat dirname basename; do ln -sf "$(command -v $x)" "$D/nodocker/$x"; done
PATH="$D/nodocker" run --tag v1.2.3 "$IMG"
t "no docker or crane: exit 2" "$rc" 2
t "no docker or crane: says so" "$(printf '%s\n' "$out" | grep -c "neither 'docker buildx' nor crane")" 1

# dry run: prints the commands, runs nothing
run --dry-run --tag v1.2.3 "$IMG"
t "dry run: exit 0" "$rc" 0
t "dry run: nothing called" "$(wc -l < "$FAKE_LOG" | tr -d ' ')" 0
t "dry run: prints cosign verify (index and two platforms)" "$(printf '%s\n' "$out" | grep -c "would run: cosign verify --certificate-identity $ID_TAG")" 3
t "dry run: prints gh attestation verify" "$(printf '%s\n' "$out" | grep -c 'would run: gh attestation verify')" 3
t "dry run: names both platforms" "$(printf '%s\n' "$out" | grep -c 'digest of linux/arm64 in the index')" 3
t "dry run: the registry is not read" "$(calls 'imagetools')" 0

# refusals: mutable tags, bad digests, bad versions, bad repos, nothing to check, unknown flags
for bad in ghcr.io/openagentix/kb:1.2.3 ghcr.io/openagentix/kb "ghcr.io/openagentix/kb@sha256:abc" "ghcr.io/openagentix/kb@sha256:${H}0" "-x"; do
  run --tag v1.2.3 "$bad"; t "refuses '$bad'" "$rc" 2
done
t "refusal: nothing called" "$(wc -l < "$FAKE_LOG" | tr -d ' ')" 0
for bad in 1.2.3 v1.2 v1.2.3+meta main; do run --tag "$bad" "$IMG"; t "refuses tag '$bad'" "$rc" 2; done
for bad in openagentix "a/b/c" "a b/c" "-r/x"; do run --repo "$bad" "$IMG"; t "refuses repo '$bad'" "$rc" 2; done
run --tag v1.2.3; t "refuses no reference and no checksums" "$rc" 2
run --help; t "help exits 0" "$rc" 0
t "help names the dry run" "$(printf '%s\n' "$out" | grep -q -- '--dry-run' && echo yes)" yes

# checksums file: the signature of the file (bundle next to it), then every listed file
mkdir -p "$D/assets"; printf 'one\n' > "$D/assets/a.spdx.json"; printf 'two\n' > "$D/assets/b.tgz"
( cd "$D/assets" && if command -v sha256sum >/dev/null; then sha256sum a.spdx.json b.tgz; else shasum -a 256 a.spdx.json b.tgz; fi > SHA256SUMS )
: > "$D/assets/SHA256SUMS.sigstore.json"
run --tag v1.2.3 --checksums "$D/assets/SHA256SUMS"
t "checksums: exit 0" "$rc" 0
t "checksums: verify-blob with the bundle" "$(calls "cosign verify-blob --bundle $D/assets/SHA256SUMS.sigstore.json --certificate-identity $ID_TAG $ISSUER $TRIG $D/assets/SHA256SUMS")" 1
t "checksums: listed files ok" "$(printf '%s\n' "$out" | grep -c '^  ok   checksums of the files listed in')" 1
t "checksums: provenance of each listed file" "$(calls "gh attestation verify $D/assets/[ab]\.[a-z.]* --repo openagentix/openagentix --cert-identity $ID_TAG --source-ref refs/tags/v1.2.3")" 2
t "checksums: 2 + 2 checks" "$(printf '%s\n' "$out" | grep -c '^all 4 checks passed')" 1
FAKE_FAIL="b.tgz" run --tag v1.2.3 --checksums "$D/assets/SHA256SUMS"
t "checksums: a file without provenance fails" "$rc" 1
run --tag v1.2.3 --no-provenance --checksums "$D/assets/SHA256SUMS"
t "checksums, no-provenance: gh not called" "$(calls '^gh ')" 0
printf 'changed\n' > "$D/assets/b.tgz"
run --tag v1.2.3 --checksums "$D/assets/SHA256SUMS"
t "checksums: a changed file fails" "$rc" 1
printf 'two\n' > "$D/assets/b.tgz"; rm "$D/assets/SHA256SUMS.sigstore.json"
run --tag v1.2.3 --checksums "$D/assets/SHA256SUMS"
t "checksums: a missing bundle fails" "$rc" 1
t "checksums: missing bundle, cosign not called" "$(calls 'verify-blob')" 0
run --tag v1.2.3 --checksums "$D/nope"
t "checksums: a missing file is refused" "$rc" 2

# no cosign on PATH: a clear error, not a pass
PATH="/usr/bin:/bin" run --tag v1.2.3 "$IMG"
t "no cosign: exit 2" "$rc" 2
t "no cosign: says so" "$(printf '%s\n' "$out" | grep -c 'cosign is not installed')" 1

# the workflow and the docs use the same identity and workflow path as the script
t "workflow file the identity names exists" "$(test -f .github/workflows/release.yml && echo yes)" yes
t "guide names the same identity regexp" "$(grep -qF -- "$ID_RE" docs/diary/guide/verify-release.md 2>/dev/null && echo yes)" yes
W=.github/workflows/release.yml
t "workflow signs in the jobs the guide names (images and chart)" "$(grep -c 'cosign sign --yes' "$W")" 2
t "workflow signs the image index recursively" "$(grep -c 'cosign sign --yes --recursive' "$W")" 1
t "workflow builds linux/amd64 and linux/arm64" "$(grep -cE '^  PLATFORMS: linux/amd64,linux/arm64$' "$W")$(grep -c 'platforms: \${{ env.PLATFORMS }}' "$W")" 11
t "workflow attaches an SBOM to each platform digest" "$(grep -c 'cosign attest --yes --type spdxjson' "$W")" 1
t "workflow gate checks provenance of the release files" "$(grep -c -- '--no-provenance' "$W")" 0
t "release images: no build cache" "$(grep -c 'cache-from\|cache-to' "$W")" 0
t "release images: no-cache" "$(grep -c 'no-cache: true' "$W")" 1
t "buildx version pinned" "$(grep -cE '^ +version: v[0-9]+\.[0-9]+\.[0-9]+$' "$W")" 1
t "BuildKit image pinned by digest" "$(grep -cE 'image=moby/buildkit:v[0-9.]+@sha256:[0-9a-f]{64}' "$W")" 1
t "Dockerfile frontend pinned by digest" "$(grep -cE 'BUILDKIT_SYNTAX=docker/dockerfile:[0-9.]+@sha256:[0-9a-f]{64}' "$W")" 1

if [ "$F" = 0 ]; then echo "verify-release tests passed"; else echo "verify-release tests FAILED"; exit 1; fi
