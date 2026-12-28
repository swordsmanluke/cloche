# mail

A `qa` backend over `cloche mail`. Bind it, naming the Q&A mailbox:

```
bind qa = mail { env.QA_MAILBOX = "questions" }
```

The mailbox must exist and be a `qa` mailbox (`cloche mail create questions --type qa`).
A step's `with { env.QA_MAILBOX = "other" }` overrides the bind. The saga module ignores
the value, so `bind qa = saga` and `bind qa = mail` are interchangeable.

| Workflow | `kv:` | `out:` | Behavior |
|---|---|---|---|
| `ask` | `questions_file` | `question_ids`, `answers_path` | Posts the file as one message to the mailbox, with the files its questions `attach`, waits (checked every 60s, for up to 72h) until every question is answered and writes the answers file. |
| `ask-async` | `questions_file` | `question_ids` | Posts and returns without waiting. |
| `await-answer` | `question_ids` | `questions_open` | One non-blocking check; open = no answer yet. |
| `read-answer` | `question_ids` | `answers_path` | Writes the same answers file as `ask`. Fails when any id is unanswered. |

A question's `attach` is one path or a list of paths (`"attach": ["docs/a.png", "docs/b.mp4"]`),
relative to the project; every file is sent with the message and shown beside that
question, in the order given. A file named by several questions is sent once. Two
different files with the same file name are refused, as attachments are stored by name.
The saga module takes one string only, so a question file meant for either backend
attaches at most one file per question.

There is no judge: a workflow that wants one adds an agent step before `ask`.
`ask` and `ask-async` fail, posting nothing, when `QA_MAILBOX` is unset or names a
mailbox that is missing or not a `qa` one (the daemon refuses the send; a step may not
list mailboxes); `cloche validate` reports the same.

## How answers are read

A step cannot read the question message, which sits in the `qa` mailbox. When a human answers, the daemon delivers one message
carrying every answer to the asking task's own address, and the scripts read it with
`cloche mail check --json` (no mailbox). A check consumes what it returns, so each answer
is kept in `.cloche/runs/mail-answers/<task id>/<question id>.json` (per run when there is no
task). A later poll, the collect step and a later attempt of the same task read from there.
No script calls `cloche mail show`: a step may show only mail it could check, and the
question message is not that.
