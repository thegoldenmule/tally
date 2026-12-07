// Vitest browser mode: the week screen against an in-memory API (MSW service worker).
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Outlet, RouterProvider, createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { http, HttpResponse } from 'msw'
import { setupWorker } from 'msw/browser'
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { page, userEvent } from 'vitest/browser'
import '@/index.css'
import type { DayModel, WeekModel } from '@/api/types'
import { todayLocal } from '@/lib/time'
import { toastQueue } from '@/lib/toast'
import { scenarios } from '@/mocks/fixtures'
import { WeekView } from './WeekView'
const toasts = () => toastQueue.visibleToasts.map((t) => t.content.message)
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const day = (date: string, status: 'open' | 'approved', unresolved: number, by: { project_id?: string; entry_seconds: number }[]) => ({
  date,
  status,
  unresolved,
  entry_seconds: by.reduce((n, b) => n + b.entry_seconds, 0),
  by_project: by.map((b) => ({ proposed_seconds: 0, billable_seconds: 0, ...b })),
})
const week = {
  week: '2026-W45',
  days: [
    day('2026-11-02', 'approved', 0, [{ project_id: 'p1', entry_seconds: 7200 }]),
    day('2026-11-03', 'open', 3, [{ project_id: 'p1', entry_seconds: 3600 }, { project_id: 'p2', entry_seconds: 1800 }, { entry_seconds: 900 }]),
    ...['04', '05', '06', '07', '08'].map((d) => day(`2026-11-${d}`, 'open', 0, [])),
  ],
  totals: { entry_seconds: 13500, proposed_seconds: 0, gap_seconds: 0, marked_seconds: 0, by_project: [] },
} as WeekModel

let exportBody: Record<string, unknown> | null = null
let exportFails = false
// While set, /api/export answers only once it resolves.
let exportGate: Promise<void> | null = null
let weekRequests = 0

// Today's DayModel gives the review badges their zone and review_time (WP L).
const today: DayModel = { ...scenarios['sample:meeting-overlap'].day, date: todayLocal(), status: 'open', ready_for_review: true }

const worker = setupWorker(
  http.get('/api/days/:date', () => HttpResponse.json(today)),
  // "system": today is the browser's date, as the test computes it.
  http.get('/api/settings', () => HttpResponse.json({ ...scenarios['sample:meeting-overlap'].settings, timezone: 'system' })),
  http.get('/api/weeks/:w', () => {
    weekRequests++
    return HttpResponse.json(week)
  }),
  http.get('/api/projects', () =>
    HttpResponse.json([
      { id: 'p1', code: 'WEB', name: 'Website', billable_default: true, external_refs: {}, archived: false },
      { id: 'p2', code: 'ADM', name: 'Admin', billable_default: false, external_refs: {}, archived: false },
    ]),
  ),
  http.post('/api/export', async ({ request }) => {
    exportBody = (await request.json()) as Record<string, unknown>
    if (exportGate) await exportGate
    if (exportFails) return HttpResponse.json({ title: 'Unprocessable Entity', status: 422, detail: 'no approved days' }, { status: 422 })
    return HttpResponse.json({
      exporter: 'csv',
      artifact: '/data/exports/week.csv',
      entry_ids: ['a', 'b'],
      days: ['2026-11-02'],
      skipped: [],
      already_exported: [],
      reused: false,
      content: 'entry_id,date\na,2026-11-02\n',
    })
  }),
)

let root: Root
let host: HTMLDivElement

beforeAll(async () => {
  await worker.start({ onUnhandledFrame: 'error', quiet: true })
})
afterAll(() => worker.stop())

beforeEach(() => {
  exportBody = null
  exportFails = false
  exportGate = null
  weekRequests = 0
  toastQueue.clear()
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const rootRoute = createRootRoute({ component: Outlet })
  const weekRoute = createRoute({ getParentRoute: () => rootRoute, path: '/week/$isoWeek', component: () => <WeekView isoWeek={weekRoute.useParams().isoWeek} /> })
  const dayRoute = createRoute({ getParentRoute: () => rootRoute, path: '/day/$date', component: () => <p>day view</p> })
  const router = createRouter({ routeTree: rootRoute.addChildren([weekRoute, dayRoute]), history: createMemoryHistory({ initialEntries: ['/week/2026-W45'] }) })
  act(() =>
    root.render(
      <QueryClientProvider client={qc}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    ),
  )
})

afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

describe('WeekView', () => {
  it('shows projects by day with totals, status chips and unresolved counts', async () => {
    await expect.element(page.getByTestId('week-table')).toBeVisible()
    expect(page.getByTestId('week-title').element().textContent).toMatch(/Week 45/)
    // Row labels come from the projects query, which may land after the week
    // table: wait for the row instead of reading it at once.
    await expect.poll(() => page.getByTestId('week-row-Website').query()?.textContent).toBe('Website2:001:00·····3:00')
    const chips = page.getByTestId('day-chip').elements().map((e) => e.textContent)
    expect(chips.filter((c) => c === 'Approved')).toHaveLength(1)
    expect(chips.filter((c) => c === 'Open')).toHaveLength(6)
    expect(page.getByTestId('unresolved').elements().map((e) => e.textContent)).toEqual(['3 to resolve'])
    expect(page.getByTestId('week-row-No project').elements()).toHaveLength(1)
  })

  it('marks open days whose review_time has passed as ready for review (WP L)', async () => {
    await expect.element(page.getByTestId('week-table')).toBeVisible()
    // 2026-11-02 is approved; the open days up to today are ready (today: the daemon says so).
    const want = week.days.filter((d) => d.status === 'open' && d.date <= today.date).map((d) => d.date)
    await expect.poll(() => week.days.filter((d) => page.getByTestId(`week-day-${d.date}`).element().querySelector('[data-testid="week-ready"]')).map((d) => d.date)).toEqual(want)
  })

  it('links each day to its day view', async () => {
    await userEvent.click(page.getByTestId('week-day-2026-11-03').getByRole('link'))
    await expect.element(page.getByText('day view')).toBeVisible()
  })

  it('exports the week as the chosen format', async () => {
    await expect.element(page.getByTestId('week-table')).toBeVisible()
    await userEvent.selectOptions(page.getByLabelText('Format'), 'json')
    await userEvent.click(page.getByRole('button', { name: 'Export' }))
    await expect.element(page.getByTestId('export-path')).toBeVisible()
    expect(page.getByTestId('export-path').element().textContent).toContain('week.csv')
    expect(exportBody).toEqual({ from: '2026-11-02', to: '2026-11-08', format: 'json' })
    // Exporting appends events; the week is refetched.
    await expect.poll(() => weekRequests).toBeGreaterThan(1)
  })

  it('copies the export to the clipboard', async () => {
    let copied: string | null = null
    const write = vi.spyOn(navigator.clipboard, 'write').mockImplementation(async (items) => {
      copied = await (await items[0].getType('text/plain')).text()
    })
    try {
      await expect.element(page.getByTestId('week-table')).toBeVisible()
      let release!: () => void
      exportGate = new Promise((r) => (release = r))
      await userEvent.click(page.getByRole('button', { name: 'Copy export to clipboard' }))
      // The write starts inside the click, before the export answers: Safari needs the gesture.
      await expect.poll(() => exportBody).not.toBeNull()
      expect(write).toHaveBeenCalledOnce()
      expect(copied).toBeNull()
      release()
      await expect.poll(() => copied).toBe('entry_id,date\na,2026-11-02\n')
      await expect.element(page.getByTestId('export-path')).toBeVisible()
      expect(exportBody).toEqual({ from: '2026-11-02', to: '2026-11-08', format: 'csv' })
      await expect.poll(toasts).toContain('Exported 2 entries and copied to the clipboard.')
    } finally {
      write.mockRestore()
    }
  })

  it('copies nothing when the export fails', async () => {
    exportFails = true
    let copied: string | null = null
    const write = vi.spyOn(navigator.clipboard, 'write').mockImplementation(async (items) => {
      copied = await (await items[0].getType('text/plain')).text()
    })
    try {
      await expect.element(page.getByTestId('week-table')).toBeVisible()
      await userEvent.click(page.getByRole('button', { name: 'Copy export to clipboard' }))
      await expect.poll(toasts).toContain('no approved days')
      expect(copied).toBeNull()
      expect(toasts().some((m) => m.includes('Could not copy'))).toBe(false)
    } finally {
      write.mockRestore()
    }
  })
})
