// The timeline view model: lanes and blocks derived from a DayModel (PLAN.md §8.2 layout).
import type {
  ActivityBlock,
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
import { overlaps, parseInstant, type Instant } from '@/lib/intervals'
import { formatClock, formatDuration, formatRange } from '@/lib/time'

/** Lane kinds, top to bottom. */
export type LaneKind = 'calendar' | 'claude' | 'commits' | 'suggested' | 'timesheet'

/** What a block stands for. */
export type BlockKind = 'meeting' | 'turn' | 'commit' | 'proposal' | 'entry' | 'gap' | 'gapmark'

/** One focusable item on the timeline. */
export interface TLBlock {
  /** Unique within the timeline, e.g. `entry:01J…`. */
  id: string
  laneId: string
  kind: BlockKind
  start: Instant
  /** Equal to `start` for point markers (commits). */
  end: Instant
  /** Short visible text. */
  title: string
  /** Full accessible name, e.g. "Acme API, 9:00–10:15, overlaps Team standup". */
  label: string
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
  /** Colour slot for repo lanes (0-based). */
  colour?: number
}

/** A non-focusable underlay drawn in a lane (bridged attention). */
export interface TLUnderlay {
  start: Instant
  end: Instant
  colour?: number
}

/** One lane. */
export interface TLLane {
  id: string
  kind: LaneKind
  label: string
  /** Focusable blocks in time order. */
  blocks: TLBlock[]
  underlays: TLUnderlay[]
  /** All-day meetings, shown as chips in the lane header. */
  chips: string[]
  colour?: number
}

/** Catalog lookups used for labels. */
export interface Catalog {
  projects: Project[]
  tasks: Task[]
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

/** Builds the lanes for a day. `entries` is the optimistic entry list (may differ from day.entries). */
export function buildLanes(day: DayModel, entries: Entry[], cat: Catalog, hiddenProposals: ReadonlySet<string>): TLLane[] {
  const tz = day.timezone
  const conflictsFor = (pred: (c: Conflict) => boolean) => day.conflicts.filter(pred).map((c) => c.id)
  const lanes: TLLane[] = []

  // 1. Calendar
  const meetings = day.lanes.calendar
  lanes.push({
    id: 'calendar',
    kind: 'calendar',
    label: 'Calendar',
    chips: meetings.filter((m) => m.all_day).map((m) => m.title),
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
          roleDescription: 'meeting',
          key: m.counted ? m.key : undefined,
          conflictIds,
          variant: m.my_rsvp,
          muted: notCounted,
          ref: m,
        }
      })
      .sort(byStart),
  })

  // 2. Claude activity, one lane per repo
  day.lanes.claude.forEach((lane, i) => {
    const id = `claude:${lane.key}`
    lanes.push({
      id,
      kind: 'claude',
      label: `Claude: ${lane.label}`,
      colour: i % 6,
      chips: [],
      underlays: lane.blocks.filter((b) => b.kind === 'attention').map((b) => ({ start: t(b.start), end: t(b.end), colour: i % 6 })),
      blocks: lane.blocks
        .filter((b) => b.kind === 'turn')
        .map((b, n) => {
          const start = t(b.start)
          const end = t(b.end)
          const conflictIds = conflictsFor((c) => c.session_ids.includes(b.session_id) && overlaps(iv(c), { start, end }))
          const label = [
            `Claude turn in ${lane.label}${b.branch ? ` on ${b.branch}` : ''}`,
            formatRange(start, end, tz),
            b.capped ? 'capped at the unattended limit' : '',
            `maps to ${keyLabel(b.key, cat)}`,
            conflictText(conflictIds.length),
          ]
            .filter(Boolean)
            .join(', ')
          return {
            id: `turn:${lane.key}:${b.session_id}:${b.prompt_id ?? n}`,
            laneId: id,
            kind: 'turn' as const,
            start,
            end,
            title: b.branch ?? lane.label,
            label,
            roleDescription: 'Claude turn',
            key: b.key,
            conflictIds,
            variant: b.capped ? 'capped' : undefined,
            ref: b,
            colour: i % 6,
          }
        })
        .sort(byStart),
    })
  })

  // 3. Git commits
  lanes.push({
    id: 'commits',
    kind: 'commits',
    label: 'Commits',
    chips: [],
    underlays: [],
    blocks: day.lanes.commits
      .map((c) => {
        const at = t(c.at)
        const repo = day.lanes.claude.find((l) => l.key === c.repo_id)?.label ?? c.repo_id
        return {
          id: `commit:${c.sha}`,
          laneId: 'commits',
          kind: 'commit' as const,
          start: at,
          end: at,
          title: c.subject,
          label: `Commit ${c.sha.slice(0, 7)} in ${repo}: ${c.subject}, ${formatClock(at, tz)}`,
          roleDescription: 'commit',
          conflictIds: [],
          ref: c,
        }
      })
      .sort(byStart),
  })

  // 4. Suggested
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
        const label = [
          `Suggested: ${keyLabel(p.key, cat)}`,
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
          title: keyLabel(p.key, cat),
          label,
          roleDescription: 'suggestion',
          key: p.key,
          conflictIds,
          variant: p.confidence,
          ref: p,
        }
      })
      .sort(byStart),
  })

  // 5. Timesheet: entries, gap marks and gaps share one lane and one keyboard order.
  const counted = meetings.filter((m) => m.counted && !m.all_day)
  const entryBlocks: TLBlock[] = entries.map((e) => {
    const start = t(e.start)
    const end = t(e.end)
    const others = entries.filter((o) => o.id !== e.id && overlaps({ start, end }, iv(o)))
    const overlapsWith = [
      ...counted.filter((m) => overlaps({ start, end }, iv(m))).map((m) => m.title),
      ...others.map((o) => entryProjectLabel(o, cat)),
    ]
    const conflictIds = conflictsFor((c) => c.entry_ids.includes(e.id))
    const label = [
      entryProjectLabel(e, cat),
      formatRange(start, end, tz),
      formatDuration(end - start),
      e.billable ? 'billable' : 'non-billable',
      e.description ? `“${e.description}”` : '',
      overlapsWith.length ? `overlaps ${overlapsWith.join(' and ')}` : '',
      conflictText(conflictIds.length),
    ]
      .filter(Boolean)
      .join(', ')
    return {
      id: `entry:${e.id}`,
      laneId: 'timesheet',
      kind: 'entry',
      start,
      end,
      title: entryProjectLabel(e, cat),
      label,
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

/** A block filter, e.g. review mode's "unresolved only" (WP L refines it). */
export type BlockFilter = (b: TLBlock, day: DayModel) => boolean

/** Review mode: gaps, conflicts, entries needing a project and low-confidence suggestions (§8.3). */
export const unresolvedFilter: BlockFilter = (b) =>
  b.kind === 'gap' ||
  b.conflictIds.length > 0 ||
  (b.kind === 'entry' && b.variant === 'needs-project') ||
  (b.kind === 'proposal' && b.variant === 'low')
