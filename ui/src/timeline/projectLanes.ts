// Project lanes: the day timeline shows one lane per repo or folder, with Claude Code worktrees
// folded into the folder they belong to, instead of one lane per attribution key. The daemon's
// Claude lanes are keyed by repo id or `dir:<path>` (engine laneOf), so a folder and its worktrees
// arrive as separate lanes, and commits arrive in a list of their own. These pure helpers say
// which folder (the group key) a lane or a commit belongs to and what to call it; model.ts merges
// by the group key. Presentation only: the engine's keys are untouched.
import type { ActivityLane, CommitMarker } from '@/api/types'

/** The repo fields the timeline needs (GET /api/repos). */
export interface RepoRef {
  id: string
  name: string
  root: string
}

/** A Claude Code worktree below a project: `<project>/.claude/worktrees/<name>`, and anything under it. */
const WORKTREE = /\/\.claude\/worktrees\/[^/]+(?:\/.*)?$/

/** A path with forward slashes, no trailing slash (the root `/` stays) and a lower-case drive letter. */
export function normPath(p: string): string {
  let s = p.replace(/\\/g, '/')
  if (/^[A-Za-z]:/.test(s)) s = s[0].toLowerCase() + s.slice(1)
  return s.length > 1 ? s.replace(/\/+$/, '') : s
}

/** The project folder of a path: the path with any Claude Code worktree suffix removed (normalised, for grouping). */
export function projectRoot(p: string): string {
  return normPath(p).replace(WORKTREE, '')
}

/**
 * {@link projectRoot} keeping the path's own drive-letter case, for a rule value: the engine
 * compares directories case-sensitively against the cwd it recorded.
 */
export function projectFolder(p: string): string {
  const s = p.replace(/\\/g, '/')
  return (s.length > 1 ? s.replace(/\/+$/, '') : s).replace(WORKTREE, '')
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

/**
 * The group a Claude lane belongs to: its project folder (worktrees folded in), or its key when
 * the lane has no folder. Lanes with the same group share a timeline lane.
 */
export function laneGroupKey(lane: Pick<ActivityLane, 'key' | 'repo_root'>): string {
  const root = laneRoot(lane)
  return root ? projectRoot(root) : lane.key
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

/** Where a commit goes: a group (with the name to use if it starts one), or undecided. */
export type CommitPlace = { group: string; name: string; root?: string } | 'pending' | 'unknown'

/**
 * The group a commit belongs to: the group of the Claude lane keyed by its repo id; else its
 * repo's project folder (the root with any worktree suffix removed), which is the group of every
 * Claude lane in that folder or its worktrees. Without the repo it is 'pending' while the repo
 * list loads and 'unknown' once it cannot be read or does not have the repo.
 */
export function commitPlace(
  c: Pick<CommitMarker, 'repo_id'>,
  lanes: readonly Pick<ActivityLane, 'key' | 'label' | 'repo_root'>[],
  repos: readonly RepoRef[] | undefined,
  reposPending = false,
): CommitPlace {
  const byKey = lanes.find((l) => l.key === c.repo_id)
  if (byKey) return { group: laneGroupKey(byKey), name: laneProjectName(byKey), root: laneRoot(byKey) && laneGroupKey(byKey) }
  const repo = repos?.find((r) => r.id === c.repo_id)
  if (repo?.root) return { group: projectRoot(repo.root), name: repoProjectName(repo), root: projectRoot(repo.root) }
  if (repo) return { group: repo.id, name: repoProjectName(repo) }
  return reposPending ? 'pending' : 'unknown'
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
