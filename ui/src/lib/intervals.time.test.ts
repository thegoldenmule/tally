// Phase 5 time correctness (WP P5-time): the local-day facts of testdata/time/days.json (shared
// with internal/intervals/time_test.go) through the TypeScript mirror, under several process time
// zones, so nothing depends on the browser's zone.
import { readFileSync } from 'node:fs'
import path from 'node:path'
import { afterAll, describe, expect, it } from 'vitest'
import { reviewInstant } from '@/timeline/review'
import * as I from './intervals'
import { formatClock, formatInputTime, formatLongDate, fromWallClock, isoWeekOf, wallClockCandidates } from './time'

interface Day {
  zone: string
  date: string
  start: string
  end: string
  hours: number
  lines15: number | null
  wall: Record<string, string>
  skipped?: boolean
}

const file = path.resolve(import.meta.dirname, '../../../testdata/time/days.json')
const days = (JSON.parse(readFileSync(file, 'utf8')) as { days: Day[] }).days

// The process zones to run under: the browser's zone must never leak into the results.
const processZones = ['UTC', 'America/Chicago', 'Asia/Kathmandu', 'Pacific/Kiritimati', 'Etc/GMT+12', 'Australia/Lord_Howe']
const originalTZ = process.env.TZ
afterAll(() => {
  process.env.TZ = originalTZ
})

const iso = (t: number) => I.formatInstant(t)

for (const pz of processZones) {
  describe(`local days with the process in ${pz}`, () => {
    it('switches the process zone (test premise)', () => {
      process.env.TZ = pz
      // The process's local offset follows TZ (ICU may name the zone by an alias such as
      // Asia/Katmandu, so compare offsets rather than names).
      const t = I.parseInstant('2026-11-03T12:00:00Z')
      expect(-new Date(t).getTimezoneOffset() * 60e3 || 0).toBe(I.tzOffset(t, pz))
    })

    for (const d of days) {
      it(`${d.zone} ${d.date}`, () => {
        process.env.TZ = pz
        const b = I.dayBounds(d.date, d.zone)
        expect([iso(b.start), iso(b.end)]).toEqual([d.start, d.end])
        expect(I.duration(b) / 3600e3).toBe(d.hours)
        if (d.skipped) return
        expect(I.localDateOf(b.start, d.zone)).toBe(d.date)
        expect(I.localDateOf(b.end - 1, d.zone)).toBe(d.date)
        const lines = I.grid(d.zone, 15, b)
        if (d.lines15 !== null) expect(lines.length).toBe(d.lines15)
        expect(lines[0]).toBe(b.start)
        for (const [hhmm, want] of Object.entries(d.wall)) {
          expect(iso(fromWallClock(d.date, hhmm, d.zone)), hhmm).toBe(want)
          // review_time uses the same mapping as the daemon's daymodel.ReadyForReview.
          if (hhmm !== '24:00') expect(iso(reviewInstant(d.date, d.zone, hhmm)!), `review ${hhmm}`).toBe(want)
        }
        const pieces = I.splitDays({ start: b.start - 3600e3, end: b.end + 3600e3 }, d.zone)
        expect(pieces.map((p) => [iso(p.start), iso(p.end)])[1]).toEqual([d.start, d.end])
        expect(I.snap(b.start + 60e3, d.zone, 60, 'floor')).toBe(b.start)
        expect(I.snap(b.end - 60e3, d.zone, 15, 'ceil')).toBe(b.end)
      })
    }

    it('formats clock times, inputs and dates in the given zone, not the process zone', () => {
      process.env.TZ = pz
      const t = I.parseInstant('2026-11-03T12:00:00Z')
      expect(formatClock(t, 'Asia/Kathmandu')).toBe('5:45 pm')
      expect(formatClock(t, 'Etc/GMT+12')).toBe('12:00 am')
      expect(formatInputTime(t, 'Pacific/Kiritimati')).toBe('02:00')
      expect(I.localDateOf(t, 'Pacific/Kiritimati')).toBe('2026-11-04')
      expect(I.localDateOf(t, 'Etc/GMT+12')).toBe('2026-11-03')
      expect(formatLongDate('2028-02-29')).toBe('Tuesday, 29 February 2028')
      expect(wallClockCandidates('2026-10-04', '02:15', 'Australia/Lord_Howe')).toEqual([])
      expect(wallClockCandidates('2026-04-05', '01:45', 'Australia/Lord_Howe').map(iso)).toEqual(['2026-04-04T14:45:00Z', '2026-04-04T15:15:00Z'])
    })

    it('routes ISO weeks, including 2026-W53 and leap days, whatever the process zone', () => {
      process.env.TZ = pz
      expect(isoWeekOf('2026-12-28')).toBe('2026-W53')
      expect(isoWeekOf('2027-01-03')).toBe('2026-W53')
      expect(isoWeekOf('2027-01-04')).toBe('2027-W01')
      expect(isoWeekOf('2028-02-29')).toBe('2028-W09')
      expect(isoWeekOf('2100-03-01')).toBe('2100-W09')
      expect(I.addDays('2100-02-28', 1)).toBe('2100-03-01')
      expect(I.addDays('2028-02-28', 1)).toBe('2028-02-29')
      expect(I.addDays('2026-12-31', 1)).toBe('2027-01-01')
    })
  })
}
