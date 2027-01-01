#!/usr/bin/env bash
set -euo pipefail
version="$1" mode="$2" out="$3" sha="${4:-}" lease="${5:-}"
fail() { echo "issues.sh: $1" >&2; exit 1; }
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-rc\.[1-9][0-9]*)?$ ]] || fail "unexpected version"
[[ "$mode" = planned || "$mode" = published ]] || fail "unexpected mode"
[[ "$sha" =~ ^([0-9a-f]{40})?$ ]] || fail "unexpected commit"
[[ "$lease" =~ ^([1-9][0-9]{0,18})?$ ]] || fail "unexpected lease"
[[ "${GITHUB_REPOSITORY:-}" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || fail "GITHUB_REPOSITORY is not owner/name"
here="$(cd "$(dirname "$0")" && pwd)"
tag="v$version"
mkdir -p "$out"
out="$(cd "$out" && pwd)"
go build -C "$here/../.." -o "$out/forge-triage" ./tools/forge-triage
checkout="$(git rev-parse --show-toplevel)"
commit="$(git rev-parse -q --verify "refs/tags/$tag^{commit}" || true)"
if [ -n "$commit" ] && [ -n "$sha" ] && [ "$commit" != "$sha" ]; then fail "$tag is at $commit, not $sha"; fi
if [ "$mode" = published ]; then
  [ -n "$commit" ] || fail "this checkout has no tag $tag; publish the release first"
  remote="$(gh api "repos/$GITHUB_REPOSITORY/git/ref/tags/$tag" --jq .object.sha)" || fail "$tag cannot be read from the repository"
  [ "$remote" = "$(git rev-parse "refs/tags/$tag")" ] || fail "$tag is $remote in the repository, not what this checkout has"
  release="$(gh api "repos/$GITHUB_REPOSITORY/releases/tags/$tag" --jq '.tag_name + " " + (.draft | tostring)')" || fail "$tag has no published release"
  [ "$release" = "$tag false" ] || fail "$tag has no published release"
elif [ -z "$commit" ]; then
  [ -n "$sha" ] || fail "a planned release needs its commit"
  git clone --quiet --shared "$checkout" "$out/checkout"
  checkout="$out/checkout"
  git -C "$checkout" update-ref "refs/tags/$tag" "$sha" 0000000000000000000000000000000000000000
fi
"$out/forge-triage" snapshot -git "$checkout" -repo "$GITHUB_REPOSITORY" -o "$out/snapshot.json"
update=("$out/forge-triage" release-update -git "$checkout" -snapshot "$out/snapshot.json")
if [ -n "$lease" ]; then update+=(-lease "$lease"); fi
"${update[@]}" -json "$tag" > "$out/plan.json"
"${update[@]}" -expect "$(jq -r .digest "$out/plan.json")" "$tag" > "$out/report.md"
if ! "$out/forge-triage" pr-sync -git "$checkout" -snapshot "$out/snapshot.json" -scope "$tag" > "$out/pulls.md"; then
  printf '\n**The pull request report of %s failed**; the job log says why. The issue plan is not affected.\n' "$tag" >> "$out/pulls.md"
fi
echo '{}' > "$out/claim.json"
views="$(jq -r '.views_issue // empty' "$out/plan.json")"
if [[ "$views" =~ ^[1-9][0-9]*$ ]]; then
  python3 -I "$here/../ci/work_claim.py" "$GITHUB_REPOSITORY" "$views" status > "$out/claim.json" || cat "$out/claim.json" >&2
fi
