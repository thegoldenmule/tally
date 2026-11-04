# Releasing tally

How a signed release is built and published (PLAN.md §12.2, §12.4, §12.5),
the one-time repository setup it needs, and what it does and does not
protect against. Release procedure for docs/OPERATIONS.md.

## Pipeline

A pushed `v*` tag runs `.github/workflows/release.yml`:

| Job | Runs | Holds | Permissions |
|---|---|---|---|
| `release / build` | checkout, `./.github/actions/setup` (Go, task, sqlc, staticcheck, Node, pnpm, UI deps), GoReleaser with `--skip=sign,publish` (its before hook runs `task gen:check build:ui`) | nothing secret | `contents: read`, checkout credentials not persisted |
| `release / sign` | a fresh runner: checkout, setup-go, download of `checksums.txt` only | the release key, for one step | `contents: read`, environment `release` |
| `release / verify` | a fresh runner: checkout, setup-go, download of the archives and the signature | nothing secret | `contents: read` |
| `publish` | a fresh runner: artifact download, `sha256sum`, the preinstalled `gh` | a write token | `contents: write` |

The three read-only jobs live in `.github/workflows/release-pipeline.yml`
(a reusable workflow). `snapshot.yml` runs the same file as a dry run on
pull requests that touch packaging and on pushes to `main`.

The sign job:
- builds `release/sign` with `"$(go env GOROOT)/bin/go" build -trimpath`,
  with `GOTOOLCHAIN=local`, `-mod=readonly`, fresh caches, into a directory
  not on `PATH`. The signer links only the standard library,
  `aead.dev/minisign` and `golang.org/x/crypto` (`TestSignerDependencies`),
  not `internal/update` and its dependency tree;
- refuses to sign unless `checksums.txt` is exactly one
  `<sha256>  tally_<version>_<os>_<arch>.<ext>` line per release target
  (`release/internal/manifest`), and unless the key is in `release/*.pub`;
- takes the version from the tag, not from the build job (it only checks
  that the build agrees);
- writes the key into a `0700` temp directory under `umask 077`, removes it
  on exit of that step and again in an `always()` step, and never prints it.

The verify job runs `release/verify`: `internal/update`'s own checks
(`update.VerifyArchive`) for every target, with `release/*.pub` as the only
trusted keys. It outputs the SHA-256 of `checksums.txt` and
`checksums.txt.minisig`. The publish job runs no repository code: it checks
the downloaded files against those hashes and against `checksums.txt`,
creates a **draft** release with every asset, then publishes it. Semver
pre-releases (`v1.2.0-beta.1`) become GitHub pre-releases.

Until the `release` environment has `MINISIGN_SECRET_KEY`, the sign job
leaves a notice, `signed` is false, and verify and publish are skipped:
nothing unsigned is ever published.

## One-time setup

Do this before the first release (it replaces PLAN.md §12.5 step 3):

1. **Settings → Environments → New environment** `release`.
2. **Deployment branches and tags:** "Selected branches and tags", add a
   **tag** rule `v*`. Only tag runs can then deploy to it, so a workflow on
   a branch or a pull request cannot read its secret.
3. **Environment secrets:** add `MINISIGN_SECRET_KEY` = the full content of
   the passwordless minisign secret key file (§12.2). Keep it **only** in
   the environment: delete any repository-level `MINISIGN_SECRET_KEY`
   (repository secrets are not passed to the reusable pipeline, so one would
   be ignored anyway, but it would still be readable by any workflow).
4. Optional, recommended: **Required reviewers** on the environment, so a
   person approves every signing run.
5. **Settings → Rules → Rulesets → New tag ruleset** for `v*`: restrict
   creation, update and deletion to maintainers. Whoever can push a `v*`
   tag can get a commit signed.

## Cutting a release

1. `main` is green, including `Snapshot` (`packaging snapshot / build`,
   `/ sign`, `/ verify`: the dry run of this exact pipeline).
2. Tag the commit and push the tag: `git tag v1.2.0 <sha>`, then
   `git push origin v1.2.0`.
3. Watch the **Release** run. With required reviewers, approve the
   `release` deployment when the sign job asks.
4. The release appears with six archives, `checksums.txt` and
   `checksums.txt.minisig`.

If a run fails after `gh release create`, delete the draft release before
re-running the failed jobs (`gh release create` refuses an existing tag
release). Prefer re-running the workflow to signing by hand.

**Manual fallback** (a trusted machine only, e.g. CI unavailable): from a
clean checkout of the tag, `goreleaser release --clean --skip=sign,publish`,
then `go run ./release/sign -key <key file> -version <x.y.z> -prev-tag
<previous tag> -m dist/checksums.txt -x dist/checksums.txt.minisig`, then
`go run ./release/verify -version <x.y.z> -dir dist`, then upload the
archives, `checksums.txt` and the signature to a GitHub release.

## Dry run

`snapshot.yml` calls `release-pipeline.yml` with `dry-run: true`: a
GoReleaser snapshot (`0.0.1-snapshot+<sha>`), a throwaway key generated in
the sign job by `release/throwawaykey`, and verification that trusts that
key only through `TALLY_EXTRA_TRUSTED_KEYS`. The dry run uses no
environment and never references the release key; no shipped binary trusts
the throwaway key, and the verify step checks that the release itself would
not (`TestVerify`). Locally, `release/verify` and `release/sign` can be run
the same way against a `task release:snapshot` output.

## Threat model

**Protected against (security review finding M3):** third-party code in the
build (pnpm dependency scripts, vite and its plugins, tailwind, code
generators, GoReleaser's hooks) stealing the signing key. Before this
change the key file was written in the same job right after the UI build,
so such code could leave a process waiting for the file, or plant a `go` in
`$(go env GOPATH)/bin`, which was ahead of the toolchain on `PATH`, that
GoReleaser's `go run ./release/sign` would then execute. A stolen key signs
updates that every install accepts, indefinitely. Now:
- the key exists only on a separate runner (GitHub-hosted runners are
  fresh VMs per job) that runs no build code, no Node and no tool installs;
- the signer is built with the toolchain's absolute path and links no
  third-party code beyond minisign and x/crypto;
- the signer only signs a well-formed checksums file of the tagged version;
- the shared setup action puts `GOROOT/bin` back ahead of `GOPATH/bin`
  (defense in depth for every CI job).

**Residual risks:**
- **A compromised build still produces a compromised release.** The
  signature says "built by this pipeline from this tag", not "free of
  malicious dependencies": the build job's output is what gets signed. The
  key, though, stays safe, so the next clean release fixes it and no
  off-pipeline update can be signed. Reproducible builds would be needed to
  close this.
- **The sign job trusts GitHub's actions** (`actions/checkout`,
  `actions/setup-go`, `actions/download-artifact`, all pinned by SHA), the
  Go toolchain download, the Go module proxy and sum database for
  `aead.dev/minisign` and `golang.org/x/crypto`, and GitHub's runner image.
- **Anyone who can push a `v*` tag or edit workflows on a tag** can get a
  commit signed. The environment's tag rule, a tag ruleset and required
  reviewers limit who that is.
- **Artifacts between jobs** could in principle be replaced by code holding
  the run's artifact token. The sign job checks what it signs; verify
  checks the signature and every archive; publish checks the bytes it
  uploads are the verified ones.
- **A key leaked anyway** (for example from a developer machine): rotate
  (PLAN.md §12.2). Every `release/*.pub` is trusted by the binaries, so a
  rotation is one release that trusts both keys.
