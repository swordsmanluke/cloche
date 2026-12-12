# saga

A `qa` backend over [Saga](the decision-record tool). Bind it:

```
bind qa = saga { env.SAGA_PROJECT = "cloche" }
```

and call it from a step:

```
step ask {
  workflow_name = "ask"
  results       = [success, fail]
}
```

| Workflow | `kv:` | `out:` | Behavior |
|---|---|---|---|
| `ask` | `questions_file` | `question_ids`, `answers_path` | Posts the file, waits for the answers (checked every 60s, for up to 72h) and writes the answers file. Fails on a refused file, a failed post, a failed check or the timeout; posted questions stay open in Saga. |
| `ask-async` | `questions_file` | `question_ids` | Posts and returns without waiting. |
| `await-answer` | `question_ids` | `questions_open` | One non-blocking `saga show <id> --json` per id; open = no answer yet. |
| `read-answer` | `question_ids` | `answers_path` | Writes the same answers file as `ask`: the selected option labels, "Other" text and note of each answer. Fails when any id is unanswered. |

## The judge

`ask` and `ask-async` run a judge before they wait or return: a host `claude` step that
answers what it can settle from evidence and leaves the rest for a person
(`prompts/judge.md`: the generic rules, then `judge.md`). A failed, timed-out or
over-budget judge never fails the ask. It reads question text an agent wrote; for
human-only questions set `env.SAGA_JUDGE = "off"`.

## Restart

`ask` records the posted ids in `.cloche/runs/saga-asked/`, keyed by task and a hash of the
question file; no container mounts it. A later attempt of the task asking the identical
file (after a daemon restart or the timeout) reuses the ids and posts nothing. A second
identical ask in one attempt, a reworded file, and `ask-async` post new questions. Delete
the directory to force a new post.

## The question file

JSON `{title, context, docs, questions: [{prompt, detail, options, docs, attach}], backend}`. It needs a title,
at least one question, a prompt in each and a label on every option (`description` and
`recommended` are optional), with no other keys; anything else fails the ask before
anything is posted. It is posted as one
`saga ask -p $SAGA_PROJECT -f <feature> --file <file> --json` batch. The feature is the
file's `backend.feature`, else `$SAGA_FEATURE`. The file must be a regular file (not a
symlink) directly inside the calling run's `temp_file_dir`:

```
dir=$(clo get temp_file_dir)
# write $dir/questions.json
clo set questions_file "$dir/questions.json"
```

`docs` (on the batch and on a question) and `attach` (on a question) link documents and
attach a file, as `saga ask` batch files do. `docs` is a list of strings and `attach` is
one string. Each is a path relative to the project (no absolute path, no `..`), and the
file must exist and be a regular file, not a symlink. A bad one fails the ask before
anything is posted. They are passed through to `saga ask`, which runs from the project
directory when the batch has any `docs` or `attach`, and otherwise from the directory the
step started in. Both are optional.

## The answers file

`answers-<first id>.json` in `temp_file_dir`; `answers_path` holds its path relative to the
project. One entry per id, in order:

```json
[{"id": "CLOCHE-Q1", "prompt": "...", "selected": ["Short name"], "other": "", "text": "...", "author": "human"}]
```

`selected` is `[]`, and `other` and `text` are `""`, when unused. A human's answer is
preferred over an agent's (the latest if none is human's); deprecated answers are ignored.
`author` is Saga's own author string (`human` or `agent`).

`cloche questions` was removed (migration: [docs/modules.md](../../../docs/modules.md#migrating-from-cloche-questions)),
so nothing serves `asking.md` any more; prompts may reference it as a file.

## Prerequisites

`saga` and `jq` on the host `PATH`. `SAGA_BIN` overrides the binary. Saga's server is
`--server` or `$SAGA_URL`. No credentials in cloche.
