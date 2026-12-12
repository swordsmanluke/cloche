#!/usr/bin/env bash
# lib.sh — shared helpers for the saga qa backend. Source it; do not run it.
# SAGA_BIN overrides the saga binary (tests point it at a stub).
SAGA_BIN="${SAGA_BIN:-saga}"

# saga_show <question-id> — `saga show <id> --json` on stdout. Real Saga's JSON:
# {"id","prompt","status":{"state"},"options":[{"position","label"}],
# "answers":[{"author":"human|agent","select":[1],"other","status":null,"text"}]}
# — author is a plain string and an answer's status may be null. (read.sh also
# tolerates an object author carrying a .kind field.)
saga_show() { "$SAGA_BIN" show "$1" --json; }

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

# open_questions <ids> — one non-blocking check: prints the ids that have no
# answer yet. Shared by await-answer and the wait step of ask.
open_questions() {
  local id json n
  for id in $1; do
    json="$(saga_show "$id")" || { echo "error: saga show $id failed" >&2; return 1; }
    n="$(printf '%s' "$json" | jq '(.answers // []) | length')" || { echo "error: unparseable saga show output for $id" >&2; return 1; }
    [ "$n" != 0 ] || printf '%s\n' "$id"
  done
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

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum; else shasum -a 256; fi | cut -d' ' -f1
}

# Restart (design §4): the ids an ask posted are recorded under
# .cloche/runs/saga-asked/, keyed by task and the question file's contents.
# Containers mount only their own run directory, so none can reach a record.
# A record is the attempt that last used the ids, then one id per line.

# asked_record <question-file> — the record's path; nothing outside a task. The
# key covers the file and the content of every doc and attach it names (paths
# already validated), so an edited document is posted again.
asked_record() {
  local sum key path files=""
  [ -n "${CLOCHE_TASK_ID:-}" ] && [ -n "${CLOCHE_ATTEMPT_ID:-}" ] &&
    [ -n "${CLOCHE_PROJECT_DIR:-}" ] || return 0
  sum="$(sha256 < "$1")" || return 1
  while IFS= read -r path; do
    path="$(printf '%s' "$path" | jq -r .)"
    files="$files$path $(sha256 < "$CLOCHE_PROJECT_DIR/$path")"$'\n'
  done < <(question_paths "$1")
  [ -z "$files" ] || sum="$(printf '%s\n%s' "$sum" "$files" | sha256)" || return 1
  key="$(printf '%s\n%s' "$CLOCHE_TASK_ID" "$sum" | sha256)" || return 1
  printf '%s\n' "$CLOCHE_PROJECT_DIR/.cloche/runs/saga-asked/$key"
}

# recorded_ids <record> <count> — the ids an earlier attempt posted. Nothing when
# there is no record, this attempt wrote it (asking again is a new question), or
# it does not hold <count> ids.
recorded_ids() {
  local record="$1" ids
  [ -f "$record" ] && [ ! -L "$record" ] || return 0
  [ "$(head -n1 "$record")" != "$CLOCHE_ATTEMPT_ID" ] || return 0
  ids="$(tail -n +2 "$record")"
  [ "$(printf '%s' "$ids" | grep -c . || true)" -eq "$2" ] || return 0
  printf '%s\n' "$ids"
}

# record_ids <record> <ids> — replace the record in one rename.
record_ids() {
  local tmp
  mkdir -p "$(dirname -- "$1")" && tmp="$(mktemp "$1.XXXXXX")" || return 1
  printf '%s\n%s\n' "$CLOCHE_ATTEMPT_ID" "$2" > "$tmp" && mv -f -- "$tmp" "$1" && return 0
  rm -f -- "$tmp"
  return 1
}
