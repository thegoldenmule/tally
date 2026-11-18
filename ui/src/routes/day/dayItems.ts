// Pure helpers of the gap popover and the conflicts drawer (WP L).
import type { Conflict, DayModel, Entry, ProjectKey } from '@/api/types'
import type { ConflictParty as Party } from '@/timeline/commands'
import { parseInstant } from '@/lib/intervals'
import { formatDuration, formatRange } from '@/lib/time'
import { agentsOf, agentsText } from '@/lib/agents'
import { entryProjectLabel, keyLabel, type Catalog } from '@/timeline/model'

/** How many recent projects the gap popover offers. */
export const RECENT_LIMIT = 5

/**
 * The project keys of the most recent entries of `days` (latest end first), one per project and
 * task, archived projects left out. The popover passes the days in the query cache, so the list
 * starts with what the user just worked on.
 */
export function recentKeys(days: DayModel[], catalog: Catalog, limit = RECENT_LIMIT): ProjectKey[] {
  const active = new Set(catalog.projects.filter((p) => !p.archived).map((p) => p.id))
  const entries = days.flatMap((d) => d.entries).sort((a, b) => parseInstant(b.end) - parseInstant(a.end))
  const out: ProjectKey[] = []
  const seen = new Set<string>()
  for (const e of entries) {
    if (!e.project_id || !active.has(e.project_id)) continue
    const k = `${e.project_id}/${e.task_id ?? ''}`
    if (seen.has(k)) continue
    seen.add(k)
    out.push({ project_id: e.project_id, task_id: e.task_id, billable: e.billable })
    if (out.length === limit) break
  }
  return out
}

/**
 * The coding agents of a conflict's sessions in the day's lanes ("Claude", "Codex" or "Claude and
 * Codex"); Claude when none of its sessions is in the lanes.
 */
export function conflictAgentsText(c: Pick<Conflict, 'session_ids'>, day: Pick<DayModel, 'lanes'>): string {
  const ids = new Set(c.session_ids)
  return agentsText(agentsOf(day.lanes.agents.flatMap((l) => l.blocks.filter((b) => ids.has(b.session_id)).map((b) => b.agent))))
}

/** Human name of a conflict kind; `agents` names who was prompted during a meeting (default Claude). */
export function conflictKindText(kind: Conflict['kind'], agents = 'Claude'): string {
  switch (kind) {
    case 'multitasking':
      return `${agents} during a meeting`
    case 'overlap':
      return 'Overlapping entries'
    case 'fragmented':
      return 'Fragmented time'
    case 'unattended_cap':
      return 'Unattended turn capped'
    case 'needs_project':
      return 'Needs a project'
    case 'meeting_unmapped':
      return 'Meeting without a project'
  }
}

/** One party of a conflict: who can get its time. */
export interface ConflictParty {
  /** Stable entry or candidate ID for React reconciliation. */
  id: string
  /** The party as the resolve command takes it: by value, never by position. */
  party: Party
  /** Short name for buttons, e.g. "Acme API". */
  name: string
  /** Longer description for the list, e.g. "Team standup → Internal · Standup, 30 min". */
  description: string
}

/**
 * The parties of a conflict: the two entries of an overlap (its entry_ids), else its candidates.
 * Empty when nothing can be chosen.
 */
export function conflictParties(c: Conflict, entries: Entry[], catalog: Catalog, tz: string): ConflictParty[] {
  if (c.kind === 'overlap' && c.entry_ids.length === 2) {
    const parties = c.entry_ids.map((id) => {
      const e = entries.find((x) => x.id === id)
      const name = e ? entryProjectLabel(e, catalog) : 'Entry'
      const when = e ? formatRange(parseInstant(e.start), parseInstant(e.end), tz) : ''
      return { id, party: { entry_id: id }, name, when, description: [name, when, e?.description ? `“${e.description}”` : ''].filter(Boolean).join(', ') }
    })
    // Two entries of one project: tell them apart by their times.
    const same = parties[0].name === parties[1].name
    return parties.map(({ when, ...p }) => (same && when ? { ...p, name: `${p.name} ${when}` } : p))
  }
  return c.candidates.map((cand) => {
    const project = keyLabel(cand.key, catalog)
    const name = cand.label || project
    const coverage = cand.seconds > 0 && cand.seconds < 60 ? '<1 min' : formatDuration(cand.seconds * 1000)
    const target = cand.label && cand.key.project_id ? ` → ${project}` : ''
    return {
      id: cand.candidate_id,
      party: { candidate_id: cand.candidate_id },
      name,
      description: `${name}${target}, ${coverage}`,
    }
  })
}
