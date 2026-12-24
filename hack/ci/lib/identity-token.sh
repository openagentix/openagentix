#!/usr/bin/env bash
# The identity token the runtime's controller reads in trusted-proxy mode (ADR 0006 Amendment 6), for CI scripts that call the controller
# on port 8083 directly (through a port-forward, from a pod that is a named source). The controller takes the user id from the "sub" claim of
# one Authorization bearer token and does not read X-User-Id. It does not check a signature: the token is unsigned (alg none), it carries an
# identity and is not a credential. Same bytes as the Go components send for the same user id: header {"alg":"none","typ":"JWT"}, claims
# {"iss":"openagentix","sub":<user>}, no exp (the claims are the same; the bytes can differ for an id with <, > or &, which Go escapes: the runtime reads the claims).
# Needs jq and base64. Source this file.
#   oa_identity_token <user id>     prints the token
#   oa_identity_header <user id>    prints the header line "Authorization: Bearer <token>" for curl -H

_oa_b64url() { base64 | tr '+/' '-_' | tr -d '=\n'; }

oa_identity_token() {
  [ -n "${1:-}" ] || { echo "oa_identity_token: the user id is empty" >&2; return 1; }
  printf '%s' '{"alg":"none","typ":"JWT"}' | _oa_b64url
  printf '.'
  jq -nc --arg u "$1" '{iss:"openagentix",sub:$u}' | tr -d '\n' | _oa_b64url
  printf '.'
}

oa_identity_header() { printf 'Authorization: Bearer %s' "$(oa_identity_token "$1")"; }
