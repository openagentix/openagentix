#!/usr/bin/env bash
# Verify OpenAgentix release artefacts: that each image and the chart was signed by the release workflow of this
# repository for a tag push (keyless cosign, GitHub OIDC), that each image has its SPDX SBOM attestation, that each has
# a build provenance attestation (gh attestation verify), and that the release files match the signed checksums file
# and each has provenance too.
#
#   hack/verify-release.sh [--tag vX.Y.Z] [--repo owner/name] [--no-sbom] [--no-provenance] [--dry-run]
#                          [--platforms linux/amd64,linux/arm64] [--checksums path/to/SHA256SUMS] [REF@sha256:<digest> ...]
#
#   REF            an image or OCI chart by digest, for example ghcr.io/openagentix/kb@sha256:<64 hex>. A tag such as
#                  :0.3.0 is refused: a tag can be moved, a digest cannot. The release notes list every digest. An image
#                  digest is the digest of the image index (linux/amd64 and linux/arm64). The index and each platform image
#                  must have a signature and provenance, and each platform image an SBOM attestation: the script reads the
#                  index with `docker buildx imagetools inspect --raw` (or `crane manifest`) and needs jq for that.
#   --platforms    the platforms the index must hold, each checked on its own (default linux/amd64,linux/arm64). An
#                  image that is a single manifest, not an index, is checked as one image.
#   --tag          accept only signatures made by the workflow run of this tag (recommended). Without it, a signature
#                  of the release workflow from any vX.Y.Z tag is accepted. Note: anyone who may push a v* tag to the
#                  repository, on any commit, gets a matching signature; a tag ruleset is what limits that.
#   --repo         the repository that released it (default openagentix/openagentix).
#   --no-sbom      skip the SBOM attestation check only (the chart has no SBOM); an image index is still read and checked.
#   --no-provenance skip `gh attestation verify` (it needs gh 2.83 or newer and a GitHub login).
#   --checksums    verify SHA256SUMS with the bundle next to it (SHA256SUMS.sigstore.json), then every file it lists,
#                  in the directory of SHA256SUMS, and the provenance of each file. Download the files first:
#                  gh release download vX.Y.Z
#   --dry-run      print the commands, run nothing.
#
# Needs cosign v3 (gh for provenance; jq and docker buildx or crane for an image index). Exit 0: every check passed. 1: a check failed. 2: bad usage or a missing tool.
# Guide: docs/diary/guide/verify-release.md. Tests: hack/ci/verify-release-test.sh (fake cosign and gh).
set -uo pipefail

ISSUER=https://token.actions.githubusercontent.com
WORKFLOW=.github/workflows/release.yml
repo=openagentix/openagentix tag="" sbom=1 prov=1 dry=0 sums="" platforms="linux/amd64,linux/arm64"
refs=()

usage(){ sed -n '2,26p' "$0" | sed 's/^# \{0,1\}//'; }
die(){ echo "verify-release: $*" >&2; exit 2; }

while [ $# -gt 0 ]; do
  case $1 in
    --tag)           [ $# -ge 2 ] || die "--tag needs a value"; tag=$2; shift 2 ;;
    --repo)          [ $# -ge 2 ] || die "--repo needs a value"; repo=$2; shift 2 ;;
    --checksums)     [ $# -ge 2 ] || die "--checksums needs a file"; sums=$2; shift 2 ;;
    --platforms)     [ $# -ge 2 ] || die "--platforms needs a list"; platforms=$2; shift 2 ;;
    --no-sbom)       sbom=0; shift ;;
    --no-provenance) prov=0; shift ;;
    --dry-run)       dry=1; shift ;;
    -h|--help)       usage; exit 0 ;;
    -*)              die "unknown option: $1 (see --help)" ;;
    *)               refs+=("$1"); shift ;;
  esac
done

num='(0|[1-9][0-9]*)'
[ -z "$tag" ] || [[ $tag =~ ^v$num\.$num\.$num(-[0-9A-Za-z.-]+)?$ ]] || die "'$tag' is not a release tag (want vX.Y.Z, for example v0.3.0)"
[[ $repo =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]*/[A-Za-z0-9_.][A-Za-z0-9_.-]*$ ]] || die "'$repo' is not owner/name"
for r in "${refs[@]+"${refs[@]}"}"; do
  [[ $r =~ ^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+@sha256:[0-9a-f]{64}$ ]] \
    || die "'$r' is not a reference by digest (want registry/name@sha256:<64 hex>; a tag can be moved, a digest cannot)"
done
IFS=, read -r -a plat <<< "$platforms"
[ ${#plat[@]} -gt 0 ] || die "--platforms needs at least one platform"
for p in "${plat[@]}"; do [[ $p =~ ^[a-z0-9]+/[a-z0-9]+$ ]] || die "'$p' is not a platform (want os/arch, for example linux/arm64)"; done
if [ -n "$sums" ]; then [ -f "$sums" ] || die "checksums file '$sums' not found"; fi
[ ${#refs[@]} -gt 0 ] || [ -n "$sums" ] || die "nothing to check: give a reference by digest or --checksums (see --help)"

# The signer: the release workflow of this repository, run for a tag. Same values as docs/diary/guide/verify-release.md.
# Only a tag push makes a release, so the trigger must be `push`.
if [ -n "$tag" ]; then
  id="https://github.com/$repo/$WORKFLOW@refs/tags/$tag"
  identity=(--certificate-identity "$id")
  gh_identity=(--cert-identity "$id" --source-ref "refs/tags/$tag")
else
  re_repo=$(printf '%s' "$repo" | sed 's/[.]/\\./g')
  id_re="^https://github\\.com/$re_repo/\\.github/workflows/release\\.yml@refs/tags/v[0-9]+\\.[0-9]+\\.[0-9]+(-[0-9A-Za-z.-]+)?\$"
  identity=(--certificate-identity-regexp "$id_re")
  gh_identity=(--cert-identity-regex "$id_re")
fi
signer=("${identity[@]}" --certificate-oidc-issuer "$ISSUER" --certificate-github-workflow-trigger push)

if [ "$dry" = 0 ]; then
  command -v cosign >/dev/null 2>&1 || die "cosign is not installed (https://docs.sigstore.dev/cosign/system_config/installation/)"
  if [ "$prov" = 1 ]; then
    command -v gh >/dev/null 2>&1 || die "gh is not installed; install it or pass --no-provenance"
  fi
  if [ ${#refs[@]} -gt 0 ]; then
    command -v jq >/dev/null 2>&1 || die "jq is not installed (needed to read the platforms of an image index)"
    if docker buildx version >/dev/null 2>&1; then lister=docker
    elif command -v crane >/dev/null 2>&1; then lister=crane
    else die "neither 'docker buildx' nor crane is installed (needed to read the platforms of an image index)"; fi
  fi
fi

passed=0 failed=0
check(){ # check <label> <command...>: run quietly, report one line
  local label=$1; shift
  if [ "$dry" = 1 ]; then echo "would run: $*"; return 0; fi
  local err; err=$(mktemp)
  if "$@" >/dev/null 2>"$err"; then
    echo "  ok   $label"; passed=$((passed + 1))
  else
    echo "  FAIL $label"; sed 's/^/       /' "$err" | tail -5; failed=$((failed + 1))
  fi
  rm -f "$err"
}

read_index(){ # read_index <ref>: the manifest of a reference, as JSON
  if [ "$lister" = docker ]; then docker buildx imagetools inspect --raw "$1"; else crane manifest "$1"; fi
}
platform_checks(){ # platform_checks <label> <ref>: signature, SBOM and provenance of one platform image
  check "signature [$1] $2" cosign verify "${signer[@]}" --certificate-github-workflow-repository "$repo" "$2"
  if [ "$sbom" = 1 ]; then check "SBOM attestation (SPDX) [$1] $2" cosign verify-attestation --type spdxjson "${signer[@]}" --certificate-github-workflow-repository "$repo" "$2"; fi
  if [ "$prov" = 1 ]; then check "build provenance [$1] $2" gh attestation verify "oci://$2" --repo "$repo" "${gh_identity[@]}"; fi
}

for r in "${refs[@]+"${refs[@]}"}"; do
  # the reference itself: the image index for an image, the image for a chart
  check "signature $r" cosign verify "${signer[@]}" --certificate-github-workflow-repository "$repo" "$r"
  if [ "$prov" = 1 ]; then
    check "build provenance $r" gh attestation verify "oci://$r" --repo "$repo" "${gh_identity[@]}"
  fi
  # An image digest is the digest of an index: every platform of it is checked, whatever the flags. --no-sbom and
  # --no-provenance only leave out their own check. (The SBOM is attached to the platform digest, not to the index.)
  base=${r%@*}
  if [ "$dry" = 1 ]; then
    for p in "${plat[@]}"; do platform_checks "$p" "$base@<digest of $p in the index>"; done
    continue
  fi
  if ! m=$(read_index "$r" 2>&1); then
    echo "  FAIL read the manifest of $r"; printf '%s\n' "$m" | tail -3 | sed 's/^/       /'; failed=$((failed + 1)); continue
  fi
  if ! printf '%s' "$m" | jq -e '.manifests | type == "array"' >/dev/null 2>&1; then
    # one image manifest (not an index: a chart, or an image released before multi-platform images): its SBOM, when
    # there is one, is attached to the reference itself
    if [ "$sbom" = 1 ]; then check "SBOM attestation (SPDX) $r" cosign verify-attestation --type spdxjson "${signer[@]}" --certificate-github-workflow-repository "$repo" "$r"; fi
    continue
  fi
  for p in "${plat[@]}"; do
    d=$(printf '%s' "$m" | jq -r --arg os "${p%/*}" --arg arch "${p#*/}" '[.manifests[] | select(.platform.os == $os and .platform.architecture == $arch)][0].digest // empty')
    if [[ $d =~ ^sha256:[0-9a-f]{64}$ ]]; then
      platform_checks "$p" "$base@$d"
    else
      echo "  FAIL platform $p is not in the image index $r"; failed=$((failed + 1))
    fi
  done
  # a platform that was not asked for is a failure too (the attestation entries, unknown/unknown, are not platforms)
  while read -r have; do
    [ -n "$have" ] || continue
    found=0; for p in "${plat[@]}"; do [ "$p" = "$have" ] && found=1; done
    if [ "$found" = 0 ]; then echo "  FAIL platform $have is in the image index $r but not in --platforms"; failed=$((failed + 1)); fi
  done < <(printf '%s' "$m" | jq -r '.manifests[] | select(.platform.os != "unknown") | "\(.platform.os)/\(.platform.architecture)"')
done

if [ -n "$sums" ]; then
  bundle="$sums.sigstore.json"
  if [ "$dry" = 1 ] || [ -f "$bundle" ]; then
    check "signature of $sums" cosign verify-blob --bundle "$bundle" "${signer[@]}" "$sums"
  else
    echo "  FAIL signature of $sums (no bundle $bundle; download it with the other assets)"; failed=$((failed + 1))
  fi
  if command -v sha256sum >/dev/null 2>&1; then shasum_cmd=(sha256sum -c); else shasum_cmd=(shasum -a 256 -c); fi
  dir=$(dirname "$sums") base=$(basename "$sums")
  if [ "$dry" = 1 ]; then echo "would run: (cd $dir && ${shasum_cmd[*]} $base)"
  elif (cd "$dir" && "${shasum_cmd[@]}" "$base") >/dev/null 2>&1; then
    echo "  ok   checksums of the files listed in $sums"; passed=$((passed + 1))
  else
    echo "  FAIL checksums of the files listed in $sums (a file is missing or changed)"; failed=$((failed + 1))
  fi
  if [ "$prov" = 1 ]; then
    while read -r _ name; do
      name=${name#\*}
      [ -n "$name" ] || continue
      check "build provenance $dir/$name" gh attestation verify "$dir/$name" --repo "$repo" "${gh_identity[@]}"
    done < "$sums"
  fi
fi

[ "$dry" = 1 ] && { echo "dry run: nothing was verified"; exit 0; }
if [ "$failed" = 0 ]; then echo "all $passed checks passed"; exit 0; fi
echo "$failed of $((passed + failed)) checks failed"; exit 1
