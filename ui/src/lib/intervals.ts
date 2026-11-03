/**
 * Interval algebra for the timeline editor. Mirrors `internal/intervals` (Go) and passes the
 * shared vectors in `testdata/vectors/intervals` (contract C5, PLAN.md §8.2). Instants are epoch
 * milliseconds; intervals are half-open `[start, end)`.
 *
 * Time zone maths uses `Intl.DateTimeFormat` wall-clock parts, so it follows the browser's tzdata,
 * exactly like `@date-fns/tz` does. Grid lines follow the rules in the vectors README: a wall time
 * that does not exist yields no line, a repeated wall time yields two, and the start of each local
 * day is always a line.
 */

/** An epoch-millisecond instant. */
export type Instant = number

/** A half-open interval `[start, end)` in epoch milliseconds. Empty when `start >= end`. */
export interface Interval {
  start: Instant
  end: Instant
}

/** A local calendar date, `YYYY-MM-DD`. */
export type LocalDate = string

/** How `snap` picks a grid line. */
export type SnapMode = 'floor' | 'ceil' | 'nearest'

/** One output piece of `sweep`. */
export interface SweepPiece extends Interval {
  keys: string[]
}

/** A keyed interval set, the input of `sweep`. */
export interface KeyedSet {
  key: string
  intervals: Interval[]
}

const SECOND = 1000
const MINUTE = 60 * SECOND
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR

/** Builds an interval. */
export function iv(start: Instant, end: Instant): Interval {
  return { start, end }
}

/** Reports whether the interval is empty. */
export function isEmpty(i: Interval): boolean {
  return i.start >= i.end
}

/** Duration of an interval in milliseconds (0 when empty). */
export function duration(i: Interval): number {
  return Math.max(0, i.end - i.start)
}

/** Reports whether two intervals share at least one instant (touching does not count). */
export function overlaps(a: Interval, b: Interval): boolean {
  return a.start < b.end && b.start < a.end && !isEmpty(a) && !isEmpty(b)
}

/** Drops empty intervals, sorts, and merges intervals that overlap or touch. */
export function union(a: readonly Interval[]): Interval[] {
  const sorted = a.filter((i) => !isEmpty(i)).sort((x, y) => x.start - y.start || x.end - y.end)
  const out: Interval[] = []
  for (const i of sorted) {
    const last = out[out.length - 1]
    if (last && i.start <= last.end) {
      last.end = Math.max(last.end, i.end)
    } else {
      out.push({ start: i.start, end: i.end })
    }
  }
  return out
}

/** The instants in both `a` and `b`, normalized. */
export function intersect(a: readonly Interval[], b: readonly Interval[]): Interval[] {
  const x = union(a)
  const y = union(b)
  const out: Interval[] = []
  let i = 0
  let j = 0
  while (i < x.length && j < y.length) {
    const s = Math.max(x[i].start, y[j].start)
    const e = Math.min(x[i].end, y[j].end)
    if (s < e) out.push({ start: s, end: e })
    if (x[i].end < y[j].end) i++
    else j++
  }
  return union(out)
}

/** The instants in `a` and not in `b`, normalized. */
export function subtract(a: readonly Interval[], b: readonly Interval[]): Interval[] {
  const x = union(a)
  const y = union(b)
  const out: Interval[] = []
  let j = 0
  for (const i of x) {
    let cur = i.start
    while (j < y.length && y[j].end <= cur) j++
    let k = j
    while (k < y.length && y[k].start < i.end) {
      if (y[k].start > cur) out.push({ start: cur, end: y[k].start })
      cur = Math.max(cur, y[k].end)
      k++
    }
    if (cur < i.end) out.push({ start: cur, end: i.end })
  }
  return union(out)
}

/**
 * Cuts `interval` at every distinct instant strictly inside it. Pieces are in order and are not
 * coalesced. An empty interval yields no pieces.
 */
export function split(interval: Interval, at: readonly Instant[]): Interval[] {
  if (isEmpty(interval)) return []
  const cuts = [...new Set(at)].filter((t) => t > interval.start && t < interval.end).sort((a, b) => a - b)
  const out: Interval[] = []
  let cur = interval.start
  for (const t of cuts) {
    out.push({ start: cur, end: t })
    cur = t
  }
  out.push({ start: cur, end: interval.end })
  return out
}

/** `union(a)`, then joins neighbours whose gap is at most `maxGap` milliseconds, left to right. */
export function merge(a: readonly Interval[], maxGap: number): Interval[] {
  const out: Interval[] = []
  for (const i of union(a)) {
    const last = out[out.length - 1]
    if (last && i.start - last.end <= maxGap) last.end = Math.max(last.end, i.end)
    else out.push({ ...i })
  }
  return out
}

/**
 * Cuts the timeline at every edge and reports the keys active over each piece. Sets with the same
 * key are unioned; pieces with no key are dropped; touching pieces with identical keys are merged.
 */
export function sweep(sets: readonly KeyedSet[]): SweepPiece[] {
  const byKey = new Map<string, Interval[]>()
  for (const s of sets) byKey.set(s.key, [...(byKey.get(s.key) ?? []), ...s.intervals])
  const keyed = [...byKey.entries()].map(([key, list]) => ({ key, list: union(list) }))
  const edges = [...new Set(keyed.flatMap((k) => k.list.flatMap((i) => [i.start, i.end])))].sort((a, b) => a - b)
  const out: SweepPiece[] = []
  for (let n = 0; n + 1 < edges.length; n++) {
    const s = edges[n]
    const e = edges[n + 1]
    const keys = keyed
      .filter((k) => k.list.some((i) => i.start <= s && i.end >= e))
      .map((k) => k.key)
      .sort(compareBytes)
    if (keys.length === 0) continue
    const last = out[out.length - 1]
    if (last && last.end === s && sameKeys(last.keys, keys)) last.end = e
    else out.push({ start: s, end: e, keys })
  }
  return out
}

function compareBytes(a: string, b: string): number {
  const x = new TextEncoder().encode(a)
  const y = new TextEncoder().encode(b)
  for (let i = 0; i < Math.min(x.length, y.length); i++) {
    if (x[i] !== y[i]) return x[i] - y[i]
  }
  return x.length - y.length
}

function sameKeys(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((k, i) => k === b[i])
}

// ---------------------------------------------------------------------------------------------
// Time zones

const formatters = new Map<string, Intl.DateTimeFormat>()

function formatter(tz: string): Intl.DateTimeFormat {
  let f = formatters.get(tz)
  if (!f) {
    f = new Intl.DateTimeFormat('en-US', {
      timeZone: tz,
      hourCycle: 'h23',
      year: 'numeric',
      month: 'numeric',
      day: 'numeric',
      hour: 'numeric',
      minute: 'numeric',
      second: 'numeric',
      era: 'short',
    })
    formatters.set(tz, f)
  }
  return f
}

interface WallParts {
  year: number
  month: number
  day: number
  hour: number
  minute: number
  second: number
}

function wallParts(t: Instant, tz: string): WallParts {
  const p: Record<string, string> = {}
  for (const part of formatter(tz).formatToParts(new Date(t))) p[part.type] = part.value
  let year = Number(p.year)
  if (p.era === 'BC' || p.era === 'B') year = 1 - year
  return {
    year,
    month: Number(p.month),
    day: Number(p.day),
    hour: Number(p.hour) % 24,
    minute: Number(p.minute),
    second: Number(p.second),
  }
}

/** The wall-clock reading at `t` in `tz`, as epoch milliseconds of that wall time read as UTC. */
export function wallTime(t: Instant, tz: string): number {
  const w = wallParts(t, tz)
  const ms = ((t % SECOND) + SECOND) % SECOND
  return Date.UTC(w.year, w.month - 1, w.day, w.hour, w.minute, w.second) + ms
}

/** The UTC offset of `tz` at `t`, in milliseconds (local = UTC + offset). */
export function tzOffset(t: Instant, tz: string): number {
  return wallTime(t, tz) - t
}

/** The local calendar date of `t` in `tz`. */
export function localDateOf(t: Instant, tz: string): LocalDate {
  const w = wallParts(t, tz)
  return formatDate(w.year, w.month, w.day)
}

function formatDate(y: number, m: number, d: number): LocalDate {
  return `${String(y).padStart(4, '0')}-${String(m).padStart(2, '0')}-${String(d).padStart(2, '0')}`
}

/** Parses `YYYY-MM-DD` into its parts. Throws on malformed input. */
export function parseDate(d: LocalDate): { year: number; month: number; day: number } {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(d)
  if (!m) throw new Error(`intervals: bad date ${JSON.stringify(d)}`)
  return { year: Number(m[1]), month: Number(m[2]), day: Number(m[3]) }
}

/** The date `n` days after `d` (n may be negative). */
export function addDays(d: LocalDate, n: number): LocalDate {
  const { year, month, day } = parseDate(d)
  const t = new Date(Date.UTC(year, month - 1, day + n, 12))
  return formatDate(t.getUTCFullYear(), t.getUTCMonth() + 1, t.getUTCDate())
}

/**
 * The first instant whose local date in `tz` is `d`. Midnight when it exists; otherwise (a DST
 * jump that skips midnight, as in America/Santiago) the first instant after the jump. Mirrors
 * `model.LocalDate.Start`.
 */
export function dayStart(d: LocalDate, tz: string): Instant {
  const { year, month, day } = parseDate(d)
  const wall = Date.UTC(year, month - 1, day)
  const t = wall - tzOffset(wall - tzOffset(wall, tz), tz)
  if (localDateOf(t, tz) === d && localDateOf(t - SECOND, tz) !== d) return t
  // Binary search over whole seconds for the first instant whose local date is >= d.
  let lo = Math.floor((wall - 36 * HOUR) / SECOND)
  let hi = Math.floor((wall + 36 * HOUR) / SECOND)
  while (lo < hi) {
    const mid = lo + Math.floor((hi - lo) / 2)
    if (localDateOf(mid * SECOND, tz) >= d) hi = mid
    else lo = mid + 1
  }
  return lo * SECOND
}

/** `[start of d, start of the next date)`; 23 or 25 hours long on DST days. */
export function dayBounds(d: LocalDate, tz: string): Interval {
  return { start: dayStart(d, tz), end: dayStart(addDays(d, 1), tz) }
}

/** Splits `interval` at every local day start strictly inside it. */
export function splitDays(interval: Interval, tz: string): Interval[] {
  if (isEmpty(interval)) return []
  const cuts: Instant[] = []
  let d = addDays(localDateOf(interval.start, tz), 1)
  for (;;) {
    const s = dayStart(d, tz)
    if (s >= interval.end) break
    cuts.push(s)
    d = addDays(d, 1)
  }
  return split(interval, cuts)
}

interface OffsetSegment extends Interval {
  offset: number
}

/** Splits `window` into pieces over which the UTC offset of `tz` is constant. */
function offsetSegments(window: Interval, tz: string): OffsetSegment[] {
  const out: OffsetSegment[] = []
  let a = window.start
  let o = tzOffset(a, tz)
  let p = a
  // Probing hourly finds every transition: real zones never change offset twice within an hour.
  while (p < window.end) {
    const probe = Math.min(p + HOUR, window.end)
    if (tzOffset(probe, tz) === o) {
      p = probe
      continue
    }
    const s = findTransition(p, probe, o, tz)
    if (s < window.end) {
      out.push({ start: a, end: s, offset: o })
      a = s
      o = tzOffset(s, tz)
    }
    p = s
  }
  out.push({ start: a, end: window.end, offset: o })
  return out
}

/** The first instant in (a, b] whose offset differs from `o`, to the millisecond. */
function findTransition(a: Instant, b: Instant, o: number, tz: string): Instant {
  let lo = a
  let hi = b
  while (hi - lo > 1) {
    const mid = lo + Math.floor((hi - lo) / 2)
    if (tzOffset(mid, tz) === o) lo = mid
    else hi = mid
  }
  return hi
}

/** Every grid line `g` with `window.start <= g < window.end`, ascending. */
export function grid(tz: string, gridMinutes: number, window: Interval): Instant[] {
  if (!(gridMinutes > 0) || 1440 % gridMinutes !== 0) {
    throw new Error(`intervals: grid_minutes must divide 1440, got ${gridMinutes}`)
  }
  if (isEmpty(window)) return []
  const step = gridMinutes * MINUTE
  const lines = new Set<Instant>()
  for (const seg of offsetSegments(window, tz)) {
    const wallStart = seg.start + seg.offset
    const wallEnd = seg.end + seg.offset
    for (let w = Math.ceil(wallStart / step) * step; w < wallEnd; w += step) lines.add(w - seg.offset)
  }
  // The start of each local day is always a line, even where 00:00 is skipped.
  let d = localDateOf(window.start, tz)
  const lastDate = localDateOf(window.end - 1, tz)
  for (let guard = 0; d <= lastDate && guard < 400; guard++, d = addDays(d, 1)) {
    const s = dayStart(d, tz)
    if (s >= window.start && s < window.end) lines.add(s)
  }
  return [...lines].sort((a, b) => a - b)
}

/**
 * Snaps `t` to the grid. `floor` is the latest line `<= t`, `ceil` the earliest `>= t`, and
 * `nearest` the closer of the two in UTC time, with a tie going to the later line.
 */
export function snap(t: Instant, tz: string, gridMinutes: number, mode: SnapMode): Instant {
  const reach = gridMinutes * MINUTE + 3 * HOUR
  const lines = grid(tz, gridMinutes, { start: t - reach, end: t + reach + 1 })
  let floor = -Infinity
  let ceil = Infinity
  for (const g of lines) {
    if (g <= t) floor = g
    if (g >= t) {
      ceil = g
      break
    }
  }
  if (mode === 'floor') return floor
  if (mode === 'ceil') return ceil
  return t - floor < ceil - t ? floor : ceil
}

/** The first grid line strictly after `t`. */
export function nextLine(t: Instant, tz: string, gridMinutes: number): Instant {
  return snap(t + 1, tz, gridMinutes, 'ceil')
}

/** The last grid line strictly before `t`. */
export function prevLine(t: Instant, tz: string, gridMinutes: number): Instant {
  return snap(t - 1, tz, gridMinutes, 'floor')
}

// ---------------------------------------------------------------------------------------------
// Wire formats

/** Parses an RFC 3339 instant. Throws on an unparseable value. */
export function parseInstant(s: string): Instant {
  const t = Date.parse(s)
  if (Number.isNaN(t)) throw new Error(`intervals: bad instant ${JSON.stringify(s)}`)
  return t
}

/** Formats an instant as RFC 3339 UTC (`Z`), dropping fractional seconds when they are zero. */
export function formatInstant(t: Instant): string {
  const s = new Date(t).toISOString()
  return s.endsWith('.000Z') ? `${s.slice(0, -5)}Z` : s
}

/** Parses a Go-style duration (`"1h30m"`, `"10m"`, `"0s"`) into milliseconds. */
export function parseDuration(s: string): number {
  if (s === '0') return 0
  const re = /(\d+(?:\.\d+)?)(h|ms|m|s)/gy
  let total = 0
  let consumed = 0
  for (let m = re.exec(s); m; m = re.exec(s)) {
    const n = Number(m[1])
    total += m[2] === 'h' ? n * HOUR : m[2] === 'm' ? n * MINUTE : m[2] === 's' ? n * SECOND : n
    consumed = re.lastIndex
  }
  if (consumed !== s.length || s.length === 0) throw new Error(`intervals: bad duration ${JSON.stringify(s)}`)
  return total
}

/** Converts a wire interval (`{start, end}` RFC 3339 strings) to epoch milliseconds. */
export function fromWire(i: { start: string; end: string }): Interval {
  return { start: parseInstant(i.start), end: parseInstant(i.end) }
}

export { SECOND, MINUTE, HOUR, DAY }
