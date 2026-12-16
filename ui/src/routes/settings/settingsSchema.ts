// The Settings screen's field table (PLAN.md Appendix B) and the client-side validation that mirrors
// internal/model.Settings.Validate. The server is the authority; this only saves a round trip.
import type { Settings } from '@/api/types'
import { clockText, clockValue, clockValueText, isAmbiguousClock, parseClockText } from '@/lib/time'

/** How a field is edited. */
export type FieldKind = 'enum' | 'bool' | 'int' | 'float' | 'duration' | 'text' | 'time' | 'emails'

/** One editable setting (work hours have their own editor). */
export interface FieldDef {
  /** The dotted setting key, as in settings.changed. */
  key: string
  label: string
  group: string
  kind: FieldKind
  /** One line of help. */
  help: string
  /** The allowed range or options, shown beside the field. */
  range: string
  options?: readonly string[]
  /** Display text of options whose stored value reads poorly (the value is still what is saved). */
  optionLabels?: Readonly<Record<string, string>>
  /** Numbers; durations in seconds. */
  min?: number
  max?: number
}

/** The field groups in display order. */
export const GROUPS = ['Grid and inference', 'Work week', 'Descriptions and identity', 'Privacy', 'Sources', 'Updates', 'Server and backups'] as const

const D = 60
const H = 3600

/** Every Appendix B key except work_hours, in display order. */
export const FIELDS: readonly FieldDef[] = [
  { key: 'grid_minutes', label: 'Grid', group: 'Grid and inference', kind: 'enum', options: ['5', '6', '10', '15', '30', '60'], help: 'Snap grid in minutes.', range: '5, 6, 10, 15, 30 or 60' },
  { key: 'min_cell_fill', label: 'Minimum cell fill', group: 'Grid and inference', kind: 'float', min: 0.1, max: 1, help: 'Fraction of a cell the winner must cover.', range: '0.1 to 1' },
  { key: 'lead_in', label: 'Lead-in', group: 'Grid and inference', kind: 'duration', min: 0, max: 10 * D, help: 'Time before a prompt counted as engaged.', range: '0 to 10m' },
  { key: 'tail_after_stop', label: 'Tail after stop', group: 'Grid and inference', kind: 'duration', min: 0, max: 15 * D, help: 'Time after Stop counted as engaged.', range: '0 to 15m' },
  { key: 'idle_threshold', label: 'Idle threshold', group: 'Grid and inference', kind: 'duration', min: 2 * D, max: 60 * D, help: 'Gaps shorter than this between turns are bridged.', range: '2m to 60m' },
  { key: 'max_unattended_turn', label: 'Longest unattended turn', group: 'Grid and inference', kind: 'duration', min: 5 * D, max: 4 * H, help: 'Limits turns without continuous activity through a recorded end, and all headless turns.', range: '5m to 4h' },
  { key: 'parallel_attribution', label: 'Parallel sessions', group: 'Grid and inference', kind: 'enum', options: ['last_prompt', 'split_even', 'longest'], help: 'Who gets overlapping coding-agent time (Claude, Codex).', range: 'last_prompt, split_even or longest' },
  { key: 'conflicts.prefer_client', label: 'Client work takes precedence over internal work', group: 'Grid and inference', kind: 'bool',
    help: 'After entries and gap marks, an internal meeting yields time to one client key when all internal claims match the meeting. A client meeting keeps its time when all coding shares one internal key. Other overlaps follow meeting precedence.', range: 'on or off' },
  // The stored values keep their Claude names (docs/CODEX-PLAN.md §3.5); they apply to every agent.
  { key: 'meeting_precedence', label: 'Meeting precedence', group: 'Grid and inference', kind: 'enum', options: ['meeting_over_claude', 'claude_over_meeting', 'conflict'],
    optionLabels: { meeting_over_claude: 'Meeting over agent', claude_over_meeting: 'Agent over meeting' }, help: 'What wins when a meeting overlaps coding-agent time (Claude, Codex).', range: 'meeting over agent, agent over meeting or conflict' },
  { key: 'count_tentative', label: 'Count tentative meetings', group: 'Grid and inference', kind: 'bool', help: 'Tentative meetings count, with low confidence.', range: 'on or off' },

  { key: 'weekly_goal_hours', label: 'Weekly goal (hours)', group: 'Work week', kind: 'float', min: 1, max: 168, help: 'The day view divides this target across days with work hours. Use 37.5 for 37 hours and 30 minutes.', range: '1 to 168' },
  { key: 'timezone', label: 'Time zone', group: 'Work week', kind: 'text', help: 'An IANA zone name, or "system" for the OS zone.', range: 'IANA name or system' },
  { key: 'review_time', label: 'Review time', group: 'Work week', kind: 'time', help: 'Local time the day becomes ready for review.', range: '12:00 am to 11:59 pm' },

  { key: 'ticket_regex', label: 'Ticket pattern', group: 'Descriptions and identity', kind: 'text', help: 'Regex that extracts ticket ids from branch names.', range: 'a regular expression' },
  { key: 'identity.emails', label: 'Your emails', group: 'Descriptions and identity', kind: 'emails', help: "Extra emails for git --author and calendar RSVP matching, one per line. Each repo's git user.email is added automatically.", range: 'one email per line' },
  { key: 'description_template', label: 'Description template', group: 'Descriptions and identity', kind: 'text', help: 'Template for proposal descriptions.', range: 'not empty' },

  { key: 'prompt_retention_days', label: 'Keep prompts and commands', group: 'Privacy', kind: 'int', min: -1, help: "Days to keep prompt and command text. 0 stores none; -1 keeps everything. Older text is purged; events stay.", range: '-1, 0 or more days' },

  { key: 'calendar_poll', label: 'Calendar poll interval', group: 'Sources', kind: 'duration', min: 5 * D, max: H, help: 'How often calendars are fetched.', range: '5m to 1h' },
  { key: 'git_scan', label: 'Git scan interval', group: 'Sources', kind: 'duration', min: 5 * D, max: H, help: 'How often repositories are scanned.', range: '5m to 1h' },

  { key: 'update.source', label: 'Update source', group: 'Updates', kind: 'text', help: 'Where releases come from: github://owner/repo, https://host/path/, file:///abs/dir, or off.', range: 'github://, https://, file:// or off' },
  { key: 'update.channel', label: 'Update channel', group: 'Updates', kind: 'enum', options: ['stable', 'beta'], help: 'Release channel.', range: 'stable or beta' },
  { key: 'update.check_interval', label: 'Check for updates every', group: 'Updates', kind: 'duration', min: H, max: 7 * 24 * H, help: 'How often the update source is checked.', range: '1h to 7d' },

  { key: 'server.preferred_port', label: 'Preferred port', group: 'Server and backups', kind: 'int', min: 1024, max: 65535, help: 'Port the daemon tries first on 127.0.0.1. Takes effect at the next start.', range: '1024 to 65535' },
  { key: 'backups.daily_keep', label: 'Daily backups to keep', group: 'Server and backups', kind: 'int', min: 1, max: 60, help: 'Older daily backups are deleted.', range: '1 to 60' },
]

/** The weekdays of work_hours, in display order. */
export const WEEKDAYS = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'] as const
export type Weekday = (typeof WEEKDAYS)[number]

/** One range of a work day, as typed. */
export interface RangeDraft {
  start: string
  end: string
}

/** The form state: one string per field, plus the work-hour ranges. */
export interface Draft {
  fields: Record<string, string>
  hours: Record<Weekday, RangeDraft[]>
}

function getPath(obj: unknown, key: string): unknown {
  let v = obj
  for (const part of key.split('.')) {
    if (typeof v !== 'object' || v === null) return undefined
    v = (v as Record<string, unknown>)[part]
  }
  return v
}

function setPath(obj: Record<string, unknown>, key: string, value: unknown): void {
  const parts = key.split('.')
  let o = obj
  for (const p of parts.slice(0, -1)) o = o[p] as Record<string, unknown>
  o[parts[parts.length - 1]] = value
}

/** Parses a settings duration ("2m", "1h30m", "90s", "7d") to seconds; null when invalid. */
export function parseDuration(s: string): number | null {
  const t = s.trim()
  if (/^\d+d$/.test(t)) return Number(t.slice(0, -1)) * 24 * H
  if (!/^(\d+(\.\d+)?(h|m|s))+$/.test(t)) return t === '0' ? 0 : null
  let total = 0
  for (const m of t.matchAll(/(\d+(?:\.\d+)?)(h|m|s)/g)) total += Number(m[1]) * { h: H, m: D, s: 1 }[m[2] as 'h' | 'm' | 's']
  return total
}

/** Formats seconds the way the server does: 2m, 1h30m, 24h, 90s. */
export function formatDuration(seconds: number): string {
  if (seconds === 0) return '0s'
  const h = Math.floor(seconds / H)
  const m = Math.floor((seconds % H) / D)
  const s = Math.round(seconds % D)
  return `${h ? `${h}h` : ''}${m ? `${m}m` : ''}${s ? `${s}s` : ''}`
}

/** A field's value as text, from the settings. */
export function fieldText(s: Settings, f: FieldDef): string {
  const v = getPath(s, f.key)
  if (f.kind === 'emails') return ((v as string[] | undefined) ?? []).join('\n')
  if (f.kind === 'time') return clockValueText(String(v ?? ''))
  return String(v ?? '')
}

/** The editable state for `s`. */
export function toDraft(s: Settings): Draft {
  const fields: Record<string, string> = {}
  for (const f of FIELDS) fields[f.key] = fieldText(s, f)
  const hours = {} as Record<Weekday, RangeDraft[]>
  for (const d of WEEKDAYS) hours[d] = s.work_hours[d].map((r) => ({ start: clockValueText(r.start), end: clockValueText(r.end) }))
  return { fields, hours }
}

/**
 * Minutes since midnight of a typed time (`9:30 am`, `9am`, or 24-hour `HH:MM`), or null. With
 * `end`, midnight is the end of the day (1440), typed as `12 am`, `00:00` or `24:00`; without it,
 * `24:00` is rejected. A time that reads either way (`5:30`) is rejected too: settings have no
 * current time to take am or pm from.
 */
export function clockMinutes(t: string, end = false): number | null {
  const min = parseClockText(t)
  if (min === null) return null
  if (end) return min === 0 ? 1440 : min
  return min === 1440 ? null : min
}

/** A typed time as the machine `HH:MM` the API stores (`24:00` for an end of day), or the text as it is when it does not parse. */
function clockMachine(t: string, end = false): string {
  const min = clockMinutes(t, end)
  return min === null ? t : clockValue(min)
}

function validTimeZone(z: string): boolean {
  if (z === 'system') return true
  if (z === '' || z === 'Local') return false
  try {
    new Intl.DateTimeFormat('en', { timeZone: z })
    return true
  } catch {
    return false
  }
}

function validUpdateSource(s: string): boolean {
  if (s === 'off') return true
  try {
    const u = new URL(s)
    if (u.protocol === 'github:') return s.replace(/^github:\/\//, '').replace(/^\/+|\/+$/g, '').split('/').filter(Boolean).length === 2
    if (u.protocol === 'https:') return u.host !== ''
    if (u.protocol === 'file:') return u.pathname !== '' && u.pathname !== '/'
  } catch {
    return false
  }
  return false
}

/** An error message for one field's text, or null when it is fine. */
export function validateField(f: FieldDef, text: string): string | null {
  const t = text.trim()
  switch (f.kind) {
    case 'bool':
      return null
    case 'enum':
      return f.options?.includes(t) ? null : `Choose one of ${f.range}.`
    case 'int':
    case 'float': {
      if (t === '' || !Number.isFinite(Number(t))) return 'Enter a number.'
      const n = Number(t)
      if (f.kind === 'int' && !Number.isInteger(n)) return 'Enter a whole number.'
      if ((f.min !== undefined && n < f.min) || (f.max !== undefined && n > f.max)) return `Must be ${f.range}.`
      return null
    }
    case 'duration': {
      const d = parseDuration(t)
      if (d === null) return 'Enter a duration such as 10m or 1h30m.'
      if ((f.min !== undefined && d < f.min) || (f.max !== undefined && d > f.max)) return `Must be ${f.range}.`
      return null
    }
    case 'time':
      if (isAmbiguousClock(t)) return 'Add am or pm, e.g. 5:30 pm.'
      return clockMinutes(t) === null ? 'Enter a time such as 5:30 pm.' : null
    case 'emails': {
      for (const line of text.split('\n').map((l) => l.trim()).filter(Boolean)) {
        if (!line.includes('@') || /\s/.test(line)) return `"${line}" is not an email address.`
      }
      return null
    }
    case 'text':
      break
  }
  switch (f.key) {
    case 'timezone':
      return validTimeZone(t) ? null : 'Unknown time zone; use an IANA name such as Europe/Berlin, or system.'
    case 'ticket_regex':
      try {
        new RegExp(t)
        return null
      } catch {
        return 'Not a valid regular expression.'
      }
    case 'description_template':
      return t === '' ? 'Must not be empty.' : null
    case 'update.source':
      return validUpdateSource(t) ? null : 'Use github://owner/repo, https://host/path/, file:///abs/dir, or off.'
  }
  return null
}

/** Errors for the work-hours ranges, by weekday. */
export function validateHours(hours: Draft['hours']): Partial<Record<Weekday, string>> {
  const out: Partial<Record<Weekday, string>> = {}
  for (const d of WEEKDAYS) {
    let prevEnd = -1
    for (const r of hours[d]) {
      const a = clockMinutes(r.start)
      const b = clockMinutes(r.end, true)
      if (isAmbiguousClock(r.start) || isAmbiguousClock(r.end)) out[d] = `${r.start}–${r.end}: add am or pm, e.g. 9:00 am.`
      else if (a === null || b === null) out[d] = `${r.start || '?'}–${r.end || '?'} is not a valid range. Enter times such as 9:00 am.`
      else if (a >= b) out[d] = `${clockText(a)}–${clockText(b)} is empty or reversed.`
      else if (a < prevEnd) out[d] = `Ranges overlap or are out of order at ${clockText(a)}.`
      else prevEnd = b
      if (out[d]) break
    }
  }
  return out
}

/** Every client-side error of a draft, keyed by setting key (work hours by "work_hours.<day>"). */
export function validateDraft(d: Draft): Record<string, string> {
  const errs: Record<string, string> = {}
  for (const f of FIELDS) {
    const e = validateField(f, d.fields[f.key] ?? '')
    if (e) errs[f.key] = e
  }
  for (const [day, e] of Object.entries(validateHours(d.hours))) errs[`work_hours.${day}`] = e
  return errs
}

/** The settings document for a draft that validates: `base` with every field replaced. */
export function draftToSettings(base: Settings, d: Draft): Settings {
  const out = structuredClone(base) as unknown as Record<string, unknown>
  for (const f of FIELDS) {
    const t = (d.fields[f.key] ?? '').trim()
    let v: unknown
    switch (f.kind) {
      case 'int':
      case 'float':
        v = Number(t)
        break
      case 'bool':
        v = t === 'true'
        break
      case 'emails':
        v = (d.fields[f.key] ?? '').split('\n').map((l) => l.trim()).filter(Boolean)
        break
      case 'enum':
        v = f.key === 'grid_minutes' ? Number(t) : t
        break
      case 'duration': {
        const s = parseDuration(t) ?? 0
        v = formatDuration(s)
        break
      }
      case 'time':
        v = clockMachine(t)
        break
      default:
        v = t
    }
    setPath(out, f.key, v)
  }
  const wh: Record<string, unknown> = {}
  for (const day of WEEKDAYS) wh[day] = d.hours[day].map((r) => ({ start: clockMachine(r.start.trim()), end: clockMachine(r.end.trim(), true) }))
  out.work_hours = wh
  return out as unknown as Settings
}

/** A partial settings document: only the changed keys, nested as the API expects. */
export type SettingsPatch = Record<string, unknown>

function setNested(obj: Record<string, unknown>, key: string, value: unknown): void {
  const parts = key.split('.')
  let o = obj
  for (const p of parts.slice(0, -1)) o = (o[p] ??= {}) as Record<string, unknown>
  o[parts[parts.length - 1]] = value
}

/** The keys of `d` that differ from `base`, as the body of PUT /api/settings (work hours by weekday). */
export function draftPatch(base: Settings, d: Draft): SettingsPatch {
  const next = draftToSettings(base, d)
  const patch: SettingsPatch = {}
  for (const f of FIELDS) {
    const nv = getPath(next, f.key)
    if (JSON.stringify(nv) !== JSON.stringify(getPath(base, f.key))) setNested(patch, f.key, nv)
  }
  const days: Record<string, unknown> = {}
  for (const day of WEEKDAYS) if (JSON.stringify(next.work_hours[day]) !== JSON.stringify(base.work_hours[day])) days[day] = next.work_hours[day]
  if (Object.keys(days).length > 0) patch.work_hours = days
  return patch
}

/** Whether the draft differs from the settings it was made from. */
export function isDirty(base: Settings, d: Draft): boolean {
  return Object.keys(draftPatch(base, d)).length > 0
}

/** Whether two texts of a field mean the same value (`6PM` and `6:00 pm` for a time). */
export function sameFieldValue(f: FieldDef, a: string, b: string): boolean {
  if (f.kind !== 'time') return a === b
  const x = clockMinutes(a)
  return x !== null ? x === clockMinutes(b) : a.trim() === b.trim()
}

/** The Appendix B defaults the "Reset" links restore (update.source is the build's default, so unset here). */
export const DEFAULT_TEXT: Readonly<Record<string, string>> = {
  grid_minutes: '15',
  min_cell_fill: '0.34',
  lead_in: '2m',
  tail_after_stop: '3m',
  idle_threshold: '10m',
  max_unattended_turn: '30m',
  parallel_attribution: 'last_prompt',
  meeting_precedence: 'meeting_over_claude',
  'conflicts.prefer_client': 'true',
  count_tentative: 'true',
  weekly_goal_hours: '40',
  timezone: 'system',
  review_time: '5:30 pm',
  ticket_regex: String.raw`[A-Z][A-Z0-9]+-\d+`,
  'identity.emails': '',
  description_template: '{repo} · {branch_ticket|branch} — {top_commit_subjects|top_paths}',
  prompt_retention_days: '90',
  calendar_poll: '10m',
  git_scan: '15m',
  'update.channel': 'stable',
  'update.check_interval': '24h',
  'server.preferred_port': '47615',
  'backups.daily_keep': '7',
}

/** Maps a server validation message ("key: problem") or error location ("body.key") to a setting key. */
export function keyOfServerError(location: string | undefined, message: string): string | null {
  const fromLoc = location?.replace(/^body\./, '')
  const known = (k: string | undefined) => (k && (FIELDS.some((f) => f.key === k) || k === 'work_hours') ? k : null)
  return known(fromLoc) ?? known(message.split(':')[0])
}
