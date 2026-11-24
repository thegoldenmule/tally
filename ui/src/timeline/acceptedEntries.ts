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

/**
 * The runs of entries that touch or overlap with the same billing key and include a fresh entry
 * (an accepted suggestion, or an entry just edited): what the daemon combines in that transaction.
 */
export function acceptedMerges(day: Pick<DayModel, 'start' | 'end' | 'date'>, existing: readonly Entry[], accepted: readonly Entry[]) {
  const fresh = new Set(accepted.map((e) => e.id))
  const pieces = [...existing, ...accepted]
    .filter((e) => e.date === day.date && compareInstants(e.start, day.start) >= 0 && compareInstants(e.end, day.end) <= 0)
    .sort((a, b) => compareInstants(a.start, b.start))
  const merges: { survivor: Entry; absorbed: Entry[] }[] = []
  const done = new Set<Entry>()
  for (const first of pieces) {
    if (done.has(first)) continue
    const group = pieces.filter((e) => sameBillingKey(first, e))
    for (let i = group.findIndex((e) => e === first); i < group.length;) {
      let end = group[i].end
      let j = i + 1
      while (j < group.length && compareInstants(group[j].start, end) <= 0) {
        if (compareInstants(group[j].end, end) > 0) end = group[j].end
        j++
      }
      const run = group.slice(i, j)
      run.forEach((e) => done.add(e))
      if (run.length > 1 && run.some((e) => fresh.has(e.id))) {
        const description = [...new Set(run.map((e) => e.description).filter(Boolean))].join('\n')
        merges.push({ survivor: { ...run[0], end, description }, absorbed: run.slice(1) })
      }
      i = j
    }
  }
  return merges
}
