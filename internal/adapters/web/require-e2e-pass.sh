#!/bin/sh
# Reads `node --test` TAP output on stdin and fails unless at least one test
# passed and none failed. Browser layout tests skip (exit 0) when Chromium
# can't launch, so a green exit alone doesn't prove they ran.
pass=0
fail=0
while IFS= read -r line; do
  case "$line" in
    "# pass "*) pass=${line#"# pass "} ;;
    "# fail "*) fail=${line#"# fail "} ;;
  esac
done
case "$pass$fail" in *[!0-9]*|"") echo "require-e2e-pass: unreadable TAP counts" >&2; exit 1 ;; esac
if [ "$fail" -ne 0 ]; then echo "require-e2e-pass: $fail test(s) failed" >&2; exit 1; fi
if [ "$pass" -eq 0 ]; then echo "require-e2e-pass: zero passing tests (all skipped? is Chromium installed?)" >&2; exit 1; fi
