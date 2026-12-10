#!/usr/bin/env bash
# Test for install.sh mk_random_secret with a fake `kubectl` and a fake `openssl` (no cluster): a Secret that is made from a random value is
# never made from an empty one, because it is created only when absent and then kept for good.
set -u
cd "$(dirname "$0")/../.." || exit 1
F=0; t(){ if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1 (got '$2', want '$3')"; F=1; fi; }
D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
mkdir -p "$D/bin"
# the function, as install.sh has it
awk '/^mk_random_secret\(\)\{/{p=1} p{print} p&&/^}/{exit}' install.sh > "$D/fn.sh"
t "the function was found in install.sh" "$(grep -c '^mk_random_secret' "$D/fn.sh")" 1
# kubectl: `get` says the Secret is absent unless FAKE_PRESENT=1; `create` records the value it was given in a file
cat > "$D/bin/kubectl" <<EOS
#!/usr/bin/env bash
case "\$*" in
  "get secret"*) [ "\${FAKE_PRESENT:-0}" = 1 ]; exit \$?;;
  "create secret"*)
    echo "create \$*" >> "$D/calls"
    for a in "\$@"; do case "\$a" in --from-file=*) cat "\${a##*=}" > "$D/value";; esac; done
    exit 0;;
esac
exit 0
EOS
chmod +x "$D/bin/kubectl"
fake_openssl(){ printf '#!/usr/bin/env bash\n%s\n' "$1" > "$D/bin/openssl"; chmod +x "$D/bin/openssl"; }
run(){ rm -f "$D/calls" "$D/value"; ( K="$D/bin/kubectl"; PATH="$D/bin:$PATH"; . "$D/fn.sh"; mk_random_secret ns name key "$@" ) >"$D/out" 2>"$D/err"; echo $?; }

fake_openssl 'echo 0123456789abcdef0123456789abcdef0123456789abcdef'
t "a value is made: exit 0" "$(run)" 0
t "the Secret is created once" "$(grep -c '^create' "$D/calls")" 1
t "the Secret holds the value, with no newline" "$(cat "$D/value")" 0123456789abcdef0123456789abcdef0123456789abcdef
t "the value is not printed" "$(cat "$D/out" "$D/err" | grep -c 0123456789abcdef)" 0

fake_openssl 'exit 0'   # prints nothing, as a broken openssl can
t "an empty value: exit 1" "$(run)" 1
t "an empty value: no Secret is created" "$(cat "$D/calls" 2>/dev/null | grep -c '^create')" 0
t "an empty value: the error says so" "$(grep -c 'no usable value' "$D/err")" 1

fake_openssl 'echo not-hex-0123456789abcdef0123456789abcdef0123456789abcd'
t "a value that is not hex: exit 1" "$(run)" 1
t "a value that is not hex: no Secret is created" "$(cat "$D/calls" 2>/dev/null | grep -c '^create')" 0
fake_openssl 'echo 0123456789abcdef'
t "a hex value of the wrong length: exit 1" "$(run)" 1
t "a hex value of the wrong length: no Secret is created" "$(cat "$D/calls" 2>/dev/null | grep -c '^create')" 0
fake_openssl 'echo 0123456789abcdef0123456789abcdef'
t "the byte count argument sets the length (16 bytes = 32 digits): exit 0" "$(run 16)" 0

fake_openssl 'echo boom >&2; exit 1'
t "openssl fails: exit 1" "$(run)" 1
t "openssl fails: no Secret is created" "$(cat "$D/calls" 2>/dev/null | grep -c '^create')" 0

fake_openssl 'echo 0123456789abcdef0123456789abcdef0123456789abcdef'
t "a Secret that exists is kept: exit 0" "$(FAKE_PRESENT=1 run)" 0
t "a Secret that exists is not created again" "$(cat "$D/calls" 2>/dev/null | grep -c '^create')" 0

# no shell tracing shows the value, and the earlier tracing state comes back
fake_openssl 'echo 0123456789abcdef0123456789abcdef0123456789abcdef'
rm -f "$D/calls"; ( K="$D/bin/kubectl"; PATH="$D/bin:$PATH"; . "$D/fn.sh"; set -x; mk_random_secret ns name key; case $- in *x*) echo TRACE-STILL-ON;; esac ) >"$D/out" 2>"$D/err"
t "bash -x: the value is not in the trace" "$(cat "$D/out" "$D/err" | grep -c 0123456789abcdef)" 0
t "bash -x: tracing is on again after the call" "$(grep -c TRACE-STILL-ON "$D/out")" 1
( K="$D/bin/kubectl"; PATH="$D/bin:$PATH"; . "$D/fn.sh"; mk_random_secret ns name key; case $- in *x*) echo TRACE-ON;; esac ) >"$D/out" 2>"$D/err"
t "tracing that was off stays off" "$(grep -c TRACE-ON "$D/out")" 0
exit $F
