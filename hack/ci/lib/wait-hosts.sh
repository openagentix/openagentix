# shellcheck shell=bash
# wait_hosts_answer <probe function> <tries> <seconds between tries> <host>...
# Waits for each host in turn, until the probe prints an HTTP status that is not 404 and not 000 (an Ingress that the controller has not loaded yet answers 404, and a
# host that does not answer at all gives 000). Returns 1 and names the host when it never answers. The probe is a function that takes the host and prints the status.
wait_hosts_answer() {
  local probe=$1 tries=$2 pause=$3 h n code
  shift 3
  for h in "$@"; do
    n=0
    while :; do
      code=$("$probe" "$h")
      [ -n "$code" ] && [ "$code" != 404 ] && [ "$code" != 000 ] && break
      n=$((n+1))
      if [ "$n" -ge "$tries" ]; then echo "wait_hosts_answer: $h still answers '${code:-nothing}' after $n tries" >&2; return 1; fi
      sleep "$pause"
    done
  done
}
