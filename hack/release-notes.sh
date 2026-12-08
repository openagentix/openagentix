#!/usr/bin/env bash
# Release notes from CHANGELOG.md, and the tag check the release workflow runs first.
#
#   hack/release-notes.sh <tag|version> [CHANGELOG.md] [--digests FILE --registry PREFIX --chart OCI_REF]
#                        [--max-chars N --changelog-url URL]
#
# Prints the body of the "## [X.Y.Z]" section (without its heading). Exit 1 with a message on stderr when the tag is
# not a semantic version (vX.Y.Z or vX.Y.Z-prerelease; no build metadata), the changelog is missing, the section
# is missing or the section is empty. "Unreleased" is never a release.
# With --digests FILE (lines "<image name> sha256:<64 hex>") the body ends with a table of image references by digest;
# --registry gives the prefix (default ghcr.io/openagentix) and --chart the chart reference to list.
# With --max-chars N: a section longer than N characters (GitHub refuses a release body over 125000) is cut down to its intro
# (the text before the first "### " heading) and, for each "### " heading, the number of entries, with a link to --changelog-url
# for the full text. Too long without --changelog-url is an error: a release never drops text without saying where it is.
set -euo pipefail

die() { echo "release-notes: $*" >&2; exit 1; }

tag=${1:-}; [ $# -gt 0 ] && shift
changelog=CHANGELOG.md
if [ $# -gt 0 ] && [ "${1#--}" = "$1" ]; then changelog=$1; shift; fi
digests=''; registry=ghcr.io/openagentix; chart=''; maxchars=''; clurl=''
while [ $# -gt 0 ]; do
  case $1 in
    --digests)  digests=${2:-}; shift 2 ;;
    --registry) registry=${2:-}; shift 2 ;;
    --chart)    chart=${2:-}; shift 2 ;;
    --max-chars) maxchars=${2:-}; shift 2 ;;
    --changelog-url) clurl=${2:-}; shift 2 ;;
    *) die "unknown argument: $1" ;;
  esac
done

ver=${tag#v}
num='(0|[1-9][0-9]*)'
pre='(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)'
re="^$num\\.$num\\.$num(-$pre(\\.$pre)*)?$"
[[ $ver =~ $re ]] || die "'$tag' is not a semantic version tag (want vX.Y.Z, for example v0.3.0)"

[ -f "$changelog" ] || die "$changelog not found"

# awk, not sed: take the lines after the exact heading until the next "## " heading or a link reference line.
body=$(awk -v h="## [$ver]" '
  index($0, h) == 1 && (length($0) == length(h) || substr($0, length(h) + 1, 1) == " ") { on = 1; next }
  on && /^## / { exit }
  on && /^\[[^]]+\]: / { exit }
  on { print }
' "$changelog")
# trim leading and trailing blank lines
body=$(printf '%s\n' "$body" | sed -e '/./,$!d' | sed -e ':a' -e '/^\n*$/{$d;N;ba' -e '}')
[ -n "$(printf '%s' "$body" | tr -d '[:space:]')" ] || die "$changelog has no non-empty '## [$ver]' section: write it before the tag"

if [ -n "$maxchars" ]; then
  [[ $maxchars =~ ^[1-9][0-9]*$ ]] || die "--max-chars wants a positive number, got '$maxchars'"
  if [ "${#body}" -gt "$maxchars" ]; then
    [ -n "$clurl" ] || die "the '## [$ver]' section has ${#body} characters, more than --max-chars $maxchars: give --changelog-url"
    body=$(printf '%s\n' "$body" | awk -v url="$clurl" '
      function flush() { if (h != "") printf "%s\n\n%d %s. Full text in the changelog.\n\n", h, n, (n == 1 ? "entry" : "entries") }
      /^### / { flush(); h = $0; n = 0; seen = 1; next }
      !seen { print; next }
      /^- / { n++ }
      END { flush(); printf "This section is too long for a release page. The full list of changes: %s\n", url }')
  fi
fi

printf '%s\n' "$body"

if [ -n "$digests" ]; then
  [ -f "$digests" ] || die "digest file $digests not found"
  echo
  echo "### Images"
  echo
  echo "Pull by digest. Each digest is the image index (linux/amd64 and linux/arm64); the tag \`$ver\` points at the same index."
  echo
  echo '```'
  while read -r name dg extra; do
    [ -n "${name:-}" ] || continue
    [ -z "${extra:-}" ] || die "bad line in $digests: '$name $dg $extra'"
    [[ $dg =~ ^sha256:[0-9a-f]{64}$ ]] || die "bad digest for '$name' in $digests"
    echo "$registry/$name@$dg"
  done < "$digests"
  echo '```'
  if [ -n "$chart" ]; then
    echo
    echo "### Chart"
    echo
    echo '```'
    echo "helm install openagentix $chart --version $ver"
    echo '```'
  fi
fi
