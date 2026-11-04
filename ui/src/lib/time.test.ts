// Wall-clock helpers for typed times and labels on DST days.
import { describe, expect, it } from 'vitest'
import { formatInstant as f, parseInstant as t } from './intervals'
import { formatClockAt, formatRange, fromWallClock, wallClockCandidates } from './time'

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

describe('labels in a repeated hour', () => {
  it('carry the zone abbreviation only where the wall time is ambiguous', () => {
    expect(formatClockAt(t('2026-11-01T06:30:00Z'), CHI)).toBe('1:30 CDT')
    expect(formatClockAt(t('2026-11-01T07:30:00Z'), CHI)).toBe('1:30 CST')
    expect(formatClockAt(t('2026-11-01T08:30:00Z'), CHI)).toBe('2:30')
    expect(formatRange(t('2026-11-01T06:00:00Z'), t('2026-11-01T07:00:00Z'), CHI)).toBe('1:00 CDT–1:00 CST')
    expect(formatRange(t('2026-11-02T15:00:00Z'), t('2026-11-02T16:15:00Z'), CHI)).toBe('9:00–10:15')
  })
})
