// The project-lane helpers: a lane's name from its repo or folder, never its path, with Claude
// Code worktrees folded into their folder; where a commit goes; telling same-name lanes apart;
// and what a directory rule would reach.
import { describe, expect, it } from 'vitest'
import type { ActivityLane } from '@/api/types'
import { describeReach, dirReach, isBroad } from './dirReach'
import {
  baseName,
  commitPlace,
  disambiguate,
  laneGroupKey,
  laneProjectName,
  normPath,
  parentOf,
  projectNameOfPath,
  projectRoot,
  type RepoRef,
} from './projectLanes'

const TERN = '/Users/x/projects/work/tern-pilot'
const dirLane = (path: string): ActivityLane => ({ key: `dir:${path}`, label: path, blocks: [] })

describe('project names', () => {
  it('strips a Claude Code worktree suffix and anything below it', () => {
    expect(projectRoot(`${TERN}/.claude/worktrees/lmt-4`)).toBe(TERN)
    expect(projectRoot(`${TERN}/.claude/worktrees/lmt-4/src/app`)).toBe(TERN)
    const nested = `${TERN}/.claude/worktrees/lmt-4/.claude/worktrees/inner`
    expect(projectRoot(nested)).toBe(nested)
    expect(projectRoot(nested + '/src')).toBe(nested + '/src')
    expect(projectRoot(`${TERN}/`)).toBe(TERN)
    expect(projectRoot(`${TERN}/.claude/worktrees/~user`)).toBe(`${TERN}/.claude/worktrees/~user`)
    expect(projectRoot(`${TERN}/.claude`)).toBe(`${TERN}/.claude`)
    expect(projectNameOfPath(`${TERN}/.claude/worktrees/lmt-4`)).toBe('tern-pilot')
    expect(projectNameOfPath('C:\\work\\acme\\.claude\\worktrees\\a')).toBe('acme')
    expect(baseName('/')).toBe('/')
    expect([parentOf('/a/b'), parentOf('/a'), parentOf('/'), parentOf('C:/x')]).toEqual(['/a', '/', undefined, 'C:'])
  })

  it('normalises Windows paths, preserving recorded case for grouping and rule values', () => {
    expect(normPath('C:\\Users\\me\\proj\\')).toBe('C:/Users/me/proj')
    expect(normPath('c:/Users/me/proj')).toBe('c:/Users/me/proj')
    expect(projectRoot('C:\\Users\\me\\proj\\.claude\\worktrees\\w1')).not.toBe(projectRoot('c:/Users/me/proj'))
    expect(projectRoot('C:\\Users\\me\\proj\\.claude\\worktrees\\w1')).toBe('C:/Users/me/proj')
    expect(projectRoot(`${TERN}/.claude/worktrees/lmt-4/src`)).toBe(TERN)
  })

  it('names a dir lane by its folder, and its worktrees by the same project', () => {
    expect(laneProjectName(dirLane(TERN))).toBe('tern-pilot')
    expect(laneProjectName(dirLane(`${TERN}/.claude/worktrees/lmt-4`))).toBe('tern-pilot')
    expect(laneProjectName(dirLane(`${TERN}/packages/api`))).toBe('api')
  })

  it('names a repo lane by its engine label or the basename of its root', () => {
    expect(laneProjectName({ key: 'r1', label: 'acme-api', repo_root: '/src/acme-api' })).toBe('acme-api')
    expect(laneProjectName({ key: 'r1', label: 'lmt-4', repo_root: `${TERN}/.claude/worktrees/lmt-4` })).toBe('lmt-4')
    expect(laneProjectName({ key: 'r1', label: '', repo_root: '/src/acme-web/' })).toBe('acme-web')
  })

  it('groups a lane by its folder with worktrees folded in, or by its key without a folder', () => {
    expect(laneGroupKey(dirLane(`${TERN}/.claude/worktrees/lmt-4`))).toBe(TERN)
    const checkout = `${TERN}/.claude/worktrees/lmt-5`
    expect(laneGroupKey({ key: 'r1', repo_root: checkout })).toBe(checkout)
    expect(laneGroupKey(dirLane('/work/acme/api'))).not.toBe(laneGroupKey(dirLane('/work/globex/api')))
    expect(laneGroupKey({ key: 'r1' })).toBe('r1')
  })
})

describe('commitPlace', () => {
  const lanes: ActivityLane[] = [
    { key: 'r-api', label: 'acme-api', repo_root: '/src/acme-api', blocks: [] },
    dirLane(`${TERN}/.claude/worktrees/lmt-4`),
    dirLane('/src/outer/nested'),
  ]
  const repos: RepoRef[] = [
    { id: 'r-api', name: 'acme-api', root: '/src/acme-api' },
    { id: 'r-tern', name: 'tern-pilot', root: TERN },
    { id: 'r-tern-wt', name: 'lmt-9', root: `${TERN}/.claude/worktrees/lmt-9` },
    { id: 'r-web', name: 'acme-web', root: '/src/acme-web' },
    { id: 'r-outer', name: 'outer', root: '/src/outer' },
  ]
  it('uses the lane keyed by the repo id', () => {
    expect(commitPlace({ repo_id: 'r-api' }, lanes, [])).toEqual({ group: '/src/acme-api', name: 'acme-api', root: '/src/acme-api' })
  })
  it("uses each repo's own folder without a recorded fold", () => {
    expect(commitPlace({ repo_id: 'r-tern' }, lanes, repos)).toMatchObject({ group: TERN, name: 'tern-pilot' })
    expect(commitPlace({ repo_id: 'r-tern-wt' }, lanes, repos)).toMatchObject({ group: `${TERN}/.claude/worktrees/lmt-9`, name: 'lmt-9' })
  })
  it("places a checkout commit only with the parent's recorded spelling", () => {
    const checkout = { id: 'child', name: 'x', root: 'C:\\Src\\App\\.claude\\worktrees\\x' }
    const parent = { key: 'parent', label: 'App', repo_root: 'C:/Src/App', blocks: [] }
    const folds = new Map([['C:/Src/App/.claude/worktrees/x', parent]])
    const group = commitPlace({ repo_id: checkout.id }, [parent], [checkout], folds)?.group
    expect(group).toBe(laneGroupKey({ key: 'parent', repo_root: 'C:/Src/App' }))
    expect(group).not.toBe(laneGroupKey({ key: 'other', repo_root: 'c:/Src/App' }))
  })
  it("does not put an outer repo's commits in a nested folder's lane", () => {
    expect(commitPlace({ repo_id: 'r-outer' }, lanes, repos)).toMatchObject({ group: '/src/outer', name: 'outer' })
    expect(laneGroupKey(lanes[2])).toBe('/src/outer/nested')
  })
  it('is pending while the repo list loads, and unknown when it cannot be read or lacks the repo', () => {
    expect(commitPlace({ repo_id: 'r-web' }, lanes, repos)).toMatchObject({ group: '/src/acme-web', name: 'acme-web' })
    expect(commitPlace({ repo_id: 'r-web' }, lanes, undefined)).toBeUndefined()
    expect(commitPlace({ repo_id: 'r-gone' }, lanes, repos)).toBeUndefined()
  })
})

describe('disambiguate', () => {
  it('leaves unique names alone and adds the nearest parent folders that tell the others apart', () => {
    const out = disambiguate(
      new Map([
        ['/w/acme/api', { name: 'api', root: '/w/acme/api' }],
        ['/w/globex/api', { name: 'api', root: '/w/globex/api' }],
        ['/a/x/web', { name: 'web', root: '/a/x/web' }],
        ['/b/x/web', { name: 'web', root: '/b/x/web' }],
        ['/src/tally', { name: 'tally', root: '/src/tally' }],
      ]),
    )
    expect(Object.fromEntries(out)).toEqual({
      '/w/acme/api': 'api (acme)',
      '/w/globex/api': 'api (globex)',
      '/a/x/web': 'web (a/x)',
      '/b/x/web': 'web (b/x)',
      '/src/tally': 'tally',
    })
  })
})

describe('dirReach', () => {
  const repos: RepoRef[] = [
    { id: 'r1', name: 'acme-api', root: '/Users/me/src/acme-api' },
    { id: 'r2', name: 'tally', root: '/Users/me/src/tally' },
  ]
  it('a file system root is broad', () => {
    expect(dirReach('/', []).root).toBe(true)
    expect(dirReach('C:\\', []).root).toBe(true)
    expect(isBroad(dirReach('/', []))).toBe(true)
  })
  it('a home folder, or a folder above one, is broad', () => {
    for (const d of ['/Users/me', '/Users/me/', '/Users', '/home/me', '/root', 'C:/Users/me', '~']) expect(isBroad(dirReach(d, [])), d).toBe(true)
    expect(describeReach(dirReach('/Users/me', repos))).toMatch(
      /^A directory rule on \/Users\/me matches all coding-agent activity at or below it, repositories included \(it covers the home directory\); it would also match these repos: acme-api \(\/Users\/me\/src\/acme-api\), tally \(\/Users\/me\/src\/tally\)\. Enabled at the same priority/,
    )
  })
  it('a folder that holds a known repo is broad', () => {
    const r = dirReach('/Users/me/src', repos)
    expect(r.home).toBe(false)
    expect(r.repos.map((x) => x.id)).toEqual(['r1', 'r2'])
    expect(isBroad(r)).toBe(true)
    expect(isBroad(dirReach('/Users/me/src/acme-api', repos))).toBe(true) // the repo's own root
  })
  it('a leaf folder with no repo below it is not broad', () => {
    expect(isBroad(dirReach('/Users/me/notes', repos))).toBe(false)
    expect(isBroad(dirReach('/Users/me/src/acme', repos))).toBe(false) // a prefix of acme-api, not a parent
  })
})
