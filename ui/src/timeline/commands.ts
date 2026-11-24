// Day commands (PLAN.md §8.2, §9). Each edit is applied locally at once (overlay.ts) and queued;
// a day's commands run one at a time.
//
// - expected_version is captured when the gesture starts (or when the command is queued): an
//   entry the server changed since the user saw it fails with 409 instead of being overwritten. If
//   a queued predecessor touches the same entry, the command chains on the version that
//   predecessor returns instead.
// - While a day has commands queued or running, its cache changes only through their replies
//   (guardRefetches): a refetch in flight when the queue starts is cancelled, and one that lands
//   while it runs keeps the cached data. Neither a late response (stale versions) nor an early one
//   (results under server ids not bound yet) gets in; the day is refetched once its queue drains.
//   A command that runs longer than GUARD_MAX_MS lets refetches through. Every request the queue
//   waits on (a command's, undo/redo, the refetch after a reset) and reopen's requests give up
//   after COMMAND_TIMEOUT_MS, so a hung request never blocks the day for good. A command that
//   timed out may still have been applied: like a 409, it resets the queue (the edits queued
//   behind it are dropped and reported once) and the day is refetched at once. The refetch after a
//   409/423/timeout reset is let through the guard.
// - On 409 the queue is dropped, the day refetched and a toast explains why. On 423 (approved day)
//   likewise, and the refused command is kept: `reopen()` reopens the day (WP I's
//   POST /api/days/{date}/reopen) and retries it (PLAN.md §5.2).
// - Every successful action records one undo step (its correlation ids; a command that changed
//   nothing returns none and records nothing). A multi-delete is one request (POST
//   /api/entries/delete), so it is one correlation id. Undo and redo are queued too, so they act on
//   the stack as it is after every earlier command has recorded its step.
// - Temporary ids: create, split and accept show their new entries at once under `tmp-N` ids. A
//   command aimed at one of them (S then M at once, or a drag of the new half) is queued behind
//   the command that made it, whose reply binds the temporary id to the server id (`bind`, before
//   the reply is merged into the cache), so it is sent with the real id. Commands of the same
//   entry chain on each other whichever of its ids they name.
// - No command is ever dropped silently: one whose entry is gone by the time it runs (deleted
//   elsewhere, or the command that made it failed) is not sent, and a toast and an announcement
//   say why; so do the commands dropped behind a 409 or 423.
import { useMemo } from 'react'
import { replaceEqualDeep, useQueryClient, type QueryClient } from '@tanstack/react-query'
import { announce } from '@react-aria/live-announcer'
import { api } from '@/api/client'
import { dayQueryKey, isPathQuery } from '@/api/queryKeys'
import type { CommandResult, CreateEntryBody, DayModel, Entry, ErrorModel, GapMark, GridMinutes, PatchEntryBody } from '@/api/types'
import { formatInstant, parseInstant, type Instant, type Interval } from '@/lib/intervals'
import { toast } from '@/lib/toast'
import { duplicateRange, entryInterval, mergeEntries, shiftEntries, snapEntries, splitEntry, withRange, type SnapContext } from './entryOps'
import { acceptedMerges, compareInstants, sameBillingKey } from './acceptedEntries'
import { applyOps, bindTempId, hiddenProposals, newTempId, overlayStore, resolveId, type PendingOp } from './overlay'
import { recordStep, settleStep, takeRedo, takeUndo, undoStore, useUndoState } from './undoStack'

/** What an openapi-fetch call resolves to. */
interface Reply {
  data?: CommandResult
  error?: ErrorModel | unknown
  response: Response
}

/** What a request builder can read. */
interface SendContext {
  /** The confirmed entry (latest cache) for a client or server id. */
  entry(id: string): Entry | undefined
  /** The expected_version to send for an entry (captured, or chained on a predecessor). */
  expected(id: string): number
  day(): DayModel | undefined
  /** Aborts the request when it takes longer than COMMAND_TIMEOUT_MS. */
  signal: AbortSignal
}

/** One HTTP request of a command; undefined skips it (its entry is gone). */
type Request = (ctx: SendContext) => Promise<Reply> | undefined

/** Entry versions the user saw when a gesture started, by entry id. */
export type BaseVersions = Readonly<Record<string, number>>

interface Command {
  op: Omit<PendingOp, 'seq'>
  /** Entry ids (client or server) the command reads versions of. */
  touches: string[]
  base?: BaseVersions
  /** Run in order; the first failure stops the rest. */
  requests: Request[]
  /** Announced (politely) when the command succeeds. */
  done: string
  /**
   * Binds the command's temporary ids to the server ids in a reply, before the reply is merged
   * into the cache (so the view never shows both, and queued commands resolve them).
   */
  bind?: (r: CommandResult) => void
  /**
   * Checked when the command is about to run: a message means it is not sent and the message is
   * toasted and announced (see `duplicate`).
   */
  precondition?: (q: DayQueue) => string | undefined
  /** Temporary ids the command makes (create, split, accept): a failure is one of theirs too. */
  makes?: string[]
}

// ---------------------------------------------------------------------------------------------
// Per-tab queue state

interface DayQueue {
  tail: Promise<unknown>
  /** Commands queued or running. */
  active: number
  /** Dates to refetch when the queue drains. */
  dirty: Set<string>
  generation: number
  /** Pending commands per touched entry id (client ids as given). */
  touching: Map<string, number>
  /** The generation whose dropped commands were already reported. */
  reportedDrop: number
  /** When the running task started (Date.now()), for GUARD_MAX_MS. */
  runningSince: number
  /** The day's own refetch after a 409/423 reset is landing: let it in. */
  resetting: boolean
  /** Failed commands, by sequence, with the entry ids they touched or made; see `duplicate`. */
  failed: { seq: number; ids: Set<string> }[]
}

const queues = new Map<string, DayQueue>()
/**
 * The last command refused with 423, by the approved date the 423 named (its `date` detail), with
 * the day whose queue it ran in. `reopen()` of that date retries it; any later result for that
 * date, or the day showing up open again (reopened elsewhere), forgets it.
 */
const refused = new Map<string, { queue: string; cmd: Command }>()

/** Forgets the edit refused on an approved `date` (it was reopened elsewhere). */
export function forgetRefused(date: string): void {
  refused.delete(date)
}

/** The date a 423 names (its `date` detail), else the queue's date. */
function lockedDate(error: unknown, fallback: string): string {
  const errs = (error as { errors?: { location?: string; value?: unknown }[] } | undefined)?.errors
  const v = errs?.find((e) => e.location === 'date')?.value
  return typeof v === 'string' ? v : fallback
}
/** The latest version the server returned for each entry id. */
const knownVersions = new Map<string, number>()
let seq = 0

function queueOf(date: string): DayQueue {
  let q = queues.get(date)
  if (!q) {
    q = { tail: Promise.resolve(), active: 0, dirty: new Set(), generation: 0, touching: new Map(), reportedDrop: 0, runningSince: 0, resetting: false, failed: [] }
    queues.set(date, q)
  }
  return q
}

/** Resets all queue state (tests only). */
export function resetCommandState(): void {
  queues.clear()
  knownVersions.clear()
  refused.clear()
}

function errorDetail(e: unknown): string | undefined {
  if (e && typeof e === 'object' && 'detail' in e && typeof (e as ErrorModel).detail === 'string') return (e as ErrorModel).detail
  return undefined
}

/**
 * Applies a patch body to an entry locally: absent fields are kept, and a null (or empty)
 * project_id / task_id clears the field, as the API does. Exported for tests.
 */
export function applyPatch(e: Entry, p: Omit<PatchEntryBody, 'expected_version'>): Entry {
  const next: Entry = { ...e }
  if (p.start !== undefined) next.start = p.start
  if (p.end !== undefined) next.end = p.end
  if (p.description !== undefined) next.description = p.description
  if (p.billable !== undefined) next.billable = p.billable
  if (p.project_id !== undefined) next.project_id = p.project_id || undefined
  if (p.task_id !== undefined) next.task_id = p.task_id || undefined
  return next
}

type EditDay = Pick<DayModel, 'start' | 'end' | 'date'>

/**
 * The combines the daemon makes after an edit: the edited entry joins touching or overlapping
 * entries of the same billing key, but only when its range or billing key actually changed. A
 * project change without a billable value takes the new project's default, which the client cannot
 * see here, so no combine is predicted (the refetch shows it). `entries` already hold the edit.
 */
function editMerges(day: EditDay | undefined, entries: readonly Entry[], id: string, before: Entry | undefined, billableUnknown: boolean) {
  const edited = entries.find((e) => e.id === id)
  if (!day || !edited || !before || billableUnknown) return []
  const changed =
    compareInstants(edited.start, before.start) !== 0 || compareInstants(edited.end, before.end) !== 0 ||
    (edited.project_id ?? '') !== (before.project_id ?? '') || (edited.task_id ?? '') !== (before.task_id ?? '') ||
    edited.billable !== before.billable
  if (!changed) return []
  return acceptedMerges(day, entries.filter((e) => e.id !== id), [edited])
}

/**
 * Applies the daemon's combine after a patch or move to `entries` (which already hold the edit):
 * `before` is the edited entry as it was. Exported for tests.
 */
export function combineEdited(day: EditDay | undefined, entries: Entry[], id: string, before: Entry | undefined, billableUnknown = false): Entry[] {
  const merges = editMerges(day, entries, id, before, billableUnknown)
  if (merges.length === 0) return entries
  const removed = new Set(merges.flatMap(({ absorbed }) => absorbed.map((e) => e.id)))
  const survivors = new Map(merges.map(({ survivor }) => [survivor.id, survivor]))
  return entries.filter((e) => !removed.has(e.id)).map((e) => survivors.get(e.id) ?? e)
}

/** Ids a queued edit touches: the entry, plus the survivor and absorbed entries of its combine. */
function editTouches(qc: QueryClient, date: string, id: string, edit: (e: Entry) => Entry, billableUnknown: boolean): string[] {
  const day = qc.getQueryData<DayModel>(dayQueryKey(date))
  if (!day) return [id]
  const shown = applyOps(day.entries, overlayStore.get(date), resolveId)
  const before = shown.find((e) => e.id === resolveId(id))
  const merged = shown.map((e) => (e === before ? edit(e) : e))
  const ids = editMerges(day, merged, resolveId(id), before, billableUnknown).flatMap(({ survivor, absorbed }) => [survivor.id, ...absorbed.map((e) => e.id)])
  return [...new Set([id, ...ids])]
}

/** Merges a command result into the cached day model. Exported for tests. */
export function mergeResult(day: DayModel, r: CommandResult): DayModel {
  const deleted = new Set(r.deleted_entry_ids)
  const changed = new Map(r.entries.map((e) => [e.id, e]))
  const kept = day.entries.filter((e) => !deleted.has(e.id) && !changed.has(e.id))
  const mine = r.entries.filter((e) => e.date === day.date)
  // The day's inputs changed, so its inputs_hash did: take the fresh one, so the next accept
  // queued behind this command is not refused as stale.
  // Its entries_hash changed too: take it, so an approve right after this edit is not stale.
  const fresh = r.days?.find((d) => d.date === day.date)
  return {
    ...day,
    ...(fresh?.inputs_hash ? { inputs_hash: fresh.inputs_hash } : {}),
    ...(fresh && fresh.entries_hash !== undefined ? { entries_hash: fresh.entries_hash } : {}),
    entries: [...kept, ...mine].sort((a, b) => parseInstant(a.start) - parseInstant(b.start)),
  }
}

/**
 * The cached day without the proposals a successful accept or dismiss consumed. The pending op
 * hid them until its reply; without this they would show again (and Accept all re-enable) until
 * the refetch after the queue drains. Exported for tests.
 */
export function withoutProposals(day: DayModel, ids: readonly string[]): DayModel {
  const gone = new Set(ids)
  return day.proposals.some((p) => gone.has(p.id)) ? { ...day, proposals: day.proposals.filter((p) => !gone.has(p.id)) } : day
}

function dayPredicate(date: string) {
  return { predicate: isPathQuery('/api/days/{date}', { date }) }
}

async function invalidateDays(qc: QueryClient, dates: Iterable<string>) {
  await Promise.all([...new Set(dates)].map((date) => qc.invalidateQueries(dayPredicate(date))))
}

/** How long a request of a command may take before it is aborted and reported. */
export const COMMAND_TIMEOUT_MS = 30_000
/** How long a running command may hold back a refetch of its day. */
export const GUARD_MAX_MS = 10_000

const guarded = new WeakSet<QueryClient>()
/** setQueryData calls of the queue itself (replies), which the guard never holds back. */
let ownWrite = false

/** Whether data arriving for `date` now must not replace the cache (its commands are running). */
function holdsBack(date: string): boolean {
  const q = queues.get(date)
  if (!q || q.active === 0 || q.resetting || ownWrite) return false
  if (Date.now() - q.runningSince >= GUARD_MAX_MS) return false // a hung command: let reads through
  q.dirty.add(date) // refetched once the queue drains
  return true
}

/**
 * While a day has commands queued or running, its cache changes only through their replies. The
 * server applies a command before its reply arrives, so a refetch landing meanwhile (one in
 * flight when the command was queued, SSE day.changed, window focus) could show, say, a split's
 * new half under its server id before the reply has bound the temporary id the overlay and the
 * queued commands know it by. Such data is held back at the moment it lands (structural sharing
 * returns the cached data), which no timing can slip past; the day is refetched when the queue
 * drains.
 */
export function guardRefetches(qc: QueryClient): void {
  if (guarded.has(qc)) return
  guarded.add(qc)
  qc.setQueryDefaults(['get', '/api/days/{date}'], {
    structuralSharing: (old: unknown, next: unknown) => {
      const date = (next as DayModel | undefined)?.date
      if (old !== undefined && date && holdsBack(date)) return old
      return replaceEqualDeep(old, next)
    },
  })
}

/** Writes a reply into the cache past the guard. */
function writeDay(qc: QueryClient, date: string, fn: (x: DayModel | undefined) => DayModel | undefined) {
  ownWrite = true
  try {
    qc.setQueryData<DayModel>(dayQueryKey(date), fn)
  } finally {
    ownWrite = false
  }
}

/** Rejects with 'timeout' (and aborts `ctrl`) when `p` takes longer than COMMAND_TIMEOUT_MS. */
async function withTimeout<T>(p: Promise<T>, ctrl: AbortController): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined
  const late = new Promise<never>((_, reject) => {
    timer = setTimeout(() => {
      ctrl.abort()
      reject(new Error('timeout'))
    }, COMMAND_TIMEOUT_MS)
  })
  try {
    return await Promise.race([p, late])
  } finally {
    clearTimeout(timer)
  }
}

/**
 * What a request that threw or timed out becomes: a timeout when it was our deadline (the race
 * lost, or the request rejected because we aborted it), else a network error.
 */
function thrown(e: unknown, ctrl: AbortController): 'network' | 'timeout' {
  return ctrl.signal.aborted || (e instanceof Error && e.message === 'timeout') ? 'timeout' : 'network'
}

/**
 * Refetches the day through `go` within COMMAND_TIMEOUT_MS. A GET that hangs is cancelled
 * (aborting it) and false is returned; the day is then refetched when its queue drains.
 */
async function refreshWithin(qc: QueryClient, date: string, go: () => Promise<unknown>): Promise<boolean> {
  try {
    await withTimeout(go(), new AbortController())
    return true
  } catch {
    await qc.cancelQueries(dayPredicate(date))
    // Inside the queue, the drain refetches it. Outside (reopen), nothing would drain: refetch
    // now, so RELOAD_LATE's "loaded again shortly" holds.
    if (queueOf(date).active > 0) queueOf(date).dirty.add(date)
    else void invalidateDays(qc, [date])
    return false
  }
}

/** Said when a day's latest version could not be loaded in time. */
export const RELOAD_LATE = 'The latest version of the day did not load in time; it is loaded again shortly.'

/** Whether the conflict or party in the request is stale (409 conflict_gone, party_gone). */
function settled(failure: Reply | 'network' | 'timeout'): boolean {
  return typeof failure !== 'string' && failure.response.status === 409 && SETTLED_REASONS.has(conflictReason(failure.error) ?? '')
}

/** Runs `fn` after every earlier task of the day; refetches dirty days when the queue drains. */
function schedule<T>(qc: QueryClient, date: string, fn: (q: DayQueue) => Promise<T>): Promise<T> {
  const q = queueOf(date)
  if (q.active++ === 0) {
    // The queue starts: a refetch already in flight would land with the server ahead of the
    // replies. Cancel it; the day is refetched when the queue drains.
    q.runningSince = Date.now()
    q.dirty.add(date)
    void qc.cancelQueries(dayPredicate(date))
  }
  const run = async () => {
    q.runningSince = Date.now()
    try {
      return await fn(q)
    } finally {
      q.active--
      // Drained: no precondition can be waiting on the failure log, so it starts over.
      if (q.active === 0) q.failed = []
      if (q.active === 0 && q.dirty.size) {
        const dates = [...q.dirty]
        q.dirty.clear()
        void invalidateDays(qc, dates)
      }
    }
  }
  const next = q.tail.then(run, run)
  q.tail = next.catch(() => undefined)
  return next
}

/**
 * Merges results into the cache (after cancelling in-flight refetches) and records versions.
 * `bind` binds the command's temporary ids right before the cache takes the reply, in the same
 * task: the overlay never sees a bound id over the old cache, nor the new cache with an unbound id.
 */
async function applyResults(qc: QueryClient, date: string, q: DayQueue, results: CommandResult[], bind?: (r: CommandResult) => void) {
  const dates = new Set([date, ...results.flatMap((r) => r.dates)])
  await Promise.all([...dates].map((d) => qc.cancelQueries(dayPredicate(d))))
  for (const r of results) {
    bind?.(r)
    // Every cached day the command touched gets its entries and fresh inputs_hash.
    for (const d of new Set([date, ...r.dates])) {
      writeDay(qc, d, (x) => (x ? mergeResult(x, r) : x))
      refused.delete(d)
      q.dirty.add(d)
    }
    for (const e of r.entries) knownVersions.set(e.id, Math.max(knownVersions.get(e.id) ?? 0, e.version))
  }
}

/** Handles a failed reply. Returns true when the whole queue was reset. */
async function handleFailure(qc: QueryClient, date: string, q: DayQueue, reply: Reply | 'network' | 'timeout'): Promise<void> {
  if (reply === 'network') {
    toast('Could not reach the tally daemon.', 'error')
    announce('Edit not saved: could not reach the tally daemon.', 'polite')
    return
  }
  if (reply === 'timeout') {
    // It may have been applied all the same, so what the queued edits were made against is
    // unknown: reset the queue like a 409, and show the day as the daemon has it.
    await resetQueue(qc, date, q)
    const msg = 'The tally daemon did not answer in time. The edit may have been saved anyway, and if it was, Undo cannot revert it. The latest version is shown.'
    toast(msg, 'error')
    announce(msg, 'polite')
    return
  }
  const { response, error } = reply
  if (settled(reply)) {
    // The conflict or its party changed. Keep queued commands and refresh when they drain.
    const msg = 'This conflict changed; here is the latest'
    toast(msg, 'info')
    announce(msg, 'polite')
    q.dirty.add(date) // refetched when the queue drains
    return
  }
  if (response.status === 409 || response.status === 423) {
    await resetQueue(qc, date, q)
    if (response.status === 409) {
      toast('This day changed in another window or by the daemon. Showing the latest version; please redo your edit.', 'warning')
      announce('Edit not saved: the day changed elsewhere. The latest version is shown.', 'polite')
    } else {
      toast('This day is approved. Choose “Reopen day” to change it; your edit is then retried.', 'warning')
      announce('Edit not saved: the day is approved. Reopen the day to retry it.', 'polite')
    }
    return
  }
  toast(errorDetail(error) ?? `The request failed (${response.status}).`, 'error')
}

/**
 * Drops the commands queued behind the failing one (generation; they are reported once when
 * they come up) and their optimistic edits, and refetches the day now, past the guard, within
 * COMMAND_TIMEOUT_MS.
 */
async function resetQueue(qc: QueryClient, date: string, q: DayQueue) {
  q.generation++
  overlayStore.clear(date)
  await qc.cancelQueries(dayPredicate(date))
  q.resetting = true
  let loaded: boolean
  try {
    loaded = await refreshWithin(qc, date, () => invalidateDays(qc, [date]))
  } finally {
    q.resetting = false
  }
  if (!loaded) notSaved(RELOAD_LATE)
}

function cacheVersion(qc: QueryClient, date: string, id: string): number | undefined {
  return qc.getQueryData<DayModel>(dayQueryKey(date))?.entries.find((e) => e.id === resolveId(id))?.version
}

/** Whether a queued or running command touches the entry `id` names (by any of its ids). */
function pendingOn(q: DayQueue, id: string): boolean {
  const real = resolveId(id)
  for (const k of q.touching.keys()) if (k === id || resolveId(k) === real) return true
  return false
}

/** Says (toast and polite announcement) why an edit was not saved. */
function notSaved(message: string) {
  toast(message, 'warning')
  announce(message, 'polite')
}

/** Why a duplicate was not made: an edit it copied (shown, still pending) failed. */
export const DUPLICATE_STALE = 'Not duplicated: an earlier edit to that entry failed, so the copy would not match it.'

/** Bind each pending suggestion to the returned entry that contains it after combining. */
export function matchCreated(locals: readonly Entry[], entries: readonly Entry[]): [string, string][] {
  const pairs: [string, string][] = []
  for (const local of locals) {
    const match = entries.find((e) => e.date === local.date && sameBillingKey(e, local) &&
      compareInstants(e.start, local.start) <= 0 && compareInstants(e.end, local.end) >= 0)
    if (match) pairs.push([local.id, match.id])
  }
  return pairs
}

/** Why a command whose entry is gone was not sent. */
export const ENTRY_GONE = 'Edit not saved: its entry no longer exists (it was removed, or the edit that made it failed).'

/** Records a failed command with the entry ids it touched or made (as given and resolved). */
function logFailure(q: DayQueue, cmdSeq: number, ids: string[]) {
  q.failed.push({ seq: cmdSeq, ids: new Set(ids.flatMap((id) => [id, resolveId(id)])) })
}

/** How many failed commands the queue of `date` remembers (tests only). */
export function failureLogSize(date: string): number {
  return queues.get(date)?.failed.length ?? 0
}

/** Whether a command after `since` that touched or made entry `id` has failed. */
function failedSince(q: DayQueue, since: number, id: string): boolean {
  const keys = [id, resolveId(id)]
  return q.failed.some((f) => f.seq > since && keys.some((k) => f.ids.has(k)))
}

function runCommand(qc: QueryClient, date: string, cmd: Command, onRequestFailure?: () => void): Promise<CommandResult[] | undefined> {
  const q = queueOf(date)
  const mySeq = ++seq
  const gen = q.generation
  // Capture versions now unless a queued predecessor touches the entry (then chain on it). An
  // unbound temporary id has no version yet: the command that makes it is still queued.
  const captured = new Map<string, number>()
  for (const id of cmd.touches) {
    const chained = pendingOn(q, id) || (resolveId(id) === id && id.startsWith('tmp-'))
    if (!chained) {
      // A gesture can start before our own previous write to the entry returns; that write is not
      // a foreign change, so never expect less than the version our own commands got back.
      // Foreign changes only arrive through refetches, which never touch knownVersions.
      const v = cmd.base?.[id] ?? cacheVersion(qc, date, id)
      if (v !== undefined) captured.set(id, Math.max(v, knownVersions.get(resolveId(id)) ?? 0))
    }
    q.touching.set(id, (q.touching.get(id) ?? 0) + 1)
  }
  overlayStore.add(date, { ...cmd.op, seq: mySeq })
  const release = () => {
    for (const id of cmd.touches) {
      const n = (q.touching.get(id) ?? 1) - 1
      if (n > 0) q.touching.set(id, n)
      else q.touching.delete(id)
    }
  }
  return schedule(qc, date, async () => {
    try {
      if (q.generation !== gen) {
        // An earlier command failed with 409/423 and reset the queue; its toast asked to redo
        // that edit. Say once that the edits queued behind it were not saved either.
        if (q.reportedDrop !== q.generation) {
          q.reportedDrop = q.generation
          notSaved('The edits made after it were not saved either.')
        }
        return undefined
      }
      const refusal = cmd.precondition?.(q)
      if (refusal) {
        notSaved(refusal)
        return undefined
      }
      const missing = new Set<string>()
      const ctrl = new AbortController()
      const ctx: SendContext = {
        signal: ctrl.signal,
        day: () => qc.getQueryData<DayModel>(dayQueryKey(date)),
        entry: (id) => {
          const e = qc.getQueryData<DayModel>(dayQueryKey(date))?.entries.find((x) => x.id === resolveId(id))
          if (!e) missing.add(id)
          return e
        },
        expected: (id) => {
          const c = captured.get(id)
          if (c !== undefined) return c
          const real = resolveId(id)
          return Math.max(knownVersions.get(real) ?? 0, cacheVersion(qc, date, real) ?? 0)
        },
      }
      const results: CommandResult[] = []
      let failure: Reply | 'network' | 'timeout' | undefined
      let skipped = false
      for (const req of cmd.requests) {
        let reply: Reply | undefined
        try {
          const pending = req(ctx)
          reply = pending && (await withTimeout(pending, ctrl))
        } catch (e) {
          failure = thrown(e, ctrl)
          break
        }
        if (!reply) {
          skipped = true
          continue
        }
        if (reply.response.ok && reply.data) {
          results.push(reply.data)
          await applyResults(qc, date, q, [reply.data], cmd.bind)
        } else {
          failure = reply
          break
        }
      }
      const consumed = cmd.op.hideProposals
      if (results.length && !failure && consumed?.length) writeDay(qc, date, (x) => (x ? withoutProposals(x, consumed) : x))
      if (results.length) {
        const ids = results.map((r) => r.correlation_id).filter(Boolean)
        undoStore.set(recordStep(undoStore.get(), { ids }))
      }
      if (failure && typeof failure !== 'string' && failure.response.status === 423 && results.length === 0) {
        refused.set(lockedDate(failure.error, date), { queue: date, cmd })
      }
      if (failure) {
        onRequestFailure?.()
        if (!settled(failure)) logFailure(q, mySeq, [...cmd.touches, ...(cmd.makes ?? [])])
        await handleFailure(qc, date, q, failure)
        return undefined
      }
      if (skipped || missing.size) {
        // The view may still show what is gone: refetch it once the queue drains.
        q.dirty.add(date)
        logFailure(q, mySeq, results.length ? [...missing] : [...cmd.touches, ...(cmd.makes ?? [])])
        if (results.length === 0) {
          notSaved(missing.size ? ENTRY_GONE : 'Edit not saved: the day is not loaded yet.')
          return undefined
        }
        notSaved(
          missing.size === 1
            ? 'One of the entries no longer exists; the edit was applied to the others.'
            : `${missing.size} of the entries no longer exist; the edit was applied to the others.`,
        )
      }
      if (results.length) announce(cmd.done, 'polite')
      return results
    } finally {
      overlayStore.remove(date, mySeq)
      release()
    }
  })
}

/** Undo or redo the most recent step, after every queued command has recorded its own. */
function runUndoRedo(qc: QueryClient, date: string, dir: 'undo' | 'redo'): Promise<boolean> {
  const nothing = () => {
    announce(dir === 'undo' ? 'Nothing to undo.' : 'Nothing to redo.', 'polite')
    return false
  }
  // Earlier commands can still put a step on the stack.
  if (!queueOf(date).active && !undoStore.get()[dir].length) return Promise.resolve(nothing())
  return schedule(qc, date, async (q) => {
    const { step, next } = dir === 'undo' ? takeUndo(undoStore.get()) : takeRedo(undoStore.get())
    if (!step) return nothing()
    undoStore.set(next) // moved optimistically; settled below if the server refuses
    const order = dir === 'undo' ? [...step.ids].reverse() : step.ids
    const done: string[] = []
    let failure: Reply | 'network' | 'timeout' | undefined
    for (const cid of order) {
      let reply: Reply
      const ctrl = new AbortController()
      const opts = { body: { correlation_id: cid }, signal: ctrl.signal }
      try {
        reply = await withTimeout(dir === 'undo' ? api.POST('/api/undo', opts) : api.POST('/api/redo', opts), ctrl)
      } catch (e) {
        failure = thrown(e, ctrl)
        break
      }
      if (reply.response.ok && reply.data) {
        done.push(cid)
        await applyResults(qc, date, q, [reply.data])
      } else {
        failure = reply
        break
      }
    }
    // A refusal is permanent (404 unknown, 409 already undone / not undone / superseded, 422), so
    // the rest of the step is dropped and the stack never jams. Only a locked day (423, which
    // reopening fixes) or a network error keeps it.
    const keep = typeof failure === 'string' || failure?.response.status === 423
    const forget = failure !== undefined && !keep
    undoStore.set(settleStep(undoStore.get(), dir, step, done, forget))
    if (failure) {
      if (forget) {
        toast(`That change can no longer be ${dir === 'undo' ? 'undone' : 'redone'}.`, 'warning')
        announce(`That change can no longer be ${dir === 'undo' ? 'undone' : 'redone'}.`, 'polite')
        q.dirty.add(date) // refetched when the queue drains (never awaited inside it)
      } else await handleFailure(qc, date, q, failure)
      return false
    }
    announce(dir === 'undo' ? 'Undone.' : 'Redone.', 'polite')
    return true
  })
}

// ---------------------------------------------------------------------------------------------
// Commands

/** Fields of a new entry besides its range. */
export type NewEntryFields = Omit<CreateEntryBody, 'start' | 'end'>

/** How a conflict is resolved (POST /api/days/{date}/conflicts/{id}/resolve). */
export type ConflictResolution = 'give' | 'split_even'

/**
 * Who gets a conflict's time (`give`): the overlap entry or the stable candidate ID.
 */
export type ConflictParty = { entry_id: string } | { candidate_id: string }

/** 409 reasons that mean the conflict or its party changed: refetch, keep the queue. */
const SETTLED_REASONS = new Set(['conflict_gone', 'party_gone'])

/** The `reason` detail of a 409 problem, if any. */
function conflictReason(error: unknown): string | undefined {
  const errs = (error as { errors?: { location?: string; value?: unknown }[] } | undefined)?.errors
  const v = errs?.find((e) => e.location === 'reason')?.value
  return typeof v === 'string' ? v : undefined
}

/**
 * Whether "Accept all suggestions" (`accept('all')`) can run on `day`: it is not approved and
 * offers a suggestion that no pending accept or dismiss has consumed (`hidden`, from
 * {@link hiddenProposals}). The day toolbar and the Suggested lane's header share it.
 */
export function canAcceptAll(day: DayModel, hidden: ReadonlySet<string>): boolean {
  return day.status !== 'approved' && day.proposals.some((p) => !hidden.has(p.id))
}

/** The command API of one day. `base` carries the versions seen when the gesture started. */
export interface DayCommands {
  create(range: Interval, fields?: NewEntryFields): Promise<string | undefined>
  patch(id: string, patch: Omit<PatchEntryBody, 'expected_version'>, done?: string, base?: BaseVersions): Promise<void>
  setRange(id: string, range: Interval, done: string, base?: BaseVersions): Promise<void>
  move(ids: string[], delta: number, done: string, base?: BaseVersions): Promise<void>
  remove(ids: string[], base?: BaseVersions): Promise<void>
  split(id: string, at: Instant, base?: BaseVersions): Promise<void>
  merge(a: string, b: string, base?: BaseVersions): Promise<void>
  duplicate(id: string): Promise<void>
  snap(ids: string[], grid: GridMinutes, ctx: SnapContext, base?: BaseVersions): Promise<void>
  accept(ids: string[] | 'all'): Promise<void>
  dismiss(ids: string[]): Promise<void>
  undo(): Promise<void>
  redo(): Promise<void>
  /** Marks [range) of the day as a break, personal, non-billable or left-unknown time (WP L). */
  markGap(range: Interval, kind: GapMark['kind'], done?: string): Promise<boolean>
  /** Removes a gap mark. */
  unmarkGap(gapId: string): Promise<boolean>
  /** Ignores a conflict (allowed on approved days too). */
  ignoreConflict(id: string): Promise<boolean>
  /**
   * Resolves a conflict in one undo step. Give names a party and split supplies the displayed candidate IDs.
   */
  resolveConflict(id: string, resolution: ConflictResolution, selection?: ConflictParty | { candidate_ids: string[] }, done?: string): Promise<boolean>
  /** Reopens the (approved) day, then retries the edit it refused with 423, if any. */
  reopen(): Promise<boolean>
  canUndo: boolean
  canRedo: boolean
}

/** Builds the commands of `date` over a query client (plain factory; tests use it directly). */
export function createDayCommands(qc: QueryClient, date: string): Omit<DayCommands, 'canUndo' | 'canRedo'> {
  guardRefetches(qc)
  const run = (cmd: Command) => runCommand(qc, date, cmd)

  const createWith = async (range: Interval, fields: NewEntryFields, precondition?: Command['precondition']) => {
    const tmp = newTempId()
    const body: CreateEntryBody = { ...fields, start: formatInstant(range.start), end: formatInstant(range.end) }
    const local: Entry = {
      id: tmp,
      version: 0,
      date,
      start: body.start,
      end: body.end,
      project_id: fields.project_id,
      task_id: fields.task_id,
      description: fields.description ?? '',
      billable: fields.billable ?? false,
      origin: fields.origin ?? 'user',
    }
    let real: string | undefined
    await run({
      // Once bound, the server's entry is in the cache: the local one is no longer added.
      op: { apply: (es, r) => (r(tmp) !== tmp && es.some((e) => e.id === r(tmp)) ? es : [...es, local]) },
      touches: [],
      requests: [(ctx) => api.POST('/api/entries', { signal: ctx.signal, body })],
      done: 'Entry created.',
      precondition,
      makes: [tmp],
      bind: (r) => {
        real = r.entries[0]?.id
        if (real) bindTempId(tmp, real)
      },
    })
    return real
  }

  const create: DayCommands['create'] = (range, fields = {}) => createWith(range, fields)

  const patch: DayCommands['patch'] = async (id, p, done = 'Entry updated.', base) => {
    const billableUnknown = p.project_id !== undefined && p.billable === undefined
    await run({
      op: {
        apply: (es, r) => {
          const before = es.find((e) => e.id === r(id))
          const patched = es.map((e) => (e.id === r(id) ? applyPatch(e, p) : e))
          return combineEdited(qc.getQueryData<DayModel>(dayQueryKey(date)), patched, r(id), before, billableUnknown)
        },
      },
      touches: editTouches(qc, date, id, (e) => applyPatch(e, p), billableUnknown),
      base,
      requests: [
        (ctx) => {
          const e = ctx.entry(id)
          if (!e) return undefined
          return api.PATCH('/api/entries/{id}', { signal: ctx.signal, params: { path: { id: e.id } }, body: { ...p, expected_version: ctx.expected(id) } })
        },
      ],
      done,
    })
  }

  const setRange: DayCommands['setRange'] = (id, range, done, base) =>
    patch(id, { start: formatInstant(range.start), end: formatInstant(range.end) }, done, base)

  const move: DayCommands['move'] = async (ids, delta, done, base) => {
    if (ids.length === 1) {
      const id = ids[0]
      const moved = (e: Entry) => {
        const i = entryInterval(e)
        return withRange(e, { start: i.start + delta, end: i.end + delta })
      }
      await run({
        op: {
          apply: (es, r) => {
            const before = es.find((e) => e.id === r(id))
            return combineEdited(qc.getQueryData<DayModel>(dayQueryKey(date)), es.map((e) => (e === before ? moved(e) : e)), r(id), before)
          },
        },
        touches: editTouches(qc, date, id, moved, false),
        base,
        requests: [
          (ctx) => {
            const e = ctx.entry(id)
            if (!e) return undefined
            const i = entryInterval(e)
            return api.PATCH('/api/entries/{id}', { signal: ctx.signal,
              params: { path: { id: e.id } },
              body: { start: formatInstant(i.start + delta), end: formatInstant(i.end + delta), expected_version: ctx.expected(id) },
            })
          },
        ],
        done,
      })
      return
    }
    await run({
      op: { apply: (es, r) => shiftEntries(es, new Set(ids.map(r)), delta) },
      touches: ids,
      base,
      requests: [
        (ctx) => {
          const live = ids.filter((id) => ctx.entry(id))
          if (live.length === 0) return undefined
          return api.POST('/api/entries/shift', { signal: ctx.signal,
            body: {
              entry_ids: live.map(resolveId),
              delta_seconds: Math.round(delta / 1000),
              expected_versions: Object.fromEntries(live.map((id) => [resolveId(id), ctx.expected(id)])),
            },
          })
        },
      ],
      done,
    })
  }

  // One request whatever the count: a multi-delete is one command on the server (POST
  // /api/entries/delete), all or nothing, with one correlation id and so one undo step.
  const remove: DayCommands['remove'] = async (ids, base) => {
    const gone = new Set(ids)
    await run({
      op: { apply: (es, r) => es.filter((e) => !gone.has(e.id) && ![...gone].some((g) => r(g) === e.id)) },
      touches: ids,
      base,
      requests: [
        (ctx) => {
          const live = ids.filter((id) => ctx.entry(id))
          if (live.length === 0) return undefined
          if (live.length === 1) {
            const e = ctx.entry(live[0])!
            return api.DELETE('/api/entries/{id}', { signal: ctx.signal, params: { path: { id: e.id }, query: { expected_version: ctx.expected(live[0]) } } })
          }
          return api.POST('/api/entries/delete', { signal: ctx.signal,
            body: {
              entry_ids: live.map(resolveId),
              expected_versions: Object.fromEntries(live.map((id) => [resolveId(id), ctx.expected(id)])),
            },
          })
        },
      ],
      done: ids.length === 1 ? 'Entry deleted.' : `${ids.length} entries deleted.`,
    })
  }

  const split: DayCommands['split'] = async (id, at, base) => {
    const tmp = newTempId()
    await run({
      op: { apply: (es, r) => es.flatMap((e) => (e.id !== r(id) ? [e] : (splitEntry(e, at, tmp) ?? [e]))) },
      touches: [id],
      base,
      requests: [
        (ctx) => {
          const e = ctx.entry(id)
          if (!e) return undefined
          return api.POST('/api/entries/{id}/split', { signal: ctx.signal, params: { path: { id: e.id } }, body: { at: formatInstant(at), expected_version: ctx.expected(id) } })
        },
      ],
      // The reply holds both pieces: the first keeps the entry's id; the other is the new one.
      bind: (r) => {
        const second = r.entries.find((e) => e.id !== resolveId(id))
        if (second) bindTempId(tmp, second.id)
      },
      makes: [tmp],
      done: 'Entry split.',
    })
  }

  const merge: DayCommands['merge'] = async (a, b, base) => {
    await run({
      op: {
        apply: (es, r) => {
          const x = es.find((e) => e.id === r(a))
          const y = es.find((e) => e.id === r(b))
          if (!x || !y) return es
          const m = mergeEntries(x, y)
          const drop = m.id === x.id ? y.id : x.id
          return es.filter((e) => e.id !== drop).map((e) => (e.id === m.id ? m : e))
        },
      },
      touches: [a, b],
      base,
      requests: [
        (ctx) => {
          const x = ctx.entry(a)
          const y = ctx.entry(b)
          if (!x || !y) return undefined
          return api.POST('/api/entries/merge', { signal: ctx.signal,
            body: { entry_ids: [x.id, y.id], expected_versions: { [x.id]: ctx.expected(a), [y.id]: ctx.expected(b) } },
          })
        },
      ],
      done: 'Entries merged.',
    })
  }

  // Duplicates the entry as the user sees it, pending edits included (D right after M copies the
  // merged entry, not the cached pieces). The create is queued behind those edits. If one of them
  // fails, what was shown (and copied) never happened: the copy is then not made, and a toast and
  // an announcement say so (simpler, and less surprising, than copying something else).
  const duplicate: DayCommands['duplicate'] = async (id) => {
    const pending = overlayStore.get(date)
    const cached = qc.getQueryData<DayModel>(dayQueryKey(date))?.entries ?? []
    const e = applyOps(cached, pending, resolveId).find((x) => x.id === id || x.id === resolveId(id))
    if (!e) {
      notSaved(ENTRY_GONE)
      return
    }
    // Only a failure of a command on this entry (one that touched or made it, queued before the
    // copy) means the copy is of something that never happened.
    const since = Math.min(...pending.map((o) => o.seq)) - 1
    const precondition = pending.length ? (q: DayQueue) => (failedSince(q, since, id) ? DUPLICATE_STALE : undefined) : undefined
    await createWith(duplicateRange(e), { project_id: e.project_id, task_id: e.task_id, billable: e.billable, description: e.description }, precondition)
  }

  const snap: DayCommands['snap'] = async (ids, grid, sctx, base) => {
    await run({
      op: { apply: (es, r) => snapEntries(es, new Set(ids.map(r)), { ...sctx, gridMinutes: grid }) },
      touches: ids,
      base,
      requests: [
        (ctx) => {
          const live = ids.filter((id) => ctx.entry(id))
          if (live.length === 0) return undefined
          return api.POST('/api/entries/snap', { signal: ctx.signal,
            body: {
              entry_ids: live.map(resolveId),
              grid_minutes: grid,
              expected_versions: Object.fromEntries(live.map((id) => [resolveId(id), ctx.expected(id)])),
            },
          })
        },
      ],
      done: ids.length === 1 ? 'Entry snapped to the grid.' : `${ids.length} entries snapped to the grid.`,
    })
  }

  const accept: DayCommands['accept'] = async (ids) => {
    const day = qc.getQueryData<DayModel>(dayQueryKey(date))
    if (!day) {
      notSaved('Not accepted: the day is not loaded yet.')
      return
    }
    // A suggestion a pending accept or dismiss already consumed is no longer offered: accepting it
    // again would add a second local entry (and a 422 once the first command lands).
    const hidden = hiddenProposals(overlayStore.get(date))
    const proposals = (ids === 'all' ? day.proposals : day.proposals.filter((p) => ids.includes(p.id))).filter((p) => !hidden.has(p.id))
    if (proposals.length === 0) {
      notSaved(ids === 'all' ? 'There are no suggestions to accept.' : 'Not accepted: that suggestion is no longer offered.')
      return
    }
    const locals: Entry[] = proposals.map((p) => ({
      id: newTempId(),
      version: 0,
      date,
      start: p.start,
      end: p.end,
      project_id: p.key.project_id,
      task_id: p.key.task_id,
      billable: p.key.billable,
      description: p.description,
      origin: 'proposal',
    }))
    const shown = applyOps(day.entries, overlayStore.get(date), resolveId)
    const touches = acceptedMerges(day, shown, locals).flatMap(({ survivor, absorbed }) => [survivor.id, ...absorbed.map((e) => e.id)])
    await run({
      op: {
        apply: (es, resolve) => {
          const pending = locals.filter((l) => resolve(l.id) === l.id)
          const merges = acceptedMerges(day, es, pending)
          const removed = new Set(merges.flatMap(({ absorbed }) => absorbed.map((e) => e.id)))
          const survivors = new Map(merges.map(({ survivor }) => [survivor.id, survivor]))
          return [...es, ...pending].filter((e) => !removed.has(e.id)).map((e) => survivors.get(e.id) ?? e)
        },
        hideProposals: proposals.map((p) => p.id),
      },
      touches: touches.filter((id) => shown.some((e) => e.id === id)),
      requests: [
        (ctx) => {
          const d = ctx.day()
          if (!d) return undefined
          return api.POST('/api/days/{date}/accept', { signal: ctx.signal,
            params: { path: { date } },
            body: ids === 'all' ? { all: true, inputs_hash: d.inputs_hash } : { proposal_ids: proposals.map((p) => p.id), inputs_hash: d.inputs_hash },
          })
        },
      ],
      makes: locals.map((l) => l.id),
      bind: (r) => {
        for (const [tmp, real] of matchCreated(locals, r.entries)) bindTempId(tmp, real)
      },
      done: proposals.length === 1 ? 'Suggestion accepted.' : `${proposals.length} suggestions accepted.`,
    })
  }

  const dismiss: DayCommands['dismiss'] = async (ids) => {
    await run({
      op: { apply: (es) => es, hideProposals: ids },
      touches: [],
      requests: [(ctx) => api.POST('/api/days/{date}/dismiss', { signal: ctx.signal, params: { path: { date } }, body: { proposal_ids: ids } })],
      done: ids.length === 1 ? 'Suggestion dismissed.' : `${ids.length} suggestions dismissed.`,
    })
  }

  // Day-stream commands: nothing to apply optimistically to entries; the day is refetched when
  // the queue drains (gap marks and conflicts come from the DayModel).
  const dayCommand = async (request: Request, done: string, onRequestFailure?: () => void) =>
    (await runCommand(qc, date, { op: { apply: (es) => es }, touches: [], requests: [request], done }, onRequestFailure)) !== undefined

  // A refused write can start a recovery read. Settle the card as soon as its write fails.
  const conflictCommand = (request: Request, done: string) =>
    new Promise<boolean>((resolve, reject) => {
      dayCommand(request, done, () => resolve(false)).then(resolve, reject)
    })

  const markGap: DayCommands['markGap'] = (range, kind, done = 'Gap marked.') =>
    dayCommand((ctx) => api.POST('/api/gaps', { signal: ctx.signal, body: { date, start: formatInstant(range.start), end: formatInstant(range.end), kind } }), done)

  const unmarkGap: DayCommands['unmarkGap'] = (gapId) =>
    dayCommand((ctx) => api.DELETE('/api/gaps/{gap_id}', { signal: ctx.signal, params: { path: { gap_id: gapId } } }), 'Gap mark removed.')

  const ignoreConflict: DayCommands['ignoreConflict'] = (id) =>
    conflictCommand(
      (ctx) => api.POST('/api/days/{date}/conflicts/{id}/ignore', { signal: ctx.signal, params: { path: { date, id } } }),
      'Conflict ignored.',
    )

  const resolveConflict: DayCommands['resolveConflict'] = (id, resolution, selection, done = 'Conflict resolved.') =>
    conflictCommand(
      (ctx) => api.POST('/api/days/{date}/conflicts/{id}/resolve', { signal: ctx.signal, params: { path: { date, id } }, body: { resolution, ...selection } }),
      done,
    )

  const reopen: DayCommands['reopen'] = async () => {
    // Taken first: the refetch below shows the day open, which forgets refused edits.
    const retry = refused.get(date)
    let reply: { error?: unknown; response: Response }
    const ctrl = new AbortController()
    try {
      reply = await withTimeout(api.POST('/api/days/{date}/reopen', { params: { path: { date } }, signal: ctrl.signal }), ctrl)
    } catch (e) {
      const msg =
        thrown(e, ctrl) === 'timeout' ? 'The tally daemon did not answer in time; the day may or may not be reopened. The latest version is shown.' : 'Could not reach the tally daemon.'
      toast(msg, 'error')
      announce(msg, 'polite')
      void invalidateDays(qc, [date])
      return false
    }
    if (!reply.response.ok) {
      toast(errorDetail(reply.error) ?? `Could not reopen the day (${reply.response.status}).`, 'error')
      return false
    }
    refused.delete(date)
    if (!(await refreshWithin(qc, date, () => qc.refetchQueries(dayPredicate(date))))) notSaved(RELOAD_LATE)
    if (!retry) {
      announce('Day reopened.', 'polite')
      return true
    }
    announce('Day reopened. Retrying your edit.', 'polite')
    // Versions are captured again from the refetched day (reopening changes no entry).
    await runCommand(qc, retry.queue, { ...retry.cmd, base: undefined })
    return true
  }

  return {
    create,
    patch,
    setRange,
    move,
    remove,
    split,
    merge,
    duplicate,
    snap,
    accept,
    dismiss,
    undo: async () => {
      await runUndoRedo(qc, date, 'undo')
    },
    redo: async () => {
      await runUndoRedo(qc, date, 'redo')
    },
    markGap,
    unmarkGap,
    ignoreConflict,
    resolveConflict,
    reopen,
  }
}

/** Commands for `date`. Optimistic state is read with `useOverlay(date)`. */
export function useDayCommands(date: string): DayCommands {
  const qc = useQueryClient()
  const stack = useUndoState()
  const base = useMemo(() => createDayCommands(qc, date), [qc, date])
  return useMemo(() => ({ ...base, canUndo: stack.undo.length > 0, canRedo: stack.redo.length > 0 }), [base, stack])
}
