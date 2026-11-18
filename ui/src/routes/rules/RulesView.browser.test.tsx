// Vitest browser mode: the rules screen against an in-memory API (MSW service worker).
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { http, HttpResponse } from 'msw'
import { setupWorker } from 'msw/browser'
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { page, userEvent } from 'vitest/browser'
import '@/index.css'
import type { Project, Rule } from '@/api/types'
import { localDateOf } from '@/lib/intervals'
import { RulesView } from './RulesView'
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const projects = [
  { id: 'p1', code: 'WEB', name: 'Website', billable_default: true, external_refs: {}, archived: false },
  { id: 'p2', code: 'ADM', name: 'Admin', billable_default: false, external_refs: {}, archived: false },
] as Project[]
const repos = [{ id: 'r1', name: 'acme-api', root: '/work/acme-api' }]

let rules: Rule[] = []
let patched: { id: string; body: Record<string, unknown> }[] = []
let created: Record<string, unknown>[] = []

const worker = setupWorker(
  http.get('/api/rules', () => HttpResponse.json([...rules].sort((a, b) => b.priority - a.priority))),
  http.get('/api/projects', () => HttpResponse.json(projects)),
  http.get('/api/tasks', () => HttpResponse.json([])),
  http.get('/api/repos', () => HttpResponse.json(repos)),
  // The daemon's resolved zone: across the date line from most browsers (WP P5-time).
  http.get('/api/settings', () => HttpResponse.json({ timezone: 'system', resolved_timezone: 'Pacific/Kiritimati' })),
  http.get('/api/rules/:id', () => HttpResponse.json({}, { headers: { ETag: '3' } })),
  http.post('/api/rules', async ({ request }) => {
    const b = (await request.json()) as Record<string, unknown>
    created.push(b)
    const r = { id: `new${created.length}`, ...b, priority: b.priority || 100 } as unknown as Rule
    rules = [...rules, r]
    return HttpResponse.json(r, { status: 201 })
  }),
  http.patch('/api/rules/:id', async ({ params, request }) => {
    const b = (await request.json()) as Record<string, unknown>
    patched.push({ id: String(params.id), body: b })
    rules = rules.map((r) => (r.id === params.id ? ({ id: r.id, ...b } as unknown as Rule) : r))
    return HttpResponse.json(rules.find((r) => r.id === params.id))
  }),
  http.post('/api/rules/:id/test', ({ request }) => {
    const date = new URL(request.url).searchParams.get('date')
    return HttpResponse.json({
      date,
      matches: [
        { kind: 'turn', ref: 's/p', start: '2026-11-02T09:00:00Z', end: '2026-11-02T09:30:00Z', label: 'app · feature', seconds: 1800, rule_id: 'hi', project_id: 'p2' },
        { kind: 'turn', ref: 's/p', start: '2026-11-02T09:30:00Z', end: '2026-11-02T10:00:00Z', label: 'app · main', seconds: 1800, rule_id: 'lo1', project_id: 'p1' },
        { kind: 'turn', ref: 's/p', start: '2026-11-02T10:00:00Z', end: '2026-11-02T10:15:00Z', label: 'app · release', seconds: 900 },
      ],
      seconds: 4500,
      shadowed_by: ['hi'],
      ties: ['lo2'],
    })
  }),
)

let root: Root
let host: HTMLDivElement

beforeAll(async () => {
  await worker.start({ onUnhandledFrame: 'error', quiet: true })
})
afterAll(() => worker.stop())

const rule = (id: string, priority: number, value: string, project = 'p1'): Rule => ({
  id,
  priority,
  enabled: true,
  match: { kind: 'branch_regex', value },
  then: { project_id: project },
})

beforeEach(() => {
  rules = [rule('hi', 200, '^feature$', 'p2'), rule('lo1', 100, '.*'), rule('lo2', 100, '^release$')]
  patched = []
  created = []
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  act(() =>
    root.render(
      <QueryClientProvider client={qc}>
        <RulesView />
      </QueryClientProvider>,
    ),
  )
})

afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

describe('RulesView', () => {
  it('lists rules by priority and flags equal priorities', async () => {
    const rows = page.getByTestId('rule-row')
    await expect.element(rows.first()).toBeVisible()
    expect(rows.elements()).toHaveLength(3)
    expect(rows.first().element().textContent).toContain('^feature$')
    const tied = page.getByText('Same priority as 1 other')
    expect(tied.elements()).toHaveLength(2)
  })

  it('moves a rule down by changing only the priorities that must change', async () => {
    await userEvent.click(page.getByRole('button', { name: 'Lower priority' }).first())
    await expect.poll(() => patched.length).toBe(2)
    // "hi" (200) passes below lo1 (100): it becomes 99, and lo2 (100) drops to 98 so nothing ties.
    expect(patched[0]).toMatchObject({ id: 'hi', body: { priority: 99, enabled: true, expected_version: 3 } })
    expect(patched[1]).toMatchObject({ id: 'lo2', body: { priority: 98 } })
  })

  it('creates a rule with the default priority when the field is blank', async () => {
    await userEvent.click(page.getByRole('button', { name: 'Add rule' }))
    await userEvent.selectOptions(page.getByLabelText('When the evidence is'), 'calendar_title_regex')
    await userEvent.fill(page.getByLabelText('Value'), '^Retro$')
    await userEvent.selectOptions(page.getByLabelText('Book it to project'), 'p2')
    await userEvent.selectOptions(page.getByLabelText('Billable'), 'no')
    await userEvent.click(page.getByRole('button', { name: 'Create' }))
    await expect.poll(() => created.length).toBe(1)
    expect(created[0]).toMatchObject({
      priority: 0,
      enabled: true,
      match: { kind: 'calendar_title_regex', value: '^Retro$' },
      then: { project_id: 'p2', billable: false },
    })
  })

  it('picks a repository by name', async () => {
    await userEvent.click(page.getByRole('button', { name: 'Add rule' }))
    await userEvent.selectOptions(page.getByLabelText('Repository'), 'r1')
    await userEvent.selectOptions(page.getByLabelText('Book it to project'), 'p1')
    await userEvent.click(page.getByRole('button', { name: 'Create' }))
    await expect.poll(() => created.length).toBe(1)
    expect(created[0]).toMatchObject({ match: { kind: 'repo', value: 'r1' } })
  })

  it('tests a rule on a day and shows shadowing and ties', async () => {
    await userEvent.click(page.getByRole('button', { name: 'Test rule on a day' }).nth(1))
    await userEvent.fill(page.getByLabelText('Day'), '2026-11-02')
    await userEvent.click(page.getByRole('button', { name: 'Run test' }))
    const result = page.getByTestId('rule-test-result')
    await expect.element(result).toBeVisible()
    const text = result.element().textContent ?? ''
    const rows = result.getByRole('listitem').elements()
    expect(rows.map((r) => r.textContent)).toEqual([
      expect.stringContaining('^feature$ → Admin'),
      expect.stringContaining('.* → Website'),
      expect.stringContaining('No winning rule'),
    ])
    expect(text).toContain('Other rules win some of these matches')
    expect(text).toContain('Same priority and also matching')
  })

  it("defaults the test day to today in the daemon's zone, and keeps a picked day", async () => {
    await userEvent.click(page.getByRole('button', { name: 'Test rule on a day' }).nth(1))
    const day = page.getByLabelText('Day')
    await expect.poll(() => (day.element() as HTMLInputElement).value).toBe(localDateOf(Date.now(), 'Pacific/Kiritimati'))
    await userEvent.fill(day, '2028-02-29')
    expect((day.element() as HTMLInputElement).value).toBe('2028-02-29')
  })
})
