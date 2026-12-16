import { describe, expect, it } from 'vitest'
import type { Settings } from '@/api/types'
import { clockValueText } from '@/lib/time'
import { scenarios } from '@/mocks/fixtures'
import {
  DEFAULT_TEXT,
  FIELDS,
  WEEKDAYS,
  clockMinutes,
  draftPatch,
  draftToSettings,
  formatDuration,
  isDirty,
  keyOfServerError,
  parseDuration,
  sameFieldValue,
  toDraft,
  validateDraft,
  validateField,
  validateHours,
  type FieldDef,
} from './settingsSchema'

const base: Settings = scenarios['sample:meeting-overlap'].settings
const field = (key: string): FieldDef => FIELDS.find((f) => f.key === key)!

it('saves the client precedence toggle as a nested boolean and resets it to on', () => {
  const settings = { ...base, conflicts: { prefer_client: true } }
  const draft = toDraft(settings)
  const key = 'conflicts.prefer_client'
  expect(draft.fields[key]).toBe('true')
  draft.fields[key] = 'false'
  expect(draftPatch(settings, draft)).toEqual({ conflicts: { prefer_client: false } })
  draft.fields[key] = DEFAULT_TEXT[key]
  expect(isDirty(settings, draft)).toBe(false)
})

describe('durations', () => {
  it('parses what the server accepts', () => {
    expect(parseDuration('2m')).toBe(120)
    expect(parseDuration('1h30m')).toBe(5400)
    expect(parseDuration('90s')).toBe(90)
    expect(parseDuration('7d')).toBe(7 * 86400)
    expect(parseDuration('0')).toBe(0)
    expect(parseDuration('')).toBeNull()
    expect(parseDuration('ten minutes')).toBeNull()
    expect(parseDuration('5')).toBeNull()
  })
  it('formats like the server', () => {
    expect(formatDuration(120)).toBe('2m')
    expect(formatDuration(5400)).toBe('1h30m')
    expect(formatDuration(24 * 3600)).toBe('24h')
    expect(formatDuration(0)).toBe('0s')
    expect(parseDuration(formatDuration(1830))).toBe(1830)
  })
})

describe('every Appendix B range', () => {
  const cases: [string, string, boolean][] = [
    ['grid_minutes', '15', true],
    ['grid_minutes', '7', false],
    ['min_cell_fill', '0.1', true],
    ['min_cell_fill', '0.05', false],
    ['min_cell_fill', '1.01', false],
    ['min_cell_fill', 'x', false],
    ['lead_in', '0s', true],
    ['lead_in', '10m', true],
    ['lead_in', '11m', false],
    ['tail_after_stop', '15m', true],
    ['tail_after_stop', '16m', false],
    ['idle_threshold', '2m', true],
    ['idle_threshold', '1m', false],
    ['idle_threshold', '61m', false],
    ['max_unattended_turn', '5m', true],
    ['max_unattended_turn', '4h', true],
    ['max_unattended_turn', '4h1m', false],
    ['parallel_attribution', 'longest', true],
    ['parallel_attribution', 'first', false],
    ['meeting_precedence', 'conflict', true],
    ['meeting_precedence', 'never', false],
    ['weekly_goal_hours', '37.5', true],
    ['weekly_goal_hours', '0', false],
    ['weekly_goal_hours', '169', false],
    ['timezone', 'system', true],
    ['timezone', 'Europe/Berlin', true],
    ['timezone', 'Mars/Base', false],
    ['timezone', '', false],
    ['review_time', '17:30', true],
    ['review_time', '24:00', false],
    ['review_time', '5pm', true],
    ['review_time', '5', false],
    ['review_time', '5:30', false],
    ['review_time', '05:30', true],
    ['ticket_regex', '[A-Z]+-\\d+', true],
    ['ticket_regex', '(', false],
    ['identity.emails', 'a@b.co\nc@d.io', true],
    ['identity.emails', 'not-an-email', false],
    ['description_template', '{repo}', true],
    ['description_template', '  ', false],
    ['prompt_retention_days', '-1', true],
    ['prompt_retention_days', '0', true],
    ['prompt_retention_days', '-2', false],
    ['prompt_retention_days', '1.5', false],
    ['calendar_poll', '5m', true],
    ['calendar_poll', '4m', false],
    ['calendar_poll', '1h', true],
    ['calendar_poll', '2h', false],
    ['git_scan', '15m', true],
    ['git_scan', '1m', false],
    ['update.source', 'off', true],
    ['update.source', 'github://owner/repo', true],
    ['update.source', 'github://owner', false],
    ['update.source', 'https://example.com/releases/', true],
    ['update.source', 'file:///tmp/releases', true],
    ['update.source', 'ftp://example.com', false],
    ['update.source', '', false],
    ['update.channel', 'beta', true],
    ['update.channel', 'nightly', false],
    ['update.check_interval', '1h', true],
    ['update.check_interval', '30m', false],
    ['update.check_interval', '7d', true],
    ['update.check_interval', '8d', false],
    ['server.preferred_port', '1024', true],
    ['server.preferred_port', '1023', false],
    ['server.preferred_port', '65535', true],
    ['server.preferred_port', '65536', false],
    ['backups.daily_keep', '1', true],
    ['backups.daily_keep', '0', false],
    ['backups.daily_keep', '60', true],
    ['backups.daily_keep', '61', false],
  ]
  it.each(cases)('%s = %j is %s', (key, text, ok) => {
    expect(validateField(field(key), text) === null).toBe(ok)
  })
  it('covers every key except work_hours', () => {
    const keys = new Set(cases.map((c) => c[0]))
    for (const f of FIELDS) if (f.kind !== 'bool') expect(keys.has(f.key), f.key).toBe(true)
    // Appendix B has 28 keys: work_hours has its own editor, mcp.enabled is the Integrations page's switch (MCP-PLAN.md §3),
    // and codex.enabled and codex.home belong to the Integrations page's Codex panel (CODEX-PLAN.md §3.7).
    expect(FIELDS.length + 4).toBe(28)
    expect(FIELDS.some((f) => f.key === 'mcp.enabled' || f.key.startsWith('codex.'))).toBe(false)
  })
})

describe('work hours', () => {
  const hours = (mon: { start: string; end: string }[]) => {
    const d = toDraft(base).hours
    return { ...d, mon }
  }
  it('accepts sorted, non-overlapping ranges and end-of-day ends, typed either way', () => {
    expect(validateHours(hours([{ start: '08:00', end: '12 pm' }, { start: '13:00', end: '24:00' }]))).toEqual({})
    expect(validateHours(hours([{ start: '8:00 am', end: '12 pm' }, { start: '1pm', end: '12:00 am' }]))).toEqual({})
    expect(validateHours(hours([]))).toEqual({})
  })
  it('shows and pre-fills 12-hour times, and stores HH:MM', () => {
    const d = toDraft(base)
    expect(d.fields.review_time).toBe('5:30 pm')
    expect(d.hours.mon[0]).toEqual({ start: clockValueText(base.work_hours.mon[0].start), end: clockValueText(base.work_hours.mon[0].end) })
    expect(d.hours.mon[0].start).toMatch(/^\d{1,2}:\d{2} (am|pm)$/)
    d.fields.review_time = '6pm'
    d.hours.sat = [{ start: '9:30a', end: '12 am' }]
    const s = draftToSettings(base, d)
    expect(s.review_time).toBe('18:00')
    expect(s.work_hours.sat).toEqual([{ start: '09:30', end: '24:00' }])
  })
  it('rejects reversed, overlapping and malformed ranges, naming times in 12-hour form', () => {
    expect(validateHours(hours([{ start: '12:00 pm', end: '08:00' }])).mon).toBe('12:00 pm–8:00 am is empty or reversed.')
    expect(validateHours(hours([{ start: '9:00 am', end: '8 am' }])).mon).toBe('9:00 am–8:00 am is empty or reversed.')
    expect(validateHours(hours([{ start: '08:00', end: '12pm' }, { start: '11am', end: '13:00' }])).mon).toBe('Ranges overlap or are out of order at 11:00 am.')
    expect(validateHours(hours([{ start: '8', end: '12 pm' }])).mon).toMatch(/not a valid/)
    expect(validateHours(hours([{ start: '8:00', end: '5:00' }])).mon).toBe('8:00–5:00: add am or pm, e.g. 9:00 am.')
    expect(validateHours(hours([{ start: '09:00', end: '12:00' }])).mon).toBe('09:00–12:00: add am or pm, e.g. 9:00 am.')
    expect(validateHours(hours([{ start: '13 pm', end: '2 pm' }])).mon).toMatch(/not a valid/)
    expect(validateHours(hours([{ start: '24:00', end: '24:00' }])).mon).toMatch(/not a valid/)
  })
  it('clockMinutes', () => {
    expect(clockMinutes('00:00')).toBe(0)
    expect(clockMinutes('12 am')).toBe(0)
    expect(clockMinutes('5:30 PM')).toBe(1050)
    expect(clockMinutes('24:00')).toBeNull()
    expect(clockMinutes('24:00', true)).toBe(1440)
    expect(clockMinutes('12 am', true)).toBe(1440)
    expect(clockMinutes('12:60')).toBeNull()
  })
  it('review_time takes either form and explains itself in 12-hour form', () => {
    expect(validateField(field('review_time'), '5:30 pm')).toBeNull()
    expect(validateField(field('review_time'), '17:30')).toBeNull()
    expect(validateField(field('review_time'), '24:00')).toBe('Enter a time such as 5:30 pm.')
    expect(validateField(field('review_time'), '5:30')).toBe('Add am or pm, e.g. 5:30 pm.')
    expect(validateField(field('review_time'), '12:00')).toBe('Add am or pm, e.g. 5:30 pm.')
    expect(validateField(field('review_time'), 'teatime')).toBe('Enter a time such as 5:30 pm.')
  })
})

describe('drafts', () => {
  it('the fixture settings round trip unchanged', () => {
    const d = toDraft(base)
    expect(validateDraft(d)).toEqual({})
    expect(isDirty(base, d)).toBe(false)
    expect(draftToSettings(base, d)).toEqual(base)
    // The Reset defaults are themselves valid values.
    for (const [key, text] of Object.entries(DEFAULT_TEXT)) expect(validateField(field(key), text), key).toBeNull()
  })
  it('edits become typed values', () => {
    const d = toDraft(base)
    d.fields.grid_minutes = '30'
    d.fields.lead_in = '90s'
    d.fields.count_tentative = 'false'
    d.fields['identity.emails'] = ' a@b.co \n\n c@d.io '
    d.fields['backups.daily_keep'] = '14'
    d.hours.sat = [{ start: '10 am', end: '12:00 PM' }]
    expect(isDirty(base, d)).toBe(true)
    const s = draftToSettings(base, d)
    expect(s.grid_minutes).toBe(30)
    expect(s.lead_in).toBe('1m30s')
    expect(s.count_tentative).toBe(false)
    expect(s.identity.emails).toEqual(['a@b.co', 'c@d.io'])
    expect(s.backups.daily_keep).toBe(14)
    expect(s.work_hours.sat).toEqual([{ start: '10:00', end: '12:00' }])
    expect(s.work_hours.mon).toEqual(base.work_hours.mon)
    expect(WEEKDAYS.every((w) => Array.isArray(s.work_hours[w]))).toBe(true)
  })
})

describe('dirtiness', () => {
  it('compares values, not texts', () => {
    const d = toDraft(base)
    d.fields.review_time = ' 5:30PM '
    d.hours.mon = base.work_hours.mon.map((r) => ({ start: r.start, end: r.end }))
    expect(isDirty(base, d)).toBe(false)
    d.fields.review_time = '6pm'
    expect(isDirty(base, d)).toBe(true)
    d.fields.review_time = '5:30'
    expect(isDirty(base, d)).toBe(true)
  })
  it('sameFieldValue reads times', () => {
    expect(sameFieldValue(field('review_time'), '6PM', '6:00 pm')).toBe(true)
    expect(sameFieldValue(field('review_time'), '17:30', '5:30 pm')).toBe(true)
    expect(sameFieldValue(field('review_time'), '5:30', '5:30 pm')).toBe(false)
    expect(sameFieldValue(field('lead_in'), '2m', '120s')).toBe(false)
  })
})

describe('patches', () => {
  it('is empty for an untouched draft and holds only changed keys, nested', () => {
    expect(draftPatch(base, toDraft(base))).toEqual({})
    const d = toDraft(base)
    d.fields.grid_minutes = '30'
    d.fields['update.channel'] = 'beta'
    d.fields['identity.emails'] = 'a@b.co'
    d.hours.sun = [{ start: '10am', end: '11 am' }]
    expect(draftPatch(base, d)).toEqual({
      grid_minutes: 30,
      update: { channel: 'beta' },
      identity: { emails: ['a@b.co'] },
      work_hours: { sun: [{ start: '10:00', end: '11:00' }] },
    })
  })
})

describe('server errors', () => {
  it('maps a location or a "key: message" text to a setting key', () => {
    expect(keyOfServerError('body.grid_minutes', 'x')).toBe('grid_minutes')
    expect(keyOfServerError('body.update.source', 'x')).toBe('update.source')
    expect(keyOfServerError(undefined, 'ticket_regex: bad')).toBe('ticket_regex')
    expect(keyOfServerError('body.work_hours', 'x')).toBe('work_hours')
    expect(keyOfServerError('body.nonsense', 'nonsense: x')).toBeNull()
  })
})
