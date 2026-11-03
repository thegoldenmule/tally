// Day commands (PLAN.md §8.2, §9): each edit is applied locally at once (overlay.ts), then sent to
// the API with expected_version taken from the latest known entry versions. Commands for a day run
// one at a time, so each one sees the versions its predecessor returned. On 409 the day is refetched
// and a toast explains why; the correlation id of every successful command goes on the tab's undo
// stack.
import { useCallback, useMemo } from 'react'
import { useQueryClient, type QueryClient } from '@tanstack/react-query'
import { announce } from '@react-aria/live-announcer'
import { api } from '@/api/client'
import { dayQueryKey, isPathQuery } from '@/api/queryKeys'
import type { CommandResult, CreateEntryBody, DayModel, Entry, ErrorModel, GridMinutes, PatchEntryBody } from '@/api/types'
import { formatInstant, parseInstant, type Instant, type Interval } from '@/lib/intervals'
import { toast } from '@/lib/toast'
import { duplicateRange, entryInterval, mergeEntries, shiftEntries, snapEntries, splitEntry, withRange, type SnapContext } from './entryOps'
import { bindTempId, newTempId, overlayStore, resolveId, type PendingOp } from './overlay'
import { forget, recordCommand, redone, undoStore, undone, useUndoState } from './undoStack'

/** What an openapi-fetch call resolves to. */
interface Reply {
  data?: CommandResult
  error?: ErrorModel | unknown
  response: Response
}

/** Read access to the latest confirmed entries while building a request. */
interface SendContext {
  entry(id: string): Entry | undefined
  day(): DayModel | undefined
}

/** Returned by a sender that decides not to send (e.g. its entry no longer exists). */
const SKIP = Symbol('skip')

type Sender = (ctx: SendContext) => Promise<Reply> | typeof SKIP

interface RunOptions {
  /** Announced (politely) when the command succeeds. */
  done: string
  /** Record the correlation id on the undo stack (default true). */
  record?: boolean
  onSuccess?: (r: CommandResult) => void
}

const queues = new Map<string, Promise<unknown>>()
const generations = new Map<string, number>()
let seq = 0

function errorDetail(e: unknown): string | undefined {
  if (e && typeof e === 'object' && 'detail' in e && typeof (e as ErrorModel).detail === 'string') return (e as ErrorModel).detail
  return undefined
}

/** Merges a command result into the cached day model. Exported for tests. */
export function mergeResult(day: DayModel, r: CommandResult): DayModel {
  const deleted = new Set(r.deleted_entry_ids)
  const changed = new Map(r.entries.map((e) => [e.id, e]))
  const kept = day.entries.filter((e) => !deleted.has(e.id) && !changed.has(e.id))
  const mine = r.entries.filter((e) => e.date === day.date)
  return {
    ...day,
    entries: [...kept, ...mine].sort((a, b) => parseInstant(a.start) - parseInstant(b.start)),
  }
}

async function invalidateDays(qc: QueryClient, dates: string[]) {
  await Promise.all(
    [...new Set(dates)].map((date) => qc.invalidateQueries({ predicate: isPathQuery('/api/days/{date}', { date }) })),
  )
}

function enqueue(qc: QueryClient, date: string, op: Omit<PendingOp, 'seq'>, send: Sender, opts: RunOptions): Promise<CommandResult | undefined> {
  const key = dayQueryKey(date)
  const mySeq = ++seq
  const gen = generations.get(date) ?? 0
  overlayStore.add(date, { ...op, seq: mySeq })
  const task = async (): Promise<CommandResult | undefined> => {
    if ((generations.get(date) ?? 0) !== gen) {
      overlayStore.remove(date, mySeq)
      return undefined
    }
    const ctx: SendContext = {
      day: () => qc.getQueryData<DayModel>(key),
      entry: (id) => qc.getQueryData<DayModel>(key)?.entries.find((e) => e.id === resolveId(id)),
    }
    let reply: Reply | typeof SKIP
    try {
      reply = await send(ctx)
    } catch {
      overlayStore.remove(date, mySeq)
      toast('Could not reach the tally daemon.', 'error')
      return undefined
    }
    if (reply === SKIP) {
      overlayStore.remove(date, mySeq)
      return undefined
    }
    const { data, error, response } = reply
    if (response.ok && data) {
      qc.setQueryData<DayModel>(key, (d) => (d ? mergeResult(d, data) : d))
      opts.onSuccess?.(data)
      overlayStore.remove(date, mySeq)
      if (opts.record !== false) undoStore.set(recordCommand(undoStore.get(), data.correlation_id))
      announce(opts.done, 'polite')
      void invalidateDays(qc, [date, ...data.dates])
      return data
    }
    if (response.status === 409) {
      generations.set(date, gen + 1)
      overlayStore.clear(date)
      await invalidateDays(qc, [date])
      toast('This day changed in another window or by the daemon. Showing the latest version; please redo your edit.', 'warning')
      announce('Edit not saved: the day changed elsewhere. The latest version is shown.', 'polite')
      return undefined
    }
    if (response.status === 423) {
      generations.set(date, gen + 1)
      overlayStore.clear(date)
      toast('This day is approved. Reopen it to make changes.', 'warning')
      announce('Edit not saved: the day is approved.', 'polite')
      return undefined
    }
    overlayStore.remove(date, mySeq)
    toast(errorDetail(error) ?? `The request failed (${response.status}).`, 'error')
    return undefined
  }
  const prev = queues.get(date) ?? Promise.resolve()
  const next = prev.then(task, task)
  queues.set(date, next)
  return next
}

/** Fields of a new entry besides its range. */
export type NewEntryFields = Omit<CreateEntryBody, 'start' | 'end'>

/** The command API of one day. */
export interface DayCommands {
  create(range: Interval, fields?: NewEntryFields): Promise<string | undefined>
  patch(id: string, patch: Omit<PatchEntryBody, 'expected_version'>, done?: string): Promise<void>
  setRange(id: string, range: Interval, done: string): Promise<void>
  move(ids: string[], delta: number, done: string): Promise<void>
  remove(ids: string[]): Promise<void>
  split(id: string, at: Instant): Promise<void>
  merge(a: string, b: string): Promise<void>
  duplicate(id: string): Promise<void>
  snap(ids: string[], grid: GridMinutes, ctx: SnapContext): Promise<void>
  accept(ids: string[] | 'all'): Promise<void>
  dismiss(ids: string[]): Promise<void>
  undo(): Promise<void>
  redo(): Promise<void>
  canUndo: boolean
  canRedo: boolean
}

/** Commands for `date`. Optimistic state is read with `useOverlay(date)`. */
export function useDayCommands(date: string): DayCommands {
  const qc = useQueryClient()
  const stack = useUndoState()
  const run = useCallback(
    (op: Omit<PendingOp, 'seq'>, send: Sender, opts: RunOptions) => enqueue(qc, date, op, send, opts),
    [qc, date],
  )

  const create = useCallback(
    async (range: Interval, fields: NewEntryFields = {}) => {
      const tmp = newTempId()
      const body: CreateEntryBody = { ...fields, start: formatInstant(range.start), end: formatInstant(range.end) }
      const local: Entry = {
        id: tmp,
        version: 0,
        date,
        start: body.start,
        end: body.end,
        project_id: fields.project_id,
        task_id: fields.task_id,
        description: fields.description ?? '',
        billable: fields.billable ?? false,
        origin: fields.origin ?? 'user',
      }
      let real: string | undefined
      await run(
        { apply: (es) => [...es, local] },
        () => api.POST('/api/entries', { body }),
        {
          done: 'Entry created.',
          onSuccess: (r) => {
            real = r.entries[0]?.id
            if (real) bindTempId(tmp, real)
          },
        },
      )
      return real ?? (resolveId(tmp) !== tmp ? resolveId(tmp) : undefined)
    },
    [run, date],
  )

  const patch = useCallback(
    async (id: string, p: Omit<PatchEntryBody, 'expected_version'>, done = 'Entry updated.') => {
      await run(
        { apply: (es, r) => es.map((e) => (e.id === r(id) ? { ...e, ...p, start: p.start ?? e.start, end: p.end ?? e.end } : e)) },
        (ctx) => {
          const e = ctx.entry(id)
          if (!e) return SKIP
          return api.PATCH('/api/entries/{id}', { params: { path: { id: e.id } }, body: { ...p, expected_version: e.version } })
        },
        { done },
      )
    },
    [run],
  )

  const setRange = useCallback(
    (id: string, range: Interval, done: string) => patch(id, { start: formatInstant(range.start), end: formatInstant(range.end) }, done),
    [patch],
  )

  const move = useCallback(
    async (ids: string[], delta: number, done: string) => {
      if (ids.length === 1) {
        await run(
          {
            apply: (es, r) =>
              es.map((e) => {
                if (e.id !== r(ids[0])) return e
                const i = entryInterval(e)
                return withRange(e, { start: i.start + delta, end: i.end + delta })
              }),
          },
          (ctx) => {
            const e = ctx.entry(ids[0])
            if (!e) return SKIP
            const i = entryInterval(e)
            return api.PATCH('/api/entries/{id}', {
              params: { path: { id: e.id } },
              body: { start: formatInstant(i.start + delta), end: formatInstant(i.end + delta), expected_version: e.version },
            })
          },
          { done },
        )
        return
      }
      await run(
        { apply: (es, r) => shiftEntries(es, new Set(ids.map(r)), delta) },
        (ctx) => {
          const es = ids.map((id) => ctx.entry(id)).filter((e): e is Entry => !!e)
          if (es.length === 0) return SKIP
          return api.POST('/api/entries/shift', {
            body: {
              entry_ids: es.map((e) => e.id),
              delta_seconds: Math.round(delta / 1000),
              expected_versions: Object.fromEntries(es.map((e) => [e.id, e.version])),
            },
          })
        },
        { done },
      )
    },
    [run],
  )

  const remove = useCallback(
    async (ids: string[]) => {
      for (const id of ids) {
        await run(
          { apply: (es, r) => es.filter((e) => e.id !== r(id)) },
          (ctx) => {
            const e = ctx.entry(id)
            if (!e) return SKIP
            return api.DELETE('/api/entries/{id}', { params: { path: { id: e.id }, query: { expected_version: e.version } } })
          },
          { done: 'Entry deleted.' },
        )
      }
    },
    [run],
  )

  const split = useCallback(
    async (id: string, at: Instant) => {
      const tmp = newTempId()
      await run(
        {
          apply: (es, r) =>
            es.flatMap((e) => {
              if (e.id !== r(id)) return [e]
              return splitEntry(e, at, tmp) ?? [e]
            }),
        },
        (ctx) => {
          const e = ctx.entry(id)
          if (!e) return SKIP
          return api.POST('/api/entries/{id}/split', {
            params: { path: { id: e.id } },
            body: { at: formatInstant(at), expected_version: e.version },
          })
        },
        { done: 'Entry split.' },
      )
    },
    [run],
  )

  const merge = useCallback(
    async (a: string, b: string) => {
      await run(
        {
          apply: (es, r) => {
            const x = es.find((e) => e.id === r(a))
            const y = es.find((e) => e.id === r(b))
            if (!x || !y) return es
            const m = mergeEntries(x, y)
            const drop = m.id === x.id ? y.id : x.id
            return es.filter((e) => e.id !== drop).map((e) => (e.id === m.id ? m : e))
          },
        },
        (ctx) => {
          const x = ctx.entry(a)
          const y = ctx.entry(b)
          if (!x || !y) return SKIP
          return api.POST('/api/entries/merge', {
            body: { entry_ids: [x.id, y.id], expected_versions: { [x.id]: x.version, [y.id]: y.version } },
          })
        },
        { done: 'Entries merged.' },
      )
    },
    [run],
  )

  const duplicate = useCallback(
    async (id: string) => {
      const day = qc.getQueryData<DayModel>(dayQueryKey(date))
      const e = day?.entries.find((x) => x.id === resolveId(id))
      if (!e) return
      await create(duplicateRange(e), {
        project_id: e.project_id,
        task_id: e.task_id,
        billable: e.billable,
        description: e.description,
      })
    },
    [qc, date, create],
  )

  const snap = useCallback(
    async (ids: string[], grid: GridMinutes, ctx: SnapContext) => {
      await run(
        { apply: (es, r) => snapEntries(es, new Set(ids.map(r)), { ...ctx, gridMinutes: grid }) },
        (c) => {
          const es = ids.map((id) => c.entry(id)).filter((e): e is Entry => !!e)
          if (es.length === 0) return SKIP
          return api.POST('/api/entries/snap', {
            body: {
              entry_ids: es.map((e) => e.id),
              grid_minutes: grid,
              expected_versions: Object.fromEntries(es.map((e) => [e.id, e.version])),
            },
          })
        },
        { done: ids.length === 1 ? 'Entry snapped to the grid.' : `${ids.length} entries snapped to the grid.` },
      )
    },
    [run],
  )

  const accept = useCallback(
    async (ids: string[] | 'all') => {
      const day = qc.getQueryData<DayModel>(dayQueryKey(date))
      if (!day) return
      const proposals = ids === 'all' ? day.proposals : day.proposals.filter((p) => ids.includes(p.id))
      if (proposals.length === 0) return
      const locals: Entry[] = proposals.map((p) => ({
        id: newTempId(),
        version: 0,
        date,
        start: p.start,
        end: p.end,
        project_id: p.key.project_id,
        task_id: p.key.task_id,
        billable: p.key.billable,
        description: p.description,
        origin: 'proposal',
      }))
      await run(
        { apply: (es) => [...es, ...locals], hideProposals: proposals.map((p) => p.id) },
        (ctx) => {
          const d = ctx.day()
          if (!d) return SKIP
          return api.POST('/api/days/{date}/accept', {
            params: { path: { date } },
            body: ids === 'all' ? { all: true, inputs_hash: d.inputs_hash } : { proposal_ids: ids, inputs_hash: d.inputs_hash },
          })
        },
        { done: proposals.length === 1 ? 'Suggestion accepted.' : `${proposals.length} suggestions accepted.` },
      )
    },
    [qc, run, date],
  )

  const dismiss = useCallback(
    async (ids: string[]) => {
      await run(
        { apply: (es) => es, hideProposals: ids },
        () => api.POST('/api/days/{date}/dismiss', { params: { path: { date } }, body: { proposal_ids: ids } }),
        { done: ids.length === 1 ? 'Suggestion dismissed.' : `${ids.length} suggestions dismissed.` },
      )
    },
    [run, date],
  )

  const undo = useCallback(async () => {
    const cid = undoStore.get().undo.at(-1)
    if (!cid) {
      announce('Nothing to undo.', 'polite')
      return
    }
    await run(
      { apply: (es) => es },
      () => api.POST('/api/undo', { body: { correlation_id: cid } }),
      { done: 'Undone.', record: false, onSuccess: () => undoStore.set(undone(undoStore.get(), cid)) },
    ).then((r) => {
      if (!r) undoStore.set(forget(undoStore.get(), cid))
    })
  }, [run])

  const redo = useCallback(async () => {
    const cid = undoStore.get().redo.at(-1)
    if (!cid) {
      announce('Nothing to redo.', 'polite')
      return
    }
    await run(
      { apply: (es) => es },
      () => api.POST('/api/redo', { body: { correlation_id: cid } }),
      { done: 'Redone.', record: false, onSuccess: () => undoStore.set(redone(undoStore.get(), cid)) },
    ).then((r) => {
      if (!r) undoStore.set(forget(undoStore.get(), cid))
    })
  }, [run])

  return useMemo(
    () => ({
      create,
      patch,
      setRange,
      move,
      remove,
      split,
      merge,
      duplicate,
      snap,
      accept,
      dismiss,
      undo,
      redo,
      canUndo: stack.undo.length > 0,
      canRedo: stack.redo.length > 0,
    }),
    [create, patch, setRange, move, remove, split, merge, duplicate, snap, accept, dismiss, undo, redo, stack],
  )
}
