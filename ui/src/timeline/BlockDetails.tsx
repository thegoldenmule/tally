// The block popovers' bodies (PLAN.md redesign §B): condensed details of one timeline block, sized
// for a w-80 popover. Entries hold the editing controls the selection panel had; suggestions
// accept or dismiss; activity and meetings are read-only apart from "Remember this" and "Create
// entry"; gap marks can be removed; several selected blocks get their counts and bulk actions.
// The shell (BlockPopover) owns positioning, focus and dismissal; a body only calls `close` after
// an action that ends what it shows.
import { CoffeeIcon, HelpCircleIcon, LockIcon, TriangleAlertIcon, UserIcon, WalletIcon } from 'lucide-react'
import { useId, useState, type ReactNode, type RefObject } from 'react'
import type { ActivityBlock, CommitMarker, DayModel, Entry, GapMark, GridMinutes, Proposal } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'
import { agentName } from '@/lib/agents'
import { duration, intersect, MINUTE, parseInstant, SECOND, type Instant, type Interval } from '@/lib/intervals'
import { formatClockAt, formatDuration, formatHours, formatRange } from '@/lib/time'
import type { DayCommands } from './commands'
import { entryFromBlock, entryInterval, nextEntry, splitPoint, type SnapContext } from './entryOps'
import { evidenceFor, evidenceItems, proposalEvidence, type EvidenceItem } from './evidence'
import { DescriptionField, EvidenceList, ProjectPicker, RememberThis, TimeField, type OnRemember } from './fields'
import { agentRowsFor, entryIdOf, entryProjectLabel, gapMarkText, keyLabel, listText, proposalIdOf, type Catalog, type TLBlock, type TLLane } from './model'

/** How many evidence rows an entry's popover lists before "and N more". */
export const EVIDENCE_CAP = 5
/** How many commits an activity popover lists before "N more". */
export const COMMIT_CAP = 3
/** The note every body shows on an approved day. */
export const READ_ONLY_NOTE = 'Approved. Reopen the day to edit.'

/** Props shared by every single-block body. */
export interface BlockDetailsProps {
  block: TLBlock
  day: DayModel
  entries: Entry[]
  /** The day's lanes, unfiltered (review mode's filter must not hide evidence). */
  lanes: TLLane[]
  catalog: Catalog
  commands: DayCommands
  /** An approved day: every control disabled, with {@link READ_ONLY_NOTE}. */
  readOnly: boolean
  /** Closes the popover (the shell returns focus to the block). */
  close: () => void
  /** Opens the "Remember this" dialog with a snapshot of the rule (the host keeps it open across refetches). */
  onRemember: OnRemember
  /** The snap grid in use (DayView's override); defaults to the day's setting. */
  gridMinutes?: GridMinutes
  /** The heading's id, when the shell wants to name its dialog by it; else one from useId. */
  headingId?: string
  /** Entry body: receives the project trigger, so the shell can focus it after a create. */
  pickerRef?: RefObject<HTMLButtonElement | null>
  /** Activity and meeting bodies: called with the new entry's id after "Create entry". */
  onCreated?: (entryId: string, from: TLBlock) => void
}

/** The body for any block kind, or null for kinds that have none here (gaps use GapPopover). */
export function BlockDetails(p: BlockDetailsProps) {
  switch (p.block.kind) {
    case 'entry':
      // The popover is keyed by its opening, so the entry keeps focus when its server id arrives.
      return <EntryDetails {...p} />
    case 'proposal':
      return <SuggestionDetails key={p.block.id} {...p} />
    case 'span':
      return <ActivityDetails key={p.block.id} {...p} />
    case 'meeting':
      return <MeetingDetails key={p.block.id} {...p} />
    case 'gapmark':
      return <GapMarkDetails key={p.block.id} {...p} />
    default:
      return null
  }
}

/** The snap context of a day, for split points and entries made from a block. */
function snapContext(day: DayModel, gridMinutes?: GridMinutes): SnapContext {
  return { tz: day.timezone, gridMinutes: gridMinutes ?? day.settings.grid_minutes, bounds: { start: parseInstant(day.start), end: parseInstant(day.end) } }
}

/** "Time entry" and its range: the dialog's name, e.g. "Time entry, Acme API, 9:00–10:15 am". */
function Header({ id, kind, title, range, extra }: { id: string; kind: string; title?: string; range: string; extra?: string }) {
  return (
    // Named as one phrase: the stacked lines would otherwise read with stray spaces before commas.
    <h2
      id={id}
      tabIndex={-1}
      data-block-heading
      aria-label={[kind, title, range, extra].filter(Boolean).join(', ')}
      className="flex flex-col outline-none"
    >
      <span className="font-heading text-sm font-semibold">{kind}</span>
      {title && <span className="break-words">{title}</span>}
      <span className="text-xs font-normal text-muted-foreground tabular-nums">
        {range}
        {extra && ` · ${extra}`}
      </span>
    </h2>
  )
}

/** A body's frame, including the read-only note. */
function Body({ readOnly, testId, children }: { readOnly: boolean; testId: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-3 text-sm" data-testid={testId}>
      {children}
      {readOnly && (
        <p className="flex items-center gap-1 text-xs text-muted-foreground" data-testid="read-only-note">
          <LockIcon aria-hidden className="size-3.5" /> {READ_ONLY_NOTE}
        </p>
      )}
    </div>
  )
}

/** A small titled section of a body. */
function Section({ title, children }: { title: string; children: ReactNode }) {
  const id = useId()
  return (
    <section aria-labelledby={id} className="flex flex-col gap-1.5">
      <h3 id={id} className="text-xs font-semibold">
        {title}
      </h3>
      {children}
    </section>
  )
}

/** An evidence list of at most `cap` rows, then "and N more". */
function CappedEvidence({ items, cap = EVIDENCE_CAP }: { items: EvidenceItem[]; cap?: number }) {
  return (
    <>
      <EvidenceList items={items.slice(0, cap)} />
      {items.length > cap && <p className="text-xs text-muted-foreground">and {items.length - cap} more</p>}
    </>
  )
}

/** "In conflict: <what>", one line per conflict the block is in (icon and words, not colour alone). */
function ConflictLine({ block, day }: { block: TLBlock; day: DayModel }) {
  if (block.conflictIds.length === 0) return null
  const what = block.conflictIds.map((id) => {
    const c = day.conflicts.find((x) => x.id === id)
    return c?.detail ?? c?.kind ?? id
  })
  return (
    <p className="flex items-start gap-1 text-conflict" data-testid="conflict-line">
      <TriangleAlertIcon aria-hidden className="mt-0.5 size-4 shrink-0" /> In conflict: {what.join('; ')}
    </p>
  )
}

function useHeadingId(given?: string) {
  const own = useId()
  return given ?? own
}

// ---------------------------------------------------------------------------------------------
// Entry

/**
 * A time entry: project and task, description, billable, start and end (the typed non-drag
 * alternative), its evidence (at most five rows) and "Remember this"; a footer with Split, Merge
 * with next, Duplicate and Delete. A temporary (`tmp-`) entry is still saving: its fields are
 * disabled until the server's id arrives.
 */
export function EntryDetails(p: BlockDetailsProps) {
  const headingId = useHeadingId(p.headingId)
  const tz = p.day.timezone
  const entry = p.entries.find((e) => e.id === entryIdOf(p.block.id))
  const [rangeError, setRangeError] = useState<string>()
  const splitWhyId = useId()
  const mergeWhyId = useId()
  if (!entry) return null
  const range = entryInterval(entry)
  const ctx = snapContext(p.day, p.gridMinutes)
  const evidence = evidenceFor(range, p.lanes, p.day, p.catalog)
  const pending = entry.id.startsWith('tmp-')
  const disabled = p.readOnly || pending
  const at = splitPoint(range, ctx)
  const next = nextEntry(p.entries, entry)
  const commitTime = (edge: 'start' | 'end', t: Instant) => {
    const r = edge === 'start' ? { start: t, end: range.end } : { start: range.start, end: t }
    if (r.end <= r.start) {
      setRangeError('The end must be after the start.')
      return
    }
    setRangeError(undefined)
    void p.commands.setRange(entry.id, r, `Times set to ${formatRange(r.start, r.end, tz)}.`)
  }
  return (
    <Body readOnly={p.readOnly} testId="entry-details">
      <div>
        <Header
          id={headingId}
          kind="Time entry"
          title={entryProjectLabel(entry, p.catalog)}
          range={formatRange(range.start, range.end, tz)}
          extra={formatDuration(range.end - range.start)}
        />
        {pending && (
          <p role="status" className="text-xs text-muted-foreground" data-testid="entry-saving">
            Still saving…
          </p>
        )}
      </div>
      <ConflictLine block={p.block} day={p.day} />
      <ProjectPicker
        catalog={p.catalog}
        projectId={entry.project_id}
        taskId={entry.task_id}
        disabled={disabled}
        pickerRef={p.pickerRef}
        onChange={(projectId, taskId) => {
          const label = keyLabel({ project_id: projectId, task_id: taskId, billable: entry.billable }, p.catalog)
          const clearTask = projectId !== entry.project_id && taskId === undefined && entry.task_id
          void p.commands.patch(entry.id, { project_id: projectId, task_id: taskId ?? (clearTask ? null : undefined) }, `Project set to ${label}.`)
        }}
      />
      <DescriptionField
        key={entry.description}
        value={entry.description}
        disabled={disabled}
        onCommit={(desc) => void p.commands.patch(entry.id, { description: desc }, 'Description saved.')}
      />
      <Switch
        isSelected={entry.billable}
        isDisabled={disabled}
        onChange={(v) => void p.commands.patch(entry.id, { billable: v }, v ? 'Marked billable.' : 'Marked non-billable.')}
        className="gap-2"
      >
        <span className="text-sm">Billable</span>
      </Switch>
      <fieldset className="grid grid-cols-2 gap-2">
        <legend className="mb-1 text-xs text-muted-foreground">Times ({tz})</legend>
        <TimeField
          key={`s${range.start}`}
          label="Start"
          t={range.start}
          date={p.day.date}
          tz={tz}
          disabled={disabled}
          accepts={(v) => v < range.end}
          onCommit={(v) => commitTime('start', v)}
        />
        <TimeField
          key={`e${range.end}`}
          label="End"
          t={range.end}
          date={p.day.date}
          tz={tz}
          endOfDay={parseInstant(p.day.end)}
          disabled={disabled}
          invalid={rangeError}
          accepts={(v) => v > range.start}
          onCommit={(v) => commitTime('end', v)}
        />
      </fieldset>
      <Section title="Evidence">
        <CappedEvidence items={evidenceItems(evidence)} />
      </Section>
      <RememberThis
        evidence={evidence}
        projectId={entry.project_id}
        taskId={entry.task_id}
        repos={p.catalog.repos}
        readOnly={p.readOnly}
        onRemember={p.onRemember}
      />
      <div role="group" aria-label="Entry actions" className="flex flex-wrap gap-1.5 border-t pt-3">
        <Button
          size="sm"
          variant="outline"
          isDisabled={p.readOnly || at === undefined}
          aria-describedby={!p.readOnly && at === undefined ? splitWhyId : undefined}
          onPress={() => at !== undefined && void p.commands.split(entry.id, at)}
        >
          Split
        </Button>
        <Button
          size="sm"
          variant="outline"
          isDisabled={p.readOnly || !next}
          aria-describedby={!p.readOnly && !next ? mergeWhyId : undefined}
          onPress={() => next && void p.commands.merge(entry.id, next.id)}
        >
          Merge with next
        </Button>
        <Button size="sm" variant="outline" isDisabled={p.readOnly} onPress={() => void p.commands.duplicate(entry.id)}>
          Duplicate
        </Button>
        <Button
          size="sm"
          variant="destructive"
          isDisabled={p.readOnly}
          onPress={() => {
            p.close()
            void p.commands.remove([entry.id])
          }}
        >
          Delete
        </Button>
        {/* Why Split or Merge is off, in the Timeline's words (not on an approved day: the note says why). */}
        {!p.readOnly && at === undefined && (
          <p id={splitWhyId} className="basis-full text-xs text-muted-foreground" data-testid="split-why">
            This entry is too short to split.
          </p>
        )}
        {!p.readOnly && !next && (
          <p id={mergeWhyId} className="basis-full text-xs text-muted-foreground" data-testid="merge-why">
            There is no later entry to merge with.
          </p>
        )}
      </div>
    </Body>
  )
}

// ---------------------------------------------------------------------------------------------
// Suggestion

/**
 * A suggestion: what it maps to and how confidently, Accept and Dismiss, why (its evidence), and
 * a picker that sets the target of the rule "Remember this" offers.
 */
export function SuggestionDetails(p: BlockDetailsProps) {
  const headingId = useHeadingId(p.headingId)
  const b = p.block
  const proposal = b.ref as Proposal
  const id = proposalIdOf(b.id) ?? proposal.id
  const [projectId, setProjectId] = useState(b.key?.project_id || undefined)
  const [taskId, setTaskId] = useState(b.key?.task_id)
  const evidence = evidenceFor({ start: b.start, end: b.end }, p.lanes, p.day, p.catalog)
  return (
    <Body readOnly={p.readOnly} testId="suggestion-details">
      <Header id={headingId} kind="Suggestion" title={proposal.description || keyLabel(b.key, p.catalog)} range={formatRange(b.start, b.end, p.day.timezone)} extra={formatDuration(b.end - b.start)} />
      <p>
        Maps to <strong>{keyLabel(b.key, p.catalog)}</strong> with {proposal.confidence} confidence.
      </p>
      <ConflictLine block={b} day={p.day} />
      <div className="flex gap-2">
        <Button
          size="sm"
          isDisabled={p.readOnly}
          onPress={() => {
            p.close()
            void p.commands.accept([id])
          }}
        >
          Accept
        </Button>
        <Button
          size="sm"
          variant="outline"
          isDisabled={p.readOnly}
          onPress={() => {
            p.close()
            void p.commands.dismiss([id])
          }}
        >
          Dismiss
        </Button>
      </div>
      <Section title="Why this suggestion">
        <CappedEvidence items={proposalEvidence(proposal, p.day)} />
      </Section>
      <ProjectPicker
        catalog={p.catalog}
        projectId={projectId}
        taskId={taskId}
        disabled={p.readOnly}
        onChange={(pid, tid) => {
          setProjectId(pid)
          setTaskId(tid)
        }}
      />
      <RememberThis evidence={evidence} projectId={projectId} taskId={taskId} repos={p.catalog.repos} readOnly={p.readOnly} onRemember={p.onRemember} />
    </Body>
  )
}

// ---------------------------------------------------------------------------------------------
// Activity and meetings

/** The picker, "Remember this" and "Create entry" of the activity and meeting bodies. */
function ClassifyAndCreate({ p, evidence }: { p: BlockDetailsProps; evidence: TLBlock[] }) {
  const b = p.block
  const [projectId, setProjectId] = useState(b.key?.project_id || undefined)
  const [taskId, setTaskId] = useState(b.key?.task_id)
  const create = async () => {
    // Exactly what the picker shows, as "Remember this" does.
    const { range, fields } = entryFromBlock(b, snapContext(p.day, p.gridMinutes), { project_id: projectId, task_id: taskId })
    p.close()
    const id = await p.commands.create(range, fields)
    if (id) p.onCreated?.(id, b)
  }
  return (
    <>
      <ProjectPicker
        catalog={p.catalog}
        projectId={projectId}
        taskId={taskId}
        disabled={p.readOnly}
        onChange={(pid, tid) => {
          setProjectId(pid)
          setTaskId(tid)
        }}
      />
      <div className="flex flex-wrap items-start gap-2">
        <Button size="sm" isDisabled={p.readOnly} onPress={() => void create()}>
          Create entry
        </Button>
        <RememberThis evidence={evidence} projectId={projectId} taskId={taskId} repos={p.catalog.repos} readOnly={p.readOnly} onRemember={p.onRemember} />
      </div>
    </>
  )
}

/**
 * A stretch of coding-agent activity, read-only: its project, branches, range, active time, what
 * it maps to, conflicts and its three most recent commits. No turns: what counts is the time. The
 * picker chooses the project of "Remember this" and of "Create entry".
 */
export function ActivityDetails(p: BlockDetailsProps) {
  const headingId = useHeadingId(p.headingId)
  const b = p.block
  const tz = p.day.timezone
  const project = p.lanes.find((l) => l.id === b.laneId)?.label
  const branches = [...new Set((b.turns ?? []).map((t) => (t.ref as ActivityBlock).branch).filter((x): x is string => !!x))]
  const commits = b.commits ?? []
  const { activeIntervals } = b
  const agentRows = activeIntervals && agentRowsFor(b.turns ?? [])?.map(({ agent, intervals }) => ({
    agent,
    intervals: intersect(intervals, activeIntervals),
  }))
  const elapsed = (intervals: Interval[]) => intervals.reduce((ms, interval) => ms + duration(interval), 0)
  const agentTime = agentRows?.map(({ agent, intervals }) => `${agentName(agent)} ${formatHours(elapsed(intervals) / SECOND)}`)
  const overlap = agentRows ? elapsed(intersect(agentRows[0].intervals, agentRows[1].intervals)) : 0
  if (overlap > 0) agentTime?.push(`${overlap < MINUTE ? '<1 min' : formatHours(overlap / SECOND)} overlap`)
  return (
    <Body readOnly={p.readOnly} testId="activity-details">
      <Header id={headingId} kind="Activity" title={project} range={formatRange(b.start, b.end, tz)} extra={b.active !== undefined ? `${formatDuration(b.active)} active` : undefined} />
      {agentTime && <p className="text-xs text-muted-foreground tabular-nums" title="The active total counts overlap once and also includes counted time between agent turns.">{agentTime.join(' · ')}</p>}
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs">
        {!!b.checkoutRoots?.length && (
          <>
            <dt className="text-muted-foreground">{b.checkoutRoots.length === 1 ? 'Checkout' : 'Checkouts'}</dt>
            <dd className="break-all">{b.checkoutRoots.map((root) => <div key={root}>{root}</div>)}</dd>
          </>
        )}
        {branches.length > 0 && (
          <>
            <dt className="text-muted-foreground">{branches.length === 1 ? 'Branch' : 'Branches'}</dt>
            <dd className="break-words">{branches.join(', ')}</dd>
          </>
        )}
        {b.key || !b.maps?.length ? (
          <>
            <dt className="text-muted-foreground">Maps to</dt>
            <dd>{keyLabel(b.key, p.catalog)}</dd>
          </>
        ) : (
          <>
            <dt className="text-muted-foreground">Split between</dt>
            <dd>{listText(b.maps.map((k) => keyLabel(k, p.catalog)))}</dd>
          </>
        )}
      </dl>
      <ConflictLine block={b} day={p.day} />
      {commits.length > 0 && (
        <Section title="Commits">
          <ul className="flex flex-col gap-1">
            {commits.slice(-COMMIT_CAP).map((c) => {
              const m = c.ref as CommitMarker
              const at = formatClockAt(c.start, tz)
              // A long subject truncates; the sha and the time stay whole.
              return (
                <li key={c.id} className="flex min-w-0 gap-1.5 text-xs" title={`${m.subject} · ${at}`}>
                  <code className="shrink-0 font-mono">{m.sha.slice(0, 7)}</code>
                  <span className="min-w-0 flex-1 truncate">{m.subject}</span>
                  <span className="shrink-0 text-muted-foreground tabular-nums">{at}</span>
                </li>
              )
            })}
          </ul>
          {commits.length > COMMIT_CAP && <p className="text-xs text-muted-foreground">{commits.length - COMMIT_CAP} more</p>}
        </Section>
      )}
      <ClassifyAndCreate p={p} evidence={[b]} />
    </Body>
  )
}

/** A meeting: its title and range, the picker, "Remember this" and "Create entry". */
export function MeetingDetails(p: BlockDetailsProps) {
  const headingId = useHeadingId(p.headingId)
  const b = p.block
  return (
    <Body readOnly={p.readOnly} testId="meeting-details">
      <Header id={headingId} kind="Meeting" title={b.title} range={formatRange(b.start, b.end, p.day.timezone)} extra={formatDuration(b.end - b.start)} />
      {b.muted && <p className="text-xs text-muted-foreground">Not counted (declined, or shown as free).</p>}
      <ConflictLine block={b} day={p.day} />
      <ClassifyAndCreate p={p} evidence={[b]} />
    </Body>
  )
}

// ---------------------------------------------------------------------------------------------
// Gap marks

const MARK_ICONS: Record<GapMark['kind'], ReactNode> = {
  break: <CoffeeIcon aria-hidden className="size-4" />,
  personal: <UserIcon aria-hidden className="size-4" />,
  non_billable: <WalletIcon aria-hidden className="size-4" />,
  unknown_ack: <HelpCircleIcon aria-hidden className="size-4" />,
}

/** A marked gap: its kind and range, and "Remove mark". */
export function GapMarkDetails(p: BlockDetailsProps) {
  const headingId = useHeadingId(p.headingId)
  const mark = p.block.ref as GapMark
  const b = p.block
  return (
    <Body readOnly={p.readOnly} testId="gapmark-details">
      <Header id={headingId} kind="Marked gap" title={gapMarkText(mark.kind)} range={formatRange(b.start, b.end, p.day.timezone)} extra={formatDuration(b.end - b.start)} />
      <p className="flex items-center gap-1.5">
        {MARK_ICONS[mark.kind]} Marked as {gapMarkText(mark.kind).toLowerCase()}
      </p>
      <Button
        size="sm"
        variant="outline"
        className="self-start"
        isDisabled={p.readOnly}
        onPress={() => {
          p.close()
          void p.commands.unmarkGap(mark.gap_id)
        }}
      >
        Remove mark
      </Button>
    </Body>
  )
}

// ---------------------------------------------------------------------------------------------
// Several selected

/** Props of {@link SelectionDetails}. */
export interface SelectionDetailsProps {
  /** The selected block ids (`entry:…`, `proposal:…`, …), two or more. */
  selected: string[]
  day: DayModel
  entries: Entry[]
  commands: DayCommands
  readOnly: boolean
  close: () => void
  gridMinutes?: GridMinutes
  headingId?: string
}

/**
 * Several selected blocks: how many, the entries' count and total, Snap to grid and Delete for
 * the entries, Accept and Dismiss for the suggestions.
 */
export function SelectionDetails(p: SelectionDetailsProps) {
  const headingId = useHeadingId(p.headingId)
  const entryIds = p.selected.flatMap((id) => entryIdOf(id) ?? [])
  const proposalIds = p.selected.flatMap((id) => proposalIdOf(id) ?? [])
  const es = p.entries.filter((e) => entryIds.includes(e.id))
  const ids = es.map((e) => e.id)
  const total = es.reduce((n, e) => n + (parseInstant(e.end) - parseInstant(e.start)), 0)
  const grid = p.gridMinutes ?? p.day.settings.grid_minutes
  const ctx = snapContext(p.day, grid)
  const n = proposalIds.length
  const run = (f: () => Promise<unknown>) => () => {
    p.close()
    void f()
  }
  return (
    <Body readOnly={p.readOnly} testId="selection-details">
      <div>
        <h2 id={headingId} tabIndex={-1} data-block-heading className="font-heading text-sm font-semibold outline-none">
          {p.selected.length} selected
        </h2>
        <p className="text-muted-foreground" data-testid="selection-counts">
          {es.length} {es.length === 1 ? 'entry' : 'entries'}, {formatDuration(total)}
          {n > 0 && ` · ${n} ${n === 1 ? 'suggestion' : 'suggestions'}`}
        </p>
        {es.length > 0 && <p className="mt-1 text-xs text-muted-foreground">Arrow keys shift all selected entries by one grid step.</p>}
      </div>
      {es.length > 0 && (
        <div role="group" aria-label="Entry actions" className="flex flex-wrap gap-2">
          <Button size="sm" variant="outline" isDisabled={p.readOnly} onPress={() => void p.commands.snap(ids, grid, ctx)}>
            Snap to grid
          </Button>
          <Button size="sm" variant="destructive" isDisabled={p.readOnly} onPress={run(() => p.commands.remove(ids))}>
            Delete {es.length}
          </Button>
        </div>
      )}
      {n > 0 && (
        <div role="group" aria-label="Suggestion actions" className="flex flex-wrap gap-2">
          <Button size="sm" isDisabled={p.readOnly} onPress={run(() => p.commands.accept(proposalIds))}>
            Accept {n}
          </Button>
          <Button size="sm" variant="outline" isDisabled={p.readOnly} onPress={run(() => p.commands.dismiss(proposalIds))}>
            Dismiss {n}
          </Button>
        </div>
      )}
    </Body>
  )
}
