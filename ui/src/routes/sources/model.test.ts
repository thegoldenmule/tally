import { describe, expect, it } from 'vitest'
import { emptyForm, parseEmails, problemMessage, syncStatus, toBody, toggleHost, validateForm, type CalendarSource } from './model'

describe('validateForm', () => {
  it('requires a name and an https or webcal URL for ICS URLs', () => {
    expect(validateForm(emptyForm())).toEqual({ displayName: 'Enter a name.', url: 'Enter an https:// or webcal:// address.' })
    expect(validateForm({ ...emptyForm(), displayName: 'Work', url: 'ftp://x/y.ics' }).url).toBeDefined()
    expect(validateForm({ ...emptyForm(), displayName: 'Work', url: 'webcal://p01.example.com/cal' })).toEqual({})
  })
  it('needs a path for files and credentials for CalDAV', () => {
    expect(validateForm({ ...emptyForm('ics_file'), displayName: 'F' })).toEqual({ path: 'Enter the path of the .ics file.' })
    const caldav = { ...emptyForm('caldav'), displayName: 'iCloud', url: 'https://caldav.icloud.com' }
    expect(Object.keys(validateForm(caldav)).sort()).toEqual(['password', 'username'])
    expect(validateForm({ ...caldav, username: 'me', password: 'pw' })).toEqual({})
  })
})

describe('toBody', () => {
  it('sends only the fields of the kind', () => {
    const f = { ...emptyForm('ics_url'), displayName: ' Work ', url: ' https://x.example/c.ics ', path: '/ignored', password: 'nope', approvedHosts: ['a.example'] }
    expect(toBody(f)).toEqual({ kind: 'ics_url', display_name: 'Work', url: 'https://x.example/c.ics', approved_hosts: ['a.example'] })
    expect(toBody({ ...emptyForm('ics_file'), displayName: 'F', path: '/c.ics', url: 'https://ignored' })).toEqual({
      kind: 'ics_file', display_name: 'F', path: '/c.ics', approved_hosts: [],
    })
    const caldav = toBody({ ...emptyForm('caldav'), displayName: 'C', url: 'https://dav', username: 'me', password: 'p w' })
    expect(caldav).toMatchObject({ username: 'me', password: 'p w', url: 'https://dav' })
    expect(caldav.allow_private).toBeUndefined()
    expect(toBody({ ...emptyForm('caldav'), allowPrivate: true }).allow_private).toBe(true)
    // The opt-in is CalDAV only.
    expect(toBody({ ...emptyForm('ics_url'), allowPrivate: true }).allow_private).toBeUndefined()
  })
})

describe('toggleHost', () => {
  it('adds lower-cased hosts once and removes them', () => {
    let hosts = toggleHost([], 'B.example', true)
    hosts = toggleHost(hosts, 'a.example', true)
    hosts = toggleHost(hosts, 'b.example', true)
    expect(hosts).toEqual(['a.example', 'b.example'])
    expect(toggleHost(hosts, 'A.EXAMPLE', false)).toEqual(['b.example'])
  })
})

describe('syncStatus', () => {
  const base: CalendarSource = { id: 's', kind: 'ics_url', display_name: 'W', approved_hosts: [], allow_private: false, event_count: 3 }
  it('describes errors, never-synced and the last sync', () => {
    expect(syncStatus({ ...base, last_error: 'server answered 404' })).toBe('Last sync failed: server answered 404')
    expect(syncStatus(base)).toBe('Not synced yet')
    const now = new Date('2026-11-03T12:00:00Z')
    expect(syncStatus({ ...base, last_sync_at: '2026-11-03T11:55:00Z' }, now)).toBe('Synced 5 min ago · 3 events')
    expect(syncStatus({ ...base, event_count: 1, last_sync_at: '2026-11-03T12:00:00Z' }, now)).toBe('Synced just now · 1 event')
  })
})

describe('parseEmails', () => {
  it('splits, lower-cases, de-duplicates and reports invalid entries', () => {
    expect(parseEmails('Me@X.com, me@x.com\nwork@corp.example  nope')).toEqual({ emails: ['me@x.com', 'work@corp.example'], invalid: ['nope'] })
    expect(parseEmails('  ')).toEqual({ emails: [], invalid: [] })
  })
})

describe('problemMessage', () => {
  it('prefers the problem detail', () => {
    expect(problemMessage({ title: 'Unprocessable Entity', detail: 'url: bad' }, 'x')).toBe('url: bad')
    expect(problemMessage({ title: 'Not Found' }, 'x')).toBe('Not Found')
    expect(problemMessage(undefined, 'fallback')).toBe('fallback')
  })
})
