// The mock backend must behave like the API contract the UI codes against: versions (409),
// approved days (423), correlation ids and undo/redo.
import { describe, expect, it } from 'vitest'
import type { CommandResult, Entry } from '@/api/types'
import { MockDb } from './db'
import { SAMPLE_SCENARIO, scenarios } from './fixtures'

const D = '2026-11-02'
const E = '01M6F4DGR04RE2FNA6Z78Y6YCF'

describe('fixtures', () => {
  it('load every C5 scenario with its catalog', () => {
    // 18 goldens (expected.json) plus the 3 illustrative samples.
    expect(Object.keys(scenarios).length).toBeGreaterThanOrEqual(21)
    for (const s of Object.values(scenarios)) {
      expect(s.day.date).toMatch(/^\d{4}-\d{2}-\d{2}$/)
      expect(s.day.inputs_hash).toBeTruthy()
      expect(s.catalog.projects.length).toBeGreaterThan(0)
    }
    expect(scenarios['meeting-overlap'].day.date).toBe(D)
    expect(scenarios['sample:meeting-overlap'].day.date).toBe(D)
  })

  it('serves every golden through the mock db', () => {
    for (const name of Object.keys(scenarios)) {
      const db = new MockDb(name)
      const day = db.getDay(scenarios[name].day.date)
      expect(day.date).toBe(scenarios[name].day.date)
    }
  })
})

describe('MockDb', () => {
  it('serves the fixture day and synthesizes other days with DST-correct bounds', () => {
    const db = new MockDb(SAMPLE_SCENARIO)
    const day = db.getDay(D)
    expect(day.entries).toHaveLength(1)
    expect(day.proposals.map((p) => p.id)).toEqual(['p-1', 'p-2', 'p-3', 'p-4', 'p-5'])
    const fallBack = db.getDay('2026-11-01')
    expect([fallBack.start, fallBack.end]).toEqual(['2026-11-01T05:00:00Z', '2026-11-02T06:00:00Z'])
    expect(fallBack.work_hours).toEqual([]) // Sunday
    expect(db.getDay('2026-11-03').work_hours).toEqual([{ start: '2026-11-03T14:00:00Z', end: '2026-11-04T00:00:00Z' }])
  })

  it('checks expected versions and bumps them', () => {
    const db = new MockDb(SAMPLE_SCENARIO)
    expect(db.patchEntry(E, { start: '2026-11-02T19:15:00Z', end: '2026-11-02T20:15:00Z', expected_version: 2 }).status).toBe(409)
    const ok = db.patchEntry(E, { start: '2026-11-02T19:15:00Z', end: '2026-11-02T20:15:00Z', expected_version: 1 })
    expect(ok.status).toBe(200)
    expect((ok.body as CommandResult).entries[0].version).toBe(2)
    expect(db.patchEntry(E, { description: 'x' }, '"2"').status).toBe(200)
  })

  it('hides proposals that entries cover and recomputes gaps and totals', () => {
    const db = new MockDb(SAMPLE_SCENARIO)
    db.patchEntry(E, { start: '2026-11-02T20:00:00Z', end: '2026-11-02T21:00:00Z', expected_version: 1 })
    const day = db.getDay(D)
    expect(day.proposals.map((p) => p.id)).not.toContain('p-4')
    expect(day.totals.entry_seconds).toBe(3600)
    expect(day.gaps.some((g) => g.start <= '2026-11-02T19:00:00Z' && g.end >= '2026-11-02T20:00:00Z')).toBe(true)
  })

  it('undoes and redoes a split by correlation id', () => {
    const db = new MockDb(SAMPLE_SCENARIO)
    const r = db.splitEntry(E, '2026-11-02T19:30:00Z', 1)
    expect(r.status).toBe(200)
    const cid = (r.body as CommandResult).correlation_id
    expect(db.getDay(D).entries).toHaveLength(2)
    expect(db.undo(cid).status).toBe(200)
    const back = db.getDay(D).entries
    expect(back.map((e: Entry) => [e.start, e.end])).toEqual([['2026-11-02T19:00:00Z', '2026-11-02T20:00:00Z']])
    expect(back[0].version).toBe(3)
    expect(db.undo(cid).status).toBe(409)
    expect(db.redo(cid).status).toBe(200)
    expect(db.getDay(D).entries).toHaveLength(2)
  })

  it('accepts proposals (stale inputs_hash is 409), dismisses them and locks approved days', () => {
    const db = new MockDb(SAMPLE_SCENARIO)
    expect(db.accept(D, { proposal_ids: ['p-1'], inputs_hash: 'stale' }).status).toBe(409)
    const a = db.accept(D, { proposal_ids: ['p-1'], inputs_hash: db.getDay(D).inputs_hash })
    expect(a.status).toBe(200)
    expect(db.getDay(D).entries).toHaveLength(2)
    db.dismiss(D, ['p-3'])
    expect(db.getDay(D).proposals.map((p) => p.id)).toEqual(['p-2', 'p-4', 'p-5'])
    expect(db.approve(D, 'wrong').status).toBe(409)
    expect(db.approve(D, db.getDay(D).entries_hash!).status).toBe(200)
    expect(db.deleteEntry(E, db.getDay(D).entries.find((e) => e.id === E)!.version).status).toBe(423)
    db.reopen(D)
    expect(db.deleteEntry(E, 1).status).toBe(200)
  })

  it('merges, shifts and snaps several entries', () => {
    const db = new MockDb(SAMPLE_SCENARIO)
    const c = db.createEntry({ start: '2026-11-02T20:07:00Z', end: '2026-11-02T20:31:00Z' })
    expect(c.status).toBe(201)
    const id = (c.body as CommandResult).entries[0].id
    expect(db.snapEntries([id], 15, { [id]: 1 }).status).toBe(200)
    expect(db.getDay(D).entries.find((e) => e.id === id)).toMatchObject({ start: '2026-11-02T20:00:00Z', end: '2026-11-02T20:30:00Z' })
    expect(db.shiftEntries([E, id], 900, { [E]: 1, [id]: 2 }).status).toBe(200)
    const m = db.mergeEntries([E, id], { [E]: 2, [id]: 3 })
    expect(m.status).toBe(200)
    expect(db.getDay(D).entries).toMatchObject([{ id: E, start: '2026-11-02T19:15:00Z', end: '2026-11-02T20:45:00Z' }])
  })
})
