// Wall-clock helpers for typed times and labels on DST days.
import { describe, expect, it } from 'vitest'
import { formatInstant as f, parseInstant as t } from './intervals'
import { formatAxisHour, formatClock, formatClockAt, formatDateTime, formatInputTime, formatRange, fromWallClock, wallClockCandidates } from './time'

const CHI = 'America/Chicago'

describe('wallClockCandidates', () => {
  it('finds one, two or no instants for a wall time', () => {
    expect(wallClockCandidates('2026-11-02', '09:30', CHI).map(f)).toEqual(['2026-11-02T15:30:00Z'])
    expect(wallClockCandidates('2026-11-01', '1:30', CHI).map(f)).toEqual(['2026-11-01T06:30:00Z', '2026-11-01T07:30:00Z'])
    expect(wallClockCandidates('2026-03-08', '2:30', CHI)).toEqual([])
    expect(wallClockCandidates('2026-11-01', '24:00', CHI).map(f)).toEqual(['2026-11-02T06:00:00Z'])
    expect(wallClockCandidates('2026-11-01', '25:00', CHI)).toEqual([])
    expect(wallClockCandidates('2026-11-01', 'nonsense', CHI)).toEqual([])
  })

  it('fromWallClock takes the first occurrence and the end of a gap', () => {
    expect(f(fromWallClock('2026-11-01', '01:30', CHI))).toBe('2026-11-01T06:30:00Z')
    expect(f(fromWallClock('2026-03-08', '02:30', CHI))).toBe('2026-03-08T08:00:00Z')
  })
})

describe('12-hour clock', () => {
  it('shows midnight, noon and the half hours around them with am/pm', () => {
    expect(formatClock(t('2026-11-02T06:00:00Z'), CHI)).toBe('12:00 am')
    expect(formatClock(t('2026-11-02T06:30:00Z'), CHI)).toBe('12:30 am')
    expect(formatClock(t('2026-11-02T18:00:00Z'), CHI)).toBe('12:00 pm')
    expect(formatClock(t('2026-11-02T18:30:00Z'), CHI)).toBe('12:30 pm')
    expect(formatClock(t('2026-11-02T15:05:00Z'), CHI)).toBe('9:05 am')
    expect(formatClock(t('2026-11-02T19:30:00Z'), CHI)).toBe('1:30 pm')
    expect(formatClock(t('2026-11-03T05:59:00Z'), CHI)).toBe('11:59 pm')
  })

  it('drops the first meridiem of a range only when both ends share it', () => {
    expect(formatRange(t('2026-11-02T15:00:00Z'), t('2026-11-02T16:15:00Z'), CHI)).toBe('9:00–10:15 am')
    expect(formatRange(t('2026-11-02T17:30:00Z'), t('2026-11-02T19:00:00Z'), CHI)).toBe('11:30 am–1:00 pm')
    expect(formatRange(t('2026-11-02T19:00:00Z'), t('2026-11-02T20:00:00Z'), CHI)).toBe('1:00–2:00 pm')
    expect(formatRange(t('2026-11-03T05:00:00Z'), t('2026-11-03T06:00:00Z'), CHI)).toBe('11:00 pm–12:00 am')
  })

  it('labels the time axis compactly', () => {
    expect(formatAxisHour(t('2026-11-02T06:00:00Z'), CHI)).toBe('12 am')
    expect(formatAxisHour(t('2026-11-02T12:00:00Z'), CHI)).toBe('6 am')
    expect(formatAxisHour(t('2026-11-02T18:00:00Z'), CHI)).toBe('12 pm')
    expect(formatAxisHour(t('2026-11-02T19:00:00Z'), CHI)).toBe('1 pm')
    expect(formatAxisHour(t('2026-11-02T19:30:00Z'), CHI)).toBe('1:30 pm')
  })

  it('keeps HH:mm for input values', () => {
    expect(formatInputTime(t('2026-11-02T15:05:00Z'), CHI)).toBe('09:05')
    expect(formatInputTime(t('2026-11-02T06:00:00Z'), CHI)).toBe('00:00')
    expect(formatInputTime(t('2026-11-02T18:00:00Z'), CHI)).toBe('12:00')
    expect(formatInputTime(t('2026-11-02T22:45:00Z'), CHI)).toBe('16:45')
  })

  it('formats log timestamps with the date, a 12-hour time and the zone', () => {
    expect(formatDateTime('2026-11-02T22:45:00Z', CHI)).toBe('2026-11-02 4:45 pm CST')
    expect(formatDateTime('2026-11-03T12:00:00Z', 'Asia/Kathmandu')).toBe('2026-11-03 5:45 pm GMT+5:45')
    expect(formatDateTime('not a time', CHI)).toBe('not a time')
  })
})

describe('labels in a repeated hour', () => {
  it('carry the zone abbreviation only where the wall time is ambiguous', () => {
    expect(formatClockAt(t('2026-11-01T06:30:00Z'), CHI)).toBe('1:30 am CDT')
    expect(formatClockAt(t('2026-11-01T07:30:00Z'), CHI)).toBe('1:30 am CST')
    expect(formatClockAt(t('2026-11-01T08:30:00Z'), CHI)).toBe('2:30 am')
    expect(formatRange(t('2026-11-01T06:00:00Z'), t('2026-11-01T07:00:00Z'), CHI)).toBe('1:00 am CDT–1:00 am CST')
    expect(formatRange(t('2026-11-01T07:30:00Z'), t('2026-11-01T08:30:00Z'), CHI)).toBe('1:30 am CST–2:30 am')
  })
})
