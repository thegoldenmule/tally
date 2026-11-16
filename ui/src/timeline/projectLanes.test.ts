// The project-lane naming helpers: a project's name from a lane or a repo, never its path, with
// Claude Code worktrees counted as their project, and the project a commit belongs to.
import { describe, expect, it } from 'vitest'
import type { ActivityLane } from '@/api/types'
import { baseName, commitProjectName, laneProjectName, projectNameOfPath, projectRoot, type RepoRef } from './projectLanes'

const TERN = '/Users/x/projects/work/tern-pilot'
const dirLane = (path: string): ActivityLane => ({ key: `dir:${path}`, label: path, blocks: [] })

describe('project names', () => {
  it('strips a Claude Code worktree suffix and anything below it', () => {
    expect(projectRoot(`${TERN}/.claude/worktrees/lmt-4`)).toBe(TERN)
    expect(projectRoot(`${TERN}/.claude/worktrees/lmt-4/src/app`)).toBe(TERN)
    expect(projectRoot(`${TERN}/`)).toBe(TERN)
    expect(projectRoot(`${TERN}/.claude`)).toBe(`${TERN}/.claude`)
    expect(projectNameOfPath(`${TERN}/.claude/worktrees/lmt-4`)).toBe('tern-pilot')
    expect(projectNameOfPath('C:\\work\\acme\\.claude\\worktrees\\a')).toBe('acme')
    expect(baseName('/')).toBe('/')
  })

  it('names a dir lane by its folder, and its worktrees by the same project', () => {
    expect(laneProjectName(dirLane(TERN))).toBe('tern-pilot')
    expect(laneProjectName(dirLane(`${TERN}/.claude/worktrees/lmt-4`))).toBe('tern-pilot')
    expect(laneProjectName(dirLane(`${TERN}/packages/api`))).toBe('api')
  })

  it('names a repo lane by its label, or by its root when the root is a worktree or the label is empty', () => {
    expect(laneProjectName({ key: 'r1', label: 'acme-api', repo_root: '/src/acme-api' })).toBe('acme-api')
    expect(laneProjectName({ key: 'r1', label: 'lmt-4', repo_root: `${TERN}/.claude/worktrees/lmt-4` })).toBe('tern-pilot')
    expect(laneProjectName({ key: 'r1', label: '', repo_root: '/src/acme-web/' })).toBe('acme-web')
  })
})

describe('commitProjectName', () => {
  const lanes: ActivityLane[] = [
    { key: 'r-api', label: 'acme-api', repo_root: '/src/acme-api', blocks: [] },
    dirLane(`${TERN}/.claude/worktrees/lmt-4`),
  ]
  const repos: RepoRef[] = [
    { id: 'r-api', name: 'acme-api', root: '/src/acme-api' },
    { id: 'r-tern', name: 'tern-pilot', root: TERN },
    { id: 'r-web', name: 'acme-web', root: '/src/acme-web' },
    { id: 'r-wt', name: 'feat', root: '/src/other/.claude/worktrees/feat' },
    { id: 'r-pre', name: 'acme', root: '/src/acme' },
  ]
  it('uses the lane keyed by the repo id', () => {
    expect(commitProjectName({ repo_id: 'r-api' }, lanes, [])).toBe('acme-api')
  })
  it('uses a lane whose folder lies at or below the repo root', () => {
    expect(commitProjectName({ repo_id: 'r-tern' }, lanes, repos)).toBe('tern-pilot')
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
