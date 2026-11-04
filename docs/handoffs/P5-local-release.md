# Handoff: P5-local-release (cut releases from the owner's machine)

## 1. Summary

GitHub Actions is unavailable (account billing), so the release pipeline cannot run. `task release:local` (`release/local.sh`) reproduces `release.yml` and `release-pipeline.yml` on one machine: 10 preconditions, then the signer and verifier built the way the sign and verify jobs build them, the GoReleaser build with the build job's flags and environment, `release/sign`, `release/verify`, `release/publish-check.sh`, and the publish job's `gh release create --draft` followed by `gh release edit --draft=false`. `--dry-run` does everything except publishing. It works without a tag (snapshot) and without the release key: it signs with a throwaway key, trusted for the verify step only through `TALLY_EXTRA_TRUSTED_KEYS`. docs/RELEASING.md opens with the owner's v0.1.0 commands.

Owner commands for v0.1.0 (docs/RELEASING.md, "Cutting a release locally"):

```sh
git switch main && git pull --ff-only
task setup
git tag -a v0.1.0 -m "tally v0.1.0"
git push origin v0.1.0
task release:local -- --dry-run     # must end with "READY: every precondition holds"
task release:local                  # asks before publishing
gh release download v0.1.0 --repo thegoldenmule/tally --dir /tmp/tally-v0.1.0
minisign -Vm /tmp/tally-v0.1.0/checksums.txt -p release/minisign.pub   # Trusted comment: tally 0.1.0
(cd /tmp/tally-v0.1.0 && shasum -a 256 -c checksums.txt)
go run ./release/verify -version 0.1.0 -dir /tmp/tally-v0.1.0
```

**Does a failed release.yml run do harm?** No. Today every job fails about 4 s after it is queued, without getting a runner (`ghx ci why run:41883147000`: "never got a runner ... before any step ran"). The tag push starts `release.yml`; its `pipeline / build` fails that way, so `sign`, `verify` and `publish` are skipped. No step runs, no draft release is created and the secret is never read. The one thing to avoid is re-running that run once Actions works again. Its `publish` would fail, because the release already exists, and its `sign` job would sign with the repository secret for nothing. The docs say not to re-run it.

## 2. Files changed

- `release/local.sh`: new. The release script (bash, macOS 3.2 and Linux).
- `release/local_test.go`: new. `TestLocalReleasePreconditions` (fast, part of `task test`) and `TestLocalReleaseDryRun` (needs `TALLY_RELEASE_LOCAL_E2E=1`, run by `task release:local:test`).
- `Taskfile.yml`: `release:local` and `release:local:test`.
- `docs/RELEASING.md`: new top section with the owner's commands, a table of the steps and their CI counterparts, the dry run, how the key is handled, and what one machine cannot reproduce. "Cutting a release (v0.1.0)" becomes "Cutting a release with GitHub Actions". The old manual fallback now points to `task release:local`.
- `docs/OPERATIONS.md`: the release-procedure summary names the local path first.
- `docs/handoffs/P5-local-release.md`: this file.

## 3. Commands run and results

- `go test ./release -count=1`: pass, about 3 s. This includes 13 precondition cases running in parallel: no tag, tag not at HEAD, lightweight tag, dirty tree (untracked file), HEAD not on origin/main, tag not pushed, release exists, missing key file, bad update source, two usage errors, all preconditions holding, and encrypted-key detection. Each checks the exit code (10+step, or 2 for usage), that the step is named, and that the stub `gh` and stub `goreleaser` recorded no write or build.
- `task release:local:test`: pass, 44 s. Real GoReleaser build of a throwaway clone of HEAD, tagged `v9.9.9`, with a local bare `origin` and update source `github://example/tally-e2e`. The test checks that the host binary reports that source, that `verify` passes, that the signature verifies independently with the throwaway key and is refused by the shipped keys, that the 8 files are copied out, that the `gh release create` line is printed, that `READY` is printed and that the stub `gh` recorded no write.
- `task release:local -- --dry-run` on this worktree (untagged feature branch), with a guard `gh` that forwarded only `auth status` and `release view` to the real gh: exit 0. It built a snapshot `0.0.1-snapshot+fd3d63a` with update source `off`, signed it with throwaway key `1D3083F65F156E8B`, verified 6 archives and publish-checked 8 files. It reported `NOT READY` for [4] no tag at HEAD and [6] HEAD not on origin/main, as expected on a feature branch. The guard recorded no forbidden call.
- Local gate (`local-gate.sh`, the stand-in for CI, on macOS): `PASS gen-check 3s`, `lint 8s`, `vet-cross 3s`, `test-ui 13s`, `test-go 27s`, `e2e 26s`, `bench-hook 8s`, `lifecycle 9s`, `snapshot 11s`, `OVERALL PASS`. CI is unavailable (billing), so there is no `ghx ci wait` result.

## 4. Deviations and decisions

- **Bash, not Go.** The CI steps are bash already, and `publish-check.sh` is bash. A bash script can follow them line by line. A Go orchestrator would have to be compiled with whatever `go` is on PATH before the pinned toolchain is resolved, and it would be one more program near the key. The only Go code that ever reads the key is still `release/sign`.
- **Signer and verifier built before the build** (step 11, before `pnpm install`/GoReleaser at step 13). On one machine there is no job boundary, so they are built from clean inputs before any third-party build code runs, and their SHA-256 is re-checked right before use. They share one fresh `GOCACHE`/`GOMODCACHE` in the run's 0700 temp dir; CI uses one per job.
- **Key passed by path, not copied.** CI writes `MINISIGN_SECRET_KEY` to a file because it only has the content. Locally the key already is a file, so the signer gets `-key <path>` and nothing copies it. The script itself reads only the first 5 base64 characters of the key line, to tell whether it is encrypted (`RWRTY`, scrypt) or not (`RWQAA`). Those characters are fixed by the format, not secret.
- **Encrypted keys:** `release/sign` reads `MINISIGN_PASSWORD`. The script asks for it on `/dev/tty` with echo off at step 16 (or takes it from `MINISIGN_PASSWORD`, which it removes from the environment at the start) and sets it only in the signer's environment. The documented key is passwordless (`-W`), so this path is the exception.
- **Environment stripped:** `MINISIGN_PASSWORD`, `MINISIGN_SECRET_KEY`, `GH_TOKEN`, `GITHUB_TOKEN`, `TALLY_EXTRA_TRUSTED_KEYS` and `GOFLAGS` are unset at the start. CI's build job has none of them. A stray `TALLY_EXTRA_TRUSTED_KEYS` would otherwise be baked into the binaries by the ldflags.
- **Toolchain:** `GOTOOLCHAIN=go<go.mod version> go env GOROOT`, the exact version setup-go would install. Its `bin` goes first on PATH, as the setup action does.
- **umask:** 022 for the build, so archive modes match a CI runner's even if the owner's umask is 077. 077 for signing.
- **Dry run with a tag** builds the real release, with the real update source. CI's dry run always builds a snapshot with `off`; locally the dry run is a rehearsal of the tagged run. Like CI, it passes no previous tag to the signer.
- **Extras:** a confirmation prompt before publishing (`--yes` skips it); `--out <dir>` keeps a copy of the uploaded files; a warning if the key file is group- or world-readable; dry-run precondition failures reported as `NOT READY` with the exit code a real run would have (the dry run itself exits 0).
- The precondition tests and the e2e test create tags only in throwaway repositories whose `origin` is a local bare repository, never in this repository or on GitHub.

## 5. [verify] items

Resolved:
- The dry run works on macOS with the system bash 3.2 (`/bin/bash -n`, and every run above used `bash` from PATH, which is `/bin/bash` 3.2 here).
- A failed `release.yml` run creates nothing (see section 1).

Not verifiable by an agent (the hard rules forbid it):
- The real run's steps 10, 16 and 19 with the real key: the key check, signing with the release key (the signer then gets no `TALLY_EXTRA_TRUSTED_KEYS`, so only `release/*.pub` is trusted), the password prompt for an encrypted key, the confirmation prompt, and `gh release create`/`edit` against GitHub. The dry run runs the same signer, verifier and publish-check binaries with a throwaway key.
- `gh release view` on a draft release (step 9). gh documents that it finds drafts. Untested here, because no release exists.
- Linux: the script avoids macOS-only tools, but it ran only on macOS.

## 6. Open questions

- None blocking. If the owner wants the local key encrypted, the Actions secret would still need a passwordless copy later, because `release.yml` passes no password.

## 7. Suggested follow-ups

- Once Actions works again, delete or ignore the failed `Release` run for `v0.1.0` rather than re-running it.
- Consider a `release.yml` guard that skips `publish` when the release already exists, so a re-run after a local release is a no-op.
