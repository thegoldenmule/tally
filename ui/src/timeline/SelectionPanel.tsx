// The selection panel, under the timeline across the page's full width (PLAN.md §8.2):
// project/task picker, description, billable, start/end inputs (the WCAG 2.5.7 non-drag
// alternative), the evidence list and "Remember this"; with nothing selected, the day summary
// and the conflicts drawer. Its sections sit in columns: one column under 48rem of panel width,
// two from there and three from 64rem (container queries on the panel, so the layout follows the
// panel's own width, not the window's).
import { TriangleAlertIcon } from 'lucide-react'
import { useId, useMemo, useState, type ReactNode, type RefObject } from 'react'
import type { CommitMarker, DayModel, Entry, Proposal, RuleBody } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'
import { parseInstant, type Instant } from '@/lib/intervals'
import { formatClockAt, formatDuration, formatRange } from '@/lib/time'
import type { DayCommands } from './commands'
import { entryInterval } from './entryOps'
import { evidenceFor, evidenceItems, proposalEvidence, withTurns } from './evidence'
import { DescriptionField, EvidenceList, ProjectPicker, RememberThis, TimeField, type OnRemember } from './fields'
import { entryIdOf, findBlock, keyLabel, type Catalog, type TLBlock, type TLLane } from './model'
import { RememberThisDialog } from './RememberThisDialog'
import { selectedOf, type SelectionState } from './selection'

/** Props of {@link SelectionPanel}. */
export interface SelectionPanelProps {
  day: DayModel
  entries: Entry[]
  lanes: TLLane[]
  catalog: Catalog
  selection: SelectionState
  commands: DayCommands
  readOnly: boolean
  /** Focused after a create so the user can pick a project straight away. */
  pickerRef: RefObject<HTMLButtonElement | null>
  /** Rendered when nothing is selected (WP L puts the conflicts drawer here). */
  emptySlot?: ReactNode
  /** Receives the panel element (the day view's "Details below" cue and focus reveal use it). */
  onPanel?: (el: HTMLElement | null) => void
  /** A min-height (px) that keeps the page from jumping when the panel gets shorter. */
  minHeight?: number
}

/** The selection panel. */
export function SelectionPanel({ onPanel, minHeight, ...p }: SelectionPanelProps) {
  const sel = p.selection.selected
  const block = sel.length === 1 ? findBlock(p.lanes, sel[0]) : undefined
  // The dialog lives here, above the selection, with a snapshot of the rule: a live refetch that
  // replaces or deselects the block must not close it mid-edit.
  const [remembering, setRemembering] = useState<RuleBody | null>(null)
  return (
    <aside ref={onPanel} aria-label="Selection" className="@container flex-1 scroll-mt-4 border-t-2 border-foreground/20 bg-background p-4 text-sm" style={minHeight === undefined ? undefined : { minHeight }} data-testid="selection-panel">
      {sel.length > 1 ? (
        <MultiPanel {...p} />
      ) : block?.kind === 'entry' ? (
        <EntryPanel key={block.id} {...p} block={block} onRemember={setRemembering} />
      ) : block ? (
        <EvidencePanel key={block.id} {...p} block={block} onRemember={setRemembering} />
      ) : (
        <DaySummary {...p} />
      )}
      {remembering && <RememberThisDialog rule={remembering} catalog={p.catalog} onClose={() => setRemembering(null)} />}
    </aside>
  )
}

/** The panel's heading; "Details below" moves focus to it. */
function Heading({ children }: { children: ReactNode }) {
  return (
    <h2 tabIndex={-1} data-panel-heading className="font-heading text-sm font-semibold outline-none">
      {children}
    </h2>
  )
}

/** The panel's grid: one column, two from 48rem of panel width, three from 64rem. */
function Columns({ children }: { children: ReactNode }) {
  return (
    <div className="grid grid-cols-1 items-start gap-x-8 gap-y-4 @3xl:grid-cols-2 @5xl:grid-cols-3" data-testid="panel-columns">
      {children}
    </div>
  )
}

/** One cell of {@link Columns}: a column of fields. */
function Column({ children }: { children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-4" data-testid="panel-column">
      {children}
    </div>
  )
}

function EntryPanel(p: SelectionPanelProps & { block: TLBlock; onRemember: OnRemember }) {
  const tz = p.day.timezone
  const entry = p.entries.find((e) => e.id === entryIdOf(p.block.id))
  const [rangeError, setRangeError] = useState<string>()
  if (!entry) return null
  const range = entryInterval(entry)
  const evidence = evidenceFor(range, p.lanes, p.day, p.catalog)
  // A new entry the server has not confirmed yet (temporary id) is read-only here for that moment:
  // the panel is keyed by block id, so its fields are replaced when the server id arrives, and
  // text typed meanwhile would be lost. The status line says why. (Keys and gestures on the
  // timeline still act on it: commands.ts queues them and resolves the id.)
  const pending = entry.id.startsWith('tmp-')
  const disabled = p.readOnly || pending
  const commitTime = (edge: 'start' | 'end', t: Instant) => {
    const next = edge === 'start' ? { start: t, end: range.end } : { start: range.start, end: t }
    if (next.end <= next.start) {
      setRangeError('The end must be after the start.')
      return
    }
    setRangeError(undefined)
    void p.commands.setRange(entry.id, next, `Times set to ${formatRange(next.start, next.end, tz)}.`)
  }
  // Columns: what it is (project, description), when (billable, times), why (evidence, rule).
  // The DOM order is the tab order the panel always had.
  return (
    <Columns>
      <Column>
        <div>
          <Heading>Time entry</Heading>
          <p className="text-muted-foreground tabular-nums">
            {formatRange(range.start, range.end, tz)} · {formatDuration(range.end - range.start)}
          </p>
          {pending && (
            <p role="status" className="text-xs text-muted-foreground" data-testid="entry-saving">
              Still saving…
            </p>
          )}
        </div>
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
      </Column>
      <Column>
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
      </Column>
      <Column>
        <section aria-labelledby="evidence-h" className="flex flex-col gap-2">
          <h3 id="evidence-h" className="text-xs font-semibold">
            Evidence
          </h3>
          <EvidenceList items={evidenceItems(evidence)} />
        </section>
        <RememberThis
          evidence={evidence}
          projectId={entry.project_id}
          taskId={entry.task_id}
          repos={p.catalog.repos}
          readOnly={p.readOnly}
          onRemember={p.onRemember}
        />
      </Column>
    </Columns>
  )
}

function EvidencePanel(p: SelectionPanelProps & { block: TLBlock; onRemember: OnRemember }) {
  const b = p.block
  const tz = p.day.timezone
  const [projectId, setProjectId] = useState(b.key?.project_id)
  const [taskId, setTaskId] = useState(b.key?.task_id)
  const commitsId = useId()
  const evidence = b.kind === 'proposal' ? evidenceFor({ start: b.start, end: b.end }, p.lanes, p.day, p.catalog) : withTurns([b])
  const classify = b.kind === 'meeting' || b.kind === 'span' || b.kind === 'proposal'
  // Columns: what it is (and Accept / Dismiss), why (its evidence), and what it maps to.
  return (
    <Columns>
      <Column>
        <div>
          <Heading>{b.roleDescription[0].toUpperCase() + b.roleDescription.slice(1)}</Heading>
          <p className="mt-1">{b.title}</p>
          <p className="text-muted-foreground tabular-nums">
            {formatRange(b.start, b.end, tz)} · {b.active !== undefined ? `${formatDuration(b.active)} active` : formatDuration(b.end - b.start)}
          </p>
          {b.conflictIds.length > 0 && (
            <p className="mt-1 flex items-center gap-1 text-conflict">
              <TriangleAlertIcon aria-hidden className="size-4" /> In conflict
            </p>
          )}
        </div>
        {b.kind === 'proposal' && (
          <>
            <p>
              Maps to <strong>{keyLabel(b.key, p.catalog)}</strong> with {(b.ref as Proposal).confidence} confidence.
            </p>
            <div className="flex gap-2">
              <Button size="sm" isDisabled={p.readOnly} onPress={() => void p.commands.accept([(b.ref as Proposal).id])}>
                Accept
              </Button>
              <Button size="sm" variant="outline" isDisabled={p.readOnly} onPress={() => void p.commands.dismiss([(b.ref as Proposal).id])}>
                Dismiss
              </Button>
            </div>
          </>
        )}
        {b.kind === 'gap' && (
          <Button
            size="sm"
            className="self-start"
            isDisabled={p.readOnly}
            onPress={() => void p.commands.create({ start: b.start, end: b.end })}
          >
            Fill with a new entry
          </Button>
        )}
      </Column>
      {(b.kind === 'proposal' || b.kind === 'span') && (
        <Column>
          {b.kind === 'proposal' && (
            <section aria-labelledby="evidence-h" className="flex flex-col gap-2">
              <h3 id="evidence-h" className="text-xs font-semibold">
                Why this suggestion
              </h3>
              <EvidenceList items={proposalEvidence(b.ref as Proposal, p.day)} />
            </section>
          )}
          {b.kind === 'span' && (
            <section aria-labelledby="evidence-h" className="flex flex-col gap-2">
              <h3 id="evidence-h" className="text-xs font-semibold">
                Turns
              </h3>
              <EvidenceList items={evidenceItems(evidence, b)} />
            </section>
          )}
          {b.kind === 'span' && !!b.commits?.length && (
            <section aria-labelledby={commitsId} className="flex flex-col gap-2">
              <h3 id={commitsId} className="text-xs font-semibold">
                Commits
              </h3>
              <ul className="flex flex-col gap-1.5">
                {b.commits.map((c) => (
                  <li key={c.id} className="rounded-md border px-2 py-1">
                    <span className="block">
                      <code className="font-mono text-xs">{(c.ref as CommitMarker).sha.slice(0, 7)}</code> {(c.ref as CommitMarker).subject}
                    </span>
                    <span className="block text-xs text-muted-foreground tabular-nums">{formatClockAt(c.start, tz)}</span>
                  </li>
                ))}
              </ul>
            </section>
          )}
        </Column>
      )}
      {classify && (
        <Column>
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
          <RememberThis
            evidence={b.kind === 'span' ? [b] : evidence}
            projectId={projectId}
            taskId={taskId}
            repos={p.catalog.repos}
            readOnly={p.readOnly}
            onRemember={p.onRemember}
          />
        </Column>
      )}
    </Columns>
  )
}

function MultiPanel(p: SelectionPanelProps) {
  const ids = selectedOf(p.selection, 'entry:')
  const es = p.entries.filter((e) => ids.includes(e.id))
  const total = es.reduce((n, e) => n + (parseInstant(e.end) - parseInstant(e.start)), 0)
  const ctx = { tz: p.day.timezone, gridMinutes: p.day.settings.grid_minutes }
  return (
    <Columns>
      <Column>
        <div>
          <Heading>{p.selection.selected.length} selected</Heading>
          <p className="text-muted-foreground">
            {es.length} {es.length === 1 ? 'entry' : 'entries'}, {formatDuration(total)}
          </p>
          <p className="mt-2 text-xs text-muted-foreground">Arrow keys shift all selected entries by one grid step.</p>
        </div>
      </Column>
      <Column>
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="outline" isDisabled={p.readOnly || es.length === 0} onPress={() => void p.commands.snap(ids, ctx.gridMinutes, ctx)}>
            Snap to grid
          </Button>
          <Button size="sm" variant="destructive" isDisabled={p.readOnly || es.length === 0} onPress={() => void p.commands.remove(ids)}>
            Delete {es.length}
          </Button>
        </div>
      </Column>
    </Columns>
  )
}

/**
 * Nothing selected: the time by project beside the conflicts (one column under 48rem of panel
 * width). The conflict cards lay themselves out in a grid of their own.
 */
function DaySummary(p: SelectionPanelProps) {
  const totals = p.day.totals
  const rows = useMemo(
    () => totals.by_project.filter((r) => r.entry_seconds || r.proposed_seconds).sort((a, b) => b.entry_seconds - a.entry_seconds),
    [totals.by_project],
  )
  return (
    <div className="grid grid-cols-1 items-start gap-x-8 gap-y-4 @3xl:grid-cols-[minmax(16rem,22rem)_minmax(0,1fr)]" data-testid="panel-columns">
      <Column>
        <div>
          <Heading>Day summary</Heading>
          <p className="text-muted-foreground">Select a block to see its details and evidence.</p>
        </div>
        <table className="w-full text-left text-xs tabular-nums">
          <caption className="sr-only">Time by project</caption>
          <thead>
            <tr className="text-muted-foreground">
              <th scope="col" className="font-medium">
                Project
              </th>
              <th scope="col" className="text-right font-medium">
                Entries
              </th>
              <th scope="col" className="text-right font-medium">
                Suggested
              </th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.project_id ?? 'none'}>
                <td className="py-0.5">{keyLabel({ project_id: r.project_id, billable: false }, p.catalog)}</td>
                <td className="text-right">{formatDuration(r.entry_seconds * 1000)}</td>
                <td className="text-right">{formatDuration(r.proposed_seconds * 1000)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </Column>
      <Column>
        {!p.emptySlot && p.day.conflicts.length > 0 && (
          <section aria-labelledby="conflicts-h" className="flex flex-col gap-2">
            <h3 id="conflicts-h" className="flex items-center gap-1 text-xs font-semibold">
              <TriangleAlertIcon aria-hidden className="size-4 text-conflict" /> {p.day.conflicts.length} conflicts
            </h3>
            <ul className="flex flex-col gap-1">
              {p.day.conflicts.map((c) => (
                <li key={c.id} className="rounded-md border border-conflict px-2 py-1">
                  {c.detail ?? c.kind} · {formatRange(parseInstant(c.start), parseInstant(c.end), p.day.timezone)}
                </li>
              ))}
            </ul>
          </section>
        )}
        {p.emptySlot}
      </Column>
    </div>
  )
}
