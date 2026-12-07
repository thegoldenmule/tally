// Pure helpers of the gap popover and the conflicts drawer.
import { describe, expect, it } from 'vitest'
import type { Conflict, DayModel, Entry } from '@/api/types'
import { scenarios } from '@/mocks/fixtures'
import { conflictAgentsText, conflictKindText, conflictParties, recentKeys } from './dayItems'

const sample = scenarios['sample:meeting-overlap']
const day: DayModel = sample.day
const catalog = { projects: sample.catalog.projects, tasks: sample.catalog.tasks }
const tz = day.timezone
const entry = (id: string, start: string, end: string, project_id?: string, task_id?: string): Entry => ({
  id,
  version: 1,
  date: '2026-11-02',
  start,
  end,
  project_id,
  task_id,
  billable: false,
  description: '',
  origin: 'user',
})

describe('recentKeys', () => {
  it('lists the latest entries’ projects first, once each, without archived projects', () => {
    const [p1, p2] = catalog.projects
    const days = [
      { ...day, entries: [entry('a', '2026-11-02T14:00:00Z', '2026-11-02T15:00:00Z', p1.id)] },
      {
        ...day,
        date: '2026-11-03',
        entries: [
          entry('b', '2026-11-03T14:00:00Z', '2026-11-03T15:00:00Z', p2.id),
          entry('c', '2026-11-03T16:00:00Z', '2026-11-03T17:00:00Z', p1.id),
          entry('d', '2026-11-03T18:00:00Z', '2026-11-03T19:00:00Z'),
        ],
      },
    ]
    expect(recentKeys(days, catalog).map((k) => k.project_id)).toEqual([p1.id, p2.id])
    const archived = { ...catalog, projects: catalog.projects.map((p) => (p.id === p1.id ? { ...p, archived: true } : p)) }
    expect(recentKeys(days, archived).map((k) => k.project_id)).toEqual([p2.id])
    expect(recentKeys(days, catalog, 1)).toHaveLength(1)
  })
})

describe('conflictParties', () => {
  it('names the candidates of a multitasking conflict, by stable ID in display order', () => {
    const c = day.conflicts.find((x) => x.kind === 'multitasking')!
    const parties = conflictParties(c, day.entries, catalog, tz)
    expect(parties.map((p) => p.id)).toEqual(c.candidates.map((cand) => cand.candidate_id))
    expect(parties.map((p) => p.party)).toEqual(c.candidates.map((cand) => ({ candidate_id: cand.candidate_id })))
    expect(parties.map((p) => p.name)).toEqual(['Internal meetings · Stand-ups', 'Acme API · Development'])
  })

  it('tells candidates of one project apart by their labels', () => {
    const c = day.conflicts.find((x) => x.kind === 'multitasking')!
    const code = c.candidates[1]
    const twins = [{ ...code, candidate_id: 'a', label: 'main' }, { ...code, candidate_id: 'b', label: 'dev' }]
    const parties = conflictParties({ ...c, candidates: [c.candidates[0], ...twins] }, [], catalog, tz)
    expect(parties.map((p) => p.name)).toEqual(['Internal meetings · Stand-ups', 'Acme API · Development (main)', 'Acme API · Development (dev)'])
  })

  it('numbers candidates whose project and label are the same', () => {
    const c = day.conflicts.find((x) => x.kind === 'multitasking')!
    const code = c.candidates[1]
    const tied = [{ ...code, candidate_id: 'a', label: 'tie' }, { ...code, candidate_id: 'b', label: 'tie' }]
    expect(conflictParties({ ...c, candidates: tied }, [], catalog, tz).map((p) => p.name)).toEqual([
      'Acme API · Development (tie) 1',
      'Acme API · Development (tie) 2',
    ])
  })

  it('names a candidate whose project is not in the catalog by its label', () => {
    const c = day.conflicts.find((x) => x.kind === 'multitasking')!
    const gone = { ...c.candidates[1], key: { project_id: 'prj-gone', billable: true }, label: 'old · main' }
    expect(conflictParties({ ...c, candidates: [gone] }, [], catalog, tz)[0].name).toBe('old · main')
  })

  it('names a candidate without a project by its label', () => {
    const c = day.conflicts.find((x) => x.kind === 'multitasking')!
    const loose = { ...c.candidates[1], key: { billable: false }, label: 'scratch · main' }
    expect(conflictParties({ ...c, candidates: [loose] }, [], catalog, tz)[0].name).toBe('scratch · main')
  })

  it('names the two entries of an overlap, with their times when the projects match', () => {
    const p = catalog.projects[0]
    const es = [entry('e1', '2026-11-02T15:00:00Z', '2026-11-02T16:00:00Z', p.id), entry('e2', '2026-11-02T15:30:00Z', '2026-11-02T17:00:00Z', p.id)]
    const c: Conflict = { ...day.conflicts[0], kind: 'overlap', entry_ids: ['e1', 'e2'], candidates: [] }
    const parties = conflictParties(c, es, catalog, tz)
    expect(parties.map((x) => x.name)).toEqual([`${p.name} 9:00–10:00 am`, `${p.name} 9:30–11:00 am`])
  })

  it('has no parties for kinds with nothing to choose', () => {
    const c = day.conflicts.find((x) => x.kind === 'meeting_unmapped')!
    expect(conflictParties(c, day.entries, catalog, tz)).toEqual([])
    expect(conflictKindText(c.kind)).toBe('Meeting without a project')
  })
})

describe('conflictAgentsText', () => {
  it('names the agents of a multitasking conflict’s sessions', () => {
    // meeting_over_claude (the default) raises no card, so read one under claude_over_meeting.
    const claude = scenarios['meeting-claude-over-meeting'].day
    const m = claude.conflicts.find((x) => x.kind === 'multitasking')!
    expect(conflictKindText(m.kind, conflictAgentsText(m, claude))).toBe('Claude during a meeting')
    const codex = scenarios['codex-meeting'].day
    const c = { session_ids: [...new Set(codex.lanes.agents.flatMap((l) => l.blocks.map((b) => b.session_id)))] }
    expect(conflictKindText('multitasking', conflictAgentsText(c, codex))).toBe('Codex during a meeting')
    const both = { lanes: { ...codex.lanes, agents: [...codex.lanes.agents, ...claude.lanes.agents] } }
    expect(conflictAgentsText({ session_ids: [...c.session_ids, ...m.session_ids] }, both)).toBe('Claude and Codex')
    expect(conflictAgentsText({ session_ids: ['unknown'] }, codex)).toBe('Claude')
  })
})
