# Handoff: WP F Calendar

| | |
|---|---|
| Branch | `wp/F` (based on `origin/main` at ac90229) |
| Date | 2026-11-03 |
| Local OS | macOS (Darwin 25.3.0 arm64), Go 1.27 |

## 1. Summary

Package `internal/sources/calendar` (plus `projector/`) implements PLAN.md §7.3:

- **Sources**
  - ICS URL: `ICSURLFetcher`, conditional GET (ETag / If-Modified-Since) through `egress.New` with per-source rules (`Rules`). The URL is never logged, put in an error, or put in an event: `scrub` strips `*url.Error`. `webcal(s)://` is read as https.
  - Local `.ics`: `FileFetcher`, watched by the poller with fsnotify (parent directory, 300 ms debounce, so atomic replace is seen).
  - CalDAV: `CalDAVFetcher` over go-webdav. `/.well-known/caldav` discovery (redirect is read, not followed, so the egress allowlist applies to the target), calendar-query over the window for every VEVENT calendar, and the calendar change tag (CS `getctag`, raw PROPFIND) is polled; an unchanged tag reuses cached documents for at most 6 h.
- **Recurrence engine** (`Expand`, `recur.go`, `tz.go`): golang-ical parse and rrule-go expansion; EXDATE (comma lists and repeated lines); RDATE; RECURRENCE-ID overrides merged by UID + original start; `STATUS:CANCELLED` instances absent from the result (which makes them removals in the diff); all-day DATE and floating times; clamp to the window.
- **Time zones**: IANA names (also Mozilla-style prefixes), Windows names through the generated CLDR table (`windowszones_gen.go`, `go generate`, program in `internal/genzones`, network only at generate time), unknown VTIMEZONEs matched to an IANA zone by STANDARD/DAYLIGHT offsets and transition months, else a fixed offset. `time/tzdata` is embedded so Windows works.
- **Normalization** to `model.CalendarOccurrence` (`my_rsvp`, `transparency` from TRANSP and `X-MICROSOFT-CDO-BUSYSTATUS`, `organizer_is_me`, `organizer`, `attendee_count`, `meeting_url`, content hash). All times are UTC.
- **Window and diff** (`WindowAt`, `Diff`, `Drafts`): window is -21 d .. +2 d; `calendar.event_upserted` only on hash change; `calendar.event_removed` only for known occurrences whose start is inside the fetched window. Aged-out events keep their last state.
- **Secrets** (`SecretStore`): go-keyring, values split into 1800-byte chunks, headless fallback `<data>/secrets.json` (0600, atomic write). Warning for doctor/the Sources page: `(*SecretStore).Warning()` or, without a store, `calendar.SecretsWarning(dataDir)`.
- **Poller** (`Poller`, an `app.Service` named `calendar-poller`): interval from `Config.Interval` (calendar_poll), `SyncAll`, `SyncSource(id)` (the "sync now" button), `Refresh()` (after add/update), file watching.
- **Manager** (`Manager.Add/Update/Remove`): stores the secret and appends `calendar.source_added/updated/removed`. K's API handlers can call it.
- **Projection** (`projector`, name `calendar`, schema version 1): `calendar_sources`, `calendar_events`. `calendar_sync_state` (last_sync_at, last_error) is poller bookkeeping that is not event-derived and not cleared by a rebuild. `Repo` (`NewRepo(db.DBTX)`, read-only, read pool) lists sources with sync status and event counts for the Sources page; `SyncStateStore` (`NewSyncStateStore(db.DBTX)`, writer connection) records sync outcomes.
- Instants in the calendar tables use `store.TimeLayout` (fixed 9-digit fraction, UTC), so string order is time order.

## 2. Files changed

- New: `internal/sources/calendar/**` (`doc.go recur.go tz.go windowszones_gen.go internal/genzones/main.go fetch.go caldav.go secrets.go repo.go diff.go poller.go manager.go`, tests, `testdata/google.ics`, `testdata/outlook.ics`), `internal/sources/calendar/projector/{projector.go,projector_test.go}`.
- New: `internal/store/migrations/20261103185055_f_calendar.sql`, `internal/store/queries/f_calendar.sql`; regenerated `internal/store/db/{models.go,f_calendar.sql.go}`.
- Modified: `go.mod`, `go.sum`. New direct deps: golang-ical v0.3.8, rrule-go v1.8.2, go-webdav v0.7.0, go-keyring v0.2.8, fsnotify v1.10.1 (all PLAN §3), plus `github.com/emersion/go-ical` (go-webdav's API types; `CalendarObject.Data` is an `*ical.Calendar`, so it is a direct import).
- `docs/handoffs/F.md`.

## 3. Commands run and results

| Command | Result |
|---|---|
| `git checkout -b wp/F origin/main` | OK |
| `goose -dir internal/store/migrations create f_calendar sql`, `sqlc generate` | OK |
| `go generate ./...` in the calendar package (fetches CLDR windowsZones.xml, typeVersion 2021a) | OK; output committed |
| `go test -race -count=1 ./internal/sources/...` | pass |
| `GOOS=windows go vet ./internal/sources/...` | pass |
| **`task check` on macOS (local macOS leg)** | **green** (`gen:check` included; the UI step prints only the existing "No test files" note) |

## 4. Deviations from the plan, and why

- **Occurrence key**: single events use the bare UID; recurring instances and overrides use `UID@<original start>` (UTC `YYYYMMDDTHHMMSSZ`, or `YYYYMMDD` for all-day). The model comment says "UID plus original start"; for single events the start is omitted so that moving a meeting is an update, not a remove plus add.
- **Moved out of the window**: a known occurrence that disappears from the window but still exists outside it (single events and overrides only) becomes an upsert with its new times, not a removal. Infinite recurrences are not enumerated outside the window.
- **ETag/body cache is in memory**, not persisted: a 304 still has to be re-expanded because the window moves (recurring events enter it without any change on the server), so the last body is kept per process; after a restart the first poll is unconditional. `calendar_sync_state` therefore stores only `last_sync_at` and `last_error`.
- **Cancelled whole events and instances are omitted** instead of being emitted with `status: cancelled` (PLAN: "STATUS:CANCELLED instances as removals").
- **egress TLS in tests**: `egress.New` uses `http.DefaultTransport` and exposes no way to trust an httptest TLS certificate, so the calendar tests use loopback `http://` httptest servers (allowed by egress). The https-only/BlockedError behavior is exercised against a non-loopback host name, which is blocked before any dial.
- `RANGE=THISANDFUTURE` overrides and RDATE periods are not supported (an RDATE period keeps only its start).
- All-day events use the configured local zone's midnight, converted to UTC, so changing the timezone setting shifts them until the next sync changes their hash.

## 4b. Review fixes (revision 2)

1. Directory watches are reference-counted: a directory is removed from fsnotify only when no `ics_file` source needs it.
2. Timeouts: each sync runs under `Config.SyncTimeout` (default 60 s, body read included), the default HTTP client has the same `Timeout`, and fetchers of removed sources are dropped.
3. Secrets fall back to the plaintext file only for "no keyring backend" (Linux without Secret Service, or `ErrUnsupportedPlatform`). Other keyring errors (macOS/Windows failures, malformed entries) are returned, and nothing is sticky.
4. Stored times use `store.TimeLayout`; boundary test added.
5. `Repo` is read-only; sync state goes through `SyncStateStore`.
6. Sub-daily rules (HOURLY, MINUTELY, SECONDLY) expand through the rrule-go iterator, capped at 5000 in-window instances and 500000 iterations per rule.
7. The change-tag request resolves against the discovered CalDAV endpoint.
8. Keyring chunks are cut on rune boundaries.
10. `*fs.PathError` is scrubbed like `*url.Error` (the file path is a secret).
12. fsnotify path matching is case-insensitive on Windows and macOS.
13. `internal/genzones` documents that it is a dev-time generator outside the egress rule.

## 4c. Known limitations (documented, no code change)

- An unmatched custom VTIMEZONE that has DST becomes `FixedZone(standard offset)`, so summer times from such a zone are off by the DST delta. An unknown TZID without a VTIMEZONE falls back to the configured local zone.
- Floating times and all-day dates depend on the configured `Location`; their occurrence keys (all-day: date; floating: UTC instant) change if the timezone setting changes, which shows up as remove plus add after the next sync.
- A rule so old that the iteration cap is reached before the window (for example SECONDLY from years ago) yields no instances in the window, which the diff treats as removals for that event.

## 5. [verify] items

- Resolved: Windows TZID mapping (generated table, tested with Eastern/Pacific/W. Europe from Outlook-style files); CalDAV against an httptest server (discovery through the redirect, basic auth, calendar-query window, ctag skip, cache expiry).
- Remaining, needs the real thing: **macOS keychain behavior** (`go-keyring` shells out to `/usr/bin/security`, so the trusted app should be `security` and unsigned self-updates should not re-prompt). Tests use `keyring.MockInit()` only and never touch the OS keychain, so this is not verified here. **iCloud CalDAV**: go-webdav drops the host of a `calendar-home-set` href, which may matter for the per-account `pNN-caldav` hosts; untested against iCloud. The egress rules already include `*.icloud.com` for a `*.icloud.com` source host.

## 6. Open questions

- Who calls `Poller.Refresh()` after a source is added or edited? Suggested: the K API handlers (they hold the `Manager`), or the composition root wires a callback.
- Sync status (`last_sync_at`, `last_error`) is not event-sourced. If the UI needs it after a rebuild, it comes from `calendar_sync_state`, which survives.

## 7. Suggested follow-ups

- Phase 3 wiring: register `projector.New()` in the projection registry, construct `Poller` with `Repo: NewRepo(readPool)` and `SyncState: NewSyncStateStore(writerConn)` (the second one writes `calendar_sync_state`, so it must not use the read pool), `SecretStore` over `<data>/`, `Emails`/`Interval`/`Location` closures over settings, and add `app.Registry` entry `calendar-poller`. D/J: call `calendar.SecretsWarning(dataDir)` in `doctor` and the Sources page.
- K: the sources API can use `Manager` and `NewRepo(...).Sources` (they return `model.CalendarSource` data with `SecretRef`); `Poller.SyncSource(id)` is the "test/sync" action; approving a redirect host is a `Manager.Update` with the host added to `ApprovedHosts`.
- Persist the last ICS body if restart-time unconditional fetches turn out to matter.
