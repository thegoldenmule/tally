// The evidence behind a block and the rule it suggests: shared by the selection panel and the
// block popovers. Pure functions, no React.
import type { DayModel, Evidence, Proposal, RuleBody } from '@/api/types'
import { overlaps, type Interval } from '@/lib/intervals'
import { agentName } from '@/lib/agents'
import { formatDuration } from '@/lib/time'
import { dayCommits, type Catalog, type TLBlock, type TLLane } from './model'
import { dirReach, isBroad } from './dirReach'
import { isWorktree, normPath, projectFolder, projectRoot, type RepoRef } from './projectLanes'

/** One row of an evidence list (see `EvidenceList` in fields.tsx). */
export interface EvidenceItem {
  key: string
  text: string
  detail?: string
}

/**
 * Blocks with each span replaced by its turns (`owners`: only the turns with the mapping it shows),
 * each block once: a turn that runs through several spans is listed once.
 */
export function withTurns(blocks: readonly TLBlock[], which: 'turns' | 'owners' = 'turns'): TLBlock[] {
  const out = new Map<string, TLBlock>()
  for (const b of blocks) for (const x of b.kind === 'span' ? (b[which] ?? b.turns ?? []) : [b]) out.set(x.id, x)
  return [...out.values()]
}

/**
 * Evidence overlapping a range (for entries, which carry no evidence of their own): meetings and
 * the turns of each span from the lanes, and the day's commits, one per sha, whether or not their
 * repo has a lane.
 */
export function evidenceFor(range: Interval, lanes: TLLane[], day: DayModel, catalog: Catalog): TLBlock[] {
  const blocks = [...lanes.filter((l) => l.kind === 'calendar' || l.kind === 'project').flatMap((l) => l.blocks), ...dayCommits(day, catalog)]
  return withTurns(blocks).filter((b) =>
    b.kind === 'commit' ? b.start >= range.start && b.start < range.end : !b.muted && overlaps(range, { start: b.start, end: b.end }),
  )
}

/** Evidence blocks as list rows; with `within`, each says how much of it falls inside that range. */
export function evidenceItems(blocks: TLBlock[], within?: Interval): EvidenceItem[] {
  return blocks.map((b) => ({
    key: b.id,
    text: b.label,
    // A span's turn can run past it: say how much of it falls inside.
    detail: within ? `${formatDuration(Math.max(0, Math.min(b.end, within.end) - Math.max(b.start, within.start)))} in this bar` : undefined,
  }))
}

/** A suggestion's evidence as list rows ("Claude turn: …", "Meeting: …", "Commit: …"). */
export function proposalEvidence(p: Proposal, day: DayModel): EvidenceItem[] {
  // A turn's ref is "<session_id>/<prompt_id>"; its agent is that session's in the day's lanes.
  const agentOf = new Map(day.lanes.agents.flatMap((l) => l.blocks.map((b) => [b.session_id, b.agent] as const)))
  return p.evidence.map((e: Evidence, i) => ({
    key: `${e.ref}-${i}`,
    text: `${evidenceKind(e, agentOf)}: ${e.label ?? e.ref}`,
    detail: e.seconds ? formatDuration(e.seconds * 1000) : undefined,
  }))
}

/** What a piece of a suggestion's evidence is: "Claude turn", "Meeting" or "Commit". */
export function evidenceKind(e: Evidence, agentOf: ReadonlyMap<string, string>) {
  if (e.kind === 'turn') return `${agentName(agentOf.get(e.ref.split('/')[0]))} turn`
  return e.kind === 'meeting' ? 'Meeting' : 'Commit'
}

/**
 * Builds a rule matching the strongest evidence of a block, or undefined when none fits. The
 * longest agent turn (spans count as their turns) wins, by its own attribution key (a project
 * lane can merge several keys):
 * `dir:<path>` gives a `dir` rule and anything else a `repo` rule. A worktree's key would go dead
 * with the worktree, so the rule targets the project it belongs to: the folder without the
 * worktree suffix, or the known repo at that folder. A broad `dir` rule (see dirReach) is made
 * disabled, to be tested first.
 */
export function ruleFrom(evidence: TLBlock[], projectId: string, taskId?: string, repos: readonly RepoRef[] = []): RuleBody | undefined {
  const turns = withTurns(evidence, 'owners').filter((b) => b.kind === 'turn' && b.sourceKey)
  const longest = (bs: TLBlock[]) => bs.reduce((a, b) => (b.end - b.start > a.end - a.start ? b : a))
  const then = { project_id: projectId, task_id: taskId }
  if (turns.length) {
    const key = longest(turns).sourceKey!
    if (key.startsWith('dir:')) {
      const dir = projectFolder(key.slice(4))
      return { enabled: !isBroad(dirReach(dir, repos)), priority: 100, match: { kind: 'dir', value: dir }, then }
    }
    const root = repos.find((r) => r.id === key)?.root
    const main = root && isWorktree(root) ? repos.find((r) => r.root && normPath(r.root) === projectRoot(root)) : undefined
    return { enabled: true, priority: 100, match: { kind: 'repo', value: main?.id ?? key }, then }
  }
  const meetings = evidence.filter((b) => b.kind === 'meeting')
  if (meetings.length) {
    const title = longest(meetings).title.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
    return { enabled: true, priority: 110, match: { kind: 'calendar_title_regex', value: `^${title}$` }, then }
  }
  return undefined
}
