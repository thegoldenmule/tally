#!/usr/bin/env bash
# Cuts a tally release from the owner's machine (docs/RELEASING.md, "Cutting
# a release locally"): the same build -> sign -> verify -> publish-check ->
# publish steps as .github/workflows/release.yml and release-pipeline.yml,
# for when GitHub Actions cannot run.
#
#   task release:local -- --dry-run      rehearse: throwaway key, never publishes
#   task release:local                   the real release (asks before publishing)
#
# Options:
#   --dry-run              do everything except publishing. Works without a
#                          tag (snapshot build) and without the release key: it
#                          signs with a throwaway key, trusted for the verify
#                          step only through TALLY_EXTRA_TRUSTED_KEYS, and never
#                          reads the release key. Precondition failures are
#                          reported as "a real run would stop here".
#   --tag vX.Y.Z           the tag to release (default: the one v* tag at HEAD)
#   --key <file>           minisign secret key (default $TALLY_RELEASE_KEY, else
#                          ~/.config/tally-release/minisign.key). Real run only.
#   --repo <owner/name>    GitHub repository (default: from the origin remote)
#   --update-source <src>  update source baked into the binaries (default
#                          $TALLY_DEFAULT_UPDATE_SOURCE, else off)
#   --out <dir>            also copy the verified release files into <dir>
#   --yes                  publish without asking (real run)
#
# Exit codes: 0 success; 2 usage; 10+N when step N fails (the step is named
# on stderr). Steps 1-10 are the preconditions, all checked before anything
# is built:
#    1 tools               8 gh is logged in
#    2 update source       9 no release for the tag yet
#    3 repository         10 release key file (real run only)
#    4 tag at HEAD        11 build the signer and the verifier
#    5 clean tree         12 previous release's public keys
#    6 HEAD on origin/main 13 GoReleaser build
#    7 tag pushed         14 release version
#   15 baked-in update source  16 sign  17 verify
#   18 check the artifacts are the verified ones  19 publish
#
# Runs on macOS bash 3.2 and Linux bash. The key is only ever a file path
# handed to release/sign: never printed, copied, put on a command line or in
# the environment of anything else.
set -euo pipefail

TOTAL=19
step=0
step_name="arguments"
reported=0
work=""

usage() { sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; }

say() { printf '%s\n' "$*"; }
note() { printf '      %s\n' "$*"; }

begin() {
  step=$1
  step_name=$2
  printf '\n==> [%d/%d] %s\n' "$step" "$TOTAL" "$step_name"
}

# die: fail the current step.
die() {
  printf '\nFAILED at step %d/%d (%s): %s\n' "$step" "$TOTAL" "$step_name" "$*" >&2
  reported=1
  exit $((10 + step))
}

# precond_fail: a failed precondition stops a real run; a dry run records it
# and carries on.
would_fail=()
precond_fail() {
  if [[ $dry_run == 1 ]]; then
    printf '      WOULD FAIL (real run stops here, exit %d): %s\n' $((10 + step)) "$*"
    would_fail+=("[$step] $step_name: $*")
  else
    die "$*"
  fi
}

cleanup() {
  local rc=$?
  if [[ -n $work && -d $work ]]; then
    chmod -R u+w "$work" 2>/dev/null || true
    rm -rf "$work"
  fi
  if [[ $rc -ne 0 && $reported == 0 ]]; then
    if [[ $step == 0 ]]; then
      exit "$rc"
    fi
    printf '\nFAILED at step %d/%d (%s): exit %d\n' "$step" "$TOTAL" "$step_name" "$rc" >&2
    exit $((10 + step))
  fi
}
trap cleanup EXIT
interrupted() {
  printf '\ninterrupted at step %d/%d (%s)\n' "$step" "$TOTAL" "$step_name" >&2
  reported=1
  exit "$1"
}
trap 'interrupted 130' INT
trap 'interrupted 143' TERM

usage_error() { printf 'release/local.sh: %s (see --help)\n' "$*" >&2; reported=1; exit 2; }

dry_run=0 tag="" key_opt="" repo="" out_dir="" yes=0
src="${TALLY_DEFAULT_UPDATE_SOURCE:-off}"
while [[ $# -gt 0 ]]; do
  case $1 in
    --dry-run) dry_run=1 ;;
    --yes) yes=1 ;;
    --tag) [[ $# -ge 2 ]] || usage_error "--tag needs a value"; tag=$2; shift ;;
    --key) [[ $# -ge 2 ]] || usage_error "--key needs a value"; key_opt=$2; shift ;;
    --repo) [[ $# -ge 2 ]] || usage_error "--repo needs a value"; repo=$2; shift ;;
    --update-source) [[ $# -ge 2 ]] || usage_error "--update-source needs a value"; src=$2; shift ;;
    --out) [[ $# -ge 2 ]] || usage_error "--out needs a value"; out_dir=$2; shift ;;
    -h | --help) usage; exit 0 ;;
    *) usage_error "unknown argument '$1'" ;;
  esac
  shift
done
if [[ $dry_run == 1 && -n $key_opt ]]; then
  usage_error "--key is for the real run; a dry run never reads the release key"
fi

# Secrets and tokens leave the environment now, so the build's third-party
# code (pnpm scripts, GoReleaser hooks) never sees them; gh and the signer get
# them back explicitly. CI's build job has no token either.
minisign_password=${MINISIGN_PASSWORD-}
gh_token=${GH_TOKEN:-${GITHUB_TOKEN:-}}
unset MINISIGN_PASSWORD MINISIGN_SECRET_KEY GH_TOKEN GITHUB_TOKEN TALLY_EXTRA_TRUSTED_KEYS GOFLAGS

run_gh() {
  if [[ -n $gh_token ]]; then GH_TOKEN=$gh_token gh "$@"; else gh "$@"; fi
}

if [[ $dry_run == 1 ]]; then
  say "tally local release: DRY RUN (throwaway key; nothing is published)"
else
  say "tally local release"
fi

# ---------------------------------------------------------------- 1 tools
begin 1 "tools"
root=$(git rev-parse --show-toplevel 2>/dev/null) || die "not inside a git checkout"
cd "$root"
note "checkout: $root"
for tool in git go gh goreleaser pnpm jq; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool not found on PATH (task setup installs the Go tools)"
done
# publish-check.sh uses sha256sum; macOS before 14 only has shasum.
shim=""
if ! command -v sha256sum >/dev/null 2>&1; then
  command -v shasum >/dev/null 2>&1 || die "neither sha256sum nor shasum found"
  shim=1
fi
sha256() {
  if [[ -z $shim ]]; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

# The Go toolchain go.mod names, exactly (setup-go's go-version-file): the
# toolchain directive if there is one, else the go directive.
[[ -f go.mod ]] || die "no go.mod at $root"
want_go=$(awk '$1 == "toolchain" { sub(/^go/, "", $2); print $2; exit }' go.mod)
[[ -n $want_go ]] || want_go=$(awk '$1 == "go" { print $2; exit }' go.mod)
[[ -n $want_go ]] || die "no go directive in go.mod"
goroot=$(GOTOOLCHAIN="go$want_go" go env GOROOT) || die "cannot get the go$want_go toolchain (GOTOOLCHAIN=go$want_go go env GOROOT)"
go_bin="$goroot/bin/go"
[[ -x $go_bin ]] || die "$go_bin is not executable"
have_go=$(GOTOOLCHAIN=local "$go_bin" env GOVERSION)
[[ $have_go == "go$want_go" ]] || die "toolchain at $goroot is $have_go, go.mod wants go$want_go"
# As in CI (.github/actions/setup): the toolchain ahead of GOPATH/bin.
export PATH="$goroot/bin:$PATH"
note "go: $go_bin ($have_go)"

want_gr=$(grep -oE 'goreleaser/goreleaser/v2@v[0-9.]+' Taskfile.yml 2>/dev/null | head -n1 | cut -d@ -f2) || true
[[ -n $want_gr ]] || die "cannot read the pinned goreleaser version from Taskfile.yml"
have_gr=$(goreleaser --version 2>&1 | awk '/^GitVersion:/ { print $2; exit }') || true
[[ $have_gr == "$want_gr" ]] || die "goreleaser is ${have_gr:-unknown}, Taskfile.yml pins $want_gr (task setup:tools)"
note "goreleaser: $have_gr"

# ---------------------------------------------------------------- 2 update source
begin 2 "update source"
# The same check as the build job (release-pipeline.yml).
re_gh='^github://[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$'
re_https='^https://[^[:space:]]+/$'
re_file='^file:///[^[:space:]]+$'
if ! [[ $src == off || $src =~ $re_gh || $src =~ $re_https || $src =~ $re_file ]]; then
  die "update source '$src' is not off, github://<owner>/<repo>, https://host/path/ or file:///abs/dir"
fi
note "update source for a release build: $src"

# ---------------------------------------------------------------- 3 repository
begin 3 "repository"
origin_url=$(git remote get-url origin 2>/dev/null) || die "no origin remote"
if [[ -z $repo ]]; then
  re_remote='github\.com[:/]([A-Za-z0-9._-]+)/([A-Za-z0-9._-]+)$'
  [[ $origin_url =~ $re_remote ]] || die "origin ($origin_url) is not a github.com repository; pass --repo <owner/name>"
  repo="${BASH_REMATCH[1]}/${BASH_REMATCH[2]%.git}"
fi
re_repo='^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$'
[[ $repo =~ $re_repo ]] || die "bad repository '$repo' (want owner/name)"
repo_owner=${repo%%/*}
repo_name=${repo#*/}
note "repository: $repo (origin: $origin_url)"

# ---------------------------------------------------------------- 4 tag at HEAD
begin 4 "tag at HEAD"
head=$(git rev-parse HEAD)
note "HEAD: $head"
re_tag='^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'
tag_ok=0
if [[ -z $tag ]]; then
  tags=$(git tag --points-at HEAD --list 'v*')
  n=$(printf '%s' "$tags" | grep -c . || true)
  if [[ $n -gt 1 ]]; then
    precond_fail "several v* tags at HEAD ($(printf '%s' "$tags" | tr '\n' ' ')); pass --tag"
  elif [[ $n -eq 1 ]]; then
    tag=$tags
  fi
fi
if [[ -z $tag ]]; then
  precond_fail "no v* tag at HEAD (tag it: git tag -a vX.Y.Z -m \"tally vX.Y.Z\")"
elif ! [[ $tag =~ $re_tag ]]; then
  precond_fail "tag '$tag' is not vX.Y.Z or vX.Y.Z-pre"
elif ! git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
  precond_fail "tag $tag does not exist"
elif [[ $(git cat-file -t "refs/tags/$tag") != tag ]]; then
  precond_fail "tag $tag is a lightweight tag; re-create it annotated (git tag -a)"
elif [[ $(git rev-parse "refs/tags/$tag^{commit}") != "$head" ]]; then
  precond_fail "tag $tag points at $(git rev-parse --short "refs/tags/$tag^{commit}"), not at HEAD"
else
  tag_ok=1
  note "tag: $tag (annotated, at HEAD)"
fi

# ---------------------------------------------------------------- 5 clean tree
begin 5 "clean tree"
dirty=$(git status --porcelain --untracked-files=all)
clean_ok=1
if [[ -n $dirty ]]; then
  clean_ok=0
  printf '%s\n' "$dirty" | head -n 20 | sed 's/^/        /'
  precond_fail "the working tree has changes or untracked files"
else
  note "no changes, no untracked files"
fi

# ---------------------------------------------------------------- 6 HEAD on origin/main
begin 6 "HEAD on origin/main"
git fetch --quiet --no-tags origin +refs/heads/main:refs/remotes/origin/main || die "git fetch origin main failed"
if git merge-base --is-ancestor HEAD refs/remotes/origin/main; then
  if [[ $(git rev-parse refs/remotes/origin/main) == "$head" ]]; then
    note "HEAD is origin/main"
  else
    note "HEAD is an ancestor of origin/main ($(git rev-parse --short refs/remotes/origin/main))"
  fi
else
  precond_fail "HEAD is not origin/main or an ancestor of it (push or merge first)"
fi

# ---------------------------------------------------------------- 7 tag pushed
begin 7 "tag pushed"
if [[ $tag_ok == 1 ]]; then
  local_obj=$(git rev-parse "refs/tags/$tag")
  remote_obj=$(git ls-remote origin "refs/tags/$tag" | awk -v ref="refs/tags/$tag" '$2 == ref { print $1 }') ||
    die "git ls-remote origin failed"
  if [[ -z $remote_obj ]]; then
    precond_fail "tag $tag is not on origin (git push origin $tag)"
  elif [[ $remote_obj != "$local_obj" ]]; then
    precond_fail "origin's $tag is $remote_obj, the local tag object is $local_obj"
  else
    note "origin has $tag ($local_obj)"
  fi
else
  note "skipped: no usable tag"
fi

# ---------------------------------------------------------------- 8 gh auth
begin 8 "gh is logged in"
gh_ok=0
if gh_out=$(run_gh auth status --hostname github.com 2>&1); then
  gh_ok=1
  note "gh: logged in to github.com"
else
  printf '%s\n' "$gh_out" | sed 's/^/        /'
  precond_fail "gh auth status failed (gh auth login)"
fi

# ---------------------------------------------------------------- 9 no release yet
begin 9 "no release for the tag yet"
if [[ -z $tag || $gh_ok != 1 ]]; then
  note "skipped: no tag or gh not logged in"
else
  if view=$(run_gh release view "$tag" --repo "$repo" --json tagName,isDraft,url 2>&1); then
    precond_fail "$repo already has a release for $tag: $view (delete a leftover draft first)"
  elif printf '%s' "$view" | grep -qi 'not found'; then
    note "no release for $tag in $repo"
  else
    printf '%s\n' "$view" | sed 's/^/        /'
    precond_fail "cannot tell whether $repo has a release for $tag"
  fi
fi

# ---------------------------------------------------------------- 10 release key
begin 10 "release key file"
key=""
key_encrypted=0
if [[ $dry_run == 1 ]]; then
  note "skipped: a dry run signs with a throwaway key and never reads the release key"
else
  key=${key_opt:-${TALLY_RELEASE_KEY:-$HOME/.config/tally-release/minisign.key}}
  [[ -f $key ]] || die "no release key file at $key (--key <file> or TALLY_RELEASE_KEY)"
  [[ -r $key ]] || die "release key file $key is not readable"
  if [[ -n $(find "$key" \( -perm -040 -o -perm -004 \) 2>/dev/null) ]]; then
    note "warning: $key is readable by group or others (chmod 600 it)"
  fi
  # A minisign secret key line starts with base64("Ed" + KDF): "Sc" (scrypt,
  # encrypted) encodes as RWRTY. Only these 5 characters are ever read here.
  if [[ $(awk '!/^untrusted comment:/ { print substr($0, 1, 5); exit }' "$key") == RWRTY ]]; then
    key_encrypted=1
    note "key: $key (encrypted; step 16 asks for its password)"
  else
    note "key: $key"
  fi
fi

if [[ $tag_ok == 1 && $clean_ok == 1 ]]; then
  snapshot=0
  version=${tag#v}
else
  [[ $dry_run == 1 ]] || die "internal error: real run without a usable tag"
  snapshot=1
  version=""
fi

tmp_root=${TMPDIR:-/tmp}
work=$(mktemp -d "${tmp_root%/}/tally-release.XXXXXX")
chmod 700 "$work"

# ---------------------------------------------------------------- 11 build signer, verifier
# Before any third-party build code runs, as on CI's sign and verify
# runners: the toolchain's absolute path, GOTOOLCHAIN=local, -mod=readonly,
# -trimpath, fresh caches, output in a 0700 directory that is not on PATH.
begin 11 "build the signer and the verifier"
pkgs=(./release/sign ./release/verify)
if [[ $dry_run == 1 ]]; then pkgs+=(./release/throwawaykey); fi
# set -e does not apply inside a ( ... ) || die, hence the && chains.
(
  umask 077 &&
    export GOCACHE="$work/gocache" GOMODCACHE="$work/gomod" GOTOOLCHAIN=local GOFLAGS=-mod=readonly CGO_ENABLED=0 &&
    "$go_bin" build -trimpath -o "$work/bin/" "${pkgs[@]}" &&
    "$go_bin" version -m "$work/bin/sign" | grep -E '^[[:space:]]+(path|dep)[[:space:]]'
) || die "building ${pkgs[*]} failed"
signer_sha=$(sha256 "$work/bin/sign")
verifier_sha=$(sha256 "$work/bin/verify")
note "sign $signer_sha"
note "verify $verifier_sha"

# ---------------------------------------------------------------- 12 previous keys
# Resolved with git before the key is read, so the signer runs no
# subprocess while it holds the key (as the sign job does). A dry run has no
# previous tag, as in CI.
begin 12 "previous release's public keys"
: >"$work/prev.pub"
prev_tag=""
if [[ $dry_run != 1 ]]; then
  prev_tag=$(git describe --tags --abbrev=0 --match 'v*' "$head^" 2>/dev/null || true)
fi
if [[ -n $prev_tag ]]; then
  for f in $(git ls-tree --name-only "$prev_tag" release/); do
    if [[ $f == *.pub ]]; then
      git show "$prev_tag:$f" >>"$work/prev.pub"
      echo >>"$work/prev.pub"
    fi
  done
fi
note "previous tag: ${prev_tag:-none}"

# ---------------------------------------------------------------- 13 GoReleaser build
# The build job: the UI dependencies (task setup:ui), then GoReleaser with
# --skip=sign,publish. umask 022 so archive modes match a CI runner's.
begin 13 "GoReleaser build"
build_src=$src
if [[ $snapshot == 1 ]]; then build_src=off; fi
gr_args=(release --clean --skip=sign,publish)
if [[ $snapshot == 1 ]]; then
  gr_args+=(--snapshot)
  note "snapshot build (no usable tag or a dirty tree): update source off"
else
  note "release build of $tag, update source $build_src"
fi
(
  umask 022 &&
    export REPO_OWNER="$repo_owner" REPO_NAME="$repo_name" TALLY_DEFAULT_UPDATE_SOURCE="$build_src" &&
    if [[ $snapshot == 0 ]]; then export GORELEASER_CURRENT_TAG="$tag"; fi &&
    pnpm -C ui install --frozen-lockfile &&
    goreleaser "${gr_args[@]}"
) || die "the build failed (pnpm install or goreleaser; output above)"

# ---------------------------------------------------------------- 14 release version
begin 14 "release version"
[[ -f dist/metadata.json ]] || die "dist/metadata.json is missing"
built=$(jq -r .version dist/metadata.json)
if [[ $snapshot == 0 && $built != "$version" ]]; then
  die "GoReleaser built $built, but the tag is $tag"
fi
version=$built
note "version: $version"
cat dist/checksums.txt | sed 's/^/        /'

# ---------------------------------------------------------------- 15 baked-in update source
# CI runs the linux/amd64 binary; here the host's binary is the one that runs.
begin 15 "baked-in update source"
host_os=$(GOTOOLCHAIN=local "$go_bin" env GOHOSTOS)
host_arch=$(GOTOOLCHAIN=local "$go_bin" env GOHOSTARCH)
bin=$(find dist -path "*_${host_os}_${host_arch}*" -name tally -type f | head -n1)
[[ -n $bin && -x $bin ]] || die "no ${host_os}_${host_arch} tally binary in dist/"
mkdir -p "$work/home"
help=$(HOME="$work/home" "$bin" update --help 2>&1) || die "$bin update --help failed: $help"
printf '%s\n' "$help" | grep -F "default: the build's default ($build_src)" >/dev/null ||
  die "$bin does not report update source $build_src: $(printf '%s' "$help" | grep -F -- '--source' || true)"
note "$bin reports default: the build's default ($build_src)"

# Stage what CI uploads as release-dist: the archives and checksums.txt.
stage="$work/release"
mkdir -m 700 "$stage" "$work/sign"
cp dist/*.tar.gz dist/*.zip dist/checksums.txt "$stage/"
cp dist/checksums.txt "$work/sign/"

# ---------------------------------------------------------------- 16 sign
begin 16 "sign"
[[ $(sha256 "$work/bin/sign") == "$signer_sha" ]] || die "the signer binary changed since step 11"
throwaway_pub=""
if [[ $dry_run == 1 ]]; then
  keydir="$work/minisign-key"
  mkdir -m 700 "$keydir"
  throwaway_pub=$("$work/bin/throwawaykey" -o "$keydir/minisign.key") || die "throwawaykey failed"
  say "Dry run: signing with throwaway public key $throwaway_pub"
  (
    umask 077 &&
      TALLY_EXTRA_TRUSTED_KEYS="$throwaway_pub" "$work/bin/sign" -key "$keydir/minisign.key" -version "$version" \
      -m "$work/sign/checksums.txt" -x "$work/sign/checksums.txt.minisig"
  ) || die "release/sign refused or failed (output above)"
  rm -rf "$keydir"
else
  if [[ $version != "${tag#v}" ]]; then die "build reported version $version for tag $tag"; fi
  if [[ $key_encrypted == 1 && -z $minisign_password ]]; then
    { : </dev/tty; } 2>/dev/null || die "the key is encrypted and there is no terminal to ask for its password (or set MINISIGN_PASSWORD)"
    printf 'Password for %s: ' "$key" >/dev/tty
    IFS= read -rs minisign_password </dev/tty || die "no password entered"
    printf '\n' >/dev/tty
  fi
  (
    umask 077 &&
      if [[ -n $minisign_password ]]; then export MINISIGN_PASSWORD="$minisign_password"; fi &&
      "$work/bin/sign" -key "$key" -version "$version" -prev-tag "$prev_tag" -prev-keys "$work/prev.pub" \
      -m "$work/sign/checksums.txt" -x "$work/sign/checksums.txt.minisig"
  ) || die "release/sign refused or failed (output above)"
  minisign_password=""
fi
cp "$work/sign/checksums.txt.minisig" "$stage/"

# ---------------------------------------------------------------- 17 verify
# release/verify, as installs verify: release/*.pub only, plus the throwaway
# key in a dry run.
begin 17 "verify"
[[ $(sha256 "$work/bin/verify") == "$verifier_sha" ]] || die "the verifier binary changed since step 11"
TALLY_EXTRA_TRUSTED_KEYS="$throwaway_pub" "$work/bin/verify" -version "$version" -dir "$stage" ||
  die "release/verify rejected the release (output above)"
checksums_sha=$(sha256 "$stage/checksums.txt")
signature_sha=$(sha256 "$stage/checksums.txt.minisig")
note "checksums.txt          $checksums_sha"
note "checksums.txt.minisig  $signature_sha"

# ---------------------------------------------------------------- 18 publish-check
begin 18 "check the artifacts are the verified ones"
if [[ $snapshot == 0 && $version != "${tag#v}" ]]; then die "version $version is not tag $tag"; fi
if [[ -n $shim ]]; then
  mkdir -p "$work/shim"
  printf '#!/bin/sh\nexec shasum -a 256 "$@"\n' >"$work/shim/sha256sum"
  chmod 755 "$work/shim/sha256sum"
fi
PATH="${shim:+$work/shim:}$PATH" bash "$root/release/publish-check.sh" "$stage" "$version" "$checksums_sha" "$signature_sha" >"$work/upload.txt" ||
  die "publish-check refused the release directory"
files=()
while IFS= read -r f; do files+=("$f"); done <"$work/upload.txt"
[[ ${#files[@]} -eq 8 ]] || die "expected 8 files to upload, got ${#files[@]}"
for f in "${files[@]}"; do
  printf '      %-40s %10s bytes\n' "$f" "$(wc -c <"$stage/$f" | tr -d ' ')"
done
if [[ -n $out_dir ]]; then
  mkdir -p "$out_dir"
  for f in "${files[@]}"; do cp "$stage/$f" "$out_dir/"; done
  note "copied to $out_dir"
fi

# ---------------------------------------------------------------- 19 publish
# release.yml's publish job: a draft with GitHub-generated notes, then
# published, so the release is never visible without every asset.
begin 19 "publish"
create_args=(release create "${tag:-<tag>}" --draft --verify-tag --title "${tag:-<tag>}" --generate-notes --repo "$repo")
if [[ $version == *-* ]]; then create_args+=(--prerelease); fi
edit_args=(release edit "${tag:-<tag>}" --draft=false --repo "$repo")
if [[ $dry_run == 1 ]]; then
  say "Would run, in the verified release directory:"
  say "  gh ${create_args[*]} ${files[*]}"
  say "  gh ${edit_args[*]}"
  say ""
  say "DRY RUN OK: tally $version built ($([[ $snapshot == 1 ]] && echo snapshot || echo "release build of $tag")),"
  say "signed with a throwaway key, verified and publish-checked. Nothing was published."
  if [[ ${#would_fail[@]} -gt 0 ]]; then
    say ""
    say "NOT READY: a real run would stop at:"
    for w in "${would_fail[@]}"; do say "  $w"; done
  else
    say "READY: every precondition holds; \`task release:local\` would publish $tag to $repo."
  fi
  exit 0
fi

if [[ $yes != 1 ]]; then
  { : </dev/tty; } 2>/dev/null || die "no terminal to confirm publishing; re-run with --yes"
  printf 'Publish %s to %s with these %d files? [y/N] ' "$tag" "$repo" "${#files[@]}" >/dev/tty
  IFS= read -r answer </dev/tty || answer=""
  [[ $answer == y || $answer == Y || $answer == yes ]] || die "not confirmed; nothing was published"
fi
(cd "$stage" && run_gh "${create_args[@]}" "${files[@]}") ||
  die "gh release create failed. If a draft release for $tag exists now, delete it before re-running"
run_gh "${edit_args[@]}" ||
  die "the draft release $tag is uploaded but not published: gh ${edit_args[*]}"
say ""
say "Published $tag to $repo:"
run_gh release view "$tag" --repo "$repo" --json url --jq .url || true
