#!/usr/bin/env bash
# Local runner for the factory lane: one GitHub issue in, one reviewed commit
# out, in its own worktree. Same prompts and checks as .github/workflows/factory.yml.
#
#   scripts/factory.sh run <issue> [--publish]   build, verify, review
#   scripts/factory.sh publish <issue>           push a finished run, open the PR
#
# Without --publish nothing leaves this machine. The agent's code runs here as
# you (go test executes what it wrote), so read the issue before running it.
set -euo pipefail

usage() { sed -n '2,10p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }

cmd=${1:-}; issue=${2:-}; flag=${3:-}
case "$cmd" in run|publish) ;; *) usage ;; esac
case "$issue" in ''|*[!0-9]*) usage ;; esac

root=$(cd "$(dirname "$0")/.." && git rev-parse --show-toplevel)
home=${FACTORY_HOME:-$HOME/.cache/lore-factory}
model=${FACTORY_MODEL:-claude-sonnet-5-5}
branch=factory/issue-$issue
tree=$home/issue-$issue
out=$home/issue-$issue.out
forbidden='^(\.github/|\.claude/|\.mcp\.json$|CHANGELOG\.md$|VERSION$|release-please-config\.json$|\.release-please-manifest\.json$|\.goreleaser)'

say() { printf '\n== %s\n' "$*"; }

record() { # outcome
  local cost=0
  [ -f "$out/implement.json" ] && cost=$(jq -r '.total_cost_usd // 0' "$out/implement.json")
  printf '%s\t%s\t%s\t%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$issue" "$1" "$cost" >> "$home/runs.tsv"
}

agent() { # prompt-file budget tools permission-mode result-file
  # Project settings only: your personal hooks, plugins and MCP servers stay
  # out of the run, so it behaves the same here as in CI.
  (cd "$tree" && claude --print "$(cat "$1")" \
    --model "$model" \
    --max-budget-usd "$2" \
    --setting-sources project \
    --strict-mcp-config \
    --permission-mode "$4" \
    --allowedTools "$3" \
    --output-format json) > "$5"
}

publish() {
  [ -f "$out/outcome.txt" ] && [ "$(cat "$out/outcome.txt")" = changed ] || {
    echo "No finished run for issue #$issue to publish." >&2; exit 1; }
  local repo url
  repo=$(cd "$root" && gh repo view --json nameWithOwner --jq .nameWithOwner)
  say "Pushing $branch"
  git -C "$tree" push --force origin "HEAD:refs/heads/$branch"
  url=$(gh pr list --repo "$repo" --head "$branch" --state open --json url --jq '.[0].url // empty')
  if [ -z "$url" ]; then
    url=$(gh pr create --repo "$repo" --base main --head "$branch" \
      --title "$(cat "$out/title.txt")" --body-file "$out/body.md")
  fi
  if [ -s "$out/review.md" ]; then
    { echo "### Factory review"; echo; cat "$out/review.md"; } > "$out/review-comment.md"
    gh pr comment "$url" --body-file "$out/review-comment.md" > /dev/null
  fi
  record published
  say "Pull request: $url"
}

if [ "$cmd" = publish ]; then publish; exit 0; fi

mkdir -p "$home"
say "Preparing worktree for issue #$issue"
git -C "$root" fetch --quiet origin main
if [ -d "$tree" ]; then git -C "$root" worktree remove --force "$tree"; fi
rm -rf "$out"; mkdir -p "$out"
git -C "$root" worktree add --quiet -B "$branch" "$tree" origin/main
mkdir -p "$tree/.factory"
(cd "$root" && gh issue view "$issue" --json number,title,body \
  --template '# Issue #{{.number}}: {{.title}}{{"\n\n"}}{{.body}}{{"\n"}}') > "$tree/.factory/issue.md"
cat "$tree/.factory/issue.md"

say "Implementing ($model)"
agent "$root/.github/factory/implement.md" "${FACTORY_BUILD_BUDGET_USD:-5}" \
  "Read,Edit,Write,Glob,Grep,Bash(go:*),Bash(gofmt:*),Bash(make:*),Bash(git diff:*),Bash(git status:*),Bash(git log:*)" \
  acceptEdits "$out/implement.json"
jq -r '"\(.num_turns) turns, $\(.total_cost_usd)"' "$out/implement.json"

cp -R "$tree/.factory/." "$out/"; rm -rf "$tree/.factory"
git -C "$tree" add --all
if [ -f "$out/blocked.md" ]; then outcome=blocked
elif git -C "$tree" diff --cached --quiet; then outcome=empty
elif git -C "$tree" diff --cached --name-only | grep -Eq "$forbidden"; then outcome=forbidden
else outcome=changed; fi

if [ "$outcome" = changed ]; then
  say "Verifying"
  if ! (cd "$tree" &&
      unformatted=$(git ls-files -z '*.go' | xargs -0 gofmt -l) &&
      { [ -z "$unformatted" ] || { echo "gofmt: $unformatted"; false; }; } &&
      go vet ./... && go test -race ./... &&
      CGO_ENABLED=0 go build -o "$out/lore-check" ./cmd/lore) 2>&1 | tee "$out/verify.log"; then
    outcome=verify-failed
  fi
fi
echo "$outcome" > "$out/outcome.txt"

if [ "$outcome" != changed ]; then
  record "$outcome"
  say "Outcome: $outcome"
  [ -f "$out/blocked.md" ] && cat "$out/blocked.md"
  echo "Worktree: $tree"
  exit 1
fi

title=$(head -n 1 "$out/pr-title.txt" 2>/dev/null | cut -c 1-72 || true)
if ! printf '%s' "$title" | grep -Eq '^(fix|feat|test|docs|refactor|chore)(\([a-z0-9-]+\))?: .+'; then
  title="chore: resolve issue #$issue"
fi
printf '%s\n' "$title" > "$out/title.txt"
{ cat "$out/pr-body.md" 2>/dev/null || echo "The agent wrote no description."
  printf '\n\nCloses #%s\n\nWritten by the factory lane, run locally.\n' "$issue"; } > "$out/body.md"

git -C "$tree" add --all
git -C "$tree" diff --cached > "$out/change.diff"
git -C "$tree" -c core.hooksPath=/dev/null commit --quiet --message "$title"

say "Reviewing"
mkdir -p "$tree/.factory"
cp "$out/issue.md" "$out/change.diff" "$tree/.factory/"
if agent "$root/.github/factory/review.md" "${FACTORY_REVIEW_BUDGET_USD:-2}" \
    "Read,Glob,Grep" default "$out/review.json"; then
  jq -r '.result' "$out/review.json" > "$out/review.md"
  cat "$out/review.md"
else
  echo "Review failed; see $out/review.json"
fi
rm -rf "$tree/.factory"

record changed
say "Done: $title"
echo "Worktree: $tree"
echo "Diff:     git -C $tree show"
if [ "$flag" = --publish ]; then publish
else echo "Publish:  scripts/factory.sh publish $issue"; fi
