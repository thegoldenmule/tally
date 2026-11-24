// Group day evidence by project folder for display. Folded agent turns already carry their
// parent lane key. Directory lanes and commits can still arrive under separate keys.
import type { ActivityLane, CommitMarker } from '@/api/types'

/** The repo fields the timeline needs (GET /api/repos). */
export interface RepoRef {
  id: string
  name: string
  root: string
  remote_url?: string
}

/** A Claude Code worktree below a project: `<project>/.claude/worktrees/<name>`, and anything under it. */
const WORKTREE = /^(.*)\/\.claude\/worktrees\/(?!~)[^/]+(?:\/.*)?$/s
const CHECKOUT = /\/\.claude\/worktrees\/(?!~)[^/]+$/

/** A path with forward slashes, no trailing slash (the root `/` stays) and the recorded letter case. */
export function normPath(p: string): string {
  const s = p.replace(/\\/g, '/')
  return s.length > 1 ? s.replace(/\/+$/, '') : s
}

/** Directory-only activity can share a project folder unless the checkout is nested. */
export function projectRoot(p: string): string {
  const root = normPath(p)
  const parent = WORKTREE.exec(root)?.[1]
  return parent === undefined || CHECKOUT.test(parent) ? root : parent || '/'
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

/** The parent folder of a path, or undefined at the top. */
export function parentOf(p: string): string | undefined {
  const s = normPath(p)
  const i = s.lastIndexOf('/')
  if (i <= 0) return i === 0 && s.length > 1 ? '/' : undefined
  return s.slice(0, i)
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

/** Repo lanes already have their engine-assigned root. Directory lanes group by project folder. */
export function laneGroupKey(lane: Pick<ActivityLane, 'key' | 'repo_root'>): string {
  if (lane.repo_root) return normPath(lane.repo_root)
  const dir = dirOfKey(lane.key)
  return dir ? projectRoot(dir) : lane.key
}

/** Use the engine's repo label or the project folder's basename for directory lanes. */
export function laneProjectName(lane: Pick<ActivityLane, 'key' | 'label' | 'repo_root'>): string {
  const dir = dirOfKey(lane.key)
  if (dir !== undefined && !lane.repo_root) return projectNameOfPath(dir)
  return lane.label || (lane.repo_root && baseName(lane.repo_root)) || lane.key
}

/** The display name of a repo, like {@link laneProjectName}. */
export function repoProjectName(repo: RepoRef): string {
  return repo.name || (repo.root && baseName(repo.root)) || repo.id
}

/** Where a commit goes: a group, with its name. */
export type CommitPlace = { group: string; name: string; root?: string }

/**
 * Place a commit by repo id or by a checkout the engine folded into a lane that day.
 * A catalog-only repo keeps its own root.
 */
export function commitPlace(
  c: Pick<CommitMarker, 'repo_id'>,
  lanes: readonly Pick<ActivityLane, 'key' | 'label' | 'repo_root'>[],
  repos: readonly RepoRef[] | undefined,
  foldedCheckouts?: ReadonlyMap<string, ActivityLane>,
): CommitPlace | undefined {
  const repo = repos?.find((r) => r.id === c.repo_id)
  const lane = lanes.find((l) => l.key === c.repo_id) ?? (repo?.root ? foldedCheckouts?.get(normPath(repo.root)) : undefined)
  if (lane) return { group: laneGroupKey(lane), name: laneProjectName(lane), root: laneRoot(lane) && laneGroupKey(lane) }
  if (repo?.root) return { group: normPath(repo.root), name: repoProjectName(repo), root: normPath(repo.root) }
  if (repo) return { group: repo.id, name: repoProjectName(repo) }
  return undefined
}

/** The root of a commit's repo: the lane keyed by its repo id, else the known repo. */
export function commitRepoRoot(c: Pick<CommitMarker, 'repo_id'>, lanes: readonly Pick<ActivityLane, 'key' | 'repo_root'>[], repos: readonly RepoRef[] | undefined) {
  const lane = lanes.find((l) => l.key === c.repo_id)
  return lane?.repo_root || repos?.find((r) => r.id === c.repo_id)?.root
}

/**
 * Labels for groups that share a display name: each gets the shortest run of parent folders
 * that tells them apart, e.g. `api (acme)` and `api (globex)`. `groups` maps a group key to its
 * name and folder (undefined when it has none); the result maps each key to its label.
 */
export function disambiguate(groups: ReadonlyMap<string, { name: string; root?: string }>): Map<string, string> {
  const out = new Map<string, string>()
  const byName = new Map<string, string[]>()
  for (const [k, g] of groups) byName.set(g.name, [...(byName.get(g.name) ?? []), k])
  for (const [name, keys] of byName) {
    if (keys.length === 1) {
      out.set(keys[0], name)
      continue
    }
    // Parent folders, nearest first, for each group.
    const parents = keys.map((k) => {
      const segs: string[] = []
      for (let p = groups.get(k)!.root && parentOf(groups.get(k)!.root!); p && p !== '/'; p = parentOf(p)) segs.push(baseName(p))
      return segs
    })
    const max = Math.max(1, ...parents.map((s) => s.length))
    let depth = 1
    const hint = (i: number, d: number) => parents[i].slice(0, d).reverse().join('/')
    while (depth < max && new Set(keys.map((_, i) => hint(i, depth))).size < keys.length) depth++
    keys.forEach((k, i) => {
      const h = hint(i, depth) || groups.get(k)!.root || k
      out.set(k, `${name} (${h})`)
    })
  }
  return out
}
