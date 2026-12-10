#!/usr/bin/env bash
# oa_retry ATTEMPTS DELAY WHAT COMMAND [ARG...]: run COMMAND up to ATTEMPTS times, DELAY seconds apart (issue #100).
# For the first-boot races of a database: a pod can report Ready on its socket while the image's temporary first-boot server
# is still running, and the real server then restarts (psql: "No such file or directory"). Waiting for Ready is not enough, so the
# step that needs the database is retried. The command must be safe to run again (the psql steps here are one transaction each).
# Each failure says what it waited for and which attempt it was; the last line says it gave up. Returns 0 on success, 1 when
# every attempt failed. OA_RETRY_DELAY overrides DELAY (the offline tests set it to 0). Source this file; it has no side effect.
oa_retry() {
  local attempts=$1 delay=${OA_RETRY_DELAY:-$2} what=$3 i=1
  shift 3
  while :; do
    if "$@"; then return 0; fi
    if [ "$i" -ge "$attempts" ]; then
      echo "retry: $what still failing after $attempts attempts; giving up. Check the pod and its log, then run the step again." >&2
      return 1
    fi
    echo "retry: $what failed (attempt $i of $attempts), trying again in ${delay}s (a database that has just started can restart once)" >&2
    i=$((i+1)); sleep "$delay"
  done
}
