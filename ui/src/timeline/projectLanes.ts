// Project lanes: the day timeline shows one lane per project, not one per attribution key. The
// daemon's Claude lanes are keyed by repo id or `dir:<path>` (engine laneOf), so a project's main
// folder and its Claude Code worktrees arrive as separate lanes, and commits arrive in a list of
// their own. These pure helpers name each lane after its project and say which project a commit
// belongs to; model.ts merges by that name. Presentation only: the engine's keys are untouched.
import type { ActivityLane, CommitMarker } from '@/api/types'

/** The repo fields the commit mapping needs (GET /api/repos). */
export interface RepoRef {
  id: string
  name: string
  root: string
}

/** A Claude Code worktree below a project: `<project>/.claude/worktrees/<name>`, and anything under it. */
const WORKTREE = /\/\.claude\/worktrees\/[^/]+(?:\/.*)?$/

/** A path with forward slashes and no trailing slash (the root `/` stays). */
export function normPath(p: string): string {
  const s = p.replace(/\\/g, '/')
  return s.length > 1 ? s.replace(/\/+$/, '') : s
}

/** The project folder of a path: the path with any Claude Code worktree suffix removed. */
export function projectRoot(p: string): string {
  return normPath(p).replace(WORKTREE, '')
}

/** Whether a path lies in a Claude Code worktree. */
export function isWorktree(p: string): boolean {
  return WORKTREE.test(normPath(p))
}

/** The last element of a path, or the path itself when it has none. */
export function baseName(p: string): string {
  const s = normPath(p)
  return s.slice(s.lastIndexOf('/') + 1) || s
}

/** The project name of a path: the basename of its project folder. */
export function projectNameOfPath(p: string): string {
  return baseName(projectRoot(p))
}

/** The directory of a `dir:<path>` lane key, or undefined for a repo key. */
export function dirOfKey(key: string): string | undefined {
  return key.startsWith('dir:') ? key.slice(4) : undefined
}

/** The folder a Claude lane stands for: the repo root, or the directory of a `dir:` key. */
export function laneRoot(lane: Pick<ActivityLane, 'key' | 'repo_root'>): string | undefined {
  const p = lane.repo_root || dirOfKey(lane.key)
  return p ? normPath(p) : undefined
}

/**
 * The display name of a Claude lane: the project, never the full path. A repo lane uses its
 * label (the repo name) or the basename of its root; a dir lane uses the basename of its
 * directory. Either way a Claude Code worktree counts as the project it belongs to.
 */
export function laneProjectName(lane: Pick<ActivityLane, 'key' | 'label' | 'repo_root'>): string {
  const dir = dirOfKey(lane.key)
  if (dir !== undefined && !lane.repo_root) return projectNameOfPath(dir)
  if (lane.repo_root && (isWorktree(lane.repo_root) || !lane.label)) return projectNameOfPath(lane.repo_root)
  return lane.label || lane.key
}

/** The display name of a repo, like {@link laneProjectName}. */
export function repoProjectName(repo: RepoRef): string {
  if (repo.root && (isWorktree(repo.root) || !repo.name)) return projectNameOfPath(repo.root)
  return repo.name || repo.id
}

/** Whether `p` is `dir` or lies beneath it (both normalised). */
function atOrBelow(p: string, dir: string): boolean {
  return p === dir || p.startsWith(dir === '/' ? '/' : `${dir}/`)
}

/**
 * The project name a commit belongs to. In order: the Claude lane keyed by the commit's repo id;
 * else the first Claude lane whose folder is the repo's root or lies beneath it; else the repo's
 * own project name; else (the repo list is unavailable) the repo id.
 */
export function commitProjectName(
  c: Pick<CommitMarker, 'repo_id'>,
  lanes: readonly Pick<ActivityLane, 'key' | 'label' | 'repo_root'>[],
  repos: readonly RepoRef[],
): string {
  const byKey = lanes.find((l) => l.key === c.repo_id)
  if (byKey) return laneProjectName(byKey)
  const repo = repos.find((r) => r.id === c.repo_id)
  if (!repo) return c.repo_id
  if (repo.root) {
    const root = normPath(repo.root)
    const below = lanes.find((l) => {
      const lr = laneRoot(l)
      return lr !== undefined && atOrBelow(lr, root)
    })
    if (below) return laneProjectName(below)
  }
  return repoProjectName(repo)
}
