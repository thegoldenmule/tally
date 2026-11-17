// The selection panel, under the timeline across the page's full width (PLAN.md §8.2):
// project/task picker, description, billable, start/end inputs (the WCAG 2.5.7 non-drag
// alternative), the evidence list and "Remember this"; with nothing selected, the day summary
// and the conflicts drawer. Its sections sit in columns: one column under 48rem of panel width,
// two from there and three from 64rem (container queries on the panel, so the layout follows the
// panel's own width, not the window's).
import { BookmarkPlusIcon, TriangleAlertIcon } from 'lucide-react'
import { useId, useMemo, useState, type ReactNode, type RefObject } from 'react'
import type { CommitMarker, DayModel, Entry, Evidence, Proposal, RuleBody } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { overlaps, parseInstant, type Instant, type Interval } from '@/lib/intervals'
import { agentName } from '@/lib/agents'
import { clockValue, formatClock, formatClockAt, formatDuration, formatInputTime, formatRange, fromWallClock, isAmbiguousClock, parseClockText, wallClockCandidates, zoneAbbrev } from '@/lib/time'
import type { DayCommands } from './commands'
import { entryInterval } from './entryOps'
import { dayCommits, entryIdOf, findBlock, keyLabel, type Catalog, type TLBlock, type TLLane } from './model'
import { dirReach, isBroad } from './dirReach'
import { isWorktree, normPath, projectFolder, projectRoot, type RepoRef } from './projectLanes'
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

/** Opens the "Remember this" dialog with a snapshot of the suggested rule. */
type OnRemember = (rule: RuleBody) => void

/** The selection panel. */
export function SelectionPanel({ onPanel, minHeight, ...p }: SelectionPanelProps) {
  const sel = p.selection.selected
  const block = sel.length === 1 ? findBlock(p.lanes, sel[0]) : undefined
  // The dialog lives here, above the selection, with a snapshot of the rule: a live refetch that
  // replaces or deselects the block must not close it mid-edit.
  const [remembering, setRemembering] = useState<RuleBody | null>(null)
  return (
    <aside ref={onPanel} aria-label="Selection" className="@container flex-1 scroll-mt-4 border-t bg-background p-4 text-sm" style={minHeight === undefined ? undefined : { minHeight }} data-testid="selection-panel">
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

/**
 * A typed time field (the WCAG 2.5.7 alternative to dragging). Shows and pre-fills `9:00 am`;
 * accepts 12-hour times (`9am`, `9:30 pm`, `9:30p`) and 24-hour times (`09:30`, `13:30`); `2:30`
 * without am/pm takes the reading that fits the other field, else the one nearer the current time. The end field also takes
 * the end of the day, shown as `12:00 am` and typed as `12 am`, `00:00` or `24:00`. On a fall-back
 * day a wall time that occurs twice gets a zone choice (`CDT` / `CST`), so either occurrence can be
 * targeted. The parent keys the field by its value, so a server change resets the draft.
 */
/** One reading of a typed time: its `HH:MM`, its instant, and whether it fits the other field. */
interface Reading {
  value: string
  at: Instant
  ok?: boolean
  error?: string
}

function TimeField({
  label,
  t,
  date,
  tz,
  endOfDay,
  invalid,
  accepts,
  onCommit,
  disabled,
}: {
  label: string
  t: Instant
  date: string
  tz: string
  /** The day's end instant; when set, the end of the day is accepted and shown as `12:00 am`. */
  endOfDay?: Instant
  invalid?: string
  /** Whether an instant makes a valid range with the other field (picks between am and pm). */
  accepts: (t: Instant) => boolean
  onCommit: (t: Instant) => void
  disabled?: boolean
}) {
  const id = useId()
  const atEnd = endOfDay !== undefined && t === endOfDay
  const shown = atEnd ? '12:00 am' : formatClock(t, tz)
  const [text, setText] = useState(shown)
  const [error, setError] = useState<string>()
  // The typed text as an instant. A time without am/pm that reads either way (`2:30`) has two
  // readings: the one that makes a valid range with the other field wins, and between two such
  // (or two invalid ones) the one nearer the field's current time (`11:45` over `1:00 pm` is
  // 11:45 am). In the end field midnight is the end of the day (an end at the start of the day is
  // never valid), so `12 am` there means `24:00`.
  const resolve = (v: string, choice: number): Reading | undefined => {
    const minutes = isAmbiguousClock(v) ? (['am', 'pm'] as const).map((m) => parseClockText(v, m)) : [parseClockText(v)]
    const readings = minutes
      .filter((m): m is number => m !== null)
      .map((m): Reading => {
        const value = clockValue(endOfDay !== undefined && m === 0 ? 1440 : m)
        const cs = wallClockCandidates(date, value, tz)
        const at = cs[Math.min(choice, cs.length - 1)] ?? fromWallClock(date, value, tz)
        if (value === '24:00' && endOfDay === undefined) return { value, at, error: 'The end of the day is only allowed for the end.' }
        if (cs.length === 0) return { value, at, error: 'That time does not exist on this day (the clocks jump forward).' }
        return { value, at, ok: accepts(at) }
      })
    const nearest = (rs: Reading[]) => rs.reduce<Reading | undefined>((a, r) => (!a || Math.abs(r.at - t) < Math.abs(a.at - t) ? r : a), undefined)
    return nearest(readings.filter((r) => r.ok)) ?? nearest(readings)
  }
  const typed = resolve(text, 0)
  const candidates = typed && !typed.error ? wallClockCandidates(date, typed.value, tz) : []
  const initialPick = Math.max(0, wallClockCandidates(date, atEnd ? '24:00' : formatInputTime(t, tz), tz).indexOf(t))
  const [pick, setPick] = useState(initialPick)
  const commit = (choice = pick) => {
    const r = resolve(text, choice)
    if (!r) return setError('Enter a time such as 9:30 am.')
    if (r.error) return setError(r.error)
    setError(undefined)
    // Retyping the same time another way (`1 pm` over `1:00 pm`) changes nothing: no save, no undo step.
    if (r.at !== t) onCommit(r.at)
    else setText(shown)
  }
  const message = error ?? invalid
  return (
    <div className="flex flex-col gap-1">
      <label htmlFor={id} className="text-xs font-medium">
        {label}
      </label>
      <div className="flex gap-1">
        <input
          id={id}
          type="text"
          autoComplete="off"
          placeholder="e.g. 9:30 am"
          value={text}
          disabled={disabled}
          aria-invalid={!!message || undefined}
          aria-describedby={message ? `${id}-err` : undefined}
          onChange={(e) => {
            setText(e.target.value)
            setError(undefined)
          }}
          onBlur={() => commit()}
          onKeyDown={(e) => {
            if (e.key === 'Enter') commit()
          }}
          className="h-8 w-full min-w-0 rounded-lg border border-input bg-transparent px-2 tabular-nums outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 aria-invalid:border-destructive dark:bg-input/30"
        />
        {candidates.length > 1 && (
          <select
            aria-label={`${label} occurrence`}
            value={pick}
            disabled={disabled}
            onChange={(e) => {
              const n = Number(e.target.value)
              setPick(n)
              commit(n)
            }}
            className="h-8 rounded-lg border border-input bg-transparent px-1 text-xs dark:bg-input/30"
          >
            {candidates.map((c, n) => (
              <option key={c} value={n}>
                {zoneAbbrev(c, tz)}
              </option>
            ))}
          </select>
        )}
      </div>
      {message && (
        <span id={`${id}-err`} className="text-xs text-destructive">
          {message}
        </span>
      )}
    </div>
  )
}

function DescriptionField({ value, disabled, onCommit }: { value: string; disabled: boolean; onCommit: (v: string) => void }) {
  // Keyed by the server value, so a change from elsewhere resets the draft.
  const [desc, setDesc] = useState(value)
  return (
    <div className="flex flex-col gap-1">
      <label htmlFor="entry-description" className="text-xs font-medium">
        Description
      </label>
      <Textarea
        id="entry-description"
        value={desc}
        disabled={disabled}
        onChange={(e) => setDesc(e.target.value)}
        onBlur={() => desc !== value && onCommit(desc)}
      />
    </div>
  )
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

function EvidenceList({ items }: { items: { key: string; text: string; detail?: string }[] }) {
  if (items.length === 0) return <p className="text-muted-foreground">No evidence overlaps this block.</p>
  return (
    <ul aria-label="Evidence" className="flex flex-col gap-1.5">
      {items.map((i) => (
        <li key={i.key} className="rounded-md border px-2 py-1">
          <span className="block">{i.text}</span>
          {i.detail && <span className="block text-xs text-muted-foreground">{i.detail}</span>}
        </li>
      ))}
    </ul>
  )
}

function evidenceItems(blocks: TLBlock[], within?: Interval) {
  return blocks.map((b) => ({
    key: b.id,
    text: b.label,
    // A span's turn can run past it: say how much of it falls inside.
    detail: within ? `${formatDuration(Math.max(0, Math.min(b.end, within.end) - Math.max(b.start, within.start)))} in this bar` : undefined,
  }))
}

export function proposalEvidence(p: Proposal, day: DayModel) {
  // A turn's ref is "<session_id>/<prompt_id>"; its agent is that session's in the day's lanes.
  const agentOf = new Map(day.lanes.agents.flatMap((l) => l.blocks.map((b) => [b.session_id, b.agent] as const)))
  return p.evidence.map((e: Evidence, i) => ({
    key: `${e.ref}-${i}`,
    text: `${evidenceKind(e, agentOf)}: ${e.label ?? e.ref}`,
    detail: e.seconds ? formatDuration(e.seconds * 1000) : undefined,
  }))
}

function evidenceKind(e: Evidence, agentOf: ReadonlyMap<string, string>) {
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

function RememberThis({
  evidence,
  projectId,
  taskId,
  repos,
  readOnly,
  onRemember,
}: {
  evidence: TLBlock[]
  projectId?: string
  taskId?: string
  repos?: readonly RepoRef[]
  readOnly: boolean
  onRemember: OnRemember
}) {
  const rule = projectId ? ruleFrom(evidence, projectId, taskId, repos) : undefined
  const reason = !projectId ? 'Choose a project first.' : !rule ? 'No repo or meeting evidence to base a rule on.' : undefined
  return (
    <div className="flex flex-col gap-1">
      <Button variant="outline" size="sm" isDisabled={!!reason || readOnly} onPress={() => rule && onRemember(structuredClone(rule))}>
        <BookmarkPlusIcon aria-hidden />
        Remember this
      </Button>
      {reason && <span className="text-xs text-muted-foreground">{reason}</span>}
    </div>
  )
}

function ProjectPicker({
  catalog,
  projectId,
  taskId,
  onChange,
  disabled,
  pickerRef,
}: {
  catalog: Catalog
  projectId?: string
  taskId?: string
  onChange: (projectId: string, taskId?: string) => void
  disabled: boolean
  pickerRef?: RefObject<HTMLButtonElement | null>
}) {
  const projects = catalog.projects.filter((x) => !x.archived || x.id === projectId)
  const tasks = catalog.tasks.filter((t) => t.project_id === projectId && (!t.archived || t.id === taskId))
  return (
    <div className="flex flex-col gap-3">
      <Select
        className="w-full"
        placeholder="Choose a project"
        value={projectId ?? null}
        isDisabled={disabled}
        onChange={(k) => k && onChange(String(k), undefined)}
      >
        <Label>Project</Label>
        <SelectTrigger ref={pickerRef} className="mt-1" data-testid="project-picker">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {projects.map((x) => (
            <SelectItem key={x.id} id={x.id} textValue={x.name}>
              {x.name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {projectId && tasks.length > 0 && (
        <Select
          className="w-full"
          placeholder="No task"
          value={taskId ?? null}
          isDisabled={disabled}
          onChange={(k) => k && onChange(projectId, String(k))}
        >
          <Label>Task</Label>
          <SelectTrigger className="mt-1">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {tasks.map((t) => (
              <SelectItem key={t.id} id={t.id} textValue={t.name}>
                {t.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      )}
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
