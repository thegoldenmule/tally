// Quitting time: where 8 hours of worked time lands, projected forward from now on today.
import { describe, expect, it } from 'vitest'
import { parseInstant, type Interval } from '@/lib/intervals'
import { quittingTime, WORKDAY_MS } from './quittingTime'

const at = (hhmm: string) => parseInstant(`2026-11-02T${hhmm}:00Z`)
const span = (a: string, b: string): Interval => ({ start: at(a), end: at(b) })
const day: Interval = { start: parseInstant('2026-11-02T00:00:00Z'), end: parseInstant('2026-11-03T00:00:00Z') }
const MIN = 60_000

describe('quittingTime', () => {
  it('projects 8 hours from the start of uninterrupted work', () => {
    expect(quittingTime([span('08:30', '10:00')], { now: at('10:00'), day })).toBe(at('16:30'))
  })

  it('pushes back by every gap', () => {
    // Started 8:30; a 30m gap and 15m idle up to now push 16:30 back 45 minutes.
    const worked = [span('08:30', '10:00'), span('10:30', '11:00')]
    expect(quittingTime(worked, { now: at('11:15'), day })).toBe(at('17:15'))
  })

  it('counts overlapping entries and suggestions once', () => {
    const worked = [span('08:30', '10:00'), span('09:00', '10:00'), span('09:30', '09:45')]
    expect(quittingTime(worked, { now: at('10:00'), day })).toBe(at('16:30'))
  })

  it('ignores time after now', () => {
    expect(quittingTime([span('08:30', '12:00')], { now: at('10:00'), day })).toBe(at('16:30'))
  })

  it('bridges a pause before now within the grace', () => {
    const worked = [span('08:30', '09:50')]
    expect(quittingTime(worked, { now: at('10:00'), day, grace: 10 * MIN })).toBe(at('16:30'))
    expect(quittingTime(worked, { now: at('10:00'), day, grace: 5 * MIN })).toBe(at('16:40'))
  })

  it('marks where a day that reached the target reached it', () => {
    const worked = [span('08:00', '12:00'), span('13:00', '18:00')]
    expect(quittingTime(worked, { now: at('20:00'), day })).toBe(at('17:00'))
    expect(quittingTime(worked, { now: parseInstant('2026-11-05T12:00:00Z'), day })).toBe(at('17:00'))
  })

  it('has none before any work, for a past day that fell short, or for a future day', () => {
    expect(quittingTime([], { now: at('10:00'), day })).toBeUndefined()
    expect(quittingTime([span('09:00', '12:00')], { now: parseInstant('2026-11-04T12:00:00Z'), day })).toBeUndefined()
    expect(quittingTime([], { now: parseInstant('2026-11-01T12:00:00Z'), day })).toBeUndefined()
  })

  it('takes another target', () => {
    expect(quittingTime([span('08:30', '09:00')], { now: at('09:00'), day, target: WORKDAY_MS / 2 })).toBe(at('12:30'))
  })
})
