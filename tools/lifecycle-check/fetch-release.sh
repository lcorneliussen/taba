#!/usr/bin/env bash
# Download a published taba release for this machine, verify it against the
# release's checksums and print the binary's path:
#
#   tools/lifecycle-check/fetch-release.sh <tag> <empty directory>
#
# Uses gh with the caller's authentication. In GitHub Actions, it also sets
# BINARY for the following steps.
set -euo pipefail
tag="${1:-}" dir="${2:-}"
[[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?$ ]] || { echo "usage: $0 <vX.Y.Z[-rc.N]> <dir>" >&2; exit 2; }
[ -n "$dir" ] || { echo "usage: $0 <vX.Y.Z[-rc.N]> <dir>" >&2; exit 2; }
case "$(uname -s)/$(uname -m)" in
  Linux/x86_64) platform=linux_amd64 ;;
  Linux/aarch64) platform=linux_arm64 ;;
  Darwin/x86_64) platform=darwin_amd64 ;;
  Darwin/arm64) platform=darwin_arm64 ;;
  *) echo "no release build for $(uname -s)/$(uname -m)" >&2; exit 2 ;;
esac
archive="taba_${tag#v}_${platform}.tar.gz"
mkdir -p "$dir"
gh release download "$tag" --repo "${GITHUB_REPOSITORY:-lcorneliussen/taba}" --dir "$dir" --pattern "$archive" --pattern checksums.txt
sum=(shasum -a 256)
command -v sha256sum >/dev/null && sum=(sha256sum)
(cd "$dir" && grep -F "  $archive" checksums.txt | "${sum[@]}" -c - >&2 && tar -xzf "$archive" taba)
binary="$(cd "$dir" && pwd)/taba"
[ -z "${GITHUB_ENV:-}" ] || echo "BINARY=$binary" >> "$GITHUB_ENV"
echo "$binary"
