#!/usr/bin/env bash
# self-review-context.sh — write the orientation file the self-review agent reads first.
#
# Non-fatal by design: always exits 0. If the repo, base branch or diff cannot be
# determined (or the diff stat is empty) no context file is left behind, and the
# self-review prompt falls back to finding the diff itself.
#
# Inputs (env overrides win over the clo KV values, so the script is testable):
#   SELF_REVIEW_REPO_DIR      repo directory (default: git toplevel of cwd, else /workspace/repos/cloche)
#   SELF_REVIEW_BASE_BRANCH   base branch   (default: KV current_base_branch)
#   SELF_REVIEW_CONTEXT_FILE  output path   (default: <KV temp_file_dir>/self-review-context.md)
#   SELF_REVIEW_TEST_CMD      test command  (default: go test ./...)
set -uo pipefail

kv() { clo get "$1" 2>/dev/null || true; }

out="${SELF_REVIEW_CONTEXT_FILE:-}"
if [ -z "$out" ]; then
  dir=$(kv temp_file_dir)
  [ -n "$dir" ] || dir="/workspace/.cloche/runs/${CLOCHE_RUN_ID:-unknown}"
  out="$dir/self-review-context.md"
fi
rm -f "$out"

repo="${SELF_REVIEW_REPO_DIR:-}"
if [ -z "$repo" ]; then
  repo=$(git rev-parse --show-toplevel 2>/dev/null || true)
  [ -n "$repo" ] || repo=/workspace/repos/cloche
fi
base="${SELF_REVIEW_BASE_BRANCH:-$(kv current_base_branch)}"
test_cmd="${SELF_REVIEW_TEST_CMD:-go test ./...}"

skip() { echo "self-review-context: $1; not writing context file" >&2; exit 0; }

[ -n "$base" ] || skip "no base branch"
cd "$repo" 2>/dev/null || skip "cannot cd to $repo"
branch=$(git rev-parse --abbrev-ref HEAD 2>/dev/null) || skip "not a git repo"

# Prefer the freshly fetched remote ref, as vertical-read-layer.sh does.
base_ref=""
for ref in "origin/$base" "$base"; do
  if git rev-parse --verify --quiet "$ref^{commit}" >/dev/null; then base_ref=$ref; break; fi
done
[ -n "$base_ref" ] || skip "base branch $base not found"

stat=$(git diff --stat "$base_ref..HEAD" 2>/dev/null) || skip "git diff failed"
[ -n "$stat" ] || skip "diff stat against $base_ref is empty"

mkdir -p "$(dirname "$out")" || skip "cannot create $(dirname "$out")"
cat > "$out" <<CTX || { rm -f "$out"; skip "cannot write $out"; }
# Self-review context

**Repo directory:** $repo
**Layer branch:** $branch
**Base branch:** $base_ref
**Test command:** $test_cmd

Review the diff with: git diff $base_ref..HEAD

## Diff stat ($base_ref..HEAD)
\`\`\`
$stat
\`\`\`
CTX
exit 0
