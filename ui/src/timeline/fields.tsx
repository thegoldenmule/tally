// The editing and evidence controls shared by the selection panel and the block popovers: the
// typed time field (the WCAG 2.5.7 non-drag alternative), the description field, the
// project/task picker, the evidence list and "Remember this". None depends on where it is shown:
// ids come from useId, so two instances can coexist on a page.
import { BookmarkPlusIcon } from 'lucide-react'
import { useId, useState, type RefObject } from 'react'
import type { RuleBody } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import type { Instant } from '@/lib/intervals'
import { clockValue, formatClock, formatInputTime, fromWallClock, isAmbiguousClock, parseClockText, wallClockCandidates, zoneAbbrev } from '@/lib/time'
import { ruleFrom, type EvidenceItem } from './evidence'
import type { Catalog, TLBlock } from './model'
import type { RepoRef } from './projectLanes'

/** Opens the "Remember this" dialog with a snapshot of the suggested rule. */
export type OnRemember = (rule: RuleBody) => void

/** One reading of a typed time: its `HH:MM`, its instant, and whether it fits the other field. */
interface Reading {
  value: string
  at: Instant
  ok?: boolean
  error?: string
}

/** Props of {@link TimeField}. */
export interface TimeFieldProps {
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
}

/**
 * A typed time field (the WCAG 2.5.7 alternative to dragging). Shows and pre-fills `9:00 am`;
 * accepts 12-hour times (`9am`, `9:30 pm`, `9:30p`) and 24-hour times (`09:30`, `13:30`); `2:30`
 * without am/pm takes the reading that fits the other field, else the one nearer the current time. The end field also takes
 * the end of the day, shown as `12:00 am` and typed as `12 am`, `00:00` or `24:00`. On a fall-back
 * day a wall time that occurs twice gets a zone choice (`CDT` / `CST`), so either occurrence can be
 * targeted. The parent keys the field by its value, so a server change resets the draft.
 */
export function TimeField({ label, t, date, tz, endOfDay, invalid, accepts, onCommit, disabled }: TimeFieldProps) {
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

/** Props of {@link DescriptionField}. */
export interface DescriptionFieldProps {
  value: string
  disabled: boolean
  onCommit: (v: string) => void
}

/** An entry's description, saved on blur when changed. The parent keys it by the server value. */
export function DescriptionField({ value, disabled, onCommit }: DescriptionFieldProps) {
  const id = useId()
  // Keyed by the server value, so a change from elsewhere resets the draft.
  const [desc, setDesc] = useState(value)
  return (
    <div className="flex flex-col gap-1">
      <label htmlFor={id} className="text-xs font-medium">
        Description
      </label>
      <Textarea
        id={id}
        value={desc}
        disabled={disabled}
        onChange={(e) => setDesc(e.target.value)}
        onBlur={() => desc !== value && onCommit(desc)}
      />
    </div>
  )
}

/** A list of evidence rows, or a note when there are none. */
export function EvidenceList({ items }: { items: EvidenceItem[] }) {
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

/** Props of {@link RememberThis}. */
export interface RememberThisProps {
  evidence: TLBlock[]
  projectId?: string
  taskId?: string
  repos?: readonly RepoRef[]
  readOnly: boolean
  onRemember: OnRemember
}

/**
 * "Remember this": offers a rule built from the evidence (see ruleFrom) for the chosen project,
 * or says why it cannot.
 */
export function RememberThis({ evidence, projectId, taskId, repos, readOnly, onRemember }: RememberThisProps) {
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

/** Props of {@link ProjectPicker}. */
export interface ProjectPickerProps {
  catalog: Catalog
  projectId?: string
  taskId?: string
  onChange: (projectId: string, taskId?: string) => void
  disabled: boolean
  /** Receives the project trigger, so a caller can focus it (e.g. after a create). */
  pickerRef?: RefObject<HTMLButtonElement | null>
}

/** The project select and, once a project with tasks is chosen, the task select. */
export function ProjectPicker({ catalog, projectId, taskId, onChange, disabled, pickerRef }: ProjectPickerProps) {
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
