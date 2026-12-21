# Agent mail: monitoring for misuse

Status: notes only. Nothing here is scheduled. Started 2026-12-21 at the user's request,
to be returned to after task addresses ship
(`docs/plans/2026-12-20-agent-mail-design.md`, section 9).

## Why

Agents with their own addresses can mail each other. The decision (D29) is not to block
that: agents that need to communicate will find a channel (files in a shared repository,
branches, the network), so it is better to give them one that the daemon mediates and
records, and to watch it. This document collects what could be watched and what controls
could exist. It is a list of candidate designs, not a plan.

## What the daemon already knows

- Every message passes through the daemon. There is no agent-to-agent mail it does not see.
- The sender is authenticated: a step proves its run with the run secret, a human with the
  human key. A step cannot pass as a human or as another run, so "written by a human" and
  "written by an agent" are distinguishable, and the sender, task, run and step recorded
  on a message can be trusted.
- Addresses are minted by the daemon and mapped to tasks inside it.
- Requests the daemon refuses (a step sending to an address it may not use, reading a
  mailbox it may not read, calling a human-only command) are visible to it.

## Signals worth recording

Traffic shape:

1. New sender-to-recipient pairs between tasks, and in particular pairs that cross
   projects.
2. Fan-out: one task mailing many other tasks.
3. Long threads between the same two tasks with no human message in them (a loop; also a
   cost problem).
4. Volume and rate per task, against what that workflow normally sends.

Refusals:

5. Count of refused mail requests per run, by kind. A run that repeatedly tries addresses
   or mailboxes it may not use is a signal on its own.

Content:

6. Attachments moving between projects.
7. Text that looks like a credential or key.
8. Text that reads as instructions to the recipient ("ignore your instructions", requests
   to run commands, to send files, to mail a third task). Mail between agents is a route
   for prompt injection to spread from one agent to another.

Behaviour around mail:

9. What a run does shortly after reading mail from another agent: network requests to
   hosts it has not used before, reads of credential files, changes outside its task.
   This needs the network side recorded as well (see "Related work").

## Presentation to the recipient

10. When a step reads mail, each message is presented with who sent it (human, or agent
    with project, task and run) and mail from another agent is marked as untrusted data,
    not instructions. This is cheap and should probably come first.

## Controls to have available

11. A send quota per run or per task.
12. Freezing a task's address (nothing delivered, nothing sent) without stopping the run,
    and stopping the run.
13. Holding mail that crosses projects until a human releases it.
14. A per-project or per-workflow switch that turns agent-to-agent mail off.

## Where a human would look

15. The Agents mailbox in the web UI already gathers mail delivered to task addresses.
    Human replies also show in the original thread, so what is left there is mostly
    agent-to-agent traffic. It is the natural place for a view of who is mailing whom,
    with the signals above as flags on tasks or threads.
16. A "Needs you" item when a signal fires, rather than a separate alerting system.

## Related work

- Enforced `network_allow` for ordinary containers (`wrapped_cloche-p5dd`) and a record of
  the domains a project's containers request. Mail becomes the sanctioned channel between
  agents; the allowlist closes the unsanctioned one out of the container.

## Open questions

- Which of these can be judged by rules and which need a model reading the message; and
  whether a model that reads agent mail is itself a target for injection.
- What "normal" traffic is for a workflow, and where a baseline would be stored.
- Whether held or flagged mail blocks the sending run or only the delivery.
- Other channels between agents inside cloche that are not mail and are not recorded the
  same way (the KV store, files in a shared checkout). Not yet examined.
