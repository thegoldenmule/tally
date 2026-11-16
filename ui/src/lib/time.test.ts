// Wall-clock helpers for typed times and labels on DST days.
import { describe, expect, it } from 'vitest'
import { formatInstant as f, parseInstant as t } from './intervals'
import {
  clockText,
  clockValue,
  clockValueText,
  formatAxisHour,
  formatClock,
  formatClockAt,
  formatDateTime,
  formatInputTime,
  formatRange,
  fromWallClock,
  isAmbiguousClock,
  parseClockText,
  wallClockCandidates,
} from './time'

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

  it('keeps both meridiems for 12 hours or more, or across midnight', () => {
    // A whole day: midnight to midnight.
    expect(formatRange(t('2026-11-02T06:00:00Z'), t('2026-11-03T06:00:00Z'), CHI)).toBe('12:00 am–12:00 am')
    // The whole 25-hour fall-back day.
    expect(formatRange(t('2026-11-01T05:00:00Z'), t('2026-11-02T06:00:00Z'), CHI)).toBe('12:00 am–12:00 am')
    // Same meridiem, a day apart or 12 hours or more apart.
    expect(formatRange(t('2026-11-02T15:00:00Z'), t('2026-11-03T16:00:00Z'), CHI)).toBe('9:00 am–10:00 am')
    expect(formatRange(t('2026-11-02T06:00:00Z'), t('2026-11-02T17:59:00Z'), CHI)).toBe('12:00–11:59 am')
    expect(formatRange(t('2026-11-02T18:00:00Z'), t('2026-11-03T05:59:00Z'), CHI)).toBe('12:00–11:59 pm')
    expect(formatRange(t('2026-11-02T06:00:00Z'), t('2026-11-02T06:00:00Z'), CHI)).toBe('12:00–12:00 am')
    // The 25-hour fall-back day: midnight CDT to 11:30 am CST is 12½ hours on one date, both am.
    expect(formatRange(t('2026-11-01T05:00:00Z'), t('2026-11-01T17:30:00Z'), CHI)).toBe('12:00 am–11:30 am')
    expect(formatRange(t('2026-11-01T05:00:00Z'), t('2026-11-01T16:30:00Z'), CHI)).toBe('12:00–10:30 am')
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

describe('typed clock times', () => {
  it('parses 12-hour times in any case, with or without a space or minutes', () => {
    const cases: [string, number][] = [
      ['9am', 540],
      ['9 AM', 540],
      ['9:30 pm', 1290],
      ['9:30p', 1290],
      ['9:30PM', 1290],
      ['9:30 p.m.', 1290],
      ['12 am', 0],
      ['12:15 am', 15],
      ['12 pm', 720],
      ['12:15 pm', 735],
      ['  11:59 pm ', 1439],
    ]
    for (const [text, min] of cases) expect(parseClockText(text), text).toBe(min)
  })

  it('still parses unambiguous 24-hour times, including 24:00', () => {
    expect(parseClockText('13:30')).toBe(810)
    expect(parseClockText('23:59')).toBe(1439)
    expect(parseClockText('09:05')).toBe(545)
    expect(parseClockText('00:00')).toBe(0)
    expect(parseClockText('0:30')).toBe(30)
    expect(parseClockText('24:00')).toBe(1440)
    for (const text of ['13:30', '09:05', '0:30', '24:00', '9am']) expect(isAmbiguousClock(text), text).toBe(false)
  })

  it('reads an H:MM of 1 to 12 without a leading zero only with a given meridiem', () => {
    for (const text of ['2:30', '9:05', '10:00', '12:15']) {
      expect(isAmbiguousClock(text), text).toBe(true)
      expect(parseClockText(text), text).toBeNull()
    }
    expect(parseClockText('2:30', 'pm')).toBe(870)
    expect(parseClockText('2:30', 'am')).toBe(150)
    expect(parseClockText('12:15', 'am')).toBe(15)
    expect(parseClockText('12:15', 'pm')).toBe(735)
    // The meridiem only settles ambiguous text.
    expect(parseClockText('13:30', 'am')).toBe(810)
    expect(parseClockText('09:30', 'pm')).toBe(570)
    expect(parseClockText('9:30 am', 'pm')).toBe(570)
  })

  it('rejects ambiguous and impossible times', () => {
    for (const text of ['', '9', '13 pm', '0 am', '9:60 am', '24:30', '25:00', '9:5 am', 'noon', '9:30 x']) expect(parseClockText(text), text).toBeNull()
  })

  it('converts between minutes, HH:MM and the 12-hour form', () => {
    expect(clockValue(545)).toBe('09:05')
    expect(clockValue(1440)).toBe('24:00')
    expect(clockText(0)).toBe('12:00 am')
    expect(clockText(735)).toBe('12:15 pm')
    expect(clockText(1440)).toBe('12:00 am')
    expect(clockValueText('17:30')).toBe('5:30 pm')
    expect(clockValueText('24:00')).toBe('12:00 am')
    expect(clockValueText('garbage')).toBe('garbage')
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
