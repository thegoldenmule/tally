// The command queue against the in-memory mock backend: undo/redo ordering, expected-version
// capture and chaining, cache/refetch races, multi-delete as one undo step, and 409/423 handling.
import { onlineManager, QueryClient, QueryObserver } from '@tanstack/react-query'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { dayQueryKey } from '@/api/queryKeys'
import type { CommandResult, DayModel } from '@/api/types'
import { MockDb, type MockReply } from '@/mocks/db'
import { parseInstant } from '@/lib/intervals'
import { announce } from '@react-aria/live-announcer'
import {
  COMMAND_TIMEOUT_MS,
  DUPLICATE_STALE,
  ENTRY_GONE,
  GUARD_MAX_MS,
  RELOAD_LATE,
  applyPatch,
  createDayCommands,
  failureLogSize,
  forgetRefused,
  matchCreated,
  resetCommandState,
} from './commands'
import { clearConflictActions, conflictPending } from './conflictActions'
import { applyOps, overlayStore, resolveId } from './overlay'
import { emptyUndo, undoStore } from './undoStack'

type Init = { params?: { path?: Record<string, string>; query?: Record<string, number> }; body?: never; signal?: AbortSignal }

const h = vi.hoisted(() => ({
  db: null as unknown as import('@/mocks/db').MockDb,
  hold: false,
  gates: [] as (() => void)[],
  calls: [] as { method: string; path: string; init?: unknown }[],
  toasts: [] as { message: string; level: string }[],
  onToast: undefined as ((message: string) => void) | undefined,
  aborted: 0,
}))

vi.mock('@react-aria/live-announcer', () => ({ announce: vi.fn() }))
vi.mock('@/lib/toast', () => ({
  toast: (message: string, level = 'info') => {
    h.toasts.push({ message, level })
    h.onToast?.(message)
  },
}))
vi.mock('@/api/client', () => {
  async function reply(r: MockReply, signal?: AbortSignal) {
    // Like fetch, a held request rejects with an AbortError when its signal aborts.
    if (h.hold)
      await new Promise<void>((res, rej) => {
        h.gates.push(res)
        signal?.addEventListener('abort', () => {
          h.aborted++
          rej(new DOMException('The operation was aborted.', 'AbortError'))
        })
      })
    const ok = r.status < 400
    return { data: ok ? r.body : undefined, error: ok ? undefined : r.body, response: new Response(null, { status: r.status }) }
  }
  const route = (method: string, path: string, init: Init = {}) => {
    h.calls.push({ method, path, init })
    const db = h.db
    const id = init.params?.path?.id ?? ''
    const date = init.params?.path?.date ?? ''
    // The router is untyped on purpose: it forwards whatever the client sent to MockDb.
    // oxlint-disable-next-line typescript/no-explicit-any
    const b = (init.body ?? {}) as any
    switch (`${method} ${path}`) {
      case 'POST /api/entries':
        return reply(db.createEntry(b), init.signal)
      case 'PATCH /api/entries/{id}':
        return reply(db.patchEntry(id, b), init.signal)
      case 'DELETE /api/entries/{id}':
        return reply(db.deleteEntry(id, init.params?.query?.expected_version), init.signal)
      case 'POST /api/entries/{id}/split':
        return reply(db.splitEntry(id, b['at'], b['expected_version']), init.signal)
      case 'POST /api/entries/delete':
        return reply(db.deleteEntries(b['entry_ids'], b['expected_versions']), init.signal)
      case 'POST /api/days/{date}/reopen':
        return reply(db.reopen(date), init.signal)
      case 'POST /api/entries/merge':
        return reply(db.mergeEntries(b['entry_ids'], b['expected_versions']), init.signal)
      case 'POST /api/entries/shift':
        return reply(db.shiftEntries(b['entry_ids'], b['delta_seconds'], b['expected_versions']), init.signal)
      case 'POST /api/entries/snap':
        return reply(db.snapEntries(b['entry_ids'], b['grid_minutes'], b['expected_versions']), init.signal)
      case 'POST /api/days/{date}/accept':
        return reply(db.accept(date, b), init.signal)
      case 'POST /api/days/{date}/dismiss':
        return reply(db.dismiss(date, b['proposal_ids']), init.signal)
      case 'POST /api/gaps':
        return reply(db.markGap(b), init.signal)
      case 'DELETE /api/gaps/{gap_id}':
        return reply(db.unmarkGap(init.params?.path?.gap_id ?? ''), init.signal)
      case 'POST /api/days/{date}/conflicts/{id}/ignore':
        return reply(db.ignoreConflict(date, id), init.signal)
      case 'POST /api/days/{date}/conflicts/{id}/resolve':
        return reply(db.resolveConflict(date, id, b), init.signal)
      case 'POST /api/undo':
        return reply(db.undo(b['correlation_id']), init.signal)
      case 'POST /api/redo':
        return reply(db.redo(b['correlation_id']), init.signal)
    }
    throw new Error(`unrouted ${method} ${path}`)
  }
  return {
    api: {
      POST: (p: string, i?: Init) => route('POST', p, i),
      PATCH: (p: string, i?: Init) => route('PATCH', p, i),
      DELETE: (p: string, i?: Init) => route('DELETE', p, i),
    },
  }
})

const D = '2026-11-02'
const E = '01M6F4DGR04RE2FNA6Z78Y6YCF'
const HOUR = 3600_000
let qc: QueryClient

const cardActions = () => qc.getQueryData(['conflict-actions', D]) ?? []

function seed() {
  qc.setQueryData(dayQueryKey(D), h.db.getDay(D))
}

function server(id = E) {
  return h.db.getDay(D).entries.find((e) => e.id === id)
}

/** Releases held requests until `p` settles. */
async function drain<T>(p: Promise<T>): Promise<T> {
  let done = false
  void p.finally(() => (done = true))
  for (let i = 0; i < 200 && !done; i++) {
    await new Promise((r) => setTimeout(r, 0))
    h.gates.shift()?.()
  }
  return p
}

const calls = (path: string) => h.calls.filter((c) => c.path === path)
const cidsSent = (path: string) => calls(path).map((c) => (c.init as { body: { correlation_id: string } }).body.correlation_id)

beforeEach(() => {
  h.db = new MockDb()
  h.hold = false
  h.gates = []
  h.calls = []
  h.toasts = []
  h.onToast = undefined
  h.aborted = 0
  qc = new QueryClient()
  resetCommandState()
  undoStore.set(emptyUndo)
  seed()
})

describe('undo and redo', () => {
  it.each(['undo', 'redo'] as const)('empty %s leaves the drawer idle and skips the day refresh', async (dir) => {
    const c = createDayCommands(qc, D)
    const read = vi.fn(() => h.db.getDay(D))
    const observer = new QueryObserver(qc, { queryKey: dayQueryKey(D), queryFn: read, refetchOnMount: false })
    onTestFinished(observer.subscribe(() => {}))

    const result = c[dir]()
    expect(conflictPending(qc, { date: D, id: 'c-1' })).toBe(false)
    await result
    expect(cardActions()).toEqual([])
    expect(calls(`/api/${dir}`)).toHaveLength(0)
    expect(read).not.toHaveBeenCalled()
  })

  it('an empty redo queued behind an edit never locks the drawer', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const edit = c.move([E], HOUR, 'moved')
    const redo = c.redo()
    expect(conflictPending(qc, { date: D, id: 'c-1' })).toBe(false)
    await drain(Promise.all([edit, redo]))
    expect(calls('/api/redo')).toHaveLength(0)
    expect(cardActions()).toEqual([])
  })

  it('two quick undos undo two different steps, newest first; redo replays them', async () => {
    const c = createDayCommands(qc, D)
    await c.move([E], HOUR, 'moved')
    await c.move([E], HOUR, 'moved')
    const [s1, s2] = undoStore.get().undo
    await Promise.all([c.undo(), c.undo()]) // the second is queued behind the first
    expect(cidsSent('/api/undo')).toEqual([s2.ids[0], s1.ids[0]])
    expect(server()).toMatchObject({ start: '2026-11-02T19:00:00Z', end: '2026-11-02T20:00:00Z' })
    expect(undoStore.get()).toEqual({ undo: [], redo: [s2, s1] })
    await c.redo()
    expect(cidsSent('/api/redo')).toEqual([s1.ids[0]])
    expect(server()).toMatchObject({ start: '2026-11-02T20:00:00Z' })
  })

  it('an undo pressed while an edit is in flight undoes that edit', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const edit = c.move([E], HOUR, 'moved')
    const undo = c.undo()
    await drain(Promise.all([edit, undo]))
    expect(cidsSent('/api/undo')).toHaveLength(1)
    expect(server()).toMatchObject({ start: '2026-11-02T19:00:00Z' })
    expect(undoStore.get().undo).toEqual([])
    expect(undoStore.get().redo).toHaveLength(1)
  })

  it('drops a step the server refuses for good (404, 409), with a toast, so the stack never jams', async () => {
    const c = createDayCommands(qc, D)
    undoStore.set({ undo: [{ ids: ['unknown-cid'] }], redo: [] })
    await c.undo()
    expect(undoStore.get()).toEqual({ undo: [], redo: [] })

    await c.move([E], HOUR, 'moved')
    const step = undoStore.get().undo[0]
    h.db.undo(step.ids[0]) // undone elsewhere: the server now refuses it with 409 already_undone
    h.toasts = []
    await c.undo()
    expect(undoStore.get()).toEqual({ undo: [], redo: [] })
    expect(h.toasts.map((t) => t.message)).toEqual(['That change can no longer be undone.'])
  })

  it('keeps a step refused because the day is approved (423)', async () => {
    const c = createDayCommands(qc, D)
    await c.move([E], HOUR, 'moved')
    const step = undoStore.get().undo[0]
    h.db.approve(D, h.db.getDay(D).entries_hash!)
    await c.undo()
    expect(undoStore.get().undo).toEqual([step])
  })
})

describe('expected versions', () => {
  it('uses the version seen at gesture start, so a server change in between is a 409', async () => {
    const c = createDayCommands(qc, D)
    const seen = server()!.version
    h.db.bumpVersion(E) // changed elsewhere ...
    seed() // ... and a refetch brought the new version into the cache before the drop
    await c.setRange(E, { start: parseInstant('2026-11-02T20:00:00Z'), end: parseInstant('2026-11-02T21:00:00Z') }, 'x', { [E]: seen })
    expect(server()).toMatchObject({ start: '2026-11-02T19:00:00Z' })
    expect(h.toasts.map((t) => t.message).join()).toMatch(/changed in another window/)
  })

  it('a gesture that started before our own previous write returned is not a conflict', async () => {
    const c = createDayCommands(qc, D)
    const seen = server()!.version // grab starts while the first move is still in flight ...
    await c.move([E], HOUR, 'first') // ... which then returns version 2
    await c.setRange(E, { start: parseInstant('2026-11-02T21:00:00Z'), end: parseInstant('2026-11-02T22:00:00Z') }, 'x', { [E]: seen })
    expect(server()).toMatchObject({ start: '2026-11-02T21:00:00Z', version: 3 })
    expect(h.toasts).toEqual([])
  })

  it('chains on a queued predecessor instead of its own stale capture', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const a = c.move([E], HOUR, 'a', { [E]: 1 })
    const b = c.move([E], HOUR, 'b', { [E]: 1 })
    await drain(Promise.all([a, b]))
    expect(server()).toMatchObject({ start: '2026-11-02T21:00:00Z', version: 3 })
    expect(h.toasts).toEqual([])
  })
})

describe('cache and refetch', () => {
  it('cancels in-flight refetches before merging and refetches only when the queue drains', async () => {
    const c = createDayCommands(qc, D)
    const invalidate = vi.spyOn(qc, 'invalidateQueries')
    const cancel = vi.spyOn(qc, 'cancelQueries')
    h.hold = true
    const all = Promise.all([c.move([E], HOUR, '1'), c.move([E], HOUR, '2'), c.move([E], HOUR, '3')])
    let sawInvalidateEarly = false
    let done = false
    void all.finally(() => (done = true))
    for (let i = 0; i < 200 && !done; i++) {
      await new Promise((r) => setTimeout(r, 0))
      if (!done && invalidate.mock.calls.length) sawInvalidateEarly = true
      h.gates.shift()?.()
    }
    await all
    await new Promise((r) => setTimeout(r, 0))
    expect(sawInvalidateEarly).toBe(false)
    expect(invalidate).toHaveBeenCalledTimes(1)
    expect(cancel.mock.calls.length).toBeGreaterThanOrEqual(3)
    expect(qc.getQueryData<DayModel>(dayQueryKey(D))!.entries[0]).toMatchObject({ version: 4, start: '2026-11-02T22:00:00Z' })
  })

  it('invalidates the day after a 423 so the locked status shows', async () => {
    const c = createDayCommands(qc, D)
    h.db.approve(D, h.db.getDay(D).entries_hash!)
    const invalidate = vi.spyOn(qc, 'invalidateQueries')
    await c.move([E], HOUR, 'moved')
    expect(invalidate).toHaveBeenCalled()
    expect(h.toasts.map((t) => t.message).join()).toMatch(/approved/)
    expect(undoStore.get().undo).toEqual([])
  })
})

describe('multi-delete', () => {
  async function threeEntries(c: ReturnType<typeof createDayCommands>) {
    const a = (await c.create({ start: parseInstant('2026-11-02T15:00:00Z'), end: parseInstant('2026-11-02T15:30:00Z') }))!
    const b = (await c.create({ start: parseInstant('2026-11-02T16:00:00Z'), end: parseInstant('2026-11-02T16:30:00Z') }))!
    undoStore.set(emptyUndo)
    return [a, b, E]
  }

  it('is one request, one correlation id and one undo step that restores every entry', async () => {
    const c = createDayCommands(qc, D)
    const ids = await threeEntries(c)
    h.calls = []
    await c.remove(ids)
    expect(calls('/api/entries/delete')).toHaveLength(1)
    expect(h.db.getDay(D).entries).toHaveLength(0)
    expect(undoStore.get().undo).toEqual([{ ids: [expect.any(String)] }])
    await c.undo()
    expect(h.db.getDay(D).entries).toHaveLength(3)
    expect(cidsSent('/api/undo')).toHaveLength(1)
  })

  it('is all or nothing: one stale version deletes nothing, with one toast', async () => {
    const c = createDayCommands(qc, D)
    const [a, b] = await threeEntries(c)
    h.db.bumpVersion(b) // the batch will be a 409
    await c.remove([a, b, E])
    expect(h.db.getDay(D).entries).toHaveLength(3)
    expect(h.toasts).toHaveLength(1)
    expect(undoStore.get().undo).toEqual([])
  })

  it('deletes a single entry with DELETE /api/entries/{id}', async () => {
    const c = createDayCommands(qc, D)
    h.calls = []
    await c.remove([E])
    expect(calls('/api/entries/{id}').filter((x) => x.method === 'DELETE')).toHaveLength(1)
    expect(h.db.getDay(D).entries).toHaveLength(0)
  })
})

describe('inputs_hash freshness', () => {
  it('an accept queued right behind a create sends the hash the create returned', async () => {
    const c = createDayCommands(qc, D)
    const stale = qc.getQueryData<DayModel>(dayQueryKey(D))!.inputs_hash
    h.hold = true
    const create = c.create({ start: parseInstant('2026-11-02T14:00:00Z'), end: parseInstant('2026-11-02T14:30:00Z') })
    const accept = c.accept([h.db.getDay(D).proposals[0].id])
    await drain(Promise.all([create, accept]))
    const sent = calls('/api/days/{date}/accept').map((x) => (x.init as { body: { inputs_hash: string } }).body.inputs_hash)
    expect(sent).toHaveLength(1)
    expect(sent[0]).not.toBe(stale)
    expect(h.toasts).toEqual([])
    expect(h.db.getDay(D).entries.filter((e) => e.origin === 'proposal')).toHaveLength(1)
  })

  it('two quick accepts both succeed', async () => {
    const c = createDayCommands(qc, D)
    const [p1, p2] = h.db.getDay(D).proposals
    h.hold = true
    const a1 = c.accept([p1.id])
    const a2 = c.accept([p2.id])
    await drain(Promise.all([a1, a2]))
    expect(h.toasts).toEqual([])
    expect(h.db.getDay(D).entries.filter((e) => e.origin === 'proposal')).toHaveLength(2)
    expect(undoStore.get().undo).toHaveLength(2)
  })

  it('a second accept all while the first is pending accepts nothing twice', async () => {
    const c = createDayCommands(qc, D)
    const n = h.db.getDay(D).proposals.length
    h.hold = true
    const a1 = c.accept('all')
    const a2 = c.accept('all')
    // One local entry per suggestion, not two.
    expect(applyOps([], overlayStore.get(D), resolveId)).toHaveLength(n)
    await drain(Promise.all([a1, a2]))
    expect(calls('/api/days/{date}/accept')).toHaveLength(1)
    expect(h.toasts).toEqual([{ message: 'There are no suggestions to accept.', level: 'warning' }])
    expect(h.db.getDay(D).entries.filter((e) => e.origin === 'proposal')).toHaveLength(n)
    expect(undoStore.get().undo).toHaveLength(1)
  })

  it('accept all after a pending dismiss accepts and counts only the rest', async () => {
    const c = createDayCommands(qc, D)
    const ps = h.db.getDay(D).proposals
    const n = ps.length
    vi.mocked(announce).mockClear()
    h.hold = true
    const d = c.dismiss([ps[0].id])
    const a = c.accept('all')
    expect(applyOps([], overlayStore.get(D), resolveId)).toHaveLength(n - 1)
    await drain(Promise.all([d, a]))
    expect(h.toasts).toEqual([])
    expect(h.db.getDay(D).entries.filter((e) => e.origin === 'proposal')).toHaveLength(n - 1)
    expect(vi.mocked(announce).mock.calls.map((x) => x[0])).toContain(`${n - 1} suggestions accepted.`)
  })

  it('accepting a suggestion a pending command consumed sends nothing', async () => {
    const c = createDayCommands(qc, D)
    const [p1, p2] = h.db.getDay(D).proposals
    h.hold = true
    const a1 = c.accept([p1.id])
    const a2 = c.accept([p1.id, p2.id])
    await drain(Promise.all([a1, a2]))
    const sent = calls('/api/days/{date}/accept').map((x) => (x.init as { body: { proposal_ids: string[] } }).body.proposal_ids)
    expect(sent).toEqual([[p1.id], [p2.id]])
    expect(h.toasts).toEqual([])
  })

  it('a successful accept or dismiss drops its suggestions from the cached day before any refetch', async () => {
    const c = createDayCommands(qc, D)
    const [p1, p2] = h.db.getDay(D).proposals
    const cached = () => qc.getQueryData<DayModel>(dayQueryKey(D))!.proposals.map((p) => p.id)
    await c.accept([p1.id])
    expect(cached()).not.toContain(p1.id)
    expect(overlayStore.get(D)).toEqual([])
    await c.dismiss([p2.id])
    expect(cached()).not.toContain(p2.id)
  })

  it('a failed accept keeps its suggestions in the cached day', async () => {
    const c = createDayCommands(qc, D)
    const [p1] = h.db.getDay(D).proposals
    h.db.createEntry({ start: '2026-11-02T14:00:00Z', end: '2026-11-02T14:30:00Z' }) // another window: stale hash
    await c.accept([p1.id])
    expect(h.toasts.map((t) => t.level)).toEqual(['warning'])
    expect(qc.getQueryData<DayModel>(dayQueryKey(D))!.proposals.map((p) => p.id)).toContain(p1.id)
  })

  it('a stale hash is still a 409', async () => {
    const c = createDayCommands(qc, D)
    h.db.createEntry({ start: '2026-11-02T14:00:00Z', end: '2026-11-02T14:30:00Z' }) // another window
    await c.accept('all')
    expect(h.toasts.map((t) => t.level)).toEqual(['warning'])
  })
})

describe('approved days and patches', () => {
  it('reopen() reopens the day and retries the edit refused with 423', async () => {
    const c = createDayCommands(qc, D)
    h.db.approve(D, h.db.getDay(D).entries_hash!)
    seed()
    const before = server()!.start
    await c.move([E], HOUR, 'moved')
    expect(server()!.start).toBe(before)
    expect(await c.reopen()).toBe(true)
    expect(h.db.getDay(D).status).toBe('open')
    expect(parseInstant(server()!.start) - parseInstant(before)).toBe(HOUR)
    expect(undoStore.get().undo).toHaveLength(1)
  })

  it('a refused edit is forgotten once the day is open again (reopened elsewhere)', async () => {
    const c = createDayCommands(qc, D)
    h.db.approve(D, h.db.getDay(D).entries_hash!)
    seed()
    await c.move([E], HOUR, 'moved')
    h.db.reopen(D) // elsewhere
    forgetRefused(D) // what the day view does when the day shows up open
    const before = server()!.start
    h.db.approve(D, h.db.getDay(D).entries_hash!)
    expect(await c.reopen()).toBe(true)
    expect(server()!.start).toBe(before) // nothing retried
  })

  it('reopen() without a refused edit only reopens', async () => {
    const c = createDayCommands(qc, D)
    h.db.approve(D, h.db.getDay(D).entries_hash!)
    expect(await c.reopen()).toBe(true)
    expect(h.db.getDay(D).status).toBe('open')
    expect(undoStore.get().undo).toEqual([])
  })

  it('a null task_id clears the task locally and on the server', () => {
    const e = { ...server()!, task_id: 't-1', project_id: 'p-1' }
    expect(applyPatch(e, { task_id: null }).task_id).toBeUndefined()
    expect(applyPatch(e, { task_id: null }).project_id).toBe('p-1')
    expect(applyPatch(e, {}).task_id).toBe('t-1')
    const r = h.db.patchEntry(E, { expected_version: server()!.version, task_id: null })
    expect(r.status).toBe(200)
    expect(server()!.task_id).toBeUndefined()
  })
})

describe('gaps and conflicts (WP L)', () => {
  const multitasking = () => h.db.getDay(D).conflicts.find((c) => c.kind === 'multitasking')!
  const spans = () => h.db.getDay(D).entries.map((e) => `${e.start}/${e.end} ${e.project_id ?? ''}`).sort()

  it('giving a conflict to one candidate is one command and one undo step', async () => {
    const c = createDayCommands(qc, D)
    const conflict = multitasking()
    const before = spans()
    expect(await c.resolveConflict(conflict.id, 'give', { candidate_id: conflict.candidates[0].candidate_id })).toBe(true)
    expect(calls('/api/days/{date}/conflicts/{id}/resolve')[0].init).toMatchObject({ body: { resolution: 'give', candidate_id: conflict.candidates[0].candidate_id } })
    expect(calls('/api/days/{date}/conflicts/{id}/resolve')).toHaveLength(1)
    expect(undoStore.get().undo).toHaveLength(1)
    const made = h.db.getDay(D).entries.find((e) => e.start === conflict.start)!
    expect(made).toMatchObject({ end: conflict.end, project_id: conflict.candidates[0].key.project_id, task_id: conflict.candidates[0].key.task_id })
    expect(h.db.getDay(D).conflicts.map((x) => x.id)).not.toContain(conflict.id)
    await c.undo()
    expect(spans()).toEqual(before)
    expect(h.db.getDay(D).conflicts.map((x) => x.id)).toContain(conflict.id)
  })

  it('requires a unique legacy selector and gives candidate ID precedence in the mock daemon', () => {
    const getDay = h.db.getDay.bind(h.db)
    const spy = vi.spyOn(h.db, 'getDay').mockImplementation((date) => {
      const day = getDay(date)
      const conflict = day.conflicts.find((c) => c.kind === 'multitasking')
      if (conflict) conflict.candidates.push({ ...conflict.candidates[1], candidate_id: 'cc-other', label: 'Other branch' })
      return day
    })
    onTestFinished(() => spy.mockRestore())
    const { id, candidates: [meeting, activity] } = multitasking()
    const legacy = { resolution: 'give', key: activity.key, rule_id: activity.rule_id } as const
    expect(h.db.resolveConflict(D, id, legacy)).toMatchObject({ status: 422, body: { detail: expect.stringContaining('candidate_id') } })
    const unique = { resolution: 'give', key: meeting.key } as const
    expect(h.db.resolveConflict(D, id, { ...unique, candidate_id: 'cc-obsolete' })).toMatchObject({
      status: 409, body: { errors: [{ location: 'reason', message: 'party_gone', value: 'party_gone' }] },
    })
    expect(h.db.resolveConflict(D, id, unique)).toMatchObject({ status: 200, body: { entries: [{ description: meeting.label }] } })
  })

  it('splitting evenly gives each candidate half, as one undo step', async () => {
    const c = createDayCommands(qc, D)
    const conflict = multitasking()
    const mid = new Date((parseInstant(conflict.start) + parseInstant(conflict.end)) / 2).toISOString().replace('.000Z', 'Z')
    const candidate_ids = conflict.candidates.map((x) => x.candidate_id)
    expect(await c.resolveConflict(conflict.id, 'split_even', { candidate_ids })).toBe(true)
    expect(calls('/api/days/{date}/conflicts/{id}/resolve')[0].init).toMatchObject({ body: { resolution: 'split_even', candidate_ids } })
    const made = h.db.getDay(D).entries.filter((e) => parseInstant(e.start) >= parseInstant(conflict.start) && parseInstant(e.end) <= parseInstant(conflict.end))
    expect(made.map((e) => [e.start, e.end, e.project_id])).toEqual([
      [conflict.start, mid, conflict.candidates[0].key.project_id],
      [mid, conflict.end, conflict.candidates[1].key.project_id],
    ])
    expect(undoStore.get().undo).toHaveLength(1)
    await c.undo()
    expect(h.db.getDay(D).entries).toHaveLength(1)
  })

  it('refetches when an unseen candidate with the same key joins a split', async () => {
    const c = createDayCommands(qc, D)
    const seen = multitasking()
    const candidate_ids = seen.candidates.map((x) => x.candidate_id)
    const getDay = h.db.getDay.bind(h.db)
    const spy = vi.spyOn(h.db, 'getDay').mockImplementation((date) => {
      const day = getDay(date)
      const conflict = day.conflicts.find((x) => x.id === seen.id)
      if (conflict) conflict.candidates.push({ ...conflict.candidates[1], candidate_id: 'cc-third' })
      return day
    })
    onTestFinished(() => spy.mockRestore())
    const observer = new QueryObserver(qc, {
      queryKey: dayQueryKey(D),
      queryFn: async () => h.db.getDay(D),
      refetchOnMount: false,
    })
    onTestFinished(observer.subscribe(() => {}))
    const before = spans()
    expect(await c.resolveConflict(seen.id, 'split_even', { candidate_ids })).toBe(false)
    expect(h.toasts.at(-1)?.message).toBe('This conflict changed; here is the latest')
    await vi.waitFor(() => expect(observer.getCurrentResult().data?.conflicts.find((x) => x.id === seen.id)?.candidates).toHaveLength(3))
    expect(spans()).toEqual(before)
    expect(undoStore.get().undo).toEqual([])
  })

  it.each(['ignore', 'give', 'split_even'] as const)('keeps only the %s card pending until the refetch supplies the new conflicts', async (action) => {
    const c = createDayCommands(qc, D)
    const seen = multitasking()
    let release!: () => void
    const gate = new Promise<void>((resolve) => { release = resolve })
    const observer = new QueryObserver(qc, {
      queryKey: dayQueryKey(D),
      queryFn: async () => {
        await gate
        return h.db.getDay(D)
      },
      refetchOnMount: false,
    })
    const unsubscribe = observer.subscribe(() => {})
    onTestFinished(() => {
      unsubscribe()
      release()
    })
    const result = action === 'ignore'
      ? await c.ignoreConflict(seen.id)
      : await c.resolveConflict(seen.id, action, action === 'give'
        ? { candidate_id: seen.candidates[0].candidate_id }
        : { candidate_ids: seen.candidates.map((x) => x.candidate_id) })
    const pending = (id: string) => conflictPending(qc, { date: D, id })
    expect(result).toBe(true)
    expect(observer.getCurrentResult().isFetching).toBe(true)
    expect(observer.getCurrentResult().data?.conflicts.map((x) => x.id)).toContain(seen.id)
    expect(pending(seen.id)).toBe(true)
    expect(pending('c-2')).toBe(false)
    expect(await c.ignoreConflict(seen.id)).toBe(false)
    expect(undoStore.get().undo).toHaveLength(1)
    release()
    await vi.waitFor(() => expect(observer.getCurrentResult().isFetching).toBe(false))
    expect(pending(seen.id)).toBe(false)
    expect(observer.getCurrentResult().data?.conflicts.map((x) => x.id)).not.toContain(seen.id)
  })

  it('keeps the first card pending when acting on a second card cancels the first refresh', async () => {
    const c = createDayCommands(qc, D)
    const [first, second] = h.db.getDay(D).conflicts
    const read = vi.fn(async () => h.db.getDay(D))
    let release!: () => void
    const gate = new Promise<void>((resolve) => { release = resolve })
    read.mockImplementationOnce(async () => {
      await gate
      return h.db.getDay(D)
    })
    const observer = new QueryObserver(qc, { queryKey: dayQueryKey(D), queryFn: read, refetchOnMount: false })
    onTestFinished(observer.subscribe(() => {}))
    const pending = (id: string) => conflictPending(qc, { date: D, id })
    await c.ignoreConflict(first.id)
    expect(read).toHaveBeenCalledOnce()
    h.hold = true
    const secondWrite = c.ignoreConflict(second.id)
    release()
    await vi.waitFor(() => expect(h.gates).toHaveLength(1))
    expect(pending(first.id)).toBe(true)
    expect(pending(second.id)).toBe(true)
    expect(observer.getCurrentResult().data?.conflicts).toEqual([first, second])
    await drain(secondWrite)
    await vi.waitFor(() => expect(observer.getCurrentResult().data?.conflicts).toEqual([]))
    expect(pending(first.id)).toBe(false)
    expect(pending(second.id)).toBe(false)
  })

  it.each(['paused', 'offline', 'timeout', 'error'] as const)('releases a card with feedback when confirmation ends in %s', async (reason) => {
    vi.useFakeTimers()
    const c = createDayCommands(qc, D)
    const { id } = multitasking()
    const read = vi.fn(async (): Promise<DayModel> => {
      if (reason === 'error') throw new Error('unavailable')
      return new Promise(() => {})
    })
    const observer = new QueryObserver(qc, { queryKey: dayQueryKey(D), queryFn: read, refetchOnMount: false, retry: false })
    const unsubscribe = observer.subscribe(() => {})
    try {
      if (reason === 'paused') onlineManager.setOnline(false)
      expect(await c.ignoreConflict(id)).toBe(true)
      if (reason === 'paused') {
        expect(observer.getCurrentResult().isPaused).toBe(true)
        expect(read).not.toHaveBeenCalled()
      }
      if (reason === 'offline') {
        expect(read).toHaveBeenCalledOnce()
        onlineManager.setOnline(false)
      }
      if (reason === 'timeout') {
        expect(conflictPending(qc, { date: D, id })).toBe(true)
        await vi.advanceTimersByTimeAsync(10_000)
      }
      expect(conflictPending(qc, { date: D, id })).toBe(false)
      expect(cardActions()).toContainEqual(expect.objectContaining({ id, status: 'failed' }))
    } finally {
      unsubscribe()
      await qc.cancelQueries()
      onlineManager.setOnline(true)
      vi.useRealTimers()
    }
  })

  it.each(['navigate', 'unmount'] as const)('clears pending and failed marks on %s, even if a write replies later', async (leave) => {
    const c = createDayCommands(qc, D)
    const [first, second] = h.db.getDay(D).conflicts
    const observer = new QueryObserver(qc, { queryKey: dayQueryKey(D), queryFn: () => h.db.getDay(D), refetchOnMount: false })
    const unsubscribe = observer.subscribe(() => {})
    onTestFinished(unsubscribe)
    vi.spyOn(h.db, 'ignoreConflict').mockImplementationOnce(() => { throw new Error('unavailable') })
    expect(await c.ignoreConflict(first.id)).toBe(false)
    h.hold = true
    const write = c.ignoreConflict(second.id)
    expect(cardActions()).toHaveLength(2)
    if (leave === 'navigate') {
      const next = '2026-11-03'
      observer.setOptions({ queryKey: dayQueryKey(next), queryFn: () => h.db.getDay(next) })
    } else unsubscribe()
    expect(cardActions()).toEqual([])
    expect(await c.ignoreConflict(second.id)).toBe(false)
    await drain(write)
    expect(cardActions()).toEqual([])
  })

  it.each(['offline', 'timeout'] as const)('rejects duplicate writes when %s interrupts feedback during a slow write', async (reason) => {
    vi.useFakeTimers()
    try {
      const c = createDayCommands(qc, D)
      const { id } = multitasking()
      h.hold = true
      const first = c.ignoreConflict(id)
      expect(await c.ignoreConflict(id)).toBe(false)
      expect(h.gates).toHaveLength(1)
      if (reason === 'offline') onlineManager.setOnline(false)
      else await vi.advanceTimersByTimeAsync(10_000)
      expect(cardActions()).toContainEqual(expect.objectContaining({ id, status: 'failed' }))
      expect(conflictPending(qc, { date: D, id })).toBe(false)
      expect(await c.ignoreConflict(id)).toBe(false)
      expect(calls('/api/days/{date}/conflicts/{id}/ignore')).toHaveLength(1)
      h.gates.shift()!()
      expect(await first).toBe(true)
      expect(conflictPending(qc, { date: D, id })).toBe(false)
    } finally {
      onlineManager.setOnline(true)
      vi.useRealTimers()
    }
  })

  it('drops a stale write failure when the confirming read removes the card', async () => {
    const c = createDayCommands(qc, D)
    const { id } = multitasking()
    const observer = new QueryObserver(qc, { queryKey: dayQueryKey(D), queryFn: () => h.db.getDay(D), refetchOnMount: false })
    onTestFinished(observer.subscribe(() => {}))
    h.db.ignoreConflict(D, id)
    expect(await c.resolveConflict(id, 'give', { candidate_id: 'stale' })).toBe(false)
    await vi.waitFor(() => expect(observer.getCurrentResult().data?.conflicts.some((card) => card.id === id)).toBe(false))
    expect(cardActions()).toEqual([])
  })

  it('releases a failed write immediately even while its day refresh is in flight', async () => {
    const c = createDayCommands(qc, D)
    const seen = multitasking()
    let release!: () => void
    const gate = new Promise<void>((resolve) => { release = resolve })
    const observer = new QueryObserver(qc, {
      queryKey: dayQueryKey(D),
      queryFn: () => gate.then(() => h.db.getDay(D)),
      refetchOnMount: false,
    })
    onTestFinished(observer.subscribe(() => {}))
    vi.spyOn(h.db, 'ignoreConflict').mockImplementationOnce(() => { throw new Error('offline') })
    const write = c.ignoreConflict(seen.id)
    expect(conflictPending(qc, { date: D, id: seen.id })).toBe(true)
    expect(await write).toBe(false)
    expect(observer.getCurrentResult().isFetching).toBe(true)
    expect(conflictPending(qc, { date: D, id: seen.id })).toBe(false)
    expect(observer.getCurrentResult().data?.conflicts).toContainEqual(seen)
    expect(h.toasts.at(-1)?.level).toBe('error')
    release()
  })

  it('ignoring a conflict and marking a gap are undoable steps', async () => {
    const c = createDayCommands(qc, D)
    const conflict = multitasking()
    await c.ignoreConflict(conflict.id)
    expect(h.db.getDay(D).conflicts.map((x) => x.id)).not.toContain(conflict.id)
    const gap = h.db.getDay(D).gaps[0]
    await c.markGap({ start: parseInstant(gap.start), end: parseInstant(gap.end) }, 'break')
    expect(h.db.getDay(D).gap_marks.filter((g) => g.start === gap.start && g.kind === 'break')).toHaveLength(1)
    expect(undoStore.get().undo).toHaveLength(2)
    await c.undo()
    expect(h.db.getDay(D).gap_marks.filter((g) => g.start === gap.start)).toHaveLength(0)
    await c.undo()
    expect(h.db.getDay(D).conflicts.map((x) => x.id)).toContain(conflict.id)
  })

  it('keeps the last loaded conflicts when undoing Ignore and the refresh fails', async () => {
    const c = createDayCommands(qc, D)
    const seen = multitasking()
    const read = vi.fn(async () => h.db.getDay(D))
    const observer = new QueryObserver(qc, { queryKey: dayQueryKey(D), queryFn: read, refetchOnMount: false, retry: false })
    onTestFinished(observer.subscribe(() => {}))
    await c.ignoreConflict(seen.id)
    await vi.waitFor(() => expect(observer.getCurrentResult().data?.conflicts).not.toContainEqual(seen))

    // Another tab books this interval. Undoing Ignore can no longer bring the conflict back.
    expect(h.db.createEntry({ start: seen.start, end: seen.end }).status).toBe(201)
    read.mockRejectedValueOnce(new Error('Day refresh failed'))
    await c.undo()
    await vi.waitFor(() => expect(observer.getCurrentResult().isRefetchError).toBe(true))
    expect(h.db.getDay(D).ignored_conflict_ids).not.toContain(seen.id)
    expect(h.db.getDay(D).conflicts).not.toContainEqual(seen)
    expect(observer.getCurrentResult().data?.conflicts).not.toContainEqual(seen)
    expect(conflictPending(qc, { date: D, id: seen.id })).toBe(false)
  })

  it('locks the invoking drawer during replay and the affected day during its confirming read', async () => {
    const c = createDayCommands(qc, D)
    const seen = multitasking()
    const other = h.db.getDay(D).conflicts.find((card) => card.id !== seen.id)!
    const read = vi.fn(async () => h.db.getDay(D))
    const observer = new QueryObserver(qc, { queryKey: dayQueryKey(D), queryFn: read, refetchOnMount: false })
    onTestFinished(observer.subscribe(() => {}))
    const present = () => observer.getCurrentResult().data?.conflicts.some((card) => card.id === seen.id)
    const pending = () => conflictPending(qc, { date: D, id: other.id })
    await c.ignoreConflict(seen.id)
    await vi.waitFor(() => expect(present()).toBe(false))

    // Undo history follows the user when they navigate to another day.
    const history = createDayCommands(qc, '2026-11-03')
    for (const dir of ['undo', 'redo'] as const) {
      vi.spyOn(h.db, dir).mockImplementationOnce(() => { throw new Error('offline') })
      await history[dir]()
      expect(pending()).toBe(false)
      expect(h.toasts.at(-1)?.message).toBe('Could not reach the tally daemon.')
      let release!: () => void
      const gate = new Promise<void>((resolve) => { release = resolve })
      read.mockImplementationOnce(() => gate.then(() => h.db.getDay(D)))
      h.hold = true
      const write = history[dir]()
      expect(pending()).toBe(false)
      expect(conflictPending(qc, { date: '2026-11-03', id: other.id })).toBe(true)
      expect(await history.ignoreConflict(other.id)).toBe(false)
      await drain(write)
      h.hold = false
      expect(pending()).toBe(true)
      expect(present()).toBe(dir === 'redo')
      release()
      await vi.waitFor(() => expect(pending()).toBe(false))
      expect(present()).toBe(dir === 'undo')
    }
  })

  it('drops a history lock when its drawer unmounts before the reply', async () => {
    const c = createDayCommands(qc, D)
    const id = multitasking().id
    const yesterday = '2026-11-01'
    // Another observer keeps today's query active after its drawer unmounts.
    const observer = new QueryObserver(qc, { queryKey: dayQueryKey(D), queryFn: (): Promise<DayModel> => new Promise(() => {}), refetchOnMount: false })
    onTestFinished(observer.subscribe(() => {}))
    await c.move([E], HOUR, 'moved')
    h.hold = true
    const undo = c.undo()
    await vi.waitFor(() => expect(h.gates).toHaveLength(1))
    expect(conflictPending(qc, { date: D, id })).toBe(true)
    expect(conflictPending(qc, { date: yesterday, id })).toBe(false)
    clearConflictActions(qc, D)
    expect(cardActions()).toEqual([])
    h.gates.shift()!()
    await undo
    expect(observer.getCurrentResult().isFetching).toBe(true)
    expect(cardActions()).toEqual([])
    expect(conflictPending(qc, { date: yesterday, id })).toBe(false)
  })

  it('bounds confirmation for history from an ordinary entry edit', async () => {
    vi.useFakeTimers()
    const c = createDayCommands(qc, D)
    const { id } = multitasking()
    const observer = new QueryObserver(qc, {
      queryKey: dayQueryKey(D), queryFn: (): Promise<DayModel> => new Promise(() => {}), refetchOnMount: false,
    })
    const unsubscribe = observer.subscribe(() => {})
    try {
      await c.move([E], HOUR, 'moved')
      const write = c.undo()
      expect(conflictPending(qc, { date: D, id })).toBe(true)
      await write
      expect(observer.getCurrentResult().isFetching).toBe(true)
      expect(conflictPending(qc, { date: D, id })).toBe(true)
      await vi.advanceTimersByTimeAsync(10_000)
      expect(conflictPending(qc, { date: D, id })).toBe(false)
      expect(cardActions()).toContainEqual(expect.objectContaining({ date: D, status: 'failed' }))
    } finally {
      unsubscribe()
      await qc.cancelQueries()
      vi.useRealTimers()
    }
  })

  it('a resolution on an approved day is refused with 423 and records no step', async () => {
    const c = createDayCommands(qc, D)
    h.db.approve(D, h.db.getDay(D).entries_hash!)
    expect(await c.resolveConflict(multitasking().id, 'give', { candidate_id: multitasking().candidates[1].candidate_id })).toBe(false)
    expect(undoStore.get().undo).toEqual([])
    expect(h.toasts.at(-1)?.message).toMatch(/approved/)
  })

  it('a conflict already resolved (409 conflict_gone) refetches without dropping the queue', async () => {
    const c = createDayCommands(qc, D)
    const candidate_id = multitasking().candidates[0].candidate_id
    h.hold = true
    const gone = c.resolveConflict('c-gone', 'give', { candidate_id })
    const move = c.move([E], HOUR, 'moved') // queued behind it, unrelated
    await drain(Promise.all([gone, move]))
    expect(await gone).toBe(false)
    expect(h.toasts.map((t) => t.message)).toContain('This conflict changed; here is the latest')
    expect(h.toasts.some((t) => /another window/.test(t.message))).toBe(false)
    expect(server()).toMatchObject({ start: '2026-11-02T20:00:00Z' }) // the move still ran
  })

  it('a party that is gone (409 party_gone) is treated the same way', async () => {
    const c = createDayCommands(qc, D)
    expect(await c.resolveConflict(multitasking().id, 'give', { candidate_id: 'cc-stale' })).toBe(false)
    expect(h.toasts.at(-1)?.message).toBe('This conflict changed; here is the latest')
    expect(undoStore.get().undo).toEqual([])
  })

  it('an edit returns the fresh entries_hash, so an approve right after it is not stale', async () => {
    const c = createDayCommands(qc, D)
    const before = qc.getQueryData<DayModel>(dayQueryKey(D))!.entries_hash
    await c.move([E], HOUR, 'moved')
    const cached = qc.getQueryData<DayModel>(dayQueryKey(D))!.entries_hash
    expect(cached).not.toBe(before)
    expect(cached).toBe(h.db.getDay(D).entries_hash)
    expect(h.db.approve(D, cached!).status).toBe(200)
  })
})

describe('temporary ids (an action on an entry the server has not confirmed yet)', () => {
  const tick = () => new Promise((r) => setTimeout(r, 0))
  /** The entries as the view shows them: the cache with every pending edit applied. */
  const visible = () => applyOps(qc.getQueryData<DayModel>(dayQueryKey(D))!.entries, overlayStore.get(D), resolveId)
  const tmpIds = () => visible().filter((e) => e.id.startsWith('tmp-')).map((e) => e.id)
  const ranges = () => h.db.getDay(D).entries.map((e) => `${e.start}/${e.end}`).sort()
  /** Releases the oldest held reply and lets the queue move on. */
  async function releaseOne() {
    for (let i = 0; i < 50 && h.gates.length === 0; i++) await tick()
    h.gates.shift()!()
    for (let i = 0; i < 20; i++) await tick()
  }
  const announced = () => vi.mocked(announce).mock.calls.map((c) => c[0])

  beforeEach(() => vi.mocked(announce).mockClear())

  it('M pressed before the split returns merges with the new half by its server id; one undo step each', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const s = c.split(E, parseInstant('2026-11-02T19:30:00Z'))
    const [tmp] = tmpIds()
    expect(tmp).toBeDefined()
    const m = c.merge(E, tmp)
    await drain(Promise.all([s, m]))
    const sent = calls('/api/entries/merge').map((x) => (x.init as { body: { entry_ids: string[] } }).body.entry_ids)
    expect(sent).toHaveLength(1)
    expect(sent[0][0]).toBe(E)
    expect(sent[0][1]).not.toMatch(/^tmp-/)
    expect(resolveId(tmp)).toBe(sent[0][1])
    expect(ranges()).toEqual(['2026-11-02T19:00:00Z/2026-11-02T20:00:00Z'])
    expect(h.toasts).toEqual([])
    expect(announced()).toEqual(['Entry split.', 'Entries merged.'])
    expect(undoStore.get().undo).toHaveLength(2)

    h.hold = false
    await c.undo() // the merge
    expect(ranges()).toEqual(['2026-11-02T19:00:00Z/2026-11-02T19:30:00Z', '2026-11-02T19:30:00Z/2026-11-02T20:00:00Z'])
    await c.undo() // the split
    expect(ranges()).toEqual(['2026-11-02T19:00:00Z/2026-11-02T20:00:00Z'])
    await c.redo()
    await c.redo()
    expect(ranges()).toEqual(['2026-11-02T19:00:00Z/2026-11-02T20:00:00Z'])
    expect(undoStore.get().undo).toHaveLength(2)
  })

  it('shows one block for the new half once the reply is in, under its server id', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const s = c.split(E, parseInstant('2026-11-02T19:30:00Z'))
    const [tmp] = tmpIds()
    await drain(s)
    expect(visible().map((e) => e.id)).toEqual([E, resolveId(tmp)])
  })

  it('D copies the entry as it is shown, pending edits included', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const mv = c.move([E], HOUR, 'moved') // shown at 14:00–15:00 CST; the cache still has 13:00–14:00
    const d = c.duplicate(E)
    await drain(Promise.all([mv, d]))
    const body = (calls('/api/entries')[0].init as { body: { start: string; end: string } }).body
    expect([parseInstant(body.start), parseInstant(body.end)]).toEqual([parseInstant('2026-11-02T21:00:00Z'), parseInstant('2026-11-02T22:00:00Z')])
    expect(ranges()).toEqual(['2026-11-02T20:00:00Z/2026-11-02T21:00:00Z', '2026-11-02T21:00:00Z/2026-11-02T22:00:00Z'])
  })

  it('a refetch while commands are queued (SSE day.changed) waits until they drain, so D still sees the merge', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const s = c.split(E, parseInstant('2026-11-02T19:30:00Z'))
    const [tmp] = tmpIds()
    const m = c.merge(E, tmp)
    // The server already has the split: a refetch now would show the new half under its server id
    // before the split's reply binds the temporary id the merge is shown with.
    const refetch = qc.fetchQuery({ queryKey: dayQueryKey(D), queryFn: () => tick().then(() => h.db.getDay(D)), staleTime: 0 })
    await refetch.catch(() => undefined) // cancelled: the cache keeps what the replies put there
    expect(qc.getQueryData<DayModel>(dayQueryKey(D))!.entries.map((e) => e.id)).toEqual([E])
    expect(visible().map((e) => `${e.start}/${e.end}`)).toEqual(['2026-11-02T19:00:00Z/2026-11-02T20:00:00Z'])
    const d = c.duplicate(E)
    const invalidate = vi.spyOn(qc, 'invalidateQueries')
    await drain(Promise.all([s, m, d]))
    expect(ranges()).toEqual(['2026-11-02T19:00:00Z/2026-11-02T20:00:00Z', '2026-11-02T20:00:00Z/2026-11-02T21:00:00Z'])
    await tick()
    expect(invalidate).toHaveBeenCalledTimes(1) // the deferred refetch, once drained
  })

  it('an edit of the new half made before the split returns is sent with its server id', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const s = c.split(E, parseInstant('2026-11-02T19:30:00Z'))
    const [tmp] = tmpIds()
    const p = c.patch(tmp, { description: 'second half' })
    await drain(Promise.all([s, p]))
    expect(h.db.getDay(D).entries.find((e) => e.start === '2026-11-02T19:30:00Z')).toMatchObject({ description: 'second half', version: 2 })
    expect(h.toasts).toEqual([])
  })

  it('an edit by the server id chains on a queued edit made by the temporary id (no 409)', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const created = c.create({ start: parseInstant('2026-11-02T16:00:00Z'), end: parseInstant('2026-11-02T17:00:00Z') })
    const [tmp] = tmpIds()
    const p = c.patch(tmp, { description: 'new' }) // queued behind the create
    await releaseOne() // the create returns; the patch is now in flight
    const real = await created
    expect(real).toBe(resolveId(tmp))
    const mv = c.move([real!], HOUR, 'moved') // a gesture on the confirmed block
    await drain(Promise.all([p, mv]))
    expect(h.db.getDay(D).entries.find((e) => e.id === real)).toMatchObject({ description: 'new', start: '2026-11-02T17:00:00Z', version: 3 })
    expect(h.toasts).toEqual([])
  })

  it('an edit of an accepted suggestion made before the accept returns reaches its entry', async () => {
    const c = createDayCommands(qc, D)
    const p1 = h.db.getDay(D).proposals[0]
    h.hold = true
    const a = c.accept([p1.id])
    const [tmp] = tmpIds()
    const p = c.patch(tmp, { description: 'accepted' })
    await drain(Promise.all([a, p]))
    expect(h.db.getDay(D).entries.find((e) => e.origin === 'proposal')).toMatchObject({ description: 'accepted' })
    expect(h.toasts).toEqual([])
  })

  it('an edit whose entry is gone is not sent; a toast and an announcement say why', async () => {
    const c = createDayCommands(qc, D)
    expect(h.db.deleteEntry(E, 1).status).toBe(200) // deleted elsewhere ...
    seed() // ... and refetched
    h.calls = []
    await c.move([E], HOUR, 'moved')
    expect(h.calls).toEqual([])
    expect(h.toasts.map((t) => t.message)).toEqual([ENTRY_GONE])
    expect(announced()).toEqual([ENTRY_GONE])
    expect(undoStore.get().undo).toEqual([])
  })

  it('an edit of a new entry whose create failed says it was not saved', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const created = c.create({ start: parseInstant('2026-11-02T17:00:00Z'), end: parseInstant('2026-11-02T16:00:00Z') }) // 422
    const [tmp] = tmpIds()
    const p = c.patch(tmp, { description: 'x' })
    await drain(Promise.all([created, p]))
    expect(calls('/api/entries/{id}')).toEqual([])
    expect(h.toasts.map((t) => t.message)).toEqual(['start must be before end', ENTRY_GONE])
  })

  it('a multi-entry edit with one entry gone applies to the rest and says so', async () => {
    const c = createDayCommands(qc, D)
    await c.move([E, 'gone'], HOUR, 'moved')
    expect(server()).toMatchObject({ start: '2026-11-02T20:00:00Z' })
    expect(h.toasts.map((t) => t.message)).toEqual(['One of the entries no longer exists; the edit was applied to the others.'])
  })

  it('edits queued behind a 409 are reported as not saved, once', async () => {
    const c = createDayCommands(qc, D)
    h.db.bumpVersion(E) // changed elsewhere since the gesture started
    h.hold = true
    const a = c.move([E], HOUR, 'a', { [E]: 1 })
    const b = c.move([E], HOUR, 'b')
    const d = c.duplicate(E)
    await drain(Promise.all([a, b, d]))
    expect(h.toasts.map((t) => t.message)).toEqual([expect.stringMatching(/changed in another window/), 'The edits made after it were not saved either.'])
  })
})

describe('the day cache while commands are in flight (review of #36)', () => {
  const tick = () => new Promise((r) => setTimeout(r, 0))
  const visible = () => applyOps(qc.getQueryData<DayModel>(dayQueryKey(D))!.entries, overlayStore.get(D), resolveId)
  const tmpIds = () => visible().filter((e) => e.id.startsWith('tmp-')).map((e) => e.id)
  const ranges = () => h.db.getDay(D).entries.map((e) => `${e.start}/${e.end}`).sort()
  const cached = () => qc.getQueryData<DayModel>(dayQueryKey(D))!
  const refetch = (delayMs = 0) =>
    qc.fetchQuery({ queryKey: dayQueryKey(D), queryFn: () => new Promise<DayModel>((r) => setTimeout(() => r(h.db.getDay(D)), delayMs)), staleTime: 0 })
  const at = parseInstant('2026-11-02T19:30:00Z')

  beforeEach(() => vi.mocked(announce).mockClear())

  it('a day GET already in flight when S is pressed does not land under the queued merge', async () => {
    const c = createDayCommands(qc, D)
    let release!: () => void
    const gate = new Promise<void>((r) => (release = r))
    const early = qc.fetchQuery({ queryKey: dayQueryKey(D), queryFn: () => gate.then(() => h.db.getDay(D)), staleTime: 0 })
    h.hold = true
    const s = c.split(E, at)
    const [tmp] = tmpIds()
    const m = c.merge(E, tmp)
    await tick() // the split is on the server; its reply is held
    release() // the GET started before S answers with the split in it
    await early.catch(() => undefined)
    expect(cached().entries.map((e) => e.id)).toEqual([E])
    expect(visible().map((e) => `${e.start}/${e.end}`)).toEqual(['2026-11-02T19:00:00Z/2026-11-02T20:00:00Z'])
    const d = c.duplicate(E)
    await drain(Promise.all([s, m, d]))
    expect(ranges()).toEqual(['2026-11-02T19:00:00Z/2026-11-02T20:00:00Z', '2026-11-02T20:00:00Z/2026-11-02T21:00:00Z'])
    expect(h.toasts).toEqual([])
  })

  it('a GET that lands while a command runs keeps the cached data, and the day is refetched once drained', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const mv = c.move([E], HOUR, 'moved') // on the server at once; the reply is held
    await refetch()
    expect(cached().entries[0]).toMatchObject({ start: '2026-11-02T19:00:00Z', version: 1 })
    const invalidate = vi.spyOn(qc, 'invalidateQueries')
    await drain(mv)
    await tick()
    expect(cached().entries[0]).toMatchObject({ start: '2026-11-02T20:00:00Z', version: 2 })
    expect(invalidate).toHaveBeenCalledTimes(1)
  })

  it('binds a reply’s temporary ids in the same task as the cache takes it (never over the old cache)', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const s = c.split(E, at)
    const [tmp] = tmpIds()
    const m = c.merge(E, tmp)
    const seen: string[][] = []
    const cancel = qc.cancelQueries.bind(qc)
    vi.spyOn(qc, 'cancelQueries').mockImplementation((...args: Parameters<QueryClient['cancelQueries']>) => {
      seen.push(visible().map((e) => `${e.start}/${e.end}`)) // what the view shows while applyResults waits
      return cancel(...args)
    })
    await drain(Promise.all([s, m]))
    expect(seen.length).toBeGreaterThan(0)
    for (const v of seen) expect(v).toEqual(['2026-11-02T19:00:00Z/2026-11-02T20:00:00Z'])
  })

  it('the refetch after a 409 reset lands at once, before the dropped commands drain', async () => {
    const c = createDayCommands(qc, D)
    // The day is on screen (an active query, as DayView's useQuery makes it), and its GET takes a
    // moment.
    const shown = new QueryObserver(qc, {
      queryKey: dayQueryKey(D),
      queryFn: () => new Promise<DayModel>((r) => setTimeout(() => r(h.db.getDay(D)), 5)),
      staleTime: Infinity,
    })
    const unsubscribe = shown.subscribe(() => {})
    onTestFinished(unsubscribe)
    h.db.bumpVersion(E) // changed elsewhere: version 2
    const atToast: (number | undefined)[] = []
    h.onToast = () => atToast.push(cached().entries.find((e) => e.id === E)?.version)
    h.hold = true
    const a = c.move([E], HOUR, 'a', { [E]: 1 }) // 409
    const b = c.dismiss(['p-1']) // queued behind it; dropped by the reset
    await drain(Promise.all([a, b]))
    expect(h.toasts[0].message).toMatch(/changed in another window/)
    expect(atToast[0]).toBe(2) // the fresh version is in when the toast says to redo the edit
  })

  it('D does not copy a pending edit that then fails; it says so', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const mv = c.move([E], 10.5 * HOUR, 'moved') // 23:30–00:30 CST: crosses midnight, 422
    const d = c.duplicate(E)
    await drain(Promise.all([mv, d]))
    expect(calls('/api/entries')).toEqual([])
    expect(h.toasts.map((t) => t.message)).toEqual([expect.stringMatching(/midnight/), DUPLICATE_STALE])
    expect(vi.mocked(announce).mock.calls.map((x) => x[0])).toContain(DUPLICATE_STALE)
  })

  it('accept binds each temporary id to the created entry with the same range and key', () => {
    const base = { version: 1, date: D, start: '2026-11-02T15:00:00Z', end: '2026-11-02T16:00:00Z', description: '', origin: 'proposal' as const }
    const locals = [
      { ...base, id: 'tmp-a', project_id: 'prj-a', billable: true },
      { ...base, id: 'tmp-b', project_id: 'prj-b', billable: false },
    ]
    const created = [
      { ...base, id: 'B', project_id: 'prj-b', billable: false },
      { ...base, id: 'A', project_id: 'prj-a', billable: true },
    ]
    expect(matchCreated(locals, created)).toEqual([
      ['tmp-a', 'A'],
      ['tmp-b', 'B'],
    ])
  })

  describe('a request that never answers', () => {
    beforeEach(() => vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] }))
    afterEach(() => vi.useRealTimers())

    it('is given up after COMMAND_TIMEOUT_MS with a toast and an announcement, and the queue moves on', async () => {
      const c = createDayCommands(qc, D)
      h.hold = true // never released
      const mv = c.move([E], HOUR, 'moved')
      await vi.advanceTimersByTimeAsync(COMMAND_TIMEOUT_MS)
      await mv
      const msg = h.toasts.map((t) => t.message)
      expect(msg).toEqual([expect.stringMatching(/did not answer in time/)])
      expect(vi.mocked(announce).mock.calls.map((x) => x[0])).toContain(msg[0])
      h.hold = false
      await c.dismiss(['p-1'])
      expect(h.db.getDay(D).proposals.map((p) => p.id)).not.toContain('p-1')
    })

    it('holds back refetches of its day for GUARD_MAX_MS at most', async () => {
      const c = createDayCommands(qc, D)
      h.hold = true
      const mv = c.move([E], HOUR, 'moved') // on the server; the reply never comes
      await vi.advanceTimersByTimeAsync(1_000)
      const first = refetch()
      await vi.advanceTimersByTimeAsync(0)
      await first
      expect(cached().entries[0]).toMatchObject({ start: '2026-11-02T19:00:00Z' }) // held back
      await vi.advanceTimersByTimeAsync(GUARD_MAX_MS)
      const second = refetch()
      await vi.advanceTimersByTimeAsync(0)
      await second
      expect(cached().entries[0]).toMatchObject({ start: '2026-11-02T20:00:00Z' }) // let through
      await vi.advanceTimersByTimeAsync(COMMAND_TIMEOUT_MS)
      await mv
    })
  })
})

describe('timeouts and failures, second review of #36', () => {
  const visible = () => applyOps(qc.getQueryData<DayModel>(dayQueryKey(D))!.entries, overlayStore.get(D), resolveId)
  const tmpIds = () => visible().filter((e) => e.id.startsWith('tmp-')).map((e) => e.id)
  const cached = () => qc.getQueryData<DayModel>(dayQueryKey(D))!
  const messages = () => h.toasts.map((t) => t.message)
  /**
   * The day on screen: an active query. While `hang.on`, its next GET hangs (until aborted), once:
   * the GET after it answers.
   */
  function showDay(hang = { on: false }) {
    const shown = new QueryObserver(qc, {
      queryKey: dayQueryKey(D),
      queryFn: ({ signal }) => {
        if (!hang.on) return Promise.resolve(h.db.getDay(D))
        hang.on = false
        return new Promise<DayModel>((_, rej) => signal.addEventListener('abort', () => rej(new DOMException('aborted', 'AbortError'))))
      },
      staleTime: Infinity,
      retry: false,
    })
    onTestFinished(shown.subscribe(() => {}))
    return hang
  }
  /** Whether `p` settles while the fake clock moves on by `ms`. */
  async function settlesWithin(p: Promise<unknown>, ms: number) {
    let done = false
    void p.finally(() => (done = true))
    await vi.advanceTimersByTimeAsync(ms)
    return done
  }

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    vi.mocked(announce).mockClear()
  })
  afterEach(() => vi.useRealTimers())

  it('a timed-out split resets the queue: the merge behind it is reported as dropped, not as ENTRY_GONE', async () => {
    showDay()
    const c = createDayCommands(qc, D)
    h.hold = true // the daemon applies the split; its reply never comes
    const s = c.split(E, parseInstant('2026-11-02T19:30:00Z'))
    const [tmp] = tmpIds()
    const m = c.merge(E, tmp)
    expect(await settlesWithin(Promise.all([s, m]), COMMAND_TIMEOUT_MS)).toBe(true)
    expect(messages()).toEqual([expect.stringMatching(/did not answer in time.*Undo cannot revert it/), 'The edits made after it were not saved either.'])
    expect(messages()).not.toContain(ENTRY_GONE)
    expect(calls('/api/entries/merge')).toEqual([])
    // The day as the daemon has it (split) is shown at once.
    expect(cached().entries.map((e) => `${e.start}/${e.end}`)).toEqual(['2026-11-02T19:00:00Z/2026-11-02T19:30:00Z', '2026-11-02T19:30:00Z/2026-11-02T20:00:00Z'])
  })

  it('a timeout aborts the request through its signal (the request rejects with AbortError) and counts as a timeout', async () => {
    const c = createDayCommands(qc, D)
    h.hold = true
    const mv = c.move([E], HOUR, 'moved')
    expect(await settlesWithin(mv, COMMAND_TIMEOUT_MS)).toBe(true)
    expect(h.aborted).toBe(1)
    expect(messages()[0]).toMatch(/did not answer in time/)
    expect(messages()).not.toContain('Could not reach the tally daemon.')
  })

  it('a hung refetch after a 409 reset gives up after COMMAND_TIMEOUT_MS, and the queue moves on', async () => {
    const hang = showDay()
    const c = createDayCommands(qc, D)
    h.db.bumpVersion(E) // changed elsewhere
    hang.on = true // and the day's GET hangs
    const a = c.move([E], HOUR, 'a', { [E]: 1 }) // 409, then the reset refetch hangs
    const b = c.dismiss(['p-1']) // queued behind: dropped and reported
    expect(await settlesWithin(Promise.all([a, b]), COMMAND_TIMEOUT_MS)).toBe(true)
    expect(messages()).toEqual([
      RELOAD_LATE,
      expect.stringMatching(/changed in another window/),
      'The edits made after it were not saved either.',
    ])
    hang.on = false
    const later = c.dismiss(['p-2'])
    expect(await settlesWithin(later, 0)).toBe(true)
    expect(h.db.getDay(D).proposals.map((p) => p.id)).not.toContain('p-2')
  })

  it('reopen() with a hung refetch gives up after COMMAND_TIMEOUT_MS and still retries the refused edit', async () => {
    const hang = showDay()
    const c = createDayCommands(qc, D)
    h.db.approve(D, h.db.getDay(D).entries_hash!)
    expect(await settlesWithin(c.move([E], HOUR, 'moved'), 0)).toBe(true) // 423, kept for reopen
    hang.on = true
    const r = c.reopen()
    expect(await settlesWithin(r, COMMAND_TIMEOUT_MS)).toBe(true)
    expect(await r).toBe(true)
    expect(messages()).toContain(RELOAD_LATE)
    expect(h.db.getDay(D).entries[0]).toMatchObject({ start: '2026-11-02T20:00:00Z' })
  })

  it('DUPLICATE_STALE only for a failure of an edit on the copied entry (not another entry, not a settled conflict)', async () => {
    const candidate_id = h.db.getDay(D).conflicts.find((x) => x.kind === 'multitasking')!.candidates[0].candidate_id
    const other = (h.db.createEntry({ start: '2026-11-02T15:00:00Z', end: '2026-11-02T16:00:00Z' }).body as CommandResult).entries[0]
    qc.setQueryData(dayQueryKey(D), h.db.getDay(D))
    const c = createDayCommands(qc, D)
    h.hold = true
    const gone = c.resolveConflict('c-gone', 'give', { candidate_id }) // 409 conflict_gone: info, not a failure of E
    const bad = c.move([other.id], 14.5 * HOUR, 'moved') // another entry, 23:30–00:30 CST: crosses midnight, 422
    const mv = c.move([E], HOUR, 'moved') // E, succeeds
    const d = c.duplicate(E) // copies E as shown: 14:00–15:00 CST
    let done = false
    void Promise.all([gone, bad, mv, d]).finally(() => (done = true))
    for (let i = 0; i < 50 && !done; i++) {
      await vi.advanceTimersByTimeAsync(0)
      h.gates.shift()?.()
    }
    expect(done).toBe(true)
    expect(messages()).not.toContain(DUPLICATE_STALE)
    expect(h.db.getDay(D).entries.map((e) => `${e.start}/${e.end}`)).toContain('2026-11-02T21:00:00Z/2026-11-02T22:00:00Z')
  })

  it('reopen() whose refetch timed out, with no edit to retry, still reloads the day (nothing drains outside the queue)', async () => {
    const hang = showDay()
    const c = createDayCommands(qc, D)
    h.db.approve(D, h.db.getDay(D).entries_hash!)
    seed() // the view shows it approved
    expect(cached().status).toBe('approved')
    hang.on = true // reopen's refetch hangs; the next GET answers
    const r = c.reopen()
    expect(await settlesWithin(r, COMMAND_TIMEOUT_MS)).toBe(true)
    expect(messages()).toContain(RELOAD_LATE)
    await vi.advanceTimersByTimeAsync(0)
    expect(cached().status).toBe('open') // the promised reload happened
  })

  it('forgets the failure log once the queue drains', async () => {
    const c = createDayCommands(qc, D)
    await c.move([E], 10.5 * HOUR, 'moved') // 422: logged
    expect(failureLogSize(D)).toBe(0)
  })
})
