#!/usr/bin/env bash
# Tests for hack/ci/lib/smoke-summary.sh, the skip counter and summary line of hack/ci/smoke.sh (issue #387): a run that skipped checks
# must say so, with how many and why, so "27 passed" and "32 passed" are never compared without knowing what was left out.
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }
[ -f hack/ci/lib/smoke-summary.sh ] || { echo "  FAIL hack/ci/lib/smoke-summary.sh is missing"; exit 1; }
# shellcheck source=hack/ci/lib/smoke-summary.sh
. hack/ci/lib/smoke-summary.sh

pass=27 fail=0
smoke_summary_reset
OUT=$(pass=27 fail=0; smoke_summary_reset; smoke_summary)
t "nothing skipped: the old line, and a word that says so" "$OUT" "smoke: passed=27 failed=0 skipped=0"

OUT=$(pass=27 fail=5; smoke_summary_reset; smoke_skip 5 "the Playground answer was not 200 (HTTP 502)"; smoke_summary)
t "five skipped with a reason: count on the summary line" "$(sed -n 1p <<<"$OUT")" "smoke: passed=27 failed=5 skipped=5"
t "the reason is printed with its count" "$(sed -n 2p <<<"$OUT")" "      skipped 5: the Playground answer was not 200 (HTTP 502)"

OUT=$(pass=10 fail=0; smoke_summary_reset; smoke_skip 2 "a"; smoke_skip 3 "b"; smoke_summary)
t "two skips add up" "$(sed -n 1p <<<"$OUT")" "smoke: passed=10 failed=0 skipped=5"

OUT=$(pass=10 fail=0; smoke_summary_reset; smoke_skip '?' "SMOKE_CONSOLE=0, the profile has no console"; smoke_skip 2 "b"; smoke_summary)
t "an unknown count is shown with a plus" "$(sed -n 1p <<<"$OUT")" "smoke: passed=10 failed=0 skipped=2+"
t "an unknown count is named in its line" "$(sed -n 2p <<<"$OUT")" "      skipped some: SMOKE_CONSOLE=0, the profile has no console"

OUT=$(pass=1 fail=0; smoke_summary_reset; smoke_skip '?' "only unknown"; smoke_summary | sed -n 1p)
t "only unknown skips: skipped=some" "$OUT" "smoke: passed=1 failed=0 skipped=some"

OUT=$(pass=1 fail=0; smoke_summary_reset; smoke_skip abc "bad count" 2>&1; echo "rc=$?")
t "a count that is not a number or ? is refused" "$(grep -c 'rc=1' <<<"$OUT")" 1

# "?" is a glob: with a one-character file in the working directory an unquoted ? would be replaced by that name and the skip would be lost
GD=$(mktemp -d); touch "$GD/x"
OUT=$(cd "$GD" && pass=1 fail=0 && . "$OLDPWD/hack/ci/lib/smoke-summary.sh" && smoke_summary_reset && smoke_skip '?' "glob" && smoke_summary | sed -n 1p); rm -rf "$GD"
t "an unknown count still counts with a one-character file present" "$OUT" "smoke: passed=1 failed=0 skipped=some"
t "smoke.sh never passes an unquoted ? to smoke_skip" "$(grep -c 'smoke_skip ? ' hack/ci/smoke.sh)" 0

# smoke.sh itself: it sources the library, has no bare summary line, and every skipped block reports
t "smoke.sh sources the summary library" "$(grep -c '^\. hack/ci/lib/smoke-summary.sh' hack/ci/smoke.sh)" 1
t "smoke.sh ends with smoke_summary" "$(grep -c '^smoke_summary$' hack/ci/smoke.sh)" 1
t "smoke.sh has no summary line of its own" "$(grep -c 'echo; echo "smoke: passed=' hack/ci/smoke.sh)" 0
t "smoke.sh reports the skipped playground checks" "$(grep -c 'smoke_skip "\$PGN"' hack/ci/smoke.sh)" 1
for flag in SMOKE_CONSOLE SMOKE_PLAYGROUND SMOKE_BYO; do t "smoke.sh reports a skip for $flag" "$(grep -c "smoke_skip .*$flag" hack/ci/smoke.sh)" 1; done
t "smoke.sh reports the skip with a real model" "$(grep -c 'smoke_skip .*SMOKE_STUB=0' hack/ci/smoke.sh)" 1

[ "$F" = 0 ] && echo "smoke summary tests passed" || { echo "smoke summary tests FAILED"; exit 1; }
