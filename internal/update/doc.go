// Package update is tally's self-updater (PLAN.md §12): update sources,
// minisign verification, applying a release by rename, the restart
// strategies, rollback without data loss and the downgrade guard.
//
// Pieces, in the order the daemon uses them:
//
//   - [ParseSource] turns the update.source setting (github://owner/repo,
//     https://host/path/, file:///abs/dir, off) into a [Source] with its
//     egress allow rules. [DefaultSource] is baked in at build time.
//   - [TrustedPublicKeys] are the minisign keys this binary trusts (every
//     release/*.pub plus the [TrustedKeys] ldflag), so keys can be rotated.
//   - [Updater.Check] reads release metadata only; [Updater.Apply] verifies
//     the signature over checksums.txt, its trusted comment "tally
//     <version>" ([TrustedComment]), the archive name ([ArchiveName]) and
//     the archive's SHA-256 ([Validator]), and replaces bin/tally by rename,
//     keeping bin/tally.prev, recording each step in update-state.json
//     ([State]). [ApplyFile] does the same for a local archive.
//   - [Startup] runs at every daemon start: it resolves an interrupted
//     apply, resumes an interrupted rollback, counts attempts and rolls
//     back after [MaxAttempts]; [WatchHealth] writes update-ok after
//     [HealthyAfter]. Supervised daemons ([Supervised]) restart with
//     [ExitRestart]; unsupervised ones hand over with [Takeover].
//   - [Rollback] is a crash-safe phase machine: export newer events
//     ([ExportNewer]), restore the pre-migrate backup and re-append
//     ([Reappend]), then swap bin/tally.prev back.
//   - [CheckSchema] is the downgrade guard; a database-only [Rollback]
//     ([RollbackOptions.DBOnly]) is its recovery.
//   - [Service] wraps checking, applying and rollback requests as an
//     app.Service for the daemon and the API.
package update
