#!/usr/bin/env bash
# Checks a downloaded release directory right before it is published
# (docs/RELEASING.md): the files are byte for byte the ones the verify job
# verified, every archive matches checksums.txt, and checksums.txt lists
# exactly the six archives of the version. On success it prints the files to
# upload, one per line: the archives, checksums.txt, checksums.txt.minisig.
#
#   release/publish-check.sh <dir> <version> <checksums sha256> <signature sha256>
#
# The release workflow's publish job runs it before `gh release create`, and
# the dry run's publish-check job runs it the same way, without publishing.
# It needs only bash and coreutils (GitHub's ubuntu runners).
set -euo pipefail

if [[ $# -ne 4 ]]; then
  echo "usage: $0 <dir> <version> <checksums sha256> <signature sha256>" >&2
  exit 2
fi
dir=$1 version=${2#v} checksums_sha=$3 signature_sha=$4
fail() { echo "publish-check: $*" >&2; exit 1; }
sha() { sha256sum "$1" | cut -d' ' -f1; }

[[ -n "$version" ]] || fail "empty version"
[[ "$checksums_sha" =~ ^[0-9a-f]{64}$ ]] || fail "bad checksums.txt hash from verify: '$checksums_sha'"
[[ "$signature_sha" =~ ^[0-9a-f]{64}$ ]] || fail "bad signature hash from verify: '$signature_sha'"
cd "$dir"

# The two signed files are the ones the verify job verified.
[[ "$(sha checksums.txt)" == "$checksums_sha" ]] ||
  fail "checksums.txt is not the file the verify job verified"
[[ "$(sha checksums.txt.minisig)" == "$signature_sha" ]] ||
  fail "checksums.txt.minisig is not the file the verify job verified"

# Exactly one archive per release target (release/internal/manifest.Targets).
expected=()
for target in darwin_amd64 darwin_arm64 linux_amd64 linux_arm64; do
  expected+=("tally_${version}_${target}.tar.gz")
done
for target in windows_amd64 windows_arm64; do
  expected+=("tally_${version}_${target}.zip")
done
listed=$(cut -d' ' -f3- checksums.txt | LC_ALL=C sort)
want=$(printf '%s\n' "${expected[@]}" | LC_ALL=C sort)
[[ "$listed" == "$want" ]] || fail "checksums.txt does not list exactly the archives of tally $version:
$listed"

# Every archive matches its checksum (lines are "<sha256>  <name>").
while IFS= read -r line; do
  [[ "$line" =~ ^([0-9a-f]{64})\ \ (.+)$ ]] || fail "malformed checksums.txt line: $line"
  [[ "$(sha "${BASH_REMATCH[2]}")" == "${BASH_REMATCH[1]}" ]] || fail "${BASH_REMATCH[2]} does not match checksums.txt"
done < checksums.txt

printf '%s\n' "${expected[@]}" checksums.txt checksums.txt.minisig
