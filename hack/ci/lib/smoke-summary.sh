#!/usr/bin/env bash
# Sourced by hack/ci/smoke.sh (tests: hack/ci/smoke-summary-test.sh). Counts the checks a run did not do and says why (issue #387).
# The first live run counted 27 checks when the console path failed and 32 when it worked, and the summary did not say that checks were left out.
#   smoke_skip <n|?> <reason>   n checks were not run (? when the number is not known), for this reason
#   smoke_summary               prints "smoke: passed=P failed=F skipped=S" (S is N+ when a count is unknown) and one line per reason
# It reads the variables pass and fail of the caller.
SMOKE_SKIPPED=0 SMOKE_SKIP_UNKNOWN=0 SMOKE_SKIP_LINES=()
smoke_summary_reset() { SMOKE_SKIPPED=0 SMOKE_SKIP_UNKNOWN=0 SMOKE_SKIP_LINES=(); }
smoke_skip() {
  local n=$1 reason=$2
  case "$n" in
    '?') SMOKE_SKIP_UNKNOWN=1; SMOKE_SKIP_LINES+=("      skipped some: $reason");;
    ''|*[!0-9]*) echo "smoke_skip: the count must be a number or ?, got '$n'" >&2; return 1;;
    *) SMOKE_SKIPPED=$((SMOKE_SKIPPED + n)); SMOKE_SKIP_LINES+=("      skipped $n: $reason");;
  esac
}
smoke_summary() {
  local s=$SMOKE_SKIPPED
  if [ "$SMOKE_SKIP_UNKNOWN" = 1 ]; then if [ "$s" -gt 0 ]; then s="$s+"; else s=some; fi; fi
  echo "smoke: passed=${pass:-0} failed=${fail:-0} skipped=$s"
  local i; for ((i = 0; i < ${#SMOKE_SKIP_LINES[@]}; i++)); do printf '%s\n' "${SMOKE_SKIP_LINES[$i]}"; done
}
