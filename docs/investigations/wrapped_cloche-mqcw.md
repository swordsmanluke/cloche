# Can task ids carry the repo name instead of the wrapper directory name? (wrapped_cloche-mqcw)

## Question
Can one beads instance issue ids with a per-repo prefix (e.g. `cloche-…`) through existing bd
configuration or flags, and what in `.cloche/scripts` would have to pass it? Spawn one dev task only
if trivial. No mapper or custom id layer.

## What I looked at
- `/workspace/.cloche/runs/mmxi-main/task.md`. `rulings.md` does not exist, so there were no rulings.
- `grep -rn "bd create|bd init"` over `/workspace/.cloche` and `repos/cloche`.
- Task creation sites:
  - `/workspace/.cloche/scripts/spawn-tasks.sh:54` runs `bd create --silent --title … --labels … --deps …`.
  - `/workspace/.cloche/modules/dream/scripts/build.sh:94` runs `bd create … --json`.
  - `repos/cloche/.cloche/modules/beads-tasks/scripts/create.sh` runs `bd create --title … --silent`.
  - `repos/cloche/cmd/cloche/init.go:861-905` runs `bd init -q` and creates the starter tasks.
  - Agent prompts `vertical-plan.md` and `vertical-implement.md` run `bd create --parent … --deps …`.
- `/workspace/.cloche/scripts/lib/agent-creds.sh:28-33` sets `BEADS_DIR` to the wrapper's `.beads`.
- Code that depends on the prefix: `grep -rn wrapped_ repos/cloche/internal`.

## Findings
1. **Where the prefix comes from.** bd takes it from the database's configured prefix. That prefix is
   set once by `bd init` and defaults to the name of the directory where init ran. `wrapped_cloche`
   is the wrapper directory, and `BEADS_DIR` points at the wrapper's single `.beads`.
2. **One prefix per instance.** No call site passes a prefix. Every creation path goes through plain
   `bd create`, so every task gets the instance prefix. Nothing in `.cloche/scripts` knows which repo
   a task belongs to. `spawn-tasks.sh` runs from the wrapper and has no repo concept.
3. **The code doesn't depend on the prefix.** The only `wrapped_` hits in Go code are comments and
   one TODO. Ids look opaque to the daemon and the dashboard.
4. **Changing the prefix of the existing instance** (`bd config set issue_prefix cloche`, as I recall
   it) would only affect new ids. Old `wrapped_cloche-*` ids would remain. They are referenced in
   `docs/investigations/`, in intent requirements, and in run and branch names. Dependencies and
   history would then mix two prefixes.
5. **Per-repo prefixes inside one instance.** From memory, bd has per-create options (`--id`, and
   `--prefix`/`--rig` routing to a separate database). I could not verify either. `bd` is not
   installed in this sandbox, and the wrapper's `.beads` is not mounted here (`find / -name .beads`
   found nothing). `--id` would mean the workflows compute ids themselves, which is the custom id
   layer the owner ruled out. Routing to a separate database per repo means several beads instances,
   so `BEADS_DIR`, `ready-tasks.sh`, claim, close and spawn would all need to know which instance to
   use. That is a mapper in all but name.

## Recommendation
**Not trivial. Spawn nothing.** The only trivial change is a global rename of the one instance's
prefix. That gives the whole wrapper one prefix (`cloche-` for a wrapper holding one repo today). It
doesn't give per-repo prefixes, and it leaves old ids on the old prefix. Genuine per-repo prefixes
need multiple beads instances or workflow-computed ids. Both are more than a configuration or flag
change, and both are the kind of layer the owner doesn't want.

Trade-off: keeping `wrapped_cloche-` costs nothing and is stable. The task title or labels already
say which repo a task concerns, if that is needed.

## Could not determine
- Whether the installed bd version has `issue_prefix` config, `--prefix`, `--rig` or `--id` on
  `bd create`, and what each does. Someone with `bd` on the host should run `bd create --help` and
  `bd config --help` to confirm.
- Whether a rename keeps old ids resolvable.
- Whether the owner would accept a one-time global rename (a human decision). If so, a small `dev`
  or `investigate` task could cover it. I did not spawn one, since the task asks for per-repo ids.
