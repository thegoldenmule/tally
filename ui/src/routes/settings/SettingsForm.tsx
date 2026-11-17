// The settings form: every Appendix B key, grouped, with its range, validated as you type and again
// by the server on save. Presentational: SettingsView feeds it the settings and the save callback.
import { useId, useState } from 'react'
import type { Settings } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import {
  DEFAULT_TEXT,
  FIELDS,
  GROUPS,
  WEEKDAYS,
  draftPatch,
  draftToSettings,
  isDirty,
  sameFieldValue,
  toDraft,
  validateDraft,
  type Draft,
  type SettingsPatch,
  type FieldDef,
  type Weekday,
} from './settingsSchema'

/** Field errors the server reported (setting key to message), or a general message. */
export interface SaveFailure {
  fields: Record<string, string>
  message?: string
}

/** Props of {@link SettingsForm}. */
export interface SettingsFormProps {
  settings: Settings
  /** Saves the changed keys; resolves to a failure to show, or undefined on success. */
  onSave: (patch: SettingsPatch) => Promise<SaveFailure | undefined>
}

const selectClass =
  'h-8 w-full rounded-lg border border-input bg-transparent px-2 text-sm outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 aria-invalid:border-destructive dark:bg-input/30'

const DAY_LABEL: Record<Weekday, string> = { mon: 'Monday', tue: 'Tuesday', wed: 'Wednesday', thu: 'Thursday', fri: 'Friday', sat: 'Saturday', sun: 'Sunday' }

function FieldRow({
  def,
  value,
  error,
  onChange,
}: {
  def: FieldDef
  value: string
  error?: string
  onChange: (v: string) => void
}) {
  const id = useId()
  const hintId = `${id}-hint`
  const errId = `${id}-err`
  const describedBy = error ? `${hintId} ${errId}` : hintId
  const reset = DEFAULT_TEXT[def.key]
  let control
  if (def.kind === 'bool') {
    control = (
      <Switch isSelected={value === 'true'} onChange={(on) => onChange(String(on))} aria-label={def.label} aria-describedby={describedBy} />
    )
  } else if (def.kind === 'enum') {
    control = (
      <select id={id} className={selectClass} value={value} aria-invalid={error ? true : undefined} aria-describedby={describedBy} onChange={(e) => onChange(e.target.value)}>
        {def.options?.map((o) => (
          <option key={o} value={o}>
            {def.optionLabels?.[o] ?? o}
          </option>
        ))}
      </select>
    )
  } else if (def.kind === 'emails') {
    control = <Textarea id={id} rows={3} value={value} aria-invalid={error ? true : undefined} aria-describedby={describedBy} onChange={(e) => onChange(e.target.value)} />
  } else {
    control = (
      <Input
        id={id}
        value={value}
        inputMode={def.kind === 'int' || def.kind === 'float' ? 'decimal' : undefined}
        placeholder={def.kind === 'time' ? 'e.g. 5:30 pm' : undefined}
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy}
        onChange={(e) => onChange(e.target.value)}
      />
    )
  }
  return (
    <div className="grid gap-1 py-2 sm:grid-cols-[14rem_1fr] sm:gap-x-4" data-setting={def.key}>
      <label htmlFor={def.kind === 'bool' ? undefined : id} className="pt-1.5 text-sm font-medium">
        {def.label}
      </label>
      <div className="flex flex-col gap-1">
        <div className="flex items-center gap-2">
          <div className={def.kind === 'bool' ? '' : 'w-full max-w-md'}>{control}</div>
          {reset !== undefined && !sameFieldValue(def, value, reset) && (
            <Button size="xs" variant="ghost" onPress={() => onChange(reset)} aria-label={`Reset ${def.label} to its default`}>
              Reset
            </Button>
          )}
        </div>
        <p id={hintId} className="text-xs text-muted-foreground">
          {def.help} <span className="whitespace-nowrap">Range: {def.range}.</span>
        </p>
        {error && (
          <p id={errId} role="alert" className="text-xs font-medium text-destructive">
            {error}
          </p>
        )}
      </div>
    </div>
  )
}

function WorkHours({ draft, errors, onChange }: { draft: Draft; errors: Record<string, string>; onChange: (h: Draft['hours']) => void }) {
  const set = (day: Weekday, i: number, part: 'start' | 'end', v: string) =>
    onChange({ ...draft.hours, [day]: draft.hours[day].map((r, j) => (j === i ? { ...r, [part]: v } : r)) })
  return (
    <div className="py-2" data-setting="work_hours">
      <h3 className="text-sm font-medium">Work hours</h3>
      <p className="text-xs text-muted-foreground">Local ranges per weekday. A day without ranges is not a work day, and gaps are only reported inside work hours.</p>
      <ul className="mt-2 flex flex-col gap-2">
        {WEEKDAYS.map((day) => (
          <li key={day} className="grid gap-1 sm:grid-cols-[8rem_1fr] sm:items-start" data-day={day}>
            <span className="pt-1.5 text-sm">{DAY_LABEL[day]}</span>
            <div className="flex flex-col gap-1">
              <div className="flex flex-wrap items-center gap-2">
                {draft.hours[day].length === 0 && <span className="text-sm text-muted-foreground">Not a work day</span>}
                {draft.hours[day].map((r, i) => (
                  <span key={i} className="flex items-center gap-1">
                    <Input className="w-24" placeholder="9:00 am" aria-label={`${DAY_LABEL[day]} range ${i + 1} start`} value={r.start} onChange={(e) => set(day, i, 'start', e.target.value)} />
                    <span aria-hidden>to</span>
                    <Input className="w-24" placeholder="5:00 pm" aria-label={`${DAY_LABEL[day]} range ${i + 1} end`} value={r.end} onChange={(e) => set(day, i, 'end', e.target.value)} />
                    <Button
                      size="xs"
                      variant="ghost"
                      aria-label={`Remove ${DAY_LABEL[day]} range ${i + 1}`}
                      onPress={() => onChange({ ...draft.hours, [day]: draft.hours[day].filter((_, j) => j !== i) })}
                    >
                      Remove
                    </Button>
                  </span>
                ))}
                <Button
                  size="xs"
                  variant="outline"
                  aria-label={`Add a ${DAY_LABEL[day]} range`}
                  onPress={() => onChange({ ...draft.hours, [day]: [...draft.hours[day], { start: '9:00 am', end: '5:00 pm' }] })}
                >
                  Add range
                </Button>
              </div>
              {errors[`work_hours.${day}`] && (
                <p role="alert" className="text-xs font-medium text-destructive">
                  {errors[`work_hours.${day}`]}
                </p>
              )}
            </div>
          </li>
        ))}
      </ul>
    </div>
  )
}

/** The settings form. */
export function SettingsForm({ settings, onSave }: SettingsFormProps) {
  const [draft, setDraft] = useState<Draft>(() => toDraft(settings))
  const [saving, setSaving] = useState(false)
  const [failure, setFailure] = useState<SaveFailure | undefined>()
  const [saved, setSaved] = useState(false)
  // Restart from new server data when the user has no unsaved edits (another tab saved).
  const [seen, setSeen] = useState(settings)
  if (seen !== settings) {
    setSeen(settings)
    if (!isDirty(seen, draft)) setDraft(toDraft(settings))
  }

  const client = validateDraft(draft)
  const errors = { ...client, ...(failure?.fields ?? {}) }
  const invalid = Object.keys(client).length > 0
  // A field with an error counts as changed, so Discard can always restore the saved values.
  const dirty = invalid || isDirty(settings, draft)

  const edit = (next: Draft) => {
    setDraft(next)
    setFailure(undefined)
    setSaved(false)
  }
  const save = async () => {
    if (invalid || saving) return
    setSaving(true)
    setSaved(false)
    try {
      const sent = draft
      const f = await onSave(draftPatch(settings, sent))
      setFailure(f)
      setSaved(f === undefined)
      // Show what was saved in its usual form (`6PM` becomes `6:00 pm`), unless edited meanwhile.
      if (f === undefined) setDraft((cur) => (cur === sent ? toDraft(draftToSettings(settings, sent)) : cur))
    } finally {
      setSaving(false)
    }
  }

  return (
    <form
      className="flex flex-col gap-8"
      noValidate
      onSubmit={(e) => {
        e.preventDefault()
        void save()
      }}
    >
      {GROUPS.map((group) => (
        <section key={group} aria-labelledby={`g-${group.replaceAll(' ', '-')}`} className="rounded-xl border p-4">
          <h2 id={`g-${group.replaceAll(' ', '-')}`} className="font-heading text-base font-semibold">
            {group}
          </h2>
          <div className="mt-2 divide-y">
            {FIELDS.filter((f) => f.group === group).map((def) => (
              <FieldRow
                key={def.key}
                def={def}
                value={draft.fields[def.key] ?? ''}
                error={errors[def.key]}
                onChange={(v) => edit({ ...draft, fields: { ...draft.fields, [def.key]: v } })}
              />
            ))}
            {group === 'Work week' && <WorkHours draft={draft} errors={errors} onChange={(hours) => edit({ ...draft, hours })} />}
          </div>
        </section>
      ))}
      <div className="sticky bottom-0 flex flex-wrap items-center gap-3 border-t bg-background py-3">
        <Button type="submit" isDisabled={!dirty || invalid || saving}>
          {saving ? 'Saving…' : 'Save settings'}
        </Button>
        <Button variant="outline" isDisabled={!dirty || saving} onPress={() => edit(toDraft(settings))}>
          Discard changes
        </Button>
        <span role="status" className="text-sm text-muted-foreground">
          {saved && !dirty ? 'Saved.' : invalid ? 'Fix the highlighted fields to save.' : dirty ? 'Unsaved changes.' : ''}
        </span>
        {failure?.message && (
          <span role="alert" className="text-sm font-medium text-destructive">
            {failure.message}
          </span>
        )}
      </div>
    </form>
  )
}
