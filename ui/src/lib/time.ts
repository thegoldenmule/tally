// Display helpers. Every time on the day view is shown in the day's own time zone (DayModel.timezone),
// never the browser's, so a laptop in another zone still shows the tracked day's wall clock.
import { TZDate } from '@date-fns/tz'
import { format, getISOWeek, getISOWeekYear } from 'date-fns'
// Clock times use intervals.ts wall-clock maths (Intl), which also stays correct under fake
// clocks; TZDate is used for calendar-date formatting.
import { addDays, dayStart, localDateOf, parseDate, tzOffset, wallTime, type Instant, type LocalDate } from './intervals'

/** The wall-clock hour (0–23) and minute at `t` in `tz`. */
function wallHM(t: Instant, tz: string): { h: number; m: number } {
  const w = new Date(wallTime(t, tz))
  return { h: w.getUTCHours(), m: w.getUTCMinutes() }
}

/** `am` or `pm` for a 0–23 hour. */
function meridiem(h: number): 'am' | 'pm' {
  return h < 12 ? 'am' : 'pm'
}

/** The 12-hour clock hour (1–12) of a 0–23 hour. */
function hour12(h: number): number {
  return h % 12 === 0 ? 12 : h % 12
}

/** `h:mm` without the meridiem, e.g. `9:05` for 09:05 and 21:05. */
function clockDigits(t: Instant, tz: string): string {
  const { h, m } = wallHM(t, tz)
  return `${hour12(h)}:${String(m).padStart(2, '0')}`
}

/** `h:mm am` in `tz`, e.g. `9:05 am`, `12:00 pm`, `12:30 am`. */
export function formatClock(t: Instant, tz: string): string {
  return `${clockDigits(t, tz)} ${meridiem(wallHM(t, tz).h)}`
}

/** A compact time-axis label: `6 am`, `12 pm`; `6:30 am` for a line not on the hour. */
export function formatAxisHour(t: Instant, tz: string): string {
  const { h, m } = wallHM(t, tz)
  return m === 0 ? `${hour12(h)} ${meridiem(h)}` : formatClock(t, tz)
}

/**
 * `HH:mm` (24-hour, zero-padded) in `tz`: the machine value behind typed time fields (what
 * `wallClockCandidates` and the API take). Independent of the 12-hour display of `formatClock`.
 */
export function formatInputTime(t: Instant, tz: string): string {
  const { h, m } = wallHM(t, tz)
  return clockValue(h * 60 + m)
}

const CLOCK_12 = /^(\d{1,2})(?::(\d{2}))?\s*([ap])\.?\s*(?:m\.?)?$/i
const CLOCK_24 = /^(\d{1,2}):(\d{2})$/
/** `H:MM` with an hour of 1 to 12 and no leading zero: am or pm? */
const CLOCK_AMBIGUOUS = /^(?:[1-9]|1[0-2]):\d{2}$/
/** The machine form: `HH:MM`, a two-digit hour, `24:00` allowed. */
const CLOCK_VALUE = /^(\d{2}):(\d{2})$/

/** `am` or `pm`. */
export type Meridiem = 'am' | 'pm'

/**
 * Whether typed text is a time without am/pm that reads either way: `H:MM` with an hour of 1 to
 * 12 and no leading zero (`2:30`, `10:00`, `12:15`). `0:30`, `09:30`, `13:00` and `24:00` are
 * unambiguously 24-hour.
 */
export function isAmbiguousClock(text: string): boolean {
  return CLOCK_AMBIGUOUS.test(text.trim())
}

/** Minutes since midnight of a 12-hour clock reading, or null when it is out of range. */
function from12(h: number, min: number, m: Meridiem): number | null {
  if (h < 1 || h > 12 || min > 59) return null
  return (h % 12) * 60 + min + (m === 'pm' ? 720 : 0)
}

/**
 * Minutes since midnight of a typed clock time, or null. Accepts the 12-hour form, any case, with
 * or without a space or minutes (`9am`, `9:30 pm`, `9:30p`, `12 am`, `12:15 PM`), and the 24-hour
 * form (`0:30`, `09:05`, `13:30`). `24:00` is 1440, the end of the day; whether a field allows it
 * is the caller's call. An ambiguous `H:MM` (`2:30`, see `isAmbiguousClock`) is read with
 * `meridiem` when one is given, and is null otherwise. A bare number (`9`) is always null.
 */
export function parseClockText(text: string, meridiem?: Meridiem): number | null {
  const s = text.trim()
  const m12 = CLOCK_12.exec(s)
  if (m12) return from12(Number(m12[1]), m12[2] === undefined ? 0 : Number(m12[2]), m12[3].toLowerCase() === 'p' ? 'pm' : 'am')
  const m24 = CLOCK_24.exec(s)
  if (!m24) return null
  const h = Number(m24[1])
  const min = Number(m24[2])
  if (CLOCK_AMBIGUOUS.test(s)) return meridiem ? from12(h, min, meridiem) : null
  if (min > 59 || h > 24 || (h === 24 && min !== 0)) return null
  return h * 60 + min
}

/** Whether the wall clock in `tz` reads am or pm at `t`. */
export function meridiemAt(t: Instant, tz: string): Meridiem {
  return meridiem(wallHM(t, tz).h)
}

/** `HH:MM` (24-hour, zero-padded; 1440 is `24:00`) for minutes since midnight: the machine form. */
export function clockValue(minutes: number): string {
  return `${String(Math.floor(minutes / 60)).padStart(2, '0')}:${String(minutes % 60).padStart(2, '0')}`
}

/** `9:00 am` for minutes since midnight; 1440 (the end of the day) is `12:00 am`. */
export function clockText(minutes: number): string {
  const h = Math.floor(minutes / 60) % 24
  return `${hour12(h)}:${String(minutes % 60).padStart(2, '0')} ${meridiem(h)}`
}

/** A machine `HH:MM` value (`24:00` allowed) as `9:00 am`; text that is not one is returned as it is. */
export function clockValueText(value: string): string {
  const m = CLOCK_VALUE.exec(value)
  if (!m) return value
  const min = Number(m[1]) * 60 + Number(m[2])
  return Number(m[2]) > 59 || min > 1440 ? value : clockText(min)
}

/** Whether the wall-clock minute at `t` occurs twice on its local date (a fall-back hour). */
export function isRepeatedWallTime(t: Instant, tz: string): boolean {
  const key = `${tz}|${Math.floor(t / 60000)}`
  let v = repeatedCache.get(key)
  if (v === undefined) {
    v = wallClockCandidates(localDateOf(t, tz), formatInputTime(t, tz), tz).length > 1
    if (repeatedCache.size > 5000) repeatedCache.clear()
    repeatedCache.set(key, v)
  }
  return v
}

const repeatedCache = new Map<string, boolean>()

/** `h:mm am`, plus the zone abbreviation when that wall time occurs twice that day (`1:30 am CST`). */
export function formatClockAt(t: Instant, tz: string): string {
  return isRepeatedWallTime(t, tz) ? `${formatClock(t, tz)} ${zoneAbbrev(t, tz)}` : formatClock(t, tz)
}

/**
 * A clock range in `tz`: `9:00–10:15 am`, `11:30 am–1:00 pm`. The start drops its meridiem only
 * when both ends share it within one stretch of it: under 12 hours apart, on the same local date,
 * and neither in a repeated hour. So a whole day reads `12:00 am–12:00 am`, and times in a
 * repeated hour carry their zone abbreviation (`1:30 am CDT–1:15 am CST`).
 */
export function formatRange(start: Instant, end: Instant, tz: string): string {
  const end12 = formatClockAt(end, tz)
  const shared =
    meridiemAt(start, tz) === meridiemAt(end, tz) &&
    end - start < 12 * 3600e3 &&
    localDateOf(start, tz) === localDateOf(end, tz) &&
    !isRepeatedWallTime(start, tz) &&
    !isRepeatedWallTime(end, tz)
  return shared ? `${clockDigits(start, tz)}–${end12}` : `${formatClockAt(start, tz)}–${end12}`
}

/** The short zone name at `t`, e.g. `CDT`. */
export function zoneAbbrev(t: Instant, tz: string): string {
  const parts = new Intl.DateTimeFormat('en-US', { timeZone: tz, timeZoneName: 'short' }).formatToParts(new Date(t))
  return parts.find((p) => p.type === 'timeZoneName')?.value ?? ''
}

/** `1 h 15 min`, `45 min`, `0 min`. */
export function formatDuration(ms: number): string {
  const totalMin = Math.round(ms / 60000)
  const h = Math.floor(totalMin / 60)
  const m = totalMin % 60
  if (h === 0) return `${m} min`
  return m === 0 ? `${h} h` : `${h} h ${m} min`
}

/** Seconds as `1:15` (hours:minutes), for dense totals. */
export function formatHours(seconds: number): string {
  const min = Math.round(seconds / 60)
  return `${Math.floor(min / 60)}:${String(min % 60).padStart(2, '0')}`
}

/** `Monday, 2 November 2026` for a local date. */
export function formatLongDate(d: LocalDate): string {
  const { year, month, day } = parseDate(d)
  return format(new TZDate(year, month - 1, day, 12, 'UTC'), 'EEEE, d MMMM yyyy')
}

/**
 * Every instant on `date` at which the wall clock in `tz` reads `hhmm` (`HH:MM`), in order:
 * none inside a spring-forward gap, two inside a fall-back overlap. `24:00` is the start of the
 * next day.
 */
export function wallClockCandidates(date: LocalDate, hhmm: string, tz: string): Instant[] {
  const m = /^(\d{1,2}):(\d{2})$/.exec(hhmm)
  if (!m) return []
  const h = Number(m[1])
  const min = Number(m[2])
  if (h === 24 && min === 0) return [dayStart(addDays(date, 1), tz)]
  if (h > 23 || min > 59) return []
  const { year, month, day } = parseDate(date)
  const w = Date.UTC(year, month - 1, day, h, min)
  const offsets = new Set([tzOffset(w - 36 * 3600e3, tz), tzOffset(w, tz), tzOffset(w + 36 * 3600e3, tz), tzOffset(w - tzOffset(w, tz), tz)])
  return [...new Set([...offsets].map((o) => w - o))].filter((c) => wallTime(c, tz) === w && localDateOf(c, tz) === date).sort((a, b) => a - b)
}

/**
 * The instant at which the wall clock in `tz` reads `hhmm` (`HH:MM`, `24:00` allowed) on `date`.
 * A wall time inside a spring-forward gap maps to the end of the gap (the transition: 02:30 on a
 * US spring-forward day is 03:00 daylight time); one inside a fall-back overlap maps to its first
 * occurrence. This is the daemon's `intervals.WallTime` (work hours, review_time), checked against
 * the shared testdata/time/days.json.
 */
export function fromWallClock(date: LocalDate, hhmm: string, tz: string): Instant {
  const m = /^(\d{1,2}):(\d{2})$/.exec(hhmm)
  if (!m) throw new Error(`time: bad clock ${JSON.stringify(hhmm)}`)
  const h = Number(m[1])
  const min = Number(m[2])
  if (h === 24 && min === 0) return dayStart(addDays(date, 1), tz)
  const exactly = wallClockCandidates(date, hhmm, tz)
  if (exactly.length) return exactly[0]
  const { year, month, day } = parseDate(date)
  const w = Date.UTC(year, month - 1, day, h, min)
  // Candidates from the offsets just before and after; prefer the earliest that reads exactly w.
  const candidates = [w - tzOffset(w - 26 * 3600e3, tz), w - tzOffset(w, tz), w - tzOffset(w + 26 * 3600e3, tz)]
    .sort((a, b) => a - b)
  const exact = candidates.find((c) => wallTime(c, tz) === w)
  if (exact !== undefined) return exact
  // Inside a gap: the transition, i.e. the first instant whose wall time is past w. The wall clock
  // only rises between the candidate before the gap and the one after it, so bisect.
  const after = candidates.find((c) => wallTime(c, tz) > w)
  if (after === undefined) return candidates[candidates.length - 1]
  let hi: number = after
  let lo: number = candidates.filter((c) => c < after && wallTime(c, tz) < w).pop() ?? after - 26 * 3600e3
  while (hi - lo > 1) {
    const mid: number = lo + Math.floor((hi - lo) / 2)
    if (wallTime(mid, tz) > w) hi = mid
    else lo = mid
  }
  return hi
}

/**
 * Today's date in the browser's zone: only the fallback of `#/` when the daemon cannot tell the
 * settings zone. Every screen uses today in the settings zone instead
 * (`useLocalToday(useSettingsZone())`, timeline/review.ts).
 */
export function todayLocal(now: Instant = Date.now()): LocalDate {
  return localDateOf(now, Intl.DateTimeFormat().resolvedOptions().timeZone)
}

/**
 * `2026-11-03 5:45 pm GMT+5:45`: a timestamp in `tz` (the settings zone), for logs and system
 * screens. A string that is not an instant is returned as it is.
 */
export function formatDateTime(iso: string, tz: string): string {
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return iso
  return `${localDateOf(t, tz)} ${formatClock(t, tz)} ${zoneAbbrev(t, tz)}`
}

/** ISO week `YYYY-Www` of a local date. */
export function isoWeekOf(d: LocalDate): string {
  const { year, month, day } = parseDate(d)
  const t = new Date(year, month - 1, day, 12)
  return `${getISOWeekYear(t)}-W${String(getISOWeek(t)).padStart(2, '0')}`
}
