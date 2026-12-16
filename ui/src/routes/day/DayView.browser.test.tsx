// Vitest browser mode: WP L's parts of the day view against the in-memory mock daemon (MSW
// service worker over MockDb): the gap quick-fill popover, the conflicts drawer (each
// resolution, each one undo step), review mode, the header's approve / reopen / export, Accept
// all in the Suggested lane header, and the "Remember this" dialog.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Outlet, RouterProvider, createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { http, HttpResponse } from 'msw'
import { setupWorker } from 'msw/browser'
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { page, userEvent } from 'vitest/browser'
import '@/index.css'
import { dayQueryKey } from '@/api/queryKeys'
import { Toaster } from '@/app/Toaster'
import { MockDb } from '@/mocks/db'
import { makeHandlers } from '@/mocks/handlers'
import { handleStreamEvent } from '@/lib/sse'
import { toastQueue } from '@/lib/toast'
import { resetCommandState } from '@/timeline/commands'
import { emptyUndo, undoStore } from '@/timeline/undoStack'
import { DayView } from './DayView'
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const D = '2026-11-02'
const ENTRY = '01M6F4DGR04RE2FNA6Z78Y6YCF'
let db: MockDb
const worker = setupWorker()

let root: Root
let host: HTMLDivElement
let reviewChanges: boolean[] = []
let qc: QueryClient

function Harness() {
  const [review, setReview] = useState(false)
  return (
    <DayView
      date={D}
      review={review}
      onReview={(on) => {
        reviewChanges.push(on)
        setReview(on)
      }}
    />
  )
}

beforeAll(async () => {
  await worker.start({ onUnhandledFrame: 'error', quiet: true })
})
afterAll(() => worker.stop())

beforeEach(() => {
  db = new MockDb('sample:meeting-overlap')
  worker.resetHandlers(...makeHandlers(db))
  resetCommandState()
  undoStore.set(emptyUndo)
  toastQueue.clear()
  reviewChanges = []
  host = document.createElement('div')
  host.style.width = '1400px'
  document.body.append(host)
  root = createRoot(host)
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const rootRoute = createRootRoute({ component: Outlet })
  const dayRoute = createRoute({ getParentRoute: () => rootRoute, path: '/day/$date', component: Harness })
  const router = createRouter({ routeTree: rootRoute.addChildren([dayRoute]), history: createMemoryHistory({ initialEntries: [`/day/${D}`] }) })
  act(() =>
    root.render(
      <QueryClientProvider client={qc}>
        <RouterProvider router={router} />
        <Toaster />
      </QueryClientProvider>,
    ),
  )
})

afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

const block = (id: string) => page.getByTestId('timeline').element().querySelector<HTMLElement>(`[data-block-id="${id}"]`)
const day = () => db.getDay(D)
const drawer = () => page.getByTestId('conflicts-drawer')
const conflictItem = (id: string) => drawer().element().querySelector(`[data-conflict-id="${id}"]`)

async function loaded() {
  await expect.element(page.getByTestId('timeline')).toBeVisible()
  // The catalog (projects, then tasks) loads after the day: until every query settles, the
  // summary names projects and tasks by id or not at all, and the longer names that replace
  // them can change its height. Layout snapshots must start from the loaded page.
  await vi.waitFor(() => expect(page.getByTestId('day-summary-panel').element().textContent).not.toMatch(/\bprj-/))
  await vi.waitFor(() => expect(qc.isFetching()).toBe(0))
  // Task names arrive with their own query: wait until it holds data, not just until nothing
  // is fetching (a failed first fetch is retried later and would rename candidates mid-test).
  await vi.waitFor(() => {
    const tasks = qc.getQueryCache().findAll({ predicate: (q) => JSON.stringify(q.queryKey).includes('/api/tasks') })
    expect(tasks.length > 0 && tasks.every((q) => q.state.status === 'success' && q.state.data !== undefined)).toBe(true)
  })
  // Under load the web font can arrive after the first paint and re-wrap the text once. Geist
  // is split into unicode-range subsets loaded on first use (→, –, · …), so load the faces for
  // every character on the page, then wait for any load still in flight.
  await document.fonts.load('400 16px "Geist Variable"', document.body.textContent ?? '')
  await document.fonts.load('600 16px "Geist Variable"', document.body.textContent ?? '')
  await document.fonts.ready
}

/** A gate a mock handler waits on until the test opens it. */
function gate(held: boolean) {
  let open = () => {}
  const wait = held ? new Promise<void>((r) => (open = r)) : Promise.resolve()
  // A failing test must not leave a request hanging into the next one.
  onTestFinished(() => open())
  return { wait, open: () => open() }
}

async function openGap(start: string) {
  await loaded()
  const el = block(`gap:${start}`)!
  act(() => el.focus())
  await userEvent.keyboard('{Enter}')
  await expect.element(page.getByTestId('gap-popover')).toBeVisible()
}

it('opens keyboard help with ? when the project lane header has focus', async () => {
  const header = page.getByRole('button', { name: 'Details for acme-api' })
  await expect.element(header).toBeVisible()
  act(() => (header.element() as HTMLButtonElement).focus())
  await expect.element(header).toHaveFocus()
  await userEvent.keyboard('?')
  await expect.element(page.getByRole('dialog', { name: 'Keyboard shortcuts' })).toBeVisible()
})

describe('gap quick-fill popover', () => {
  it('opens from the keyboard and marks exactly the gap as a break', async () => {
    const gap = day().gaps[0]
    await openGap(gap.start)
    expect(page.getByTestId('gap-popover').element().textContent).toContain('Fill the gap 8:00–9:00 am (1 h)')
    await userEvent.click(page.getByRole('button', { name: 'Break' }))
    await vi.waitFor(() => expect(day().gap_marks.find((g) => g.kind === 'break' && g.start === gap.start)?.end).toBe(gap.end))
    await vi.waitFor(() => expect(block(`gap:${gap.start}`)).toBeNull())
    // Focus goes back to the timeline, not <body>.
    expect(document.activeElement?.closest('[data-testid="timeline"]')).not.toBeNull()
  })

  it('books a recent project to exactly the gap, and Leave unknown acknowledges it', async () => {
    const gap = day().gaps[1]
    await openGap(gap.start)
    const recent = page.getByRole('region', { name: 'Recent projects' }).getByRole('button')
    await expect.element(recent.first()).toBeVisible()
    await userEvent.click(recent.first())
    await vi.waitFor(() => expect(day().entries.find((e) => e.start === gap.start)).toMatchObject({ end: gap.end, project_id: 'prj-acme-api' }))

    const next = day().gaps[0]
    await openGap(next.start)
    await userEvent.click(page.getByRole('button', { name: 'Leave unknown' }))
    await vi.waitFor(() => expect(day().gap_marks.find((g) => g.start === next.start)?.kind).toBe('unknown_ack'))
  })

  it('books another project from the list, and Escape closes without a change', async () => {
    const gap = day().gaps[0]
    await openGap(gap.start)
    await userEvent.keyboard('{Escape}')
    await expect.element(page.getByTestId('gap-popover')).not.toBeInTheDocument()
    expect(day().entries).toHaveLength(1)
    await openGap(gap.start)
    await userEvent.selectOptions(page.getByLabelText('Another project'), 'prj-internal')
    await userEvent.click(page.getByRole('button', { name: 'Book' }))
    await vi.waitFor(() => expect(day().entries.find((e) => e.start === gap.start)?.project_id).toBe('prj-internal'))
  })
})

describe('conflicts drawer', () => {
  const standupProposal = () => day().proposals.some((p) => p.id === 'p-2')

  it('shows a warning in the drawer heading only when there are conflicts', async () => {
    const heading = drawer().getByRole('heading')
    await expect.element(heading).toHaveTextContent('2 conflicts')
    expect(heading.element().querySelector('svg.text-conflict')).not.toBeNull()

    await userEvent.click(page.getByRole('button', { name: 'Ignore the conflict at 9:30–10:00 am' }))
    await expect.element(heading).toHaveTextContent('1 conflict')
    expect(heading.element().querySelector('svg.text-conflict')).not.toBeNull()

    const ignoreRemaining = page.getByRole('button', { name: 'Ignore the conflict at 3:00–3:30 pm' })
    await expect.element(ignoreRemaining).toBeEnabled()
    await userEvent.click(ignoreRemaining)
    await expect.element(heading).toHaveTextContent('No conflicts')
    expect(heading.element().querySelector('svg.text-conflict')).toBeNull()
  })

  it('lists each conflict with a red outline, hatch, icon and a text label', async () => {
    await expect.element(drawer()).toBeVisible()
    const item = conflictItem('c-1')!
    // The visible title is just "Conflict"; the kind and time are for screen readers.
    expect(item.querySelector('p')!.textContent).toBe('Conflict: Claude during a meeting, 9:30–10:00 am')
    expect(item.querySelector('p .sr-only')!.textContent).toBe(': Claude during a meeting, 9:30–10:00 am')
    expect(item.querySelector('[aria-label="Competing for this time"]')).toBeNull()
    // "Give to…" labels a list of buttons named by project, each in its client colour.
    const gives = item.querySelector('ul')!
    expect(document.getElementById(gives.getAttribute('aria-labelledby')!)!.textContent).toBe('Give to…')
    const buttons = Array.from(gives.querySelectorAll('button'))
    // The catalog (and so the project names and client colours) can load after the day.
    await vi.waitFor(() => expect(buttons.map((b) => b.textContent)).toEqual(['Internal meetings · Stand-ups', 'Acme API · Development']))
    // The inline fill: the computed colour can be mid-transition.
    const fills = () => buttons.map((b) => b.style.backgroundColor)
    await vi.waitFor(() => expect(fills()[0]).not.toBe(fills()[1]))
    expect(fills().every((f) => f.includes('var(--client-lightness)'))).toBe(true)
    expect(item.className).toContain('border-conflict')
    expect(item.querySelector('.tl-conflict-hatch')).not.toBeNull()
    expect(item.querySelector('svg')).not.toBeNull()
    // The unmapped meeting has nothing to choose between: only Ignore.
    const other = conflictItem('c-2')!
    expect(Array.from(other.querySelectorAll('button'), (b) => b.textContent)).toEqual(['Ignore'])
    // With no projects to list, the card says what the conflict is.
    expect(other.textContent).toContain('Meeting without a project, ')
  })

  it('tells users to open the suggestion when a conflict needs a project', async () => {
    await loaded()
    const model = day()
    const conflict = model.conflicts.find((c) => c.id === 'c-2')!
    worker.use(http.get('/api/days/:date', () => HttpResponse.json({ ...model, conflicts: [{ ...conflict, kind: 'needs_project' }] })))
    await act(() => qc.invalidateQueries())
    await expect.element(drawer().getByText('Open the suggestion and choose a project, or add a rule with “Remember this”.')).toBeVisible()
  })

  for (const [name, party] of [
    ['Internal meetings · Stand-ups', 0],
    ['Acme API · Development', 1],
  ] as const) {
    it(`gives the time to ${name}, and one undo restores the conflict`, async () => {
      await expect.element(drawer()).toBeVisible()
      await userEvent.click(page.getByRole('button', { name: `Give 9:30–10:00 am to ${name}` }))
      await vi.waitFor(() => expect(day().conflicts.map((c) => c.id)).not.toContain('c-1'))
      const made = day().entries.find((e) => e.start === '2026-11-02T15:30:00Z')!
      expect(made).toMatchObject({ end: '2026-11-02T16:00:00Z', project_id: party === 0 ? 'prj-internal' : 'prj-acme-api' })
      await vi.waitFor(() => expect(conflictItem('c-1')).toBeNull())
      expect(document.activeElement?.closest('[data-testid="conflicts-drawer"]')).not.toBeNull()
      await userEvent.click(page.getByRole('button', { name: 'Undo' }))
      await vi.waitFor(() => expect(day().entries).toHaveLength(1))
      expect(standupProposal()).toBe(true)
      await vi.waitFor(() => expect(conflictItem('c-1')).not.toBeNull())
    })
  }

  it.each(['First branch', 'Second branch'])('gives time to %s when same-key candidates reorder, and undoes it', async (name) => {
    await loaded()
    const getDay = db.getDay.bind(db)
    let reordered = false
    const spy = vi.spyOn(db, 'getDay').mockImplementation((date) => {
      const model = getDay(date)
      const conflict = model.conflicts.find((c) => c.id === 'c-1')
      if (conflict) {
        const activity = conflict.candidates[1]
        const first = { ...activity, candidate_id: 'cc-first', label: 'First branch' }
        const second = { ...activity, candidate_id: 'cc-second', label: 'Second branch' }
        conflict.candidates = reordered ? [second, first] : [first, second]
      }
      return model
    })
    onTestFinished(() => spy.mockRestore())
    await act(() => qc.invalidateQueries())
    const button = drawer().getByRole('button', { name: `Give 9:30–10:00 am to Acme API · Development (${name})` })
    await expect.element(button).toBeEnabled()
    const original = button.element()
    const rows = () => conflictItem('c-1')!.querySelectorAll('ul[aria-labelledby] > li')
    const originalRow = rows()[name === 'First branch' ? 0 : 1]

    reordered = true
    act(() => handleStreamEvent(qc, 'day.changed', { date: D }))
    await vi.waitFor(() => expect(rows()[0].textContent).toContain('Second branch'))
    expect(button.element()).toBe(original)
    expect(rows()[name === 'First branch' ? 1 : 0]).toBe(originalRow)

    const resolve = vi.spyOn(db, 'resolveConflict')
    onTestFinished(() => resolve.mockRestore())
    await userEvent.click(button)
    await vi.waitFor(() => expect(conflictItem('c-1')).toBeNull())
    expect(resolve).toHaveBeenCalledWith(D, 'c-1', { resolution: 'give', candidate_id: name === 'First branch' ? 'cc-first' : 'cc-second' })
    expect(day().entries.find((e) => e.start === '2026-11-02T15:30:00Z')).toMatchObject({
      end: '2026-11-02T16:00:00Z',
      project_id: 'prj-acme-api',
      description: name,
    })

    await userEvent.click(page.getByRole('button', { name: 'Undo' }))
    await expect.element(button).toBeEnabled()
    expect(day().entries.map((e) => e.id)).toEqual([ENTRY])
  })

  it('refetches when the selected candidate ID changed under the same conflict', async () => {
    await loaded()
    const getDay = db.getDay.bind(db)
    const spy = vi.spyOn(db, 'getDay').mockImplementation((date) => {
      const model = getDay(date)
      const candidate = model.conflicts.find((c) => c.id === 'c-1')?.candidates[1]
      if (candidate) Object.assign(candidate, { candidate_id: 'cc-replacement', label: 'Replacement branch' })
      return model
    })
    onTestFinished(() => spy.mockRestore())
    await userEvent.click(drawer().getByRole('button', { name: 'Give 9:30–10:00 am to Acme API · Development' }))
    await expect.element(page.getByText('This conflict changed; here is the latest')).toBeVisible()
    const latest = drawer().getByRole('button', { name: 'Give 9:30–10:00 am to Acme API · Development' })
    await expect.element(latest).toBeEnabled()
    expect(day().entries.map((e) => e.id)).toEqual([ENTRY])
    const resolve = vi.spyOn(db, 'resolveConflict')
    onTestFinished(() => resolve.mockRestore())
    await userEvent.click(latest)
    await vi.waitFor(() => expect(conflictItem('c-1')).toBeNull())
    expect(resolve).toHaveBeenCalledWith(D, 'c-1', { resolution: 'give', candidate_id: 'cc-replacement' })
  })

  it('preserves drawer nodes, focus and enabled actions through repeated stream refetches', async () => {
    await loaded()
    const give = drawer().getByRole('button', { name: 'Give 9:30–10:00 am to Internal meetings · Stand-ups' })
    await expect.element(give).toBeEnabled()
    const list = drawer().element()
    const cards = Array.from(list.querySelectorAll('[data-testid="conflict-item"]'))
    const button = give.element() as HTMLButtonElement
    const panel = page.getByTestId('day-summary-panel').element()
    act(() => button.focus())
    await expect.element(give).toHaveFocus()
    const height = panel.getBoundingClientRect().height
    const opacity = getComputedStyle(button).opacity

    const expectSteady = () => {
      expect(drawer().element()).toBe(list)
      const current = list.querySelectorAll('[data-testid="conflict-item"]')
      expect(current).toHaveLength(cards.length)
      cards.forEach((card, i) => expect(current[i]).toBe(card))
      expect(give.element()).toBe(button)
      expect(document.activeElement).toBe(button)
      expect(list.querySelector('button:disabled')).toBeNull()
      expect(getComputedStyle(button).opacity).toBe(opacity)
      expect(getComputedStyle(drawer().getByText('Updating…', { exact: true }).element()).visibility).toBe('hidden')
      expect(panel.getBoundingClientRect().height).toBe(height)
    }

    for (let i = 0; i < 3; i++) {
      let release = () => {}
      let started = () => {}
      const pending = new Promise<void>((resolve) => { release = resolve })
      const requested = new Promise<void>((resolve) => { started = resolve })
      worker.use(http.get('/api/days/:date', async () => {
        started()
        await pending
        return HttpResponse.json(day())
      }, { once: true }))
      try {
        await act(async () => {
          handleStreamEvent(qc, 'day.changed', { date: D })
          await requested
        })
        expect(qc.isFetching({ queryKey: dayQueryKey(D) })).toBe(1)
        expectSteady()
      } finally {
        release()
      }
      await vi.waitFor(() => expect(qc.isFetching()).toBe(0))
      expectSteady()
    }
  })

  it('shows a refresh error alongside the cached cards at the same summary height', async () => {
    host.style.width = '390px'
    await loaded()
    const card = conflictItem('c-1')
    const panel = page.getByTestId('day-summary-panel').element()
    const height = panel.getBoundingClientRect().height
    const give = drawer().getByRole('button', { name: 'Give 9:30–10:00 am to Internal meetings · Stand-ups' })
    await expect.element(give).toBeEnabled()
    act(() => (give.element() as HTMLButtonElement).focus())
    worker.use(http.get('/api/days/:date', () => HttpResponse.json({ title: 'Refresh failed' }, { status: 500 }), { once: true }))
    await act(() => qc.invalidateQueries())
    const note = drawer().getByRole('status').first()
    await expect.element(note).toHaveTextContent('Refresh failed. Showing the last loaded day.')
    expect(conflictItem('c-1')).toBe(card)
    expect(panel.getBoundingClientRect().height).toBe(height)
    await expect.element(give).toBeEnabled()
    await expect.element(give).toHaveFocus()

    await act(() => qc.invalidateQueries())
    await vi.waitFor(() => expect(note.element().textContent).toBe(''))
    expect(conflictItem('c-1')).toBe(card)
    expect(panel.getBoundingClientRect().height).toBe(height)
    await expect.element(give).toHaveFocus()
  })

  it('shows a failure on its card and disables only that card while retrying', async () => {
    host.style.width = '390px'
    await loaded()
    const card = conflictItem('c-1')!
    const panel = page.getByTestId('day-summary-panel').element()
    const height = panel.getBoundingClientRect().height
    const ignore = drawer().getByRole('button', { name: 'Ignore the conflict at 9:30–10:00 am' })
    const note = card.querySelector('[role="status"]')!
    worker.use(http.post('/api/days/:date/conflicts/:id/ignore', () => HttpResponse.json({}, { status: 503 }), { once: true }))
    await userEvent.click(ignore)
    await vi.waitFor(() => expect(note.textContent).toBe('Could not confirm the conflict change.'))
    expect(conflictItem('c-2')?.querySelector('[role="status"]')?.textContent).toBe('')
    await expect.element(ignore).toBeEnabled()
    expect(panel.getBoundingClientRect().height).toBe(height)
    await vi.waitFor(() => expect(qc.isFetching()).toBe(0))

    const write = gate(true)
    const refresh = gate(true)
    worker.use(
      http.post('/api/days/:date/conflicts/:id/ignore', async () => {
        await write.wait
        return HttpResponse.json(db.ignoreConflict(D, 'c-1').body as never)
      }, { once: true }),
      http.get('/api/days/:date', async () => {
        await refresh.wait
        return HttpResponse.json(day())
      }, { once: true }),
    )
    await userEvent.click(ignore)
    await expect.element(ignore).toBeDisabled()
    expect(card.querySelector('button:enabled')).toBeNull()
    expect(note.textContent).toBe('')
    await expect.element(drawer().getByRole('button', { name: 'Ignore the conflict at 3:00–3:30 pm' })).toBeEnabled()
    expect(panel.getBoundingClientRect().height).toBe(height)

    write.open()
    await vi.waitFor(() => expect(qc.isFetching({ queryKey: dayQueryKey(D) })).toBe(1))
    await expect.element(ignore).toBeEnabled()
    expect(card.querySelector('button:disabled')).toBeNull()
    expect(conflictItem('c-1')).toBe(card)
    expect(panel.getBoundingClientRect().height).toBe(height)
    refresh.open()
    await vi.waitFor(() => expect(conflictItem('c-1')).toBeNull())
  })

  it('a conflict another window already resolved says so and shows the latest day', async () => {
    await expect.element(drawer()).toBeVisible()
    db.ignoreConflict(D, 'c-1') // elsewhere, after this view loaded
    await userEvent.click(page.getByRole('button', { name: 'Split 9:30–10:00 am evenly' }))
    await expect.element(page.getByText('This conflict changed; here is the latest')).toBeVisible()
    await vi.waitFor(() => expect(conflictItem('c-1')).toBeNull())
    expect(drawer().element().textContent).not.toContain('Could not confirm')
  })

  it('splits the time evenly as one undo step', async () => {
    await expect.element(drawer()).toBeVisible()
    await userEvent.click(page.getByRole('button', { name: 'Split 9:30–10:00 am evenly' }))
    await vi.waitFor(() =>
      expect(
        day()
          .entries.filter((e) => e.id !== ENTRY)
          .map((e) => `${e.start}-${e.end} ${e.project_id}`)
          .sort(),
      ).toEqual(['2026-11-02T15:30:00Z-2026-11-02T15:45:00Z prj-internal', '2026-11-02T15:45:00Z-2026-11-02T16:00:00Z prj-acme-api']),
    )
    await userEvent.click(page.getByRole('button', { name: 'Undo' }))
    await vi.waitFor(() => expect(day().entries).toHaveLength(1))
  })

  it('ignores a conflict, and undo shows it again', async () => {
    await expect.element(drawer()).toBeVisible()
    await userEvent.click(page.getByRole('button', { name: 'Ignore the conflict at 3:00–3:30 pm' }))
    await vi.waitFor(() => expect(conflictItem('c-2')).toBeNull())
    expect(day().ignored_conflict_ids).toEqual(['c-2'])
    await userEvent.click(page.getByRole('button', { name: 'Undo' }))
    await vi.waitFor(() => expect(conflictItem('c-2')).not.toBeNull())
  })

  it('keeps cards enabled during stalled Undo and Redo requests', async () => {
    await loaded()
    await userEvent.click(drawer().getByRole('button', { name: 'Ignore the conflict at 3:00–3:30 pm' }))
    await vi.waitFor(() => expect(conflictItem('c-2')).toBeNull())
    const card = conflictItem('c-1')
    for (const dir of ['undo', 'redo'] as const) {
      const write = gate(true)
      const handle = vi.fn(async ({ request }: { request: Request }) => {
        const { correlation_id } = await request.json()
        await write.wait
        return HttpResponse.json(db[dir](correlation_id).body as never)
      })
      worker.use(http.post(`/api/${dir}`, handle, { once: true }))
      await userEvent.click(page.getByRole('button', { name: dir === 'undo' ? 'Undo' : 'Redo' }))
      await vi.waitFor(() => expect(handle).toHaveBeenCalledOnce())
      expect(drawer().element().querySelector('button:disabled')).toBeNull()
      expect(conflictItem('c-1')).toBe(card)
      write.open()
      await vi.waitFor(() => expect(conflictItem('c-2') !== null).toBe(dir === 'undo'))
    }
  })

  it('on an approved day only Ignore is enabled', async () => {
    await loaded()
    await userEvent.click(page.getByRole('button', { name: 'Approve day' }))
    await expect.element(page.getByTestId('day-status')).toHaveTextContent('Approved')
    await expect.element(page.getByRole('button', { name: 'Give 9:30–10:00 am to Internal meetings · Stand-ups' })).toBeDisabled()
    await expect.element(page.getByRole('button', { name: 'Split 9:30–10:00 am evenly' })).toBeDisabled()
    await expect.element(page.getByRole('button', { name: 'Ignore the conflict at 9:30–10:00 am' })).toBeEnabled()
  })
})

describe('review mode', () => {
  it('the toggle filters the timeline to unresolved items, sums them up in the header, and turns it off', async () => {
    await loaded()
    expect(block(`entry:${ENTRY}`)).not.toBeNull()
    expect(block('proposal:p-4')).not.toBeNull()
    await userEvent.click(page.getByTestId('review-toggle'))
    expect(reviewChanges).toEqual([true])
    await expect.element(page.getByTestId('review-summary')).toBeVisible()
    // The entry has a project and no conflict; p-4 is high confidence: both hidden.
    expect(block(`entry:${ENTRY}`)).toBeNull()
    expect(block('proposal:p-4')).toBeNull()
    expect(block('proposal:p-2')).not.toBeNull() // low confidence, in a conflict
    expect(block('proposal:p-5')).not.toBeNull()
    const gaps = day().gaps.length
    const summary = page.getByTestId('review-summary')
    expect(summary.element().getAttribute('role')).toBe('status')
    await expect.element(summary).toHaveTextContent(`${gaps} gaps, 2 conflicts and 2 low-confidence suggestions left`)
    // No bar of its own: no "Approve anyway", no "Exit review". The header's Approve day approves.
    expect(page.getByRole('button', { name: /Approve anyway|Exit review/ }).elements()).toHaveLength(0)
    await userEvent.click(page.getByRole('button', { name: 'Approve day' }))
    await vi.waitFor(() => expect(day().status).toBe('approved'))
    await expect.element(page.getByTestId('day-status')).toHaveTextContent('Approved')
    await expect.element(summary).toHaveTextContent('This day is approved')
    // The toggle turns it off, and the summary goes with it.
    await userEvent.click(page.getByTestId('review-toggle'))
    expect(reviewChanges).toEqual([true, false])
    await expect.element(page.getByTestId('review-summary')).not.toBeInTheDocument()
  })
})

describe('header actions', () => {
  it('approves with the reviewed entries_hash, reopens, and exports with the path in a 15 s toast', async () => {
    let approveBody: unknown
    worker.use(
      http.post('/api/days/:date/approve', async ({ request }) => {
        approveBody = await request.json()
        return HttpResponse.json(db.approve(D, (approveBody as { entries_hash: string }).entries_hash).body as never)
      }),
    )
    await loaded()
    const hash = day().entries_hash
    await userEvent.click(page.getByRole('button', { name: 'Approve day' }))
    await expect.element(page.getByTestId('day-status')).toHaveTextContent('Approved')
    expect(approveBody).toEqual({ entries_hash: hash })
    await userEvent.click(page.getByRole('button', { name: 'Reopen day' }))
    await expect.element(page.getByTestId('day-status')).toHaveTextContent('Open')
    await userEvent.click(page.getByRole('button', { name: 'Export' }))
    await expect.element(page.getByText('Exported to exports/mock.csv')).toBeVisible()
    // The toast is the path's only place: it stays longer than the usual 6 s.
    expect(toastQueue.visibleToasts.find((t) => t.content.message === 'Exported to exports/mock.csv')?.timeout).toBe(15_000)
    expect(page.getByTestId('export-path').elements()).toHaveLength(0)
  })

  it('a stale entries_hash (409) refetches the day and says so', async () => {
    await loaded()
    // Another window edits the day after this one loaded it.
    db.createEntry({ start: '2026-11-02T22:00:00Z', end: '2026-11-02T22:30:00Z' })
    await userEvent.click(page.getByRole('button', { name: 'Approve day' }))
    await expect.element(page.getByText(/The day changed since you reviewed it/)).toBeVisible()
    expect(day().status).toBe('open')
    await vi.waitFor(() => expect(block(`entry:${day().entries.find((e) => e.start === '2026-11-02T22:00:00Z')!.id}`)).not.toBeNull())
    // Approving again sends the fresh hash.
    await userEvent.click(page.getByRole('button', { name: 'Approve day' }))
    await vi.waitFor(() => expect(day().status).toBe('approved'))
  })

  it("shows the daemon's message for a future date (422) and a reused export", async () => {
    worker.use(
      http.post('/api/days/:date/approve', () =>
        HttpResponse.json({ status: 422, title: 'Unprocessable Entity', detail: '2026-11-02 is in the future; approve it once it has begun.' }, { status: 422 }),
      ),
      http.post('/api/export', () =>
        HttpResponse.json({ artifact: '/data/exports/day.csv', reused: true, days: [D], entry_ids: [], exporter: 'csv', skipped: [], already_exported: [D] }),
      ),
    )
    await loaded()
    await userEvent.click(page.getByRole('button', { name: 'Approve day' }))
    await expect.element(page.getByText('2026-11-02 is in the future; approve it once it has begun.')).toBeVisible()
    await userEvent.click(page.getByRole('button', { name: 'Export' }))
    await expect.element(page.getByText('Already exported: /data/exports/day.csv')).toBeVisible()
  })
})

describe('Accept all in the Suggested lane header', () => {
  type AcceptBody = { all?: boolean; proposal_ids?: string[]; inputs_hash: string }
  // The toolbar's button comes first in the DOM; the lane header's is inside its header.
  const toolbarAcceptAll = () => page.getByRole('button', { name: 'Accept all suggestions' }).nth(0)
  const laneButton = () => page.getByTestId('lane-accept-all')
  const laneAcceptAll = () => page.getByTestId('lane-header-suggested').getByRole('button', { name: 'Accept all suggestions' })
  const localEntries = () => page.getByTestId('timeline').element().querySelectorAll('[data-kind="entry"]').length
  const accepted = (n: number) => (n === 1 ? 'Suggestion accepted.' : `${n} suggestions accepted.`)

  /** Records each accept request's body, then lets the mock daemon answer it (once released, if held). */
  function recordAccepts(held = false) {
    const bodies: AcceptBody[] = []
    const g = gate(held)
    worker.use(
      http.post('/api/days/:date/accept', async ({ request }) => {
        const body = (await request.json()) as AcceptBody
        bodies.push(body)
        await g.wait
        return HttpResponse.json(db.accept(D, body).body as never)
      }),
    )
    return { bodies, release: g.open }
  }

  it('sends the same request as the toolbar, with its toast and undo, and disables itself once nothing is left', async () => {
    const { bodies } = recordAccepts()
    await loaded()
    const n = day().proposals.length
    expect(n).toBeGreaterThan(1)
    expect(toolbarAcceptAll().element()).not.toBe(laneAcceptAll().element())
    // Not a tab stop (the toolbar's button covers keyboard users), but named and clickable.
    expect(laneAcceptAll().element().tabIndex).toBe(-1)

    // The toolbar's request, then undone.
    let hash = day().inputs_hash
    await userEvent.click(toolbarAcceptAll())
    await vi.waitFor(() => expect(day().proposals).toHaveLength(0))
    expect(bodies[0]).toEqual({ all: true, inputs_hash: hash })
    await userEvent.click(page.getByRole('button', { name: 'Undo' }))
    await vi.waitFor(() => expect(day().proposals).toHaveLength(n))
    await expect.element(laneAcceptAll()).toBeEnabled()
    toastQueue.clear()

    // The lane header's: the same request, toast and result.
    hash = day().inputs_hash
    await userEvent.click(laneAcceptAll())
    await vi.waitFor(() => expect(day().proposals).toHaveLength(0))
    expect(bodies[1]).toEqual({ all: true, inputs_hash: hash })
    expect(bodies).toHaveLength(2)
    await expect.element(page.getByText(accepted(n))).toBeVisible()

    // Nothing left to accept: both are disabled.
    await expect.element(laneAcceptAll()).toBeDisabled()
    await expect.element(toolbarAcceptAll()).toBeDisabled()

    // Undo brings the suggestions (and the button) back.
    await userEvent.click(page.getByRole('button', { name: 'Undo' }))
    await vi.waitFor(() => expect(day().proposals).toHaveLength(n))
    await expect.element(laneAcceptAll()).toBeEnabled()
  })

  it('is disabled while its accept is pending, so a second press cannot accept twice', async () => {
    const { bodies, release } = recordAccepts(true)
    await loaded()
    const n = day().proposals.length
    const before = localEntries()
    await userEvent.click(laneAcceptAll())
    await vi.waitFor(() => expect(bodies).toHaveLength(1))
    // The lane is empty while the accept runs: one suggestion joins the existing entry and both buttons are off.
    await expect.element(laneAcceptAll()).toBeDisabled()
    await expect.element(toolbarAcceptAll()).toBeDisabled()
    expect(localEntries()).toBe(before + n - 1)
    release()
    await vi.waitFor(() => expect(day().entries.filter((e) => e.origin === 'proposal')).toHaveLength(n - 1))
    await expect.element(page.getByText(accepted(n))).toBeVisible()
    expect(bodies).toHaveLength(1)
    expect(page.getByText('no matching proposals').query()).toBeNull()
  })

  it('after a pending dismiss accepts and counts only the suggestions left', async () => {
    const { bodies } = recordAccepts()
    const dismissGate = gate(true)
    worker.use(
      http.post('/api/days/:date/dismiss', async ({ request }) => {
        const body = (await request.json()) as { proposal_ids: string[] }
        await dismissGate.wait
        return HttpResponse.json(db.dismiss(D, body.proposal_ids).body as never)
      }),
    )
    await loaded()
    const n = day().proposals.length
    const before = localEntries()
    await userEvent.click(page.getByRole('button', { name: /^Suggested: / }).first(), { button: 'right' })
    await userEvent.click(page.getByRole('menuitem', { name: 'Dismiss suggestion' }))
    await expect.element(laneAcceptAll()).toBeEnabled()
    await userEvent.click(laneAcceptAll())
    expect(localEntries()).toBe(before + n - 2)
    dismissGate.open()
    await vi.waitFor(() => expect(day().entries.filter((e) => e.origin === 'proposal')).toHaveLength(n - 2))
    expect(bodies).toHaveLength(1)
    await expect.element(page.getByText(accepted(n - 1))).toBeVisible()
  })

  it('in review mode accepts exactly the suggestions the lane shows; the toolbar still accepts all', async () => {
    const { bodies } = recordAccepts()
    await loaded()
    await userEvent.click(page.getByTestId('review-toggle'))
    await expect.element(page.getByTestId('review-summary')).toBeVisible()
    const shown = Array.from(page.getByTestId('timeline').element().querySelectorAll<HTMLElement>('[data-lane-id="suggested"][data-kind="proposal"]')).map(
      (el) => el.dataset.blockId!.slice('proposal:'.length),
    )
    expect(shown.length).toBeGreaterThan(0)
    expect(shown.length).toBeLessThan(day().proposals.length)
    const name = `Accept ${shown.length} shown ${shown.length === 1 ? 'suggestion' : 'suggestions'}`
    await expect.element(laneButton()).toHaveAccessibleName(name)
    await expect.element(laneButton()).toHaveTextContent(`Accept ${shown.length}`)
    await expect.element(page.getByRole('button', { name: 'Accept all suggestions', exact: true })).toBeEnabled()

    const hash = day().inputs_hash
    await userEvent.click(laneButton())
    await vi.waitFor(() => expect(day().entries.filter((e) => e.origin === 'proposal')).toHaveLength(shown.length))
    expect(bodies).toEqual([{ proposal_ids: shown, inputs_hash: hash }])
    // Nothing left in the filtered lane.
    await expect.element(laneButton()).toHaveAccessibleName('Accept 0 shown suggestions')
    await expect.element(laneButton()).toBeDisabled()
  })

  it('stays disabled, with the lane empty, between the reply and the refetch that follows it', async () => {
    const { bodies } = recordAccepts()
    await loaded()
    const n = day().proposals.length
    // From now on, day reads wait: the reply has landed, the refetch has not.
    const read = gate(true)
    let reads = 0
    worker.use(
      http.get('/api/days/:date', async () => {
        reads++
        await read.wait
        return HttpResponse.json(db.getDay(D) as never)
      }),
    )
    await userEvent.click(laneAcceptAll())
    // The queue drained (the reply is merged and the pending op gone) and refetches the day.
    await vi.waitFor(() => expect(reads).toBeGreaterThan(0))
    expect(bodies).toHaveLength(1)
    expect(page.getByTestId('timeline').element().querySelectorAll('[data-kind="proposal"]')).toHaveLength(0)
    await expect.element(laneAcceptAll()).toBeDisabled()
    await expect.element(toolbarAcceptAll()).toBeDisabled()
    read.open()
    await vi.waitFor(() => expect(day().entries.filter((e) => e.origin === 'proposal')).toHaveLength(n - 1))
    await expect.element(laneAcceptAll()).toBeDisabled()
  })

  it('is disabled on an approved day', async () => {
    const { bodies } = recordAccepts()
    await loaded()
    await expect.element(laneAcceptAll()).toBeEnabled()
    await userEvent.click(page.getByRole('button', { name: 'Approve day' }))
    await expect.element(page.getByTestId('day-status')).toHaveTextContent('Approved')
    await expect.element(laneAcceptAll()).toBeDisabled()
    await expect.element(toolbarAcceptAll()).toBeDisabled()
    expect(bodies).toEqual([])
  })

  it('header and track grow together when the header text needs more room', async () => {
    await loaded()
    const box = (id: string) => {
      const h = page.getByTestId(`lane-header-${id}`).element().getBoundingClientRect()
      const t = page.getByTestId('timeline').element().querySelector(`[role=group][data-lane-id="${id}"]`)!.getBoundingClientRect()
      return { h, t }
    }
    const normal = box('suggested').h.height
    // Larger text (like browser text zoom): the rem-sized header content outgrows 44 px.
    document.documentElement.style.fontSize = '24px'
    onTestFinished(() => {
      document.documentElement.style.fontSize = ''
    })
    await vi.waitFor(() => expect(box('suggested').h.height).toBeGreaterThan(normal))
    for (const id of ['calendar', 'suggested', 'timesheet']) {
      const { h, t } = box(id)
      expect(Math.abs(h.top - t.top), id).toBeLessThan(1)
      expect(Math.abs(h.height - t.height), id).toBeLessThan(1)
    }
    // Nothing spills out of the Suggested header.
    const header = page.getByTestId('lane-header-suggested').element()
    // Font resizing can take more than one ResizeObserver delivery.
    await vi.waitFor(() => {
      const content = header.querySelector<HTMLElement>('[data-header-content]')!.getBoundingClientRect()
      const outer = header.getBoundingClientRect()
      expect(content.top).toBeGreaterThanOrEqual(outer.top)
      expect(content.bottom).toBeLessThanOrEqual(outer.bottom)
    })
    // The section label (sized in rem) outgrows the 20 px gap, and the gap grows with it.
    const label = page.getByTestId('output-section-label').element()
    const labelBox = label.getBoundingClientRect()
    expect(labelBox.height).toBeGreaterThan(20)
    expect(label.querySelector('span')!.getBoundingClientRect().top).toBeGreaterThanOrEqual(labelBox.top)
    expect(Math.abs(labelBox.bottom - box('suggested').t.top)).toBeLessThan(1)
  })
})

/** The open block popover (its dialog). */
const popover = () => page.getByTestId('block-popover')

/** Opens a block's popover with a press without movement on it, as a pointer user would. */
async function openBlock(id: string) {
  await loaded()
  const el = block(id)!
  const r = el.getBoundingClientRect()
  const at = { bubbles: true, cancelable: true, pointerId: 3, button: 0, clientX: r.left + Math.min(10, r.width / 2), clientY: r.top + r.height / 2 }
  act(() => void el.dispatchEvent(new PointerEvent('pointerdown', at)))
  act(() => void el.dispatchEvent(new PointerEvent('pointerup', at)))
  await expect.element(popover()).toBeVisible()
}

describe('Remember this', () => {
  const REPO = 'd3bcb7a418f29e5d' // the sample's acme-api lane
  beforeEach(() => {
    worker.use(http.get('/api/repos', () => HttpResponse.json([{ id: REPO, name: 'acme-api', root: '/src/acme-api', ignored: false }])))
  })

  async function openDialog() {
    await openBlock(`entry:${ENTRY}`)
    await userEvent.click(popover().getByRole('button', { name: 'Remember this' }))
    await expect.element(page.getByTestId('remember-dialog')).toBeVisible()
  }

  it('shows the rule, lets the user edit the match, and shows the API problem text', async () => {
    const bodies: unknown[] = []
    let status = 409
    worker.use(
      http.post('/api/rules', async ({ request }) => {
        bodies.push(await request.json())
        if (status === 201) return HttpResponse.json({ id: 'r-new', ...(bodies.at(-1) as object) }, { status: 201 })
        return HttpResponse.json({ status, title: 'Conflict', detail: 'An identical rule already exists.' }, { status })
      }),
    )
    await openDialog()
    expect(page.getByLabelText('When the evidence is').element()).toHaveProperty('value', 'repo')
    // A repo match shows the repo's name; the id stays under the hood.
    const value = page.getByLabelText('Matching')
    await vi.waitFor(() => expect(value.element().tagName).toBe('SELECT')) // once the repo list loads
    await expect.element(value).toHaveValue(REPO)
    expect((value.element() as HTMLSelectElement).selectedOptions[0].textContent).toBe('acme-api (/src/acme-api)')
    expect(page.getByTestId('remember-target').element().textContent).toContain('Acme API')
    expect(page.getByTestId('remember-priority').element().textContent).toMatch(/^100/)
    await userEvent.click(page.getByRole('button', { name: 'Create rule' }))
    await expect.element(page.getByTestId('remember-dialog').getByRole('alert')).toHaveTextContent('An identical rule already exists.')
    // Edit the match: a branch regex instead; its default priority applies.
    await userEvent.selectOptions(page.getByLabelText('When the evidence is'), 'branch_regex')
    await userEvent.clear(page.getByLabelText('Matching'))
    await userEvent.type(page.getByLabelText('Matching'), '^feature/ABC-')
    status = 201
    await userEvent.click(page.getByRole('button', { name: 'Create rule' }))
    await expect.element(page.getByTestId('remember-dialog')).not.toBeInTheDocument()
    expect(bodies.at(-1)).toMatchObject({ priority: 100, enabled: true, match: { kind: 'branch_regex', value: '^feature/ABC-' }, then: { project_id: 'prj-acme-api' } })
    await expect.element(page.getByText(/Rule created/)).toBeVisible()
  })

  it('keeps the rule draft across a refetch and restores timeline focus when its source is gone', async () => {
    await openDialog()
    // Another window deletes the entry: the refetch drops it, its popover with it.
    const e = day().entries.find((x) => x.id === ENTRY)!
    db.deleteEntry(ENTRY, e.version)
    await act(() => qc.invalidateQueries())
    await vi.waitFor(() => expect(block(`entry:${ENTRY}`)).toBeNull())
    await expect.element(popover()).not.toBeInTheDocument()
    await expect.element(page.getByTestId('remember-dialog')).toBeVisible()
    expect(page.getByTestId('remember-target').element().textContent).toContain('Acme API')
    await userEvent.click(page.getByRole('button', { name: 'Cancel' }))
    await expect.element(page.getByTestId('remember-dialog')).not.toBeInTheDocument()
    await vi.waitFor(() => expect((document.activeElement as HTMLElement).dataset.laneId).toBe('timesheet'))
  })

  it('keeps the same activity popover and project choice through a refetch and page scrolling', async () => {
    const viewport = { width: window.innerWidth, height: window.innerHeight }
    onTestFinished(async () => {
      await page.viewport(viewport.width, viewport.height)
      window.scrollTo(0, 0)
    })
    await page.viewport(1400, 550)
    host.style.minHeight = '1000px'
    await loaded()
    window.scrollTo(0, 0)
    const activity = page.getByTestId('timeline').element().querySelector<HTMLElement>('[data-kind="span"]')!
    await openBlock(activity.dataset.blockId!)
    const dialog = popover().element()
    await userEvent.click(popover().getByTestId('project-picker'))
    await userEvent.click(page.getByRole('option', { name: 'Acme Web', exact: true }))

    const entry = day().entries.find((e) => e.id === ENTRY)!
    expect(db.patchEntry(ENTRY, { expected_version: entry.version, description: 'Updated elsewhere' }).status).toBe(200)
    await act(() => qc.invalidateQueries())
    act(() => {
      window.scrollTo(0, 60)
      window.dispatchEvent(new Event('scroll'))
    })
    expect(window.scrollY).toBeGreaterThan(0)
    await expect.element(popover()).toBeVisible()
    expect(popover().element()).toBe(dialog)
    await userEvent.click(popover().getByRole('button', { name: 'Remember this' }))
    await expect.element(page.getByTestId('remember-target')).toHaveTextContent('Acme Web')
  })

  it('creates a broad directory rule disabled and says why; a leaf folder stays enabled', async () => {
    const bodies: { enabled: boolean; match: { kind: string; value: string } }[] = []
    worker.use(
      http.post('/api/rules', async ({ request }) => {
        bodies.push((await request.json()) as never)
        return HttpResponse.json({ id: 'r-new', ...(bodies.at(-1) as object) }, { status: 201 })
      }),
    )
    await openDialog()
    await userEvent.selectOptions(page.getByLabelText('When the evidence is'), 'dir')
    const value = page.getByLabelText('Matching')
    await userEvent.clear(value)
    await userEvent.type(value, '/src')
    // /src holds the known repo /src/acme-api.
    const broad = () => page.getByTestId('remember-broad').element().textContent
    await vi.waitFor(() => expect(broad()).toContain('it would also match these repos: acme-api (/src/acme-api)'))
    expect(broad()).toContain('So it is created disabled')
    await userEvent.clear(value)
    await userEvent.type(value, '/src/notes')
    await expect.element(page.getByTestId('remember-broad')).not.toBeInTheDocument()
    await userEvent.clear(value)
    await userEvent.type(value, '/Users/me')
    await vi.waitFor(() => expect(broad()).toContain('(it covers the home directory)'))
    // The note describes the submit button, and the description does not promise live booking.
    const submit = page.getByRole('button', { name: 'Create rule' }).element()
    expect(submit.getAttribute('aria-describedby')).toBe(page.getByTestId('remember-broad').element().id)
    const dialogText = page.getByTestId('remember-dialog').element().textContent
    expect(dialogText).toContain('Creates a disabled rule that would book matching evidence to Acme API')
    expect(dialogText).not.toContain('from now on')
    await userEvent.click(page.getByRole('button', { name: 'Create rule' }))
    await expect.element(page.getByTestId('remember-dialog')).not.toBeInTheDocument()
    expect(bodies.at(-1)).toMatchObject({ enabled: false, match: { kind: 'dir', value: '/Users/me' } })
    await expect.element(page.getByText(/Rule created disabled/)).toBeVisible()
    const live = () => Array.from(document.querySelectorAll('[aria-live]'), (n) => n.textContent ?? '').join(' | ')
    await vi.waitFor(() => expect(live()).toContain('Rule created, disabled.'))
  })

  it('on a span of Claude activity: its time and commits, no turns, and the rule uses its turn’s repo', async () => {
    await loaded()
    // The span the fixture's commit was made in.
    const span = Array.from(page.getByTestId('timeline').element().querySelectorAll<HTMLElement>('[data-kind="span"]')).find((el) =>
      /1 commit/.test(el.getAttribute('aria-label') ?? ''),
    )!
    await openBlock(span.dataset.blockId!)
    await expect.element(popover().getByRole('heading', { level: 2 })).toHaveAccessibleName(/^Activity, acme-api, /)
    // How long it was active, and the commit made during it; no turn count, no turns list.
    await expect.element(popover().getByText(/^9:38–9:55\sam · 17 min active$/)).toBeVisible()
    const commits = popover().getByRole('region', { name: 'Commits' })
    await expect.element(commits.getByText('25c21fd', { exact: true })).toBeVisible()
    await expect.element(commits.getByText('ABC-123: use a fake clock in TestCheckout', { exact: true })).toBeVisible()
    expect(popover().element().textContent).not.toMatch(/turn/i)
    await userEvent.click(popover().getByRole('button', { name: 'Remember this' }))
    await expect.element(page.getByTestId('remember-dialog')).toBeVisible()
    expect(page.getByLabelText('When the evidence is').element()).toHaveProperty('value', 'repo')
    await vi.waitFor(() => expect(page.getByLabelText('Matching').element().tagName).toBe('SELECT'))
    await expect.element(page.getByLabelText('Matching')).toHaveValue(REPO)
  })

  it('Cancel creates nothing and gives focus back to Remember this, its popover still open', async () => {
    let posted = false
    worker.use(
      http.post('/api/rules', () => {
        posted = true
        return HttpResponse.json({}, { status: 201 })
      }),
    )
    await openDialog()
    await userEvent.click(page.getByRole('button', { name: 'Cancel' }))
    await expect.element(page.getByTestId('remember-dialog')).not.toBeInTheDocument()
    expect(posted).toBe(false)
    await expect.element(popover()).toBeVisible()
    await vi.waitFor(() => expect(document.activeElement).toBe(popover().getByRole('button', { name: 'Remember this' }).element()))
  })
})

describe('block popovers', () => {
  const live = () => Array.from(document.querySelectorAll('[aria-live]'), (n) => n.textContent ?? '').join(' | ')

  it('an entry’s popover edits it: the times (the non-drag alternative), billable, and Escape returns to the block', async () => {
    await openBlock(`entry:${ENTRY}`)
    await expect.element(popover()).toHaveAccessibleName(/^Time entry, Acme API · Development, 1:00–2:00\spm, 1 h$/)
    const end = popover().getByLabelText('End', { exact: true })
    await expect.element(popover().getByLabelText('Start', { exact: true })).toHaveValue('1:00 pm')
    await userEvent.clear(end)
    await userEvent.type(end, '2:30 pm{Enter}')
    await vi.waitFor(() => expect(day().entries[0].end).toBe('2026-11-02T20:30:00Z'))
    await userEvent.click(popover().getByText('Billable', { exact: true }))
    await vi.waitFor(() => expect(day().entries[0].billable).toBe(false))
    await userEvent.keyboard('{Escape}')
    await expect.element(popover()).not.toBeInTheDocument()
    expect(document.activeElement).toBe(block(`entry:${ENTRY}`))
  })

  it('a new entry’s popover opens with the project picker focused, and choosing one sets it', async () => {
    await loaded()
    const lane = page.getByTestId('timeline').element().querySelector('[role=group][data-lane-id="timesheet"]')!
    // N on the Timesheet lane: a new entry after the fixture's one.
    act(() => block(`entry:${ENTRY}`)!.focus())
    await userEvent.keyboard('n')
    await expect.element(popover()).toBeVisible()
    const picker = popover().getByTestId('project-picker')
    await vi.waitFor(() => expect(document.activeElement).toBe(picker.element()))
    await vi.waitFor(() => expect(live()).toContain('Entry created. Choose its project.'))
    const made = day().entries.find((e) => e.start === '2026-11-02T20:00:00Z')!
    expect(made.project_id).toBeUndefined()
    await userEvent.keyboard('{Enter}')
    await userEvent.click(page.getByRole('option', { name: 'Internal meetings', exact: true }))
    await vi.waitFor(() => expect(day().entries.find((e) => e.id === made.id)?.project_id).toBe('prj-internal'))
    // The popover stays, focus in it, until dismissed.
    await expect.element(popover()).toBeVisible()
    expect(lane.contains(document.activeElement)).toBe(false)
  })

  it('keeps focus on the duplicated entry’s heading when the server confirms its id', async () => {
    let confirm!: () => void
    const pending = new Promise<void>((resolve) => (confirm = resolve))
    const mockDb = db
    onTestFinished(() => confirm())
    worker.use(http.post<never, Parameters<MockDb['createEntry']>[0]>('/api/entries', async ({ request }) => {
      const body = await request.json()
      await pending
      const reply = mockDb.createEntry(body)
      return HttpResponse.json(reply.body as never, { status: reply.status })
    }))

    await openBlock(`entry:${ENTRY}`)
    await userEvent.click(popover().getByRole('button', { name: 'Duplicate' }))
    await userEvent.keyboard('{Escape}')
    await expect.element(popover()).not.toBeInTheDocument()
    const temporary = () => page.getByTestId('timeline').element().querySelector<HTMLElement>('[data-block-id^="entry:tmp-"]')
    await vi.waitFor(() => expect(temporary()).not.toBeNull())
    await openBlock(temporary()!.dataset.blockId!)
    const heading = popover().getByRole('heading', { level: 2 })
    const picker = popover().getByTestId('project-picker')
    await expect.element(heading).toHaveFocus()
    await expect.element(picker).toBeDisabled()
    const focusedHeading = heading.element()

    confirm()
    await expect.element(picker).toBeEnabled()
    expect(temporary()).toBeNull()
    const duplicate = day().entries.find((e) => e.id !== ENTRY)!
    expect(block(`entry:${duplicate.id}`)?.getAttribute('aria-expanded')).toBe('true')
    expect(heading.element()).toBe(focusedHeading)
    expect(document.activeElement).toBe(focusedHeading)
  })

  it('a suggestion’s popover accepts it; focus moves to its neighbour, not <body>', async () => {
    await openBlock('proposal:p-4')
    await userEvent.click(popover().getByRole('button', { name: 'Accept', exact: true }))
    await expect.element(popover()).not.toBeInTheDocument()
    await vi.waitFor(() => expect(day().proposals.map((p) => p.id)).not.toContain('p-4'))
    await vi.waitFor(() => expect((document.activeElement as HTMLElement).dataset.laneId).toBe('suggested'))
  })

  it('shows evidence from activity that review mode filters out of the timeline', async () => {
    await loaded()
    const activity = page.getByTestId('timeline').element().querySelector<HTMLElement>('[data-kind="span"][aria-label*="9:03–9:23 am"]')!
    const activityId = activity.dataset.blockId!
    const start = '2026-11-02T15:00:00Z'
    expect(db.createEntry({ start, end: '2026-11-02T15:30:00Z' }).status).toBe(201)
    const newEntry = day().entries.find((e) => e.start === start)!
    await act(() => qc.invalidateQueries())
    await userEvent.click(page.getByTestId('review-toggle'))
    expect(block(activityId)).toBeNull()
    await openBlock(`entry:${newEntry.id}`)
    await expect.element(popover().getByRole('list', { name: 'Evidence' })).toMatchTextContent(/feature\/ABC-123/)
  })

  it('on an approved day every popover is read-only and says why', async () => {
    await loaded()
    await userEvent.click(page.getByRole('button', { name: 'Approve day' }))
    await expect.element(page.getByTestId('day-status')).toHaveTextContent('Approved')
    await openBlock(`entry:${ENTRY}`)
    await expect.element(popover().getByTestId('read-only-note')).toHaveTextContent('Approved. Reopen the day to edit.')
    await expect.element(popover().getByLabelText('Start', { exact: true })).toBeDisabled()
    await expect.element(popover().getByRole('button', { name: 'Delete' })).toBeDisabled()
  })

  it('a press on the header closes it and still does what it does', async () => {
    await openBlock(`entry:${ENTRY}`)
    await userEvent.click(page.getByRole('button', { name: 'Export' }))
    await expect.element(popover()).not.toBeInTheDocument()
    await expect.element(page.getByText('Exported to exports/mock.csv')).toBeVisible()
  })
})

describe('layout: the day summary under a full-width timeline', () => {
  const area = () => page.getByTestId('timeline-area').element()
  const panel = () => page.getByTestId('day-summary-panel').element()
  const tracks = () => getComputedStyle(panel().querySelector('[data-testid="panel-columns"]')!).gridTemplateColumns.split(' ').length
  /** What the panel shows and where: it must not change with the selection or a popover. */
  const panelState = () => {
    const r = panel().getBoundingClientRect()
    return `${r.top}/${r.height}/${r.width} ${panel().textContent}`
  }

  it('puts the panel below the timeline, which spans the full width', async () => {
    await loaded()
    const a = area().getBoundingClientRect()
    const p = panel().getBoundingClientRect()
    const h = host.getBoundingClientRect()
    expect(p.top).toBeGreaterThanOrEqual(a.bottom - 0.5)
    expect(a.left).toBeCloseTo(h.left, 0)
    expect(a.width).toBeCloseTo(h.width, 0)
    expect(p.width).toBeCloseTo(h.width, 0)
    // The timeline fills the area inside its padding.
    expect(page.getByTestId('timeline').element().getBoundingClientRect().width).toBeGreaterThanOrEqual(a.width - 32 - 0.5)
    // The day summary beside the conflict cards.
    await expect.element(page.getByRole('complementary', { name: 'Day summary' })).toBeVisible()
    expect(tracks()).toBe(2)
    const summary = page.getByText('Day summary').element().getBoundingClientRect()
    const conflicts = drawer().element().getBoundingClientRect()
    expect(conflicts.left).toBeGreaterThan(summary.right)
    expect(Math.abs(conflicts.top - summary.top)).toBeLessThan(40)
  })

  it('is one column at a narrow width', async () => {
    host.style.width = '600px'
    await loaded()
    expect(tracks()).toBe(1)
    expect(drawer().element().getBoundingClientRect().top).toBeGreaterThan(page.getByTestId('day-summary-table').element().getBoundingClientRect().bottom)
  })

  it('uses the summary swatches for clients across calendar, code, suggestions and timesheet entries', async () => {
    await loaded()
    const legend = page.getByRole('list', { name: 'Client colors' }).element()
    const swatches = new Map(Array.from(legend.querySelectorAll('li'), (item) =>
      [item.textContent, getComputedStyle(item.querySelector('span')!).backgroundColor],
    ))
    expect([...swatches.keys()]).toEqual(['Acme Corp', 'Internal', 'No client'])
    expect(new Set(swatches.values()).size).toBe(3)
    expect(getComputedStyle(block(`entry:${ENTRY}`)!).backgroundColor).toBe(swatches.get('Acme Corp'))
    expect(getComputedStyle(block('proposal:p-1')!).backgroundColor).toBe(swatches.get('Acme Corp'))
    expect(getComputedStyle(area().querySelector('[data-kind="span"]')!).backgroundColor).toBe(swatches.get('Acme Corp'))
    expect(getComputedStyle(block('proposal:p-2')!).backgroundColor).toBe(swatches.get('Internal'))
    expect(getComputedStyle(area().querySelector('[data-kind="meeting"]')!).backgroundColor).toBe(swatches.get('Internal'))
    expect(getComputedStyle(block('proposal:p-5')!).backgroundColor).toBe(swatches.get('No client'))
  })

  it('keeps standalone projects distinct when the catalog has no clients', async () => {
    await loaded()
    db.clients = []
    db.projects = db.projects.map((p) => ({ ...p, client_id: undefined }))
    await act(() => qc.invalidateQueries())
    const entry = block(`entry:${ENTRY}`)!
    await vi.waitFor(() => expect(entry.textContent).toBe('Acme API'))
    const colour = (el: Element) => getComputedStyle(el).backgroundColor
    const legend = page.getByRole('list', { name: 'Client colors' }).element()
    const swatches = new Map(Array.from(legend.querySelectorAll('li'), (li) => [li.textContent, colour(li.querySelector('span')!)]))
    expect(colour(entry)).toBe(swatches.get('Acme API'))
    expect(colour(block('proposal:p-1')!)).toBe(colour(entry))
    expect(colour(block('proposal:p-2')!)).toBe(swatches.get('Internal meetings'))
    expect(new Set([colour(entry), colour(block('proposal:p-2')!), colour(block('proposal:p-5')!)]).size).toBe(3)
  })

  it('totals the time by project in a footer row', async () => {
    await loaded()
    const table = page.getByTestId('day-summary-table').element() as HTMLTableElement
    const foot = table.tFoot!.rows[0]
    expect(Array.from(foot.cells, (c) => c.textContent)).toEqual(['Total', '1 h', expect.any(String)])
    expect(foot.cells[0].tagName).toBe('TH')
  })

  it('sets the panel off from the timeline with a 2px rule', async () => {
    await loaded()
    const s = getComputedStyle(panel())
    expect(parseFloat(s.borderTopWidth)).toBeGreaterThanOrEqual(2)
    expect(s.borderTopStyle).toBe('solid')
    // Stronger than the hairline borders elsewhere (the header's bottom rule).
    expect(s.borderTopColor).not.toBe(getComputedStyle(page.getByTestId('day-title').element().closest('.border-b')!).borderBottomColor)
  })

  it.each([1400, 390])(
    'keeps the timeline in place through a popover, a save, approve, reopen, review mode and an export at %ipx; the panel never changes with a popover',
    async (width) => {
      const viewport = { width: window.innerWidth, height: window.innerHeight }
      onTestFinished(() => page.viewport(viewport.width, viewport.height))
      await page.viewport(width, 900)
      host.style.width = `${width}px`
      await loaded()
      // The panel's legend follows the catalog, which can load after the day.
      await vi.waitFor(() => expect(page.getByRole('list', { name: 'Client colors' }).element().textContent).toContain('Acme Corp'))
      // The query cache can settle before React commits the task names.
      await vi.waitFor(() => expect(conflictItem('c-1')?.textContent).toContain('Acme API · Development'))
      const top = () => area().getBoundingClientRect().top
      const want = top()
      const positions: [string, number, number][] = []
      const at = (name: string) => positions.push([name, top(), window.scrollY])
      const before = panelState()
      at('initial')
      // A popover opens, a save from it, and it closes.
      await openBlock(`entry:${ENTRY}`)
      at('popover open')
      expect(panelState()).toBe(before)
      db.latencyMs = 400
      await userEvent.click(popover().getByText('Billable', { exact: true }))
      at('saving')
      const updating = drawer().getByText('Updating…', { exact: true })
      await expect.element(updating).toBeVisible()
      expect(updating.element().closest('[aria-hidden="true"]')).not.toBeNull()
      expect(updating.element().closest('[role="status"], [aria-live]')).toBeNull()
      expect(panelState()).toBe(before)
      await vi.waitFor(() => expect(day().entries[0].version).toBeGreaterThan(1))
      db.latencyMs = 0
      at('saved')
      await userEvent.keyboard('{Escape}')
      await expect.element(popover()).not.toBeInTheDocument()
      at('popover closed')
      expect(panelState()).toBe(before)
      const approve = page.getByRole('button', { name: 'Approve day' })
      const reopen = page.getByRole('button', { name: 'Reopen day' })
      const review = page.getByTestId('review-toggle')
      const exportDay = page.getByRole('button', { name: 'Export' })
      // The mock updates its entry before replying. Wait for the client to finish saving so
      // Playwright does not scroll the page while retrying a click on the pending button.
      await expect.element(approve).not.toHaveAttribute('aria-disabled', 'true')
      await userEvent.click(approve)
      await expect.element(page.getByTestId('day-status')).toHaveTextContent('Approved')
      expect(document.activeElement).toBe(reopen.element())
      at('approved')
      await userEvent.click(review)
      await expect.element(page.getByTestId('review-summary')).toHaveTextContent('This day is approved')
      expect(document.activeElement).toBe(review.element())
      at('review mode, approved')
      await expect.element(reopen).not.toHaveAttribute('aria-disabled', 'true')
      await userEvent.click(reopen)
      await expect.element(page.getByTestId('day-status')).toHaveTextContent('Open')
      await vi.waitFor(() => expect(page.getByTestId('review-summary').element().textContent).toMatch(/ left$/))
      expect(document.activeElement).toBe(approve.element())
      at('review mode, reopened')
      await userEvent.click(review)
      await expect.element(page.getByTestId('review-summary')).not.toBeInTheDocument()
      expect(document.activeElement).toBe(review.element())
      at('review mode off')
      await expect.element(exportDay).not.toHaveAttribute('aria-disabled', 'true')
      await userEvent.click(exportDay)
      await expect.element(page.getByText('Exported to exports/mock.csv')).toBeVisible()
      expect(document.activeElement).toBe(exportDay.element())
      at('exported')
      expect(positions.filter(([, y, scrollY]) => y !== want || scrollY !== 0)).toEqual([])
    },
  )

  it("review mode's summary sits outside the timeline area, so it does not scroll sideways with it", async () => {
    await loaded()
    await userEvent.click(page.getByTestId('review-toggle'))
    const bar = page.getByTestId('review-summary').element()
    expect(bar.closest('[data-testid="timeline-area"]')).toBeNull()
    expect(bar.getBoundingClientRect().bottom).toBeLessThanOrEqual(area().getBoundingClientRect().top + 0.5)
  })

  it('a click on a block opens its details in a popover on the timeline; the panel below stays the day summary, and the page does not scroll', async () => {
    const viewport = { width: window.innerWidth, height: window.innerHeight }
    onTestFinished(() => page.viewport(viewport.width, viewport.height))
    await page.viewport(1400, 900)
    await loaded()
    window.scrollTo(0, 0)
    const y = window.scrollY
    const before = panelState()
    await userEvent.click(page.getByRole('button', { name: /^Acme API · Development, 1:00–2:00\spm/ }))
    await expect.element(popover()).toBeVisible()
    await expect.element(popover().getByRole('list', { name: 'Evidence' })).toBeInTheDocument()
    expect(popover().element().closest('[data-testid="day-summary-panel"]')).toBeNull()
    expect(panelState()).toBe(before)
    expect(window.scrollY).toBe(y)
    // Several selected: still the day summary.
    await userEvent.keyboard('{Escape}')
    act(() => block('proposal:p-4')!.focus())
    await userEvent.keyboard('{Shift>} {/Shift}{Enter}')
    await expect.element(popover()).toHaveAccessibleName('2 selected')
    expect(panelState()).toBe(before)
  })
})
