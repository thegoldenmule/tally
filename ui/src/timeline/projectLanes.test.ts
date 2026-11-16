// The project-lane naming helpers: a project's name from a lane or a repo, never its path, with
// Claude Code worktrees counted as their project, and the project a commit belongs to.
import { describe, expect, it } from 'vitest'
import type { ActivityLane } from '@/api/types'
import { baseName, commitProjectName, laneProjectName, projectNameOfPath, projectRoot, type RepoRef } from './projectLanes'

const TREX = '/Users/x/projects/oci/trex-pilot'
const dirLane = (path: string): ActivityLane => ({ key: `dir:${path}`, label: path, blocks: [] })

describe('project names', () => {
  it('strips a Claude Code worktree suffix and anything below it', () => {
    expect(projectRoot(`${TREX}/.claude/worktrees/lmt-4`)).toBe(TREX)
    expect(projectRoot(`${TREX}/.claude/worktrees/lmt-4/src/app`)).toBe(TREX)
    expect(projectRoot(`${TREX}/`)).toBe(TREX)
    expect(projectRoot(`${TREX}/.claude`)).toBe(`${TREX}/.claude`)
    expect(projectNameOfPath(`${TREX}/.claude/worktrees/lmt-4`)).toBe('trex-pilot')
    expect(projectNameOfPath('C:\\work\\acme\\.claude\\worktrees\\a')).toBe('acme')
    expect(baseName('/')).toBe('/')
  })

  it('names a dir lane by its folder, and its worktrees by the same project', () => {
    expect(laneProjectName(dirLane(TREX))).toBe('trex-pilot')
    expect(laneProjectName(dirLane(`${TREX}/.claude/worktrees/lmt-4`))).toBe('trex-pilot')
    expect(laneProjectName(dirLane(`${TREX}/packages/api`))).toBe('api')
  })

  it('names a repo lane by its label, or by its root when the root is a worktree or the label is empty', () => {
    expect(laneProjectName({ key: 'r1', label: 'acme-api', repo_root: '/src/acme-api' })).toBe('acme-api')
    expect(laneProjectName({ key: 'r1', label: 'lmt-4', repo_root: `${TREX}/.claude/worktrees/lmt-4` })).toBe('trex-pilot')
    expect(laneProjectName({ key: 'r1', label: '', repo_root: '/src/acme-web/' })).toBe('acme-web')
  })
})

describe('commitProjectName', () => {
  const lanes: ActivityLane[] = [
    { key: 'r-api', label: 'acme-api', repo_root: '/src/acme-api', blocks: [] },
    dirLane(`${TREX}/.claude/worktrees/lmt-4`),
  ]
  const repos: RepoRef[] = [
    { id: 'r-api', name: 'acme-api', root: '/src/acme-api' },
    { id: 'r-trex', name: 'trex-pilot', root: TREX },
    { id: 'r-web', name: 'acme-web', root: '/src/acme-web' },
    { id: 'r-wt', name: 'feat', root: '/src/other/.claude/worktrees/feat' },
    { id: 'r-pre', name: 'acme', root: '/src/acme' },
  ]
  it('uses the lane keyed by the repo id', () => {
    expect(commitProjectName({ repo_id: 'r-api' }, lanes, [])).toBe('acme-api')
  })
  it('uses a lane whose folder lies at or below the repo root', () => {
    expect(commitProjectName({ repo_id: 'r-trex' }, lanes, repos)).toBe('trex-pilot')
  })
  it('does not match a sibling folder that merely shares a prefix', () => {
    expect(commitProjectName({ repo_id: 'r-pre' }, lanes, repos)).toBe('acme')
  })
  it("falls back to the repo's project name, then to the repo id", () => {
    expect(commitProjectName({ repo_id: 'r-web' }, lanes, repos)).toBe('acme-web')
    expect(commitProjectName({ repo_id: 'r-wt' }, lanes, repos)).toBe('other')
    expect(commitProjectName({ repo_id: 'r-gone' }, lanes, repos)).toBe('r-gone')
  })
})
