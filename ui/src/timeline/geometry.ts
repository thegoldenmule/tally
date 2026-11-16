// Time <-> position maths for the horizontal axis, row packing for overlapping blocks, and the
// merging of a project lane's Claude turns into spans.
import type { DayModel } from '@/api/types'
import { HOUR, grid, intersect, parseInstant, snap, union, type Instant, type Interval } from '@/lib/intervals'

/** Zoom: work hours (padded) or the whole local day (23–25 h). */
export type Zoom = 'work' | 'day'

/** The visible window for a day and zoom. Work zoom also stretches to show every item. */
export function viewWindow(day: DayModel, zoom: Zoom, items: readonly Interval[] = []): Interval {
  const bounds = { start: parseInstant(day.start), end: parseInstant(day.end) }
  if (zoom === 'day') return bounds
  const work = union(day.work_hours.map((w) => ({ start: parseInstant(w.start), end: parseInstant(w.end) })))
  const all = union([...work, ...items.filter((i) => i.end > i.start)])
  if (all.length === 0) return bounds
  const tz = day.timezone
  const start = snap(all[0].start - HOUR, tz, 60, 'floor')
  const end = snap(all[all.length - 1].end + HOUR, tz, 60, 'ceil')
  return intersect([{ start, end }], [bounds])[0] ?? bounds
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
 * read as one block: a span joins the run before it when both have the same group and either the
 * gap between them is short (`isShort`) or `bridged` says the time between them still counted.
 * Spans that touch with the same group join too. A change of group always ends a run. Returns the
 * runs as lists of indices into `spans`.
 */
export function joinSpans<T>(
  spans: readonly Span<T>[],
  isShort: (gap: Interval) => boolean,
  bridged: (group: string, gap: Interval) => boolean,
): number[][] {
  const runs: number[][] = []
  spans.forEach((s, i) => {
    const run = runs[runs.length - 1]
    const prev = run && spans[run[run.length - 1]]
    const gap = prev && { start: prev.end, end: s.start }
    if (prev && prev.group === s.group && gap!.end >= gap!.start && (gap!.end === gap!.start || isShort(gap!) || bridged(s.group, gap!))) run.push(i)
    else runs.push([i])
  })
  return runs
}
