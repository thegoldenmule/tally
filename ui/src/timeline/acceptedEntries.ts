// The daemon joins touching pieces with the same billing key in the accept transaction.
// Use the same rule for the pending timeline and the in-memory daemon.
import type { DayModel, Entry } from '@/api/types'

/** Compare API timestamps by instant, retaining the precision beyond Date.parse's milliseconds. */
export function compareInstants(a: string, b: string): number {
  if (a === b) return 0
  const milliseconds = Date.parse(a) - Date.parse(b)
  if (milliseconds) return milliseconds
  const submillis = (s: string) => Number((s.match(/\.\d{3}(\d+)/)?.[1] ?? '').padEnd(6, '0'))
  return submillis(a) - submillis(b)
}

export function sameBillingKey(a: Entry, b: Entry): boolean {
  return (a.project_id ?? '') === (b.project_id ?? '') && (a.task_id ?? '') === (b.task_id ?? '') && a.billable === b.billable
}

export function acceptedMerges(day: Pick<DayModel, 'start' | 'end' | 'date'>, existing: readonly Entry[], accepted: readonly Entry[]) {
  const fresh = new Set(accepted.map((e) => e.id))
  const pieces = [...existing, ...accepted]
    .filter((e) => e.date === day.date && compareInstants(e.start, day.start) >= 0 && compareInstants(e.end, day.end) <= 0)
    .sort((a, b) => compareInstants(a.start, b.start))
  const merges: { survivor: Entry; absorbed: Entry[] }[] = []
  for (let i = 0; i < pieces.length;) {
    const first = pieces[i]
    let j = i + 1
    while (j < pieces.length && compareInstants(pieces[j - 1].end, pieces[j].start) === 0 && sameBillingKey(first, pieces[j])) j++
    const run = pieces.slice(i, j)
    if (run.length > 1 && run.some((e) => fresh.has(e.id))) {
      const description = [...new Set(run.map((e) => e.description).filter(Boolean))].join('\n')
      merges.push({ survivor: { ...first, end: run[run.length - 1].end, description }, absorbed: run.slice(1) })
    }
    i = j
  }
  return merges
}
