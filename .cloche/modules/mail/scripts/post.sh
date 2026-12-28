#!/usr/bin/env bash
# post.sh — the post step of ask and ask-async. Contract: kv questions_file ->
# out question_ids (one id per line, in order). Posts the file as one message
# to the qa mailbox named by $QA_MAILBOX, with each file its questions attach.
# A bad file, a missing or wrong mailbox, or an unsafe attachment is refused
# before anything is posted. The daemon numbers the questions <message>.<n>.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$here/lib.sh"

source_file="$(cloche get questions_file)"
private="$(mktemp -d)"
trap 'rm -rf "$private"' EXIT
file="$private/questions.json"
copy_question_file "$source_file" "$file"
validate_question_file "$file"
address="$(qa_address)"

# The mail batch has no backend settings; attachments are copied by the daemon
# from absolute paths (already checked to be plain files inside the project).
batch="$private/batch.json"
jq 'del(.backend)' "$file" > "$batch"
want="$(jq '.questions | length' "$batch")"
title="$(jq -r .title "$batch")"
args=()
while IFS= read -r path; do
  [ -n "$path" ] || continue
  args+=(--attach "$CLOCHE_PROJECT_DIR/$path")
done < <(jq -r '[.questions[] | .attach | strings, arrays[]] | unique | .[]' "$batch")

out="$(cloche mail send "$address" --subject "$title" --questions "$batch" ${args[@]+"${args[@]}"})" || {
  echo "error: cloche mail send failed" >&2
  exit 1
}
msg="$(sed -n 's/^sent \([^ ]*\) to .*/\1/p' <<<"$out" | head -n1)"
if [ -z "$msg" ]; then
  echo "error: cannot find the message id in: $out" >&2
  exit 1
fi
ids="$(seq "$want" | sed "s/^/$msg./")"
cloche set question_ids "$ids"
echo "Asked $want question(s) in mailbox $QA_MAILBOX (message $msg)"
