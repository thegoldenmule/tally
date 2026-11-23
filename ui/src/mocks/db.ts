// In-memory stand-in for the daemon's day state, used by the MSW handlers (dev, Playwright) and
// unit tests. It is deliberately simple: commands check expected versions (409), approved days
// refuse edits (423), every command gets a correlation id, and undo/redo restore per-entry
// before/after snapshots. Proposals, gaps and totals are re-derived from the sample day after each
// change with intervals.ts; this is NOT the engine (WP C) and must not be tested as one.
import type {
  CommandResult,
  CreateEntryBody,
  DayModel,
  Entry,
  GapMark,
  PatchEntryBody,
  Project,
  Proposal,
  Rule,
  RuleBody,
  Settings,
} from '@/api/types'
import {
  dayBounds,
  formatInstant,
  intersect,
  localDateOf,
  overlaps,
  parseDate,
  parseInstant,
  snap,
  subtract,
  union,
  type Interval,
} from '@/lib/intervals'
import { acceptedMerges } from '@/timeline/acceptedEntries'
import { fromWallClock } from '@/lib/time'
import type { ResolveConflictBodyT } from './bodies'
import { DEFAULT_SCENARIO, scenarios, type Scenario } from './fixtures'
import { CodexMock } from './codex'

/** A mock HTTP reply. */
export interface MockReply<T = unknown> {
  status: number
  body: T
}

interface DayState {
  base: DayModel
  entries: Entry[]
  gapMarks: GapMark[]
  dismissed: Set<string>
  accepted: Set<string>
  ignored: Set<string>
  status: DayModel['status']
  approvedAt?: string
}

interface Change {
  date: string
  entries: Map<string, { before: Entry | null; after: Entry | null }>
  marks: Map<string, { before: GapMark | null; after: GapMark | null }>
  dismissed?: { before: string[]; after: string[] }
  accepted?: { before: string[]; after: string[] }
  ignored?: { before: string[]; after: string[] }
  state: 'done' | 'undone'
}

const CROCKFORD = '0123456789ABCDEFGHJKMNPQRSTVWXYZ'

/** A ULID-shaped id (time part from `now`, random tail). */
export function mockUlid(now = Date.now()): string {
  let time = ''
  let n = now
  for (let i = 0; i < 10; i++) {
    time = CROCKFORD[n % 32] + time
    n = Math.floor(n / 32)
  }
  let rand = ''
  for (let i = 0; i < 16; i++) rand += CROCKFORD[Math.floor(Math.random() * 32)]
  return time + rand
}

type ProblemDetail = { location: string; value?: unknown; message?: string }

/** A problem reply; `errors` mirror the daemon's details (reason, date, expected_versions.<id>). */
function problem(status: number, title: string, detail: string, errors?: ProblemDetail[]): MockReply {
  return { status, body: { type: 'about:blank', status, title, detail, ...(errors ? { errors } : {}) } }
}

/** A 409 with the daemon's `reason` detail. */
function conflict(reason: string, detail: string, extra: ProblemDetail[] = []): MockReply {
  return problem(409, 'Conflict', detail, [{ location: 'reason', value: reason, message: reason }, ...extra])
}

const iv = (x: { start: string; end: string }): Interval => ({ start: parseInstant(x.start), end: parseInstant(x.end) })
const secs = (i: Interval) => Math.round((i.end - i.start) / 1000)
const clone = <T>(x: T): T => structuredClone(x)
const WEEKDAYS = ['sun', 'mon', 'tue', 'wed', 'thu', 'fri', 'sat'] as const

/** The mock database. One per page load (or per test). */
export class MockDb {
  readonly scenario: Scenario
  readonly settings: Settings
  readonly tz: string
  projects: Project[]
  tasks: Scenario['catalog']['tasks']
  clients: Scenario['catalog']['clients']
  rules: Rule[]
  private days = new Map<string, DayState>()
  private history = new Map<string, Change>()
  /** Called after any change with the dates that changed (the SSE `day.changed` feed). */
  onChange: (dates: string[]) => void = () => {}
  /** The Codex integration (GET and POST /api/integrations/codex*). */
  codex = new CodexMock()
  /** Test hook: how long command replies take (ms). The change itself is applied at once. */
  latencyMs = 0

  constructor(scenarioName: string = DEFAULT_SCENARIO) {
    this.scenario = scenarios[scenarioName] ?? scenarios[DEFAULT_SCENARIO]
    const day = clone(this.scenario.day)
    this.settings = clone(this.scenario.settings)
    this.tz = day.timezone
    this.projects = clone(this.scenario.catalog.projects)
    this.tasks = clone(this.scenario.catalog.tasks)
    this.clients = clone(this.scenario.catalog.clients)
    this.rules = clone(this.scenario.rules)
    this.days.set(day.date, {
      base: day,
      entries: clone(day.entries),
      gapMarks: clone(day.gap_marks),
      dismissed: new Set(day.dismissed_proposal_ids),
      accepted: new Set(),
      ignored: new Set(day.ignored_conflict_ids),
      status: day.status,
      approvedAt: day.approved_at,
    })
  }

  // -------------------------------------------------------------------------------------------
  // Reads

  private state(date: string): DayState {
    let s = this.days.get(date)
    if (!s) {
      s = {
        base: this.emptyDay(date),
        entries: [],
        gapMarks: [],
        dismissed: new Set(),
        accepted: new Set(),
        ignored: new Set(),
        status: 'open',
      }
      this.days.set(date, s)
    }
    return s
  }

  private emptyDay(date: string): DayModel {
    const b = dayBounds(date, this.tz)
    const { year, month, day } = parseDate(date)
    const wd = WEEKDAYS[new Date(Date.UTC(year, month - 1, day)).getUTCDay()]
    const work_hours = this.settings.work_hours[wd].map((r) => ({
      start: formatInstant(fromWallClock(date, r.start, this.tz)),
      end: formatInstant(fromWallClock(date, r.end, this.tz)),
    }))
    return {
      date,
      timezone: this.tz,
      start: formatInstant(b.start),
      end: formatInstant(b.end),
      engine_version: 2,
      inputs_hash: `mock-${date}`,
      status: 'open',
      ready_for_review: false,
      work_hours,
      lanes: { calendar: [], agents: [], commits: [] },
      proposals: [],
      entries: [],
      gaps: [],
      gap_marks: [],
      conflicts: [],
      dismissed_proposal_ids: [],
      ignored_conflict_ids: [],
      totals: { entry_seconds: 0, proposed_seconds: 0, gap_seconds: 0, marked_seconds: 0, by_project: [] },
      settings: clone(this.settings),
    }
  }

  /** The DayModel of `date`, re-derived from the current state. */
  getDay(date: string): DayModel {
    const s = this.state(date)
    const entries = [...s.entries].sort((a, b) => parseInstant(a.start) - parseInstant(b.start))
    const blocked = [...entries.map(iv), ...s.gapMarks.map(iv)]
    const proposals = s.base.proposals.filter(
      (p) => !s.dismissed.has(p.id) && !s.accepted.has(p.id) && !blocked.some((b) => overlaps(b, iv(p))),
    )
    const covered = union([...blocked, ...proposals.map(iv)])
    const grid = s.base.settings.grid_minutes
    const gaps = subtract(intersect(s.base.work_hours.map(iv), [iv(s.base)]), covered)
      .map((g) => ({ start: snap(g.start, this.tz, grid, 'nearest'), end: snap(g.end, this.tz, grid, 'nearest') }))
      .filter((g) => g.end > g.start)
      .map((g) => ({ start: formatInstant(g.start), end: formatInstant(g.end), seconds: secs(g) }))
    const liveEntryIds = new Set(entries.map((e) => e.id))
    const liveProposalIds = new Set(proposals.map((p) => p.id))
    const conflicts = s.base.conflicts.filter((c) => {
      if (s.ignored.has(c.id)) return false
      if (c.proposal_ids.length === 0 && c.entry_ids.length === 0) return true
      return c.proposal_ids.some((id) => liveProposalIds.has(id)) || c.entry_ids.some((id) => liveEntryIds.has(id))
    })
    const byProject = new Map<string, { project_id?: string; entry_seconds: number; proposed_seconds: number; billable_seconds: number }>()
    const bucket = (pid?: string) => {
      const k = pid ?? ''
      let b = byProject.get(k)
      if (!b) {
        b = { project_id: pid, entry_seconds: 0, proposed_seconds: 0, billable_seconds: 0 }
        byProject.set(k, b)
      }
      return b
    }
    for (const e of entries) {
      const b = bucket(e.project_id)
      b.entry_seconds += secs(iv(e))
      if (e.billable) b.billable_seconds += secs(iv(e))
    }
    for (const p of proposals) bucket(p.key.project_id).proposed_seconds += secs(iv(p))
    return clone({
      ...s.base,
      status: s.status,
      approved_at: s.approvedAt,
      entries,
      gap_marks: s.gapMarks,
      proposals,
      gaps,
      conflicts,
      dismissed_proposal_ids: [...s.dismissed],
      ignored_conflict_ids: [...s.ignored],
      entries_hash: entriesHash(entries),
      // Like the daemon's, the hash changes with the day's inputs: entries, gap marks, dismissals.
      inputs_hash: `${s.base.inputs_hash}~${fnv(JSON.stringify([entries, s.gapMarks, [...s.dismissed].sort(), [...s.ignored].sort()]))}`,
      totals: {
        entry_seconds: entries.reduce((n, e) => n + secs(iv(e)), 0),
        proposed_seconds: proposals.reduce((n, p) => n + secs(iv(p)), 0),
        gap_seconds: gaps.reduce((n, g) => n + g.seconds, 0),
        marked_seconds: s.gapMarks.reduce((n, g) => n + secs(iv(g)), 0),
        by_project: [...byProject.values()].map((b) => (b.project_id ? b : { ...b, project_id: undefined })),
      },
    })
  }

  // -------------------------------------------------------------------------------------------
  // Commands

  private find(id: string): { s: DayState; e: Entry } | undefined {
    for (const s of this.days.values()) {
      const e = s.entries.find((x) => x.id === id)
      if (e) return { s, e }
    }
    return undefined
  }

  private begin(date: string): Change {
    return { date, entries: new Map(), marks: new Map(), state: 'done' }
  }

  private putEntry(ch: Change, next: Entry | null, prevId?: string) {
    const id = next?.id ?? prevId!
    const found = this.find(id)
    const before = found ? clone(found.e) : null
    if (found) found.s.entries = found.s.entries.filter((x) => x.id !== id)
    if (next) this.state(next.date).entries.push(next)
    const prior = ch.entries.get(id)
    ch.entries.set(id, { before: prior ? prior.before : before, after: next ? clone(next) : null })
  }

  private commit(ch: Change, extraDates: string[] = []): MockReply<CommandResult> {
    const cid = mockUlid()
    this.history.set(cid, ch)
    const entries = [...ch.entries.values()].map((x) => x.after).filter((e): e is Entry => !!e)
    const deleted = [...ch.entries.entries()].filter(([, x]) => !x.after).map(([id]) => id)
    const dates = [...new Set([ch.date, ...extraDates, ...[...ch.entries.values()].flatMap((x) => [x.before?.date, x.after?.date])])].filter(
      (d): d is string => !!d,
    )
    this.onChange(dates)
    return {
      status: 200,
      body: {
        correlation_id: cid,
        dates,
        entries: clone(entries),
        deleted_entry_ids: deleted,
        gap_marks: [...ch.marks.values()].map((m) => m.after).filter((m): m is GapMark => !!m),
        days: dates.map((d) => {
          const day = this.getDay(d)
          return { date: d, inputs_hash: day.inputs_hash, entries_hash: day.entries_hash ?? '' }
        }),
      },
    }
  }

  private locked(date: string): MockReply | undefined {
    return this.state(date).status === 'approved'
      ? problem(423, 'Locked', `${date} is approved. Reopen the day to change it.`, [{ location: 'date', value: date }])
      : undefined
  }

  private stale(e: Entry, expected: number | undefined): MockReply | undefined {
    if (expected === undefined) return problem(422, 'Unprocessable Entity', 'expected_version is required')
    return e.version === expected
      ? undefined
      : conflict('version', `entry ${e.id} is at version ${e.version}, not ${expected}`, [
          { location: `body.expected_versions.${e.id}`, value: e.version },
        ])
  }

  private dateOf(t: number): string {
    return localDateOf(t, this.tz)
  }

  private validRange(start: string, end: string): MockReply | undefined {
    const a = Date.parse(start)
    const b = Date.parse(end)
    if (Number.isNaN(a) || Number.isNaN(b) || a >= b) return problem(422, 'Unprocessable Entity', 'start must be before end')
    return undefined
  }

  /** 422 unless [start, end) lies within one local day (an end at the next midnight is fine). */
  private oneDay(start: number, end: number): MockReply | undefined {
    const b = dayBounds(this.dateOf(start), this.tz)
    return end > b.end ? problem(422, 'Unprocessable Entity', 'an entry cannot span local midnight; split it first') : undefined
  }

  private billableDefault(projectId?: string): boolean {
    return this.projects.find((p) => p.id === projectId)?.billable_default ?? false
  }

  createEntry(body: CreateEntryBody): MockReply {
    const bad = this.validRange(body.start, body.end)
    if (bad) return bad
    if (body.origin && body.origin !== 'user') return problem(422, 'Unprocessable Entity', 'origin must be "user"')
    // Like the daemon: one entry per local day, split at every midnight, one correlation id.
    const end = Date.parse(body.end)
    const pieces: { date: string; start: number; end: number }[] = []
    for (let t = Date.parse(body.start); t < end; ) {
      const date = this.dateOf(t)
      const e = Math.min(end, dayBounds(date, this.tz).end)
      pieces.push({ date, start: t, end: e })
      t = e
    }
    for (const x of pieces) {
      const lock = this.locked(x.date)
      if (lock) return lock
    }
    const ch = this.begin(pieces[0].date)
    for (const x of pieces) {
      this.putEntry(ch, {
        id: mockUlid(),
        version: 1,
        date: x.date,
        start: formatInstant(x.start),
        end: formatInstant(x.end),
        project_id: body.project_id,
        task_id: body.task_id,
        description: body.description ?? '',
        billable: body.billable ?? this.billableDefault(body.project_id),
        origin: 'user',
      })
    }
    return { ...this.commit(ch), status: 201 }
  }

  patchEntry(id: string, body: PatchEntryBody, ifMatch?: string): MockReply {
    const found = this.find(id)
    if (!found) return problem(404, 'Not Found', `entry ${id} not found`)
    const expected = body.expected_version ?? (ifMatch ? Number(ifMatch.replaceAll('"', '')) : undefined)
    const st = this.stale(found.e, expected) ?? this.locked(found.e.date)
    if (st) return st
    const start = body.start ?? found.e.start
    const end = body.end ?? found.e.end
    const bad = this.validRange(start, end) ?? this.oneDay(Date.parse(start), Date.parse(end))
    if (bad) return bad
    // null (or "") clears project_id / task_id, as the daemon does.
    const fields = Object.entries(body).filter(([k, v]) => v !== undefined && k !== 'expected_version')
    const next: Entry = {
      ...found.e,
      ...Object.fromEntries(fields.map(([k, v]) => [k, (k === 'project_id' || k === 'task_id') && !v ? undefined : v])),
      start: formatInstant(Date.parse(start)),
      end: formatInstant(Date.parse(end)),
      version: found.e.version + 1,
      date: this.dateOf(Date.parse(start)),
    }
    if (body.project_id !== undefined && body.billable === undefined && body.project_id !== found.e.project_id) {
      next.billable = this.billableDefault(body.project_id ?? undefined)
    }
    const lock = this.locked(next.date)
    if (lock) return lock
    const ch = this.begin(found.e.date)
    this.putEntry(ch, next)
    // Like the daemon: an edit that makes matching entries touch or overlap combines them.
    const e0 = found.e
    const rangeOrKey =
      Date.parse(next.start) !== Date.parse(e0.start) || Date.parse(next.end) !== Date.parse(e0.end) ||
      (next.project_id ?? '') !== (e0.project_id ?? '') || (next.task_id ?? '') !== (e0.task_id ?? '') || next.billable !== e0.billable
    if (rangeOrKey) {
      const day = this.getDay(next.date)
      const others = day.entries.filter((e) => e.id !== id)
      for (const { survivor, absorbed } of acceptedMerges(day, others, [next])) {
        const orig = survivor.id === next.id ? next : this.find(survivor.id)!.e
        this.putEntry(ch, { ...survivor, version: orig.version + (orig.description === survivor.description ? 1 : 2) })
        for (const e of absorbed) this.putEntry(ch, null, e.id)
      }
    }
    return this.commit(ch)
  }

  deleteEntry(id: string, expected?: number): MockReply {
    const found = this.find(id)
    if (!found) return problem(404, 'Not Found', `entry ${id} not found`)
    const st = this.stale(found.e, expected) ?? this.locked(found.e.date)
    if (st) return st
    const ch = this.begin(found.e.date)
    this.putEntry(ch, null, id)
    return this.commit(ch)
  }

  /** POST /api/entries/delete: all or nothing, one correlation id. */
  deleteEntries(ids: string[], versions: Record<string, number>): MockReply {
    if (ids.length === 0) return problem(422, 'Unprocessable Entity', 'no entries to delete')
    const r = this.checkMany(ids, versions)
    if ('reply' in r) return r.reply
    const ch = this.begin(r.list[0].date)
    for (const e of r.list) this.putEntry(ch, null, e.id)
    return this.commit(ch)
  }

  splitEntry(id: string, at: string, expected?: number): MockReply {
    const found = this.find(id)
    if (!found) return problem(404, 'Not Found', `entry ${id} not found`)
    const st = this.stale(found.e, expected) ?? this.locked(found.e.date)
    if (st) return st
    const t = Date.parse(at)
    const i = iv(found.e)
    if (!(t > i.start && t < i.end)) return problem(422, 'Unprocessable Entity', 'at must be strictly inside the entry')
    const ch = this.begin(found.e.date)
    this.putEntry(ch, { ...found.e, end: formatInstant(t), version: found.e.version + 1 })
    this.putEntry(ch, { ...found.e, id: mockUlid(), start: formatInstant(t), version: 1 })
    return this.commit(ch)
  }

  private checkMany(ids: string[], versions: Record<string, number>): { list: Entry[] } | { reply: MockReply } {
    const list: Entry[] = []
    for (const id of ids) {
      const f = this.find(id)
      if (!f) return { reply: problem(404, 'Not Found', `entry ${id} not found`) }
      const st = this.stale(f.e, versions[id]) ?? this.locked(f.e.date)
      if (st) return { reply: st }
      list.push(f.e)
    }
    return { list }
  }

  mergeEntries(ids: string[], versions: Record<string, number>): MockReply {
    if (ids.length < 2) return problem(422, 'Unprocessable Entity', 'merge needs at least two entries')
    const r = this.checkMany(ids, versions)
    if ('reply' in r) return r.reply
    const list = [...r.list].sort((a, b) => parseInstant(a.start) - parseInstant(b.start))
    if (new Set(list.map((e) => e.date)).size > 1) return problem(422, 'Unprocessable Entity', 'entries are on different days')
    const first = list[0]
    const end = Math.max(...list.map((e) => parseInstant(e.end)))
    const ch = this.begin(first.date)
    this.putEntry(ch, { ...first, end: formatInstant(end), version: first.version + 1 })
    for (const e of list.slice(1)) this.putEntry(ch, null, e.id)
    return this.commit(ch)
  }

  shiftEntries(ids: string[], deltaSeconds: number, versions: Record<string, number>): MockReply {
    const r = this.checkMany(ids, versions)
    if ('reply' in r) return r.reply
    const d = deltaSeconds * 1000
    for (const e of r.list) {
      const bad = this.oneDay(parseInstant(e.start) + d, parseInstant(e.end) + d)
      if (bad) return bad
      const lock = this.locked(this.dateOf(parseInstant(e.start) + d))
      if (lock) return lock
    }
    const ch = this.begin(r.list[0]?.date ?? '')
    for (const e of r.list) {
      const s = parseInstant(e.start) + d
      this.putEntry(ch, { ...e, start: formatInstant(s), end: formatInstant(parseInstant(e.end) + d), version: e.version + 1, date: this.dateOf(s) })
    }
    return this.commit(ch)
  }

  snapEntries(ids: string[], grid: number | undefined, versions: Record<string, number>): MockReply {
    const r = this.checkMany(ids, versions)
    if ('reply' in r) return r.reply
    const g = grid ?? this.settings.grid_minutes
    const ch = this.begin(r.list[0]?.date ?? '')
    for (const e of r.list) {
      const s = snap(parseInstant(e.start), this.tz, g, 'nearest')
      let en = snap(parseInstant(e.end), this.tz, g, 'nearest')
      if (en <= s) en = snap(s + 1, this.tz, g, 'ceil')
      this.putEntry(ch, { ...e, start: formatInstant(s), end: formatInstant(en), version: e.version + 1 })
    }
    return this.commit(ch)
  }

  accept(date: string, body: { all?: boolean; proposal_ids?: string[]; inputs_hash: string }): MockReply {
    const lock = this.locked(date)
    if (lock) return lock
    const day = this.getDay(date)
    if (body.inputs_hash !== day.inputs_hash) return conflict('inputs_hash', `the suggestions of ${date} changed since you loaded the day`)
    const chosen: Proposal[] = body.all ? day.proposals : day.proposals.filter((p) => body.proposal_ids?.includes(p.id))
    if (chosen.length === 0) return problem(422, 'Unprocessable Entity', 'no matching proposals')
    const s = this.state(date)
    const ch = this.begin(date)
    ch.accepted = { before: [...s.accepted], after: [...s.accepted, ...chosen.map((p) => p.id)] }
    const fresh = chosen.map((p): Entry => ({
      id: mockUlid(),
      version: 1,
      date,
      start: p.start,
      end: p.end,
      project_id: p.key.project_id,
      task_id: p.key.task_id,
      billable: p.key.billable,
      description: p.description,
      origin: 'proposal',
    }))
    for (const p of chosen) s.accepted.add(p.id)
    for (const e of fresh) this.putEntry(ch, e)
    for (const { survivor, absorbed } of acceptedMerges(day, day.entries, fresh)) {
      const orig = this.find(survivor.id)!.e
      this.putEntry(ch, { ...survivor, version: orig.version + (orig.description === survivor.description ? 1 : 2) })
      for (const e of absorbed) this.putEntry(ch, null, e.id)
    }
    return this.commit(ch)
  }

  dismiss(date: string, ids: string[], restore = false): MockReply {
    const lock = this.locked(date)
    if (lock) return lock
    const s = this.state(date)
    const ch = this.begin(date)
    const before = [...s.dismissed]
    for (const id of ids) {
      if (restore) s.dismissed.delete(id)
      else s.dismissed.add(id)
    }
    ch.dismissed = { before, after: [...s.dismissed] }
    return this.commit(ch)
  }

  ignoreConflict(date: string, id: string, restore = false): MockReply {
    const s = this.state(date)
    if (!restore && s.ignored.has(id)) return { status: 200, body: { entries: [], deleted_entry_ids: [], gap_marks: [], dates: [], days: [] } }
    if (!restore && !this.getDay(date).conflicts.some((c) => c.id === id)) {
      return conflict('conflict_gone', `conflict ${id} is no longer a conflict of ${date}`)
    }
    const ch = this.begin(date)
    const before = [...s.ignored]
    if (restore) s.ignored.delete(id)
    else s.ignored.add(id)
    ch.ignored = { before, after: [...s.ignored] }
    return this.commit(ch)
  }

  /**
   * POST /api/days/{date}/conflicts/{id}/resolve, like the daemon: an overlap's other entry loses
   * the overlap (split evenly: the earlier entry keeps the first half); any other conflict's
   * uncovered time becomes entries of the chosen candidate (split evenly: consecutive equal
   * shares). One correlation id.
   */
  resolveConflict(date: string, id: string, body: ResolveConflictBodyT): MockReply {
    if (body.resolution !== 'give' && body.resolution !== 'split_even') {
      return problem(422, 'Unprocessable Entity', 'resolution must be "give" or "split_even"')
    }
    const lock = this.locked(date)
    if (lock) return lock
    const c = this.getDay(date).conflicts.find((x) => x.id === id)
    if (!c) return conflict('conflict_gone', `conflict ${id} is no longer a conflict of ${date}`)
    if (body.resolution === 'split_even' && body.candidate_ids) {
      const current = c.candidates.map((x) => x.candidate_id).sort()
      const seen = body.candidate_ids.toSorted()
      if (current.length !== seen.length || current.some((id, i) => id !== seen[i])) {
        return conflict('party_gone', "the conflict's candidates changed; refetch the day")
      }
    }
    const ch = this.begin(date)
    const range = iv(c)
    const byId = body.resolution === 'give' && !!body.candidate_id
    if (c.kind === 'overlap' && c.entry_ids.length === 2 && !byId) {
      if (body.resolution === 'give' && !body.entry_id) {
        return problem(422, 'Unprocessable Entity', 'give needs the entry_id that gets the time')
      }
      const es = c.entry_ids.map((x) => this.find(x)?.e)
      if (!es[0] || !es[1]) return problem(404, 'Not Found', 'entry not found')
      const party = body.resolution === 'give' ? c.entry_ids.indexOf(body.entry_id ?? '') : 0
      if (party < 0) return conflict('party_gone', `entry ${body.entry_id} is no longer a party of the conflict`)
      const first = parseInstant(es[1].start) < parseInstant(es[0].start) ? 1 : 0
      const mid = Math.floor((range.start + (range.end - range.start) / 2) / 60000) * 60000
      const cuts: Interval[][] =
        body.resolution === 'give'
          ? party === 0
            ? [[], [range]]
            : [[range], []]
          : first === 0
            ? [[{ start: mid, end: range.end }], [{ start: range.start, end: mid }]]
            : [[{ start: range.start, end: mid }], [{ start: mid, end: range.end }]]
      es.forEach((e, i) => {
        if (!e || cuts[i].length === 0) return
        const left = subtract([iv(e)], cuts[i])
        if (left.length === 0) return this.putEntry(ch, null, e.id)
        this.putEntry(ch, { ...e, start: formatInstant(left[0].start), end: formatInstant(left[0].end), version: e.version + 1 })
        for (const p of left.slice(1)) this.putEntry(ch, { ...e, id: mockUlid(), version: 1, start: formatInstant(p.start), end: formatInstant(p.end) })
      })
      return this.commit(ch)
    }
    const n = c.candidates.length
    if (n === 0 && !byId) return problem(422, 'Unprocessable Entity', `a ${c.kind} conflict has nothing to give its time to`)
    let party = -1
    if (byId) {
      party = c.candidates.findIndex((x) => x.candidate_id === body.candidate_id)
      if (party < 0) return conflict('party_gone', `candidate ${body.candidate_id} is no longer a party of the conflict`)
    } else if (body.resolution === 'give') {
      const key = body.key
      if (!key) return problem(422, 'Unprocessable Entity', 'give needs the candidate_id or key of the candidate that gets the time')
      const matches = c.candidates.flatMap((x, i) =>
        (key.project_id ?? '') === (x.key.project_id ?? '') &&
        (key.task_id ?? '') === (x.key.task_id ?? '') &&
        key.billable === x.key.billable &&
        (!body.rule_id || x.rule_id === body.rule_id) ? [i] : [],
      )
      if (matches.length === 0) return conflict('party_gone', 'that candidate is no longer a party of the conflict')
      if (matches.length > 1) return problem(422, 'Unprocessable Entity', 'several candidates match the legacy selector. Use candidate_id')
      party = matches[0]
    } else if (n < 2) {
      return problem(422, 'Unprocessable Entity', 'splitting needs at least two candidates')
    }
    const s = this.state(date)
    const free = subtract([range], [...s.entries.map(iv), ...s.gapMarks.map(iv)])
    const total = free.reduce((t, f) => t + f.end - f.start, 0)
    const shares: Interval[][] = c.candidates.map(() => [])
    if (body.resolution === 'give') shares[party] = free
    else {
      let k = 0
      let used = 0
      const share = total / n
      for (const f of free) {
        let cur = f.start
        while (cur < f.end) {
          const end = k === n - 1 ? f.end : Math.min(f.end, cur + share - used)
          shares[k].push({ start: cur, end })
          used += end - cur
          cur = end
          if (used >= share && k < n - 1) {
            k++
            used = 0
          }
        }
      }
    }
    shares.forEach((ivs, i) => {
      const cand = c.candidates[i]
      for (const x of ivs) {
        this.putEntry(ch, {
          id: mockUlid(),
          version: 1,
          date,
          start: formatInstant(x.start),
          end: formatInstant(x.end),
          project_id: cand.key.project_id,
          task_id: cand.key.task_id,
          billable: cand.key.billable,
          description: cand.label ?? '',
          origin: 'user',
        })
      }
    })
    return this.commit(ch)
  }

  markGap(body: { date: string; start: string; end: string; kind: GapMark['kind'] }): MockReply {
    const bad = this.validRange(body.start, body.end)
    if (bad) return bad
    const lock = this.locked(body.date)
    if (lock) return lock
    const mark: GapMark = { ...body, gap_id: mockUlid() }
    const ch = this.begin(body.date)
    this.state(body.date).gapMarks.push(mark)
    ch.marks.set(mark.gap_id, { before: null, after: clone(mark) })
    return { ...this.commit(ch), status: 201 }
  }

  unmarkGap(gapId: string): MockReply {
    for (const [date, s] of this.days) {
      const m = s.gapMarks.find((g) => g.gap_id === gapId)
      if (!m) continue
      const lock = this.locked(date)
      if (lock) return lock
      s.gapMarks = s.gapMarks.filter((g) => g.gap_id !== gapId)
      const ch = this.begin(date)
      ch.marks.set(gapId, { before: clone(m), after: null })
      return this.commit(ch)
    }
    return problem(404, 'Not Found', `gap ${gapId} not found`)
  }

  approve(date: string, entriesHash: string): MockReply {
    const day = this.getDay(date)
    if (day.entries_hash !== entriesHash) return problem(409, 'Conflict', 'entries_hash is stale')
    const s = this.state(date)
    s.status = 'approved'
    s.approvedAt = new Date().toISOString()
    this.onChange([date])
    return {
      status: 200,
      body: { correlation_id: mockUlid(), date, status: 'approved', entries_hash: entriesHash, approved_at: s.approvedAt },
    }
  }

  reopen(date: string): MockReply {
    const s = this.state(date)
    s.status = 'open'
    s.approvedAt = undefined
    this.onChange([date])
    return { status: 200, body: { correlation_id: mockUlid(), date, status: 'open', entries_hash: this.getDay(date).entries_hash ?? '' } }
  }

  private replay(cid: string, dir: 'undo' | 'redo'): MockReply {
    const ch = this.history.get(cid)
    if (!ch) return problem(404, 'Not Found', `correlation ${cid} not found`)
    if ((dir === 'undo') !== (ch.state === 'done'))
      return conflict(dir === 'undo' ? 'already_undone' : 'not_undone', `correlation ${cid} is already ${ch.state}`)
    const out = this.begin(ch.date)
    for (const [id, x] of ch.entries) {
      const target = dir === 'undo' ? x.before : x.after
      const cur = this.find(id)?.e
      if (cur?.date && this.locked(cur.date)) return this.locked(cur.date)!
      this.putEntry(out, target ? { ...clone(target), version: Math.max(cur?.version ?? 0, target.version) + 1 } : null, id)
    }
    const s = this.state(ch.date)
    for (const [id, m] of ch.marks) {
      const target = dir === 'undo' ? m.before : m.after
      s.gapMarks = s.gapMarks.filter((g) => g.gap_id !== id)
      if (target) s.gapMarks.push(clone(target))
      out.marks.set(id, { before: null, after: target })
    }
    if (ch.dismissed) s.dismissed = new Set(dir === 'undo' ? ch.dismissed.before : ch.dismissed.after)
    if (ch.accepted) s.accepted = new Set(dir === 'undo' ? ch.accepted.before : ch.accepted.after)
    if (ch.ignored) s.ignored = new Set(dir === 'undo' ? ch.ignored.before : ch.ignored.after)
    ch.state = dir === 'undo' ? 'undone' : 'done'
    const reply = this.commit(out)
    // Compensating events are not themselves undoable from the client's stack.
    this.history.delete(reply.body.correlation_id)
    return reply
  }

  undo(cid: string): MockReply {
    return this.replay(cid, 'undo')
  }

  redo(cid: string): MockReply {
    return this.replay(cid, 'redo')
  }

  createRule(body: RuleBody): MockReply<Rule> {
    const rule: Rule = { ...clone(body), id: mockUlid() }
    this.rules.push(rule)
    return { status: 201, body: rule }
  }

  /** Test hook: bumps an entry's version as if another window edited it (forces a 409). */
  bumpVersion(id: string): boolean {
    const f = this.find(id)
    if (!f) return false
    f.e.version++
    return true
  }
}

function fnv(s: string): string {
  let h = 2166136261
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 16777619) >>> 0
  return h.toString(16)
}

function entriesHash(entries: Entry[]): string {
  const s = entries.map((e) => `${e.id}:${e.version}`).join(',')
  let h = 2166136261
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 16777619) >>> 0
  return `mock-${h.toString(16)}`
}
