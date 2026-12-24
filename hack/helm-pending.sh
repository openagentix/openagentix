#!/usr/bin/env bash
# A Helm step that was interrupted (a timeout on a slow link, Ctrl-C, a lost connection) leaves its release in pending-install, pending-upgrade or
# pending-rollback, and every later run fails with "another operation (install/upgrade/rollback) is in progress" (issue #388). Sourced by install.sh.
#
#   helm_pending_check <kube context> <release> <namespace> [<release> <namespace> ...]
#
# Reads the pending releases of the cluster (one `helm list`) and looks only at the ones named in the call, which are the releases the installer owns. For each:
#   - it says which release and which state;
#   - a release with a deployed revision is rolled back to the LAST deployed one (helm rollback), but only when the pending step is older than
#     HELM_PENDING_MIN_AGE seconds (default 900, longer than the longest timeout the installer gives a step, 12 minutes). A younger step may still be running
#     (another terminal, a CI job): nothing is changed and the command is printed;
#   - a release with no deployed revision (an interrupted first install): nothing is changed and the exact `helm uninstall` command is printed. The installer
#     runs it only when HELM_CLEAR_PENDING_INSTALL=1, and only for that release;
#   - nothing else is ever changed, and no release outside the list is touched.
# Returns 1 when a pending release is left, 0 otherwise. When the list cannot be read it warns and returns 0 (the next Helm step shows the real error).
helm_pending_check() {
  local ctx=$1; shift
  local -a owned=("$@")
  local list n ns st i minage=${HELM_PENDING_MIN_AGE:-900} bad=0
  if ! list=$(helm list --all-namespaces --pending --kube-context "$ctx" -o json 2>/dev/null); then
    echo "WARN: could not list the Helm releases of context $ctx, so interrupted Helm steps were not looked for." >&2
    return 0
  fi
  while IFS=$'\t' read -r n ns st; do
    [ -n "$n" ] || continue
    local mine=0
    for ((i = 0; i + 1 < ${#owned[@]}; i += 2)); do [ "${owned[i]}" = "$n" ] && [ "${owned[i + 1]}" = "$ns" ] && mine=1; done
    [ "$mine" = 1 ] || continue
    echo "Helm release $n in namespace $ns is in state $st: an earlier Helm step was interrupted, and Helm refuses a new one until this is cleared." >&2
    local hist dep age
    hist=$(helm history "$n" -n "$ns" --kube-context "$ctx" -o json 2>/dev/null) || hist="[]"
    dep=$(jq -r '[.[]? | select(.status == "deployed") | .revision] | max // empty' <<<"$hist" 2>/dev/null)
    age=$(jq -r 'def secs: sub("\\.[0-9]+"; "") | capture("^(?<d>.*?)(?<z>Z|[+-][0-9]{2}:[0-9]{2})$")
          | ((.d + "Z") | fromdateiso8601) - (if .z == "Z" then 0 else ((if .z[0:1] == "-" then -1 else 1 end) * ((.z[1:3] | tonumber) * 3600 + (.z[4:6] | tonumber) * 60)) end);
        (now - ([.[]? | select(.status | startswith("pending-"))] | max_by(.revision) | .updated | secs)) | floor' <<<"$hist" 2>/dev/null) || age=""
    if [ -n "$dep" ]; then
      local cmd="helm rollback $n $dep -n $ns --kube-context $ctx"
      if [ -z "$age" ]; then
        echo "  Could not tell how old the pending step is, so nothing was changed. Make sure no other Helm run is using this release, then run: $cmd" >&2; bad=1; continue
      fi
      if [ "$age" -lt "$minage" ]; then
        echo "  The pending step is $((age / 60)) minutes old and may still be running (another terminal or job), so nothing was changed. Wait and run the installer again, or when you are sure no Helm run is active: $cmd" >&2; bad=1; continue
      fi
      echo "  rolling back to revision $dep, the last deployed one ($cmd)" >&2
      if helm rollback "$n" "$dep" -n "$ns" --kube-context "$ctx" >&2; then echo "  rolled back; the release is $n revision $dep again" >&2
      else echo "  the rollback failed (see above). Fix the cause or run it yourself: $cmd" >&2; bad=1; fi
    else
      local ucmd="helm uninstall $n -n $ns --kube-context $ctx"
      if [ "${HELM_CLEAR_PENDING_INSTALL:-0}" = 1 ]; then
        echo "  no deployed revision (an interrupted first install). HELM_CLEAR_PENDING_INSTALL=1 is set: running $ucmd" >&2
        if helm uninstall "$n" -n "$ns" --kube-context "$ctx" >&2; then echo "  uninstalled $n; the installer starts it again" >&2
        else echo "  the uninstall failed (see above); could not clear $n" >&2; bad=1; fi
      else
        echo "  There is no deployed revision to go back to (an interrupted first install), so nothing was changed. Make sure no other Helm run is using this release, then run: $ucmd" >&2
        echo "  Or run the installer again with HELM_CLEAR_PENDING_INSTALL=1: it then uninstalls this one release for you (nothing else)." >&2
        bad=1
      fi
    fi
  done < <(jq -r '.[]? | [.name, .namespace, .status] | @tsv' <<<"$list")
  return "$bad"
}
