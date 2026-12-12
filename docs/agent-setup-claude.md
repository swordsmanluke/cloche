# How to Set Up Claude Code

This guide covers configuring Cloche containers to use
[Claude Code](https://docs.anthropic.com/en/docs/claude-code) as the coding agent.

## Prerequisites

- A working Cloche installation ([Installation guide](INSTALL.md))
- Claude Code installed on the host (`npm install -g @anthropic-ai/claude-code`)
- A long-lived Claude Code OAuth token (`claude setup-token`, run on the host)

## How Authentication Works

Cloche does **not** copy anything from the host's `~/.claude` into containers. Claude
Code authenticates with `CLAUDE_CODE_OAUTH_TOKEN`, which your image carries like any
other credential (an SSH key, a `gh` token). Containers therefore never share, rotate
or invalidate your host login, and no host `settings.json` (hooks, model, permissions,
plugins) reaches an agent: inside a workflow an agent is driven by its step prompt alone
(plus `--model` and any flags in `agent_args`).

1. On the host, run `claude setup-token` and copy the token it prints (it is shown once).
   Each project gets its own token this way: generate a new one rather than copying a
   `claude.env` from another project, so that rotating one does not break the other.
2. Create `.cloche/credentials/claude.env` holding that token on one line, readable
   only by you:

   ```bash
   mkdir -p .cloche/credentials
   ( umask 077; printf 'CLAUDE_CODE_OAUTH_TOKEN=%s\n' 'sk-ant-oat01-...' > .cloche/credentials/claude.env )
   ```

   The file is a live credential. Keep it out of git (add `.cloche/credentials/` to
   `.gitignore` if it is not there already) and never paste it into a prompt or a log.

3. Bake it into the image. The image must export the variable to `claude` even though
   agent steps run through `docker exec` (no login shell, no profile files), so install
   a small `claude` shim ahead of the real binary, and a minimal `~/.claude.json` so
   interactive consoles skip the first-run theme and trust prompts:

   ```dockerfile
   COPY .cloche/credentials/claude.env /home/agent/.claude.env
   RUN chown agent:agent /home/agent/.claude.env && chmod 600 /home/agent/.claude.env \
    && real=$(readlink -f "$(command -v claude)") \
    && printf '#!/bin/sh\nset -a\n. /home/agent/.claude.env\nset +a\nexec %s "$@"\n' "$real" > /usr/local/bin/claude \
    && chmod 755 /usr/local/bin/claude \
    && printf '{"hasCompletedOnboarding":true,"theme":"dark","projects":{"/workspace":{"hasTrustDialogAccepted":true}}}\n' > /home/agent/.claude.json \
    && chown agent:agent /home/agent/.claude.json
   ```

   Place it after the `npm install -g @anthropic-ai/claude-code` line. Nothing does
   this step for you: the `.cloche/setup-credentials.sh` helper in Cloche's own
   repository sets up only the git identity, SSH key and `gh` token, and ignores
   `claude.env`. If your Dockerfile already copies `.cloche/credentials/` to a staging
   directory for such a helper, read `claude.env` from there instead of adding a second
   `COPY`, and delete the staging directory in the same `RUN`.

Rotate the token by editing `claude.env` and rebuilding the image. `cloche doctor`
checks that the file exists, holds a token and is not readable by others.

Upgrading from session reuse: containers no longer receive `~/.claude/.credentials.json`,
`settings.json`, `settings.local.json` or `~/.claude.json`. Add `claude.env` and rebuild
before upgrading, or Claude steps fail to authenticate.

## Dockerfile

Your `.cloche/Dockerfile` must install Claude Code via npm:

```dockerfile
FROM cloche-base:latest
USER root

# Install Node.js (required for Claude Code)
RUN apt-get update \
    && apt-get install -y --no-install-recommends nodejs npm \
    && rm -rf /var/lib/apt/lists/*

# Install Claude Code
RUN npm install -g @anthropic-ai/claude-code

# Add your project's build dependencies here
# RUN apt-get install -y ...

USER agent
```

## Plugins for One Project

Host plugins never reach autonomous containers (see above), so a project that wants a
plugin in its containers installs it in its own image and enables it with a merge
override. For example, to give one project's containers the `ponytail` plugin:

```dockerfile
# .cloche/Dockerfile, after Claude Code is installed
USER agent
RUN claude plugin marketplace add DietrichGebert/ponytail \
 && claude plugin install ponytail@ponytail
```

```json
// .cloche/overrides/.claude/settings.merge.json
{ "enabledPlugins": { "ponytail@ponytail": true } }
```

The install puts the plugin's files in the image. Enabling it has to happen at project
scope: cloche replaces the image's `~/.claude/settings.json` at container start and
removes `enabledPlugins` from it. Because the override is a `.merge.json` file, its keys
are merged into the project's own `.claude/settings.json` rather than replacing it, so
the project's permissions and hooks still apply in the container. The merged file is
left out of the run's result branch.

Notes:

- The plugin version is fixed when the image is built. Rebuild to pick up updates.
- Plugin options (`userConfig`) are read from user settings only, not project settings.
  Set any you need at install time with `claude plugin install … --config KEY=VALUE`.
- `marketplace add` with a GitHub `owner/repo` clones over SSH when the build has SSH
  access. Use the HTTPS URL if it doesn't.

## Workflow Configuration

Claude is the default agent, so no explicit configuration is needed. These are
equivalent:

```
// Implicit — claude is the default
step implement {
  prompt = file(".cloche/prompts/implement.md")
  results = [success, fail]
}

// Explicit
step implement {
  prompt = file(".cloche/prompts/implement.md")
  agent_command = "claude"
  results = [success, fail]
}
```

Default arguments are passed to Claude Code automatically. Some are overridable via
`agent_args`; others are required and always injected. See
[Built-in Agents](built-in-agents.md) for the full argument reference.

## Using an API Key Instead

If you prefer an API key to an OAuth token, set `ANTHROPIC_API_KEY` in the daemon's
environment. Cloche passes it into containers automatically:

```bash
export ANTHROPIC_API_KEY="sk-ant-..."
cloched &
```

## Verifying the Setup

Run a quick test workflow:

```bash
cloche run develop --prompt "Print hello world"
```

Check logs to confirm Claude Code is executing:

```bash
cloche logs <run-id>
```

## Troubleshooting

**Claude Code not found in container**: Make sure your Dockerfile installs
`@anthropic-ai/claude-code` via npm and that Node.js is available.

**Authentication errors**: Check that `.cloche/credentials/claude.env` holds a current
token (`cloche doctor`), that the image was rebuilt after you changed it, and that
`claude auth status` inside a container reports `authMethod: oauth_token`.

**Permission errors on `~/.claude`**: Cloche runs `chown -R agent:agent` on
`/home/agent/.claude` at container startup. If you see permission errors, check that your
Dockerfile does not override the entrypoint.
