// Pure helpers of the week screen: ISO week arithmetic and the project × day matrix.
import type { Project, WeekModel } from '@/api/types'
import { addDays } from '@/lib/intervals'
import { isoWeekOf } from '@/lib/time'

/** Parses `YYYY-Www`; null when it is not one. */
export function parseIsoWeek(w: string): { year: number; week: number } | null {
  const m = /^(\d{4})-W(\d{2})$/.exec(w)
  if (!m) return null
  const week = Number(m[2])
  return week >= 1 && week <= 53 ? { year: Number(m[1]), week } : null
}

/** The Monday (`YYYY-MM-DD`) of an ISO week. January 4th is always in week 1. */
export function mondayOf(w: string): string | null {
  const p = parseIsoWeek(w)
  if (!p) return null
  const jan4 = `${String(p.year).padStart(4, '0')}-01-04`
  const dow = (new Date(Date.UTC(p.year, 0, 4, 12)).getUTCDay() + 6) % 7 // 0 = Monday
  return addDays(jan4, -dow + (p.week - 1) * 7)
}

/** The ISO week `n` weeks after `w` (negative: before). */
export function shiftWeek(w: string, n: number): string | null {
  const mon = mondayOf(w)
  return mon ? isoWeekOf(addDays(mon, n * 7)) : null
}

/** One row of the matrix. */
export interface MatrixRow {
  projectId: string | undefined
  label: string
  /** Entry seconds per day (Monday first). */
  days: number[]
  total: number
}

/** Project rows (named, by name; unassigned time last) with a cell per day. */
export function buildMatrix(week: WeekModel, projects: Project[]): MatrixRow[] {
  const ids = new Set<string | undefined>()
  for (const d of week.days) for (const p of d.by_project) if (p.entry_seconds > 0) ids.add(p.project_id)
  const rows: MatrixRow[] = [...ids].map((id) => {
    const days = week.days.map((d) => d.by_project.find((p) => p.project_id === id)?.entry_seconds ?? 0)
    return { projectId: id, label: id ? (projects.find((p) => p.id === id)?.name ?? 'Unknown project') : 'No project', days, total: days.reduce((a, b) => a + b, 0) }
  })
  return rows.sort((a, b) => Number(a.projectId === undefined) - Number(b.projectId === undefined) || a.label.localeCompare(b.label))
}
