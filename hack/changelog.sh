#!/usr/bin/env bash
# Changelog fragments: one small file per pull request in changelog.d/, collected into CHANGELOG.md at release time.
#
#   hack/changelog.sh check [BASE [HEAD]]       the pull request check (CI). Validates every fragment (name, section, text). A change to a
#                                               user-visible path needs a fragment, or a direct edit of CHANGELOG.md (accepted until the cut-over,
#                                               see CHANGELOG_ALLOW_DIRECT), or the marker "no changelog" (below).
#   hack/changelog.sh check --release           the release check: fails while fragments are still waiting (run collect first).
#   hack/changelog.sh collect VERSION DATE      writes the fragments (and anything still written by hand under [Unreleased]) into CHANGELOG.md as
#                                               "## [VERSION] - DATE" in the section order Added, Changed, Fixed, Security, and removes the fragments.
#   hack/changelog.sh collect --unreleased      prints the [Unreleased] section as it will look at release (by-hand text plus fragments); changes nothing.
#
# A fragment is changelog.d/<issue-or-slug>.<added|changed|fixed|security|docs>.md. The text is one entry. A fragment whose first line does not
# start with "- " is one bullet (its other lines are indented under it); a fragment that starts with "- " is written as it is (several bullets).
# "docs" entries go under Changed and start with "Docs: ".
#
# The marker "no changelog" is the label `no-changelog` on the pull request (env PR_LABELS, comma separated) or a line "No changelog: <reason>"
# in the pull request description (env PR_BODY). Both are read when the job runs: rerun the job after you add one.
#
# Environment: CHANGELOG_FILE (default CHANGELOG.md), CHANGELOG_DIR (default changelog.d), CHANGELOG_ALLOW_DIRECT (default 1; 0 once nobody edits
# [Unreleased] by hand any more).
set -euo pipefail

CL=${CHANGELOG_FILE:-CHANGELOG.md}
DIR=${CHANGELOG_DIR:-changelog.d}
ALLOW_DIRECT=${CHANGELOG_ALLOW_DIRECT:-1}

die() { echo "changelog: $*" >&2; exit 1; }

# paths a user can see; test files and Markdown are not counted
VISIBLE='^(charts|services|bridges|tools|components|examples|console)/|^(install|uninstall)\.sh$'
NOT_VISIBLE='(_test\.go|\.test\.[jt]s|\.spec\.[jt]s|_test\.py|-test\.sh|_test\.sh|\.md)$|/tests?/|/testdata/|/e2e/|/test_[^/]*\.py$'

NAME_RE='^[A-Za-z0-9][A-Za-z0-9_-]*\.(added|changed|fixed|security|docs)\.md$'

# fragment files, sorted by name, one per line (README.md and dot files are not fragments)
list_fragments() {
  [ -d "$DIR" ] || return 0
  # shellcheck disable=SC2012
  ls -1 "$DIR" | LC_ALL=C sort | while IFS= read -r f; do
    case $f in README.md|.*) continue ;; esac
    [ -f "$DIR/$f" ] && printf '%s\n' "$f"
  done
  return 0
}

# validate every fragment; prints every problem, returns 1 if any
validate_fragments() {
  local bad=0 f
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    if ! [[ $f =~ $NAME_RE ]]; then
      echo "changelog: bad fragment name '$DIR/$f': want <issue-or-slug>.<added|changed|fixed|security|docs>.md, for example 194-console-flake.fixed.md" >&2; bad=1; continue
    fi
    if [ -z "$(tr -d '[:space:]' < "$DIR/$f")" ]; then
      echo "changelog: $DIR/$f is empty" >&2; bad=1; continue
    fi
    if grep -Eq '^#' "$DIR/$f"; then
      echo "changelog: $DIR/$f has a heading line (starts with #): write the entry text only" >&2; bad=1
    fi
    if grep -q $'\xe2\x80\x94' "$DIR/$f"; then
      echo "changelog: $DIR/$f has an em dash: the docs rules say no em dashes" >&2; bad=1
    fi
    if [ -n "$(head -n1 "$DIR/$f" | tr -d '[:space:]')" ]; then :; else
      echo "changelog: $DIR/$f starts with a blank line" >&2; bad=1
    fi
  done < <(list_fragments)
  return $bad
}

heading_of() { # kind -> section heading
  case $1 in
    added) echo Added ;; changed|docs) echo Changed ;; fixed) echo Fixed ;; security) echo Security ;;
  esac
}

# one fragment as Markdown list text
render_fragment() { # file kind
  local file=$1 kind=$2 prefix=''
  [ "$kind" = docs ] && prefix='Docs: '
  awk -v prefix="$prefix" '
    { line[NR] = $0 }
    END {
      n = NR; while (n > 0 && line[n] ~ /^[ \t]*$/) n--
      bullets = (line[1] ~ /^- /)
      for (i = 1; i <= n; i++) {
        l = line[i]
        if (i == 1) {
          if (bullets) { if (prefix != "" && l !~ /^- Docs:/) sub(/^- /, "- " prefix, l); print l }
          else { if (prefix != "" && l !~ /^Docs:/) l = prefix l; print "- " l }
        } else if (bullets || l ~ /^[ \t]*$/) print l
        else print "  " l
      }
    }' "$file"
}

# the fragments of one section heading into a file (nothing is written when there are none)
render_section() { # heading outfile
  local heading=$1 out=$2 f kind
  : > "$out"
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    kind=${f%.md}; kind=${kind##*.}
    [ "$(heading_of "$kind")" = "$heading" ] || continue
    render_fragment "$DIR/$f" "$kind" >> "$out"
  done < <(list_fragments)
}

# the text under [Unreleased]: after its heading, up to the next "## " heading or the link references
unreleased_body() {
  awk '
    on && /^## / { exit }
    on && /^\[[^]]+\]: / { exit }
    on { print }
    /^## \[Unreleased\]/ { on = 1 }
  ' "$CL"
}

# the merged body: by-hand text and fragments under Added, Changed, Fixed, Security, then any other heading the by-hand text has
merged_body() { # tmpdir
  local tmp=$1 h
  for h in Added Changed Fixed Security; do render_section "$h" "$tmp/frag.$h"; done
  unreleased_body | awk -v tmp="$tmp" '
    function trim(s) { gsub(/^\n+/, "", s); gsub(/\n+$/, "", s); return s }
    function frag(h,   f, l, t) {
      f = tmp "/frag." h; t = ""
      while ((getline l < f) > 0) t = t l "\n"
      close(f); return t
    }
    function emit(h,   b, t) {
      b = trim(body[h]); t = frag(h)
      if (b == "" && t == "") return
      if (printed) print ""
      print "### " h
      if (b != "") print b
      if (t != "") printf "%s", t
      printed = 1
    }
    /^### / { h = substr($0, 5); sub(/[ \t]+$/, "", h); cur = h; if (!(h in seen)) { seen[h] = 1; order[++no] = h }; next }
    cur == "" { intro = intro $0 "\n"; next }
    { body[cur] = body[cur] $0 "\n" }
    END {
      intro = trim(intro)
      if (intro != "") { print intro; printed = 1 }
      n = split("Added Changed Fixed Security", canon, " ")
      for (i = 1; i <= n; i++) { emit(canon[i]); done[canon[i]] = 1 }
      for (i = 1; i <= no; i++) if (!(order[i] in done)) emit(order[i])
    }'
}

cmd_collect() {
  local unreleased=0 version='' date='' arg
  for arg in "$@"; do
    case $arg in
      --unreleased) unreleased=1 ;;
      *) if [ -z "$version" ]; then version=$arg; elif [ -z "$date" ]; then date=$arg; else die "collect: too many arguments"; fi ;;
    esac
  done
  [ -f "$CL" ] || die "$CL not found"
  grep -q '^## \[Unreleased\]' "$CL" || die "$CL has no '## [Unreleased]' heading"
  local tmp; tmp=$(mktemp -d); trap 'rm -rf "$tmp"' RETURN
  validate_fragments || die "fix the fragments above first"
  local body; body=$(merged_body "$tmp")
  if [ "$unreleased" = 1 ]; then
    printf '## [Unreleased]\n\n'
    [ -z "$body" ] || printf '%s\n' "$body"
    return 0
  fi

  [ -n "$version" ] && [ -n "$date" ] || die "usage: collect VERSION DATE | collect --unreleased"
  local num='(0|[1-9][0-9]*)' pre='(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)'
  [[ ${version#v} =~ ^$num\.$num\.$num(-$pre(\.$pre)*)?$ ]] || die "'$version' is not a semantic version (X.Y.Z)"
  version=${version#v}
  [[ $date =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]] || die "'$date' is not a date (YYYY-MM-DD)"
  local n_frag; n_frag=$(list_fragments | grep -c . || true)
  if grep -q "^## \[$version\]" "$CL"; then
    [ "$n_frag" = 0 ] && [ -z "$(printf '%s' "$body" | tr -d '[:space:]')" ] && { echo "changelog: $version is already collected, nothing to do"; return 0; }
    die "$CL already has a '## [$version]' section and there is more to collect: use another version"
  fi
  [ -n "$(printf '%s' "$body" | tr -d '[:space:]')" ] || die "nothing to collect: no fragments in $DIR and nothing under [Unreleased]"

  # head of the file up to and including the Unreleased heading, an empty Unreleased, the new section, the rest from the next "## " heading
  {
    awk '{ print } /^## \[Unreleased\]/ { exit }' "$CL"
    printf '\n## [%s] - %s\n\n%s\n\n' "$version" "$date" "$body"
    awk '
      past && !on && (/^## / || /^\[[^]]+\]: /) { on = 1 }
      on { print }
      /^## \[Unreleased\]/ { past = 1 }
    ' "$CL"
  } > "$tmp/new.md"
  mv "$tmp/new.md" "$CL"
  local f
  while IFS= read -r f; do [ -n "$f" ] && rm -f "$DIR/$f"; done < <(list_fragments)
  echo "changelog: collected $n_frag fragment(s) into $CL as $version"
}

has_label() { # name
  local IFS=','
  for l in ${PR_LABELS:-}; do [ "$(printf '%s' "$l" | tr -d '[:space:]')" = "$1" ] && return 0; done
  return 1
}

check_headings() { # a "## " heading twice means a pasted copy of the file
  [ -f "$CL" ] || return 0
  local dup
  dup=$(grep '^## ' "$CL" | sort | uniq -d || true)
  [ -z "$dup" ] || { printf 'changelog: %s has this heading more than once: %s\n' "$CL" "$(printf '%s' "$dup" | tr '\n' ';')" >&2; return 1; }
}

cmd_check() {
  check_headings || exit 1
  if [ "${1:-}" = "--release" ]; then
    validate_fragments || exit 1
    local left; left=$(list_fragments | tr '\n' ' ')
    [ -z "${left// /}" ] || die "fragments are still waiting in $DIR ($left): run 'hack/changelog.sh collect VERSION DATE' and commit it before the tag"
    echo "changelog: no fragments waiting"; return 0
  fi
  validate_fragments || exit 1
  local base=${1:-} head=${2:-HEAD}
  if [ -z "$base" ] || [ "${base//0/}" = "" ] || ! git cat-file -e "$base^{commit}" 2>/dev/null; then
    echo "changelog: no usable base, fragments are valid, nothing else checked"; return 0
  fi
  local files visible frags direct
  files=$(git diff --name-only "$base" "$head")
  visible=$(printf '%s\n' "$files" | grep -E "$VISIBLE" | grep -Ev "$NOT_VISIBLE" || true)
  frags=$(git diff --name-only --diff-filter=ACMR "$base" "$head" -- "$DIR" | grep -Ev "(^|/)(README\.md|\.[^/]*)$" || true)
  direct=$(printf '%s\n' "$files" | grep -Fx "$CL" || true)
  if [ -z "$visible" ]; then echo "changelog: no user-visible path changed"; return 0; fi
  if [ -n "$frags" ]; then echo "changelog: fragment present"; return 0; fi
  if [ -n "$direct" ] && [ "$ALLOW_DIRECT" = 1 ]; then echo "changelog: direct edit of $CL accepted (cut-over not done)"; return 0; fi
  if has_label no-changelog; then echo "changelog: label no-changelog"; return 0; fi
  if printf '%s\n' "${PR_BODY:-}" | grep -Eiq '^[[:space:]]*no changelog:[[:space:]]*[^[:space:]]'; then echo "changelog: 'No changelog:' line in the description"; return 0; fi
  {
    echo "changelog: this change touches paths a user can see and has no changelog entry:"
    printf '%s\n' "$visible" | sed 's/^/  /' | head -10
    echo "Add a fragment, for example $DIR/<issue>.fixed.md (kinds: added, changed, fixed, security, docs), see $DIR/README.md."
    echo "If no user can see the change (test, CI, refactor), put a line 'No changelog: <reason>' in the pull request description, or the label no-changelog, and rerun this job."
  } >&2
  exit 1
}

case ${1:-} in
  check) shift; cmd_check "$@" ;;
  collect) shift; cmd_collect "$@" ;;
  ''|-h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; [ -n "${1:-}" ] || exit 0 ;;
  *) die "unknown mode '$1' (check or collect)" ;;
esac
