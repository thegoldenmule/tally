// The day timeline's project lanes (one per repo or folder with Claude activity, worktrees folded
// in) built by buildLanes, their turns merged into spans that join across short and counted pauses
// with their commits as evidence, and "Remember this" building its rule from a turn's own
// attribution key.
import { describe, expect, it } from 'vitest'
import type { ActivityBlock, ActivityLane, CommitMarker, Conflict, DayModel, ProjectKey } from '@/api/types'
import { parseInstant } from '@/lib/intervals'
import { scenarios } from '@/mocks/fixtures'
import { buildLanes, type Catalog, type TLBlock } from './model'
import type { RepoRef } from './projectLanes'
import { evidenceFor, proposalEvidence, ruleFrom, withTurns } from './evidence'

const TERN = '/Users/x/projects/work/tern-pilot'
const WT4 = `${TERN}/.claude/worktrees/lmt-4`
const dirLane = (path: string, blocks: ActivityBlock[] = []): ActivityLane => ({ key: `dir:${path}`, label: path, blocks })

const sample = scenarios['sample:meeting-overlap']
const catalog: Catalog = sample.catalog
const base: DayModel = sample.day
const NONE: ProjectKey = { project_id: '', billable: false }
const turn = (start: string, end: string, session: string, key: ProjectKey = NONE, branch?: string): ActivityBlock => ({
  kind: 'turn',
  start,
  end,
  session_id: session,
  agent: 'claude',
  prompt_id: `${session}-p`,
  key,
  capped: false,
  weight: 1,
  branch,
})
const attention = (start: string, end: string): ActivityBlock => ({ ...turn(start, end, 'a'), kind: 'attention' })
const commit = (sha: string, repo: string, at: string): CommitMarker => ({ repo_id: repo, sha, at, subject: `subject ${sha}` })
const withLanes = (agents: ActivityLane[], commits: CommitMarker[]): DayModel => ({ ...base, conflicts: [], lanes: { ...base.lanes, agents, commits } })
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

  it('has one lane per folder with Claude activity, in first-appearance order, and none for commits alone', () => {
    expect(lanes.map((l) => l.id)).toEqual(['calendar', `project:${TERN}`, 'project:/src/acme-api', 'suggested', 'timesheet'])
    expect(projects.map((l) => [l.label, l.a11yLabel, l.agents])).toEqual([
      ['tern-pilot', 'Claude activity in tern-pilot', ['claude']],
      ['acme-api', 'Claude activity in acme-api', ['claude']],
    ])
    // acme-web only has a commit that day: no lane, and in no span.
    expect(lanes.flatMap((l) => l.blocks.flatMap((b) => [b, ...(b.commits ?? [])])).some((b) => b.id.includes('ccccccc3'))).toBe(false)
  })

  it('folds worktree lanes in: overlapping turns become one span that keeps each turn’s source key', () => {
    const tern = projects[0]
    // The span takes its longest turn's key (the worktree's 40 minutes).
    expect(tern.blocks.map((b: TLBlock) => [b.id, b.kind, b.sourceKey, b.laneId])).toEqual([[`span:turn:dir:${TERN}:s1:s1-p`, 'span', `dir:${WT4}`, `project:${TERN}`]])
    const span = tern.blocks[0]
    expect([span.start, span.end]).toEqual([parseInstant('2026-11-02T15:00:00Z'), parseInstant('2026-11-02T15:50:00Z')])
    expect(span.turns!.map((b) => [b.id, b.kind, b.sourceKey])).toEqual([
      [`turn:dir:${TERN}:s1:s1-p`, 'turn', `dir:${TERN}`],
      [`turn:dir:${WT4}:s3:s3-p`, 'turn', `dir:${WT4}`],
    ])
    expect(span.clients?.map((c) => c.name)).toEqual(['No client'])
    expect(span.title).toBe('tern-pilot')
    expect(span.label).toMatch(/^Activity in tern-pilot, .*, 2 turns, 50 min active, 1 commit, maps to No project$/)
    expect(span.turns![1].label).toMatch(/^Claude turn in tern-pilot \(worktree lmt-4\), /)
    // The attention lies under the span: no band.
    expect(tern.underlays).toEqual([])
    expect(tern.info).toMatchObject({
      kind: 'directory', path: TERN, remote: undefined, checkouts: [{ path: WT4, agentWorktree: true }],
    })
  })

  it('keeps each commit as evidence of the span it was made in, never as a block', () => {
    expect(projects.flatMap((l) => l.blocks.map((b) => b.kind))).toEqual(['span', 'span'])
    expect(projects[1].blocks[0].commits!.map((b) => b.id)).toEqual(['commit:project:/src/acme-api:aaaaaaa1'])
    expect(projects[1].blocks[0].commits![0].label).toMatch(/^Commit aaaaaaa in acme-api: subject aaaaaaa1, /)
    expect(projects[0].blocks[0].commits!.map((b) => b.id)).toEqual([`commit:project:${TERN}:bbbbbbb2`])
  })

  it('leaves out commits of repos it cannot place (unknown, or the repo list not read yet), with no "Other commits" lane', () => {
    expect(projectLanes(day).map((l) => [l.id, l.blocks.flatMap((b) => b.commits!.map((c) => c.id))])).toEqual([
      [`project:${TERN}`, []],
      ['project:/src/acme-api', ['commit:project:/src/acme-api:aaaaaaa1']],
    ])
  })
})

describe('project lane details', () => {
  const codex = '/Users/x/.codex/worktrees/123/tern-pilot'
  const clone = '/src/clone'
  const a = turn('2026-11-02T15:00:00Z', '2026-11-02T15:20:00Z', 's1', NONE, 'main')
  const b = turn('2026-11-02T15:10:00Z', '2026-11-02T15:30:00Z', 's2', NONE, 'feature')
  const day = withLanes([{ key: 'tern', repo_root: TERN, label: 'tern-pilot', blocks: [
    { ...a, checkout_root: WT4 },
    { ...a, checkout_root: WT4 + '/', kind: 'attention' },
    { ...b, agent: 'codex', checkout_root: codex },
    { ...b, branch: '', checkout_root: TERN },
    { ...a, start: '2026-11-02T15:35:00Z', end: '2026-11-02T15:40:00Z', checkout_root: clone },
  ] }], [commit('aaaaaaa', 'clone', a.end)])
  const repo = { id: 'tern', name: 'tern-pilot', root: TERN }

  it('lists distinct folded checkouts, branches and sessions, and counts overlapping minutes once', () => {
    const remote = 'git@example.com:team/tern-pilot.git'
    const [lane] = projectLanes(day, { ...catalog, repos: [
      { ...repo, remote_url: remote }, { id: 'clone', name: 'copy', root: clone, remote_url: 'another remote' },
    ] })
    expect(lane.agents).toEqual(['claude', 'codex'])
    expect(lane.info).toEqual({
      kind: 'repo', path: TERN, remote,
      checkouts: [
        { path: codex, agentWorktree: true }, { path: WT4, agentWorktree: true }, { path: clone, agentWorktree: false },
      ],
      branches: ['feature', 'main'], activeMinutes: 35, sessions: 2,
    })
  })

  it('keeps the repo path and kind when the catalog has no remote', () => {
    const [lane] = projectLanes(day, { ...catalog, repos: [repo] })
    expect(lane.info).toMatchObject({ kind: 'repo', path: TERN, remote: undefined })
  })
})

describe('commits the main repo and its worktrees both log', () => {
  const day = withLanes(
    [{ key: 'r-tern', label: 'tern-pilot', repo_root: TERN, blocks: [{ ...turn('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 's1'), checkout_root: WT4 }] }],
    [commit('dddddddd', 'r-wt', '2026-11-02T15:10:00Z'), commit('dddddddd', 'r-tern', '2026-11-02T15:10:00Z'), commit('eeeeeeee', 'r-wt', '2026-11-02T15:20:00Z')],
  )
  const repos: RepoRef[] = [
    { id: 'r-tern', name: 'tern-pilot', root: TERN },
    { id: 'r-wt', name: 'lmt-4', root: WT4 },
  ]

  it('shows each sha once per lane, preferring the copy from outside the worktree, with unique ids', () => {
    const [lane] = projectLanes(day, { ...catalog, repos })
    const commits = lane.blocks[0].commits!
    expect(commits.map((b) => b.id)).toEqual([`commit:project:${TERN}:dddddddd`, `commit:project:${TERN}:eeeeeeee`])
    expect(commits.find((b) => b.id.endsWith(':dddddddd'))!.sourceKey).toBe('r-tern')
    expect(lane.blocks[0].hover).toMatch(/ · 2 commits\n/)
  })
})

describe('commit ids', () => {
  it('keeps nested checkout turns, commits and suggested rules on their engine lanes', () => {
    const inner = WT4 + '/.claude/worktrees/inner'
    const repos = [
      { id: 'main', root: TERN, name: 'main' },
      { id: 'outer', root: WT4, name: 'outer' },
      { id: 'inner', root: inner, name: 'inner' },
    ]
    const b = turn('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 's1')
    const day = withLanes([
      { key: 'main', label: 'main', repo_root: TERN, blocks: [{ ...b, checkout_root: WT4 }] },
      { key: 'inner', label: 'inner', repo_root: inner, blocks: [b] },
    ], [commit('same', 'outer', b.start), commit('same', 'inner', b.start)])
    const lanes = projectLanes(day, { ...catalog, repos })
    expect(lanes.map(l => [l.id, l.blocks[0].commits?.map(c => c.sourceKey), ruleFrom(l.blocks, 'p', undefined, repos)?.match.value])).toEqual([
      [`project:${TERN}`, ['outer'], 'main'],
      [`project:${inner}`, ['inner'], 'inner'],
    ])

    // A previously folded block already carries its engine-selected parent key.
    const prior = withLanes([{ key: 'outer', label: 'outer', repo_root: WT4, blocks: [{ ...b, checkout_root: inner }] }], [])
    const [lane] = projectLanes(prior, { ...catalog, repos })
    expect(lane.id).toBe(`project:${WT4}`)
    expect(ruleFrom(lane.blocks, 'p', undefined, repos)?.match.value).toBe('outer')
  })

  it('stay on the unfolded checkout when the repo list arrives with another copy', () => {
    const day = withLanes(
      [{ key: 'r-wt', label: 'lmt-4', repo_root: WT4, blocks: [turn('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 's1')] }],
      [commit('dddddddd', 'r-wt', '2026-11-02T15:10:00Z'), commit('dddddddd', 'r-tern', '2026-11-02T15:10:00Z')],
    )
    const commitsOf = (cat: Catalog) => projectLanes(day, cat).flatMap((l) => l.blocks.flatMap((b) => b.commits!.map((c) => [c.id, c.sourceKey])))
    const loading = commitsOf(catalog)
    const loaded = commitsOf({ ...catalog, repos: [{ id: 'r-tern', name: 'tern-pilot', root: TERN }, { id: 'r-wt', name: 'lmt-4', root: WT4 }] })
    expect(loading).toEqual([[`commit:project:${WT4}:dddddddd`, 'r-wt']])
    expect(loaded).toEqual(loading)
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

  it('keep different recorded drive letters in separate lanes', () => {
    const day = withLanes(
      [
        dirLane('C:\\Users\\me\\proj', [turn('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 's1')]),
        dirLane('c:/Users/me/proj/.claude/worktrees/w1', [turn('2026-11-02T16:00:00Z', '2026-11-02T16:30:00Z', 's2')]),
      ],
      [],
    )
    expect(projectLanes(day).map((l) => l.id).sort()).toEqual(['project:C:/Users/me/proj', 'project:c:/Users/me/proj'])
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

  it('uses the directory project folder or the repo key supplied by the engine', () => {
    expect(ruleFrom([block(`dir:${WT4}/src`, 0, 30)], 'prj', undefined, repos)?.match).toEqual({ kind: 'dir', value: TERN })
    expect(ruleFrom([block('r-wt', 0, 30)], 'prj', undefined, repos)?.match).toEqual({ kind: 'repo', value: 'r-wt' })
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

describe('spans in a project lane', () => {
  const P1: ProjectKey = { project_id: 'p1', billable: true }
  const P2: ProjectKey = { project_id: 'p2', billable: true }
  const at = (hm: string) => `2026-11-02T${hm}:00Z`
  const conflict = (id: string, session: string, start: string, end: string): Conflict => ({
    id,
    kind: 'multitasking',
    start: at(start),
    end: at(end),
    session_ids: [session],
    entry_ids: [],
    proposal_ids: [],
    occurrence_keys: [],
    candidates: [],
  })
  const att = (start: string, end: string, session: string, key: ProjectKey, weight = 1): ActivityBlock => ({
    ...turn(start, end, session, key),
    kind: 'attention',
    prompt_id: undefined,
    weight,
  })
  const laneOf = (blocks: ActivityBlock[], wt: ActivityBlock[] = [], conflicts: Conflict[] = []) => {
    const day = { ...withLanes([dirLane(TERN, blocks), dirLane(WT4, wt)], []), conflicts }
    return projectLanes(day)[0]
  }

  it('merges overlapping turns from a folder and its worktree into one span, with branches and a hover', () => {
    const lane = laneOf([turn(at('15:00'), at('15:30'), 's1', P1, 'main')], [turn(at('15:20'), at('16:00'), 's2', P1, 'feat')])
    expect(lane.blocks).toHaveLength(1)
    const [span] = lane.blocks
    expect(span.kind).toBe('span')
    expect(span.roleDescription).toBe('activity')
    expect(span.title).toBe('main, feat')
    expect(span.label).toMatch(/^Activity in tern-pilot on main and feat, .*, 2 turns, 1 h active, maps to /)
    expect(span.hover.split('\n')).toEqual(['tern-pilot', 'Branches: main, feat', expect.stringMatching(/ · 2 turns · 1 h active$/), expect.stringMatching(/^Maps to /)])
    expect(span.key).toEqual(P1)
    expect(span.joined).toEqual({ before: false, after: false })
  })

  it('keeps both recorded checkout paths when folded turns share a branch', () => {
    const roots = [WT4, TERN + '/.claude/worktrees/second']
    const blocks = roots.map((checkout_root, i) => ({ ...turn(at('15:00'), at('15:30'), 's' + i, P1, 'main'), checkout_root }))
    const [span] = laneOf(blocks).blocks
    expect(span.checkoutRoots).toEqual(roots)
    for (const root of roots) {
      expect(span.hover).toContain(root)
      expect(span.turns!.some((t) => t.label.includes(root))).toBe(true)
    }
  })

  it('merges touching turns and keeps a long pause between runs', () => {
    const lane = laneOf([turn(at('15:00'), at('15:30'), 's1'), turn(at('15:30'), at('15:45'), 's2'), turn(at('16:01'), at('16:10'), 's3')])
    expect(lane.blocks.map((b) => [b.id, b.turns!.length])).toEqual([
      [`span:turn:dir:${TERN}:s1:s1-p`, 2],
      [`span:turn:dir:${TERN}:s3:s3-p`, 1],
    ])
    expect(lane.blocks[1].label).toMatch(/, 1 turn, /)
  })

  const T1 = `turn:dir:${TERN}:s1:s1-p`
  const T2 = `turn:dir:${WT4}:s2:s2-p`
  const piecesOf = (lane: { blocks: TLBlock[] }) =>
    lane.blocks.map((b) => [new Date(b.start).toISOString().slice(11, 16), new Date(b.end).toISOString().slice(11, 16), b.key?.project_id])

  it('without attention, gives overlapping time to the latest-started turn, in flush pieces named after their neighbours', () => {
    const lane = laneOf([turn(at('15:00'), at('16:00'), 's1', P1)], [turn(at('15:20'), at('15:40'), 's2', P2)])
    expect(lane.blocks.map((b) => [b.id, b.key?.project_id, b.joined])).toEqual([
      [`span:${T1}`, 'p1', { before: false, after: true }],
      [`span:${T2}:after:${T1}`, 'p2', { before: true, after: true }],
      [`span:${T1}:after:${T2}`, 'p1', { before: true, after: false }],
    ])
    expect(piecesOf(lane)).toEqual([
      ['15:00', '15:20', 'p1'],
      ['15:20', '15:40', 'p2'],
      ['15:40', '16:00', 'p1'],
    ])
    // The middle piece lists the long turn too; its own turn is the short one.
    expect(lane.blocks[1].turns!.map((b) => b.id)).toEqual([T1, T2])
    expect(lane.blocks[1].owners!.map((b) => b.id)).toEqual([T2])
    // A turn through several pieces is evidence once.
    expect(withTurns(lane.blocks).map((b) => b.id)).toEqual([T1, T2])
  })

  it('drops the ids a change of mapping in the middle of a run affects, instead of moving them', () => {
    const ids = (k2: ProjectKey) => laneOf([turn(at('15:00'), at('16:00'), 's1', P1)], [turn(at('15:20'), at('15:40'), 's2', k2)]).blocks.map((b) => b.id)
    const split = ids(P2)
    const one = ids(P1)
    expect(one).toEqual([`span:${T1}`])
    expect(split.filter((id) => one.includes(id))).toEqual([`span:${T1}`])
  })

  it('takes the mapping of the time from the engine’s attention, bridges included', () => {
    // S1 (X) runs 15:00–16:00; S2 (Y) prompts at 15:10 and 15:40, bridged, so the engine gives
    // it 15:10–15:50, the bridge 15:20–15:40 included, where only S1's turn runs.
    const day = withLanes(
      [
        {
          key: 'r-tern',
          label: 'tern-pilot',
          repo_root: TERN,
          blocks: [turn(at('15:00'), at('16:00'), 's1', P1), att(at('15:00'), at('15:10'), 's1', P1), att(at('15:50'), at('16:00'), 's1', P1)],
        },
        dirLane(WT4, [turn(at('15:10'), at('15:20'), 's2', P2), turn(at('15:40'), at('15:50'), 's2', P2), att(at('15:10'), at('15:50'), 's2', P2)]),
      ],
      [],
    )
    const [lane] = projectLanes(day)
    expect(piecesOf(lane)).toEqual([
      ['15:00', '15:10', 'p1'],
      ['15:10', '15:50', 'p2'],
      ['15:50', '16:00', 'p1'],
    ])
    const middle = lane.blocks[1]
    expect(middle.label).toMatch(/, 3 turns, 40 min active, maps to p2/)
    expect(middle.owners!.map((b) => b.sourceKey)).toEqual([`dir:${WT4}`, `dir:${WT4}`])
    // "Remember this" on it uses its own (worktree) turns, not the longer turn of the other mapping.
    expect(ruleFrom([middle], 'prj')?.match).toEqual({ kind: 'dir', value: TERN })
    expect(ruleFrom([lane.blocks[0]], 'prj')?.match).toEqual({ kind: 'repo', value: 'r-tern' })
  })

  it('cuts a piece where the engine’s attention changes hands inside the turns', () => {
    // Both turns run to 16:00, so 15:30 is no turn edge: only the attention says S1 won it back.
    const lane = laneOf(
      [turn(at('15:00'), at('16:00'), 's1', P1), att(at('15:00'), at('15:10'), 's1', P1), att(at('15:30'), at('16:00'), 's1', P1)],
      [turn(at('15:10'), at('16:00'), 's2', P2), att(at('15:10'), at('15:30'), 's2', P2)],
    )
    expect(piecesOf(lane)).toEqual([
      ['15:00', '15:10', 'p1'],
      ['15:10', '15:30', 'p2'],
      ['15:30', '16:00', 'p1'],
    ])
  })

  it('under split_even, makes shared time a piece with no default project', () => {
    const lane = laneOf(
      [
        turn(at('15:00'), at('16:00'), 's1', P1),
        att(at('15:00'), at('15:20'), 's1', P1),
        att(at('15:20'), at('15:40'), 's1', P1, 0.5),
        att(at('15:40'), at('16:00'), 's1', P1),
      ],
      [turn(at('15:20'), at('15:40'), 's2', P2), att(at('15:20'), at('15:40'), 's2', P2, 0.5)],
    )
    expect(piecesOf(lane)).toEqual([
      ['15:00', '15:20', 'p1'],
      ['15:20', '15:40', undefined],
      ['15:40', '16:00', 'p1'],
    ])
    expect(lane.blocks[1].label).toMatch(/, split between p1 and p2/)
    expect(lane.blocks[1].hover).toMatch(/\nSplit between p1 and p2$/)
    // The shared span keeps the keys it is split between; the others carry their one key.
    expect(lane.blocks.map((b) => b.maps?.map((k) => k.project_id))).toEqual([['p1'], ['p1', 'p2'], ['p1']])
    expect(lane.blocks.map((b) => b.id)).toEqual([`span:${T1}`, `span:${T2}:after:${T1}`, `span:${T1}:after:${T2}`])
  })

  it('colours a shared span once when Acme API overlaps another Acme project', () => {
    const from = at('15:00')
    const to = at('15:30')
    const api = { project_id: 'prj-acme-api', billable: true }
    const web = { project_id: 'prj-acme-web', billable: true }
    const lane = laneOf(
      [turn(from, to, 's1', api), att(from, to, 's1', api, 0.5)],
      [{ ...turn(from, to, 's2', web), agent: 'codex' }, att(from, to, 's2', web, 0.5)],
    )
    expect(lane.blocks).toHaveLength(1)
    expect(lane.blocks[0].clients?.map((client) => client.name)).toEqual(['Acme Corp'])
    expect(lane.agentRows?.map((row) => row.intervals[0].clients[0].name)).toEqual(['Acme Corp', 'Acme Corp'])
  })

  it('gives each client its own row when Acme API overlaps prj-internal in one folder', () => {
    const from = at('15:00')
    const to = at('15:30')
    const api = { project_id: 'prj-acme-api', billable: true }
    const internal = { project_id: 'prj-internal', billable: true }
    const lanes = projectLanes(withLanes([dirLane(TERN, [
      turn(from, to, 's1', api), att(from, to, 's1', api, 0.5),
      { ...turn(from, to, 's2', internal), agent: 'codex' }, att(from, to, 's2', internal, 0.5),
    ])], []))
    expect(lanes.map((l) => [l.label, [...new Set(l.blocks.flatMap((b) => b.clients!.map((c) => c.name)))]])).toEqual([
      [expect.stringMatching(/ · Acme Corp$/), ['Acme Corp']],
      [expect.stringMatching(/ · Internal$/), ['Internal']],
    ])
    expect(lanes.map((l) => l.id)).toEqual([`project:${TERN}`, expect.stringMatching(new RegExp(`^project:${TERN}#`))])
    for (const l of lanes) expect(l.underlays.every((u) => u.clients.length === 1)).toBe(true)
  })

  it('keeps block ids unique when one prompt is cut into two clients’ rows', () => {
    const api = { project_id: 'prj-acme-api', billable: true }
    const internal = { project_id: 'prj-internal', billable: true }
    const lanes = projectLanes(withLanes([dirLane(TERN, [
      { ...turn(at('15:00'), at('15:10'), 's9', api), prompt_id: 'p1' },
      { ...turn(at('15:10'), at('15:20'), 's9', internal), prompt_id: 'p1' },
    ])], []))
    expect(lanes).toHaveLength(2)
    const ids = lanes.flatMap((l) => l.blocks.flatMap((b) => [b.id, ...(b.turns ?? []).map((x) => x.id)]))
    expect(new Set(ids).size).toBe(ids.length)
  })

  it('leaves out of a client’s row the time the engine gave another client in the folder', () => {
    const api = { project_id: 'prj-acme-api', billable: true }
    const internal = { project_id: 'prj-internal', billable: true }
    const lanes = projectLanes(withLanes([dirLane(TERN, [
      turn(at('15:00'), at('16:00'), 's1', api), att(at('15:00'), at('15:20'), 's1', api), att(at('15:40'), at('16:00'), 's1', api),
      turn(at('15:20'), at('15:40'), 's2', internal), att(at('15:20'), at('15:40'), 's2', internal),
    ])], []))
    const ranges = (l: (typeof lanes)[number]) => l.blocks.map((b) => [new Date(b.start).toISOString().slice(11, 16), new Date(b.end).toISOString().slice(11, 16)])
    expect(lanes.map((l) => l.label)).toEqual([expect.stringMatching(/ · Acme Corp$/), expect.stringMatching(/ · Internal$/)])
    expect(ranges(lanes[0])).toEqual([['15:00', '15:20'], ['15:40', '16:00']])
    expect(ranges(lanes[1])).toEqual([['15:20', '15:40']])
    // Neighbours in another row are not joined to.
    expect(lanes.flatMap((l) => l.blocks.map((b) => b.joined))).toEqual(Array(3).fill({ before: false, after: false }))
  })

  it('keeps a turn’s conflict on the row whose client the engine gave its time, and counts only shown time', () => {
    const api = { project_id: 'prj-acme-api', billable: true }
    const internal = { project_id: 'prj-internal', billable: true }
    const day = withLanes([dirLane(TERN, [
      turn(at('15:00'), at('16:00'), 's1', api), att(at('15:00'), at('15:10'), 's1', api),
      turn(at('15:10'), at('16:00'), 's2', internal), att(at('15:10'), at('16:00'), 's2', internal),
      { ...turn(at('15:00'), at('15:50'), 's3', api), agent: 'codex' },
    ])], [])
    const lanes = projectLanes({ ...day, conflicts: [conflict('k1', 's3', '15:20', '15:30')] })
    // Rows go by active time: Internal's 50 minutes before Acme's 10.
    expect(lanes.map((l) => [l.label, l.blocks.flatMap((b) => b.conflictIds)])).toEqual([
      [expect.stringMatching(/ · Internal$/), ['k1']],
      [expect.stringMatching(/ · Acme Corp$/), []],
    ])
    expect(lanes.map((l) => l.info?.activeMinutes)).toEqual([50, 10])
  })

  it('keeps a conflict of a turn under another client’s bridged attention on that client’s span', () => {
    const api = { project_id: 'prj-acme-api', billable: true }
    const internal = { project_id: 'prj-internal', billable: true }
    const day = withLanes([dirLane(TERN, [
      turn(at('15:00'), at('15:05'), 's1', api), turn(at('15:50'), at('16:00'), 's1', api), att(at('15:00'), at('16:00'), 's1', api),
      turn(at('15:10'), at('15:40'), 's2', internal),
    ])], [])
    const lanes = projectLanes({ ...day, conflicts: [conflict('k1', 's2', '15:20', '15:30')] })
    expect(lanes.map((l) => [l.label, l.blocks.flatMap((b) => b.conflictIds)])).toEqual([['tern-pilot', ['k1']]])
  })

  it('gives time no attention covers to one row only', () => {
    const api = { project_id: 'prj-acme-api', billable: true }
    const internal = { project_id: 'prj-internal', billable: true }
    const day = withLanes([dirLane(TERN, [turn(at('15:00'), at('16:00'), 's1', api), turn(at('15:30'), at('16:00'), 's2', internal)])], [])
    const lanes = projectLanes({ ...day, conflicts: [conflict('k2', 's2', '15:40', '15:50')] })
    expect(lanes.map((l) => [l.blocks.flatMap((b) => b.conflictIds), l.info?.activeMinutes])).toEqual([[[], 30], [['k2'], 30]])
  })

  it('shows time two clients share (split_even) in both rows, each in its own colour', () => {
    const from = at('15:00')
    const to = at('16:00')
    const api = { project_id: 'prj-acme-api', billable: true }
    const internal = { project_id: 'prj-internal', billable: true }
    const lanes = projectLanes(withLanes([dirLane(TERN, [
      turn(from, to, 's1', api), att(from, to, 's1', api, 0.5),
      turn(from, to, 's2', internal), att(from, to, 's2', internal, 0.5),
    ])], []))
    expect(lanes.map((l) => [l.blocks.length, l.blocks[0].clients?.map((c) => c.name), l.blocks[0].key])).toEqual([
      [1, ['Acme Corp'], undefined],
      [1, ['Internal'], undefined],
    ])
    expect(lanes[0].blocks[0].label).toMatch(/split between/)
  })

  it('splits where a turn changes folder or mapping at a cwd change, with unique turn ids', () => {
    const cut = (start: string, end: string, key: ProjectKey, branch: string) => ({ ...turn(at(start), at(end), 's9', key, branch) })
    const lane = laneOf(
      [cut('15:00', '15:30', P1, 'main'), cut('16:00', '16:30', P1, 'main'), cut('16:30', '17:00', P1, 'fix')],
      [cut('15:30', '16:00', P2, 'main')],
    )
    expect(piecesOf(lane)).toEqual([
      ['15:00', '15:30', 'p1'],
      ['15:30', '16:00', 'p2'],
      ['16:00', '17:00', 'p1'],
    ])
    const ids = lane.blocks.flatMap((b) => b.turns!.map((x) => x.id))
    expect(new Set(ids).size).toBe(ids.length)
    expect(lane.blocks[2].turns!.map((b) => b.id)).toEqual([`turn:dir:${TERN}:s9:s9-p@${at('16:00')}`, `turn:dir:${TERN}:s9:s9-p@${at('16:30')}`])
  })

  it('keeps a turn that owns no time, as evidence of the piece it lies in', () => {
    // Same start: the lower session id wins, as in the engine, and s2 never owns any time.
    const lane = laneOf([turn(at('15:00'), at('15:30'), 's1', P1)], [turn(at('15:00'), at('15:10'), 's2', P2)])
    expect(piecesOf(lane)).toEqual([['15:00', '15:30', 'p1']])
    expect(lane.blocks[0].turns!.map((b) => b.id)).toEqual([T1, T2])
    expect(lane.blocks[0].owners!.map((b) => b.id)).toEqual([T1])
  })

  it('flags a piece with the conflicts of every turn in it, whatever its mapping', () => {
    const lane = laneOf([turn(at('15:00'), at('16:00'), 's1', P1)], [turn(at('14:30'), at('15:45'), 's2', P2)], [conflict('c9', 's2', '15:15', '15:30')])
    expect(piecesOf(lane)).toEqual([
      ['14:30', '15:00', 'p2'],
      ['15:00', '16:00', 'p1'],
    ])
    expect(lane.blocks.map((b) => b.conflictIds)).toEqual([[], ['c9']])
  })

  it('flags only the piece a long turn’s conflict reaches', () => {
    const lane = laneOf([turn(at('15:00'), at('18:00'), 's1', P1)], [turn(at('16:00'), at('16:30'), 's2', P2)], [conflict('cA', 's1', '17:00', '17:10')])
    expect(lane.blocks.map((b) => b.conflictIds)).toEqual([[], [], ['cA']])
  })

  it('flags a span with the union of its turns’ conflicts that reach it', () => {
    const lane = laneOf(
      [turn(at('15:00'), at('15:30'), 's1'), turn(at('17:00'), at('17:30'), 's3')],
      [turn(at('15:10'), at('15:50'), 's2')],
      [conflict('c1', 's1', '15:05', '15:10'), conflict('c2', 's2', '15:40', '15:45'), conflict('c3', 's3', '17:10', '17:20')],
    )
    expect(lane.blocks.map((b) => b.conflictIds)).toEqual([['c1', 'c2'], ['c3']])
    expect(lane.blocks[0].label).toMatch(/has 2 conflicts$/)
  })

  it('keeps a span’s id while its run grows, and every id unique', () => {
    const first = laneOf([turn(at('15:00'), at('15:30'), 's1')])
    const grown = laneOf([turn(at('15:00'), at('15:30'), 's1'), turn(at('15:25'), at('16:00'), 's2')], [turn(at('15:50'), at('16:30'), 's3')])
    expect(grown.blocks.map((b) => b.id)).toEqual(first.blocks.map((b) => b.id))
    const day = withLanes([dirLane(TERN, [turn(at('15:00'), at('15:30'), 's1')]), dirLane('/w/other', [turn(at('15:00'), at('15:30'), 's1')])], [])
    const ids = buildLanes(day, day.entries, catalog, new Set()).flatMap((l) => l.blocks.map((b) => b.id))
    expect(new Set(ids).size).toBe(ids.length)
  })

  it('draws attention the spans do not cover as one band per stretch, however many worktrees it came from', () => {
    const lane = laneOf(
      [turn(at('15:00'), at('15:30'), 's1'), attention(at('15:00'), at('15:40'))],
      [attention(at('15:30'), at('15:50')), attention(at('16:30'), at('16:40'))],
    )
    expect(lane.underlays.map((u) => [u.start, u.end])).toEqual([
      [parseInstant(at('15:30')), parseInstant(at('15:50'))],
      [parseInstant(at('16:30')), parseInstant(at('16:40'))],
    ])
  })

  it('gives "Remember this" the longest turn inside a span', () => {
    const repoAndWorktree = (main: number, wt: number) => {
      const day = withLanes(
        [
          { key: 'r-tern', label: 'tern-pilot', repo_root: TERN, blocks: [turn(at('15:00'), at(`15:${String(main).padStart(2, '0')}`), 's1')] },
          dirLane(WT4, [turn(at('15:00'), at(`15:${String(wt).padStart(2, '0')}`), 's2')]),
        ],
        [],
      )
      const [lane] = projectLanes(day)
      expect(lane.blocks).toHaveLength(1)
      return ruleFrom(lane.blocks, 'prj')?.match
    }
    expect(repoAndWorktree(50, 10)).toEqual({ kind: 'repo', value: 'r-tern' })
    expect(repoAndWorktree(10, 50)).toEqual({ kind: 'dir', value: TERN })
  })
})

describe('joining a lane’s spans across pauses', () => {
  const P1: ProjectKey = { project_id: 'p1', billable: true }
  const P2: ProjectKey = { project_id: 'p2', billable: true }
  const P1nb: ProjectKey = { project_id: 'p1', billable: false }
  const at = (hm: string) => `2026-11-02T${hm}:00Z`
  const att = (start: string, end: string, session: string, key: ProjectKey): ActivityBlock => ({ ...turn(start, end, session, key), kind: 'attention', prompt_id: undefined })
  const laneOf = (blocks: ActivityBlock[], commits: CommitMarker[] = [], settings: Partial<DayModel['settings']> = {}) => {
    const day = withLanes([{ key: 'r-tern', label: 'tern-pilot', repo_root: TERN, blocks }], commits)
    return projectLanes({ ...day, settings: { ...day.settings, ...settings } })[0]
  }
  const rangesOf = (lane: { blocks: TLBlock[] }) =>
    lane.blocks.map((b) => [new Date(b.start).toISOString().slice(11, 16), new Date(b.end).toISOString().slice(11, 16), b.key?.project_id, b.turns!.length])
  const T = (s: string) => `turn:r-tern:${s}:${s}-p`

  it('joins a pause up to the engine’s idle_threshold (10 minutes by default) and not a longer one', () => {
    expect(base.settings.idle_threshold).toBe('10m')
    const pause = (start: string) => rangesOf(laneOf([turn(at('15:00'), at('15:30'), 's1', P1), turn(start, at('16:00'), 's2', P1)]))
    expect(pause(at('15:39'))).toEqual([['15:00', '16:00', 'p1', 2]])
    expect(pause(at('15:40'))).toEqual([['15:00', '16:00', 'p1', 2]])
    expect(pause('2026-11-02T15:40:00.018Z')).toEqual([
      ['15:00', '15:30', 'p1', 1],
      ['15:40', '16:00', 'p1', 1],
    ])
  })

  it('takes the threshold from idle_threshold, never from the snap grid', () => {
    const blocks = [turn(at('15:00'), at('15:10'), 's1', P1), turn(at('15:30'), at('15:40'), 's2', P1)]
    expect(laneOf(blocks).blocks).toHaveLength(2)
    expect(laneOf(blocks, [], { idle_threshold: '30m' }).blocks).toHaveLength(1)
    expect(laneOf(blocks, [], { idle_threshold: '5m' }).blocks).toHaveLength(2)
    expect(laneOf(blocks, [], { grid_minutes: 60 }).blocks).toHaveLength(2)
    expect(laneOf([turn(at('15:00'), at('15:10'), 's1', P1), turn(at('15:15'), at('15:20'), 's2', P1)], [], { grid_minutes: 5 }).blocks).toHaveLength(1)
  })

  it('does not join a short pause another mapping’s attention reaches into, and shows that attention as a band', () => {
    // s1 and s3 map to p1 with a 10-minute pause, but p2's session s2 held the attention then.
    const lane = laneOf([turn(at('15:00'), at('15:10'), 's1', P1), turn(at('15:20'), at('15:30'), 's3', P1), att(at('15:10'), at('15:20'), 's2', P2)])
    expect(rangesOf(lane)).toEqual([
      ['15:00', '15:10', 'p1', 1],
      ['15:20', '15:30', 'p1', 1],
    ])
    expect(lane.underlays.map((u) => [u.start, u.end])).toEqual([[parseInstant(at('15:10')), parseInstant(at('15:20'))]])
    // Partly is enough to refuse.
    expect(laneOf([turn(at('15:00'), at('15:10'), 's1', P1), turn(at('15:20'), at('15:30'), 's3', P1), att(at('15:12'), at('15:14'), 's2', P2)]).blocks).toHaveLength(2)
  })

  it('joins a long pause of time two projects shared only when the attention of both covers it', () => {
    // split_even: s1 (p1) and s2 (p2) share 15:00–15:10 and 15:40–15:50, a 30-minute pause between.
    const shared = (start: string, end: string) => [
      turn(at(start), at(end), 's1', P1),
      turn(at(start), at(end), 's2', P2),
      { ...att(at(start), at(end), 's1', P1), weight: 0.5 },
      { ...att(at(start), at(end), 's2', P2), weight: 0.5 },
    ]
    const both = [...shared('15:00', '15:10'), ...shared('15:40', '15:50')]
    const oneSide = laneOf([...both, att(at('15:10'), at('15:40'), 's1', P1)])
    expect(rangesOf(oneSide)).toEqual([
      ['15:00', '15:10', undefined, 2],
      ['15:40', '15:50', undefined, 2],
    ])
    const bothSides = laneOf([...both, { ...att(at('15:10'), at('15:40'), 's1', P1), weight: 0.5 }, { ...att(at('15:10'), at('15:40'), 's2', P2), weight: 0.5 }])
    expect(rangesOf(bothSides)).toEqual([['15:00', '15:50', undefined, 4]])
  })

  it('joins a pause of any length that the engine’s attention of the same mapping covers, with no band left over', () => {
    const lane = laneOf([turn(at('15:00'), at('15:10'), 's1', P1), turn(at('15:50'), at('16:00'), 's1', P1), att(at('15:00'), at('16:00'), 's1', P1)])
    expect(rangesOf(lane)).toEqual([['15:00', '16:00', 'p1', 2]])
    expect(lane.blocks[0].active).toBe(60 * 60_000)
    expect(lane.underlays).toEqual([])
    // Without the attention the same 40-minute pause splits.
    expect(laneOf([turn(at('15:00'), at('15:10'), 's1', P1), turn(at('15:50'), at('16:00'), 's1', P1)]).blocks).toHaveLength(2)
  })

  it('does not join across attention another mapping won, and shows that attention as a band', () => {
    const lane = laneOf([turn(at('15:00'), at('15:10'), 's1', P1), turn(at('15:50'), at('16:00'), 's1', P1), att(at('15:10'), at('15:50'), 's2', P2)])
    expect(rangesOf(lane)).toEqual([
      ['15:00', '15:10', 'p1', 1],
      ['15:50', '16:00', 'p1', 1],
    ])
    expect(lane.underlays.map((u) => [u.start, u.end])).toEqual([[parseInstant(at('15:10')), parseInstant(at('15:50'))]])
  })

  it('never joins across a change of project, task or billable', () => {
    for (const other of [P2, { ...P1, task_id: 't9' }, P1nb]) {
      const lane = laneOf([turn(at('15:00'), at('15:10'), 's1', P1), turn(at('15:15'), at('15:20'), 's2', other), turn(at('15:25'), at('15:30'), 's3', P1)])
      expect(lane.blocks.map((b) => b.key), JSON.stringify(other)).toEqual([P1, other, P1])
      expect(lane.blocks.map((b) => b.joined)).toEqual([
        { before: false, after: false },
        { before: false, after: false },
        { before: false, after: false },
      ])
    }
  })

  it('merges same-mapping pieces after a split into one span, named after its first piece', () => {
    // p1 hands over to p2 flush at 15:10; p2's two turns then join across a 5-minute pause.
    const lane = laneOf([turn(at('15:00'), at('15:10'), 's1', P1), turn(at('15:10'), at('15:20'), 's2', P2), turn(at('15:25'), at('15:30'), 's3', P2)])
    expect(rangesOf(lane)).toEqual([
      ['15:00', '15:10', 'p1', 1],
      ['15:10', '15:30', 'p2', 2],
    ])
    expect(lane.blocks.map((b) => [b.id, b.joined])).toEqual([
      [`span:${T('s1')}`, { before: false, after: true }],
      [`span:${T('s2')}:after:${T('s1')}`, { before: true, after: false }],
    ])
    expect(lane.blocks[1].owners!.map((b) => b.id)).toEqual([T('s2'), T('s3')])
    expect(lane.blocks[1].active).toBe(15 * 60_000)
  })

  it('keeps its first piece’s id as later turns join it', () => {
    const one = laneOf([turn(at('15:00'), at('15:30'), 's1', P1)])
    const more = laneOf([turn(at('15:00'), at('15:30'), 's1', P1), turn(at('15:40'), at('15:50'), 's2', P1), turn(at('16:00'), at('16:05'), 's3', P1)])
    expect(more.blocks.map((b) => b.id)).toEqual(one.blocks.map((b) => b.id))
  })

  it('counts active minutes as its turns’ time, not the pauses, in the hover, label and field', () => {
    const lane = laneOf([turn(at('15:00'), at('15:10'), 's1', P1), turn(at('15:20'), at('15:30'), 's2', P1), turn(at('15:40'), at('15:52'), 's3', P1)])
    const [span] = lane.blocks
    expect([span.start, span.end]).toEqual([parseInstant(at('15:00')), parseInstant(at('15:52'))])
    expect(span.active).toBe(32 * 60_000)
    expect(span.hover.split('\n')[1]).toBe('9:00–9:52 am · 3 turns · 32 min active')
    expect(span.label).toMatch(/, 9:00–9:52 am, 3 turns, 32 min active, maps to p1$/)
  })

  it('counts the attention the engine gave the mapping inside a span, overlaps once', () => {
    // Turns 15:00–15:10 and 15:20–15:30 (a short pause, joined); attention runs on to 15:15.
    const lane = laneOf([turn(at('15:00'), at('15:10'), 's1', P1), turn(at('15:20'), at('15:30'), 's1', P1), att(at('15:00'), at('15:15'), 's1', P1)])
    const [span] = lane.blocks
    expect(span.active).toBe(25 * 60_000)
    expect(span.activeIntervals).toEqual([
      { start: parseInstant(at('15:00')), end: parseInstant(at('15:15')) },
      { start: parseInstant(at('15:20')), end: parseInstant(at('15:30')) },
    ])
  })

  it('takes the union of its pieces’ conflicts, and Remember this the longest turn of any piece', () => {
    const conflict = (id: string, session: string, start: string, end: string): Conflict => ({
      id,
      kind: 'multitasking',
      start: at(start),
      end: at(end),
      session_ids: [session],
      entry_ids: [],
      proposal_ids: [],
      occurrence_keys: [],
      candidates: [],
    })
    const day = {
      ...withLanes(
        [
          { key: 'r-tern', label: 'tern-pilot', repo_root: TERN, blocks: [turn(at('15:00'), at('15:05'), 's1', P1)] },
          dirLane(WT4, [turn(at('15:15'), at('15:45'), 's2', P1)]),
        ],
        [],
      ),
      conflicts: [conflict('c1', 's1', '15:02', '15:04'), conflict('c2', 's2', '15:40', '15:42')],
    }
    const [lane] = projectLanes(day)
    expect(lane.blocks).toHaveLength(1)
    expect(lane.blocks[0].conflictIds).toEqual(['c1', 'c2'])
    expect(ruleFrom(lane.blocks, 'prj')?.match).toEqual({ kind: 'dir', value: TERN })
  })

  it('says how many commits fall in it, and lists them', () => {
    const lane = laneOf(
      [turn(at('15:00'), at('15:10'), 's1', P1), turn(at('15:20'), at('15:30'), 's2', P1), turn(at('17:00'), at('17:10'), 's3', P1)],
      [commit('aaaaaaa1', 'r-tern', at('15:05')), commit('bbbbbbb2', 'r-tern', at('15:15')), commit('ccccccc3', 'r-tern', at('17:10')), commit('ddddddd4', 'r-tern', at('18:00'))],
    )
    const [first, second] = lane.blocks
    expect(first.hover.split('\n')[1]).toBe('9:00–9:30 am · 2 turns · 20 min active · 2 commits')
    expect(first.label).toMatch(/, 20 min active, 2 commits, maps to p1$/)
    expect(first.commits!.map((c) => c.hover)).toEqual(['aaaaaaa subject aaaaaaa1', 'bbbbbbb subject bbbbbbb2'])
    expect(second.hover).toMatch(/ · 1 commit\n/)
    // A commit outside every span is in none.
    expect(lane.blocks.flatMap((b) => b.commits!.map((c) => c.id.slice(-8)))).toEqual(['aaaaaaa1', 'bbbbbbb2', 'ccccccc3'])
    const none = laneOf([turn(at('15:00'), at('15:10'), 's1', P1)])
    expect(none.blocks[0].hover).not.toMatch(/commit/)
    expect(none.blocks[0].commits).toEqual([])
  })

  it('counts a commit at the instant two flush spans meet once, in the earlier span', () => {
    const lane = laneOf([turn(at('15:00'), at('15:10'), 's1', P1), turn(at('15:10'), at('15:20'), 's2', P2)], [commit('aaaaaaa1', 'r-tern', at('15:10'))])
    expect(lane.blocks.map((b) => [b.key?.project_id, b.joined, b.commits!.map((c) => c.id.slice(-8))])).toEqual([
      ['p1', { before: false, after: true }, ['aaaaaaa1']],
      ['p2', { before: true, after: false }, []],
    ])
    expect(lane.blocks[1].hover).not.toMatch(/commit/)
  })
})

describe('evidence for an entry', () => {
  const at = (hm: string) => `2026-11-02T${hm}:00Z`
  const day = withLanes(
    [{ key: 'r-api', label: 'acme-api', repo_root: '/src/acme-api', blocks: [turn(at('15:00'), at('15:30'), 's1')] }],
    // Out of time order, and the worktree's copy of ccccccc3 first: the copy outside it must still win.
    [commit('ddddddd4', 'r-web', at('16:40')), commit('ccccccc3', 'r-web-wt', at('16:10')), commit('ccccccc3', 'r-web', at('16:10')), commit('aaaaaaa1', 'r-api', at('15:10'))],
  )
  const repos: RepoRef[] = [
    { id: 'r-web', name: 'acme-web', root: '/src/acme-web' },
    { id: 'r-web-wt', name: 'w1', root: '/src/acme-web/.claude/worktrees/w1' },
  ]
  const cat = { ...catalog, repos }
  const lanes = buildLanes(day, day.entries, cat, new Set())

  it('lists the day’s commits in its range once per sha, in time order, also from a repo with no Claude activity', () => {
    const ev = evidenceFor({ start: parseInstant(at('15:00')), end: parseInstant(at('17:00')) }, lanes, day, cat)
    const commits = ev.filter((b) => b.kind === 'commit')
    expect(commits.map((b) => [b.id, b.sourceKey])).toEqual([
      ['commit:aaaaaaa1', 'r-api'],
      ['commit:ccccccc3', 'r-web'],
      ['commit:ddddddd4', 'r-web'],
    ])
    expect(commits[1].label).toMatch(/^Commit ccccccc in acme-web: subject ccccccc3, /)
    expect(ev.some((b) => b.kind === 'turn')).toBe(true)
  })

  it('names an unknown repo’s commit without a repo', () => {
    const ev = evidenceFor({ start: parseInstant(at('16:00')), end: parseInstant(at('16:30')) }, lanes, day, catalog)
    expect(ev.map((b) => b.label)).toEqual([expect.stringMatching(/^Commit ccccccc: subject ccccccc3, /)])
  })
})

describe('buildLanes agents (Claude and Codex)', () => {
  const codex = (start: string, end: string, session: string): ActivityBlock => ({ ...turn(start, end, session), agent: 'codex' })
  const at = (hm: string) => `2026-11-02T${hm}:00Z`
  const interval = (start: string, end: string) => ({ start: parseInstant(at(start)), end: parseInstant(at(end)) })

  it('builds Claude and Codex rows from turns in the same repo', () => {
    const day = scenarios['sample:claude-codex-mixed-lane'].day
    const lane = projectLanes(day).find((l) => l.label === 'acme-web')!
    expect(lane.agentRows).toMatchObject([
      { agent: 'claude', intervals: [{ start: parseInstant('2026-11-03T15:20:00Z'), end: parseInstant('2026-11-03T15:34:00Z') }] },
      { agent: 'codex', intervals: [{ start: parseInstant('2026-11-03T15:13:00.3Z'), end: parseInstant('2026-11-03T16:05:00Z') }] },
    ])
  })

  it('only adds agent rows to mixed lanes, ignoring attention from another agent', () => {
    const [mixed, claudeOnly, codexOnly] = projectLanes(withLanes([
      dirLane(TERN, [codex(at('15:00'), at('15:25'), 'c1'), turn(at('15:10'), at('15:30'), 's1')]),
      dirLane('/src/claude-only', [turn(at('15:00'), at('15:30'), 's2')]),
      dirLane('/src/codex-only', [codex(at('15:00'), at('15:30'), 'c2'), attention(at('15:30'), at('15:40'))]),
    ], []))
    expect(mixed.agentRows).toHaveLength(2)
    expect(claudeOnly.agentRows).toBeUndefined()
    expect(codexOnly.agentRows).toBeUndefined()
  })

  it.each([
    ['3m', [interval('15:00', '15:24'), interval('15:28', '15:40')]],
    ['4m', [interval('15:00', '15:40')]],
    ['5m', [interval('15:00', '15:40')]],
  ] as const)('applies idle_threshold %s to an agent’s four-minute pause within one span', (idle, intervals) => {
    const day = withLanes([
      dirLane(TERN, [
        turn(at('15:00'), at('15:20'), 's1'),
        turn(at('15:28'), at('15:40'), 's2'),
        attention(at('15:24'), at('15:28')),
        codex(at('15:05'), at('15:33'), 'c1'),
      ]),
      dirLane(WT4, [turn(at('15:10'), at('15:24'), 's3')]),
    ], [])
    const [lane] = projectLanes({ ...day, settings: { ...day.settings, idle_threshold: idle } })
    expect(lane.blocks).toHaveLength(1)
    expect(lane.agentRows).toMatchObject([
      { agent: 'claude', intervals },
      { agent: 'codex', intervals: [interval('15:05', '15:33')] },
    ])
  })

  it('keeps a short pause open when another mapping’s attention splits the main row', () => {
    const [lane] = projectLanes(withLanes([dirLane(TERN, [
      turn(at('15:00'), at('15:10'), 's1'),
      codex(at('15:02'), at('15:08'), 'c1'),
      { ...attention(at('15:11'), at('15:12')), key: { project_id: 'other', billable: true } },
      turn(at('15:13'), at('15:20'), 's2'),
    ])], []))
    expect(lane.blocks).toHaveLength(2)
    expect(lane.agentRows).toMatchObject([
      { agent: 'claude', intervals: [interval('15:00', '15:10'), interval('15:13', '15:20')] },
      { agent: 'codex', intervals: [interval('15:02', '15:08')] },
    ])
  })

  it('joins by client colour when a second agent owns the whole span', () => {
    const key = (project_id: string) => ({ project_id, billable: true })
    const owner = { ...codex(at('15:00'), at('15:30'), 'c1'), key: key('prj-acme-api') }
    const lanes = projectLanes(withLanes([dirLane(TERN, [
      owner, { ...owner, kind: 'attention' },
      turn(at('15:01'), at('15:05'), 's1', key('prj-acme-web')),
      turn(at('15:07'), at('15:12'), 's2', key('prj-acme-api')),
      turn(at('15:14'), at('15:20'), 's3', key('prj-internal')),
    ])], []))
    // The Internal turn falls in time the engine gave Acme (Codex's attention), so the folder is
    // one Acme row and its agent bands are Acme's colour throughout.
    expect(lanes.map((l) => l.label)).toEqual(['tern-pilot'])
    const [lane] = lanes
    expect(lane.blocks).toHaveLength(1)
    expect(lane.agentRows?.[0]).toMatchObject({ agent: 'claude', intervals: [
      { ...interval('15:01', '15:20'), clients: [{ name: 'Acme Corp' }] },
    ] })
  })

  it('names a Codex-only lane and its turns after Codex; its spans name no agent', () => {
    const [lane] = projectLanes(withLanes([dirLane(TERN, [codex('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 'c1')])], []))
    expect([lane.a11yLabel, lane.agents]).toEqual(['Codex activity in tern-pilot', ['codex']])
    const span = lane.blocks[0]
    expect(span.agents).toEqual(['codex'])
    expect(span.roleDescription).toBe('activity')
    expect(span.label).toMatch(/^Activity in tern-pilot, /)
    expect(span.turns!.map((b) => [b.roleDescription, b.agents])).toEqual([['Codex turn', ['codex']]])
    expect(span.turns![0].label).toMatch(/^Codex turn in tern-pilot, /)
  })

  it('gives a lane and a span both agents when Claude and Codex worked in one project at once', () => {
    const [lane] = projectLanes(
      withLanes(
        [dirLane(TERN, [codex('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 'c1')]), dirLane(WT4, [turn('2026-11-02T15:10:00Z', '2026-11-02T15:40:00Z', 's1')])],
        [],
      ),
    )
    expect([lane.a11yLabel, lane.agents]).toEqual(['Claude and Codex activity in tern-pilot', ['claude', 'codex']])
    expect(lane.blocks).toHaveLength(1)
    const span = lane.blocks[0]
    expect([span.agents, span.roleDescription]).toEqual([['claude', 'codex'], 'activity'])
    expect(span.turns!.map((b) => b.roleDescription).sort()).toEqual(['Claude turn', 'Codex turn'])
  })

  it('badges a span by the agents that own its time, not every turn overlapping it', () => {
    const P1: ProjectKey = { project_id: 'p1', billable: true }
    const P2: ProjectKey = { project_id: 'p2', billable: true }
    const att = (start: string, end: string, session: string, key: ProjectKey, agent: 'claude' | 'codex'): ActivityBlock => ({
      ...turn(start, end, session, key),
      kind: 'attention',
      prompt_id: undefined,
      agent,
    })
    const [lane] = projectLanes(
      withLanes(
        [
          dirLane(TERN, [turn(at('15:00'), at('16:00'), 's1', P1), att(at('15:00'), at('15:10'), 's1', P1, 'claude'), att(at('15:50'), at('16:00'), 's1', P1, 'claude')]),
          dirLane(WT4, [{ ...turn(at('15:10'), at('15:50'), 'c1', P2), agent: 'codex' }, att(at('15:10'), at('15:50'), 'c1', P2, 'codex')]),
        ],
        [],
      ),
    )
    expect(lane.agents).toEqual(['claude', 'codex'])
    expect(lane.blocks.map((b) => [b.agents, b.roleDescription])).toEqual([
      [['claude'], 'activity'],
      [['codex'], 'activity'],
      [['claude'], 'activity'],
    ])
    expect(lane.agentRows).toMatchObject([
      { agent: 'claude', intervals: [interval('15:00', '15:10'), interval('15:10', '15:50'), interval('15:50', '16:00')] },
      { agent: 'codex', intervals: [interval('15:10', '15:50')] },
    ])
  })

  it('keeps Claude-only wording for a Claude-only lane', () => {
    const [lane] = projectLanes(withLanes([dirLane(TERN, [turn('2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z', 's1')])], []))
    expect([lane.a11yLabel, lane.agents, lane.blocks[0].roleDescription, lane.blocks[0].agents]).toEqual([
      'Claude activity in tern-pilot',
      ['claude'],
      'activity',
      ['claude'],
    ])
  })

  it('names a suggestion’s turn evidence after the agent of its session', () => {
    const codexDay = scenarios['codex-alone'].day
    const items = codexDay.proposals.flatMap((p) => proposalEvidence(p, codexDay)).filter((i) => !i.text.startsWith('Commit'))
    expect(items.length).toBeGreaterThan(0)
    expect(items.every((i) => i.text.startsWith('Codex turn: '))).toBe(true)
    const claudeDay = scenarios['meeting-overlap'].day
    const claudeItems = claudeDay.proposals.flatMap((p) => proposalEvidence(p, claudeDay)).filter((i) => i.text.includes(' turn: '))
    expect(claudeItems.length).toBeGreaterThan(0)
    expect(claudeItems.every((i) => i.text.startsWith('Claude turn: '))).toBe(true)
  })
})
