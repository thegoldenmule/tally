# CCR CODEX-2: the zstd dependency for compressed Codex session files

| | |
|---|---|
| From | `wp/codex-contracts` (docs/CODEX-PLAN.md §3.1, §5) |
| Affects | `go.mod`, `go.sum` (PLAN.md §3); new package `internal/sources/codex` (`zstd.go`) |
| Status | **implemented on `codex/contracts`** (`wp/codex-contracts`) |

## Problem

Codex recompresses cold session files in the background, `<name>.jsonl` → `<name>.jsonl.zst` (`codex-rs/rollout/src/compression.rs`). Decision 4 of the plan imports all history on first run, so the reader (`wp/codex-reader`) must read a `.zst` file it has never seen as a stream. The standard library has no zstd decoder, and PLAN.md §3 lists none.

## Change

1. **Dependency:** `github.com/klauspost/compress` **v1.20.3**, pinned exactly. Import only `github.com/klauspost/compress/zstd`. The module has no dependencies of its own, so `go.sum` gains two lines and no indirect module. No existing requirement changes version. PLAN.md §3 gets a row.
   - v1.20.4 is newer (`go list -m -versions`), but it was tagged on 2026-11-09, eight days before this CCR. v1.20.3 (2026-10-12) is the newest release that has been public for more than two weeks. Moving to a later patch release is an ordinary dependency bump, not a new CCR.
2. **Helper:** `codex.OpenZstd(r io.Reader) (io.ReadCloser, error)` in `internal/sources/codex/zstd.go`. It is the only place that constructs a decoder, so the options are set once:
   - `WithDecoderConcurrency(1)`: decode on the calling goroutine, with no background block decoders. The reader is a background service that reads one file at a time.
   - `WithDecoderLowmem(true)`.
   - `WithDecoderMaxWindow(codex.MaxZstdWindow)` (64 MiB). Codex uses zstd's default levels, whose windows are at most 8 MiB. A larger request means a damaged or foreign file, and it fails to decode instead of reserving up to the library's 512 MiB default.

   `Close` releases the decoder and does not close `r`. Tests (`zstd_test.go`) round-trip a session-shaped stream with a 200 KiB line and check that a non-zstd file fails.

The helper is the reason the requirement survives `go mod tidy` until the reader uses it: the package is imported by nothing yet, so the library is not linked into the binary in this WP. That is the same shape as MCP-1's `internal/mcpserver/doc.go`, but with a real, tested function instead of a blank import. `wp/codex-reader` builds the rest of `internal/sources/codex` around it.

## Impact

- **Binary size:** none until `wp/codex-reader` imports the package, then only the `zstd` decoder package and its `internal` helpers (no encoder is referenced outside the test).
- **`tally hook`:** unaffected. The hook binary path never imports `internal/sources/codex`.
- **Licence:** the module's LICENSE file combines BSD-3-Clause, Apache-2.0 and MIT texts for its parts. All three are compatible with tally's MIT licence.

## Alternatives rejected

- **Skip `.zst` files:** history older than Codex's compression threshold would be lost on the first import, against decision 4.
- **Shell out to `zstd`:** not installed by default on macOS or Windows, and it would add a process per file.
- **`github.com/DataDog/zstd`:** cgo, which the pure-Go build (PLAN.md §3, `modernc.org/sqlite`) rules out.
- **A blank import in a stub file:** works, but a tested helper fixes the decoder options in the contract instead of leaving them to the reader.
