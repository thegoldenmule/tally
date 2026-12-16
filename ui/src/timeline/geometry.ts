// Time <-> position maths for the horizontal axis, row packing for overlapping blocks, and the
// merging of a project lane's agent turns into spans.
import type { DayModel } from '@/api/types'
import { grid, intersect, parseInstant, type Instant, type Interval } from '@/lib/intervals'
import { clockText, fromWallClock } from '@/lib/time'

/**
 * Zoom. `work`: the track covers the whole day at a scale where {@link WORKDAY} fills the visible
 * width, and scrolls sideways to the rest; `day`: the whole local day (23–25 h) fits the width.
 */
export type Zoom = 'work' | 'day'

/**
 * The stretch of the day (wall clock, `HH:MM`) that fills the visible track at `work` zoom, and
 * where the track is scrolled to when it opens. One constant, so it can change, or follow the
 * work-hours setting, in one place.
 */
export const WORKDAY = { start: '08:00', end: '17:00' } as const

/** The name of `work` zoom, from {@link WORKDAY}: `8 am–5 pm`. */
export function workdayLabel(): string {
  const text = (hhmm: string) => {
    const [h, m] = hhmm.split(':').map(Number)
    return clockText(h * 60 + m).replace(':00 ', ' ')
  }
  return `${text(WORKDAY.start)}–${text(WORKDAY.end)}`
}

/** The window the track covers, at either zoom: the whole local day (23–25 h). */
export function viewWindow(day: Pick<DayModel, 'start' | 'end'>): Interval {
  return { start: parseInstant(day.start), end: parseInstant(day.end) }
}

/** {@link WORKDAY} on this day as instants, clipped to the day. */
export function workdayWindow(day: Pick<DayModel, 'date' | 'timezone' | 'start' | 'end'>): Interval {
  const bounds = viewWindow(day)
  const w = { start: fromWallClock(day.date, WORKDAY.start, day.timezone), end: fromWallClock(day.date, WORKDAY.end, day.timezone) }
  return intersect([w], [bounds])[0] ?? bounds
}

/** The narrowest the workday is drawn at `work` zoom, px: on a very narrow screen it overflows instead. */
export const MIN_WORKDAY_PX = 360

/**
 * The track's width in px when `visiblePx` of it can be seen at once: the visible width itself at
 * `day` zoom; at `work` zoom, wide enough that `focus` fills the visible width less `marginPx` at
 * each end (so its edges stay clear of the drag auto-scroll zones), and never narrower than
 * {@link MIN_WORKDAY_PX}.
 */
export function trackWidth(view: Interval, focus: Interval, visiblePx: number, zoom: Zoom, marginPx = 0): number {
  if (zoom === 'day' || focus.end <= focus.start) return visiblePx
  const workdayPx = Math.max(visiblePx - 2 * marginPx, MIN_WORKDAY_PX)
  return (workdayPx * (view.end - view.start)) / (focus.end - focus.start)
}

/**
 * The horizontal scroll (px) `work` zoom opens a day at, for a track `trackPx` wide of which
 * `visiblePx` shows. The workday's start sits `marginPx` inside the left edge, unless:
 * - the day is today and now is outside the workday: now shows, `marginPx` inside the left edge
 *   before it, or inside the right edge after it;
 * - otherwise, no block (`blocks`) touches the workday but some exist: the first block shows.
 */
export function openingScroll(o: {
  view: Interval
  focus: Interval
  now: Instant
  blocks: readonly Interval[]
  trackPx: number
  visiblePx: number
  marginPx: number
}): number {
  const x = (t: Instant) => scrollFor(t, o.view, o.trackPx)
  const today = o.now >= o.view.start && o.now < o.view.end
  let px = x(o.focus.start) - o.marginPx
  if (today && o.now >= o.focus.end) px = x(o.now) - (o.visiblePx - o.marginPx)
  else if (today && o.now < o.focus.start) px = x(o.now) - o.marginPx
  else if (o.blocks.length && !o.blocks.some((b) => b.end > o.focus.start && b.start < o.focus.end))
    px = x(Math.min(...o.blocks.map((b) => b.start))) - o.marginPx
  return Math.max(0, px)
}

/** The horizontal scroll (px) that puts `t` at the left edge of a track `widthPx` wide showing `view`. */
export function scrollFor(t: Instant, view: Interval, widthPx: number): number {
  return ((t - view.start) / (view.end - view.start)) * widthPx
}

export const EIGHT_HOUR_WIDTH = 112
export const ADJUSTED_WIDTH = 140
export type FlagPosition = 'before' | 'left' | 'center' | 'right' | 'after'

/** Keep a label inside the visible track as its line approaches either edge. */
export function flagOffset(position: FlagPosition, width: number) {
  return position === 'left' ? 0 : position === 'right' ? width : width / 2
}

/** Place a label against its line, or offer a jump when outside the visible track. */
export function markerPosition(x: number, right: number, width: number): FlagPosition {
  // Allow for rounding of the scroller's width at the ends of the day.
  if (x < -1) return 'before'
  if (x > right + 1) return 'after'
  if (x < width / 2) return 'left'
  if (x > right - width / 2) return 'right'
  return 'center'
}

/** Horizontal position of `t` as a percentage of the window (may fall outside 0–100). */
export function pct(t: Instant, view: Interval): number {
  return ((t - view.start) / (view.end - view.start)) * 100
}

/** The instant under a client x coordinate. */
export function timeAt(clientX: number, rect: { left: number; width: number }, view: Interval): Instant {
  const f = rect.width > 0 ? (clientX - rect.left) / rect.width : 0
  return view.start + f * (view.end - view.start)
}

/** Hour lines in the window (for axis labels) and grid lines (for the background). */
export function axisLines(view: Interval, tz: string, gridMinutes: number): { hours: Instant[]; grid: Instant[] } {
  return { hours: grid(tz, 60, view), grid: gridMinutes >= 60 ? [] : grid(tz, gridMinutes, view) }
}

/** Row placement of overlapping blocks: `row` of `rows` within each overlap cluster. */
export function packRows<T extends { id: string; start: Instant; end: Instant }>(blocks: readonly T[]): Map<string, { row: number; rows: number }> {
  const out = new Map<string, { row: number; rows: number }>()
  const sorted = [...blocks].sort((a, b) => a.start - b.start || b.end - a.end)
  let cluster: T[] = []
  let clusterEnd = -Infinity
  let rowEnds: number[] = []
  const flush = () => {
    for (const b of cluster) out.set(b.id, { row: out.get(b.id)!.row, rows: rowEnds.length })
    cluster = []
    rowEnds = []
  }
  for (const b of sorted) {
    if (b.start >= clusterEnd && cluster.length) flush()
    let row = rowEnds.findIndex((end) => end <= b.start)
    if (row < 0) {
      row = rowEnds.length
      rowEnds.push(b.end)
    } else rowEnds[row] = b.end
    out.set(b.id, { row, rows: 0 })
    cluster.push(b)
    clusterEnd = Math.max(clusterEnd, b.end)
  }
  flush()
  return out
}

/** A run of time from {@link mergeSpans}, with every item that overlaps it. */
export interface Span<T> {
  start: Instant
  end: Instant
  group: string
  /** Every item that overlaps the span (an empty item: that touches it), whatever its group, in start order. */
  items: T[]
}

/**
 * Merges items that overlap or touch into spans covering their union, split where the group of
 * the time changes, so spans never overlap and the pieces of one run of activity stay adjacent.
 * `groupAt` names the group of each elementary stretch of time (between consecutive item edges and
 * `cuts`), given the items active in it in start order; the caller decides who owns the time. An
 * item belongs to every span it overlaps, whether or not it owns any of its time. Spans come in
 * time order.
 */
export function mergeSpans<T extends { id: string; start: Instant; end: Instant }>(
  items: readonly T[],
  groupAt: (at: Interval, active: readonly T[]) => string,
  cuts: readonly Instant[] = [],
): Span<T>[] {
  const byStart = (a: T, b: T) => a.start - b.start || a.id.localeCompare(b.id)
  const sorted = [...items].sort(byStart)
  const edges = [...new Set([...sorted.flatMap((x) => [x.start, x.end]), ...cuts])].sort((a, b) => a - b)
  const out: Span<T>[] = []
  let cur: Span<T> | undefined
  let next = 0
  let active: T[] = []
  for (let i = 0; i + 1 < edges.length; i++) {
    const at = { start: edges[i], end: edges[i + 1] }
    while (next < sorted.length && sorted[next].start <= at.start) active.push(sorted[next++])
    active = active.filter((x) => x.end > at.start)
    if (active.length === 0) continue
    const group = groupAt(at, active)
    if (!cur || cur.group !== group || cur.end !== at.start) out.push((cur = { start: at.start, end: at.start, group, items: [] }))
    cur.end = at.end
    for (const x of active) if (!cur.items.includes(x)) cur.items.push(x)
  }
  // An empty item owns no time: it joins the spans at its instant, or stands alone.
  for (const x of sorted) {
    if (x.end > x.start) continue
    const hosts = out.filter((s) => s.end > s.start && s.start <= x.start && x.start <= s.end)
    for (const h of hosts) h.items.push(x)
    if (!hosts.length) out.push({ start: x.start, end: x.start, group: groupAt({ start: x.start, end: x.start }, [x]), items: [x] })
  }
  for (const s of out) s.items.sort(byStart)
  return out.sort((a, b) => a.start - b.start || a.end - b.end)
}

/**
 * Groups consecutive spans (in time order, as {@link mergeSpans} returns them) into runs that
 * read as one block: a span joins the run before it when both have the same group and they touch
 * or `joins` accepts the gap between them. A change of group always ends a run. Returns the runs
 * as lists of indices into `spans`.
 */
export function joinSpans<T>(spans: readonly Span<T>[], joins: (group: string, gap: Interval) => boolean): number[][] {
  const runs: number[][] = []
  spans.forEach((s, i) => {
    const run = runs[runs.length - 1]
    const prev = run && spans[run[run.length - 1]]
    const gap = prev && { start: prev.end, end: s.start }
    if (gap && prev.group === s.group && gap.end >= gap.start && (gap.end === gap.start || joins(s.group, gap))) run.push(i)
    else runs.push([i])
  })
  return runs
}
