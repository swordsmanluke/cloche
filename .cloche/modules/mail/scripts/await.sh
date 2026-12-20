#!/usr/bin/env bash
# await.sh — Contract: kv question_ids -> out questions_open. One non-blocking
# check: lists the ids that have no answer yet (empty when all are answered).
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$here/lib.sh"

ids="$(question_ids)"
open="$(open_questions "$ids")"
cloche set questions_open "$open"
