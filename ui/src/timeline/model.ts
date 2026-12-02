// The timeline view model: lanes and blocks derived from a DayModel (PLAN.md §8.2 layout).
import type {
  ActivityBlock,
  ActivityLane,
  Client,
  CommitMarker,
  Conflict,
  DayModel,
  Entry,
  Gap,
  GapMark,
  MeetingBlock,
  Project,
  ProjectKey,
  Proposal,
  Task,
} from '@/api/types'
import { MINUTE, duration, intersect, overlaps, parseDuration, parseInstant, subtract, union, type Instant, type Interval } from '@/lib/intervals'
import { formatClock, formatDuration, formatRange } from '@/lib/time'
import { agentName, agentsOf, agentsText, type Agent } from '@/lib/agents'
import { clientBands, clientColours, clipClientBands, noClient, type ClientBand, type ClientColour } from './clientColours'
import { joinSpans, mergeSpans } from './geometry'
import {
  baseName,
  commitPlace,
  commitRepoRoot,
  dirOfKey,
  disambiguate,
  isWorktree,
  laneGroupKey,
  laneProjectName,
  laneRoot,
  normPath,
  repoProjectName,
  type RepoRef,
} from './projectLanes'

/**
 * Lane kinds, top to bottom. A project lane holds one project's coding-agent activity (Claude,
 * Codex or both), as spans; its commits are evidence of those spans, not drawn.
 */
export type LaneKind = 'calendar' | 'project' | 'suggested' | 'timesheet'

/**
 * What a block stands for. A `span` is a project lane's stretch of agent activity with one
 * mapping: its turns merged, short pauses and counted (attention) pauses between them included. A
 * `turn` is one of those turns and a `commit` one of the lane's commits; both are evidence of a
 * span (`TLBlock.turns`, `TLBlock.commits`), never drawn on their own.
 */
export type BlockKind = 'meeting' | 'span' | 'turn' | 'commit' | 'proposal' | 'entry' | 'gap' | 'gapmark'

/** One focusable item on the timeline. */
export interface TLBlock {
  /** Unique within the timeline, e.g. `entry:01J…`. */
  id: string
  laneId: string
  /**
   * The daemon's attribution key behind a turn (`ActivityLane.key`: a repo id or `dir:<path>`),
   * or a commit's repo id. A project lane merges several keys, so its id is not one; a span has
   * its longest turn's key.
   */
  sourceKey?: string
  kind: BlockKind
  start: Instant
  /** Equal to `start` for point markers (commits). */
  end: Instant
  /** Short name, for announcements and the block details. */
  title: string
  /** Full accessible name, e.g. "Acme API, 9:00–10:15 am, overlaps Team standup". */
  label: string
  /** Hover text (the block's `title` attribute), one fact per line. */
  hover: string
  /** A span's turns: every turn that overlaps it, whatever its mapping, in start order. */
  turns?: TLBlock[]
  /** Recorded roots of turns folded into this span’s repo lane. */
  checkoutRoots?: string[]
  /**
   * The coding agents behind a turn or span (its turns' `agent`), in display order. A span can hold
   * both when Claude and Codex worked in one project at once.
   */
  agents?: Agent[]
  /**
   * A span's mappings: one (its `key`), or several whose time it shares (then it has no `key`, and
   * its label says "split between" them).
   */
  maps?: ProjectKey[]
  /** A span's commits: the lane's commits made during it, in time order. */
  commits?: TLBlock[]
  /**
   * A span's active time in ms: its turns' time with this mapping plus the attention the engine
   * counted, not the pauses it bridges.
   */
  active?: number
  /** The disjoint intervals that make up a span's active time. */
  activeIntervals?: Interval[]
  /**
   * The span's own turns: those with the mapping it shows (all of them when none has it). "Remember
   * this" uses the longest.
   */
  owners?: TLBlock[]
  /** A span that continues another span with a different project mapping, before or after it. */
  joined?: { before: boolean; after: boolean }
  /** `aria-roledescription`. */
  roleDescription: string
  /** Project mapping, for cross-lane drop and "Remember this". */
  key?: ProjectKey
  /** Conflicts that involve this block. */
  conflictIds: string[]
  /** Visual sub-variant: confidence for proposals, rsvp for meetings, gap-mark kind. */
  variant?: string
  /** Dimmed (declined, transparent or otherwise not counted). */
  muted?: boolean
  /** The underlying API object. */
  ref: Entry | Proposal | MeetingBlock | ActivityBlock | CommitMarker | Gap | GapMark
  /** Client colours for this item. Gaps and gap marks have no client attribution. */
  clients?: ClientColour[]
}

/** One lane. */
export interface TLLane {
  id: string
  kind: LaneKind
  /** Visible header text (a project lane's project name). */
  label: string
  /** The lane's accessible name when it differs from `label`, e.g. "Claude activity in acme-api". */
  a11yLabel?: string
  /** A project lane's header glyphs: the agents with activity in it (Claude, Codex or both). */
  agents?: Agent[]
  /** Turn intervals by agent, available when both agents worked in the lane. */
  agentRows?: AgentRow[]
  /** Details for the project header, across the whole day. */
  info?: ProjectLaneInfo
  /** Focusable blocks in time order. */
  blocks: TLBlock[]
  underlays: ClientBand[]
  /** All-day meetings, shown as chips in the lane header. */
  chips: { id: string; title: string; client: ClientColour }[]
}

export interface ProjectLaneInfo {
  kind: 'repo' | 'directory'
  path?: string
  remote?: string
  checkouts: { path: string; agentWorktree: boolean }[]
  branches: string[]
  activeMinutes: number
  sessions: number
}

export interface AgentRow {
  agent: Agent
  intervals: ClientBand[]
}

function agentBands(turns: readonly TLBlock[], agent: Agent): ClientBand[] {
  return clientBands(turns.filter((b) => b.agents?.includes(agent))
    .map((b) => ({ start: b.start, end: b.end, client: b.clients?.[0] ?? noClient })))
}

/**
 * Split a folder's agent lanes by the client their blocks map to: one entry per client, the
 * client with the most turn time first. A folder with one client gives one entry, unchanged.
 */
export function clientRows(agents: ActivityLane[], clientFor: (k?: ProjectKey) => ClientColour): { client: ClientColour; agents: ActivityLane[] }[] {
  const time = new Map<string, { client: ClientColour; ms: number }>()
  for (const lane of agents) {
    for (const b of lane.blocks) {
      const client = clientFor(b.key)
      const e = time.get(client.id) ?? { client, ms: 0 }
      if (b.kind === 'turn') e.ms += t(b.end) - t(b.start)
      time.set(client.id, e)
    }
  }
  if (time.size <= 1) return [{ client: [...time.values()][0]?.client ?? noClient, agents }]
  return [...time.values()]
    .sort((a, b) => b.ms - a.ms || a.client.name.localeCompare(b.client.name))
    .map(({ client }) => ({
      client,
      agents: agents
        .map((lane) => ({ ...lane, blocks: lane.blocks.filter((b) => clientFor(b.key).id === client.id) }))
        .filter((lane) => lane.blocks.length > 0),
    }))
}

function joinedAgentBands(span: TLBlock, agent: Agent, idle: number): ClientBand[] {
  const bands = clipClientBands(agentBands(span.turns ?? [], agent), [span])
  const joined: ClientBand[] = []
  for (const band of bands) {
    const prev = joined.at(-1)
    if (prev && band.start - prev.end <= idle &&
        prev.clients.length === band.clients.length && prev.clients.every((client, i) => client.id === band.clients[i].id)) {
      prev.end = band.end
    } else {
      joined.push(band)
    }
  }
  return joined
}

/** The timeline joins short pauses within a span. The details popover counts raw turn time. */
export function agentRowsFor(turns: readonly TLBlock[], timeline?: { spans: readonly TLBlock[]; idle: number }): AgentRow[] | undefined {
  const agents = agentsOf(turns.flatMap((b) => b.agents ?? []))
  if (agents.length < 2) return undefined
  return agents.map((agent) => ({
    agent,
    intervals: timeline ? timeline.spans.flatMap((span) => joinedAgentBands(span, agent, timeline.idle)) : agentBands(turns, agent),
  }))
}

/** Catalog lookups used for labels. */
export interface Catalog {
  clients?: Client[]
  projects: Project[]
  tasks: Task[]
  /**
   * Known repos (GET /api/repos): where a commit goes when no Claude lane has its repo id, and
   * what a directory rule would reach. Undefined when the list cannot be read.
   */
  repos?: RepoRef[]
}

/** The project/task label of a key, e.g. "Acme API · Development", or "No project". */
export function keyLabel(key: ProjectKey | undefined, cat: Catalog): string {
  if (!key?.project_id) return 'No project'
  const p = cat.projects.find((x) => x.id === key.project_id)
  const t = key.task_id ? cat.tasks.find((x) => x.id === key.task_id) : undefined
  const name = p?.name ?? key.project_id
  return t ? `${name} · ${t.name}` : name
}

/** The label of an entry's project. */
export function entryProjectLabel(e: Pick<Entry, 'project_id' | 'task_id' | 'billable'>, cat: Catalog): string {
  return keyLabel({ project_id: e.project_id, task_id: e.task_id, billable: e.billable }, cat)
}

const t = parseInstant

/** The engine's default `idle_threshold`. */
const DEFAULT_IDLE = 10 * MINUTE

/**
 * The longest pause a project lane's span joins across without attention: the `idle_threshold`
 * setting, applied to a pause between any of the folder's sessions, whether or not tally counted
 * it. The engine itself only bridges pauses within one session (PLAN.md §6.1 step 1), and those
 * are already attention. A span's active time leaves the pauses out; an entry made from it covers
 * them.
 */
export function idleThreshold(day: DayModel): number {
  try {
    return day.settings?.idle_threshold ? parseDuration(day.settings.idle_threshold) : DEFAULT_IDLE
  } catch {
    return DEFAULT_IDLE
  }
}

/**
 * One copy of each commit: the same commit reaches the day once per repo that has it (a worktree
 * logs its main repo's history too), and a copy from outside a worktree wins.
 */
function onePerSha(cs: readonly CommitMarker[], day: DayModel, repos: readonly RepoRef[] | undefined): CommitMarker[] {
  const inWorktree = (c: CommitMarker) => isWorktree(commitRepoRoot(c, day.lanes.agents, repos) ?? '')
  const bySha = new Map<string, CommitMarker>()
  for (const c of cs) {
    const prev = bySha.get(c.sha)
    if (!prev || (inWorktree(prev) && !inWorktree(c))) bySha.set(c.sha, c)
  }
  return [...bySha.values()]
}

/**
 * The day's commits as evidence blocks, one per sha ({@link onePerSha}), in time order. Read from
 * the day, not the lanes, so a commit in a repo with no Claude activity is evidence too.
 */
export function dayCommits(day: DayModel, cat: Catalog): TLBlock[] {
  const tz = day.timezone
  return onePerSha(day.lanes.commits, day, cat.repos)
    .map((c) => {
      const at = t(c.at)
      const lane = day.lanes.agents.find((l) => l.key === c.repo_id)
      const repo = cat.repos?.find((r) => r.id === c.repo_id)
      const name = lane ? laneProjectName(lane) : repo ? repoProjectName(repo) : undefined
      return {
        id: `commit:${c.sha}`,
        laneId: '',
        sourceKey: c.repo_id,
        kind: 'commit' as const,
        start: at,
        end: at,
        title: c.subject,
        label: `Commit ${c.sha.slice(0, 7)}${name ? ` in ${name}` : ''}: ${c.subject}, ${formatClock(at, tz)}`,
        hover: `${c.sha.slice(0, 7)} ${c.subject}`,
        roleDescription: 'commit',
        conflictIds: [],
        ref: c,
      }
    })
    .sort(byStart)
}

/** Builds the lanes for a day. `entries` is the optimistic entry list (may differ from day.entries). */
export function buildLanes(day: DayModel, entries: Entry[], cat: Catalog, hiddenProposals: ReadonlySet<string>): TLLane[] {
  const tz = day.timezone
  const idle = idleThreshold(day)
  const clientFor = clientColours(cat.clients ?? [], cat.projects)
  const conflictsFor = (pred: (c: Conflict) => boolean) => day.conflicts.filter(pred).map((c) => c.id)
  const lanes: TLLane[] = []

  // 1. Calendar
  const meetings = day.lanes.calendar
  lanes.push({
    id: 'calendar',
    kind: 'calendar',
    label: 'Calendar',
    chips: meetings.filter((m) => m.all_day).map((m) => ({ id: m.occurrence_key, title: m.title, client: clientFor(m.key) })),
    underlays: [],
    blocks: meetings
      .filter((m) => !m.all_day)
      .map((m) => {
        const start = t(m.start)
        const end = t(m.end)
        const notCounted = !m.counted
        const conflictIds = conflictsFor((c) => c.occurrence_keys.includes(m.occurrence_key))
        const label = [
          `Meeting: ${m.title}`,
          formatRange(start, end, tz),
          rsvpText(m.my_rsvp),
          notCounted ? 'not counted' : `maps to ${keyLabel(m.key, cat)}`,
          conflictText(conflictIds.length),
        ]
          .filter(Boolean)
          .join(', ')
        return {
          id: `meeting:${m.occurrence_key}`,
          laneId: 'calendar',
          kind: 'meeting' as const,
          start,
          end,
          title: m.title,
          label,
          hover: `${m.title}\n${formatRange(start, end, tz)}`,
          roleDescription: 'meeting',
          clients: [clientFor(m.key)],
          key: m.counted ? m.key : undefined,
          conflictIds,
          variant: m.my_rsvp,
          muted: notCounted,
          ref: m,
        }
      })
      .sort(byStart),
  })

  // 2. One lane per repo or folder with Claude activity, Claude Code worktrees folded in: its
  // activity (merged across the attribution keys in that folder) as spans, with the folder's
  // commits as their evidence. Commits in a folder without Claude activity have no lane.
  type Group = { name: string; root?: string; agents: ActivityLane[]; commits: CommitMarker[]; repoRoots: string[] }
  const groups = new Map<string, Group>()
  const foldedCheckouts = new Map<string, ActivityLane>()
  for (const lane of day.lanes.agents) {
    const key = laneGroupKey(lane)
    let g = groups.get(key)
    if (!g) groups.set(key, (g = { name: laneProjectName(lane), root: laneRoot(lane) ? key : undefined, agents: [], commits: [], repoRoots: [] }))
    g.agents.push(lane)
    for (const b of lane.blocks) {
      if (b.checkout_root) foldedCheckouts.set(normPath(b.checkout_root), lane)
    }
  }
  const repos = cat.repos
  const rootOf = (c: CommitMarker) => commitRepoRoot(c, day.lanes.agents, repos)
  for (const c of day.lanes.commits) {
    // A commit whose repo is unknown (or still loading), or in a folder without Claude activity, is left out.
    const place = commitPlace(c, day.lanes.agents, repos, foldedCheckouts)
    const g = place ? groups.get(place.group) : undefined
    if (!g) continue
    g.commits.push(c)
    const root = rootOf(c)
    if (root && !g.agents.some((l) => l.key === c.repo_id) && !g.repoRoots.includes(normPath(root))) g.repoRoots.push(normPath(root))
  }
  const labels = disambiguate(new Map([...groups].map(([k, g]) => [k, { name: g.name, root: g.root }])))
  for (const [key, group] of groups) {
    // A row is one client's colour. Activity in one folder that maps to several clients (a
    // branch or file rule, say) gets a row per client, the one with the most time first; a
    // commit goes to the first row with a span around it.
    const rows = clientRows(group.agents, clientFor)
    // Turn ids come from the engine's lanes, before the split, so they stay unique across rows. A
    // turn cut at a cwd change can leave two blocks of one prompt in a lane: the later ones take
    // their start into the id.
    const turnIds = new Map<ActivityBlock, string>()
    for (const lane of group.agents) {
      const seen = new Set<string>()
      lane.blocks.filter((b) => b.kind === 'turn').forEach((b, n) => {
        let tid = `turn:${lane.key}:${b.session_id}:${b.prompt_id ?? n}`
        if (seen.has(tid)) tid += `@${b.start}`
        seen.add(tid)
        turnIds.set(b, tid)
      })
    }
    // Every client's attention in the folder decides how a row's turns divide and join.
    const folderAttention = group.agents.flatMap((lane) => lane.blocks.filter((b) => b.kind === 'attention'))
    const placedCommits = new Set<string>()
    for (const [n, row] of rows.entries()) {
      const g = { ...group, agents: row.agents, commits: group.commits.filter((c) => !placedCommits.has(c.sha)) }
      const id = n === 0 ? `project:${key}` : `project:${key}#${row.client.id || 'none'}`
      const name = rows.length > 1 ? `${labels.get(key) ?? g.name} · ${row.client.name}` : (labels.get(key) ?? g.name)
      const turns: TLBlock[] = g.agents.flatMap((lane) => {
        const worktree = lane.repo_root ?? dirOfKey(lane.key)
        const where = worktree && isWorktree(worktree) ? `${name} (worktree ${baseName(worktree)})` : name
        return lane.blocks
          .filter((b) => b.kind === 'turn')
          .map((b) => {
            const start = t(b.start)
            const end = t(b.end)
            const conflictIds = conflictsFor((c) => c.session_ids.includes(b.session_id) && overlaps(iv(c), { start, end }))
            const agent = agentName(b.agent)
            const label = [
              `${agent} turn in ${b.checkout_root ?? where}${b.branch ? ` on ${b.branch}` : ''}`,
              formatRange(start, end, tz),
              b.capped ? 'capped at the unattended limit' : '',
              `maps to ${keyLabel(b.key, cat)}`,
              conflictText(conflictIds.length),
            ]
              .filter(Boolean)
              .join(', ')
            const tid = turnIds.get(b)!
            return {
              id: tid,
              laneId: id,
              sourceKey: lane.key,
              kind: 'turn' as const,
              start,
              end,
              title: b.branch ?? name,
              label,
              hover: label,
              roleDescription: `${agent} turn`,
              agents: agentsOf([b.agent]),
              key: b.key,
              conflictIds,
              variant: b.capped ? 'capped' : undefined,
              ref: b,
              clients: [clientFor(b.key)],
            }
          })
      })
      const activity = g.agents.flatMap((lane) => lane.blocks)
      const attention = activity.filter((b) => b.kind === 'attention')
      const commits: TLBlock[] = onePerSha(g.commits, day, repos).map((c) => {
        const at = t(c.at)
        return {
          // Lane and sha only: which repo's copy survives the dedupe can change when the repo
          // list arrives, and the id must not.
          id: `commit:${id}:${c.sha}`,
          laneId: id,
          sourceKey: c.repo_id,
          kind: 'commit' as const,
          start: at,
          end: at,
          title: c.subject,
          label: `Commit ${c.sha.slice(0, 7)} in ${name}: ${c.subject}, ${formatClock(at, tz)}`,
          hover: `${c.sha.slice(0, 7)} ${c.subject}`,
          roleDescription: 'commit',
          conflictIds: [],
          ref: c,
        }
      })
      commits.sort(byStart)
      // A split row's spans also take the conflicts of other clients' turns in their time: those
      // turns' own rows leave out the time the engine gave this client.
      const others = rows.length > 1
        ? group.agents.flatMap((lane) => lane.blocks).filter((b) => b.kind === 'turn' && clientFor(b.key).id !== row.client.id).map((b) => {
            const span = { start: t(b.start), end: t(b.end) }
            return { ...span, conflictIds: conflictsFor((c) => c.session_ids.includes(b.session_id) && overlaps(iv(c), span)) }
          })
        : undefined
      const spanLane = { name, laneId: id, idle, client: rows.length > 1 ? row.client : undefined, others }
      const spans = spanBlocks(turns, rows.length > 1 ? folderAttention : attention, commits, spanLane, clientFor, day.conflicts, cat, tz)
      const attentionBands = clientBands(attention.map((a) => ({ ...iv(a), client: clientFor(a.key) })))
      const exposedAttention = subtract(attentionBands, spans).filter((u) => duration(u) >= MINUTE)
      const underlays = clipClientBands(attentionBands, exposedAttention)
      // A client whose turns all fell in time the engine gave others has nothing to show here.
      if (rows.length > 1 && spans.length === 0 && underlays.length === 0) continue
      const repoLane = g.agents.find((lane) => dirOfKey(lane.key) === undefined)
      const repo = repoLane && repos?.find((r) => r.id === repoLane.key)
      const path = repoLane?.repo_root || repo?.root || g.root
      const checkoutPaths = new Set([
        ...g.agents.map(laneRoot),
        ...activity.map((b) => b.checkout_root),
        ...g.repoRoots,
      ].filter((p): p is string => !!p).map(normPath))
      if (path) checkoutPaths.delete(normPath(path))
      const laneAgents = agentsOf(activity.map((b) => b.agent))
      lanes.push({
        id,
        kind: 'project',
        label: name,
        a11yLabel: `${agentsText(laneAgents)} activity in ${name}`,
        agents: laneAgents,
        agentRows: agentRowsFor(turns, { spans, idle }),
        info: {
          kind: repoLane ? 'repo' : 'directory',
          path,
          remote: repo?.remote_url || undefined,
          checkouts: [...checkoutPaths].sort().map((path) => ({
            path, agentWorktree: isWorktree(path) || path.includes('/.codex/worktrees/'),
          })),
          branches: [...new Set(activity.flatMap((b) => b.branch?.trim() ? [b.branch] : []))].sort(),
          // A split row counts only the time its spans and attention show, not time given to others.
          activeMinutes: Math.round(
            union(rows.length > 1 ? [...spans.flatMap((s) => s.activeIntervals ?? []), ...underlays] : [...turns, ...attentionBands])
              .reduce((sum, interval) => sum + duration(interval), 0) / MINUTE,
          ),
          sessions: new Set(activity.map((b) => b.session_id).filter(Boolean)).size,
        },
        chips: [],
        // Attention the spans do not already cover (they take in the pauses it bridged), as one band
        // per stretch, however many worktrees it came from.
        underlays,
        blocks: spans,
      })
      for (const span of spans) for (const c of span.commits ?? []) placedCommits.add((c.ref as CommitMarker).sha)
    }
  }

  // 3. Suggested
  lanes.push({
    id: 'suggested',
    kind: 'suggested',
    label: 'Suggested',
    chips: [],
    underlays: [],
    blocks: day.proposals
      .filter((p) => !hiddenProposals.has(p.id))
      .map((p) => {
        const start = t(p.start)
        const end = t(p.end)
        const conflictIds = [...new Set([...p.conflict_ids, ...conflictsFor((c) => c.proposal_ids.includes(p.id))])]
        const client = clientFor(p.key)
        const projectLabel = keyLabel(p.key, cat)
        const label = [
          `Suggested: ${client.name}`,
          projectLabel !== client.name && projectLabel,
          formatRange(start, end, tz),
          `${p.confidence} confidence`,
          p.description,
          conflictText(conflictIds.length),
        ]
          .filter(Boolean)
          .join(', ')
        return {
          id: `proposal:${p.id}`,
          laneId: 'suggested',
          kind: 'proposal' as const,
          start,
          end,
          title: projectLabel,
          label,
          hover: hoverText(p.description, projectLabel, formatRange(start, end, tz)),
          roleDescription: 'suggestion',
          clients: [client],
          key: p.key,
          conflictIds,
          variant: p.confidence,
          ref: p,
        }
      })
      .sort(byStart),
  })

  // 4. Timesheet: entries, gap marks and gaps share one lane and one keyboard order.
  const counted = meetings.filter((m) => m.counted && !m.all_day)
  const entryBlocks: TLBlock[] = entries.map((e) => {
    const start = t(e.start)
    const end = t(e.end)
    const client = clientFor(e)
    const projectLabel = entryProjectLabel(e, cat)
    const others = entries.filter((o) => o.id !== e.id && overlaps({ start, end }, iv(o)))
    const overlapsWith = [
      ...counted.filter((m) => overlaps({ start, end }, iv(m))).map((m) => m.title),
      ...others.map((o) => entryProjectLabel(o, cat)),
    ]
    const conflictIds = conflictsFor((c) => c.entry_ids.includes(e.id))
    const label = [
      projectLabel,
      formatRange(start, end, tz),
      formatDuration(end - start),
      e.billable ? 'billable' : 'non-billable',
      e.description ? `“${e.description}”` : '',
      overlapsWith.length ? `overlaps ${overlapsWith.join(' and ')}` : '',
      conflictText(conflictIds.length),
      client.id && !projectLabel.split(' · ').includes(client.name) ? client.name : undefined,
    ]
      .filter(Boolean)
      .join(', ')
    return {
      id: `entry:${e.id}`,
      laneId: 'timesheet',
      kind: 'entry',
      start,
      end,
      clients: [client],
      title: projectLabel,
      label,
      hover: hoverText(e.description, projectLabel, formatRange(start, end, tz)),
      roleDescription: 'time entry',
      key: { project_id: e.project_id, task_id: e.task_id, billable: e.billable },
      conflictIds,
      variant: e.project_id ? undefined : 'needs-project',
      ref: e,
    }
  })
  const markBlocks: TLBlock[] = day.gap_marks.map((g) => {
    const start = t(g.start)
    const end = t(g.end)
    return {
      id: `gapmark:${g.gap_id}`,
      laneId: 'timesheet',
      kind: 'gapmark',
      start,
      end,
      title: gapMarkText(g.kind),
      label: `${gapMarkText(g.kind)}, ${formatRange(start, end, tz)}, ${formatDuration(end - start)}`,
      hover: `${gapMarkText(g.kind)}\n${formatRange(start, end, tz)}`,
      roleDescription: 'marked gap',
      conflictIds: [],
      variant: g.kind,
      ref: g,
    }
  })
  const gapBlocks: TLBlock[] = day.gaps.map((g) => {
    const start = t(g.start)
    const end = t(g.end)
    return {
      id: `gap:${g.start}`,
      laneId: 'timesheet',
      kind: 'gap',
      start,
      end,
      title: 'Gap',
      label: `Unaccounted gap, ${formatRange(start, end, tz)}, ${formatDuration(end - start)}`,
      hover: `Unaccounted gap\n${formatRange(start, end, tz)}`,
      roleDescription: 'gap',
      conflictIds: [],
      ref: g,
    }
  })
  lanes.push({
    id: 'timesheet',
    kind: 'timesheet',
    label: 'Timesheet',
    chips: [],
    underlays: [],
    blocks: [...entryBlocks, ...markBlocks, ...gapBlocks].sort(byStart),
  })
  return lanes
}

/** The group of a stretch that several mappings share (split_even): `mixed:` and their mappings. */
const MIXED = 'mixed:'

/** Where a lane's spans go and how far they join across a pause. */
interface SpanLane {
  name: string
  laneId: string
  /** Pauses up to this long (ms) join: the `idle_threshold` setting ({@link idleThreshold}). */
  idle: number
  /** The one client of a row split from a folder by client: only time that client has a share of. */
  client?: ClientColour
  /** In a split row, the folder's turns of other clients: their conflicts in this row's time. */
  others?: { start: number; end: number; conflictIds: string[] }[]
}

/**
 * A project lane's spans: one block per stretch of work with one mapping. Turns that overlap or
 * touch merge, cut into pieces where the mapping of the time changes; then consecutive pieces with
 * the same mapping join across the pause between them when it is at most the engine's
 * `idle_threshold` and no attention of another mapping reaches into it, or whatever its length
 * when the lane's attention of each of its mappings covers it. A change of mapping always ends a
 * span. A span covers its whole stretch, pauses included, and its active time counts only its
 * pieces and its mappings' attention: time with Claude activity, not the engine's weighted minutes.
 *
 * The mapping of a stretch is the engine's: the lane's attention blocks are the time the engine's
 * sweep gave each session (PLAN.md §6.1 step 2, under `parallel_attribution`) with the winner's
 * key. Where several mappings share the time (`split_even`) the piece is mixed and has no default
 * project. Turn time no attention block in the lane covers (another folder's session won it, or it
 * was suspended) goes to the most recently started turn, ties to the lower session id as the
 * engine breaks them.
 *
 * A span lists every turn that overlaps one of its pieces, whatever its mapping, and takes those
 * turns' conflicts that reach a piece. Its id is its first piece's: that piece's first owning turn
 * (a shared piece: its last), and when the piece continues a run after a piece of another mapping,
 * that piece's owner too, so a change of mapping in the middle of a run drops the ids it affects
 * instead of moving them to other spans. Each commit goes to the span it was made in.
 */
function spanBlocks(
  turns: TLBlock[],
  attention: ActivityBlock[],
  commits: TLBlock[],
  lane: SpanLane,
  clientFor: ReturnType<typeof clientColours>,
  conflicts: Conflict[],
  cat: Catalog,
  tz: string,
): TLBlock[] {
  const { name, laneId } = lane
  const keys = new Map<string, ProjectKey>()
  const mapping = (k: ProjectKey) => {
    const m = mappingOf(k)
    if (!keys.has(m)) keys.set(m, k)
    return m
  }
  const att = attention.map((a) => ({ ...iv(a), mapping: mapping(a.key) })).filter((a) => a.end > a.start)
  const sessionOf = (b: TLBlock) => (b.ref as ActivityBlock).session_id
  const groupAt = (at: Interval, active: readonly TLBlock[]) => {
    const won = [...new Set(att.filter((a) => a.start <= at.start && a.end >= at.end).map((a) => a.mapping))].sort()
    if (won.length === 1) return won[0]
    if (won.length > 1) return MIXED + JSON.stringify(won)
    const latest = active.reduce((x, y) => (y.start > x.start || (y.start === x.start && sessionOf(y) < sessionOf(x)) ? y : x))
    return mapping(latest.key!)
  }
  const mapsOf = (group: string) => (group.startsWith(MIXED) ? (JSON.parse(group.slice(MIXED.length)) as string[]) : [group])
  // The attention of some mappings, as disjoint intervals.
  const attOf = new Map<string, Interval[]>()
  const attentionOf = (maps: readonly string[]) => {
    const k = JSON.stringify(maps)
    let a = attOf.get(k)
    if (!a) attOf.set(k, (a = union(att.filter((x) => maps.includes(x.mapping)))))
    return a
  }
  const covers = (a: readonly Interval[], gap: Interval) => a.some((x) => x.start <= gap.start && x.end >= gap.end)
  // A row of one client keeps only the pieces that client has a share of.
  const merged = mergeSpans(turns, groupAt, att.flatMap((a) => [a.start, a.end]))
  const ours = (group: string) => !lane.client || mapsOf(group).some((m) => clientFor(keys.get(m)).id === lane.client!.id)
  const pieces = lane.client ? merged.filter((p) => ours(p.group)) : merged
  const runs = joinSpans(pieces, (group, gap) => {
    const maps = mapsOf(group)
    // Counted by the engine for every mapping of the group: joins whatever its length.
    if (maps.every((m) => covers(attentionOf([m]), gap))) return true
    // A short pause, unless another mapping's attention reaches into it.
    return duration(gap) <= lane.idle && !att.some((a) => !maps.includes(a.mapping) && overlaps(a, gap))
  })
  const byId = new Map(conflicts.map((c) => [c.id, c]))
  const ownerOf = (s: (typeof pieces)[number]) => {
    const maps = mapsOf(s.group)
    const own = s.items.filter((b) => maps.includes(mappingOf(b.key)))
    const owners = own.length ? own : s.items
    // The turn a piece is named after: its first owner, or for a shared piece the one that joined last.
    return { maps, owners, name: (maps.length > 1 ? owners[owners.length - 1] : owners[0]).id }
  }
  const byTime = (a: TLBlock, b: TLBlock) => a.start - b.start || a.id.localeCompare(b.id)
  const used = new Set<string>()
  const placed = new Set<string>()
  return runs.map((run, r) => {
    const parts = run.map((i) => pieces[i])
    const first = parts[0]
    const start = first.start
    const end = parts[parts.length - 1].end
    const before = r > 0 && pieces[run[0] - 1].end === start
    // Named after its first piece, and the piece before it when they sit flush.
    let id = `span:${ownerOf(first).name}${before ? `:after:${ownerOf(pieces[run[0] - 1]).name}` : ''}`
    for (let n = 2; used.has(id); n++) id = `${id.replace(/#\d+$/, '')}#${n}`
    used.add(id)
    const maps = mapsOf(first.group)
    const key = maps.length === 1 ? keys.get(maps[0]) : undefined
    const items = [...new Set(parts.flatMap((s) => s.items))].sort(byTime)
    const owners = [...new Set(parts.flatMap((s) => ownerOf(s).owners))].sort(byTime)
    const longest = owners.reduce((a, b) => (b.end - b.start > a.end - a.start ? b : a))
    // Each turn's conflicts that reach the part of it inside one of the pieces.
    const conflictIds = [
      ...new Set(
        parts.flatMap((s) =>
          s.items.flatMap((b) => {
            const part = { start: Math.max(b.start, s.start), end: Math.min(b.end, s.end) }
            return b.conflictIds.filter((c) => byId.has(c) && overlaps(iv(byId.get(c)!), part))
          }).concat(
            (lane.others ?? []).filter((o) => overlaps(o, s)).flatMap((o) => {
              const part = { start: Math.max(o.start, s.start), end: Math.min(o.end, s.end) }
              return o.conflictIds.filter((c) => byId.has(c) && overlaps(iv(byId.get(c)!), part))
            }),
          ),
        ),
      ),
    ]
    // Active time: the pieces, plus the attention of this mapping inside the span.
    const counted = intersect(union([...parts, ...attentionOf(maps)].map((x) => ({ start: x.start, end: x.end }))), [{ start, end }])
    const active = counted.reduce((sum, x) => sum + duration(x), 0)
    // Commits made during the span; one at the instant two spans meet goes to the earlier.
    const mine = commits.filter((c) => c.start >= start && c.start <= end && !placed.has(c.id))
    for (const c of mine) placed.add(c.id)
    const checkoutRoots = [...new Set(items.map((b) => (b.ref as ActivityBlock).checkout_root).filter((x): x is string => !!x))]
    const branches = [...new Set(items.map((b) => (b.ref as ActivityBlock).branch).filter((x): x is string => !!x))]
    const capped = items.filter((b) => b.variant === 'capped').length
    const count = plural(items.length, 'turn')
    const activeText = `${formatDuration(active)} active`
    const commitText = mine.length ? plural(mine.length, 'commit') : ''
    const range = formatRange(start, end, tz)
    const mapsText = key ? `maps to ${keyLabel(key, cat)}` : `split between ${listText(maps.map((m) => keyLabel(keys.get(m), cat)))}`
    // The agents that own the span's time, not every turn that overlaps it. The span's name does
    // not say which: its lane's name does ("Claude activity in …").
    const agents = agentsOf(parts.flatMap((s) => ownerOf(s).owners).flatMap((b) => b.agents ?? []))
    const capNote = capped ? `${plural(capped, 'turn')} shortened by the unattended limit` : ''
    const label = [
      `Activity in ${name}${branches.length ? ` on ${listText(branches)}` : ''}`,
      range,
      count,
      activeText,
      capNote,
      commitText,
      mapsText,
      conflictText(conflictIds.length),
    ]
      .filter(Boolean)
      .join(', ')
    const hover = [
      name,
      branches.length ? `${branches.length === 1 ? 'Branch' : 'Branches'}: ${branches.join(', ')}` : '',
      ...checkoutRoots,
      [range, count, activeText, commitText].filter(Boolean).join(' · '),
      capNote,
      mapsText[0].toUpperCase() + mapsText.slice(1),
    ]
    const projectKeys = maps.map((m) => keys.get(m)!)
    return {
      id,
      laneId,
      sourceKey: longest.sourceKey,
      kind: 'span' as const,
      start,
      end,
      title: branches.join(', ') || name,
      label,
      hover: hover.filter(Boolean).join('\n'),
      roleDescription: 'activity',
      agents,
      key,
      conflictIds,
      variant: capped ? 'capped' : undefined,
      ref: longest.ref,
      turns: items,
      checkoutRoots,
      owners,
      commits: mine,
      maps: projectKeys,
      clients: lane.client ? [lane.client] : [...new Set(projectKeys.map(clientFor))],
      active,
      activeIntervals: counted,
      joined: { before, after: r + 1 < runs.length && pieces[runs[r + 1][0]].start === end },
    }
  })
}

/** "1 turn", "3 turns". */
function plural(n: number, noun: string): string {
  return `${n} ${noun}${n === 1 ? '' : 's'}`
}

/** A project mapping as one comparable string: time with different ones never shares a span. */
function mappingOf(k: ProjectKey | undefined): string {
  return JSON.stringify([k?.project_id ?? '', k?.task_id ?? '', !!k?.billable])
}

/** Hover text of a block with a description: the description (when there is one), what it maps to and when. */
function hoverText(description: string | undefined, project: string, range: string): string {
  return [description, project, range].filter(Boolean).join('\n')
}

/** "a", "a and b", "a, b and c". */
export function listText(xs: string[]): string {
  return xs.length < 2 ? xs.join('') : `${xs.slice(0, -1).join(', ')} and ${xs[xs.length - 1]}`
}

function iv(x: { start: string; end: string }) {
  return { start: t(x.start), end: t(x.end) }
}

function byStart(a: TLBlock, b: TLBlock) {
  return a.start - b.start || a.end - b.end || a.id.localeCompare(b.id)
}

function rsvpText(r: MeetingBlock['my_rsvp']): string {
  switch (r) {
    case 'accepted':
      return 'accepted'
    case 'tentative':
      return 'tentative'
    case 'declined':
      return 'declined'
    case 'needs_action':
      return 'not answered'
    default:
      return ''
  }
}

function conflictText(n: number): string {
  return n === 0 ? '' : n === 1 ? 'has a conflict' : `has ${n} conflicts`
}

/** Human text for a gap-mark kind. */
export function gapMarkText(kind: GapMark['kind']): string {
  switch (kind) {
    case 'break':
      return 'Break'
    case 'personal':
      return 'Personal'
    case 'non_billable':
      return 'Non-billable'
    case 'unknown_ack':
      return 'Left unknown'
  }
}

/** Finds a block by id across lanes. */
export function findBlock(lanes: TLLane[], id: string | null | undefined): TLBlock | undefined {
  if (!id) return undefined
  for (const l of lanes) {
    const b = l.blocks.find((x) => x.id === id)
    if (b) return b
  }
  return undefined
}

/** The entry id of an `entry:` block id, or undefined. */
export function entryIdOf(blockId: string): string | undefined {
  return blockId.startsWith('entry:') ? blockId.slice(6) : undefined
}

/** The proposal id of a `proposal:` block id, or undefined. */
export function proposalIdOf(blockId: string): string | undefined {
  return blockId.startsWith('proposal:') ? blockId.slice(9) : undefined
}

/** A block filter, e.g. review mode's "unresolved only" (review.ts reviewFilter). */
export type BlockFilter = (b: TLBlock, day: DayModel) => boolean
