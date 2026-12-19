#!/usr/bin/env bash
# List the Go modules each module of this repository compiles in, with the licence found in the module cache.
#   hack/third-party.sh            one block per Go module: "<module> <version> <licence>"
#   hack/third-party.sh --check    fail if THIRD-PARTY.md does not name a module that is printed
# What is listed: modules in `go list -deps -test ./...` (what the build and the tests compile), not the whole `go list -m all` graph.
# The licence is read from the LICENSE/COPYING file in the module cache and matched by phrase. A file that
# matches no known phrase, or no file, gives "not determined". Nothing is guessed. Mixed files list each id.
# A module with a `replace` to a path outside this repository (bridges/ax-adapter) cannot be listed and is skipped.
# Needs the Go toolchain and network access for `go mod download`.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

licence_of() { # <module directory in the module cache>
  python3 -I - "$1" <<'PY'
import os, re, sys
d = sys.argv[1]
ids = []
files = [f for f in sorted(os.listdir(d)) if re.match(r'(?i)(licen[sc]e|copying|copyright|unlicense)', f) and os.path.isfile(os.path.join(d, f))]
for f in files:
    s = re.sub(r'\s+', ' ', open(os.path.join(d, f), errors="replace").read()).lower()
    found = []
    if 'apache license' in s and 'version 2.0' in s: found.append('Apache-2.0')
    if 'permission is hereby granted, free of charge' in s: found.append('MIT')
    if 'mozilla public license' in s and '2.0' in s: found.append('MPL-2.0')
    if 'permission to use, copy, modify, and/or distribute this software for any purpose' in s: found.append('ISC')
    if 'redistributions of source code must retain' in s and 'redistributions in binary form' in s:
        found.append('BSD-3-Clause' if re.search(r'neither the name|used to endorse', s) else 'BSD-2-Clause')
    if 'this is free and unencumbered software released into the public domain' in s: found.append('Unlicense')
    for i in found:
        if i not in ids: ids.append(i)
print(' AND '.join(ids) if ids else 'not determined')
PY
}

list_all() {
  local d f
  while IFS= read -r f; do
    d=$(dirname "$f"); d=${d#./}
    if grep -Eq '=>[[:space:]]*\.\./\.\./\.\./' "$d/go.mod"; then echo "# $d: skipped (replace outside the repository)"; continue; fi
    echo "# $d"
    (
      cd "$d"
      go mod download >/dev/null 2>&1 || true
      go list -deps -test -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./... 2>/dev/null | sort -u |
        while read -r mod ver dir; do
          printf '%s %s %s\n' "$mod" "$ver" "$(licence_of "$dir")"
        done
    )
  done < <(find . -name go.mod -not -path '*/node_modules/*' -not -path './spikes/*' | sort)
}

if [ "${1:-}" = "--check" ]; then
  missing=0
  while read -r mod ver _; do
    case "$mod" in '#'*) continue ;; esac
    if ! grep -Fq "$mod" THIRD-PARTY.md || ! grep -Fq "$ver" THIRD-PARTY.md; then
      echo "THIRD-PARTY.md does not list $mod $ver" >&2; missing=1
    fi
  done < <(list_all)
  exit $missing
fi
list_all
