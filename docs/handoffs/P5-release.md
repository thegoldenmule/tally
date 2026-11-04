# Handoff: WP P5-release (release signing hardening, security finding M3)

Revision 2 adds the PR #27 review fixes and the v0.1.0 decisions: the repository stays private on GitHub Free, the default update source is off, and the owner adds the secret and pushes the tag. §8 lists what changed since revision 1.

## 1. Summary

The release key no longer shares a runner with third-party build code.

**Before:**
- `release.yml` ran `task gen:check build:ui` (pnpm, vite, plugins, tailwind) and then, in the same job, wrote `MINISIGN_SECRET_KEY` to a file and let GoReleaser run `go run ./release/sign`.
- Build code could leave a process waiting for the key file, or plant a `go` in `$(go env GOPATH)/bin`, which the setup action had put ahead of the toolchain on `PATH`.

**Now:**
- **`.github/workflows/release-pipeline.yml`** is a reusable workflow. All its jobs are read-only.
  - **build** has no secrets and does not persist checkout credentials.
    - Runs GoReleaser with `--skip=sign,publish`.
    - Checks that `TALLY_DEFAULT_UPDATE_SOURCE` is well formed and that the built linux/amd64 binary reports it.
    - Uploads `release-dist` (archives and `checksums.txt`) and `release-checksums` (`checksums.txt` only).
  - **sign** runs on a fresh runner with only checkout, setup-go and the artifact download: no node, pnpm, tool installs or Go cache.
    - Builds `release/sign` with `"$(go env GOROOT)/bin/go" build -trimpath`, using `GOTOOLCHAIN=local`, `-mod=readonly` and fresh caches, into a directory that is not on PATH.
    - Resolves the previous tag's `release/*.pub` with git before the key exists, and passes it as a file (`-prev-keys`).
    - Downloads only `checksums.txt`.
    - Writes the key into a 0700 directory under `umask 077`. A trap removes it, and an `always()` step removes it again.
    - A missing or empty key on a real tag **fails** the run.
    - It uses a GitHub environment only when `TALLY_RELEASE_ENVIRONMENT` is set.
  - **verify** runs on a fresh runner. `release/verify` runs `update.VerifyArchive` on every target, trusting only `release/*.pub`, and outputs the SHA-256 of `checksums.txt` and of the signature.
  - **publish-check** runs in the dry run only. It runs `release/publish-check.sh` exactly as publish does.
- **`release.yml`** is triggered by tags only.
  - It passes `secrets: MINISIGN_SECRET_KEY` explicitly, plus the `TALLY_RELEASE_ENVIRONMENT` and `TALLY_UPDATE_SOURCE` variables as inputs.
  - Its **publish** job is the only job with `contents: write`. It checks out only `release/publish-check.sh` and runs it (hashes against verify's outputs, the exact archive list, every archive's SHA-256). Then it runs `gh release create --draft --generate-notes` with that list, and publishes.
- **`snapshot.yml`** runs the pipeline with `dry-run: true` and passes no secret: a snapshot build, a throwaway key from `release/throwawaykey`, verify trusting it only through `TALLY_EXTRA_TRUSTED_KEYS`, then publish-check.
- **Signer:**
  - It links only the standard library, minisign and x/crypto, plus the stdlib-only `tally/release` packages (`TestSignerDependencies`). The duplicated helpers are pinned to `internal/update`'s by `TestMatchesUpdater`.
  - It refuses anything but the exact `checksums.txt` of the version (`release/internal/manifest`), and checks this before reading the key.
- **Update source:** `internal/update.DefaultSource` now comes from `TALLY_DEFAULT_UPDATE_SOURCE`, which the workflow feeds from the `TALLY_UPDATE_SOURCE` repository variable. Unset or empty means `off`, and snapshots are always `off`. It no longer comes from `REPO_OWNER`. `TestDefaultSourceLdflag` executes the template.
- **Setup action:** its last steps prepend `GOROOT/bin` and assert (on non-Windows) that `go` resolves to the toolchain.
- **`docs/RELEASING.md`** covers:
  - the pipeline and the threat model;
  - the GitHub Free private-repo setup (a repository secret, with the `gh secret set` command for the owner to run);
  - the environment path for paid plans or public repos;
  - the v0.1.0 steps and how to verify a downloaded release;
  - turning updates on;
  - the manual fallback.

## 2. Files changed

- New:
  - `.github/workflows/release-pipeline.yml`
  - `release/internal/manifest/{manifest.go,manifest_test.go}`
  - `release/verify/{main.go,main_test.go}`
  - `release/throwawaykey/{main.go,main_test.go}`
  - `release/publish-check.sh`
  - `release/publishcheck_test.go`
  - `docs/RELEASING.md`
  - `docs/handoffs/P5-release.md`
- Modified:
  - `.github/workflows/release.yml` (rewritten)
  - `.github/workflows/snapshot.yml` (calls the pipeline; new paths)
  - `.github/actions/setup/action.yml` (PATH order as the last step; `goroot` output)
  - `.github/ghx.json`: `packaging snapshot / build|sign|verify|publish-check` replace "packaging snapshot", and keySteps are added
  - `.goreleaser.yaml` (DefaultSource template and comments; `signs:` is kept for a manual release, and `TestGoreleaserLdflagsMatchModule` needs it)
  - `release/sign/{main.go,main_test.go}`

## 3. Commands run

| Command | Result |
|---|---|
| `go test ./release/... ./internal/update/` | pass |
| `go vet ./release/...`, `gofmt -l release` | clean |
| local dry-run equivalent (scratchpad `P5rel-e2e.sh`), on the current head | pass, see the list below |
| real-mode `goreleaser release --clean --skip=sign,publish` in a throwaway clone (local-only `v0.0.1-rc.1` tag, unreachable remote, nothing pushed, clone deleted) | pass, see the list below |
| `task check` (macOS, the macOS leg of CI) after merging origin/main | pass |
| `ghx doctor` | config valid |
| `ghx ci wait 27 --foreground` (revision 1) | green, exit 0 (13/13) |
| `ghx ci wait 27 --foreground` (revision 2) | exit 15 once, re-ran: green, exit 0 (14/14) at debe9b6. Snapshot run 41768729725: build 9m14s, sign 36s, verify 1m11s, publish-check 13s |

The local dry-run equivalent:
1. Builds a snapshot with `REPO_OWNER` set; the binary still reports `off`.
2. Signs with a throwaway key, passing `-prev-tag` and `-prev-keys release/minisign.pub` (it warns about the rotation slip as expected).
3. Runs `release/verify` (OK), then `minisign -V` (OK).
4. Runs `verify` without the extra key: refused.
5. Runs `release/publish-check.sh`: OK, and prints the 8 files to upload.

The real-mode build in the throwaway clone:
- With `REPO_OWNER=someone` and no `TALLY_DEFAULT_UPDATE_SOURCE`, the binary reports `off`.
- With `TALLY_DEFAULT_UPDATE_SOURCE=github://someone/tally-releases`, it reports that value.

Revision 1 dry run (run 41762964008) took 8m44s for build, 27s for sign and 1m37s for verify: 10m57s in total, against about 8m50s before. This applies only to packaging PRs.

Not run: actionlint. Running it via `go run` was refused by the local permission classifier.

## 4. Deviations from the brief

- **Reusable workflow.** GitHub checks nested job permissions statically, so a pipeline that included the `contents: write` publish job could not be called from the read-only snapshot workflow. The build, sign, verify and publish-check jobs live in `release-pipeline.yml`, and publish stays in `release.yml`. That is one extra workflow file.
- **Publish uses the preinstalled `gh`, with `--generate-notes`.** GoReleaser OSS cannot publish a prepared `dist/`, and the build job's `CHANGELOG.md` is no longer trusted (review M2).
- **The signer no longer imports `internal/update`.** I found this while reviewing what runs in the key-holding process.
- **No environment by default (review H3).** On GitHub Free private repositories, environments with deployment rules are unavailable. The primary path is a repository secret passed explicitly from `release.yml`. The environment path is opt-in through `TALLY_RELEASE_ENVIRONMENT`.

## 5. [verify] items

- Resolved:
  - Real-mode GoReleaser builds without `GITHUB_TOKEN`, and the update-source behaviour in both modes (§3).
  - The minisign CLI accepts the signer's output.
  - `environment: ''` is accepted, and the reusable-workflow check names match ghx.json (revision 1 CI).
- Remaining, which can only be tested on the first real tag:
  - the secret actually reaching the called workflow through `secrets:` (now passed explicitly, as GitHub's documentation requires);
  - `git describe` for the previous tag;
  - publish's `gh release create` and `gh release edit`;
  - the failure message for a missing key;
  - the precedence of an environment secret over the passed repository secret when `TALLY_RELEASE_ENVIRONMENT` is set. GitHub's documentation says the environment level wins; this is not observed.

## 6. Open questions

- PLAN.md §12.1 and §12.5 (the default source derived from `REPO_OWNER`; step 3 "repo Actions secret") and line 1028 (`snapshot.yml`) describe the old flow. They are orchestrator-owned. Suggested change: "§12.5: DefaultSource comes from the TALLY_UPDATE_SOURCE repository variable, off when unset (docs/RELEASING.md)".
- The separate public releases repository option (`github://<owner>/<releases-repo>`) would need a token for that repository in the publish job. It is documented as not implemented.

## 7. Suggested follow-ups

- Owner, for v0.1.0: `gh secret set MINISIGN_SECRET_KEY < ~/.config/tally-release/minisign.key`, confirm Snapshot is green on main, then `git tag -a v0.1.0 -m "tally v0.1.0" && git push origin v0.1.0`.
- WP P5-docs: link docs/RELEASING.md from docs/OPERATIONS.md.
- Reproducible builds, to close the "compromised build is signed" residual risk.
- Dependabot for the SHA-pinned actions.
- Cut about 2 minutes from the dry run with a restore-only Go cache for dry-run verify.

## 8. Revision 2: PR #27 review fixes

| Item | Fix |
|---|---|
| H1, the secret not reaching the reusable workflow | `on.workflow_call.secrets.MINISIGN_SECRET_KEY` (`required: false`) is declared, and only `release.yml` passes it explicitly; `snapshot.yml` passes nothing. A missing or empty key on a real tag exits 1 with "No release key". The old notice-and-skip path and the `signed` output are removed. |
| H2, the update source following the owner | The DefaultSource ldflag reads only `TALLY_DEFAULT_UPDATE_SOURCE` (from `vars.TALLY_UPDATE_SOURCE`), defaulting to `off`. `REPO_OWNER` feeds only GoReleaser's release section. Covered by `TestDefaultSourceLdflag`, by the build job's format check and binary check, and by the real-mode clone build. `task build` and manual builds stay `off`, and RELEASING.md documents turning updates on. |
| H3, GitHub Free private repo | RELEASING.md's primary path is a repository secret, with the click-path and the `gh secret set` command for the owner, plus the residual risk. The environment path is documented for paid or public repos and switched on by `TALLY_RELEASE_ENVIRONMENT`; with the variable unset there is no environment. |
| M1, publish checks untested | `release/publish-check.sh` (with `TestPublishCheck`) runs in publish and in the dry-run `publish-check` job, which does no gh writes. RELEASING.md notes that the first real tag is the first live test of `gh release create`/`edit`. |
| M2, unverified CHANGELOG.md | `CHANGELOG.md` is no longer uploaded; notes come from `gh release create --generate-notes`. |
| L1, PATH order | Moved to the last steps of the setup action. The comment now says it is ordering only, not a boundary inside a job. |
| L2, git while the key is in memory | Done: the previous keys are resolved before the key is written, and the signer reads them with `-prev-keys <file>`. |
| L3, wording | Done: "signs the version reported by the build job, after checking it matches the tag", and "`TestVerify` unit test". |
