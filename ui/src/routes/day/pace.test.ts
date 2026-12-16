import { describe, expect, it } from 'vitest'
import type { DayModel, WeekModel } from '@/api/types'
import { addDays, HOUR, MINUTE } from '@/lib/intervals'
import { MockDb } from '@/mocks/db'
import type { TLBlock, TLLane } from '@/timeline/model'
import { dayFinish, defaults, weeklyPace } from './pace'

const db = new MockDb('sample:meeting-overlap')
const day = db.getDay('2026-12-16')
const settings = db.settings
function week(hours: number[] = [8.75, 9.5]): WeekModel {
  const days = Array.from({ length: 7 }, (_, i) => ({
    date: addDays('2026-12-14', i), status: 'open' as const, entry_seconds: (hours[i] ?? 0) * 3600, by_project: [], unresolved: 0,
  }))
  return { week: '2026-W51', days, totals: day.totals }
}

describe('weekly pace', () => {
  it.each([['even', 435], ['first', 345], ['last', 480]] as const)('spends the 2h15 surplus with %s pacing', (strategy, minutes) => {
    const pace = weeklyPace(day, week(), settings, day.date, strategy)
    expect(pace.balance).toBe(135 * MINUTE)
    expect(pace.tracked).toBe(18.25 * HOUR)
    expect(pace.selected.target).toBe(minutes * MINUTE)
    expect(pace.remaining.reduce((n, r) => n + r.target, 0)).toBe(21.75 * HOUR)
  })

  it('refreshes progress from the day and keeps the goal stable as the timesheet fills up', () => {
    const updated = { ...day, totals: { ...day.totals, entry_seconds: 3600, proposed_seconds: 7200 } }
    const p = weeklyPace(updated, week(), settings, day.date, 'even')
    expect(p.tracked).toBe(19.25 * HOUR)
    expect(p.selected.target).toBe(435 * MINUTE)
  })

  it('shares a deficit and carries rounding to the final day', () => {
    const p = weeklyPace(day, week([7, 8 + 1/60]), settings, day.date, 'even')
    expect(p.balance).toBe(-59 * MINUTE)
    expect(p.remaining.map((d) => d.target / MINUTE)).toEqual([500, 500, 499])
  })

  it('uses the configured days, includes off-day entries and leaves no target once done', () => {
    const schedule = { ...settings, weekly_goal_hours: 37.5, work_hours: { ...settings.work_hours, tue: [], fri: [] } }
    const p = weeklyPace(day, week(), schedule, day.date, 'even')
    expect(p.remaining.map((d) => d.name)).toEqual(['wed', 'thu'])
    expect(p.balance).toBe(5.75 * HOUR)
    expect(p.selected.target).toBe(578 * MINUTE)
    expect(weeklyPace(day, week([20, 20]), schedule, day.date, 'even').selected.target).toBe(0)
    const sat = db.getDay('2026-12-19')
    expect(weeklyPace(sat, week(), settings, sat.date, 'even').selected.target).toBe(0)
  })

  it('does not treat upcoming workdays as missed or use later entries for a past target', () => {
    const thu = db.getDay('2026-12-17')
    expect(weeklyPace(thu, week(), settings, day.date, 'even').selected.target).toBe(435 * MINUTE)
    expect(weeklyPace(day, week([8.75, 9.5, 4, 12]), settings, thu.date, 'even').selected.target).toBe(435 * MINUTE)
  })
})

const wire = (time: string) => `${day.date}T${time}:00-06:00`
const at = (time: string) => Date.parse(wire(time))
const span = (start: string, end: string, kind: 'entry' | 'proposal' = 'entry') => ({ start: at(start), end: at(end), kind } as TLBlock)
const lanes = (...blocks: TLBlock[]) => [{ blocks } as TLLane]
const mark = (start: string, end: string): DayModel['gap_marks'][number] =>
  ({ start: wire(start), end: wire(end), kind: 'break', date: day.date, gap_id: start })
const target = 435 * MINUTE

describe('day finish', () => {
  it('starts at the earliest suggestion without counting it as a completed goal', () => {
    const result = dayFinish(day, lanes(span('08:45', '17:00', 'proposal'), span('10:00', '11:00')), at('17:00'), target, defaults)
    expect(result).toMatchObject({ source: 'Suggestion', at: at('16:00'), reached: false, overdue: true })
  })

  it('compares the goal with eight hours using the same start and only the breaks before each marker', () => {
    const d = { ...day, gap_marks: [mark('16:15', '16:30')] }
    const work = lanes(span('08:45', '10:00'))
    expect(dayFinish(d, work, at('10:00'), target, defaults)).toMatchObject({ at: at('16:00'), eightHour: at('17:00') })
    expect(dayFinish(d, work, at('10:00'), 9 * HOUR, defaults)).toMatchObject({ at: at('18:00'), eightHour: at('17:00') })
    expect(dayFinish(d, work, at('10:00'), 0, defaults)).toMatchObject({ at: undefined, eightHour: at('17:00') })
  })

  it('defaults to work hours and honors a manual start in the day zone', () => {
    expect(dayFinish(day, [], at('07:30'), target, defaults).at).toBe(at('15:15'))
    expect(dayFinish(day, [], at('07:30'), target, { ...defaults, start: '08:45' }).at).toBe(at('16:00'))
  })

  it('includes only overlapping breaks and optionally extends for unmarked gaps', () => {
    const d = { ...day, gap_marks: [mark('07:00', '08:00'), mark('12:00', '12:30'), mark('16:15', '16:30'), mark('18:00', '19:00')] }
    const work = lanes(span('08:45', '09:00'), span('09:30', '12:00', 'proposal'), span('12:30', '13:00'))
    const result = dayFinish(d, work, at('13:00'), target, defaults)
    expect(result).toMatchObject({ gaps: 30 * MINUTE, breaks: 45 * MINUTE, at: at('16:45') })
    expect(dayFinish(d, work, at('13:00'), target, { ...defaults, pauseForGaps: true }).at).toBe(at('17:15'))
  })

  it('requires elapsed, non-duplicated entries for the checkmark and locates the actual crossing', () => {
    const work = lanes(span('08:45', '12:00'), span('09:00', '10:00'), span('13:00', '18:00'))
    expect(dayFinish(day, work, at('16:00'), target, defaults).reached).toBe(false)
    expect(dayFinish(day, work, at('17:05'), target, defaults)).toMatchObject({ reached: true, at: at('17:00') })
  })

  it('avoids false markers on days off, past days below target and impossible finishes', () => {
    expect(dayFinish(day, [], at('10:00'), 0, defaults).at).toBeUndefined()
    expect(dayFinish(day, [], Date.parse(day.end), target, defaults).at).toBeUndefined()
    expect(dayFinish(day, [], at('10:00'), 20 * HOUR, defaults).pastEnd).toBe(true)
  })
})
