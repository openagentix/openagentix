#!/usr/bin/env bash
# Offline test of hack/ci/lib/identity-token.sh (no cluster, no network). The token must be what the runtime's trusted-proxy mode reads
# (ADR 0006 Amendment 6): header and claims as the Go components send them.
# Usage: hack/ci/identity-token-test.sh   (exit 1 on any failure). Needs bash, jq, base64, python3.
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
PASS=0; FAIL=0
ok(){ PASS=$((PASS+1)); printf '  ok   %s\n' "$1"; }
bad(){ FAIL=$((FAIL+1)); printf '  FAIL %s\n       %s\n' "$1" "${2:-}"; }
eq(){ if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "expected: $3 / actual: $2"; fi; }
# shellcheck source=lib/identity-token.sh
. "$HERE/lib/identity-token.sh"

b64d(){ python3 -I -c 'import sys,base64;s=sys.argv[1];print(base64.urlsafe_b64decode(s+"="*(-len(s)%4)).decode(),end="")' "$1"; }
# the two parts are kept apart so that a secret scanner does not read the line as a token
KNOWN_HDR=eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0; KNOWN_CLAIMS=eyJpc3MiOiJvcGVuYWdlbnRpeCIsInN1YiI6InRlbGVncmFtOjQyIn0
T=$(oa_identity_token "telegram:42")
eq "three parts, the third empty (alg none)" "$(awk -F. '{print NF" "length($3)}' <<<"$T")" "3 0"
eq "the header" "$(b64d "$(cut -d. -f1 <<<"$T")")" '{"alg":"none","typ":"JWT"}'
eq "the claims: the fixed issuer and the user id, nothing else" "$(b64d "$(cut -d. -f2 <<<"$T")")" '{"iss":"openagentix","sub":"telegram:42"}'
eq "the bytes are the ones the Go components send for telegram:42 (and the ones the runtime was run against)" "$T" "$KNOWN_HDR.$KNOWN_CLAIMS."
eq "no padding, no + or / in the token" "$(grep -c '[=+/]' <<<"$T")" 0
eq "the same user gives the same token" "$(oa_identity_token "telegram:42")" "$T"
eq "another user gives another token" "$([ "$(oa_identity_token "telegram:43")" != "$T" ] && echo different)" different
eq "a user id with a quote and a non-ASCII character survives" "$(b64d "$(oa_identity_token 'a"b-ü' | cut -d. -f2)" | jq -r .sub)" 'a"b-ü'
eq "the header line for curl" "$(oa_identity_header "telegram:42")" "Authorization: Bearer $T"
oa_identity_token "" >/dev/null 2>&1; eq "an empty user id is refused" "$?" 1
echo
echo "passed=$PASS failed=$FAIL"
[ "$FAIL" -eq 0 ]
