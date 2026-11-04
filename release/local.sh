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
#   --update-source <src>  update source baked into the binaries (default off;
#                          TALLY_DEFAULT_UPDATE_SOURCE in the environment is
#                          ignored)
#   --out <dir>            also copy the verified release files into <dir>
#   --yes                  publish without asking (real run)
#
# The GitHub repository is the origin remote's (a github.com URL).
#
# Exit codes: 0 success; 2 usage; 10+N when step N fails (the step is named
# on stderr). Steps 1-10 are the preconditions, all checked before anything
# is built:
#    1 tools                 8 gh is logged in
#    2 update source         9 no release for the tag yet
#    3 repository           10 release key file (real run only)
#    4 tag at HEAD          11 clean checkout of the tag
#    5 clean tree           12 build the signer and the verifier
#    6 HEAD on origin/main  13 previous release's public keys
#    7 tags match origin    14 GoReleaser build
#   15 release version  16 baked-in update source  17 sign  18 verify
#   19 check the artifacts are the verified ones  20 publish
#
# Runs on macOS bash 3.2 and Linux bash. The key is only ever a file path
# handed to release/sign: never printed, copied, put on a command line or in
# the environment of anything else.
#
# Everything below is in functions and the last line calls main: bash reads
# a script as it runs it, so this makes it parse the whole file before step
# 1, and a build step that rewrites this file cannot change what runs next.
set -euo pipefail
set +x # never trace (the password); also clears an inherited SHELLOPTS=xtrace

TOTAL=20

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
  if [[ -n ${checkout-} && -d ${checkout-} ]]; then
    git -C "$root" worktree remove --force "$checkout" >/dev/null 2>&1 || true
  fi
  if [[ -n ${work-} && -d ${work-} ]]; then
    chmod -R u+w "$work" 2>/dev/null || true
    rm -rf "$work"
    git -C "$root" worktree prune >/dev/null 2>&1 || true
  fi
  if [[ $rc -ne 0 && $reported == 0 ]]; then
    if [[ $step == 0 ]]; then
      exit "$rc"
    fi
    printf '\nFAILED at step %d/%d (%s): exit %d\n' "$step" "$TOTAL" "$step_name" "$rc" >&2
    exit $((10 + step))
  fi
}

interrupted() {
  printf '\ninterrupted at step %d/%d (%s)\n' "$step" "$TOTAL" "$step_name" >&2
  reported=1
  exit "$1"
}

usage_error() {
  printf 'release/local.sh: %s (see --help)\n' "$*" >&2
  reported=1
  exit 2
}

run_gh() {
  if [[ -n $gh_token ]]; then GH_TOKEN=$gh_token gh "$@"; else gh "$@"; fi
}

sha256() {
  if [[ -z $shim ]]; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

# publish_check runs the copy of release/publish-check.sh taken before the
# build (its hash re-checked) and writes the upload list to $1.
publish_check() {
  [[ $(sha256 "$work/bin/publish-check.sh") == "$publish_check_sha" ]] || die "publish-check.sh changed since step 12"
  PATH="${shim:+$work/shim:}$PATH" bash "$work/bin/publish-check.sh" "$stage" "$version" "$checksums_sha" "$signature_sha" >"$1" ||
    die "publish-check refused the release directory"
}

# publish_release is step 20 for a real run: confirm on $confirm_in (the
# terminal) unless $yes, re-run publish-check and require the same file list,
# then release.yml's publish job: a draft with GitHub-generated notes, then
# published, so the release is never visible without every asset. It reads
# the globals the earlier steps set: stage, tag, repo, version, update_src,
# key_id, files, checksums_sha, signature_sha, yes, confirm_in, confirm_out.
publish_release() {
  local create_args edit_args answer
  create_args=(release create "$tag" --draft --verify-tag --title "$tag" --generate-notes --repo "$repo")
  if [[ $version == *-* ]]; then create_args+=(--prerelease); fi
  edit_args=(release edit "$tag" --draft=false --repo "$repo")
  if [[ $yes != 1 ]]; then
    { : <"$confirm_in"; } 2>/dev/null || die "no terminal to confirm publishing; re-run with --yes"
    {
      printf '\nAbout to publish:\n'
      printf '  release        %s (tally %s) to github.com/%s\n' "$tag" "$version" "$repo"
      printf '  update source  %s\n' "$update_src"
      printf '  signed by key  %s\n' "$key_id"
      printf '  files          %d\n' "${#files[@]}"
      printf 'Publish? [y/N] '
    } >"$confirm_out"
    IFS= read -r answer <"$confirm_in" || answer=""
    [[ $answer == y || $answer == Y || $answer == yes ]] || die "not confirmed; nothing was published"
  fi
  # Again, right before the upload: nothing in the stage changed since the
  # check at step 19 (and the prompt, however long it waited).
  publish_check "$work/upload-again.txt"
  local again=()
  while IFS= read -r f; do again+=("$f"); done <"$work/upload-again.txt"
  [[ "${again[*]-}" == "${files[*]}" ]] || die "the upload list changed since step 19"
  (cd "$stage" && run_gh "${create_args[@]}" "${files[@]}") ||
    die "gh release create failed. If a draft release for $tag exists now, delete it before re-running"
  run_gh "${edit_args[@]}" ||
    die "the draft release $tag is uploaded but not published: gh ${edit_args[*]}"
  say ""
  say "Published $tag to $repo:"
  run_gh release view "$tag" --repo "$repo" --json url --jq .url || true
}

main() {
  step=0
  step_name="arguments"
  reported=0
  work=""
  checkout=""
  would_fail=()
  confirm_in=/dev/tty
  confirm_out=/dev/tty
  trap cleanup EXIT
  trap 'interrupted 130' INT
  trap 'interrupted 143' TERM

  dry_run=0 tag="" key_opt="" out_dir="" yes=0 update_src=off
  while [[ $# -gt 0 ]]; do
    case $1 in
      --dry-run) dry_run=1 ;;
      --yes) yes=1 ;;
      --tag) [[ $# -ge 2 ]] || usage_error "--tag needs a value"; tag=$2; shift ;;
      --key) [[ $# -ge 2 ]] || usage_error "--key needs a value"; key_opt=$2; shift ;;
      --update-source) [[ $# -ge 2 ]] || usage_error "--update-source needs a value"; update_src=$2; shift ;;
      --out) [[ $# -ge 2 ]] || usage_error "--out needs a value"; out_dir=$2; shift ;;
      -h | --help) usage; exit 0 ;;
      *) usage_error "unknown argument '$1'" ;;
    esac
    shift
  done
  if [[ $dry_run == 1 && -n $key_opt ]]; then
    usage_error "--key is for the real run; a dry run never reads the release key"
  fi

  # Secrets, tokens and key paths leave the environment now, so the build's
  # third-party code (pnpm scripts, GoReleaser hooks) never sees them; gh and
  # the signer get what they need back explicitly. CI's build job has none.
  minisign_password=${MINISIGN_PASSWORD-}
  gh_token=${GH_TOKEN:-${GITHUB_TOKEN:-}}
  key_env=${TALLY_RELEASE_KEY-}
  unset MINISIGN_PASSWORD MINISIGN_SECRET_KEY MINISIGN_KEY_FILE TALLY_RELEASE_KEY GH_TOKEN GITHUB_TOKEN \
    TALLY_EXTRA_TRUSTED_KEYS TALLY_DEFAULT_UPDATE_SOURCE GOFLAGS

  if [[ $dry_run == 1 ]]; then
    say "tally local release: DRY RUN (throwaway key; nothing is published)"
  else
    say "tally local release"
  fi

  # -------------------------------------------------------------- 1 tools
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

  # -------------------------------------------------------------- 2 update source
  begin 2 "update source"
  # The same check as the build job (release-pipeline.yml).
  re_gh='^github://[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$'
  re_https='^https://[^[:space:]]+/$'
  re_file='^file:///[^[:space:]]+$'
  if ! [[ $update_src == off || $update_src =~ $re_gh || $update_src =~ $re_https || $update_src =~ $re_file ]]; then
    die "update source '$update_src' is not off, github://<owner>/<repo>, https://host/path/ or file:///abs/dir"
  fi
  note "update source for a release build: $update_src"

  # -------------------------------------------------------------- 3 repository
  begin 3 "repository"
  # The URL as configured (git remote get-url would expand insteadOf).
  origin_url=$(git config --get remote.origin.url) || die "no origin remote"
  re_remote='^(https://github\.com/|git@github\.com:|ssh://git@github\.com/)([A-Za-z0-9._-]+)/([A-Za-z0-9._-]+)$'
  [[ $origin_url =~ $re_remote ]] || die "origin ($origin_url) is not a github.com repository URL"
  repo_owner=${BASH_REMATCH[2]}
  repo_name=${BASH_REMATCH[3]%.git}
  repo="$repo_owner/$repo_name"
  note "repository: $repo (origin: $origin_url)"

  # -------------------------------------------------------------- 4 tag at HEAD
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

  # -------------------------------------------------------------- 5 clean tree
  begin 5 "clean tree"
  dirty=$(git status --porcelain --untracked-files=all)
  # git status does not see files marked assume-unchanged (lower-case tag)
  # or skip-worktree (S). The build uses a fresh checkout anyway (step 11).
  hidden=$(git ls-files -v | grep -E '^([a-z]|S) ' || true)
  clean_ok=1
  if [[ -n $dirty || -n $hidden ]]; then
    clean_ok=0
    printf '%s\n' "$dirty" "$hidden" | grep . | head -n 20 | sed 's/^/        /' || true
    precond_fail "the working tree has changes, untracked files, or files marked assume-unchanged/skip-worktree"
  else
    note "no changes, no untracked or hidden files"
  fi

  # -------------------------------------------------------------- 6 HEAD on origin/main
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

  # -------------------------------------------------------------- 7 tags match origin
  # The previous-key check (step 13) uses the previous v* tag, so every local
  # v* tag must be origin's, object for object. --tags without --force
  # refuses to overwrite a local tag that differs.
  begin 7 "tags match origin"
  if ! git fetch --tags origin 2>&1 | sed "s/^/        /"; then
    precond_fail "git fetch --tags origin failed: a local tag differs from origin's (output above)"
  fi
  remote_tags=$(git ls-remote --tags origin 'refs/tags/v*' | awk '$2 !~ /\^\{\}$/ { print $1 " " $2 }' | LC_ALL=C sort) ||
    die "git ls-remote origin failed"
  local_tags=$(git for-each-ref --format='%(objectname) %(refname)' 'refs/tags/v*' | LC_ALL=C sort)
  if [[ $tag_ok == 1 ]] && ! grep -qxF "$(git rev-parse "refs/tags/$tag") refs/tags/$tag" <<<"$remote_tags"; then
    if grep -qF " refs/tags/$tag" <<<"$remote_tags"; then
      precond_fail "origin's $tag is a different tag object from the local one"
    else
      precond_fail "tag $tag is not on origin (git push origin $tag)"
    fi
  else
    stray=$(LC_ALL=C comm -23 <(printf '%s\n' "$local_tags" | grep .) <(printf '%s\n' "$remote_tags" | grep .) || true)
    if [[ -n $stray ]]; then
      printf '%s\n' "$stray" | sed 's/^/        /'
      precond_fail "local v* tags that are not on origin, or differ from origin's"
    else
      note "every local v* tag is origin's${tag:+ (including $tag)}"
    fi
  fi

  # -------------------------------------------------------------- 8 gh auth
  begin 8 "gh is logged in"
  gh_ok=0
  if gh_out=$(run_gh auth status --hostname github.com 2>&1); then
    gh_ok=1
    note "gh: logged in to github.com"
  else
    printf '%s\n' "$gh_out" | sed 's/^/        /'
    precond_fail "gh auth status failed (gh auth login)"
  fi

  # -------------------------------------------------------------- 9 no release yet
  begin 9 "no release for the tag yet"
  if [[ -z $tag || $gh_ok != 1 ]]; then
    note "skipped: no tag or gh not logged in"
  else
    if view=$(run_gh release view "$tag" --repo "$repo" --json tagName,isDraft,url 2>&1); then
      precond_fail "$repo already has a release for $tag: $view (delete a leftover draft first)"
    elif grep -qi 'not found' <<<"$view"; then
      note "no release for $tag in $repo"
    else
      printf '%s\n' "$view" | sed 's/^/        /'
      precond_fail "cannot tell whether $repo has a release for $tag"
    fi
  fi

  # -------------------------------------------------------------- 10 release key
  begin 10 "release key file"
  key=""
  key_encrypted=0
  if [[ $dry_run == 1 ]]; then
    note "skipped: a dry run signs with a throwaway key and never reads the release key"
  else
    key=${key_opt:-${key_env:-$HOME/.config/tally-release/minisign.key}}
    [[ -f $key ]] || die "no release key file at $key (--key <file> or TALLY_RELEASE_KEY)"
    [[ -r $key ]] || die "release key file $key is not readable"
    if [[ -n $(find "$key" \( -perm -040 -o -perm -004 \) 2>/dev/null) ]]; then
      note "warning: $key is readable by group or others (chmod 600 it)"
    fi
    # A minisign secret key line starts with base64("Ed" + KDF): "Sc" (scrypt,
    # encrypted) encodes as RWRTY. Only these 5 characters are ever read here.
    if [[ $(awk '!/^untrusted comment:/ { print substr($0, 1, 5); exit }' "$key") == RWRTY ]]; then
      key_encrypted=1
      note "key: $key (encrypted; step 17 asks for its password)"
    else
      note "key: $key"
    fi
  fi

  if [[ $tag_ok == 1 && $clean_ok == 1 ]]; then
    snapshot=0
    version=${tag#v}
    ref="refs/tags/$tag"
  else
    [[ $dry_run == 1 ]] || die "internal error: real run without a usable tag"
    snapshot=1
    version=""
    ref=$head
  fi

  tmp_root=${TMPDIR:-/tmp}
  work=$(mktemp -d "${tmp_root%/}/tally-release.XXXXXX")
  chmod 700 "$work"

  # -------------------------------------------------------------- 11 clean checkout
  # The build runs in a fresh detached worktree of the tag (HEAD for a
  # snapshot), not in the owner's checkout: no local edits, no
  # assume-unchanged files, no node_modules of its own. go mod verify checks
  # the module cache against go.sum.
  begin 11 "clean checkout of the tag"
  checkout="$work/src"
  git worktree add --quiet --detach "$checkout" "$ref" || die "git worktree add $checkout $ref failed"
  note "checkout: $checkout ($(git -C "$checkout" rev-parse --short HEAD))"
  (cd "$checkout" && GOENV=off GOFLAGS= GOTOOLCHAIN=local "$go_bin" mod verify) || die "go mod verify failed: the module cache does not match go.sum"

  # -------------------------------------------------------------- 12 build signer, verifier
  # Before any third-party build code runs, as on CI's sign and verify
  # runners: the toolchain's absolute path, GOTOOLCHAIN=local, -mod=readonly,
  # -trimpath, fresh caches, output in a 0700 directory that is not on PATH.
  # publish-check.sh is copied there too. All are hashed and re-checked
  # before use.
  begin 12 "build the signer and the verifier"
  pkgs=(./release/sign ./release/verify)
  if [[ $dry_run == 1 ]]; then pkgs+=(./release/throwawaykey); fi
  # set -e does not apply inside a ( ... ) || die, hence the && chains.
  (
    umask 077 &&
      cd "$checkout" &&
      export GOCACHE="$work/gocache" GOMODCACHE="$work/gomod" GOENV=off GOTOOLCHAIN=local GOFLAGS=-mod=readonly CGO_ENABLED=0 &&
      "$go_bin" build -trimpath -o "$work/bin/" "${pkgs[@]}" &&
      "$go_bin" version -m "$work/bin/sign" | grep -E '^[[:space:]]+(path|dep)[[:space:]]'
  ) || die "building ${pkgs[*]} failed"
  cp "$checkout/release/publish-check.sh" "$work/bin/publish-check.sh" || die "no release/publish-check.sh"
  signer_sha=$(sha256 "$work/bin/sign")
  verifier_sha=$(sha256 "$work/bin/verify")
  publish_check_sha=$(sha256 "$work/bin/publish-check.sh")
  note "sign              $signer_sha"
  note "verify            $verifier_sha"
  note "publish-check.sh  $publish_check_sha"

  # -------------------------------------------------------------- 13 previous keys
  # Resolved with git before the key is read, so the signer runs no
  # subprocess while it holds the key (as the sign job does). A dry run has
  # no previous tag, as in CI.
  begin 13 "previous release's public keys"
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

  # -------------------------------------------------------------- 14 GoReleaser build
  # The build job: the UI dependencies (task setup:ui), then GoReleaser with
  # --skip=sign,publish, in the fresh checkout, with a fresh Go build cache
  # (a CI release uses none), no go env file and no GOFLAGS. umask 022 so
  # archive modes match a CI runner's.
  begin 14 "GoReleaser build"
  build_src=$update_src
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
      cd "$checkout" &&
      export REPO_OWNER="$repo_owner" REPO_NAME="$repo_name" TALLY_DEFAULT_UPDATE_SOURCE="$build_src" \
        GOENV=off GOFLAGS= GOTOOLCHAIN=local GOCACHE="$work/gocache-build" &&
      if [[ $snapshot == 0 ]]; then export GORELEASER_CURRENT_TAG="$tag"; fi &&
      pnpm -C ui install --frozen-lockfile &&
      goreleaser "${gr_args[@]}"
  ) || die "the build failed (pnpm install or goreleaser; output above)"
  dist="$checkout/dist"

  # -------------------------------------------------------------- 15 release version
  begin 15 "release version"
  [[ -f $dist/metadata.json ]] || die "dist/metadata.json is missing"
  built=$(jq -r .version "$dist/metadata.json")
  if [[ $snapshot == 0 && $built != "$version" ]]; then
    die "GoReleaser built $built, but the tag is $tag"
  fi
  version=$built
  note "version: $version"
  sed 's/^/        /' "$dist/checksums.txt"

  # -------------------------------------------------------------- 16 baked-in update source
  # CI runs the linux/amd64 binary; here the host's binary is the one that runs.
  begin 16 "baked-in update source"
  host_os=$(GOTOOLCHAIN=local "$go_bin" env GOHOSTOS)
  host_arch=$(GOTOOLCHAIN=local "$go_bin" env GOHOSTARCH)
  bin=$(find "$dist" -path "*_${host_os}_${host_arch}*" -name tally -type f | head -n1)
  [[ -n $bin && -x $bin ]] || die "no ${host_os}_${host_arch} tally binary in dist/"
  mkdir -p "$work/home"
  help=$(HOME="$work/home" "$bin" update --help 2>&1) || die "$bin update --help failed: $help"
  grep -qF "default: the build's default ($build_src)" <<<"$help" ||
    die "$bin does not report update source $build_src: $(printf '%s' "$help" | grep -F -- '--source' || true)"
  note "${bin#"$checkout"/} reports default: the build's default ($build_src)"

  # Stage what CI uploads as release-dist: the archives and checksums.txt.
  stage="$work/release"
  mkdir -m 700 "$stage" "$work/sign"
  cp "$dist"/*.tar.gz "$dist"/*.zip "$dist/checksums.txt" "$stage/"
  cp "$dist/checksums.txt" "$work/sign/"

  # -------------------------------------------------------------- 17 sign
  begin 17 "sign"
  [[ $(sha256 "$work/bin/sign") == "$signer_sha" ]] || die "the signer binary changed since step 12"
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

  # -------------------------------------------------------------- 18 verify
  # release/verify, as installs verify: release/*.pub only, plus the
  # throwaway key in a dry run.
  begin 18 "verify"
  [[ $(sha256 "$work/bin/verify") == "$verifier_sha" ]] || die "the verifier binary changed since step 12"
  verify_out=$(TALLY_EXTRA_TRUSTED_KEYS="$throwaway_pub" "$work/bin/verify" -version "$version" -dir "$stage") ||
    die "release/verify rejected the release (output above)"
  say "$verify_out"
  key_id=$(printf '%s\n' "$verify_out" | sed -n 's/.*signed by trusted key \([0-9A-F]*\).*/\1/p')
  checksums_sha=$(sha256 "$stage/checksums.txt")
  signature_sha=$(sha256 "$stage/checksums.txt.minisig")
  note "key ID                 ${key_id:-unknown}"
  note "checksums.txt          $checksums_sha"
  note "checksums.txt.minisig  $signature_sha"

  # -------------------------------------------------------------- 19 publish-check
  begin 19 "check the artifacts are the verified ones"
  if [[ $snapshot == 0 && $version != "${tag#v}" ]]; then die "version $version is not tag $tag"; fi
  if [[ -n $shim ]]; then
    mkdir -p "$work/shim"
    printf '#!/bin/sh\nexec shasum -a 256 "$@"\n' >"$work/shim/sha256sum"
    chmod 755 "$work/shim/sha256sum"
  fi
  publish_check "$work/upload.txt"
  files=()
  while IFS= read -r f; do files+=("$f"); done <"$work/upload.txt"
  [[ ${#files[@]} -eq 8 ]] || die "expected 8 files to upload, got ${#files[@]}"
  for f in "${files[@]}"; do
    printf '      %-48s %10s bytes\n' "$f" "$(wc -c <"$stage/$f" | tr -d ' ')"
  done
  if [[ -n $out_dir ]]; then
    mkdir -p "$out_dir"
    for f in "${files[@]}"; do cp "$stage/$f" "$out_dir/"; done
    note "copied to $out_dir"
  fi

  # -------------------------------------------------------------- 20 publish
  begin 20 "publish"
  if [[ $dry_run == 1 ]]; then
    local t=${tag:-<tag>} pre=""
    if [[ $version == *-* ]]; then pre=" --prerelease"; fi
    say "Would run, in the verified release directory:"
    say "  gh release create $t --draft --verify-tag --title $t --generate-notes --repo $repo$pre ${files[*]}"
    say "  gh release edit $t --draft=false --repo $repo"
    say ""
    say "DRY RUN OK: tally $version built ($([[ $snapshot == 1 ]] && echo snapshot || echo "release build of $tag")),"
    say "signed with a throwaway key, verified and publish-checked. Nothing was published."
    if [[ ${#would_fail[@]} -gt 0 ]]; then
      say ""
      say "NOT READY: a real run would stop at:"
      for w in "${would_fail[@]}"; do say "  $w"; done
    else
      say "READY (key file not checked in a dry run): every other precondition holds;"
      say "\`task release:local\` would publish $tag to $repo."
    fi
    return 0
  fi
  publish_release
}

# Run main only when executed, not when sourced (the tests source this file
# to call publish_release).
if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
  main "$@"
  exit $?
fi
