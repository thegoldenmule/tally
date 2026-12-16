import type { DayModel, Settings, WeekModel } from '@/api/types'
import { duration, fromWire, intersect, MINUTE, SECOND, subtract, union, type Interval } from '@/lib/intervals'
import { fromWallClock } from '@/lib/time'
import { idleThreshold, type TLLane } from '@/timeline/model'
import { quittingTime, WORKDAY_MS } from '@/timeline/quittingTime'
import { WEEKDAYS } from '../settings/settingsSchema'

export type Strategy = 'even' | 'first' | 'last'
export interface PlanOptions {
  strategy: Strategy
  start: string
  pauseForGaps: boolean
}

export const defaults: PlanOptions = { strategy: 'even', start: '', pauseForGaps: false }

/** Durations in ms. Freeze the starting balance at the selected morning. On future
 * dates keep today's remaining workdays in the plan, including the selected date. */
export function weeklyPace(day: DayModel, week: WeekModel, settings: Settings, today: string, strategy: Strategy) {
  const goal = Math.round((settings.weekly_goal_hours ?? 40) * 60) * MINUTE
  const morning = day.date < today ? day.date : today
  const rows = week.days.map((d, i) => ({
    date: d.date,
    name: WEEKDAYS[i],
    scheduled: settings.work_hours[WEEKDAYS[i]].length > 0,
    tracked: (d.date === day.date ? day.totals.entry_seconds : d.entry_seconds) * SECOND,
    target: 0,
  }))
  const workdays = rows.filter((d) => d.scheduled)
  const normal = workdays.length ? goal / workdays.length : 0
  const prior = rows.filter((d) => d.date < morning)
  const remaining = workdays.filter((d) => d.date >= morning)
  const before = prior.reduce((sum, d) => sum + d.tracked, 0)
  const balance = before - (workdays.length - remaining.length) * normal
  let left = Math.max(0, goal - before)
  // Assign whole minutes, carrying the rounding difference to the next day.
  // For "first", leave a normal day for each later date, down to zero today.
  for (const [i, row] of remaining.entries()) {
    const count = remaining.length - i
    const share = strategy === 'even' ? left / count : strategy === 'first' ? left - normal * (count - 1) : normal
    row.target = count === 1 ? left : Math.min(left, Math.max(0, Math.ceil(share / MINUTE) * MINUTE))
    left -= row.target
  }
  const selected = rows.find((d) => d.date === day.date)!
  const tracked = rows.reduce((sum, d) => sum + d.tracked, 0)
  return { goal, tracked, balance, rows, selected, before, remaining }
}

export type WeeklyPace = ReturnType<typeof weeklyPace>

function total(spans: Interval[]) {
  return spans.reduce((sum, span) => sum + duration(span), 0)
}

/** A start-based estimate. Only elapsed entries can turn it into a confirmed finish.
 * Use all lanes, including suggestions hidden by the review filter. */
export function dayFinish(day: DayModel, lanes: TLLane[], now: number, target: number, options: PlanOptions) {
  const bounds = fromWire(day)
  const blocks = lanes.flatMap((l) => l.blocks.filter((b) => b.kind === 'entry' || b.kind === 'proposal'))
  const entries = blocks.filter((b) => b.kind === 'entry')
  const worked = intersect(blocks, [bounds])
  const first = worked[0]?.start
  const scheduled = day.work_hours.length ? Date.parse(day.work_hours[0].start) : undefined
  const start = options.start ? fromWallClock(day.date, options.start, day.timezone) : first ?? scheduled
  const source = options.start ? 'Manual' : first === undefined ? 'Work hours' : entries.some((b) => b.start === first) ? 'Entry' : 'Suggestion'
  const elapsed = intersect(entries, [{ start: bounds.start, end: Math.min(now, bounds.end) }])
  const confirmed = total(elapsed)
  const marked = day.gap_marks.filter((m) => m.kind !== 'unknown_ack').map(fromWire)
  const last = worked.findLast((b) => b.start <= now)
  const until = last && now - last.end <= idleThreshold(day) ? Math.min(now, last.end) : now
  const gaps = start === undefined ? [] : subtract([{ start, end: Math.min(until, bounds.end) }], [...worked, ...marked])
  const pauses = union(options.pauseForGaps ? [...marked, ...gaps] : marked)

  // Both markers use the same start and exclusions, even when today's
  // adjusted goal falls before a break and the eight-hour mark falls after it.
  function timeFor(amount: number) {
    if (amount <= 0) return undefined
    if (confirmed >= amount) return quittingTime(elapsed, { day: bounds, now, target: amount })
    if (start === undefined || now >= bounds.end) return undefined
    let end = start + amount
    for (const pause of pauses) {
      if (pause.start >= end) break
      end += Math.max(0, pause.end - Math.max(start, pause.start))
    }
    return end
  }

  const at = timeFor(target)
  const reached = target > 0 && confirmed >= target
  const breaks = start !== undefined && at !== undefined ? total(intersect(marked, [{ start, end: at }])) : 0
  return {
    start, source, at, reached, target, breaks, gaps: total(gaps),
    eightHour: timeFor(WORKDAY_MS),
    pastEnd: at !== undefined && at > bounds.end,
    overdue: at !== undefined && !reached && at <= now,
  }
}

export type DayFinish = ReturnType<typeof dayFinish>
