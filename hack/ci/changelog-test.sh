#!/usr/bin/env bash
# Tests for hack/changelog.sh: fragment names, collect (order, idempotence), --unreleased, the release body read by hack/release-notes.sh, and check.
set -u
cd "$(dirname "$0")/../.." || exit 1
ROOT=$PWD
S=$ROOT/hack/changelog.sh
R=$ROOT/hack/release-notes.sh
[ -x "$S" ] || { echo "FAIL $S missing or not executable"; exit 1; }
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
export CHANGELOG_FILE=$D/CHANGELOG.md CHANGELOG_DIR=$D/changelog.d
mkdir -p "$CHANGELOG_DIR"
cat > "$CHANGELOG_FILE" <<'EOT'
# Changelog

## [Unreleased]

### Fixed
- Written by hand, fixed.
### Known limits
- A limit written by hand.

## [1.0.0] - 2026-01-01

### Added
- Old thing.

[Unreleased]: https://example.invalid/compare
EOT
printf 'The gate keeps its audit key.\nSecond line of the same entry.\n' > "$CHANGELOG_DIR/335-key.added.md"
printf 'A flaky test is fixed.\n' > "$CHANGELOG_DIR/194-flake.fixed.md"
printf 'The sweep page is new.\n' > "$CHANGELOG_DIR/blog.docs.md"
printf -- '- First bullet.\n- Second bullet.\n' > "$CHANGELOG_DIR/multi.security.md"
printf 'Ignored readme.\n' > "$CHANGELOG_DIR/README.md"

# --unreleased renders and changes nothing
cp "$CHANGELOG_FILE" "$D/before.md"
out=$("$S" collect --unreleased); rc=$?
t "unreleased exit 0" "$rc" 0
t "unreleased starts with its heading" "$(printf '%s\n' "$out" | sed -n 1p)" "## [Unreleased]"
t "unreleased: section order" "$(printf '%s\n' "$out" | grep '^### ' | tr '\n' ',')" "### Added,### Changed,### Fixed,### Security,### Known limits,"
t "unreleased: a multi-line entry is one bullet" "$(printf '%s\n' "$out" | grep -c '^  Second line of the same entry.$')" 1
t "unreleased: by-hand text kept before the fragment" "$(printf '%s\n' "$out" | grep -n 'Written by hand\|flaky test' | cut -d: -f2 | cut -c1-8 | tr '\n' ',')" "- Writte,- A flak,"
t "unreleased: docs entry goes under Changed with its prefix" "$(printf '%s\n' "$out" | grep -c '^- Docs: The sweep page is new.$')" 1
t "unreleased: a bullet fragment is written as it is" "$(printf '%s\n' "$out" | grep -c '^- Second bullet.$')" 1
t "unreleased deletes nothing" "$(ls "$CHANGELOG_DIR" | wc -l | tr -d ' ')" 5
t "unreleased leaves the file alone" "$(cmp -s "$D/before.md" "$CHANGELOG_FILE" && echo same)" same

# collect
"$S" collect 1.1.0 2026-12-19 >/dev/null; rc=$?
t "collect exit 0" "$rc" 0
t "collect removes the fragments, keeps the README" "$(LC_ALL=C ls "$CHANGELOG_DIR" | tr '\n' ',')" "README.md,"
t "collect: Unreleased is empty now" "$(awk '/^## \[Unreleased\]/{on=1;next} on&&/^## /{exit} on&&NF{c++} END{print c+0}' "$CHANGELOG_FILE")" 0
t "collect: new heading follows Unreleased" "$(grep '^## ' "$CHANGELOG_FILE" | tr '\n' '|')" "## [Unreleased]|## [1.1.0] - 2026-12-19|## [1.0.0] - 2026-01-01|"
t "collect: old section untouched" "$(grep -c '^- Old thing.$' "$CHANGELOG_FILE")" 1
t "collect: link reference untouched" "$(tail -1 "$CHANGELOG_FILE")" "[Unreleased]: https://example.invalid/compare"
body=$("$R" v1.1.0 "$CHANGELOG_FILE"); rc=$?
t "release-notes reads the collected section" "$rc" 0
t "release body headings in order" "$(printf '%s\n' "$body" | grep '^### ' | tr '\n' ',')" "### Added,### Changed,### Fixed,### Security,### Known limits,"
t "release body holds the fragment text" "$(printf '%s\n' "$body" | grep -c 'A flaky test is fixed.')" 1
t "release body stops before 1.0.0" "$(printf '%s\n' "$body" | grep -c 'Old thing')" 0
"$R" vUnreleased "$CHANGELOG_FILE" >/dev/null 2>&1; t "release-notes still refuses Unreleased as a release" "$?" 1

# idempotence
cp "$CHANGELOG_FILE" "$D/after.md"
"$S" collect 1.1.0 2026-12-19 >/dev/null 2>&1; t "second collect of the same version exits 0" "$?" 0
t "second collect changes nothing" "$(cmp -s "$D/after.md" "$CHANGELOG_FILE" && echo same)" same
printf 'late.\n' > "$CHANGELOG_DIR/late.fixed.md"
"$S" collect 1.1.0 2026-12-20 >/dev/null 2>&1; t "a new fragment cannot join a version already collected" "$?" 1
t "...and the fragment is kept" "$(LC_ALL=C ls "$CHANGELOG_DIR" | tr '\n' ',')" "README.md,late.fixed.md,"
t "...and the file is unchanged" "$(cmp -s "$D/after.md" "$CHANGELOG_FILE" && echo same)" same
rm "$CHANGELOG_DIR/late.fixed.md"

# refusals
"$S" collect 1.2.0 2026-12-19 >/dev/null 2>&1; t "nothing to collect is refused" "$?" 1
printf 'x.\n' > "$CHANGELOG_DIR/a.fixed.md"
"$S" collect 1.2 2026-12-19 >/dev/null 2>&1; t "a version that is not semver is refused" "$?" 1
"$S" collect 1.2.0 19-12-2026 >/dev/null 2>&1; t "a bad date is refused" "$?" 1
t "a refused collect keeps the fragment" "$(LC_ALL=C ls "$CHANGELOG_DIR" | tr '\n' ',')" "README.md,a.fixed.md,"
rm "$CHANGELOG_DIR/a.fixed.md"
for bad in 'x.bug.md' 'x.fixed.txt' 'x.md' 'two words.fixed.md' 'a.b.fixed.md'; do
  printf 'text.\n' > "$CHANGELOG_DIR/$bad"
  "$S" check >/dev/null 2>&1; t "check refuses the name '$bad'" "$?" 1
  rm "$CHANGELOG_DIR/$bad"
done
: > "$CHANGELOG_DIR/e.fixed.md"; "$S" check >/dev/null 2>&1; t "check refuses an empty fragment" "$?" 1; rm "$CHANGELOG_DIR/e.fixed.md"
printf '## Heading\n' > "$CHANGELOG_DIR/h.fixed.md"; "$S" check >/dev/null 2>&1; t "check refuses a heading in a fragment" "$?" 1; rm "$CHANGELOG_DIR/h.fixed.md"
printf 'one \xe2\x80\x94 two\n' > "$CHANGELOG_DIR/d.fixed.md"; "$S" check >/dev/null 2>&1; t "check refuses an em dash" "$?" 1; rm "$CHANGELOG_DIR/d.fixed.md"
"$S" check >/dev/null 2>&1; t "check accepts an empty directory" "$?" 0
printf 'x.\n' > "$CHANGELOG_DIR/w.fixed.md"
"$S" check --release >/dev/null 2>&1; t "check --release refuses waiting fragments" "$?" 1
rm "$CHANGELOG_DIR/w.fixed.md"
"$S" check --release >/dev/null 2>&1; t "check --release passes with none" "$?" 0

# a heading that appears twice (a pasted copy of the file) is refused
cp "$CHANGELOG_FILE" "$D/keep.md"
printf '\n## [Unreleased]\n\n### Fixed\n- Pasted copy.\n' >> "$CHANGELOG_FILE"
"$S" check >/dev/null 2>&1; t "check refuses a second [Unreleased] heading" "$?" 1
"$S" check --release >/dev/null 2>&1; t "check --release refuses a second [Unreleased] heading" "$?" 1
"$S" check 2>&1 | grep -q 'Unreleased'; t "...and the message names the heading" "${PIPESTATUS[0]}:$?" "1:0"
cp "$D/keep.md" "$CHANGELOG_FILE"
printf '\n## [1.0.0] - 2026-01-01\n\n### Added\n- Again.\n' >> "$CHANGELOG_FILE"
"$S" check >/dev/null 2>&1; t "check refuses a release heading that appears twice" "$?" 1
cp "$D/keep.md" "$CHANGELOG_FILE"
"$S" check >/dev/null 2>&1; t "check accepts a file whose headings are all different" "$?" 0
CHANGELOG_FILE=$ROOT/CHANGELOG.md CHANGELOG_DIR=$D/changelog.d "$S" check >/dev/null 2>&1; t "the CHANGELOG.md of this repository has no heading twice" "$?" 0

# check against a repository history
G=$D/repo; mkdir -p "$G" && cd "$G" || exit 1
git init -q . && git config user.email t@example.invalid && git config user.name t && git config commit.gpgsign false
unset CHANGELOG_FILE CHANGELOG_DIR
mkdir -p services/x changelog.d docs
printf '# Changelog\n\n## [Unreleased]\n' > CHANGELOG.md
echo a > services/x/main.go; echo a > docs/a.md
git add -A && git commit -q -m base && base=$(git rev-parse HEAD)
run() { "$S" check "$base" HEAD >/dev/null 2>&1; echo $?; }
echo b > services/x/main.go; git commit -qam code
t "code change with no entry fails" "$(run)" 1
t "...unless the description says No changelog: reason" "$(PR_BODY=$'text\nNo changelog: internal refactor' run)" 0
t "...a bare 'No changelog:' with no reason fails" "$(PR_BODY=$'No changelog:' run)" 1
t "...unless the label is there" "$(PR_LABELS='kind/chore, no-changelog' run)" 0
printf 'Fix.\n' > changelog.d/9-fix.fixed.md; git add -A; git commit -qm frag
t "code change with a fragment passes" "$(run)" 0
git reset -q --hard "$base"
echo b > services/x/main.go; echo '- direct' >> CHANGELOG.md; git commit -qam direct
t "a direct edit of CHANGELOG.md passes before the cut-over" "$(run)" 0
t "a direct edit fails after the cut-over" "$(CHANGELOG_ALLOW_DIRECT=0 run)" 1
git reset -q --hard "$base"
echo b > services/x/main_test.go; echo b > docs/a.md; git add -A; git commit -qm tests
t "a test and a doc change need no entry" "$(run)" 0
git reset -q --hard "$base"
mkdir -p changelog.d; printf 'Fix.\n' > changelog.d/bad.bug.md; git add -A; git commit -qm badfrag
t "a bad fragment name fails the check" "$(run)" 1
cd "$ROOT" || exit 1
exit $F
