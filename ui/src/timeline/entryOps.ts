// Pure edit maths for the timeline (PLAN.md §8.2 client-side model): snapping, moves, resizes,
// creates, splits, merges and shifts are computed here with intervals.ts for instant feedback, and
// the same results are sent to the API.
import type { Entry } from '@/api/types'
import type { NewEntryFields } from './commands'
import type { TLBlock } from './model'
import { MINUTE, formatInstant, nextLine, parseInstant, prevLine, snap, split, type Instant, type Interval } from '@/lib/intervals'

/** What snapping needs: the day's zone and grid, and whether Alt asked for 1-minute precision. */
export interface SnapContext {
  tz: string
  gridMinutes: number
  precise?: boolean
  /** The day's bounds; gestures never move an edge outside them. */
  bounds?: Interval
}

/** Keeps `i` inside `bounds`, shifting it (when it fits) rather than shrinking it. */
export function clampMove(i: Interval, bounds?: Interval): Interval {
  if (!bounds) return i
  const len = i.end - i.start
  if (len >= bounds.end - bounds.start) return { ...bounds }
  if (i.start < bounds.start) return { start: bounds.start, end: bounds.start + len }
  if (i.end > bounds.end) return { start: bounds.end - len, end: bounds.end }
  return i
}

function clampT(t: Instant, bounds?: Interval): Instant {
  return bounds ? Math.min(Math.max(t, bounds.start), bounds.end) : t
}

/** The grid in effect (1 minute when precise). */
export function effectiveGrid(ctx: SnapContext): number {
  return ctx.precise ? 1 : ctx.gridMinutes
}

/** Snaps an instant to the nearest line of the effective grid. */
export function snapNearest(t: Instant, ctx: SnapContext): Instant {
  return snap(t, ctx.tz, effectiveGrid(ctx), 'nearest')
}

/** Moves `orig` by `delta` ms with its start snapped; the duration is kept. */
export function moveInterval(orig: Interval, delta: number, ctx: SnapContext): Interval {
  const start = snapNearest(orig.start + delta, ctx)
  return clampMove({ start, end: start + (orig.end - orig.start) }, ctx.bounds)
}

/** Moves the start or end edge of `orig` to `t`, snapped, keeping at least one grid step. */
export function resizeInterval(orig: Interval, edge: 'start' | 'end', t: Instant, ctx: SnapContext): Interval {
  const g = effectiveGrid(ctx)
  const c = clampT(t, ctx.bounds)
  if (edge === 'end') {
    const end = Math.max(snapNearest(c, ctx), nextLine(orig.start, ctx.tz, g))
    return { start: orig.start, end: clampT(end, ctx.bounds) }
  }
  const start = Math.min(snapNearest(c, ctx), prevLine(orig.end, ctx.tz, g))
  return { start: clampT(start, ctx.bounds), end: orig.end }
}

/** The interval a click-drag from `anchor` to `t` creates: snapped, at least one grid step. */
export function createInterval(anchor: Instant, t: Instant, ctx: SnapContext): Interval {
  const g = effectiveGrid(ctx)
  const lo = clampT(Math.min(anchor, t), ctx.bounds)
  const hi = clampT(Math.max(anchor, t), ctx.bounds)
  const start = snap(lo, ctx.tz, g, 'floor')
  const end = Math.max(snap(hi, ctx.tz, g, 'ceil'), nextLine(start, ctx.tz, g))
  return clampMove({ start, end }, ctx.bounds)
}

/** An evidence block's range snapped for a new entry (nearest lines, at least one step). */
export function snapRange(i: Interval, ctx: SnapContext): Interval {
  const start = snapNearest(i.start, ctx)
  const end = Math.max(snapNearest(i.end, ctx), nextLine(start, ctx.tz, effectiveGrid(ctx)))
  return clampMove({ start, end }, ctx.bounds)
}

/** One grid step of keyboard movement: to the next (dir 1) or previous (dir -1) line. */
export function stepLine(t: Instant, dir: 1 | -1, ctx: SnapContext): Instant {
  const g = effectiveGrid(ctx)
  return dir > 0 ? nextLine(t, ctx.tz, g) : prevLine(t, ctx.tz, g)
}

/** Keyboard move by one step: the start steps to the adjacent line and the duration is kept. */
export function stepMove(i: Interval, dir: 1 | -1, ctx: SnapContext): Interval {
  const start = stepLine(i.start, dir, ctx)
  return clampMove({ start, end: start + (i.end - i.start) }, ctx.bounds)
}

/** Keyboard resize by one step; never collapses the interval. */
export function stepResize(i: Interval, edge: 'start' | 'end', dir: 1 | -1, ctx: SnapContext): Interval {
  if (edge === 'end') {
    const end = clampT(stepLine(i.end, dir, ctx), ctx.bounds)
    return end > i.start ? { start: i.start, end } : i
  }
  const start = clampT(stepLine(i.start, dir, ctx), ctx.bounds)
  return start < i.end ? { start, end: i.end } : i
}

/**
 * Where `S` splits an entry: at `cursor` (snapped) when given and strictly inside, else at the grid
 * line nearest the midpoint, else at the whole minute nearest the midpoint. Undefined when the entry
 * is too short to split.
 */
export function splitPoint(i: Interval, ctx: SnapContext, cursor?: Instant): Instant | undefined {
  const inside = (x: Instant) => x > i.start && x < i.end
  if (cursor !== undefined) {
    const c = snapNearest(cursor, ctx)
    if (inside(c)) return c
  }
  const mid = i.start + (i.end - i.start) / 2
  const onGrid = snap(mid, ctx.tz, ctx.gridMinutes, 'nearest')
  if (inside(onGrid)) return onGrid
  const minute = Math.round(mid / MINUTE) * MINUTE
  return inside(minute) ? minute : undefined
}

/** Interval of an entry. */
export function entryInterval(e: Pick<Entry, 'start' | 'end'>): Interval {
  return { start: parseInstant(e.start), end: parseInstant(e.end) }
}

/** Returns `e` with a new range. */
export function withRange(e: Entry, i: Interval): Entry {
  return { ...e, start: formatInstant(i.start), end: formatInstant(i.end) }
}

/** Local split: the first piece keeps the id; the second gets `newId`. */
export function splitEntry(e: Entry, at: Instant, newId: string): [Entry, Entry] | undefined {
  const pieces = split(entryInterval(e), [at])
  if (pieces.length !== 2) return undefined
  return [withRange(e, pieces[0]), { ...withRange(e, pieces[1]), id: newId, version: 0 }]
}

/** Local merge: the earlier entry spans both; the later one is removed. */
export function mergeEntries(a: Entry, b: Entry): Entry {
  const x = entryInterval(a)
  const y = entryInterval(b)
  const first = x.start <= y.start ? a : b
  return withRange(first, { start: Math.min(x.start, y.start), end: Math.max(x.end, y.end) })
}

/** The entry after `e` in time order, if any (what `M` merges with). */
export function nextEntry(entries: readonly Entry[], e: Entry): Entry | undefined {
  const s = parseInstant(e.start)
  return [...entries]
    .filter((o) => o.id !== e.id && parseInstant(o.start) >= s)
    .sort((a, b) => parseInstant(a.start) - parseInstant(b.start) || a.id.localeCompare(b.id))[0]
}

/** Shifts entries by `delta` ms. */
export function shiftEntries(entries: readonly Entry[], ids: ReadonlySet<string>, delta: number): Entry[] {
  return entries.map((e) => {
    if (!ids.has(e.id)) return e
    const i = entryInterval(e)
    return withRange(e, { start: i.start + delta, end: i.end + delta })
  })
}

/** Snaps the given entries to the grid (nearest lines; at least one step long). */
export function snapEntries(entries: readonly Entry[], ids: ReadonlySet<string>, ctx: SnapContext): Entry[] {
  return entries.map((e) => (ids.has(e.id) ? withRange(e, snapRange(entryInterval(e), { ...ctx, precise: false })) : e))
}

/** A duplicate placed right after the original, same length. */
export function duplicateRange(e: Entry): Interval {
  const i = entryInterval(e)
  return { start: i.end, end: i.end + (i.end - i.start) }
}

/**
 * The entry "Create entry" makes from a meeting or activity block: its range snapped to the grid,
 * the project and task chosen (`chosen`, exactly as the picker shows them; the block's own
 * mapping when omitted) and, for a meeting, its title as the description. Billable follows the
 * block's mapping only while the project is the block's.
 */
export function entryFromBlock(
  b: TLBlock,
  ctx: SnapContext,
  chosen: { project_id?: string; task_id?: string } = { project_id: b.key?.project_id || undefined, task_id: b.key?.task_id },
): { range: Interval; fields: NewEntryFields } {
  return {
    range: snapRange({ start: b.start, end: b.end }, ctx),
    fields: {
      project_id: chosen.project_id,
      task_id: chosen.task_id,
      billable: chosen.project_id && chosen.project_id === b.key?.project_id ? b.key.billable : undefined,
      description: b.kind === 'meeting' ? b.title : undefined,
    },
  }
}
