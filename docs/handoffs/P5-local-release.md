# Handoff: P5-local-release (cut releases from the owner's machine)

## 1. Summary

GitHub Actions is unavailable (account billing), so the release pipeline cannot run. `task release:local` (`release/local.sh`) reproduces `release.yml` and `release-pipeline.yml` on one machine:
- 10 preconditions;
- a fresh `git worktree` checkout of the tag, with `go mod verify`;
- the signer and verifier, built the way the sign and verify jobs build them, before any build code runs;
- the GoReleaser build with the build job's flags and environment;
- `release/sign`, `release/verify` and `release/publish-check.sh`;
- after a confirmation and a second publish-check, the publish job's `gh release create --draft` followed by `gh release edit --draft=false`.

`--dry-run` does everything except publishing. It works without a tag (snapshot) and without the release key: it signs with a throwaway key, trusted for the verify step only through `TALLY_EXTRA_TRUSTED_KEYS`. docs/RELEASING.md opens with the owner's v0.1.0 commands.

Revised after an independent review of PR #34 (section 4, "Review fixes").

Owner commands for v0.1.0 (docs/RELEASING.md, "Cutting a release locally"):

```sh
git switch main && git pull --ff-only
task setup
git tag -a v0.1.0 -m "tally v0.1.0"
git push origin v0.1.0
task release:local -- --dry-run     # must end with "READY (key file not checked in a dry run)"
task release:local                  # shows tag, version, update source, key ID; asks before publishing
gh release download v0.1.0 --repo thegoldenmule/tally --dir /tmp/tally-v0.1.0
minisign -Vm /tmp/tally-v0.1.0/checksums.txt -p release/minisign.pub   # Trusted comment: tally 0.1.0
(cd /tmp/tally-v0.1.0 && shasum -a 256 -c checksums.txt)
go run ./release/verify -version 0.1.0 -dir /tmp/tally-v0.1.0
```

**Does a failed release.yml run do harm?** No. Today every job fails about 4 s after it is queued, without getting a runner (`ghx ci why run:41883147000`: "never got a runner ... before any step ran"). The tag push starts `release.yml`; its `pipeline / build` fails that way, so `sign`, `verify` and `publish` are skipped. No step runs, no draft release is created and the secret is never read. The one thing to avoid is re-running that run once Actions works again. Its `publish` would fail, because the release already exists, and its `sign` job would sign with the repository secret for nothing. The docs say not to re-run it.

## 2. Files changed

- `release/local.sh`: new. The release script (bash, macOS 3.2 and Linux).
- `release/local_test.go`: new, `!windows`. Five tests:
  - `TestLocalReleasePreconditions`;
  - `TestLocalReleaseBuildEnvironment`;
  - `TestLocalReleaseSelfModifyingBuild`;
  - `TestLocalReleasePublish`;
  - `TestLocalReleaseDryRun`, which needs `TALLY_RELEASE_LOCAL_E2E=1` and is run by `task release:local:test`.

  The other four are part of `task test` and take about 8 s.
- `Taskfile.yml`: `release:local` and `release:local:test`.
- `docs/RELEASING.md`: new top section with the owner's commands, a table of the 20 steps and their CI counterparts, the dry run, how the key is handled, and what one machine cannot protect. "Cutting a release (v0.1.0)" becomes "Cutting a release with GitHub Actions". The old manual fallback now points to `task release:local`.
- `docs/OPERATIONS.md`: the release-procedure summary names the local path first.
- `docs/handoffs/P5-local-release.md`: this file.

## 3. Commands run and results

After the review fixes:
- `go test ./release -count=1`: pass, about 8 s. It covers:
  - 18 precondition cases, each checking the exit code (10+step, or 2 for usage), the step name, that the stub `gh`/`goreleaser` recorded no write or build, and that no worktree is left behind: no tag; tag not at HEAD; lightweight tag; dirty tree; assume-unchanged file; HEAD not on origin/main; tag not pushed; an older local tag that differs from origin's; a local-only older tag; release exists; missing key file; bad update source; update source from the environment ignored; origin not on github.com; `--repo` refused; `--key` with `--dry-run`; all preconditions holding; encrypted-key detection.
  - The build environment: pnpm and goreleaser see none of `MINISIGN_PASSWORD`, `GH_TOKEN`, `GITHUB_TOKEN`, `MINISIGN_SECRET_KEY`, `TALLY_RELEASE_KEY`, `MINISIGN_KEY_FILE` or `TALLY_EXTRA_TRUSTED_KEYS`, and no sentinel value. They do see `GOENV=off`, an empty `GOFLAGS`, update source `off` (despite a sentinel in the environment), the repository and the tag, and they run in the fresh checkout.
  - A self-modifying build: the stub goreleaser rewrites the running `local.sh` in place, and the script still stops at step 15 as it should. As a control, I un-wrapped `main` (top-level statements, as in the first version) and ran the same test: it printed `HIJACKED` and exited 0.
  - `publish_release` with a recording `gh`:
    - confirmed: exact create and edit argv, uploaded from the stage, and a prompt that shows the version, update source and key ID;
    - pre-release with `--yes`: `--prerelease`, no prompt;
    - declined: exit 30, no `gh` call;
    - archive swapped after step 19: exit 30, no `gh` call.
- `task release:local:test`: pass, 72 s. Real GoReleaser build (fresh build cache) of a throwaway clone of HEAD, tagged `v9.9.9`. Its origin is a github.com URL rewritten to a local bare repository; the test checks the rewrite before pushing, and ssh is disabled. The update source is `github://example/tally-e2e`. The test checks:
  - `all modules verified`;
  - the host binary reports that source;
  - `verify` passes;
  - the signature verifies independently with the throwaway key and is refused by the shipped keys;
  - the 8 files are copied out;
  - the `gh release create` line is printed and the `READY (key file not checked in a dry run)` line appears;
  - no worktree is left behind, and the stub `gh` recorded no write.
- `task release:local -- --dry-run` on this worktree (untagged feature branch), with a guard `gh` that forwarded only `auth status` and `release view` to the real gh: exit 0.
  - It built a snapshot `0.0.1-snapshot+f918f00` with update source `off` in a temp worktree, signed it with throwaway key `8EFDD91F9093296C`, verified 6 archives and publish-checked 8 files.
  - It reported `NOT READY` for [4] no tag at HEAD and [6] HEAD not on origin/main, as expected on a feature branch.
  - The guard recorded no forbidden call, and no worktree was left behind.
- Local gate (`local-gate.sh`, the stand-in for CI, on macOS), after the review fixes: `PASS gen-check 2s`, `lint 6s`, `vet-cross 2s`, `test-ui 13s`, `test-go 30s` (release package 18 s under the gate's load), `e2e 25s`, `bench-hook 9s`, `lifecycle 8s`, `snapshot 13s`, `OVERALL PASS`. The first version's gate also passed. CI is unavailable (billing), so there is no `ghx ci wait` result.

## 4. Deviations and decisions

- **Bash, not Go.** The CI steps are bash already, and `publish-check.sh` is bash, so a bash script can follow them line by line. A Go orchestrator would have to be compiled with whatever `go` is on PATH before the pinned toolchain is resolved, and it would be one more program near the key. The only Go code that ever reads the key is still `release/sign`.
- **Signer and verifier built before the build** (step 12, before `pnpm install`/GoReleaser at step 14). They are built from the fresh checkout with their own fresh caches. Their SHA-256, and that of a copy of `publish-check.sh`, is re-checked right before each use.
- **Key passed by path, not copied.** CI writes `MINISIGN_SECRET_KEY` to a file because it only has the content. Locally the key already is a file, so the signer gets `-key <path>`. The script reads only the first 5 base64 characters of the key line, to tell encrypted (`RWRTY`, scrypt) from unencrypted (`RWQAA`). Those characters are fixed by the format, not secret.
- **Encrypted keys:** `release/sign` reads `MINISIGN_PASSWORD`. The script asks for it on `/dev/tty` with echo off at step 17 (or takes it from `MINISIGN_PASSWORD`, which it removes from the environment at the start). It sets the password only in the signer's environment. The documented key is passwordless (`-W`).
- **Toolchain:** `GOTOOLCHAIN=go<go.mod version> go env GOROOT`, the exact version setup-go would install. Its `bin` goes first on PATH, as the setup action does.
- **umask:** 022 for the build, so archive modes match a CI runner's. 077 for signing.
- **Dry run with a tag** builds the real release with the real update source (CI's dry run always builds a snapshot with `off`). Like CI, it passes no previous tag to the signer.
- **Extras:** a confirmation prompt before publishing (`--yes` skips it); `--out <dir>` keeps a copy of the uploaded files; a warning if the key file is group- or world-readable; dry-run precondition failures reported as `NOT READY` with the exit code a real run would have (the dry run itself exits 0).
- The tests create tags only in throwaway repositories whose `origin` rewrites to a local bare repository, never in this repository or on GitHub.

**Review fixes** (independent review of #34):
1. *Lazy script reading* (medium): the body is in functions and the last statement calls `main`, so bash parses the whole file before step 1. `TestLocalReleaseSelfModifyingBuild` covers it, with the control run described in section 3. RELEASING.md now says plainly that one machine cannot protect the key or its password from malicious build dependencies, and recommends a separate user or a VM if that matters. The claim that an encrypted key is safe is gone.
2. *Upload after an open-ended prompt* (medium-low): `publish_release` re-runs publish-check with the verified hashes, and requires the identical file list, after the confirmation and right before `gh release create`.
3. *Build in the owner's tree* (low): the build runs in `git worktree add --detach <work>/src <tag>` (HEAD for a snapshot), which is removed in the exit trap. It runs `pnpm install --frozen-lockfile` there and `go mod verify` first, with `GOENV=off`, `GOFLAGS=`, `GOTOOLCHAIN=local` and a fresh `GOCACHE` (a CI release uses no cache). It keeps the owner's verified module cache and pnpm store. Step 5 also refuses assume-unchanged and skip-worktree files.
4. *Update source* (low): the default is `off`. `TALLY_DEFAULT_UPDATE_SOURCE` in the environment is ignored (and unset); only `--update-source` changes it. The confirmation shows the tag, version, repository, update source, signing key ID (from `release/verify`'s output, a public key ID) and file count.
5. *Tags* (low): step 7 ("tags match origin") runs `git fetch --tags origin` without `--force`, so it refuses a local tag that differs. It then requires every local `v*` tag to be on origin with the same object.
6. `set +x` right after `set -euo pipefail`; this also clears an inherited `SHELLOPTS=xtrace`.
7. `--repo` is removed. The repository is always the configured `origin` URL's, which must be a github.com URL.
8. The tests listed in section 3. `MINISIGN_KEY_FILE` and `TALLY_RELEASE_KEY` are unset at the start too. The dry run's line is now `READY (key file not checked in a dry run): every other precondition holds`.

## 5. [verify] items

Resolved:
- The scripts run on macOS with the system bash 3.2. `/bin/bash` 3.2.57 is the only bash on this machine, so every run above used it.
- A failed `release.yml` run creates nothing (see section 1).

Not verifiable by an agent (the hard rules forbid it):
- The real run's steps 10, 17 and 20 with the real key: the key check, signing with the release key (the signer then gets no `TALLY_EXTRA_TRUSTED_KEYS`, so only `release/*.pub` is trusted), the password prompt for an encrypted key, the terminal confirmation, and `gh release create`/`edit` against GitHub. The dry run runs the same signer, verifier and publish-check binaries with a throwaway key. `TestLocalReleasePublish` runs step 20's function with a recording `gh` and a file in place of the terminal.
- `gh release view` on a draft release (step 9). gh documents that it finds drafts. Untested here, because no release exists.
- Linux: the script avoids macOS-only tools, but it ran only on macOS.

## 6. Open questions

- None blocking. If the owner wants the local key encrypted, the Actions secret would still need a passwordless copy later, because `release.yml` passes no password.

## 7. Suggested follow-ups

- Once Actions works again, delete or ignore the failed `Release` run for `v0.1.0` rather than re-running it.
- Consider a `release.yml` guard that skips `publish` when the release already exists, so a re-run after a local release does nothing.
- For stronger key isolation, sign on a machine (or user account) that never runs the build: copy only `checksums.txt` there, run `release/sign`, and bring the `.minisig` back. The script could grow a `--sign-only` mode for that.
