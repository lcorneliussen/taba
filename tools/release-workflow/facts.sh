#!/usr/bin/env bash
set -euo pipefail
version="$1" sha="$2" out="$3"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?$ ]] || { echo "facts.sh: unexpected version" >&2; exit 1; }
[[ "$sha" =~ ^[0-9a-f]{40}$ ]] || { echo "facts.sh: unexpected commit" >&2; exit 1; }
[[ "${GITHUB_REPOSITORY:-}" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || { echo "facts.sh: GITHUB_REPOSITORY is not owner/name" >&2; exit 1; }
mkdir -p "$out"
git for-each-ref 'refs/tags/v*' \
  --format='%(refname:strip=2) %(if)%(*objectname)%(then)%(*objectname)%(else)%(objectname)%(end)' > "$out/tags"
gh api "repos/$GITHUB_REPOSITORY/actions/workflows/ci.yml/runs?head_sha=$sha&event=push&branch=main&per_page=100" > "$out/runs.json"
gh pr list --repo "$GITHUB_REPOSITORY" --head "release/$version" --state all --limit 100 \
  --json number,state,url,headRefName,headRefOid,baseRefName,isCrossRepository,author,mergedBy,mergeCommit,reviews > "$out/pulls.json"
gh api --paginate "repos/$GITHUB_REPOSITORY/releases?per_page=100" \
  --jq '.[] | .tag_name + " " + (if .draft then "draft" else "published" end)' > "$out/releases"
number="$(jq -r --arg branch "release/$version" --arg sha "$sha" \
  '[.[] | select(.state == "MERGED" and .mergeCommit.oid == $sha and .headRefName == $branch and .baseRefName == "main" and (.isCrossRepository | not))] | if length == 1 then .[0].number else "" end' "$out/pulls.json")"
echo '[]' > "$out/comments.json"
echo '{}' > "$out/threads.json"
if [[ "$number" =~ ^[1-9][0-9]*$ ]]; then
  gh api --paginate "repos/$GITHUB_REPOSITORY/issues/$number/comments?per_page=100" | jq -s \
    '[(add // [])[] | {url: .html_url, body, createdAt: .created_at, authorAssociation: .author_association, author: {login: .user.login, type: .user.type}}]' \
    > "$out/comments.json"
  gh api graphql -F "owner=${GITHUB_REPOSITORY%/*}" -F "name=${GITHUB_REPOSITORY#*/}" -F "number=$number" \
    -F "query=@$(dirname "$0")/threads.graphql" \
    > "$out/threads.json"
fi
