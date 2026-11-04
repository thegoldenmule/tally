# Releasing tally

This page covers how a signed release is built and published (PLAN.md §12.2, §12.4, §12.5), the one-time setup it needs, and what it does and does not protect against. It is the release procedure; docs/OPERATIONS.md links here.

**Current setup (v0.1.0):**
- The repository is **private**, on **GitHub Free**.
- **GitHub Actions is unavailable** (account billing), so every workflow fails before a runner starts. Releases are cut **locally** by the owner with `task release:local` (next section). The [pipeline](#pipeline) below is the path once Actions is available again.
- The release key lives on the owner's machine, at `~/.config/tally-release/minisign.key` by default. For the Actions path it is also a **repository secret**.
- The baked-in update source is **off**: installs do not check for updates until someone opts in (see [Turning updates on](#turning-updates-on)).
- The owner pushes the tag and runs the release. No agent ever reads the key or runs those commands.

## Cutting a release locally (current path: Actions unavailable)

`task release:local` runs `release/local.sh`, which does on one machine what `release.yml` and `release-pipeline.yml` do in separate jobs. It runs on macOS (bash 3.2) and Linux. It needs the pinned tools from `task setup` (GoReleaser, minisign), plus `gh` logged in as the owner, `pnpm` and `jq`.

### v0.1.0, step by step (the owner runs these)

1. Start from an up-to-date `main` with nothing uncommitted, and install the pinned tools:

   ```sh
   git switch main && git pull --ff-only
   task setup
   ```

2. Tag and push the tag:

   ```sh
   git tag -a v0.1.0 -m "tally v0.1.0"
   git push origin v0.1.0
   ```

   Pushing the tag also starts `release.yml` on GitHub. While billing is off it fails within seconds without getting a runner: no step runs, `sign`, `verify` and `publish` are skipped, and nothing is created (no draft release, no upload, no use of the secret). Ignore it. Do **not** re-run it once Actions works again: its `publish` job would only fail, because the release already exists.

3. Rehearse. The dry run builds the real `v0.1.0`, signs it with a throwaway key and verifies it, but never reads the release key and never publishes:

   ```sh
   task release:local -- --dry-run
   ```

   It must end with `READY (key file not checked in a dry run): every other precondition holds`. `NOT READY` lists each precondition a real run would stop at; fix those first.

4. Release. Before it publishes, the script shows the tag, version, repository, update source and the signing key's ID, and asks:

   ```sh
   task release:local
   ```

   Options: `--key <file>` (or `TALLY_RELEASE_KEY`) for a key elsewhere; `--update-source <src>` for a source other than `off` (a `TALLY_DEFAULT_UPDATE_SOURCE` in the shell is ignored); `--out <dir>` to keep a copy of the exact files that were uploaded; `--yes` to skip the confirmation. If the key is encrypted (made without `-W`), the script asks for its password at the sign step, on the terminal, like `minisign` does.

5. Verify a downloaded release, from the repository root:

   ```sh
   gh release download v0.1.0 --repo thegoldenmule/tally --dir /tmp/tally-v0.1.0
   minisign -Vm /tmp/tally-v0.1.0/checksums.txt -p release/minisign.pub
   (cd /tmp/tally-v0.1.0 && shasum -a 256 -c checksums.txt)
   go run ./release/verify -version 0.1.0 -dir /tmp/tally-v0.1.0
   ```

   `minisign` must print `Trusted comment: tally 0.1.0`, every `shasum` line must say `OK`, and `release/verify` (the verify job's full check) must print `6 archives match checksums.txt`. On a machine where tally is installed, `tally update --from-file /tmp/tally-v0.1.0/tally_0.1.0_<os>_<arch>.tar.gz` installs that archive the way an update would. It refuses one that does not verify; `checksums.txt` and its `.minisig` must sit next to it.

### What the script checks and does

Each step is numbered in the output. When step N fails, the script names it and exits with code 10+N; nothing is published. Steps 1-10 are preconditions, all checked before anything is built. The repository is always the `origin` remote's (a github.com URL).

| Step | What | CI counterpart |
|---|---|---|
| 1 tools | `git`, `go`, `gh`, `goreleaser`, `pnpm`, `jq`; the exact Go toolchain `go.mod` names (`GOTOOLCHAIN=go<version>`, as setup-go does), put first on `PATH`; GoReleaser at the version `Taskfile.yml` pins | setup action |
| 2 update source | `--update-source`, default `off`, with the build job's regex | build: Check the update source |
| 3 repository | `owner/name` from the configured `origin` URL (`https://github.com/…`, `git@github.com:…` or `ssh://git@github.com/…`), used as `REPO_OWNER`/`REPO_NAME` and for `gh` | `github.repository_owner` |
| 4 tag at HEAD | one annotated `vX.Y.Z` (or `vX.Y.Z-pre`) tag pointing at HEAD (or `--tag`) | the `v*` tag push |
| 5 clean tree | no changes, no untracked files, and no files marked assume-unchanged or skip-worktree (which `git status` does not show) | fresh checkout |
| 6 HEAD on origin/main | after `git fetch origin main`, HEAD is `origin/main` or an ancestor of it | |
| 7 tags match origin | `git fetch --tags origin` (no `--force`, so it refuses a local tag that differs); then every local `v*` tag, the release tag included, must be on `origin` with the same tag object | |
| 8 gh | `gh auth status` | the job token |
| 9 no release | `gh release view <tag>` finds nothing (a leftover draft counts) | `gh release create` refuses one |
| 10 release key | the key file exists and is readable; warns if group or world can read it; notes if it is encrypted. Real run only | sign: a missing key fails the run |
| 11 clean checkout | `git worktree add --detach <temp>/src <tag>` (HEAD for a snapshot), removed again on exit; `go mod verify` there checks the module cache against `go.sum` | build: checkout |
| 12 signer, verifier | `release/sign` and `release/verify` built from that checkout with the toolchain's absolute path, `GOTOOLCHAIN=local`, `-mod=readonly`, `-trimpath`, `CGO_ENABLED=0`, `GOENV=off` and fresh `GOCACHE`/`GOMODCACHE`, into a `0700` temp dir not on `PATH`, with a copy of `release/publish-check.sh`; all three hashed | sign, verify: Build the signer/verifier |
| 13 previous keys | the previous `v*` tag's `release/*.pub`, read with git before the key is read | sign: Previous release's public keys |
| 14 build | in the clean checkout: `pnpm -C ui install --frozen-lockfile`, then `goreleaser release --clean --skip=sign,publish` with `REPO_OWNER`, `REPO_NAME`, `TALLY_DEFAULT_UPDATE_SOURCE`, `GORELEASER_CURRENT_TAG`, `GOENV=off`, an empty `GOFLAGS`, `GOTOOLCHAIN=local` and a fresh `GOCACHE`, under `umask 022` | build: GoReleaser |
| 15 version | `dist/metadata.json`'s version equals the tag without the `v` | build: Release version |
| 16 update source | the host's binary reports the expected source in `tally update --help` (darwin on a Mac, where linux binaries do not run) | build: Check the baked-in update source (linux/amd64) |
| 17 sign | the archives and `checksums.txt` are copied to a `0700` temp dir; the signer (hash re-checked) signs a copy of `checksums.txt` with `-version`, `-prev-tag` and `-prev-keys`, under `umask 077` | sign: Sign checksums.txt |
| 18 verify | the verifier (hash re-checked) checks the signature and every archive, trusting `release/*.pub` only, and reports the signing key's ID | verify |
| 19 publish-check | the copy of `release/publish-check.sh` (hash re-checked) with the verified hashes; prints the 8 files | publish: Check the artifacts are the verified ones |
| 20 publish | the confirmation; then publish-check again with the same hashes, and the same 8 files, right before `gh release create <tag> --draft --verify-tag --title <tag> --generate-notes --repo <repo> [--prerelease] <files>` from the staged directory; then `gh release edit <tag> --draft=false` | publish: Publish the GitHub release |

**Dry run** (`--dry-run`) runs every step except publishing, with these differences:
- Precondition failures do not stop it. They are listed at the end (`NOT READY`), with the exit code a real run would have.
- With a usable tag and a clean tree it builds that release, with the version and update source of the real run. Otherwise it builds a snapshot with update source `off`.
- It never reads the release key: step 10 is skipped and `--key` is refused, so its `READY` line says the key file was not checked. Like the CI dry run, it generates a throwaway key with `release/throwawaykey` and trusts it through `TALLY_EXTRA_TRUSTED_KEYS` for the sign and verify steps only. It passes no previous tag to the signer.
- Step 7 fetches `origin`'s tags into the checkout, as a real run does.
- Step 20 prints the `gh` commands and the files it would upload.

`task release:local:test` runs the whole dry run (about a minute) in a throwaway clone of HEAD, tagged `v9.9.9`. Its `origin` is a github.com URL that git rewrites to a local bare repository (ssh is disabled, so nothing can reach GitHub), and a stub `gh` fails if anything but `auth status` or `release view` is called. `go test ./release` (part of `task test`) covers in throwaway repositories: each precondition failure; what the build's third-party code sees in its environment; a build that rewrites `local.sh` while it runs; and step 20 with a recording `gh` (the exact arguments, the upload directory, a declined confirmation, an archive swapped after the check).

**The key** reaches only the signer, as a file path (`-key`). It is never copied, printed, put on a command line or in an environment variable. At the start, the script removes these from the environment, so the build never sees them: `MINISIGN_PASSWORD`, `MINISIGN_SECRET_KEY`, `MINISIGN_KEY_FILE`, `TALLY_RELEASE_KEY`, `GH_TOKEN`, `GITHUB_TOKEN`, `TALLY_EXTRA_TRUSTED_KEYS`, `TALLY_DEFAULT_UPDATE_SOURCE` and `GOFLAGS`. `gh` gets the token back, and an encrypted key's password goes only into the signer's environment. The script turns off `bash -x` tracing (also when inherited through `SHELLOPTS`), so the password is never traced.

**What one machine cannot reproduce:** CI keeps the key on a runner that never runs build code. Locally, the UI build's dependency scripts, vite and GoReleaser's hooks run as the owner, on the machine that holds the key. Code running as the owner can read an unencrypted key file at any time, release or not. It can also watch for the password of an encrypted key, for example by leaving a process behind that reads the terminal or the signer's memory. One machine and one user cannot protect the key or its password from malicious build dependencies. If that matters, run the build as a separate user or in a VM, and sign with the key on a machine that never runs the build. What the script does narrow:
- `bash` parses the whole script before step 1, so a build that rewrites `release/local.sh` does not change what runs after it;
- the build runs in a fresh checkout of the tag, with verified modules, no go env file and no secrets or tokens;
- the signer, verifier and `publish-check.sh` are built or copied before any build code runs, and checked by hash before use;
- the upload is checked again right before it starts, after the confirmation;
- the signer still signs only a well-formed `checksums.txt` for the tag's version, with a key that `release/*.pub` trusts.

The Actions secret must stay passwordless, because `release.yml` passes no password.

## Pipeline

This is the release path once GitHub Actions is available. A pushed `v*` tag runs `.github/workflows/release.yml`. The three read-only jobs live in `.github/workflows/release-pipeline.yml`, a reusable workflow:

| Job | Runs | Holds | Permissions |
|---|---|---|---|
| `release / build` | checkout, `./.github/actions/setup` (Go, task, sqlc, staticcheck, Node, pnpm, UI deps), GoReleaser `--skip=sign,publish` (its before hook runs `task gen:check build:ui`) | nothing secret | `contents: read`; checkout credentials are not persisted |
| `release / sign` | a fresh runner: checkout, setup-go, download of `checksums.txt` only | the release key, for one step | `contents: read` |
| `release / verify` | a fresh runner: checkout, setup-go, download of the archives and the signature | nothing secret | `contents: read` |
| `publish` | a fresh runner: sparse checkout of `release/publish-check.sh`, artifact download, the preinstalled `gh` | a write token | `contents: write` |

`snapshot.yml` runs the same pipeline as a dry run on pull requests that touch packaging and on every push to `main`. The dry run adds a `publish-check` job that runs publish's checks.

**The sign job:**
- builds `release/sign` with `"$(go env GOROOT)/bin/go" build -trimpath`, `GOTOOLCHAIN=local`, `-mod=readonly` and fresh caches, into a directory not on `PATH`. The signer links only the standard library, `aead.dev/minisign` and `golang.org/x/crypto`, never `internal/update` and its dependency tree. `TestSignerDependencies` enforces this.
- reads the previous tag's `release/*.pub` with git **before** the key exists and passes it to the signer as a file (`-prev-keys`). The signer warns when that release would not trust the key (rotation slip).
- refuses to sign unless `checksums.txt` is exactly one `<sha256>  tally_<version>_<os>_<arch>.<ext>` line per release target (`release/internal/manifest`), and unless the key is in `release/*.pub`.
- signs the version reported by the build job, after checking it matches the tag (`v1.2.0` → `1.2.0`).
- writes the key into a `0700` temp directory under `umask 077`. The key is removed when that step exits and again in an `always()` step, and is never printed.
- **fails the run** when the key is missing or empty.

**The verify job** runs `release/verify`, which applies `internal/update`'s own checks (`update.VerifyArchive`) to every target, with `release/*.pub` as the only trusted keys. It outputs the SHA-256 of `checksums.txt` and `checksums.txt.minisig`.

**The publish job:**
- runs `release/publish-check.sh`, the same script the dry run's `publish-check` job runs. It checks that the two signed files have the hashes the verify job reported, that `checksums.txt` lists exactly the six archives of the version, and that every archive matches its checksum. It prints the upload list.
- runs `gh release create --draft --generate-notes` with exactly those files, then publishes the release. The release notes are generated by GitHub, not taken from the build job. Semver pre-releases (`v1.2.0-beta.1`) become GitHub pre-releases.
- **is untested until the first real tag.** The dry run covers everything up to and including publish's checks, but not `gh release create`/`edit`.

**The baked-in update source** (`internal/update.DefaultSource`):
- In a release build it comes from the `TALLY_UPDATE_SOURCE` repository variable. When the variable is unset or empty it is `off`.
- It is always `off` for snapshots, `task build`, and manual GoReleaser builds without `TALLY_DEFAULT_UPDATE_SOURCE`.
- The build job rejects malformed values and checks that the built linux/amd64 binary reports the expected source (`tally update --help`).
- `TestDefaultSourceLdflag` executes the ldflag template for these cases.

## One-time setup (GitHub Free, private repository)

Only the Actions path needs this; a local release needs only the key file on the owner's machine. These are commands **for the owner to run**. Never paste the key anywhere else.

1. Add the release key as a **repository secret**. From a clone, with `gh` logged in as the owner:

   ```sh
   gh secret set MINISIGN_SECRET_KEY < ~/.config/tally-release/minisign.key
   ```

   Or in the browser: **Settings → Secrets and variables → Actions → Secrets → New repository secret**. Set the name to `MINISIGN_SECRET_KEY` and the value to the full content of the passwordless minisign secret key file (§12.2).
2. Leave the variables `TALLY_UPDATE_SOURCE` and `TALLY_RELEASE_ENVIRONMENT` unset (**Settings → Secrets and variables → Actions → Variables**). That means updates are off and there is no environment.

Only `release.yml`, which runs on `v*` tags only, passes the secret to the pipeline. `snapshot.yml` and `ci.yml` never receive it.

**Residual risk of a repository secret:** any workflow on any branch can reference a repository secret. On a single-owner private repository, only the owner can push workflows, so in practice only the owner can read it. Adding a collaborator with write access gives them that ability too. Move to an environment (below) before that.

### Recommended on paid plans or public repositories: an environment

Environments with deployment rules are not available for private repositories on GitHub Free. Where they are available:

1. **Settings → Environments → New environment**, named `release`.
2. **Deployment branches and tags → Selected branches and tags → Add deployment branch or tag rule**: Ref type **Tag**, pattern `v*`.
3. Under **Environment secrets**, add `MINISIGN_SECRET_KEY`, then delete the repository secret of the same name.
4. Optional: **Required reviewers**, so a person approves every signing run.
5. Set the repository variable `TALLY_RELEASE_ENVIRONMENT` = `release`. The sign job then runs in that environment, and its secret takes precedence over a repository secret of the same name.
6. **Settings → Rules → Rulesets → New ruleset → New tag ruleset**, targeting `v*`: restrict creations, updates and deletions to maintainers. Whoever can push a `v*` tag can get a commit signed.

## Cutting a release with GitHub Actions

Once Actions is available. Until then, see [Cutting a release locally](#cutting-a-release-locally-current-path-actions-unavailable).

1. Add the repository secret (one-time setup above; the owner runs the command).
2. Confirm the dry run is green on `main`: the latest **Snapshot** run, with checks `packaging snapshot / build`, `/ sign`, `/ verify` and `/ publish-check`.
3. Tag and push (the owner runs it):

   ```sh
   git tag -a v0.1.0 -m "tally v0.1.0" && git push origin v0.1.0
   ```

4. Watch the **Release** run (**Actions → Release**): `release / build`, `release / sign`, `release / verify`, then `publish`. On a private repository the release is visible only to people with access to the repository.
5. Verify a downloaded release. Download one archive, `checksums.txt` and `checksums.txt.minisig` from the release page into one directory, then either:
   - with the minisign CLI and the committed public key:

     ```sh
     minisign -Vm checksums.txt -p release/minisign.pub
     ```

     It must print `Trusted comment: tally 0.1.0`. Then check the archive against `checksums.txt`: `shasum -a 256 -c checksums.txt --ignore-missing`.
   - or, on a machine where tally is installed, install the archive the same way an update would be installed: `tally update --from-file tally_0.1.0_<os>_<arch>.tar.gz` (with `checksums.txt` and its `.minisig` next to it). It refuses an archive that does not verify.

   With all six archives downloaded, `go run ./release/verify -version 0.1.0 -dir <dir>` from a checkout runs the verify job's full check.

**If a run fails:**
- A failure before `publish` changes nothing on GitHub: fix the problem, then **Re-run all jobs**.
- A missing key fails `release / sign` with "No release key".
- If `publish` failed after `gh release create`, delete the draft release first (**Releases → the draft → Delete**), because `gh release create` refuses a tag that already has a release.
- Re-running the workflow is better than signing by hand.

**Manual fallback:** when CI is unavailable, use [`task release:local`](#cutting-a-release-locally-current-path-actions-unavailable). It runs these steps with the pipeline's checks.

## Turning updates on

Installs can only fetch releases they can read. A private repository's releases need a GitHub token, so `off` is the only working default for v0.1.0. To turn updates on later, publish releases somewhere installs can read, then set the repository variable **Settings → Secrets and variables → Actions → Variables → New repository variable** `TALLY_UPDATE_SOURCE`:

- `github://<owner>/tally`, once this repository is public;
- `github://<owner>/<releases-repo>`, for a separate public repository that only holds releases. The publish job would then need a token for that repository; that is not implemented yet;
- `https://host/path/`, for a static host with the GoReleaser layout plus `releases.json` (G.md).

Only releases built after the variable is set carry the new default. Existing installs can switch with the `update.source` setting or `tally update --source`.

## Dry run

Locally, `task release:local -- --dry-run` rehearses the whole release on one machine ([above](#cutting-a-release-locally-current-path-actions-unavailable)). In CI, `snapshot.yml` calls `release-pipeline.yml` with `dry-run: true` and passes no secret. The dry run:
- builds a GoReleaser snapshot (`0.0.1-snapshot+<sha>`, update source `off`);
- signs it with a throwaway key generated in the sign job by `release/throwawaykey`;
- verifies it, trusting the throwaway key only through `TALLY_EXTRA_TRUSTED_KEYS`;
- runs publish's checks (`publish-check`).

It uses no environment and never references the release key. No shipped binary trusts the throwaway key: the `TestVerify` unit test shows that `release/verify` refuses such a signature without the extra key.

## Threat model

**What this protects against (security review finding M3):** third-party code in the build stealing the signing key. That code includes pnpm dependency scripts, vite and its plugins, tailwind, code generators and GoReleaser's hooks.

Before this change, the key file was written in the same job right after the UI build. Such code could leave a process waiting for the file, or plant a `go` in `$(go env GOPATH)/bin`, which was ahead of the toolchain on `PATH`, for GoReleaser's `go run ./release/sign` to execute. A stolen key signs updates that every install accepts, indefinitely. Now:
- the key exists only on a separate runner that runs no build code, no Node and no tool installs. GitHub-hosted runners are fresh VMs per job.
- the signer is built with the toolchain's absolute path. It links no third-party code beyond minisign and x/crypto, and runs no subprocess.
- the signer only signs a well-formed checksums file for the build's version, which must match the tag.
- the shared setup action puts `GOROOT/bin` ahead of `GOPATH/bin` as its last step. This is only PATH ordering, not a boundary: steps inside one job can write anywhere the runner user can, which is why the key is in a different job.

**Residual risks:**
- **A compromised build still produces a compromised release.** The signature means "built by this pipeline from this tag", not "free of malicious dependencies", because the build job's output is what gets signed. The key stays safe, though, so the next clean release fixes it and no update can be signed outside the pipeline. Closing this gap would take reproducible builds.
- **The sign job trusts GitHub's actions and infrastructure:**
  - `actions/checkout`, `actions/setup-go` and `actions/download-artifact`, all pinned by SHA;
  - the Go toolchain download;
  - the Go module proxy and checksum database for `aead.dev/minisign` and `golang.org/x/crypto`;
  - GitHub's runner image.
- **Who can read the key:**
  - With a repository secret, anyone who can push a workflow can read it. Today that is only the owner.
  - With the environment setup, that narrows to tag runs, optionally approved by a reviewer.
  - In both setups, anyone who can push a `v*` tag can get a commit signed.
- **Artifacts passed between jobs** could in principle be replaced by code holding the run's artifact token. The sign job checks what it signs, verify checks the signature and every archive, and publish checks that the bytes it uploads are the verified ones.
- **The key leaks anyway** (for example from a developer machine): rotate it (PLAN.md §12.2). Every `release/*.pub` is trusted by the binaries, so a rotation is one release that trusts both keys.
