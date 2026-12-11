#!/usr/bin/env bash
# wait.sh — the poll step of ask: the same check as await-answer. Prints the
# "answered" result when no id is open; prints no result while any is; exits
# non-zero (the step's "fail") when the check itself fails.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$here/lib.sh"

ids="$(question_ids)"
[ -n "$ids" ] || { echo "error: question_ids is empty" >&2; exit 1; }
open="$(open_questions "$ids")"
if [ -z "$open" ]; then
  echo "CLOCHE_RESULT:answered"
else
  echo "Waiting for an answer to: ${open//$'\n'/ }"
fi
