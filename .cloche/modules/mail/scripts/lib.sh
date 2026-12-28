#!/usr/bin/env bash
# lib.sh — shared helpers for the mail qa backend. Source it; do not run it.
# The question-file helpers are the saga module's, so both backends refuse the
# same files.

# The env value that names the Q&A mailbox: `bind qa = mail { env.QA_MAILBOX = "..." }`,
# overridable on a step's `with`. cloche validate checks the same name.
MAIL_QA_ENV=QA_MAILBOX

# question_ids — the kv question_ids, one per line. A container can write kv, so
# an id that could be read as an option or a path is refused.
question_ids() {
  local ids id
  ids="$(cloche get question_ids)" || { echo "error: cannot read question_ids" >&2; return 1; }
  while IFS= read -r id; do
    [ -n "$id" ] || continue
    if [[ ! "$id" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
      echo "error: bad question id: $id" >&2
      return 1
    fi
    printf '%s\n' "$id"
  done <<<"$ids"
}

# run_temp_dir — the calling run's temp_file_dir, relative to the project. It is
# built from the run id, not read from kv, which a container can overwrite.
run_temp_dir() {
  local rel
  [ -n "${CLOCHE_RUN_ID:-}" ] && [ -n "${CLOCHE_PROJECT_DIR:-}" ] || {
    echo "error: CLOCHE_RUN_ID and CLOCHE_PROJECT_DIR must be set" >&2
    return 1
  }
  rel=".cloche/runs/$CLOCHE_RUN_ID"
  if [ ! -d "$CLOCHE_PROJECT_DIR/$rel" ] || [ -L "$CLOCHE_PROJECT_DIR/$rel" ]; then
    echo "error: run temp directory not found: $rel" >&2
    return 1
  fi
  printf '%s\n' "$rel"
}

# copy_question_file <path> <dest> — copy a question file a container may have
# written. <path> (absolute, or relative to the project) must be directly inside
# the run's temp directory and be a regular file, not a symlink. The copy is
# made without following links and checked afterwards, so the file cannot be
# swapped between the check and the use.
copy_question_file() {
  local file="$1" dest="$2" rel tmp parent name
  rel="$(run_temp_dir)" || return 1
  tmp="$(cd -P -- "$CLOCHE_PROJECT_DIR/$rel" && pwd -P)" || return 1
  case "$file" in
    /*) ;;
    *) file="$CLOCHE_PROJECT_DIR/$file" ;;
  esac
  name="$(basename -- "$file")"
  parent="$(cd -P -- "$(dirname -- "$file")" 2>/dev/null && pwd -P)" || parent=""
  if [ "$parent" != "$tmp" ] || [ "$name" = . ] || [ "$name" = .. ]; then
    echo "error: questions_file must be directly inside the run's temp directory ($rel): $1" >&2
    return 1
  fi
  # -R keeps a planted fifo or device from being read; it is refused below.
  cp -RP -- "$tmp/$name" "$dest" || { echo "error: questions file not found: $1" >&2; return 1; }
  if [ ! -f "$dest" ] || [ -L "$dest" ]; then
    echo "error: questions_file is not a regular file: $1" >&2
    return 1
  fi
}

# validate_question_file <file> — the checks a question file must pass before
# anything is posted: one JSON object {title, context, questions: [{prompt,
# detail, options: [{label, description, recommended}], docs, attach}], docs,
# backend} with no other keys, a title, at least one question, a prompt in each
# and a label on every option. "attach" is one path or a list of paths.
validate_question_file() {
  local docs problem
  docs="$(jq -s length "$1" 2>/dev/null)" || { echo "error: question file is not valid JSON" >&2; return 1; }
  case "$docs" in
    0) echo "error: question file is empty" >&2; return 1 ;;
    1) ;;
    *) echo "error: question file holds more than one JSON value" >&2; return 1 ;;
  esac
  problem="$(jq -r '
    def blank: type != "string" or (test("\\S") | not);
    def only($keys; $where):
      (keys_unsorted - $keys)[] | "\($where)unknown key \(tojson)";
    def want($kind; $what):
      if . == null or type == $kind then empty else "\($what) must be of type \($kind)" end;
    def option($where):
      if type != "object" then "\($where) is missing a label"
      else only(["label", "description", "recommended"]; "\($where): "),
        (if .label | blank then "\($where) is missing a label" else empty end),
        (.description | want("string"; "\($where) description")),
        (.recommended | want("boolean"; "\($where) recommended"))
      end;
    def strings($what):
      if . == null then empty
      elif type != "array" or any(.[]; type != "string") then "\($what) must be a list of strings"
      else empty end;
    def attach($what):
      if . == null or type == "string" then empty
      elif type != "array" or any(.[]; type != "string") then "\($what) must be a string or a list of strings"
      elif any(.[]; . == "") then "\($what) has an empty entry"
      else empty end;
    def question($where):
      if type != "object" then "\($where) is missing a prompt"
      else only(["prompt", "detail", "options", "docs", "attach"]; "\($where): "),
        (.docs | strings("\($where) docs")),
        (.attach | attach("\($where) attach")),
        (if .prompt | blank then "\($where) is missing a prompt" else empty end),
        (.detail | want("string"; "\($where) detail")),
        (.options | want("array"; "\($where) options")),
        (.options | arrays | to_entries[] | .key as $j | .value | option("\($where) option \($j + 1)"))
      end;
    def problems:
      if type != "object" then "not a JSON object"
      else only(["title", "context", "questions", "backend", "docs"]; ""),
        (.docs | strings("docs")),
        (if .title | blank then "missing title" else empty end),
        (.context | want("string"; "context")),
        (.backend | want("object"; "backend")),
        (.questions | want("array"; "questions")),
        (if .questions == null or .questions == [] then "no questions" else empty end),
        (.questions | arrays | to_entries[] | .key as $i | .value | question("question \($i + 1)"))
      end;
    first(problems)' "$1")" || { echo "error: cannot check the question file" >&2; return 1; }
  [ -z "$problem" ] || { echo "error: question file: $problem" >&2; return 1; }
  # Attachments are stored and shown by file name, so two different files with
  # one name could not be told apart.
  problem="$(jq -r '[.questions[] | .attach | strings, arrays[]] | unique
    | group_by(split("/") | last) | map(select(length > 1)) | first // empty
    | "attachments \(join(" and ")) have the same file name"' "$1")" || { echo "error: cannot check the question file" >&2; return 1; }
  [ -z "$problem" ] || { echo "error: question file: $problem" >&2; return 1; }
  validate_question_paths "$1"
}

# question_paths <file> — every doc and attach path of a question file, one
# JSON string per line.
question_paths() {
  jq -r '[(.docs // [])[], (.questions[] | (.docs // [])[], (.attach | strings, arrays[]))] | .[] | @json' "$1"
}

# validate_question_paths <file> — every "docs" and "attach" path in the (already
# type-checked) question file is relative to the project, stays inside it, and
# names a regular file, not a symlink or anything else a container could plant.
# Needs CLOCHE_PROJECT_DIR.
validate_question_paths() {
  local paths path root dir
  paths="$(question_paths "$1")" || return 1
  [ -n "$paths" ] || return 0
  [ -n "${CLOCHE_PROJECT_DIR:-}" ] || { echo "error: CLOCHE_PROJECT_DIR must be set" >&2; return 1; }
  root="$(cd -P -- "$CLOCHE_PROJECT_DIR" && pwd -P)" || return 1
  while IFS= read -r path; do
    path="$(printf '%s' "$path" | jq -r .)"
    case "/$path/" in
      //*|*/../*|*/./*|*//*) echo "error: question file: paths must be relative to the project and stay inside it: $path" >&2; return 1 ;;
    esac
    [ -n "$path" ] || { echo "error: question file: empty doc or attach path" >&2; return 1; }
    if [ ! -e "$root/$path" ] && [ ! -L "$root/$path" ]; then
      echo "error: question file: file not found in the project: $path" >&2; return 1
    fi
    if [ ! -f "$root/$path" ] || [ -L "$root/$path" ]; then
      echo "error: question file: $path must be a regular file (not a symlink)" >&2; return 1
    fi
    # A symlinked directory on the way could still lead out of the project.
    dir="$(cd -P -- "$(dirname -- "$root/$path")" 2>/dev/null && pwd -P)" || dir=""
    case "$dir/" in
      "$root"/*) ;;
      *) echo "error: question file: $path must be a regular file inside the project (no symlinks)" >&2; return 1 ;;
    esac
  done <<<"$paths"
}

# qa_address — prints the address to post to: the mailbox named by $QA_MAILBOX.
# A step may not list mailboxes, so the daemon does the checking when the
# message is sent: it refuses an address that does not exist and a mailbox that
# is not a qa mailbox. Create one with 'cloche mail create <name> --type qa'.
qa_address() {
  local name="${QA_MAILBOX:-}"
  if [ -z "$name" ]; then
    echo "error: $MAIL_QA_ENV is not set: use 'bind qa = mail { env.$MAIL_QA_ENV = \"<mailbox>\" }' to name the qa mailbox" >&2
    return 1
  fi
  printf '@%s\n' "$name"
}

# answered_entries — reads `cloche mail check --json` output on stdin (a list of
# messages) and prints one compact JSON object per answered question: {id,
# prompt, selected, other, text, author}. This is the one rule for "answered": a
# non-empty selection, other or text. Messages without answers (a plain reply)
# print nothing.
answered_entries() {
  jq -c '.[]? | .answers[]? | select((.selected | length) > 0 or .other != "" or .text != "")'
}

# answer_store — the directory that keeps the answers this task has read, and
# prints it. A step cannot read the question message in the qa mailbox, and a check
# consumes what it returns, so every answer read is kept here, one file per question id: a later
# poll, the collect step and a later attempt of the same task (a new run, the
# same task id) still find it. It is keyed by the task, or by the run when the
# run has no task.
answer_store() {
  local key dir
  [ -n "${CLOCHE_PROJECT_DIR:-}" ] || { echo "error: CLOCHE_PROJECT_DIR must be set" >&2; return 1; }
  key="${CLOCHE_TASK_ID:-run-${CLOCHE_RUN_ID:-}}"
  [ "$key" != run- ] || { echo "error: CLOCHE_TASK_ID or CLOCHE_RUN_ID must be set" >&2; return 1; }
  key="$(printf '%s' "$key" | tr -c 'A-Za-z0-9._-' '_')"
  dir="$CLOCHE_PROJECT_DIR/.cloche/runs/mail-answers/$key"
  mkdir -p -- "$dir" || { echo "error: cannot create $dir" >&2; return 1; }
  printf '%s\n' "$dir"
}

# store_answers — one non-blocking check of the run's own task address
# (`cloche mail check --json`, no mailbox), keeping every answer it delivers in
# the answer store. A later answer to the same question replaces the earlier.
store_answers() {
  local store checked entries entry id tmp rc=0
  store="$(answer_store)" || return 1
  checked="$(cloche mail check --json)" || { echo "error: cloche mail check failed" >&2; return 1; }
  # The check has consumed the messages: parse them all before writing, and
  # fail loudly if they cannot be read.
  entries="$(answered_entries <<<"$checked")" || { echo "error: cannot parse the output of cloche mail check" >&2; return 1; }
  # Store every valid entry; remember a failure and report it at the end, so one
  # bad entry never costs the rest of the batch.
  while IFS= read -r entry; do
    [ -n "$entry" ] || continue
    id="$(jq -r .id <<<"$entry")" || { echo "error: cannot read the id of an answer" >&2; rc=1; continue; }
    if [[ ! "$id" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
      echo "error: bad question id in an answer (skipped): $id" >&2
      rc=1
      continue
    fi
    tmp="$(mktemp "$store/.tmp-XXXXXX")" || { echo "error: cannot store the answer to $id" >&2; rc=1; continue; }
    if ! { [ ! -d "$store/$id.json" ] && printf '%s\n' "$entry" > "$tmp" && mv -f -- "$tmp" "$store/$id.json"; }; then
      rm -f -- "$tmp"
      echo "error: cannot store the answer to $id" >&2
      rc=1
    fi
  done <<<"$entries"
  return "$rc"
}

# open_questions <ids> — one non-blocking check: prints the ids with no answer.
# Shared by await-answer and the wait step of ask.
open_questions() {
  local store id
  store_answers || return 1
  store="$(answer_store)" || return 1
  for id in $1; do
    [ -s "$store/$id.json" ] || printf '%s\n' "$id"
  done
}
