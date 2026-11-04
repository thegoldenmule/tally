# Handoff: WP P5-release (release signing hardening, security finding M3)

## 1. Summary

The release key no longer shares a runner with third-party build code.

- **Before:** `release.yml` ran `task gen:check build:ui` (pnpm, vite, plugins, tailwind) and then, in the same job, wrote `MINISIGN_SECRET_KEY` to `$RUNNER_TEMP/minisign.key` and let GoReleaser run `go run ./release/sign`. Build code could leave an orphan process waiting for the key file, or plant a `go` in `$(go env GOPATH)/bin`, which the setup action had put ahead of the toolchain on `PATH`.
- **Now:** `.github/workflows/release-pipeline.yml` is a reusable workflow with three read-only jobs:
  - **build**: no secrets, checkout credentials not persisted, GoReleaser `--skip=sign,publish`. It uploads the archives, `checksums.txt` and `CHANGELOG.md` (`release-dist`), plus `checksums.txt` on its own (`release-checksums`).
  - **sign**: a fresh runner with checkout, setup-go and download-artifact, and nothing else. No node, pnpm, tool installs or Go cache.
    - Builds `release/sign` with `"$(go env GOROOT)/bin/go" build -trimpath`, using `GOTOOLCHAIN=local`, `-mod=readonly`, fresh caches, and an output dir that is not on `PATH`.
    - Downloads only `checksums.txt`.
    - Takes the version from the tag.
    - Writes the key into a 0700 dir under `umask 077`. The key is removed by a trap in that step and again by an `always()` step.
    - The key comes from the `release` **environment** (in a dry run there is no environment and no secret reference).
  - **verify**: a fresh runner. `release/verify` runs `update.VerifyArchive` for every target with only `release/*.pub` trusted, and outputs the SHA-256 of `checksums.txt` and of the signature.
- **`release.yml`** (tags only) calls the pipeline, then runs **publish**, the only job with `contents: write`. It runs no repository code: it downloads the artifacts, checks them against verify's hashes and `sha256sum -c checksums.txt`, then runs `gh release create --draft`, uploads exactly the listed files and publishes. Semver pre-releases become GitHub pre-releases. With no key in the environment, sign leaves a notice and verify and publish are skipped.
- **`snapshot.yml`** calls the same pipeline with `dry-run: true`: a snapshot build, a throwaway key from `release/throwawaykey`, and verify trusting it only through `TALLY_EXTRA_TRUSTED_KEYS`. Every packaging PR and every push to main exercises build → sign → verify.
- **Signer hardening:**
  - `release/sign` no longer imports `tally/internal/update`. That package pulls in go-selfupdate, gitea, gitlab and other SDKs, whose `init` code would run in the process holding the key. The signer now links only the stdlib, `aead.dev/minisign`, `golang.org/x/crypto` and the stdlib-only `tally/release` packages. `TestSignerDependencies` enforces this, and `TestMatchesUpdater` keeps the duplicated helpers equal to the updater's.
  - It refuses to sign anything but the exact `checksums.txt` of `-version` (`release/internal/manifest`: one well-formed line per target, nothing else). This check runs before the key is read.
- **Setup action:** `GOROOT/bin` is prepended after `GOPATH/bin`, so the toolchain wins. A non-Windows step asserts that `command -v go` is the toolchain.
- **Docs:** `docs/RELEASING.md` covers the pipeline, the one-time environment setup, the release procedure, the manual fallback, the dry run and the threat model.

## 2. Files changed

- New:
  - `.github/workflows/release-pipeline.yml`
  - `release/internal/manifest/{manifest.go,manifest_test.go}`
  - `release/verify/{main.go,main_test.go}`
  - `release/throwawaykey/{main.go,main_test.go}`
  - `docs/RELEASING.md`
  - `docs/handoffs/P5-release.md`
- Modified:
  - `.github/workflows/release.yml` (rewritten)
  - `.github/workflows/snapshot.yml` (now calls the pipeline; paths now include `release.yml` and `release-pipeline.yml`)
  - `.github/actions/setup/action.yml` (PATH order, plus the `goroot` output)
  - `.github/ghx.json`: "packaging snapshot" is replaced by `packaging snapshot / build|sign|verify` with the new paths, and two keySteps are added
  - `.goreleaser.yaml` (comments only; the `signs:` block stays for a manual release, and `TestGoreleaserLdflagsMatchModule` requires it)
  - `release/sign/{main.go,main_test.go}`

## 3. Commands run

| Command | Result |
|---|---|
| `go test ./release/...` | pass (manifest, sign, verify, throwawaykey) |
| `go test ./internal/update/ -run TestGoreleaserLdflagsMatchModule` | pass (`signs:` block kept) |
| `goreleaser release --snapshot --clean --skip=sign` (local) | OK, 6 archives + checksums |
| `goreleaser release --clean --skip=sign,publish` in a throwaway clone with a local-only `v0.0.1-rc.1` tag, no token, unreachable remote | OK; `dist/CHANGELOG.md` and `metadata.json` (`version` 0.0.1-rc.1) written |
| local e2e: `throwawaykey` → `sign` → `verify` → `minisign -V` over the snapshot dist; `verify` without the extra key | signed and verified; minisign CLI accepts it; refused (`signed by an untrusted key`) without the extra key |
| `task check` (macOS, the macOS leg of CI), before and after the rebase on origin/main | pass |
| `ghx doctor` | config valid |
| `ghx ci wait 27 --foreground` | exit 15 once (not settled yet, re-ran), then **green, exit 0**: 13/13 checks pass |

Snapshot dry run on the PR (run 41762964008), all green:
- `packaging snapshot / build` took 8m44s. The goreleaser snapshot is the same as before.
- `packaging snapshot / sign` took 27s. The log shows the signer's deps are only `aead.dev/minisign`, `golang.org/x/crypto` and `golang.org/x/sys`, plus `MINISIGN_SECRET_KEY:` empty, `Dry run: signing with throwaway public key …` and `sign: … signed with key 80D0DA810CC6E190 for tally 0.0.1-snapshot+afe89cc`.
- `packaging snapshot / verify` took 1m37s, 77s of which is compiling `release/verify` and the `internal/update` tree uncached. It printed `verify: tally 0.0.1-snapshot+afe89cc: 6 archives match checksums.txt, signed by trusted key 80D0DA810CC6E190`.
- The whole Snapshot run took 10m57s, against about 8m50s for recent runs. This only affects PRs that touch packaging paths; normal PR CI is unchanged.

Not run: `actionlint`. Running it via `go run …@v1.7.7` was refused by the local permission classifier, so the workflows are validated by YAML parsing and by this PR's CI.

## 4. Deviations from the brief

- **Reusable workflow instead of three jobs in `release.yml`.** The dry run has to run the same job definitions on PRs, and a reusable workflow that contained the `contents: write` publish job could not be called from the read-only snapshot workflow, because GitHub checks nested job permissions statically. So build, sign and verify (all read-only) live in `release-pipeline.yml`, and publish stays in `release.yml`. This adds one workflow file next to the owned ones.
- **Verify is its own job.** It runs in both modes, so the dry run covers it. Publish then checks that the bytes it uploads hash to what verify verified, instead of rebuilding a verifier. Publish runs no repository code.
- **Publishing uses the preinstalled `gh` CLI**, not GoReleaser. GoReleaser OSS has no "publish a prepared dist" mode, and rebuilding would change the binaries (the date ldflag).
- **Signer no longer imports `internal/update`.** The brief didn't ask for this; I found it while reviewing what runs in the key-holding process.
- **Environment `release`.** The secret must move from a repository secret to an environment secret, restricted to `v*` tags. A repository secret is ignored, because reusable workflows do not receive it. This is documented as a one-time setup step that replaces PLAN.md §12.5 step 3.

## 5. [verify] items

- Resolved:
  - A real-mode `goreleaser release --clean --skip=sign,publish` works without `GITHUB_TOKEN` and writes `dist/CHANGELOG.md` and `metadata.json` with `version` = tag without `v`. Checked in a throwaway local clone with a local-only tag and no reachable remote. Nothing was pushed.
  - aead minisign output from the new signer verifies with the minisign CLI (`minisign -V`).
  - `environment: ''` (no environment) for the dry run is accepted. The reusable-workflow check names `packaging snapshot / build|sign|verify` match ghx.json. The GOROOT-first PATH assertion passes in every CI job on ubuntu. All of this was exercised by this PR's CI (see §3).
- Remaining (cannot run without a tag and the real key):
  - the tag path: the `release` environment with secret access from the called workflow, `prev-tag` via `git describe`, and publish's `gh release create/edit`;
  - the "no key" notice path on a real tag.

## 6. Open questions

- PLAN.md §12.4 and §12.5 step 3, and PLAN.md line 1028 (snapshot.yml description), still describe the old flow. They are orchestrator-owned; suggested replacement text: "§12.5 step 3: create the `release` environment and add `MINISIGN_SECRET_KEY` there (docs/RELEASING.md)".
- Should the `release` environment require a reviewer? I recommend it; it's documented as optional.

## 7. Suggested follow-ups

- Create the `release` environment (tag rule `v*`, secret, optional reviewers) and a `v*` tag ruleset before the first release.
- Move the content of docs/RELEASING.md into docs/OPERATIONS.md when that file exists.
- Reproducible builds (or a second independent build compared before signing) would close the residual risk that a compromised build dependency produces a malicious but correctly signed release.
- Consider pinning `actions/upload-artifact`/`download-artifact` updates through Dependabot along with the other SHA pins.
- The dry run adds about 2 min to packaging PRs, mostly the uncached verifier build. That could be cut by restoring the lint job's Go cache in the verify job for dry runs only (a release should stay uncached), at the cost of the dry run diverging slightly from the release.
