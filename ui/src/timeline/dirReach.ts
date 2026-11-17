// What a directory rule also matches (the UI's copy of the MCP server's dirReach,
// internal/mcpserver/remember.go). A dir rule matches all coding-agent activity at or below its folder,
// repositories included (engine MatchDir). Drafted from a lane like dir:/Users/me (Claude run
// from ~), it would also match every repo under ~: at the activity priority it ties with their
// repo rules, leaving that time unmapped, and it takes over the repos without a rule. So a broad
// dir rule is only ever created disabled, to be tested first.
import { normPath, type RepoRef } from './projectLanes'

/** What a dir rule on `dir` also matches. */
export interface DirReach {
  dir: string
  /** `dir` is a file system root (`/` or a drive root). */
  root: boolean
  /** `dir` is a home directory or one of its ancestors. */
  home: boolean
  /** Known repos whose root is at or below `dir`. */
  repos: RepoRef[]
}

/** The most repos a description names. */
const MAX_REPOS = 10

const DRIVE = /^[A-Za-z]:/

/** A path in comparable form: slashes, no trailing slash, a lower-case drive letter. */
function comparable(p: string): string {
  const s = normPath(p.trim())
  return DRIVE.test(s) ? s[0].toLowerCase() + s.slice(1) : s
}

function atOrBelow(p: string, dir: string): boolean {
  if (!p || !dir) return false
  if (p === dir) return true
  return p.startsWith(dir.endsWith('/') ? dir : `${dir}/`)
}

/**
 * Whether `dir` is a home directory or above one. The browser does not know the user's home, so
 * this uses the conventional homes: `/Users/<name>` (macOS), `/home/<name>` (Linux), `/root`,
 * and `<drive>:/Users/<name>` (Windows), and `~`.
 */
function isHomeOrAbove(dir: string): boolean {
  return dir === '~' || dir === '/root' || /^(?:[a-z]:)?\/(?:users|home)(?:\/[^/]+)?$/i.test(dir)
}

/** The reach of a dir rule on `dir`, given the known repos. */
export function dirReach(dir: string, repos: readonly RepoRef[]): DirReach {
  const d = comparable(dir)
  const reach: DirReach = { dir: dir.trim(), root: false, home: false, repos: [] }
  if (!d) return reach
  reach.root = d === '/' || /^[a-z]:\/?$/.test(d)
  reach.home = isHomeOrAbove(d)
  reach.repos = repos.filter((r) => r.root && atOrBelow(comparable(r.root), d))
  return reach
}

/** Whether a dir rule with this reach must be created disabled and tested first. */
export function isBroad(r: DirReach): boolean {
  return r.root || r.home || r.repos.length > 0
}

/** What else the rule matches, in the MCP server's words. */
export function describeReach(r: DirReach): string {
  let s = `A directory rule on ${r.dir} matches all coding-agent activity at or below it, repositories included`
  if (r.root) s += ' (it is a file system root)'
  else if (r.home) s += ' (it covers the home directory)'
  if (r.repos.length > 0) {
    const named = r.repos.slice(0, MAX_REPOS).map((x) => `${x.name} (${x.root})`)
    const more = r.repos.length > MAX_REPOS ? ` and ${r.repos.length - MAX_REPOS} more` : ''
    s += `; it would also match these repos: ${named.join(', ')}${more}`
  }
  return `${s}. Enabled at the same priority as their repo rules it ties with them, which leaves that time unmapped, and it takes over repos that have no rule.`
}
