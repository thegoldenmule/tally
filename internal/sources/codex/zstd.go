// Package codex reads Codex CLI session files ($CODEX_HOME/sessions and
// archived_sessions, rollout-*.jsonl and their .jsonl.zst copies) into
// codex.rollout_seen events (docs/CODEX-PLAN.md §3.1): [Reader] is the
// codex-sessions app.Service, rollout.go the line decoder, home.go the
// file discovery, and this file the zstd helper (CCR CODEX-2).
package codex

import (
	"io"

	"github.com/klauspost/compress/zstd"
)

// MaxZstdWindow caps the zstd window a compressed session file may ask
// for. Codex compresses cold files with zstd's default levels, whose
// windows are at most 8 MiB; a larger request means a damaged or foreign
// file, which fails to decode instead of reserving the memory.
const MaxZstdWindow = 64 << 20

// OpenZstd returns a streaming reader of the decompressed bytes of r, a
// .jsonl.zst session file. It decodes on the calling goroutine (no
// background block decoders) with the low-memory option, since session
// files are read one at a time by a background service. Close releases the
// decoder; it does not close r.
func OpenZstd(r io.Reader) (io.ReadCloser, error) {
	d, err := zstd.NewReader(r,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderLowmem(true),
		zstd.WithDecoderMaxWindow(MaxZstdWindow),
	)
	if err != nil {
		return nil, err
	}
	return d.IOReadCloser(), nil
}
