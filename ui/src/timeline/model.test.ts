// The day timeline's project lanes (one per project, commits inside) built by buildLanes, and
// "Remember this" building its rule from a turn's own attribution key.
import { describe, expect, it } from 'vitest'
import type { ActivityBlock, ActivityLane, CommitMarker, DayModel } from '@/api/types'
import { scenarios } from '@/mocks/fixtures'
import { buildLanes, type TLBlock } from './model'
import type { RepoRef } from './projectLanes'
import { ruleFrom } from './SelectionPanel'

const TREX = '/Users/x/projects/oci/trex-pilot'
const dirLane = (path: string, blocks: ActivityBlock[] = []): ActivityLane => ({ key: `dir:${path}`, label: path, blocks })

describe('buildLanes project lanes', () => {
  const sample = scenarios['sample:meeting-overlap']
  const catalog = { projects: sample.catalog.projects, tasks: sample.catalog.tasks }
  const base: DayModel = sample.day
  const turn = (start: string, end: string, session: string): ActivityBlock => ({
    kind: 'turn',
    start,
    end,
    session_id: session,
    prompt_id: `${session}-p`,
    key: { project_id: '', billable: false },
    capped: false,
    weight: 1,
  })
  const attention = (start: string, end: string): ActivityBlock => ({ ...turn(start, end, 'a'), kind: 'attention' })
  const commit = (sha: string, repo: string, at: string): CommitMarker => ({ repo_id: repo, sha, at, subject: `subject ${sha}` })

  const day: DayModel = {
    ...base,
    conflicts: [],
    lanes: {
      ...base.lanes,
      claude: [
        dirLane(TREX, [turn('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 's1'), attention('2026-11-02T15:30:00Z', '2026-11-02T15:40:00Z')]),
        { key: 'r-api', label: 'acme-api', repo_root: '/src/acme-api', blocks: [turn('2026-11-02T16:00:00Z', '2026-11-02T16:10:00Z', 's2')] },
        dirLane(`${TREX}/.claude/worktrees/lmt-4`, [turn('2026-11-02T15:10:00Z', '2026-11-02T15:50:00Z', 's3')]),
      ],
      commits: [
        commit('aaaaaaa1', 'r-api', '2026-11-02T16:05:00Z'),
        commit('bbbbbbb2', 'r-trex', '2026-11-02T15:20:00Z'),
        commit('ccccccc3', 'r-web', '2026-11-02T17:00:00Z'),
      ],
    },
  }
  const repos: RepoRef[] = [
    { id: 'r-trex', name: 'trex-pilot', root: TREX },
    { id: 'r-web', name: 'acme-web', root: '/src/acme-web' },
  ]
  const lanes = buildLanes(day, day.entries, { ...catalog, repos }, new Set())
  const projects = lanes.filter((l) => l.kind === 'project')

  it('has one lane per project in first-appearance order, then commit-only projects, and no commits lane', () => {
    expect(lanes.map((l) => l.id)).toEqual(['calendar', 'project:trex-pilot', 'project:acme-api', 'project:acme-web', 'suggested', 'timesheet'])
    expect(projects.map((l) => [l.label, l.a11yLabel, l.badge, l.colour])).toEqual([
      ['trex-pilot', 'Claude activity in trex-pilot', 'claude', 0],
      ['acme-api', 'Claude activity in acme-api', 'claude', 1],
      ['acme-web', 'Commits in acme-web', 'commits', 2],
    ])
  })

  it('merges worktree lanes, keeping each block’s source key, colour and the attention underlays', () => {
    const trex = projects[0]
    const kinds = trex.blocks.map((b: TLBlock) => [b.id, b.sourceKey, b.laneId])
    expect(kinds).toEqual([
      [`turn:dir:${TREX}:s1:s1-p`, `dir:${TREX}`, 'project:trex-pilot'],
      [`turn:dir:${TREX}/.claude/worktrees/lmt-4:s3:s3-p`, `dir:${TREX}/.claude/worktrees/lmt-4`, 'project:trex-pilot'],
      ['commit:bbbbbbb2', 'r-trex', 'project:trex-pilot'],
      // sorted by start: 15:00, 15:10, 15:20
    ])
    expect(trex.blocks.filter((b) => b.kind === 'turn').every((b) => b.colour === 0)).toBe(true)
    expect(trex.underlays).toHaveLength(1)
    expect(trex.underlays[0].colour).toBe(0)
    expect(trex.detail).toBe(`${TREX}\n${TREX}/.claude/worktrees/lmt-4`)
    expect(trex.blocks[1].label).toMatch(/^Claude turn in trex-pilot \(worktree lmt-4\), /)
    expect(trex.blocks[0].title).toBe('trex-pilot')
  })

  it('puts each commit in its project lane, with its existing label shape', () => {
    const api = projects[1]
    expect(api.blocks.map((b) => b.id)).toEqual(['turn:r-api:s2:s2-p', 'commit:aaaaaaa1'])
    expect(api.blocks[1].label).toMatch(/^Commit aaaaaaa in acme-api: subject aaaaaaa1, /)
    expect(projects[2].blocks.map((b) => b.id)).toEqual(['commit:ccccccc3'])
    expect(projects[2].detail).toBe('/src/acme-web')
  })

  it('without the repo list, a commit whose repo has no lane gets a lane named by its repo id', () => {
    const ids = buildLanes(day, day.entries, catalog, new Set()).map((l) => l.id)
    expect(ids).toEqual(['calendar', 'project:trex-pilot', 'project:acme-api', 'project:r-trex', 'project:r-web', 'suggested', 'timesheet'])
  })
})

describe('ruleFrom', () => {
  const block = (sourceKey: string, start: number, end: number): TLBlock =>
    ({ id: `turn:${sourceKey}:${start}`, laneId: 'project:x', sourceKey, kind: 'turn', start, end, conflictIds: [] }) as unknown as TLBlock

  it('makes a repo rule from the longest turn’s repo key', () => {
    const r = ruleFrom([block('dir:/a', 0, 10), block('r-api', 0, 20)], 'prj', 'tsk')
    expect(r).toEqual({ enabled: true, priority: 100, match: { kind: 'repo', value: 'r-api' }, then: { project_id: 'prj', task_id: 'tsk' } })
  })

  it('makes a dir rule from a dir key', () => {
    const r = ruleFrom([block(`dir:${TREX}/.claude/worktrees/lmt-4`, 0, 30), block('r-api', 0, 20)], 'prj')
    expect(r?.match).toEqual({ kind: 'dir', value: `${TREX}/.claude/worktrees/lmt-4` })
    expect(r?.priority).toBe(100)
  })

  it('falls back to the longest meeting, and to nothing', () => {
    const meeting = { id: 'meeting:m', laneId: 'calendar', kind: 'meeting', title: 'Standup (daily)', start: 0, end: 5, conflictIds: [] } as unknown as TLBlock
    expect(ruleFrom([meeting], 'prj')?.match).toEqual({ kind: 'calendar_title_regex', value: '^Standup \\(daily\\)$' })
    expect(ruleFrom([], 'prj')).toBeUndefined()
  })
})
