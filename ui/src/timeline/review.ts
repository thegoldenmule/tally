// End-of-day review (PLAN.md §8.3): what is still unresolved on a day, and when the day becomes
// "ready for review" (review_time on that day, in the day's zone).
//
// `unresolvedItems` is the one definition of "unresolved", the same as the daemon's
// daymodel.Unresolved (which the week view's `unresolved` count uses): the day's gaps, its
// conflicts (ignored ones are already left out), its own entries without a project, and its
// low-confidence suggestions. Review mode's block filter shows exactly those items, plus every
// block a conflict involves.
import { useEffect, useState } from 'react'
import { $api } from '@/api/client'
import type { Conflict, DayModel, Entry, Gap, Proposal } from '@/api/types'
import { addDays, dayStart, localDateOf, type Instant } from '@/lib/intervals'
import { fromWallClock } from '@/lib/time'
import type { BlockFilter, TLBlock } from './model'

/** The unresolved items of a day, by kind. */
export interface Unresolved {
  gaps: Gap[]
  conflicts: Conflict[]
  /** The day's own entries (not a neighbouring day's) that have no project. */
  needsProject: Entry[]
  lowConfidence: Proposal[]
  /** The number of items (the week view's `unresolved`). */
  count: number
}

/** The unresolved items of `day`; `entries` defaults to the day's (pass the optimistic list). */
export function unresolvedItems(day: DayModel, entries: Entry[] = day.entries, hiddenProposals: ReadonlySet<string> = new Set()): Unresolved {
  const needsProject = entries.filter((e) => e.date === day.date && !e.project_id)
  const lowConfidence = day.proposals.filter((p) => p.confidence === 'low' && !hiddenProposals.has(p.id))
  return {
    gaps: day.gaps,
    conflicts: day.conflicts,
    needsProject,
    lowConfidence,
    count: day.gaps.length + day.conflicts.length + needsProject.length + lowConfidence.length,
  }
}

/** Whether a timeline block is an unresolved item, or is involved in a conflict. */
export function isUnresolvedBlock(b: TLBlock, day: DayModel): boolean {
  if (b.kind === 'gap') return true
  if (b.conflictIds.length > 0) return true
  if (b.kind === 'entry') {
    const e = b.ref as Entry
    return !e.project_id && e.date === day.date
  }
  return b.kind === 'proposal' && (b.ref as Proposal).confidence === 'low'
}

/** Review mode's filter: only unresolved blocks are shown. */
export const reviewFilter: BlockFilter = isUnresolvedBlock

/** A short sentence of what is left, e.g. "2 gaps, 1 conflict and 1 entry without a project". */
export function describeUnresolved(u: Unresolved): string {
  const parts = [
    plural(u.gaps.length, 'gap'),
    plural(u.conflicts.length, 'conflict'),
    u.needsProject.length ? `${u.needsProject.length} ${u.needsProject.length === 1 ? 'entry' : 'entries'} without a project` : '',
    plural(u.lowConfidence.length, 'low-confidence suggestion'),
  ].filter(Boolean)
  if (parts.length === 0) return 'Nothing left to resolve'
  return parts.length === 1 ? parts[0] : `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`
}

/**
 * Review mode's one-line summary in the day header: the day is approved, nothing is left (ready to
 * approve), or what is left. Short, since its slot may be narrow; it sits beside the pressed Review
 * toggle, so it need not say that review mode is on.
 */
export function reviewSummary(u: Unresolved, approved: boolean): string {
  if (approved) return 'This day is approved'
  if (u.count === 0) return 'Nothing left to resolve: ready to approve'
  return `${describeUnresolved(u)} left`
}

function plural(n: number, word: string): string {
  return n === 0 ? '' : `${n} ${word}${n === 1 ? '' : 's'}`
}

/**
 * The instant at which `date` becomes ready for review: `reviewTime` (`HH:MM`) on that day in
 * `tz` (the daemon's daymodel.ReadyForReview). Undefined for a malformed time.
 */
export function reviewInstant(date: string, tz: string, reviewTime: string): Instant | undefined {
  if (!/^\d{1,2}:\d{2}$/.test(reviewTime)) return undefined
  try {
    return fromWallClock(date, reviewTime, tz)
  } catch {
    return undefined
  }
}

/** Whether `date` is ready for review at `now`. */
export function isReadyForReview(date: string, tz: string, reviewTime: string, now: Instant): boolean {
  const at = reviewInstant(date, tz, reviewTime)
  return at !== undefined && now >= at
}

/**
 * The longest single wait for a wall-clock boundary. Browser timers run on a monotonic clock that
 * stops while the machine sleeps (macOS), so one long setTimeout fires late by the sleep's length;
 * waiting in steps of at most a minute re-reads the wall clock soon after a wake or a clock jump
 * (WP P5-time).
 */
const RECHECK = 60_000

/** The delay until wall-clock instant `at`, in steps of at most {@link RECHECK}. */
function waitFor(at: Instant): number {
  return Math.min(RECHECK, Math.max(0, at - Date.now()) + 50)
}

/**
 * Calls `onPassed` once the wall clock reaches `at`, re-reading it every {@link RECHECK} at most;
 * returns the cancel function.
 */
function whenPassed(at: Instant, onPassed: (now: Instant) => void): () => void {
  let id = setTimeout(function step() {
    const t = Date.now()
    if (t >= at) onPassed(t)
    else id = setTimeout(step, waitFor(at))
  }, waitFor(at))
  return () => clearTimeout(id)
}

/**
 * Re-renders at `at` (and returns whether it has passed), so a badge appears at the review_time
 * boundary without a reload.
 */
export function usePassed(at: Instant | undefined): boolean {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (at === undefined || now >= at) return
    // Short of the boundary: wait for it (re-rendering only when it is reached). At or past it
    // already (the boundary moved, the machine slept or the clock jumped): the next step updates.
    return whenPassed(at, setNow)
  }, [at, now])
  return at !== undefined && now >= at
}

/** What {@link useTodayReview} reports. */
export interface TodayReview {
  today: string
  /** Today is ready for review and not approved (the nav badge). */
  ready: boolean
  /** Whether an open `date` is ready for review now (the week view's badge). */
  readyOn(date: string): boolean
}

/**
 * Today's review state from today's DayModel (the query the day view shares; SSE day.changed and
 * days.changed refresh it, so approving or changing review_time updates every badge), with a
 * re-render at today's review_time.
 */
export function useTodayReview(): TodayReview {
  // "Today" is in the configured zone (the daemon's), not necessarily the browser's.
  const today = useLocalToday(useSettingsZone())
  const q = $api.useQuery('get', '/api/days/{date}', { params: { path: { date: today } } })
  const day = q.data
  const ready = useReviewBadge(day)
  const passed = usePassed(day ? reviewInstant(today, day.timezone, day.settings.review_time) : undefined)
  return {
    today,
    ready,
    readyOn: (date) => (day ? date < today || (date === today && (passed || day.ready_for_review)) : false),
  }
}

/**
 * The IANA zone days are computed in: the daemon's `resolved_timezone` when it sent one (for
 * "system" that is the daemon's own zone), else an explicit timezone setting, else (not loaded
 * yet, or a daemon that cannot name its system zone) the browser's.
 */
export function zoneOf(setting: string | undefined, resolved?: string): string {
  if (resolved) return resolved
  return setting && setting !== 'system' ? setting : Intl.DateTimeFormat().resolvedOptions().timeZone
}

/** The settings zone ({@link zoneOf} of GET /api/settings), for screens without a DayModel. */
export function useSettingsZone(): string {
  const s = $api.useQuery('get', '/api/settings').data
  return zoneOf(s?.timezone, s?.resolved_timezone)
}

/** Today's date in `tz`, re-evaluated at each local midnight. */
export function useLocalToday(tz: string): string {
  const [now, setNow] = useState(() => Date.now())
  const today = localDateOf(now, tz)
  useEffect(() => whenPassed(dayStart(addDays(today, 1), tz), setNow), [today, tz])
  return today
}

/**
 * Whether the "Ready for review" badge shows for a day: it is not approved, and either the daemon
 * says so or review_time has passed since the day was fetched.
 */
export function useReviewBadge(day: Pick<DayModel, 'date' | 'timezone' | 'status' | 'ready_for_review'> & { settings: { review_time: string } } | undefined): boolean {
  const at = day ? reviewInstant(day.date, day.timezone, day.settings.review_time) : undefined
  const passed = usePassed(at)
  if (!day || day.status === 'approved') return false
  return day.ready_for_review || passed
}
