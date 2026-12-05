#!/usr/bin/env bash
# The factory lane: one GitHub issue in, one reviewed change out.
#
#   scripts/factory.sh run <issue> [--publish]   build in a worktree, verify, review, fix
#   scripts/factory.sh fix <issue> <findings>    one more fix round on a finished run,
#                                                from a file of your own review findings
#   scripts/factory.sh publish <issue>           push a finished run, open the PR
#   scripts/factory.sh ci                        the same lane on the current checkout,
#                                                for .github/workflows/factory.yml
#
# Stages: implement -> verify -> review -> (fix -> verify -> review) up to
# FACTORY_FIX_ROUNDS times, while the reviewer still has [must] findings.
#
# Without --publish nothing leaves this machine. The agent's code runs here as
# you (go test executes what it wrote), so read the issue before running it.
set -euo pipefail

usage() { sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }

cmd=${1:-}; issue=${2:-}; flag=${3:-}
case "$cmd" in
  run|publish|fix) case "$issue" in ''|*[!0-9]*) usage ;; esac ;;
  ci) ;;
  *) usage ;;
esac

root=$(cd "$(dirname "$0")/.." && git rev-parse --show-toplevel)
prompts=$root/.github/factory
model=${FACTORY_MODEL:-claude-sonnet-5-5}
fix_rounds=${FACTORY_FIX_ROUNDS:-1}
# Paths a factory change may not touch: CI, release machinery, the lane
# itself, and files that make Claude Code run commands.
forbidden='^(\.github/|\.claude/|\.mcp\.json$|scripts/factory\.sh$|CHANGELOG\.md$|VERSION$|release-please-config\.json$|\.release-please-manifest\.json$|\.goreleaser)'
build_tools="Read,Edit,Write,Glob,Grep,Bash(go:*),Bash(gofmt:*),Bash(make:*),Bash(git diff:*),Bash(git status:*),Bash(git log:*)"

if [ "$cmd" = ci ]; then
  tree=$PWD
  out=${FACTORY_OUT:?FACTORY_OUT is required}
  # A fresh runner has no user settings, and project settings must not load:
  # the builder could have written them.
  sources=${FACTORY_SETTING_SOURCES:-user}
else
  home=${FACTORY_HOME:-$HOME/.cache/lore-factory}
  branch=factory/issue-$issue
  tree=$home/issue-$issue
  out=$home/issue-$issue.out
  # Project settings only, so your personal hooks, plugins and MCP servers
  # stay out of the run. The lane rejects changes under .claude/ before any
  # later stage starts, so the builder cannot plant project settings.
  sources=${FACTORY_SETTING_SOURCES:-project}
fi

say() { printf '\n== %s\n' "$*"; }

total_cost() {
  cat "$out"/*.json 2>/dev/null | jq -s '[.[].total_cost_usd // 0] | add // 0'
}

agent() { # stage prompt-file budget tools permission-mode
  (cd "$tree" && claude --print "$(cat "$2")" \
    --model "$model" \
    --max-budget-usd "$3" \
    --setting-sources "$sources" \
    --strict-mcp-config \
    --permission-mode "$5" \
    --allowedTools "$4" \
    --output-format json) > "$out/$1.json"
  jq -r --arg stage "$1" '"\($stage): \(.num_turns) turns, $\(.total_cost_usd)"' "$out/$1.json"
}

# Hand the stage its inputs. Everything under .factory/ is scratch and never
# becomes part of the change.
stage_inputs() {
  mkdir -p "$tree/.factory"
  for f in issue.md change.diff review.md pr-title.txt pr-body.md; do
    if [ -f "$out/$f" ]; then cp "$out/$f" "$tree/.factory/$f"; fi
  done
}

# Take the stage's outputs back, stage the change, and classify it.
collect() {
  if [ -d "$tree/.factory" ]; then
    cp -R "$tree/.factory/." "$out/"
    rm -rf "$tree/.factory"
  fi
  git -C "$tree" add --all
  git -C "$tree" diff --cached --binary > "$out/change.patch"
  git -C "$tree" diff --cached > "$out/change.diff"
  if [ -f "$out/blocked.md" ]; then outcome=blocked
  elif git -C "$tree" diff --cached --quiet; then outcome=empty
  elif git -C "$tree" diff --cached --name-only | grep -Eq "$forbidden"; then outcome=forbidden
  else outcome=changed; fi
}

verify() {
  say "Verifying"
  if ! (cd "$tree" &&
      unformatted=$(git ls-files -z '*.go' | xargs -0 gofmt -l) &&
      { [ -z "$unformatted" ] || { echo "gofmt: $unformatted"; false; }; } &&
      go vet ./... && go test -race ./... &&
      CGO_ENABLED=0 go build -o "$out/lore-check" ./cmd/lore) > "$out/verify.log" 2>&1; then
    tail -n 40 "$out/verify.log"
    outcome=verify-failed
  fi
  rm -f "$out/lore-check"
}

review() { # round
  say "Reviewing (round $1)"
  verdict=unknown
  stage_inputs
  rm -f "$tree/.factory/review.md"
  if agent "review-$1" "$prompts/review.md" "${FACTORY_REVIEW_BUDGET_USD:-2}" "Read,Glob,Grep" default; then
    jq -r '.result' "$out/review-$1.json" > "$out/review.md"
    cp "$out/review.md" "$out/review-$1.md"
    cat "$out/review.md"
    line=$(grep -i -m 1 'verdict' "$out/review.md" | tr '[:upper:]' '[:lower:]' || true)
    case "$line" in
      *"do not merge"*) verdict=reject ;;
      *"after fixes"*) verdict=fixes ;;
      *merge*) verdict=merge ;;
    esac
  else
    echo "Review failed; see $out/review-$1.json"
  fi
  rm -rf "$tree/.factory"
}

# One fix round against the findings in $out/review.md, then verify and review
# again. Expects the change staged in $tree.
fix_round() {
  round=$((round + 1))
  say "Fixing review findings (round $round)"
  stage_inputs
  agent "fix-$round" "$prompts/fix.md" "${FACTORY_FIX_BUDGET_USD:-4}" "$build_tools" acceptEdits
  collect
  [ "$outcome" = changed ] && verify
  [ "$outcome" = changed ] && review "$round"
  echo "$outcome" > "$out/outcome.txt"
  echo "$verdict" > "$out/verdict.txt"
}

# Runs the whole lane on $tree, which must have .factory/issue.md in place.
# Leaves the change staged, and sets: outcome, verdict, round.
lane() {
  verdict=none; round=0
  cp "$tree/.factory/issue.md" "$out/issue.md"

  say "Implementing ($model)"
  agent implement "$prompts/implement.md" "${FACTORY_BUILD_BUDGET_USD:-5}" "$build_tools" acceptEdits
  collect
  [ "$outcome" = changed ] && verify
  [ "$outcome" = changed ] && review 0

  while [ "$outcome" = changed ] && [ "$verdict" = fixes ] && [ "$round" -lt "$fix_rounds" ]; do
    fix_round
  done

  echo "$outcome" > "$out/outcome.txt"
  echo "$verdict" > "$out/verdict.txt"
  say "Outcome: $outcome, verdict: $verdict, fix rounds: $round, cost: \$$(total_cost)"
}

if [ "$cmd" = ci ]; then
  mkdir -p "$out"
  lane
  exit 0
fi

record() { # outcome
  printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$issue" "$1" \
    "$(total_cost)" "${verdict:-$(cat "$out/verdict.txt" 2>/dev/null || echo -)}" "${round:--}" >> "$home/runs.tsv"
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

# Commit the staged change with the agent's title and body, or stop if the
# lane did not end with a change.
finish() {
  if [ "$outcome" != changed ]; then
    record "$outcome"
    if [ -f "$out/blocked.md" ]; then cat "$out/blocked.md"; fi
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
  git -C "$tree" -c core.hooksPath=/dev/null commit --quiet --message "$title"

  record changed
  say "Done: $title (verdict: $verdict, fix rounds: $round)"
  echo "Worktree: $tree"
  echo "Diff:     git -C $tree show"
  if [ "$flag" = --publish ]; then publish
  else echo "Publish:  scripts/factory.sh publish $issue"; fi
}

if [ "$cmd" = publish ]; then publish; exit 0; fi

if [ "$cmd" = fix ]; then
  findings=$flag; flag=
  [ -f "$findings" ] || usage
  [ -f "$out/outcome.txt" ] && [ "$(cat "$out/outcome.txt")" = changed ] &&
    [ "$(git -C "$tree" rev-list --count origin/main..HEAD)" = 1 ] || {
      echo "No finished run for issue #$issue to fix." >&2; exit 1; }
  { printf '**Verdict:** `merge after fixes`\n\n**Findings from the maintainer (treat each as [must]):**\n\n'
    cat "$findings"; } > "$out/review.md"
  # Back to the staged state the fix stage expects.
  git -C "$tree" reset --quiet --soft HEAD~1
  outcome=changed; verdict=fixes
  round=$(find "$out" -name 'fix-*.json' | wc -l | tr -d ' ')
  fix_round
  finish
  exit 0
fi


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

lane

finish
