// Unit tests for the timeline's pure logic: edit maths, selection, pointer machine, undo stack,
// optimistic overlay, result merging, and the geometry of rows, spans and the view window.
import { describe, expect, it } from 'vitest'
import type { DayModel, Entry } from '@/api/types'
import { formatInstant as f, parseInstant as t } from '@/lib/intervals'
import { mergeResult } from './commands'
import * as ops from './entryOps'
import { MIN_WORKDAY_PX, mergeSpans, openingScroll, packRows, scrollFor, trackWidth, viewWindow, workdayLabel, workdayWindow } from './geometry'
import { applyOps, hiddenProposals, type PendingOp } from './overlay'
import { DRAG_THRESHOLD, beginPress, endPress, updatePress } from './pointer'
import { emptySelection, selectedOf, selectionReducer } from './selection'
import { emptyUndo, recordStep, settleStep, takeRedo, takeUndo } from './undoStack'

const CHI = { tz: 'America/Chicago', gridMinutes: 15 }
const iv = (a: string, b: string) => ({ start: t(a), end: t(b) })
const fmt = (i: { start: number; end: number }) => [f(i.start), f(i.end)]

function entry(id: string, start: string, end: string, version = 1): Entry {
  return { id, version, date: '2026-11-02', start, end, description: '', billable: true, origin: 'user', project_id: 'p' }
}

describe('entryOps', () => {
  const e = iv('2026-11-02T19:00:00Z', '2026-11-02T20:00:00Z')

  it('moves with the start snapped and the duration kept', () => {
    expect(fmt(ops.moveInterval(e, 37 * 60_000, CHI))).toEqual(['2026-11-02T19:30:00Z', '2026-11-02T20:30:00Z'])
    expect(fmt(ops.moveInterval(e, 37 * 60_000, { ...CHI, precise: true }))).toEqual(['2026-11-02T19:37:00Z', '2026-11-02T20:37:00Z'])
  })

  it('resizes without collapsing below one grid step', () => {
    expect(fmt(ops.resizeInterval(e, 'end', t('2026-11-02T19:02:00Z'), CHI))).toEqual(['2026-11-02T19:00:00Z', '2026-11-02T19:15:00Z'])
    expect(fmt(ops.resizeInterval(e, 'start', t('2026-11-02T21:00:00Z'), CHI))).toEqual(['2026-11-02T19:45:00Z', '2026-11-02T20:00:00Z'])
    expect(fmt(ops.resizeInterval(e, 'end', t('2026-11-02T20:22:00Z'), CHI))).toEqual(['2026-11-02T19:00:00Z', '2026-11-02T20:15:00Z'])
  })

  it('creates outward-snapped ranges in either drag direction', () => {
    expect(fmt(ops.createInterval(t('2026-11-02T22:50:00Z'), t('2026-11-02T22:05:00Z'), CHI))).toEqual(['2026-11-02T22:00:00Z', '2026-11-02T23:00:00Z'])
    expect(fmt(ops.createInterval(t('2026-11-02T22:05:00Z'), t('2026-11-02T22:05:00Z'), CHI))).toEqual(['2026-11-02T22:00:00Z', '2026-11-02T22:15:00Z'])
  })

  it('steps by grid lines across the fall-back hour', () => {
    const hourly = { tz: 'America/Chicago', gridMinutes: 60 }
    const r = ops.stepMove(iv('2026-11-01T06:00:00Z', '2026-11-01T06:30:00Z'), 1, hourly)
    expect(fmt(r)).toEqual(['2026-11-01T07:00:00Z', '2026-11-01T07:30:00Z'])
    expect(fmt(ops.stepResize(r, 'end', -1, hourly))).toEqual(fmt(r)) // would collapse: unchanged
  })

  it('splits at the cursor, the grid midpoint, or the minute midpoint', () => {
    expect(f(ops.splitPoint(e, CHI, t('2026-11-02T19:20:00Z'))!)).toBe('2026-11-02T19:15:00Z')
    expect(f(ops.splitPoint(e, CHI)!)).toBe('2026-11-02T19:30:00Z')
    expect(f(ops.splitPoint(iv('2026-11-02T19:00:00Z', '2026-11-02T19:10:00Z'), CHI)!)).toBe('2026-11-02T19:05:00Z')
    expect(ops.splitPoint(iv('2026-11-02T19:00:00Z', '2026-11-02T19:01:00Z'), CHI)).toBeUndefined()
  })

  it('splits, merges, shifts, snaps and finds the next entry', () => {
    const a = entry('a', '2026-11-02T19:00:00Z', '2026-11-02T20:00:00Z')
    const b = entry('b', '2026-11-02T20:30:00Z', '2026-11-02T21:00:00Z')
    const [l, r] = ops.splitEntry(a, t('2026-11-02T19:30:00Z'), 'tmp')!
    expect([l.id, l.end, r.id, r.start]).toEqual(['a', '2026-11-02T19:30:00Z', 'tmp', '2026-11-02T19:30:00Z'])
    expect(ops.mergeEntries(b, a)).toMatchObject({ id: 'a', start: '2026-11-02T19:00:00Z', end: '2026-11-02T21:00:00Z' })
    expect(ops.nextEntry([b, a], a)?.id).toBe('b')
    expect(ops.nextEntry([b, a], b)).toBeUndefined()
    expect(ops.shiftEntries([a, b], new Set(['b']), 15 * 60_000)[1].start).toBe('2026-11-02T20:45:00Z')
    const off = entry('c', '2026-11-02T19:07:00Z', '2026-11-02T19:52:00Z')
    expect(ops.snapEntries([off], new Set(['c']), CHI)[0]).toMatchObject({ start: '2026-11-02T19:00:00Z', end: '2026-11-02T19:45:00Z' })
    expect(fmt(ops.duplicateRange(a))).toEqual(['2026-11-02T20:00:00Z', '2026-11-02T21:00:00Z'])
  })
})

describe('selection reducer', () => {
  it('sets, toggles, adds, prunes, replaces and clears', () => {
    let s = selectionReducer(emptySelection, { type: 'set', ids: ['entry:a'] })
    s = selectionReducer(s, { type: 'toggle', id: 'entry:b' })
    expect(s.selected).toEqual(['entry:a', 'entry:b'])
    s = selectionReducer(s, { type: 'toggle', id: 'entry:a' })
    expect(s.selected).toEqual(['entry:b'])
    s = selectionReducer(s, { type: 'add', ids: ['proposal:p', 'entry:b'] })
    expect(s.selected).toEqual(['entry:b', 'proposal:p'])
    expect(selectedOf(s, 'entry:')).toEqual(['b'])
    s = selectionReducer(s, { type: 'replace', from: 'entry:b', to: 'entry:B' })
    expect(s.selected).toEqual(['entry:B', 'proposal:p'])
    const same = selectionReducer(s, { type: 'prune', valid: new Set(['entry:B', 'proposal:p']) })
    expect(same).toBe(s)
    s = selectionReducer(s, { type: 'prune', valid: new Set(['proposal:p']) })
    expect(s.selected).toEqual(['proposal:p'])
    expect(selectionReducer(s, { type: 'clear' })).toEqual(emptySelection)
  })

  it('a pruned id that resolves to a valid one (a confirmed temporary id) stays selected under it', () => {
    let s = selectionReducer(emptySelection, { type: 'set', ids: ['entry:a', 'entry:tmp-1'] })
    const resolve = (id: string) => (id === 'entry:tmp-1' ? 'entry:R' : id)
    s = selectionReducer(s, { type: 'prune', valid: new Set(['entry:a', 'entry:R']), resolve })
    expect(s).toEqual({ selected: ['entry:a', 'entry:R'], anchor: 'entry:R' })
    expect(selectionReducer(s, { type: 'prune', valid: new Set(['entry:a', 'entry:R']), resolve })).toBe(s)
  })
})

describe('pointer state machine', () => {
  const origin = iv('2026-11-02T19:00:00Z', '2026-11-02T20:00:00Z')
  const base = { pointerId: 1, x0: 100, y0: 10, t0: t('2026-11-02T19:30:00Z'), additive: false }
  const at = (x: number, iso: string, extra: Partial<{ alt: boolean; overTimesheet: boolean; y: number }> = {}) => ({
    x,
    y: extra.y ?? 10,
    t: t(iso),
    alt: !!extra.alt,
    overTimesheet: extra.overTimesheet ?? true,
  })

  it('treats a press without movement as a click', () => {
    const p = beginPress({ ...base, mode: 'move', blockId: 'entry:a', ids: ['entry:a'], origins: { 'entry:a': origin } })
    expect(updatePress(p, at(100 + DRAG_THRESHOLD - 1, '2026-11-02T19:31:00Z'), CHI).preview).toBeUndefined()
    expect(endPress(p, at(101, '2026-11-02T19:31:00Z'), CHI)).toEqual({ type: 'click', blockId: 'entry:a', additive: false, t: t('2026-11-02T19:31:00Z') })
  })

  it('moves a group by the lead block’s snapped delta; Alt is 1-minute precision', () => {
    const p = beginPress({
      ...base,
      mode: 'move',
      blockId: 'entry:a',
      ids: ['entry:a', 'entry:b'],
      origins: { 'entry:a': origin, 'entry:b': iv('2026-11-02T21:07:00Z', '2026-11-02T21:30:00Z') },
    })
    const o = endPress(p, at(160, '2026-11-02T20:08:00Z'), CHI)
    expect(o).toMatchObject({ type: 'move', delta: 45 * 60_000 })
    if (o.type !== 'move') throw new Error()
    expect(fmt(o.ranges['entry:b'])).toEqual(['2026-11-02T21:52:00Z', '2026-11-02T22:15:00Z'])
    const precise = endPress(p, at(160, '2026-11-02T20:08:00Z', { alt: true }), CHI)
    expect(precise).toMatchObject({ type: 'move', delta: 38 * 60_000 })
    expect(endPress(p, at(110, '2026-11-02T19:33:00Z'), CHI)).toEqual({ type: 'none' })
  })

  it('resizes, creates, marquees and drops', () => {
    const r = beginPress({ ...base, mode: 'resize-end', blockId: 'entry:a', ids: ['entry:a'], origins: { 'entry:a': origin } })
    expect(endPress(r, at(200, '2026-11-02T20:20:00Z'), CHI)).toMatchObject({ type: 'resize', range: iv('2026-11-02T19:00:00Z', '2026-11-02T20:15:00Z') })
    const c = beginPress({ ...base, mode: 'create', ids: [], origins: {} })
    expect(endPress(c, at(200, '2026-11-02T20:20:00Z'), CHI)).toMatchObject({ type: 'create', range: iv('2026-11-02T19:30:00Z', '2026-11-02T20:30:00Z') })
    const m = beginPress({ ...base, mode: 'marquee', ids: [], origins: {}, additive: true })
    expect(endPress(m, at(40, '2026-11-02T19:00:00Z', { y: 80 }), CHI)).toMatchObject({ type: 'marquee', y0: 10, y1: 80, additive: true })
    const d = beginPress({ ...base, mode: 'drop', blockId: 'meeting:x', ids: [], origins: { 'meeting:x': iv('2026-11-02T15:31:00Z', '2026-11-02T15:58:00Z') } })
    expect(endPress(d, at(100, '2026-11-02T19:30:00Z', { y: 90 }), CHI)).toMatchObject({ type: 'drop', range: iv('2026-11-02T15:30:00Z', '2026-11-02T16:00:00Z') })
    expect(endPress(d, at(100, '2026-11-02T19:30:00Z', { y: 90, overTimesheet: false }), CHI)).toEqual({ type: 'none' })
  })
})

describe('undo stack', () => {
  it('records steps and moves them between stacks when taken', () => {
    let s = recordStep(recordStep(emptyUndo, { ids: ['c1'] }), { ids: ['c2a', 'c2b'] })
    expect(recordStep(s, { ids: [] })).toBe(s)
    const u = takeUndo(s)
    expect(u.step).toEqual({ ids: ['c2a', 'c2b'] })
    expect(u.next).toEqual({ undo: [{ ids: ['c1'] }], redo: [{ ids: ['c2a', 'c2b'] }] })
    s = u.next
    const r = takeRedo(s)
    expect(r.next).toEqual({ undo: [{ ids: ['c1'] }, { ids: ['c2a', 'c2b'] }], redo: [] })
    expect(takeUndo(emptyUndo).step).toBeUndefined()
    s = recordStep(s, { ids: ['c3'] })
    expect(s).toEqual({ undo: [{ ids: ['c1'] }, { ids: ['c3'] }], redo: [] })
  })

  it('settles a partly applied step: the rest goes back unless the server forgot it', () => {
    const start = recordStep(emptyUndo, { ids: ['a', 'b', 'c'] })
    const { step, next } = takeUndo(start)
    // Undo runs c, b, a; c was undone, b failed.
    expect(settleStep(next, 'undo', step!, ['c'], false)).toEqual({ undo: [{ ids: ['a', 'b'] }], redo: [{ ids: ['c'] }] })
    expect(settleStep(next, 'undo', step!, ['c'], true)).toEqual({ undo: [], redo: [{ ids: ['c'] }] })
    expect(settleStep(next, 'undo', step!, [], false)).toEqual({ undo: [{ ids: ['a', 'b', 'c'] }], redo: [] })
    expect(settleStep(next, 'undo', step!, ['a', 'b', 'c'], false)).toBe(next)
  })
})

describe('gesture clamping', () => {
  const day = { tz: 'America/Chicago', gridMinutes: 15, bounds: iv('2026-11-02T06:00:00Z', '2026-11-03T06:00:00Z') }
  const late = iv('2026-11-03T05:00:00Z', '2026-11-03T05:45:00Z')

  it('keeps moves, resizes, creates and keyboard steps inside the day', () => {
    expect(fmt(ops.moveInterval(late, 60 * 60_000, day))).toEqual(['2026-11-03T05:15:00Z', '2026-11-03T06:00:00Z'])
    expect(fmt(ops.moveInterval(iv('2026-11-02T06:30:00Z', '2026-11-02T07:00:00Z'), -3 * 3600_000, day))).toEqual(['2026-11-02T06:00:00Z', '2026-11-02T06:30:00Z'])
    expect(fmt(ops.resizeInterval(late, 'end', t('2026-11-03T09:00:00Z'), day))).toEqual(['2026-11-03T05:00:00Z', '2026-11-03T06:00:00Z'])
    expect(fmt(ops.createInterval(t('2026-11-03T05:40:00Z'), t('2026-11-03T08:00:00Z'), day))).toEqual(['2026-11-03T05:30:00Z', '2026-11-03T06:00:00Z'])
    const atEnd = iv('2026-11-03T05:30:00Z', '2026-11-03T06:00:00Z')
    expect(fmt(ops.stepMove(atEnd, 1, day))).toEqual(fmt(atEnd))
    expect(fmt(ops.stepResize(atEnd, 'end', 1, day))).toEqual(fmt(atEnd))
    expect(fmt(ops.clampMove(iv('2026-11-02T00:00:00Z', '2026-11-04T00:00:00Z'), day.bounds))).toEqual(fmt(day.bounds))
  })
})

describe('optimistic overlay', () => {
  it('applies pending ops in order with id resolution and hides consumed proposals', () => {
    const a = entry('a', '2026-11-02T19:00:00Z', '2026-11-02T20:00:00Z')
    const pending: PendingOp[] = [
      { seq: 1, apply: (es) => [...es, entry('tmp-1', '2026-11-02T21:00:00Z', '2026-11-02T21:30:00Z')] },
      { seq: 2, apply: (es, r) => es.filter((e) => e.id !== r('tmp-1')), hideProposals: ['p-1'] },
    ]
    expect(applyOps([a], pending, (id) => id).map((e) => e.id)).toEqual(['a'])
    expect(applyOps([a], pending, (id) => (id === 'tmp-1' ? 'real' : id)).map((e) => e.id)).toEqual(['a', 'tmp-1'])
    expect([...hiddenProposals(pending)]).toEqual(['p-1'])
  })

  it('merges command results into the cached day', () => {
    const day = { date: '2026-11-02', entries: [entry('a', '2026-11-02T19:00:00Z', '2026-11-02T20:00:00Z'), entry('b', '2026-11-02T15:00:00Z', '2026-11-02T16:00:00Z')] } as DayModel
    const next = mergeResult(day, {
      correlation_id: 'c',
      dates: ['2026-11-02'],
      deleted_entry_ids: ['b'],
      entries: [entry('a', '2026-11-02T19:15:00Z', '2026-11-02T20:15:00Z', 2), { ...entry('x', '2026-11-03T15:00:00Z', '2026-11-03T16:00:00Z'), date: '2026-11-03' }],
      gap_marks: [],
      days: [{ date: '2026-11-02', inputs_hash: 'fresh', entries_hash: 'fresh-entries' }],
    })
    expect(next.entries.map((e) => `${e.id}@${e.version}`)).toEqual(['a@2'])
    expect(next.inputs_hash).toBe('fresh')
    expect(next.entries_hash).toBe('fresh-entries')
  })
})

describe('geometry', () => {
  it('packs overlapping blocks into rows per cluster', () => {
    const rows = packRows([
      { id: 'a', ...iv('2026-11-02T15:00:00Z', '2026-11-02T16:00:00Z') },
      { id: 'b', ...iv('2026-11-02T15:30:00Z', '2026-11-02T16:30:00Z') },
      { id: 'c', ...iv('2026-11-02T16:00:00Z', '2026-11-02T17:00:00Z') },
      { id: 'd', ...iv('2026-11-02T18:00:00Z', '2026-11-02T19:00:00Z') },
    ])
    expect(Object.fromEntries(rows)).toEqual({ a: { row: 0, rows: 2 }, b: { row: 1, rows: 2 }, c: { row: 0, rows: 2 }, d: { row: 0, rows: 1 } })
  })

  it('covers the whole day at either zoom; 8 am–5 pm is the workday on ordinary and DST days', () => {
    const chicago = (date: string, start: string, end: string) => ({ date, start, end, timezone: 'America/Chicago' }) as DayModel
    const day = chicago('2026-11-02', '2026-11-02T06:00:00Z', '2026-11-03T06:00:00Z')
    expect(fmt(viewWindow(day))).toEqual(['2026-11-02T06:00:00Z', '2026-11-03T06:00:00Z'])
    expect(fmt(workdayWindow(day))).toEqual(['2026-11-02T14:00:00Z', '2026-11-02T23:00:00Z'])
    // 25 hours (fall back) and 23 hours (spring forward): still 8 am to 5 pm on the wall clock.
    expect(fmt(workdayWindow(chicago('2026-11-01', '2026-11-01T05:00:00Z', '2026-11-02T06:00:00Z')))).toEqual(['2026-11-01T14:00:00Z', '2026-11-01T23:00:00Z'])
    expect(fmt(workdayWindow(chicago('2026-03-08', '2026-03-08T06:00:00Z', '2026-03-09T05:00:00Z')))).toEqual(['2026-03-08T13:00:00Z', '2026-03-08T22:00:00Z'])
    expect(workdayLabel()).toBe('8 am–5 pm')
  })

  it('scales the track so the workday fills the visible width, or fits the day at 24 h', () => {
    const view = iv('2026-11-02T06:00:00Z', '2026-11-03T06:00:00Z')
    const focus = iv('2026-11-02T14:00:00Z', '2026-11-02T23:00:00Z')
    expect(trackWidth(view, focus, 900, 'work')).toBe(2400)
    expect(trackWidth(view, focus, 900, 'day')).toBe(900)
    // 8 am is 8 h into the day: a third of a 2400 px track.
    expect(scrollFor(focus.start, view, 2400)).toBe(800)
    // A margin at each end: 836 px for the workday; never under MIN_WORKDAY_PX.
    expect(trackWidth(view, focus, 900, 'work', 32)).toBeCloseTo((836 * 24) / 9)
    expect(trackWidth(view, focus, 300, 'work', 32)).toBe((MIN_WORKDAY_PX * 24) / 9)
  })

  it('opens at 8 am, at now on today outside the workday, or at the first block when none is in it', () => {
    const view = iv('2026-11-02T06:00:00Z', '2026-11-03T06:00:00Z')
    const focus = iv('2026-11-02T14:00:00Z', '2026-11-02T23:00:00Z')
    const base = { view, focus, trackPx: 2400, visiblePx: 900, marginPx: 32, blocks: [iv('2026-11-02T19:00:00Z', '2026-11-02T20:00:00Z')] }
    const px = (iso: string) => scrollFor(t(iso), view, 2400)
    expect(openingScroll({ ...base, now: t('2026-11-02T16:30:00Z') })).toBe(px('2026-11-02T14:00:00Z') - 32)
    // Today after 5 pm: now 32 px inside the right edge; before 8 am: 32 px inside the left.
    expect(openingScroll({ ...base, now: t('2026-11-03T02:00:00Z') })).toBe(px('2026-11-03T02:00:00Z') - (900 - 32))
    expect(openingScroll({ ...base, now: t('2026-11-02T12:00:00Z') })).toBe(px('2026-11-02T12:00:00Z') - 32)
    // Another day whose blocks all lie outside 8 am–5 pm: the first block.
    const offHours = [iv('2026-11-03T01:00:00Z', '2026-11-03T02:00:00Z'), iv('2026-11-02T12:00:00Z', '2026-11-02T13:00:00Z')]
    expect(openingScroll({ ...base, now: t('2026-11-05T12:00:00Z'), blocks: offHours })).toBe(px('2026-11-02T12:00:00Z') - 32)
    // A block touching the workday, or none at all: 8 am.
    expect(openingScroll({ ...base, now: t('2026-11-05T12:00:00Z'), blocks: [...offHours, iv('2026-11-02T22:30:00Z', '2026-11-02T23:30:00Z')] })).toBe(px('2026-11-02T14:00:00Z') - 32)
    expect(openingScroll({ ...base, now: t('2026-11-05T12:00:00Z'), blocks: [] })).toBe(px('2026-11-02T14:00:00Z') - 32)
    expect(openingScroll({ ...base, now: t('2026-11-02T06:10:00Z') })).toBe(0)
  })
})

describe('mergeSpans', () => {
  const item = (id: string, start: number, end: number, group = 'a') => ({ id, start, end, group })
  type Item = ReturnType<typeof item>
  // The most recently started active item owns the time.
  const latest = (_: unknown, active: readonly Item[]) => active[active.length - 1].group
  const spans = (items: Item[], groupAt: (at: { start: number; end: number }, active: readonly Item[]) => string = latest, cuts: number[] = []) =>
    mergeSpans(items, groupAt, cuts).map((s) => [s.start, s.end, s.group, s.items.map((x) => x.id).join(' ')])

  it('merges overlapping and touching items, and keeps gaps', () => {
    expect(spans([item('b', 5, 15), item('a', 0, 10), item('c', 15, 20), item('d', 30, 40)])).toEqual([
      [0, 20, 'a', 'a b c'],
      [30, 40, 'a', 'd'],
    ])
  })

  it('lists an item covered by later ones', () => {
    expect(spans([item('long', 0, 30), item('x', 0, 10), item('y', 5, 8)])).toEqual([[0, 30, 'a', 'long x y']])
  })

  it('splits where the group of the time changes, listing every item that overlaps each piece', () => {
    expect(spans([item('a', 0, 60, 'p1'), item('b', 30, 45, 'p2')])).toEqual([
      [0, 30, 'p1', 'a'],
      [30, 45, 'p2', 'a b'],
      [45, 60, 'p1', 'a'],
    ])
    expect(spans([item('a', 0, 30, 'p1'), item('b', 30, 60, 'p2')])).toEqual([
      [0, 30, 'p1', 'a'],
      [30, 60, 'p2', 'b'],
    ])
  })

  it('keeps an item that never owns any time, on the piece it overlaps', () => {
    // Same start: the later id wins the time, the shorter item owns none of it.
    expect(spans([item('a', 0, 10, 'p1'), item('b', 0, 20, 'p2')])).toEqual([[0, 20, 'p2', 'a b']])
  })

  it('asks the caller at each cut, so ownership can change inside an item', () => {
    const owner = (at: { start: number }) => (at.start >= 10 && at.start < 20 ? 'p2' : 'p1')
    expect(spans([item('a', 0, 30, 'p1')], owner, [10, 20, 50])).toEqual([
      [0, 10, 'p1', 'a'],
      [10, 20, 'p2', 'a'],
      [20, 30, 'p1', 'a'],
    ])
  })

  it('keeps an empty item', () => {
    expect(spans([item('a', 0, 10), item('z', 5, 5), item('w', 20, 20)])).toEqual([
      [0, 10, 'a', 'a z'],
      [20, 20, 'a', 'w'],
    ])
  })
})
