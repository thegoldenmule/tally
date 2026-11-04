import { describe, expect, it } from 'vitest'
import type { Project, WeekModel } from '@/api/types'
import { buildMatrix, mondayOf, parseIsoWeek, shiftWeek } from './weekModel'

describe('ISO weeks', () => {
  it('finds the Monday of a week', () => {
    expect(mondayOf('2026-W45')).toBe('2026-11-02')
    expect(mondayOf('2026-W01')).toBe('2025-12-29') // week 1 starts in the previous year
    expect(mondayOf('2020-W53')).toBe('2020-12-28')
    expect(mondayOf('nope')).toBeNull()
  })

  it('shifts across year ends', () => {
    expect(shiftWeek('2026-W45', 1)).toBe('2026-W46')
    expect(shiftWeek('2026-W01', -1)).toBe('2025-W52')
    expect(shiftWeek('2020-W53', 1)).toBe('2021-W01')
  })

  it('rejects malformed weeks', () => {
    expect(parseIsoWeek('2026-W00')).toBeNull()
    expect(parseIsoWeek('2026-W54')).toBeNull()
    expect(parseIsoWeek('2026-45')).toBeNull()
    expect(parseIsoWeek('2026-W45')).toEqual({ year: 2026, week: 45 })
  })
})

describe('buildMatrix', () => {
  const day = (date: string, by: { project_id?: string; entry_seconds: number }[]) => ({
    date,
    status: 'open' as const,
    entry_seconds: by.reduce((n, b) => n + b.entry_seconds, 0),
    unresolved: 0,
    by_project: by.map((b) => ({ proposed_seconds: 0, billable_seconds: 0, ...b })),
  })
  const week = {
    week: '2026-W45',
    days: [
      day('2026-11-02', [{ project_id: 'b', entry_seconds: 3600 }, { entry_seconds: 600 }]),
      day('2026-11-03', [{ project_id: 'a', entry_seconds: 7200 }, { project_id: 'b', entry_seconds: 1800 }]),
      ...['04', '05', '06', '07', '08'].map((d) => day(`2026-11-${d}`, [])),
    ],
    totals: { entry_seconds: 0, proposed_seconds: 0, gap_seconds: 0, marked_seconds: 0, by_project: [] },
  } as WeekModel

  it('has a row per project, named and sorted, with unassigned time last', () => {
    const rows = buildMatrix(week, [{ id: 'a', name: 'Alpha' }, { id: 'b', name: 'Beta' }] as Project[])
    expect(rows.map((r) => r.label)).toEqual(['Alpha', 'Beta', 'No project'])
    expect(rows[0].days).toEqual([0, 7200, 0, 0, 0, 0, 0])
    expect(rows[1].days).toEqual([3600, 1800, 0, 0, 0, 0, 0])
    expect(rows[1].total).toBe(5400)
    expect(rows[2].projectId).toBeUndefined()
  })

  it('labels a project the catalog no longer knows', () => {
    expect(buildMatrix(week, []).map((r) => r.label)).toEqual(['Unknown project', 'Unknown project', 'No project'])
  })
})
