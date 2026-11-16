// The day timeline's project lanes (one per repo or folder, worktrees folded in, commits inside)
// built by buildLanes, and "Remember this" building its rule from a turn's own attribution key.
import { describe, expect, it } from 'vitest'
import type { ActivityBlock, ActivityLane, CommitMarker, DayModel } from '@/api/types'
import { scenarios } from '@/mocks/fixtures'
import { buildLanes, type Catalog, type TLBlock } from './model'
import type { RepoRef } from './projectLanes'
import { ruleFrom } from './SelectionPanel'

const TERN = '/Users/x/projects/work/tern-pilot'
const WT4 = `${TERN}/.claude/worktrees/lmt-4`
const dirLane = (path: string, blocks: ActivityBlock[] = []): ActivityLane => ({ key: `dir:${path}`, label: path, blocks })

const sample = scenarios['sample:meeting-overlap']
const catalog: Catalog = { projects: sample.catalog.projects, tasks: sample.catalog.tasks }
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
const withLanes = (claude: ActivityLane[], commits: CommitMarker[]): DayModel => ({ ...base, conflicts: [], lanes: { ...base.lanes, claude, commits } })
const projectLanes = (day: DayModel, cat: Catalog = catalog) => buildLanes(day, day.entries, cat, new Set()).filter((l) => l.kind === 'project')

describe('buildLanes project lanes', () => {
  const day = withLanes(
    [
      dirLane(TERN, [turn('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 's1'), attention('2026-11-02T15:30:00Z', '2026-11-02T15:40:00Z')]),
      { key: 'r-api', label: 'acme-api', repo_root: '/src/acme-api', blocks: [turn('2026-11-02T16:00:00Z', '2026-11-02T16:10:00Z', 's2')] },
      dirLane(WT4, [turn('2026-11-02T15:10:00Z', '2026-11-02T15:50:00Z', 's3')]),
    ],
    [commit('aaaaaaa1', 'r-api', '2026-11-02T16:05:00Z'), commit('bbbbbbb2', 'r-tern', '2026-11-02T15:20:00Z'), commit('ccccccc3', 'r-web', '2026-11-02T17:00:00Z')],
  )
  const repos: RepoRef[] = [
    { id: 'r-tern', name: 'tern-pilot', root: TERN },
    { id: 'r-web', name: 'acme-web', root: '/src/acme-web' },
  ]
  const lanes = buildLanes(day, day.entries, { ...catalog, repos }, new Set())
  const projects = lanes.filter((l) => l.kind === 'project')

  it('has one lane per folder in first-appearance order, then commit-only repos, and no commits lane', () => {
    expect(lanes.map((l) => l.id)).toEqual(['calendar', `project:${TERN}`, 'project:/src/acme-api', 'project:/src/acme-web', 'suggested', 'timesheet'])
    expect(projects.map((l) => [l.label, l.a11yLabel, l.badge, l.colour])).toEqual([
      ['tern-pilot', 'Claude activity in tern-pilot', 'claude', 0],
      ['acme-api', 'Claude activity in acme-api', 'claude', 1],
      ['acme-web', 'Commits in acme-web', 'commits', 2],
    ])
  })

  it('folds worktree lanes in, keeping each block’s source key, colour and the attention underlays', () => {
    const tern = projects[0]
    expect(tern.blocks.map((b: TLBlock) => [b.id, b.sourceKey, b.laneId])).toEqual([
      [`turn:dir:${TERN}:s1:s1-p`, `dir:${TERN}`, `project:${TERN}`],
      [`turn:dir:${WT4}:s3:s3-p`, `dir:${WT4}`, `project:${TERN}`],
      [`commit:project:${TERN}:bbbbbbb2`, 'r-tern', `project:${TERN}`],
    ])
    expect(tern.blocks.filter((b) => b.kind === 'turn').every((b) => b.colour === 0)).toBe(true)
    expect(tern.underlays).toEqual([expect.objectContaining({ colour: 0 })])
    expect(tern.detail).toBe(`${TERN}\n${WT4}`)
    expect(tern.blocks[1].label).toMatch(/^Claude turn in tern-pilot \(worktree lmt-4\), /)
    expect(tern.blocks[0].title).toBe('tern-pilot')
  })

  it('puts each commit in its lane, with its existing label shape', () => {
    expect(projects[1].blocks.map((b) => b.id)).toEqual(['turn:r-api:s2:s2-p', 'commit:project:/src/acme-api:aaaaaaa1'])
    expect(projects[1].blocks[1].label).toMatch(/^Commit aaaaaaa in acme-api: subject aaaaaaa1, /)
    expect(projects[2].blocks.map((b) => b.id)).toEqual(['commit:project:/src/acme-web:ccccccc3'])
    expect(projects[2].detail).toBe('/src/acme-web')
  })

  it('holds back commits it cannot place while the repo list loads', () => {
    expect(projectLanes(day, { ...catalog, reposPending: true }).map((l) => [l.id, l.blocks.filter((b) => b.kind === 'commit').length])).toEqual([
      [`project:${TERN}`, 0],
      ['project:/src/acme-api', 1],
    ])
  })

  it('puts commits of unknown repos in one "Other commits" lane once the repo list fails', () => {
    const other = projectLanes(day).at(-1)!
    expect([other.id, other.label, other.a11yLabel, other.badge]).toEqual(['project:other-commits', 'Other commits', 'Other commits', 'commits'])
    expect(other.blocks.map((b) => b.id)).toEqual(['commit:project:other-commits:bbbbbbb2', 'commit:project:other-commits:ccccccc3'])
    expect(other.blocks[0].label).toMatch(/^Commit bbbbbbb in an unknown repository: /)
  })
})

describe('commits the main repo and its worktrees both log', () => {
  const day = withLanes(
    [{ key: 'r-wt', label: 'lmt-4', repo_root: WT4, blocks: [turn('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 's1')] }],
    [commit('dddddddd', 'r-wt', '2026-11-02T15:10:00Z'), commit('dddddddd', 'r-tern', '2026-11-02T15:10:00Z'), commit('eeeeeeee', 'r-wt', '2026-11-02T15:20:00Z')],
  )
  const repos: RepoRef[] = [
    { id: 'r-tern', name: 'tern-pilot', root: TERN },
    { id: 'r-wt', name: 'lmt-4', root: WT4 },
  ]

  it('shows each sha once per lane, preferring the copy from outside the worktree, with unique ids', () => {
    const [lane] = projectLanes(day, { ...catalog, repos })
    const ids = lane.blocks.filter((b) => b.kind === 'commit').map((b) => b.id)
    expect(ids).toEqual([`commit:project:${TERN}:dddddddd`, `commit:project:${TERN}:eeeeeeee`])
    expect(lane.blocks.find((b) => b.id.endsWith(':dddddddd'))!.sourceKey).toBe('r-tern')
    expect(new Set(buildLanes(day, day.entries, { ...catalog, repos }, new Set()).flatMap((l) => l.blocks.map((b) => b.id))).size).toBe(
      buildLanes(day, day.entries, { ...catalog, repos }, new Set()).flatMap((l) => l.blocks).length,
    )
  })
})

describe('commit ids', () => {
  it('stay the same when the repo list arrives and another copy wins the dedupe', () => {
    const day = withLanes(
      [{ key: 'r-wt', label: 'lmt-4', repo_root: WT4, blocks: [turn('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 's1')] }],
      [commit('dddddddd', 'r-wt', '2026-11-02T15:10:00Z'), commit('dddddddd', 'r-tern', '2026-11-02T15:10:00Z')],
    )
    const commitsOf = (cat: Catalog) => projectLanes(day, cat).flatMap((l) => l.blocks.filter((b) => b.kind === 'commit').map((b) => [b.id, b.sourceKey]))
    const loading = commitsOf({ ...catalog, reposPending: true })
    const loaded = commitsOf({ ...catalog, repos: [{ id: 'r-tern', name: 'tern-pilot', root: TERN }, { id: 'r-wt', name: 'lmt-4', root: WT4 }] })
    expect(loading).toEqual([[`commit:project:${TERN}:dddddddd`, 'r-wt']])
    expect(loaded).toEqual([[`commit:project:${TERN}:dddddddd`, 'r-tern']])
  })
})

describe('folders that share a name', () => {
  it('get separate lanes, labelled with the parent folder', () => {
    const day = withLanes(
      [
        dirLane('/w/acme/api', [turn('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 's1')]),
        dirLane('/w/globex/api', [turn('2026-11-02T16:00:00Z', '2026-11-02T16:30:00Z', 's2')]),
      ],
      [],
    )
    expect(projectLanes(day).map((l) => [l.id, l.label, l.a11yLabel])).toEqual([
      ['project:/w/acme/api', 'api (acme)', 'Claude activity in api (acme)'],
      ['project:/w/globex/api', 'api (globex)', 'Claude activity in api (globex)'],
    ])
  })

  it('keep a repo and a same-named download folder apart', () => {
    const day = withLanes(
      [
        { key: 'r-tally', label: 'tally', repo_root: '/Users/me/src/tally', blocks: [turn('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 's1')] },
        dirLane('/Users/me/Downloads/tally', [turn('2026-11-02T16:00:00Z', '2026-11-02T16:30:00Z', 's2')]),
      ],
      [],
    )
    expect(projectLanes(day).map((l) => l.label)).toEqual(['tally (src)', 'tally (Downloads)'])
  })

  it('treat Windows drive letters case-insensitively', () => {
    const day = withLanes(
      [
        dirLane('C:\\Users\\me\\proj', [turn('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 's1')]),
        dirLane('c:/Users/me/proj/.claude/worktrees/w1', [turn('2026-11-02T16:00:00Z', '2026-11-02T16:30:00Z', 's2')]),
      ],
      [],
    )
    expect(projectLanes(day).map((l) => [l.id, l.label, l.blocks.length])).toEqual([['project:c:/Users/me/proj', 'proj', 2]])
  })
})

describe('ruleFrom', () => {
  const block = (sourceKey: string, start: number, end: number): TLBlock =>
    ({ id: `turn:${sourceKey}:${start}`, laneId: 'project:x', sourceKey, kind: 'turn', start, end, conflictIds: [] }) as unknown as TLBlock
  const repos: RepoRef[] = [
    { id: 'r-api', name: 'acme-api', root: '/Users/me/src/acme-api' },
    { id: 'r-tern', name: 'tern-pilot', root: TERN },
    { id: 'r-wt', name: 'lmt-4', root: WT4 },
    { id: 'r-lone-wt', name: 'feat', root: '/Users/me/src/lone/.claude/worktrees/feat' },
  ]

  it('makes a repo rule from the longest turn’s repo key', () => {
    const r = ruleFrom([block('dir:/a', 0, 10), block('r-api', 0, 20)], 'prj', 'tsk')
    expect(r).toEqual({ enabled: true, priority: 100, match: { kind: 'repo', value: 'r-api' }, then: { project_id: 'prj', task_id: 'tsk' } })
  })

  it('makes an enabled dir rule on a leaf folder', () => {
    const r = ruleFrom([block('dir:/Users/me/notes', 0, 30)], 'prj', undefined, repos)
    expect(r).toMatchObject({ enabled: true, priority: 100, match: { kind: 'dir', value: '/Users/me/notes' } })
  })

  it('makes a broad dir rule disabled: home, a root, a parent of a repo', () => {
    for (const dir of ['/Users/me', '/', '/Users/me/src']) {
      const r = ruleFrom([block(`dir:${dir}`, 0, 30)], 'prj', undefined, repos)
      expect(r, dir).toMatchObject({ enabled: false, priority: 100, match: { kind: 'dir', value: dir } })
    }
  })

  it('targets the project behind a worktree turn, not the worktree', () => {
    expect(ruleFrom([block(`dir:${WT4}/src`, 0, 30)], 'prj', undefined, repos)?.match).toEqual({ kind: 'dir', value: TERN })
    expect(ruleFrom([block('r-wt', 0, 30)], 'prj', undefined, repos)?.match).toEqual({ kind: 'repo', value: 'r-tern' })
    expect(ruleFrom([block('dir:C:/Users/me/proj/.claude/worktrees/w1', 0, 30)], 'prj', undefined, repos)?.match).toEqual({ kind: 'dir', value: 'C:/Users/me/proj' })
    // No known repo at the project folder: keep the worktree's own key.
    expect(ruleFrom([block('r-lone-wt', 0, 30)], 'prj', undefined, repos)?.match).toEqual({ kind: 'repo', value: 'r-lone-wt' })
  })

  it('falls back to the longest meeting, and to nothing', () => {
    const meeting = { id: 'meeting:m', laneId: 'calendar', kind: 'meeting', title: 'Standup (daily)', start: 0, end: 5, conflictIds: [] } as unknown as TLBlock
    expect(ruleFrom([meeting], 'prj')?.match).toEqual({ kind: 'calendar_title_regex', value: '^Standup \\(daily\\)$' })
    expect(ruleFrom([], 'prj')).toBeUndefined()
  })
})
