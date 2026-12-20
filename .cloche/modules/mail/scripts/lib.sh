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
# detail, options: [{label, description, recommended}]}], backend} with no other
# keys, a title, at least one question, a prompt in each and a label on every
# option.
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
    def question($where):
      if type != "object" then "\($where) is missing a prompt"
      else only(["prompt", "detail", "options", "docs", "attach"]; "\($where): "),
        (.docs | strings("\($where) docs")),
        (.attach | want("string"; "\($where) attach")),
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
  validate_question_paths "$1"
}

# question_paths <file> — every doc and attach path of a question file, one
# JSON string per line.
question_paths() {
  jq -r '[(.docs // [])[], (.questions[] | (.docs // [])[], (.attach // empty))] | .[] | @json' "$1"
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

# qa_address — checks the Q&A mailbox and prints the address to post to. It is
# named by $QA_MAILBOX and must exist and be a qa mailbox; each failure says how
# to fix it. `cloche mail boxes` prints NAME TYPE ADDRESSES, one box per line.
qa_address() {
  local name="${QA_MAILBOX:-}" boxes row type addrs
  if [ -z "$name" ]; then
    echo "error: $MAIL_QA_ENV is not set: use 'bind qa = mail { env.$MAIL_QA_ENV = \"<mailbox>\" }' to name the qa mailbox" >&2
    return 1
  fi
  boxes="$(cloche mail boxes)" || { echo "error: cannot list mailboxes (is the daemon running?)" >&2; return 1; }
  row="$(printf '%s\n' "$boxes" | awk -v n="$name" 'NR > 1 && $1 == n { print; exit }')"
  if [ -z "$row" ]; then
    echo "error: mailbox \"$name\" does not exist: create it with 'cloche mail create $name --type qa', or set $MAIL_QA_ENV to a qa mailbox" >&2
    return 1
  fi
  type="$(awk '{ print $2 }' <<<"$row")"
  if [ "$type" != qa ]; then
    echo "error: mailbox \"$name\" is a $type mailbox, not a qa mailbox: create one with 'cloche mail create <name> --type qa' and set $MAIL_QA_ENV to it" >&2
    return 1
  fi
  addrs="$(awk '{ print $3 }' <<<"$row")"
  addrs="${addrs%,}"
  if [ -z "$addrs" ]; then
    echo "error: mailbox \"$name\" has no address to post to" >&2
    return 1
  fi
  printf '%s\n' "$addrs"
}

# message_of <question-id> — the message a question belongs to: ids are
# <message>.<n>.
message_of() { printf '%s\n' "${1%.*}"; }

# answered_entries — reads `cloche mail show --json` output on stdin and prints
# one compact JSON object per answered question: {id, prompt, selected, other,
# text, author}. This is the one rule for "answered": a non-empty selection,
# other or text. open_questions (wait) and read.sh (collect) both use it.
answered_entries() {
  jq -c '.answers[] | select((.selected | length) > 0 or .other != "" or .text != "")'
}

# messages_of <ids> — the distinct messages the question ids belong to.
messages_of() {
  local id
  for id in $1; do message_of "$id"; done | sort -u
}

# open_questions <ids> — one non-blocking check: prints the ids with no answer.
# Shared by await-answer and the wait step of ask.
open_questions() {
  local msg shown answered="" id
  for msg in $(messages_of "$1"); do
    shown="$(cloche mail show "$msg" --json)" || { echo "error: cloche mail show $msg failed" >&2; return 1; }
    answered="$answered"$'\n'"$(answered_entries <<<"$shown" | jq -r .id)"
  done
  for id in $1; do
    grep -qxF -- "$id" <<<"$answered" || printf '%s\n' "$id"
  done
}
