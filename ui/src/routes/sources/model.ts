// Pure helpers of the Sources screen (PLAN.md §7.3, §8.1, §10.6): the add-calendar form, the
// redirect-host approval list and the sync status line. No React here, so Vitest covers it in node.
import type { components } from '@/api/schema'

type S = components['schemas']

export type CalendarSource = S['CalendarSource']
export type CalendarSourceBody = S['CalendarSourceBody']
export type CalendarTestResult = S['CalendarTestResult']
export type CalendarKind = CalendarSourceBody['kind']
export type Repo = S['Repo']

/** The add-calendar form's state. Secrets (url, password) never leave it except in the request. */
export interface CalendarForm {
  kind: CalendarKind
  displayName: string
  url: string
  path: string
  username: string
  password: string
  /** Redirect hosts the user approved (from a test's hosts_needing_approval). */
  approvedHosts: string[]
  /** CalDAV only: the server's own name may resolve to a LAN address (CCR K-1). Off by default. */
  allowPrivate: boolean
}

/** An empty form. */
export function emptyForm(kind: CalendarKind = 'ics_url'): CalendarForm {
  return { kind, displayName: '', url: '', path: '', username: '', password: '', approvedHosts: [], allowPrivate: false }
}

/** Human names of the source kinds. */
export const KIND_LABELS: Record<CalendarKind, string> = {
  ics_url: 'ICS URL',
  ics_file: 'Local .ics file',
  caldav: 'CalDAV',
}

/** Returns the form's problems keyed by field; empty when it can be sent. */
export function validateForm(f: CalendarForm): Partial<Record<keyof CalendarForm, string>> {
  const errs: Partial<Record<keyof CalendarForm, string>> = {}
  if (!f.displayName.trim()) errs.displayName = 'Enter a name.'
  if (f.kind === 'ics_file') {
    if (!f.path.trim()) errs.path = 'Enter the path of the .ics file.'
  } else {
    const u = f.url.trim().toLowerCase()
    if (!/^(https?|webcals?):\/\/[^/\s]+/.test(u)) errs.url = 'Enter an https:// or webcal:// address.'
    if (f.kind === 'caldav') {
      if (!f.username.trim()) errs.username = 'Enter the user name.'
      if (!f.password) errs.password = 'Enter the (app-specific) password.'
    }
  }
  return errs
}

/** The request body for addCalendar/testCalendar: only the fields the kind uses. */
export function toBody(f: CalendarForm): CalendarSourceBody {
  const body: CalendarSourceBody = { kind: f.kind, display_name: f.displayName.trim(), approved_hosts: [...f.approvedHosts] }
  if (f.kind === 'ics_file') body.path = f.path.trim()
  else body.url = f.url.trim()
  if (f.kind === 'caldav') {
    body.username = f.username.trim()
    body.password = f.password
    if (f.allowPrivate) body.allow_private = true
  }
  return body
}

/** Adds or removes a host (lower-cased, de-duplicated) in an approval list. */
export function toggleHost(hosts: readonly string[], host: string, approve: boolean): string[] {
  const h = host.trim().toLowerCase()
  const rest = hosts.filter((x) => x !== h)
  return approve && h ? [...rest, h].sort() : rest
}

/** One line describing a source's sync state. */
export function syncStatus(s: CalendarSource, now: Date = new Date()): string {
  if (s.last_error) return `Last sync failed: ${s.last_error}`
  if (!s.last_sync_at) return 'Not synced yet'
  const mins = Math.max(0, Math.round((now.getTime() - new Date(s.last_sync_at).getTime()) / 60000))
  const ago = mins < 1 ? 'just now' : mins < 60 ? `${mins} min ago` : `${Math.round(mins / 60)} h ago`
  return `Synced ${ago} · ${s.event_count} ${s.event_count === 1 ? 'event' : 'events'}`
}

/** Parses an identity-emails text field (comma, space or newline separated). */
export function parseEmails(text: string): { emails: string[]; invalid: string[] } {
  const emails: string[] = []
  const invalid: string[] = []
  for (const raw of text.split(/[\s,;]+/)) {
    const e = raw.trim()
    if (!e) continue
    if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(e)) invalid.push(e)
    else if (!emails.includes(e.toLowerCase())) emails.push(e.toLowerCase())
  }
  return { emails, invalid }
}

/** The message of an API problem response, or a fallback. */
export function problemMessage(err: unknown, fallback: string): string {
  if (err && typeof err === 'object') {
    const e = err as { detail?: unknown; title?: unknown }
    if (typeof e.detail === 'string' && e.detail) return e.detail
    if (typeof e.title === 'string' && e.title) return e.title
  }
  return fallback
}
