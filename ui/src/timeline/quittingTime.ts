// Quitting time: the instant the day's worked time reaches a full workday. The timeline draws it
// as a dotted line.
import { intersect, type Instant, type Interval } from '@/lib/intervals'

/** A full workday: 8 hours. */
export const WORKDAY_MS = 8 * 60 * 60 * 1000

/** What {@link quittingTime} needs besides the worked time. */
export interface QuittingInput {
  /** The current instant. */
  now: Instant
  /** The day's bounds. */
  day: Interval
  /** The time to reach (default {@link WORKDAY_MS}). */
  target?: number
  /**
   * A pause before `now` at most this long counts as still working (the engine bridges pauses
   * shorter than its idle threshold, and its last suggestion can trail `now` by that much). So
   * an idle spell holds the line still for up to `grace`, then moves it later by all of it at once.
   */
  grace?: number
}

/**
 * When the worked time (`worked`: the timesheet's entries and the suggestions, which may overlap)
 * reaches the target. Only time before `now` counts. A day that has reached it gets the instant
 * it did; today, after some work, gets `now` plus the time still to go (so every pause pushes it
 * later); a day not started, or a past day that fell short, gets none.
 */
export function quittingTime(worked: readonly Interval[], { now, day, target = WORKDAY_MS, grace = 0 }: QuittingInput): Instant | undefined {
  const until = Math.min(now, day.end)
  if (until <= day.start) return undefined
  const pieces = intersect(worked, [{ start: day.start, end: until }])
  const ongoing = now < day.end
  const last = pieces[pieces.length - 1]
  if (ongoing && last && now - last.end <= grace) last.end = now
  let left = target
  for (const p of pieces) {
    const d = p.end - p.start
    if (d >= left) return p.start + left
    left -= d
  }
  return ongoing && pieces.length > 0 ? now + left : undefined
}
