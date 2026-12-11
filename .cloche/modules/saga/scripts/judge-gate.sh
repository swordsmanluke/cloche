#!/usr/bin/env bash
# judge-gate.sh — decides whether the judge step runs (judge | skip):
# SAGA_JUDGE=off skips it; it is on by default.
#
# Print only the result marker: a host agent step takes its predecessor's output
# as the task's prompt.
if [ "${SAGA_JUDGE:-}" = off ]; then
  echo "CLOCHE_RESULT:skip"
else
  echo "CLOCHE_RESULT:judge"
fi
