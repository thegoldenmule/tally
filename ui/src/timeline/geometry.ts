// Time <-> position maths for the horizontal axis, and row packing for overlapping blocks.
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
