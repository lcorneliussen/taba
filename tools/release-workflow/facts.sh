#!/usr/bin/env bash
set -euo pipefail
version="$1" sha="$2" out="$3" mode="${4:-publish}"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?$ ]] || { echo "facts.sh: unexpected version" >&2; exit 1; }
[[ "$sha" =~ ^[0-9a-f]{40}$ ]] || { echo "facts.sh: unexpected commit" >&2; exit 1; }
[[ "$mode" = publish || "$mode" = merge ]] || { echo "facts.sh: unexpected mode" >&2; exit 1; }
[[ "${GITHUB_REPOSITORY:-}" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || { echo "facts.sh: GITHUB_REPOSITORY is not owner/name" >&2; exit 1; }
mkdir -p "$out"
git for-each-ref 'refs/tags/v*' \
  --format='%(refname:strip=2) %(if)%(*objectname)%(then)%(*objectname)%(else)%(objectname)%(end)' > "$out/tags"
gh pr list --repo "$GITHUB_REPOSITORY" --head "release/$version" --state all --limit 100 \
  --json number,state,url,headRefName,headRefOid,baseRefName,isCrossRepository,isDraft,updatedAt,mergeable,author,mergedBy,mergeCommit,reviews > "$out/pulls.json"
gh api --paginate "repos/$GITHUB_REPOSITORY/releases?per_page=100" \
  --jq '.[] | .tag_name + " " + (if .draft then "draft" else "published" end)' > "$out/releases"
if [ "$mode" = merge ]; then
  gh api "repos/$GITHUB_REPOSITORY/actions/workflows/ci.yml/runs?head_sha=$sha&event=pull_request&per_page=100" > "$out/runs.json"
  gh api --paginate "repos/$GITHUB_REPOSITORY/commits/$sha/check-runs?per_page=100" |
    jq -s '{total_count: (.[0].total_count // 0), check_runs: [.[].check_runs[]]}' > "$out/checks.json"
  gh api "repos/$GITHUB_REPOSITORY/commits/$sha/status?per_page=100" > "$out/statuses.json"
  state=OPEN
else
  gh api "repos/$GITHUB_REPOSITORY/actions/workflows/ci.yml/runs?head_sha=$sha&event=push&branch=main&per_page=100" > "$out/runs.json"
  state=MERGED
fi
number="$(jq -r --arg branch "release/$version" --arg sha "$sha" --arg state "$state" \
  '[.[] | select(.state == $state and (if $state == "OPEN" then .headRefOid else .mergeCommit.oid end) == $sha and
    .headRefName == $branch and .baseRefName == "main" and (.isCrossRepository | not))] | if length == 1 then .[0].number else "" end' "$out/pulls.json")"
echo '[]' > "$out/comments.json"
echo '{}' > "$out/threads.json"
echo '{}' > "$out/claim.json"
if [[ "$number" =~ ^[1-9][0-9]*$ ]]; then
  gh api --paginate "repos/$GITHUB_REPOSITORY/issues/$number/comments?per_page=100" | jq -s \
    '[(add // [])[] | {url: .html_url, body, createdAt: .created_at, authorAssociation: .author_association, author: {login: .user.login, type: .user.type}}]' \
    > "$out/comments.json"
  gh api graphql -F "owner=${GITHUB_REPOSITORY%/*}" -F "name=${GITHUB_REPOSITORY#*/}" -F "number=$number" \
    -F "query=@$(dirname "$0")/threads.graphql" \
    > "$out/threads.json"
  if [ "$mode" = merge ]; then
    if ! python3 -I "$(dirname "$0")/../ci/work_claim.py" "$GITHUB_REPOSITORY" "$number" status > "$out/claim.json"; then
      echo "facts.sh: the work claim of pull request #$number cannot be read:" >&2
      cat "$out/claim.json" >&2
      exit 1
    fi
  fi
fi
echo '{"jobs":[]}' > "$out/merge-jobs.json"
echo '[]' > "$out/merge-runs.json"
if [ "$mode" = publish ]; then
  run="$(git log -1 --format=%B "$sha" 2>/dev/null | sed -n 's/^Release-merge-run: \([1-9][0-9]*\)$/\1/p' | head -n 1 || true)"
  if [[ "$run" =~ ^[1-9][0-9]*$ ]]; then
    gh api --paginate "repos/$GITHUB_REPOSITORY/actions/runs/$run/jobs?filter=all&per_page=100" |
      jq -s '{jobs: [.[].jobs[]]}' > "$out/merge-jobs.json"
    for attempt in $(jq -r '[.jobs[] | select(.name == "merge" and .conclusion == "success") | .run_attempt] | unique | .[]' "$out/merge-jobs.json"); do
      [[ "$attempt" =~ ^[1-9][0-9]*$ ]] || { echo "facts.sh: unexpected run attempt" >&2; exit 1; }
      gh api "repos/$GITHUB_REPOSITORY/actions/runs/$run/attempts/$attempt"
    done | jq -s . > "$out/merge-runs.json"
  fi
fi
