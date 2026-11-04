// The add-calendar form (PLAN.md §7.3, §10.6): kind, name and secret, "Test" (a dry-run fetch through
// the egress allowlist) and "Save". A test that hits a redirect to another host lists that host; the
// user approves it explicitly before the source may use it.
import { useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { Label as AriaLabel, TextField } from 'react-aria-components'
import { api } from '@/api/client'
import { isPathQuery } from '@/api/queryKeys'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { toast } from '@/lib/toast'
import {
  emptyForm,
  KIND_LABELS,
  problemMessage,
  toBody,
  toggleHost,
  validateForm,
  type CalendarForm,
  type CalendarKind,
  type CalendarTestResult,
} from './model'

interface FieldProps {
  label: string
  value: string
  onChange: (v: string) => void
  error?: string
  type?: string
  description?: string
  placeholder?: string
}

/** A labelled text input with an inline error. */
export function TextInput({ label, value, onChange, error, type = 'text', description, placeholder }: FieldProps) {
  const descId = useId()
  return (
    <TextField value={value} onChange={onChange} isInvalid={!!error} type={type} className="flex flex-col gap-1">
      <AriaLabel className="text-sm font-medium">{label}</AriaLabel>
      <Input placeholder={placeholder} aria-describedby={description || error ? descId : undefined} autoComplete="off" />
      {(error || description) && (
        <span id={descId} className={error ? 'text-xs text-destructive' : 'text-xs text-muted-foreground'}>
          {error ?? description}
        </span>
      )}
    </TextField>
  )
}

const KINDS: CalendarKind[] = ['ics_url', 'ics_file', 'caldav']

/** The CalDAV-only private-address opt-in (CCR K-1, PLAN.md §10.6), off by default. */
export function AllowPrivateSwitch({ isSelected, onChange, isDisabled, label = 'Allow a private (LAN) address' }: {
  isSelected: boolean
  onChange: (on: boolean) => void
  isDisabled?: boolean
  label?: string
}) {
  return (
    <div className="flex flex-col gap-1">
      <Switch isSelected={isSelected} onChange={onChange} isDisabled={isDisabled} className="flex items-center gap-2 text-sm">
        {label}
      </Switch>
      <span className="text-xs text-muted-foreground">
        Only for a server you run at home or work whose name points to a local address; leave off otherwise.
      </span>
    </div>
  )
}

/** The add-calendar form. */
export function AddCalendar() {
  const qc = useQueryClient()
  const [form, setForm] = useState<CalendarForm>(emptyForm())
  const [errors, setErrors] = useState<ReturnType<typeof validateForm>>({})
  const [test, setTest] = useState<CalendarTestResult | null>(null)
  const [pending, setPending] = useState<'test' | 'save' | null>(null)
  const kindId = useId()

  const set = (patch: Partial<CalendarForm>) => {
    setForm((f) => ({ ...f, ...patch }))
    setErrors({})
    if (!('approvedHosts' in patch)) setTest(null) // a changed secret needs a new test
  }

  const check = () => {
    const errs = validateForm(form)
    setErrors(errs)
    return Object.keys(errs).length === 0
  }

  const runTest = async () => {
    if (!check()) return
    setPending('test')
    try {
      const { data, error } = await api.POST('/api/calendars/test', { body: toBody(form) })
      if (error || !data) toast(problemMessage(error, 'The test failed.'), 'error')
      else setTest(data)
    } finally {
      setPending(null)
    }
  }

  const save = async () => {
    if (!check()) return
    setPending('save')
    try {
      const { data, error } = await api.POST('/api/calendars', { body: toBody(form) })
      if (error || !data) {
        toast(problemMessage(error, 'Could not save the calendar.'), 'error')
        return
      }
      toast(`Added ${data.display_name}. It syncs in the background.`, 'success')
      setForm(emptyForm(form.kind))
      setTest(null)
      await qc.invalidateQueries({ predicate: isPathQuery('/api/calendars') })
    } finally {
      setPending(null)
    }
  }

  const needApproval = test?.hosts_needing_approval ?? []
  const unapproved = needApproval.filter((h) => !form.approvedHosts.includes(h))

  return (
    <form
      aria-label="Add a calendar"
      className="flex flex-col gap-3 rounded-lg border p-4"
      onSubmit={(e) => {
        e.preventDefault()
        void save()
      }}
    >
      <h3 className="font-medium">Add a calendar</h3>
      <div className="flex flex-col gap-1">
        <label htmlFor={kindId} className="text-sm font-medium">
          Kind
        </label>
        <select
          id={kindId}
          className="h-8 rounded-lg border border-input bg-transparent px-2 text-sm dark:bg-input/30"
          value={form.kind}
          onChange={(e) => set({ kind: e.target.value as CalendarKind })}
        >
          {KINDS.map((k) => (
            <option key={k} value={k}>
              {KIND_LABELS[k]}
            </option>
          ))}
        </select>
      </div>
      <TextInput label="Name" value={form.displayName} onChange={(v) => set({ displayName: v })} error={errors.displayName} />
      {form.kind === 'ics_file' ? (
        <TextInput label="File path" value={form.path} onChange={(v) => set({ path: v })} error={errors.path} placeholder="/Users/me/calendar.ics" />
      ) : (
        <TextInput
          label={form.kind === 'caldav' ? 'Server URL' : 'Calendar URL'}
          type="url"
          value={form.url}
          onChange={(v) => set({ url: v })}
          error={errors.url}
          description="Kept in the system keychain; never shown again or logged."
          placeholder={form.kind === 'caldav' ? 'https://caldav.icloud.com' : 'https://calendar.google.com/calendar/ical/…/basic.ics'}
        />
      )}
      {form.kind === 'caldav' && (
        <>
          <TextInput label="User name" value={form.username} onChange={(v) => set({ username: v })} error={errors.username} />
          <TextInput
            label="Password"
            type="password"
            value={form.password}
            onChange={(v) => set({ password: v })}
            error={errors.password}
            description="Use an app-specific password (iCloud, Fastmail)."
          />
          <AllowPrivateSwitch isSelected={form.allowPrivate} onChange={(on) => set({ allowPrivate: on })} />
        </>
      )}

      {needApproval.length > 0 && (
        <fieldset className="flex flex-col gap-2 rounded-md border border-amber-500/50 p-3">
          <legend className="px-1 text-sm font-medium">Redirect hosts</legend>
          <p className="text-sm text-muted-foreground">
            The server redirects to other hosts. tally only connects to hosts you approve for this calendar.
          </p>
          {needApproval.map((h) => (
            <Checkbox
              key={h}
              isSelected={form.approvedHosts.includes(h)}
              onChange={(on) => set({ approvedHosts: toggleHost(form.approvedHosts, h, on) })}
              className="flex items-center gap-2 text-sm"
            >
              Approve {h}
            </Checkbox>
          ))}
        </fieldset>
      )}

      <div role="status" aria-live="polite" className="text-sm">
        {test &&
          (test.ok ? (
            <span className="text-emerald-700 dark:text-emerald-400">
              Test passed: {test.occurrences} {test.occurrences === 1 ? 'meeting' : 'meetings'} in the last 3 weeks and next 2 days.
            </span>
          ) : unapproved.length > 0 ? (
            <span>Approve the redirect hosts above, then test again.</span>
          ) : (
            <span className="text-destructive">Test failed: {test.error}</span>
          ))}
      </div>

      <div className="flex gap-2">
        <Button variant="outline" onPress={() => void runTest()} isDisabled={pending !== null}>
          {pending === 'test' ? 'Testing…' : 'Test'}
        </Button>
        <Button type="submit" isDisabled={pending !== null || unapproved.length > 0}>
          {pending === 'save' ? 'Saving…' : 'Save'}
        </Button>
      </div>
    </form>
  )
}
