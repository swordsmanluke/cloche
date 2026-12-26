# Safety Guide

This document covers good practices for using Cloche securely. The central concern is
the **Lethal Trifecta** of LLM-powered agent usage: when a system simultaneously has
(1) access to private data, (2) exposure to untrusted content, and (3) the ability to
communicate externally, it becomes vulnerable to prompt injection attacks that can
exfiltrate sensitive information. Cloche's architecture is designed to let you break this
trifecta, but only if you configure it correctly.

## The Lethal Trifecta

Any system that combines all three of the following is at risk:

1. **Access to private data** — The agent can read source code, credentials, API keys,
   internal documentation, or customer data.
2. **Exposure to untrusted content** — The agent processes inputs that an attacker could
   influence: issue descriptions, pull request comments, dependency READMEs, web pages,
   or fetched API responses.
3. **Ability to communicate externally** — The agent can make HTTP requests, send emails,
   push to remote repositories, or otherwise transmit data outside the local environment.

When all three are present, a prompt injection hidden in untrusted content can instruct
the agent to exfiltrate private data through the external communication channel. The
defense is to remove at least one leg of the trifecta.

Cloche helps by isolating agent work inside containers where you control filesystem
access and network egress. But the host side of Cloche has no such isolation — host-side
agent steps run with the daemon's full OS privileges. The recommendations below focus on
keeping host-side exposure minimal and container-side access restricted.

## Minimize Host-Side Agent Usage

Host workflows (those with a `host { }` block) run directly on the host machine. Agent
steps in host workflows inherit the daemon's permissions: full filesystem, full network,
all environment variables.

**Prefer container workflows for agent work.** The `workflow` step type in host workflows
dispatches work to an isolated container. Use it:

```
workflow main {
  step prepare-prompt {
    run = ".cloche/scripts/prepare-prompt.sh"
    results = [success, fail]
  }

  step develop {
    workflow_name = "develop"
    results = [success, fail]
  }

  prepare-prompt:success -> develop
  prepare-prompt:fail    -> abort
  develop:success        -> done
  develop:fail           -> abort
}
```

In this pattern, the host workflow uses a *script* step (deterministic, no LLM) to
prepare the prompt and a *workflow* step to dispatch it to a container. No agent step
runs on the host.

**If you must use host-side agent steps**, limit what the agent can access:

- Run the daemon under a dedicated service account with restricted filesystem
  permissions rather than your personal user account.
- Avoid setting broad environment variables (cloud credentials, database URLs) in the
  daemon's environment. Only export what is strictly needed.
- Keep host workflows simple — use them for orchestration (scripts and workflow dispatch),
  not for direct agent work.

## Network Allowlisting

Containers should have the minimum network access needed for their task. The workflow DSL
accepts a `network_allow` list in the `container {}` block. Cloche enforces the list: the
container runs on a Docker `--internal` network behind an egress sidecar that relays only the
listed hosts:

```
workflow develop {
  container {
    image         = "my-project:latest"
    network_allow = ["api.anthropic.com", "github.com"]
  }

  step implement {
    prompt = file(".cloche/prompts/implement.md")
    results = [success, fail]
  }

  implement:success -> done
  implement:fail    -> abort
}
```

> **Enforcement.** A workflow that sets `network_allow` (other than just `["*"]`) runs its
> container on a Docker `--internal` network with no route out, behind an egress sidecar
> (read-only, unprivileged, `no-new-privileges`). Only HTTPS (CONNECT) to the listed hosts is relayed, plus the
> daemon's gRPC and HTTP ports, which are always reachable. Git over SSH and plain HTTP from
> inside the container stop working under a list; results leave through the daemon's
> extraction to branches. A workflow with no `network_allow` keeps unrestricted network.
> If the network or sidecar cannot be set up, the run fails with an error saying so; it never
> falls back to open networking. A workflow with a restricted network may not declare services.
> The restriction is applied by cloche when the container starts, so the agent cannot undo it
> from inside; your `.cloche/Dockerfile` needs nothing for it. Do not bake `HTTPS_PROXY`,
> `NO_PROXY` or `no_proxy` into the image (cloche sets them at start), and do not rely on
> tools that bypass the proxy variables. `cloche validate` rejects a malformed host and warns
> when a prompt step's workflow does not list `api.anthropic.com`; `cloche doctor` shows
> which workflows are restricted and to what.

A good allowlist includes only:

- The AI provider API endpoint (e.g. `api.anthropic.com`)
- Your git remote for pushing results (e.g. `github.com`)
- Language-specific package registries only if the workflow installs dependencies

Everything else — documentation sites, third-party APIs, general internet — should be
excluded unless the task specifically requires it. The agent may be less capable without
web access, but the security tradeoff is worth it for tasks involving sensitive code.

### Docker Network Isolation

The in-cloche mechanism for limiting egress is `network_allow`, enforced through the
egress sidecar described above. For finer control than a
host list, add Docker-level restrictions in your project's Dockerfile or via Docker runtime options:

**Drop all network by default.** If your workflow does not need any network (e.g. pure
code editing with tests), override the container's network at the Docker level:

```dockerfile
# In your .cloche/Dockerfile — no network-dependent steps
FROM cloche-base:latest
# Install all dependencies at build time so no runtime downloads needed
COPY requirements.txt .
RUN pip install -r requirements.txt
```

When all dependencies are baked into the image, the container needs no outbound access
except for the AI provider API.

**Restrict DNS resolution.** Containers use Docker's embedded DNS by default. For
tighter control, you can specify DNS servers that only resolve your allowlisted domains,
or use a DNS-based firewall.

**Avoid `--privileged` and `--cap-add`.** Cloche containers do not need elevated
capabilities. The container starts as root only to fix ownership, then drops privileges
(`gosu agent`), so the agent process runs as an unprivileged `agent` user. Never run Cloche
containers with `--privileged` or add capabilities like `NET_ADMIN` unless you have a
specific, justified need.

## Network sidecars

Two features put a small extra container between an agent and the network: the
**allow-list** (`network_allow`, above) and **domain recording** (a project
switch that records the names its containers look up). This section is for
the reader who is right to be suspicious of that. It says what the sidecar is,
when it exists, what it can and cannot see, where its data lives, how to
inspect it, and how to check by hand that what runs is what the source says.

### What it is, and when it exists

The sidecar is one container running one statically linked program from an
image that contains nothing else (`FROM scratch`: no shell, no package manager).
Your project's image is never used for it.

**Nothing by default.** A run whose workflow does not set `network_allow` and whose
project has not turned recording on gets no sidecar, no extra Docker network, no
proxy environment variable and no resolver setting. Its container is created
with exactly the arguments it always had; a test pins that. The sidecar and its
network are created when such a run starts, and removed when it ends.

Turning recording on is a per-project setting and takes effect for everyone who
runs the project: there is no per-person acknowledgement, so in a shared
repository the team decides together. Cloche tells you whenever it is on: `cloche
validate` and the first run after any change print a notice, `cloche status`, the
run page and the project page carry a marker, and the run page's Network panel lists
everything below.

### What it can see, and what it records

- **Allow-list sidecar.** It relays HTTPS as an opaque `CONNECT` tunnel. It sees
  the destination host and port the container asked for, and encrypted bytes that it
  copies without reading. It does not terminate TLS, hold a certificate for any site
  or look at a URL, header or body.
  It records exactly four fields per request: **host, port, allowed or refused, and
  the time.** No client address, no byte count, no content.
- **DNS recording.** The sidecar is a DNS forwarder: it passes each query unchanged to
  the same public resolvers (8.8.8.8, 8.8.4.4) an ordinary container is given and the
  answer back unchanged, and records only the **name looked up** and the time. No client
  address and no answer.
- A test pins those field lists, so adding one fails the build.

Each decision is also written to the run's own log (`.cloche/logs/.../full.log`).

### Where the data lives, and that nothing is sent

The sidecar writes to its standard output; the daemon copies it into files on this
machine, under the project: `.cloche/logs/network/<run>/` holds `sidecar.json` (the
image, arguments, checksums and customisations), `decisions.jsonl` and `sidecar.log`.
The sidecar has no code that sends anything anywhere: its only outbound traffic is
the tunnels the container asked for. Cloche sends nothing to Anthropic or anyone
else on its behalf.

### How to inspect it

- `cloche network show <run-or-attempt-id>` prints the domains requested, allowed
  and blocked with counts and times, the log, the disclosures in force, the image id,
  arguments, checksums and the result of the check, and each customisation with the
  config file it came from. The run page's Network panel and the project page's
  summary show the same data. A run with no sidecar says so in one line.
- While a run is live: `docker ps --filter label=cloche.kind=network-sidecar` and
  `docker network ls --filter label=cloche.kind=network-sidecar-net`. Both carry
  `cloche.run=<run id>` labels. `docker logs <name>` shows the sidecar's log, and
  `docker inspect <name>` its image and arguments.
- A daemon crash can skip teardown. At startup `cloched` also removes any
  `cloche-dns-*` forwarder sidecar of domain recording whose main container is not
  running (or no longer exists). A sidecar is left alone if its container's state
  cannot be read. The sweep is best-effort and failures are only logged.
- `cloche doctor` lists each sidecar file and its checksum and says `MISMATCH` (and
  exits non-zero) if one differs.

### How it is verified, and how to check by hand

The sidecar's Dockerfile and every input it copies are in the cloche source tree:

- `internal/sidecar/image/Dockerfile`
- `internal/sidecar/image/main.go`
- `internal/adapters/egress/egress.go`
- `internal/adapters/egress/record.go`
- `internal/adapters/egress/dns.go`

The daemon has the SHA-256 of each of these compiled in
(`internal/sidecar/sums_gen.go`). It writes them to `~/.config/cloche/sidecar/<id>/`
(the files are laid out as the Dockerfile `COPY`s them; the Dockerfile is there too)
where you can read them, and **before it builds or starts a sidecar it checks every
file there against those checksums.** It also checks that the image it is about to
start carries a label with each checksum and has the image id it recorded when it built
it. If a single byte differs, the sidecar is not built or started and the run fails with
an error naming the file and both checksums. There is no flag, option or setting
that skips this check.

To check by hand:

```
cd ~/.config/cloche/sidecar/*/          # the directory `cloche doctor` names
sha256sum Dockerfile main.go internal/adapters/egress/egress.go internal/adapters/egress/record.go internal/adapters/egress/dns.go
```

Compare with `internal/sidecar/sums_gen.go` in the source you built cloche from (or
with `cloche doctor`), and with the image's labels:
`docker image inspect cloche-sidecar:<id> --format '{{json .Config.Labels}}'`.
The only image the Dockerfile pulls is the Go toolchain image used to compile the
program, pinned by digest. The image is built locally by `make install` or on first
use (`cloche network build`).

### Certificate authorities

Cloche never adds a CA to anything. If you need your own (for example behind a company
proxy), name a directory of PEM certificates, or one PEM bundle, in the **daemon's own
config**, `~/.config/cloche/config`:

```toml
[sidecar]
ca_path = "/etc/ssl/corp-ca"
```

That file is outside every repository and is never mounted into a container. The
setting cannot be given by a project's `.cloche/` directory, a workflow, an environment
variable of a run, or anything else a step can write; `cloche validate` warns if a
project's config tries. The path is mounted **read-only** into the sidecar and, for a run
with a network allowlist, into the agent's container, where `SSL_CERT_DIR` (a directory) or `SSL_CERT_FILE` and
`NODE_EXTRA_CA_CERTS` (a bundle file) point at it. Those variables are set from the
daemon's config only, after every other source, so a run's own environment cannot replace
them. `SSL_CERT_DIR` and `SSL_CERT_FILE` **replace** the default trust store for OpenSSL, Go,
Python and curl, so `ca_path` must be a complete
bundle or directory that **includes the public roots** as well as your CA; a CA-only path
breaks verification of public sites such as GitHub and package registries. A directory
also needs OpenSSL hashed names (`c_rehash`) for clients other than Go.
`NODE_EXTRA_CA_CERTS` is set for a bundle file only and is additive for Node; Node gets no extra CA when `ca_path` is a directory. A CA-only bundle file still works for Node but breaks other clients. A run without an allowlist gets no CA at all (and never reads this setting, so a bad
`ca_path` cannot stop it), including a run that only records the domains it contacts, whose notice, marker and sidecar record list no CA; the CA is only ever mounted where it is disclosed. When a sidecar is set up, the notice, status marker and Network panel list the CA as
a customisation, with the config file it came from.

In plain words, what a configured CA makes possible: programs in the agent's container
trust certificates signed by it, which is what makes them work behind a company proxy.
The sidecar does not decrypt the tunnels, so it does not use the CA to read your traffic;
it logs how many certificates it found and nothing else. What a CA makes possible,
wherever it is trusted, is that whoever holds its key can make a TLS connection to any
site look genuine to a program that trusts it and read that traffic. That is why cloche
does not add one itself, takes the path only from the daemon's config, mounts it
read-only, and refuses to take one from anywhere an agent can write.

### Recording domains

Set `[network] record_domains = true` in the project's `.cloche/config.toml` to keep a
list of the host names the project's containers asked to reach. It is **off by default**;
with it off nothing is recorded, no forwarder is started and containers are created with
the arguments they always had.

- **Unrestricted container** (no `network_allow`): the container is started with the DNS
  forwarder sidecar as its resolver, in place of the two public resolvers it would
  otherwise get. The forwarder asks those same resolvers, so names resolve as before. If
  the forwarder cannot be started the run starts anyway with its usual DNS settings, and
  the run log says domain recording is off for that run: recording is an aid, not a
  safety control, and never fails a run.
- **Restricted container** (`network_allow` set): the egress sidecar already sees every
  host the container asks for, so the allowed and refused `CONNECT` hosts are recorded
  under the same switch.

The daemon keeps, in its own database only, per project and workflow and host: first
seen, last seen, a count and, for a restricted container, allowed or refused. Never a
URL, path, query string, address resolved or payload. Nothing leaves the machine.

The switch is read from `.cloche/config.toml`, merged with the user's own
`~/.config/cloche/<basename>-<hash>/config.toml`
([user-specific overrides](USAGE.md#user-specific-overrides)), so one person can turn it on for themselves
without committing it for the team. It takes effect as soon as it is set and applies to
every run of the project; there is no per-person acknowledgement, so in a shared
repository the team decides together.

The list is shown on the project page ("Domains requested"), by `cloche network
domains`, and `cloche network allow <workflow>` or the page's Copy button gives a
`network_allow = [...]` line for a workflow's `container` block, built from the hosts
that workflow's runs requested. Nothing is written into the workflow file.

**Limits.** It records name lookups, so:

- it misses connections made to bare IP addresses, and tools that bring their own
  resolver (DNS over HTTPS);
- a lookup is not proof that a connection was made;
- the counts are lookups, not requests;
- a process in an unrestricted container can bypass it (it can use another resolver);
- it is for building an allowlist, not for enforcement: only `network_allow` restricts
  anything.

### Turning it off, and clearing what was recorded

- Remove `network_allow` from the workflow (or set it to `["*"]`), and turn off the
  project's recording. The next run has no sidecar at all.
- Remove `[sidecar] ca_path` from `~/.config/cloche/config` to drop the CA.
- To clear the list of domains requested, use `cloche network domains clear` or the
  button on the project page. Turning the switch off stops recording and leaves what
  was recorded until it is cleared.
- To clear what the sidecar logged per run, delete `.cloche/logs/network/` in the project (or one
  run's directory under it). Lines already written to a run's own log go with that
  run's logs. To remove the sidecar image: `docker rmi cloche-sidecar:<id>`; cloche
  rebuilds it from the checked files the next time it is needed.

## Filesystem Isolation

Cloche containers get a *copy* of your project, not a bind mount of it. (The one
exception is the run directory `.cloche/runs/<runID>`, which is bind-mounted at
`/workspace/.cloche/runs/<runID>`.) This is a deliberate security choice:

- The agent cannot modify your host filesystem directly.
- Changes are only extracted back, via a git fetch into a quarantine repository, to a git branch after the run
  completes.
- You review the changes in a branch before merging.

**Keep this model intact.** Avoid using `CLOCHE_EXTRA_MOUNTS` to bind-mount sensitive
host directories into containers. If you need additional files in the container, prefer
the `.cloche/overrides/` mechanism, which copies files at container start time.

**Audit override files.** Everything in `.cloche/overrides/` is applied on top of
`/workspace/` in the container, including `*.merge.*` files, which are merged into
project config files. Do not place credentials or sensitive configuration in
this directory — it is checked into version control. Override files are left out of
result branches unless the agent edits them, so an override never merges back into the
project by itself.

### Files outside git: `.clocheinclude`

`.clocheinclude` (project root, gitignore-style patterns, `!` negation) names untracked
or ignored files to copy **into** each container at the same path. It is in-only:
nothing it matches is ever copied back.

- **Never list credentials in `.clocheinclude`.** A file it names is readable by the
  agent, and by anything the agent can reach. Keep `.env`, keys and tokens out of it.
- Symlinks are not copied; only regular files are.
- Generated untracked files leave a container only through the run directory,
  `/workspace/.cloche/runs/<run-id>/`, followed by a host-side copy step that you
  write and review. Changing untracked host files always takes a host-side action.
- `cloche validate` and `cloche doctor` warn when a `.clocheinclude` pattern matches
  nothing or names a tracked path (which does nothing).
- There is no per-path exclude for tracked files: whatever the base commit holds in
  the repositories a run copies reaches the container. Never commit secrets.

## Credential Handling

**API keys.** The `ANTHROPIC_API_KEY` environment variable is automatically passed into
containers. Other environment variables must be explicitly passed via `CLOCHE_EXTRA_ENV`.
Only pass what the agent needs.

**Claude credentials.** Cloche copies nothing from the host's `~/.claude` into containers.
Claude Code authenticates with a long-lived OAuth token (`claude setup-token`) that comes
from the container environment: the daemon sets every variable of
`.cloche/credentials/*.env`, `claude.env` included, on each container it starts, and the
image carries none of it (see [agent-setup-claude.md](agent-setup-claude.md)). Keep
`claude.env` mode 600 and gitignored. The values are visible to anyone who can run
`docker inspect` on the container. The agent runs with the token in its environment, so
a prompt-injected agent can read and exfiltrate it: scope the network (`network_allow`)
and revoke the token if a run is compromised. Host hooks, permissions, model and plugin
settings are never forwarded.

**Do not bake secrets into Docker images** you share or publish (local-only credential images, such as the Claude token above, are the exception). Use environment variables or runtime
injection rather than embedding API keys, tokens, or passwords in your Dockerfile or
`.cloche/overrides/`.

```
# Good: pass at runtime
CLOCHE_EXTRA_ENV=DATABASE_URL=postgres://... cloche run develop

# Bad: in Dockerfile
ENV DATABASE_URL=postgres://...
```

## Signal Intake Token

The dashboard's HTTP listener has no authentication of its own: anyone who can reach
the port can stop, delete and start runs. Bind it to loopback (`http = "127.0.0.1:8080"`)
unless you trust the network. The exceptions carry their own credential: signals and
`tasks/create|update` (below).

`POST /api/projects/{name}/signals` requires a per-project bearer token. A signal can create a
tracker task, and a task spends budget, so anyone who can post one can direct your spend
(and, through the task text, steer the agent that works on it; see Prompt Hygiene).

- The token is generated on first use and stored in `~/.config/cloche/signal-tokens/`
  with mode `0600`. Treat it like a password: keep it in your sources' secret stores, not
  in repos, Dockerfiles or `.cloche/overrides/`.
- `cloche signals token` shows it; `cloche signals token --rotate` replaces it
  immediately. Rotate if it leaks, or when someone who had it leaves.
- Comparison is constant-time. An unknown project and a wrong token get the same `401`,
  so project names can't be probed.
- The token travels in a header over plain HTTP unless you terminate TLS in front of the
  dashboard. Don't expose the listener to untrusted networks without that.
- Signal text (`title`, `evidence`) is untrusted input that becomes a task body. The
  default workflow copies it unchanged; apply the Prompt Hygiene advice before feeding it
  to an agent.

## Prompt Hygiene

The content of prompts is the primary vector for injection attacks. Untrusted content
that reaches an agent's prompt can instruct it to take unintended actions.

**Separate trusted and untrusted content.** Prompt templates in `.cloche/prompts/` are
trusted — you write and review them. User requests (task descriptions, issue bodies) are
untrusted — they come from external sources. Cloche's prompt assembly concatenates these,
so the agent sees both. Keep the trusted template's instructions clear and explicit to
reduce the chance of injection overriding them.

**Validate external inputs in script steps.** Use host-side script steps to sanitize or
filter task descriptions before passing them to agent steps. For example,
`.cloche/scripts/prepare-prompt.sh` can strip HTML, limit length, or reject suspicious
patterns before printing to stdout.

## Review Before Merge

Cloche extracts results to git branches, not directly to your main branch. Always review
the agent's changes before merging:

- Check for unexpected file modifications outside the task scope.
- Look for new dependencies, network calls, or credential usage that the task did not
  require.
- Verify that no files were added that could serve as persistence mechanisms (cron jobs,
  git hooks, CI config changes).

This review step is your final safeguard. Automated agents are powerful but not
infallible — treat their output with the same scrutiny you would give any external
contribution.

## Agent mail

Mail is stored by the daemon, and one mailbox collects mail from every project. What a step can read and
send is therefore limited by its workflow, not by the step:

- **Read.** A step may read its project's own mailbox and the mailboxes under `read` in its workflow's
  [`mail` block](workflows.md#mail-blocks). It cannot read, search, list or open a message, or download its attachments, in any other mailbox. A request for
  an attachment of a message in an unreadable mailbox, or of an id that does not exist, gets the same `PermissionDenied`.
- **Send.** A step may send only to the addresses under `send`. The address is written in the workflow, so an
  agent cannot choose a new recipient. Any mailbox may be listed, so review a `mail` block as you would a network allowlist.
- **Task addresses.** The daemon mints a random UUID (v4, from `crypto/rand`) for each task, stores it with the
  task's project directory and id, and uses it as the sender address of everything the task's steps send. It is
  not derived from the task id, run id or anything a step can know in advance, so it cannot be predicted or
  claimed to intercept a task's mail, and no person or step can create, claim, add or remove an address in that
  form. All task addresses resolve to the reserved `agents` mailbox. A step always reads mail delivered to its own address, and list, check and search on
  `agents` are narrowed to that address for a step, whatever its `mail` block lists; the address of another task is refused. A step may send to a task address only by
  replying to a message it received; people see an alias (`@task (6gom)`), and the UUID appears only in `cloche mail show --json`. A step is shown no other task's UUID. A step may show a message by id only when it could check it (its own address, its project mailbox, a mailbox under `read`); a message it may not read and an id that does not exist are refused identically, so ids cannot be probed.
- **Sender.** For a request that carries a run id and its secret, the daemon records the project, task, run and step from the run
  itself, ignoring any sender the client supplies.
- **Step name is a hint.** When a run has several active steps, the `x-cloche-step` header (`CLOCHE_STEP`) says which
  one is sending, and the daemon accepts any active step of that run. Parallel steps of the same run can therefore
  record each other as the sender. They share one run and one `mail` block, so this does not widen what the run may
  send or read; treat the recorded step as informational, not as proof of which step wrote a message.
- **Callers are identified positively.** Every mail request must carry a credential; one with none is refused
  (`Unauthenticated`), never treated as a human. A step proves its run with `CLOCHE_RUN_SECRET`, an HMAC of the run
  id under a daemon key, set in the step's environment (passed to a container without appearing on the process
  list). The daemon accepts a run id only with that run's secret, so a step cannot claim another run's id or omit
  its own. A human proves themselves with a value derived from the same key, which the `cloche` CLI (`mail`, `init`, `validate`, `status`, `mailbox`) reads from
  `~/.config/cloche/mail-key` (mode 0600) when it runs outside a step. The key file is never copied or mounted
  into containers, so a container step cannot present the human proof, and `env -u CLOCHE_RUN_ID cloche mail ...`
  is refused.
- **Remaining limits.** The daemon's address is still reachable from a container, so the credentials are the
  boundary, not the network. A step run on the host (`host { }` workflows) runs as your user and can read the key
  file, so it can act as a human; use container workflows for untrusted code. A step also holds its own run's
  secret and can use it for as long as the daemon accepts it (the secret does not expire when the run ends).
  Anyone who can read `mail-key` can mint any run secret or the human proof; protect it like an SSH key.
- Mail an agent reads is untrusted input: anyone who can send to a mailbox can put text in front of the agent that reads
  it. Do not list a mailbox under `read` for a step with credentials or network access unless you trust everyone who can send to it.

## Summary

| Risk | Mitigation |
|------|-----------|
| Host-side agent has full access | Use container workflows for agent steps; keep host workflows to scripts and dispatch |
| Unrestricted network in container | Set `network_allow` (enforced through the egress sidecar) |
| Sensitive files in container | Rely on copy-based isolation; avoid bind mounts; audit overrides |
| Credentials leaking | Pass via env vars at runtime, not in images or overrides |
| Prompt injection | Sanitize untrusted inputs in script steps; keep prompt templates explicit |
| Signal endpoint abuse | Per-project bearer token (`cloche signals token --rotate`); keep the listener off untrusted networks |
| Malicious agent output | Review branches before merging; check for unexpected changes |
