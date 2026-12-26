# Agent mail

Status: Draft. Decisions below were made by Lucas in conversation on 2026-12-18 to
2026-12-20 (GitHub issue #55). v0.5 tickets created 2026-12-20 (section 8); v1 not yet ticketed.

Agents send mail to a cloche address and can wait for a reply. Humans read, answer and
send mail from the CLI and the dashboard. The long-term goal is a Saga-like interface
inside cloche for answering agent questions, with the mail store as the searchable record
of what was asked and decided.

Design only.

## What exists today

- **Questions.** The `qa` interface (`ask`, `ask-async`, `await-answer`, `read-answer`) is
  filled by the `saga` module (`docs/modules.md`, "Asking questions"). A step writes a
  question file, `ask` posts it and waits at a poll step, and the answers come back as a
  file. Cloche itself does not know how to ask a question.
- **Signals.** Inbound only: `POST /api/projects/{name}/signals` starts
  `handle-notification`.
- **"Needs you".** Attention items derived by `internal/attention`. An agent cannot put a
  free-form message there.
- **KV store.** `clo get` / `clo set`, scoped to a run, attempt or task. No addressing, no
  read state, no reply.

What is missing: a durable, addressed message store that the daemon owns, that outlives a
run, and that controls who may read.

## Decisions

| # | Decision |
|---|---|
| D1 | Mail is built alongside the `qa` interface, not as a replacement for `ask`. The goal is to end up with a Saga-like interface inside cloche. |
| D2 | Waiting for a reply is a poll step. No agent process blocks on a reply. |
| D3 | v1 is agent-to-human and human-to-agent. Agent-to-agent mail is set aside. |
| D4 | Mail only carries the message. Sending never pauses the loop or a run; the workflow decides. |
| D5 | Messages carry structured questions and attachments, enough to replicate Saga's Q&A format. |
| D6 | The backend and CLI ship first (v0.5). v1 needs the web UI, which is how the feature is validated and used. |
| D7 | Addresses are daemon-wide, not per project. |
| D8 | There is one read mechanism. Forwarding by a poll step reads the same way a human or an agent does. "Read" and "read by a human" are not tracked separately. |
| D9 | A mailbox has a type, set when it is created: general or Q&A. The web UI shows a reading view or an answering view accordingly. |
| D10 | Messages are never deleted automatically. Read mail and its replies stay searchable. |
| D11 | A judge is an ordinary agent step that searches earlier mail before a question is sent. No special handling. |
| D12 | Agents read only their own mailbox by default. Each project gets a mailbox named after it, readable by any agent in that project. A workflow can carry a mailbox config naming further mailboxes its steps may read. Humans can read every mailbox. |
| D13 | A `mail` module implements the `qa` interface, so `bind qa = mail` and `bind qa = saga` are interchangeable. The question workflow is built in the module first. |
| D14 | Opening a message in the web UI marks it read, including in a mailbox agents read. The UI has a button to mark a message unread again. |
| D15 | Agents can send to any address. |
| D16 | Addresses come from config files. An agent does not choose an address at run time. |
| D17 | The `qa` interface gains an optional mailbox name. Mail uses it; Saga does not need it. |
| D18 | A project's mailbox is named after its repository, or after a mailbox name set in its config. (Stated as "likely the best option".) |
| D19 | Search covers question and answer text. |
| D21 | `ask` and the other `qa` workflows stay as they are. General mail is sent and checked with commands on `cloche` and `clo`, not through module workflows. |
| D22 | Two projects, or two checkouts of one repository, may share a mailbox. `cloche validate` warns about it; nothing is refused. |
| D23 | Mailbox names are configured in three places: the project's own mailbox name in `.cloche/config.toml` under `[mail]`; the addresses a workflow's steps may send to and read from in a `mail` block in the workflow; the Q&A mailbox for `ask` as an `env.` value on `bind qa = mail`, overridable on a step's `with`. |
| D20 | No size or count caps on attachments or messages: the store is local. Copying content out to design docs and deleting messages are manual and up to the user. |
| D24 | An agent's return address is a random UUID minted by the daemon and mapped to its task inside the daemon. It is not derived from the task or run id, so it cannot be predicted or claimed in advance to intercept a task's mail. (2026-12-21) |
| D25 | The address is per task, not per run: every run and attempt of a task shares it, so a retried attempt can read answers sent to an earlier one. (2026-12-21) |
| D26 | Agent addresses are not listed as mailboxes. All of them live in one reserved mailbox, `agents`; the UI shows a return address as an alias (the task and run), never the UUID. (2026-12-21) |
| D27 | No ownership concept for read state. In the web UI, messages in `agents` are opened in peek mode (never marked read); opening a message in any other mailbox marks it read, as in D14. On the CLI a person asks explicitly with a flag to read without marking read. (2026-12-21) |
| D28 | A human's reply or answers to an agent's message are delivered to the sender's address. Answering a Q&A message counts as its reply everywhere. (2026-12-21) |
| D29 | Agent-to-agent mail is not blocked (this lifts the limit in D3). It is a supported channel: a step may reply to mail it received and send to addresses in its workflow's `send` list. Monitoring for misuse is designed separately in `docs/plans/2026-12-21-agent-mail-monitoring.md` and is not part of this phase. (2026-12-21) |
| D30 | By-id reads stay human-only. A step reads only its project mailbox, the mailboxes its workflow lists, and its own task address. (Follows from D24 and D28; proposed by the assistant, accepted with the address design.) Revised 2026-12-23: a step may read by id (`clo mail show`, `cloche mail show`) a message it could already check, one delivered to its own task address or in a mailbox it may read; the mailboxes a step reads are unchanged, and a message it may not read is refused the same way as a missing id. Reading everything with `check --json` to find one message was the only alternative, and reply and attachment download already applied this per-message check. |

## 1. Model

**Mailbox.** Daemon-wide, stored by the daemon. Fields: name, type (`general` or `qa`),
addresses. Created through the CLI or the web UI; the type is fixed at creation (D9).

**Address.** `@name`. Points at exactly one mailbox; a mailbox can have several addresses.

**Message.**

| Field | Notes |
|---|---|
| id | Daemon-assigned. |
| thread | A reply joins the thread of the message it answers. |
| address | The address it was sent to. |
| sender | A human, or the project, task, run and step that sent it. Recorded on every message, since one mailbox collects from every project (D7). |
| subject, body | Text. |
| questions | Q&A mailboxes only: the question batch (section 3). |
| attachments | Files copied into the daemon's store at send time (section 3). |
| expects reply | Set by the sender. On a qa message, answering it counts as the reply (`reply` is refused there). |
| read at | Empty until read (section 4). |
| reply / answers | The reply message, or the answers to a question batch. |

**Types are strict.** A Q&A mailbox refuses a message with no question batch. A general
mailbox refuses a question batch. Each view then has one shape to render.

**Default mailbox.** Each project gets a general mailbox (D12). Its name is the
repository's name, or a mailbox name set in the project's config, which is also how two
projects with the same repository name are told apart (D18).

## 2. Access

- **Humans** read, search, answer and send to every mailbox.
- **Agent steps: reading and searching.** A step may read and search its project's own
  mailbox, plus the mailboxes named in its workflow's mailbox config. Everything else is
  refused (D12).
- **Agent steps: sending.** Any address is allowed (D15). The address is written in
  config, never picked by the agent (D16): see section 5.

Agent-to-agent mail (D3) is out of scope. The sender field and the access rules leave room
for it.

## 3. Questions and attachments

A Q&A message carries the question batch the `qa` interface already defines
(`docs/modules.md`): `title`, `context`, `docs`, and `questions`, each with `prompt`,
`detail`, `options`, `docs` and `attach`. Its answers are the same answers file: a list of
`{id, prompt, selected, other, text, author}` in id order. An agent's output is therefore
the same whether the workflow binds `qa` to Saga or to mail (D5, D13).

Attachments follow the existing file-safety rules for question files: regular files only,
no symlinks, copied without following links, since a container can write the run
directory. The daemon keeps its own copy, so an attachment outlives the run.

## 4. Reading, forwarding and search

- **Read.** Reading returns a mailbox's unread messages and marks them read in the same
  operation. A human in the UI, `cloche mail read`, an agent's `clo mail read` and a
  forwarding poll step all use it (D8). A forwarder therefore never sees a message twice.
- **Opening in the UI** marks a message read (D14). A "mark unread" action puts it back,
  for the case where a human opened mail an agent still needs.
- **Answered** is separate from read. A waiting poll step on a Q&A message checks for
  answers, not read state.
- **Search.** Returns earlier messages with their replies and answers and does not change
  read state. It covers subject and body, question text and answer text (D19); attachment
  contents are not searched. An agent can search exactly the mailboxes it may read. A judge (D11) is an
  agent step that searches before sending.
- **Retention.** Nothing is deleted automatically (D10), and there are no caps (D20). A
  human can delete a message by hand.

## 5. Sending and waiting

- General mail is sent with `cloche mail send` on the host and `clo mail send` in a
  container, and unread mail is fetched with `cloche mail check` / `clo mail check` (D21).
  Questions keep going through `ask`.
- The addresses a step can use come from the workflow's `mail` block (D16, D23):

  ```
  workflow dev {
    mail {
      send = ["alerts", "design-review"]
      read = ["dev-notes"]
    }
  }
  ```

  (Syntax illustrative.) Any mailbox can be listed (D15). `clo mail send` to an address
  the workflow does not list is refused. The project's own mailbox is readable without
  being listed (D12).
- To wait, the step ends with a result wired to a poll step. The poll stays pending until
  the reply or the answers exist, and they become input to the next step (D2). For general mail the poll script
  is a `mail check` for the reply; for questions it is `await-answer`, unchanged.
- Sending has no other effect (D4). A workflow that must stop on an alert wires that
  itself.

## 6. The `mail` module

A module with `interface = "qa"` and the four workflows `ask`, `ask-async`, `await-answer`
and `read-answer`, with the same `kv:` inputs and `out:` outputs as the saga module.
Nothing about questions is hardcoded in the daemon (D13).

The module needs a Q&A mailbox to post to. The `qa` interface gains an optional mailbox
name (D17), set in config on the bind, the workflow or the step like any other `with`
value. The saga module ignores it. The project's own default mailbox cannot serve, because
it is a general one.

The saga module runs a judge step inside `ask`. Under D11 the mail module has no judge of
its own; a workflow that wants one adds an agent step before `ask`.

## 7. Human interfaces

**CLI (v0.5).** `cloche mail` for mailboxes (create, list), and for messages (list, show,
check, search, reply, send, mark unread, delete), and for deleting a mailbox (host only; one that holds messages is refused unless explicitly deleted with them, D10, D20). `clo mail` in containers for send,
check and search. `cloche status` shows unread counts per mailbox, and a message that expects a
reply appears under "Needs you".

**Web UI (v1).** Decided in Saga on 2026-12-20 (batch CLOCHE-B133, with mockups):

| Ruling | Decision |
|---|---|
| CLOCHE-A475 | The Mail page is a grid of mailbox cards, each with its type, unread count and latest subject, plus a "New mailbox" card. A card opens that mailbox on its own page: message list on the left, open message on the right. Search on the Mail page covers all mail. |
| CLOCHE-A476 | A Q&A mailbox shows a question batch whole, on one scrolling page, with one Submit for the batch. |
| CLOCHE-A477 | In a general mailbox the reply box is always open under the message. The message view also has Mark unread and Delete, the attachments, and the sender as a link to its task, run and step. |
| CLOCHE-A478 | New mail is written on a page of its own, with a link back to Mail. |
| CLOCHE-A479 | The Mail nav item carries the unread count on every page. The Status page's Needs attention panel also lists each open question batch and each message that expects a reply. |

Creating a mailbox, decided in Saga on 2026-12-20 (batch CLOCHE-B134, with mockups):

| Ruling | Decision |
|---|---|
| CLOCHE-A480 | The New mailbox form is a page of its own, with a link back to Mail. |
| CLOCHE-A481 | The type is chosen from two cards, General and Q&A, each with a one-line description and a small sketch of its view. The form says the type cannot be changed after creation. |
| CLOCHE-A482 | Addresses are entered as chips in one field. |

The mockups showed the mailbox's own name as an address that cannot be removed. That was
an assumption in the mockups and was not ruled on separately.

## 8. Phases

**v0.5: backend and CLI.** Tickets (beads, label `agent-mail`): 1 `wrapped_cloche-akqe`, 2 `wrapped_cloche-edji`, 3 `wrapped_cloche-u57p`, 4 `wrapped_cloche-9o2l`, 5 `wrapped_cloche-0oul`, 6 `wrapped_cloche-jtri`, 7 `wrapped_cloche-0vfw`, 8 `wrapped_cloche-vm30`, 9 `wrapped_cloche-xuwv`.

1. Store and model: mailboxes, addresses, messages, threads, read state; nothing deleted
   automatically.
2. `cloche mail` for mailboxes and messages on the host: create, list, show, send, check,
   reply, mark unread, delete. Depends on 1.
3. The project mailbox: created on `cloche init`, named from the repository or `[mail]` in
   `config.toml`; `cloche validate` warns when two projects share one. Depends on 1.
4. The workflow `mail` block and `clo mail send` / `check` in containers, with the access
   check. Depends on 2 and 3.
5. Attachments: copied into the daemon's store under the question-file safety rules.
   Depends on 2.
6. Search over subject, body, question and answer text, on `cloche mail` and `clo mail`.
   Depends on 2, 4 and 7.
7. Q&A mailboxes: the question batch and answers file on a message; strict types.
   Depends on 1 and 2.
8. The `mail` module implementing `qa`, with the optional mailbox name. Depends on 5 and 7.
9. Unread counts in `cloche status`; "expects a reply" under "Needs you". Depends on 2.

**v1: the web UI.** Decided in section 7. Mockups of the chosen options: `docs/design/mockups/agent-mail/`. Tickets (beads, label `agent-mail`): 1 `wrapped_cloche-gqka`, 2 `wrapped_cloche-duch`, 3 `wrapped_cloche-h9q2`, 4 `wrapped_cloche-gsqh`, 5 `wrapped_cloche-9bt0`, 6 `wrapped_cloche-u8le`, 7 `wrapped_cloche-1yp5`.

Versioning: a new major feature, so a minor version bump.

## 9. Task addresses (v1.1)

Found 2026-12-21: `bind qa = mail` could not work. The module's steps read answers with
`cloche mail show ID --json`, which only a human may call, and answers were stored on the
question message in the Q&A mailbox, where the asking run cannot read.

- When a task first uses mail the daemon mints a UUID address for it and keeps the
  task-to-address mapping in its store (D24, D25). A person or a step cannot create, claim
  or remove an address of that form.
- Every task address resolves to the reserved mailbox `agents` (D26). A message records
  the address it was delivered to, so a task reads only its own mail there. A step may
  always read its own task address, with no `mail` block.
- Every message a step sends carries its task address as the sender address, set by the
  daemon from the authenticated run.
- A human's reply to an agent's message, and the answers to an agent's question batch, are
  delivered to the sender's task address in the same thread (D28). The `mail` module waits
  with a check of its own address. Delivery is a second message at that address (the reply
  or an answer message carrying the answers in the answers-file format, stored structured
  so `check --json` prints them); answers stay recorded once on the question, which is
  what search finds. A message sent by a human delivers nothing extra.
- A step may reply to a message it received. It may not send to a task address any other
  way; a human may, by the task's alias.
- People see an alias such as `@wrapped_cloche-bzyq (6gom)`, not the UUID (D26).
- Web UI: one Agents card on the Mail page; inside, mail grouped by project, task and run.
  Opening a message there never marks it read (D27). CLI: `cloche mail check --peek`.

Tickets (beads, label `agent-mail`): 1 `wrapped_cloche-nl7y` (task addresses and the
`agents` mailbox), 2 `wrapped_cloche-tb75` (reply and answer delivery, depends on 1),
3 `wrapped_cloche-8bf9` (`--peek` on the CLI, depends on 1), 4 `wrapped_cloche-0tgk` (the
`mail` module reads its own address, depends on 2 and 3). The web UI ticket follows the
mockup's approval.

## Open questions

1. **No mailbox named.** What `ask` does under `bind qa = mail` when config names no
   mailbox, or names one that does not exist or is not a Q&A mailbox. Proposed: `ask` fails
   with an error naming the fix, and `cloche validate` reports it earlier.
