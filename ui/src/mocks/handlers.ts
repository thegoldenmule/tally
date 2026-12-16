// Hand-written MSW handlers (PLAN.md §3: not generated from OpenAPI), typed against the generated
// schema. They serve the C5 day fixtures and handle the day commands in memory (db.ts).
import { delay, http, HttpResponse, sse } from 'msw'
import type {
  AcceptProposalsBody,
  ApproveDayBodyT,
  CorrelationBody,
  DeleteBody,
  MarkGapBodyT,
  MergeBody,
  ProposalIDsBodyT,
  ResolveConflictBodyT,
  ShiftBody,
  SnapBody,
  SplitBody,
} from './bodies'
import type { CreateEntryBody, DayModel, PatchEntryBody, Project, Rule, RuleBody, Settings, Task, Client, LiveModel } from '@/api/types'
import { addDays } from '@/lib/intervals'
import { mondayOf } from '@/routes/week/weekModel'
import { MockDb, type MockReply } from './db'

function replyNow(r: MockReply) {
  const isProblem = r.status >= 400
  return HttpResponse.json(r.body as never, {
    status: r.status,
    headers: isProblem ? { 'Content-Type': 'application/problem+json' } : undefined,
  })
}

/** Builds the handler list over `db`. */
export function makeHandlers(db: MockDb) {
  // Commands answer after `db.latencyMs` (tests raise it to widen in-flight windows).
  const reply = async (r: MockReply) => {
    if (db.latencyMs > 0) await delay(db.latencyMs)
    return replyNow(r)
  }
  const streams = new Set<{ send: (m: { event: 'day.changed'; data: { date: string } }) => void }>()
  db.onChange = (dates) => {
    for (const c of [...streams]) {
      for (const date of dates) {
        try {
          c.send({ event: 'day.changed', data: { date } })
        } catch {
          streams.delete(c)
        }
      }
    }
  }
  return [
    http.get<{ date: string }>('/api/days/:date', ({ params }) => {
      if (!/^\d{4}-\d{2}-\d{2}$/.test(params.date)) return reply({ status: 400, body: { title: 'Bad Request', detail: 'bad date' } })
      return HttpResponse.json<DayModel>(db.getDay(params.date))
    }),
    http.get<{ week: string }>('/api/weeks/:week', ({ params }) => {
      const monday = mondayOf(params.week)!
      const days = Array.from({ length: 7 }, (_, i) => {
        const { date, status, totals } = db.getDay(addDays(monday, i))
        return { date, status, entry_seconds: totals.entry_seconds, by_project: totals.by_project, unresolved: 0 }
      })
      const entry_seconds = days.reduce((sum, d) => sum + d.entry_seconds, 0)
      return HttpResponse.json({ week: params.week, days, totals: { entry_seconds, proposed_seconds: 0, gap_seconds: 0, marked_seconds: 0, by_project: [] } })
    }),
    http.get<never, never, Project[]>('/api/projects', () => HttpResponse.json(db.projects)),
    http.get<never, never, Task[]>('/api/tasks', () => HttpResponse.json(db.tasks)),
    http.get<never, never, Client[]>('/api/clients', () => HttpResponse.json(db.clients)),
    http.get<never, never, Rule[]>('/api/rules', () => HttpResponse.json(db.rules)),
    http.post<never, RuleBody>('/api/rules', async ({ request }) => reply(db.createRule(await request.json()))),
    http.get<never, never, Settings>('/api/settings', () => HttpResponse.json(db.settings)),
    http.get<never, never, LiveModel>('/api/live', () => HttpResponse.json({ now: new Date().toISOString(), sessions: [] })),
    ...db.codex.handlers(),

    http.post<never, CreateEntryBody>('/api/entries', async ({ request }) => reply(db.createEntry(await request.json()))),
    http.post<never, DeleteBody>('/api/entries/delete', async ({ request }) => {
      const b = await request.json()
      return reply(db.deleteEntries(b.entry_ids, b.expected_versions))
    }),
    http.post<never, MergeBody>('/api/entries/merge', async ({ request }) => {
      const b = await request.json()
      return reply(db.mergeEntries(b.entry_ids, b.expected_versions))
    }),
    http.post<never, ShiftBody>('/api/entries/shift', async ({ request }) => {
      const b = await request.json()
      return reply(db.shiftEntries(b.entry_ids, b.delta_seconds, b.expected_versions))
    }),
    http.post<never, SnapBody>('/api/entries/snap', async ({ request }) => {
      const b = await request.json()
      return reply(db.snapEntries(b.entry_ids, b.grid_minutes, b.expected_versions))
    }),
    http.patch<{ id: string }, PatchEntryBody>('/api/entries/:id', async ({ params, request }) =>
      reply(db.patchEntry(params.id, await request.json(), request.headers.get('If-Match') ?? undefined)),
    ),
    http.delete<{ id: string }>('/api/entries/:id', ({ params, request }) => {
      const q = new URL(request.url).searchParams.get('expected_version')
      const im = request.headers.get('If-Match')
      const v = q ?? im?.replaceAll('"', '')
      return reply(db.deleteEntry(params.id, v === null || v === undefined ? undefined : Number(v)))
    }),
    http.post<{ id: string }, SplitBody>('/api/entries/:id/split', async ({ params, request }) => {
      const b = await request.json()
      const im = request.headers.get('If-Match')
      return reply(db.splitEntry(params.id, b.at, b.expected_version ?? (im ? Number(im.replaceAll('"', '')) : undefined)))
    }),

    http.post<{ date: string }, AcceptProposalsBody>('/api/days/:date/accept', async ({ params, request }) =>
      reply(db.accept(params.date, await request.json())),
    ),
    http.post<{ date: string }, ProposalIDsBodyT>('/api/days/:date/dismiss', async ({ params, request }) =>
      reply(db.dismiss(params.date, (await request.json()).proposal_ids)),
    ),
    http.post<{ date: string }, ProposalIDsBodyT>('/api/days/:date/undismiss', async ({ params, request }) =>
      reply(db.dismiss(params.date, (await request.json()).proposal_ids, true)),
    ),
    http.post<{ date: string; id: string }>('/api/days/:date/conflicts/:id/ignore', ({ params }) =>
      reply(db.ignoreConflict(params.date, params.id)),
    ),
    http.post<{ date: string; id: string }>('/api/days/:date/conflicts/:id/unignore', ({ params }) =>
      reply(db.ignoreConflict(params.date, params.id, true)),
    ),
    http.post<{ date: string; id: string }, ResolveConflictBodyT>('/api/days/:date/conflicts/:id/resolve', async ({ params, request }) =>
      reply(db.resolveConflict(params.date, params.id, await request.json())),
    ),
    http.post<{ date: string }, ApproveDayBodyT>('/api/days/:date/approve', async ({ params, request }) =>
      reply(db.approve(params.date, (await request.json()).entries_hash)),
    ),
    http.post<{ date: string }>('/api/days/:date/reopen', ({ params }) => reply(db.reopen(params.date))),
    http.post<never, MarkGapBodyT>('/api/gaps', async ({ request }) => reply(db.markGap(await request.json()))),
    http.delete<{ gap_id: string }>('/api/gaps/:gap_id', ({ params }) => reply(db.unmarkGap(params.gap_id))),
    http.post<never, CorrelationBody>('/api/undo', async ({ request }) => reply(db.undo((await request.json()).correlation_id))),
    http.post<never, CorrelationBody>('/api/redo', async ({ request }) => reply(db.redo((await request.json()).correlation_id))),
    http.post('/api/export', () =>
      reply({ status: 200, body: { artifact: 'exports/mock.csv', days: [], entry_ids: [], exporter: 'csv', skipped: [], already_exported: [], reused: false, content: 'entry_id\n' } }),
    ),

    sse('/api/stream', ({ client }) => {
      streams.add(client as never)
    }),
  ]
}
