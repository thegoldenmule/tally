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
import { Toaster } from '@/app/Toaster'
import { MockDb } from '@/mocks/db'
import { makeHandlers } from '@/mocks/handlers'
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
}

async function openGap(start: string) {
  await loaded()
  const el = block(`gap:${start}`)!
  act(() => el.focus())
  await userEvent.keyboard('{Enter}')
  await expect.element(page.getByTestId('gap-popover')).toBeVisible()
}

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

  it('lists each conflict with a red outline, hatch, icon and a text label', async () => {
    await expect.element(drawer()).toBeVisible()
    const item = conflictItem('c-1')!
    expect(item.textContent).toContain('Conflict: Claude during a meeting, 9:30–10:00 am')
    expect(item.className).toContain('border-conflict')
    expect(item.querySelector('.tl-conflict-hatch')).not.toBeNull()
    expect(item.querySelector('svg')).not.toBeNull()
    // The unmapped meeting has nothing to choose between: only Ignore.
    const other = conflictItem('c-2')!
    expect(Array.from(other.querySelectorAll('button'), (b) => b.textContent)).toEqual(['Ignore'])
  })

  for (const [name, party] of [
    ['Team standup', 0],
    ['acme-api', 1],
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

  it('waits while a resolve runs: every action is disabled until it settles', async () => {
    await expect.element(drawer()).toBeVisible()
    db.latencyMs = 400
    await userEvent.click(page.getByRole('button', { name: 'Give 9:30–10:00 am to Team standup' }))
    await expect.element(page.getByRole('button', { name: 'Ignore the conflict at 3:00–3:30 pm' })).toBeDisabled()
    await vi.waitFor(() => expect(conflictItem('c-1')).toBeNull(), { timeout: 3000 })
    await expect.element(page.getByRole('button', { name: 'Ignore the conflict at 3:00–3:30 pm' })).toBeEnabled()
  })

  it('a conflict another window already resolved says so and shows the latest day', async () => {
    await expect.element(drawer()).toBeVisible()
    db.ignoreConflict(D, 'c-1') // elsewhere, after this view loaded
    await userEvent.click(page.getByRole('button', { name: 'Split 9:30–10:00 am evenly' }))
    await expect.element(page.getByText('That conflict was already resolved. Showing the latest version.')).toBeVisible()
    await vi.waitFor(() => expect(conflictItem('c-1')).toBeNull())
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

  it('on an approved day only Ignore is enabled', async () => {
    await loaded()
    await userEvent.click(page.getByRole('button', { name: 'Approve day' }))
    await expect.element(page.getByTestId('day-status')).toHaveTextContent('Approved')
    await expect.element(page.getByRole('button', { name: 'Give 9:30–10:00 am to Team standup' })).toBeDisabled()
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

  /** A gate a mock handler waits on until the test opens it. */
  function gate(held: boolean) {
    let open = () => {}
    const wait = held ? new Promise<void>((r) => (open = r)) : Promise.resolve()
    // A failing test must not leave a request hanging into the next one.
    onTestFinished(() => open())
    return { wait, open: () => open() }
  }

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
    // The lane is empty while the accept runs: one local entry per suggestion, both buttons off.
    await expect.element(laneAcceptAll()).toBeDisabled()
    await expect.element(toolbarAcceptAll()).toBeDisabled()
    expect(localEntries()).toBe(before + n)
    release()
    await vi.waitFor(() => expect(day().entries.filter((e) => e.origin === 'proposal')).toHaveLength(n))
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
    expect(localEntries()).toBe(before + n - 1)
    dismissGate.open()
    await vi.waitFor(() => expect(day().entries.filter((e) => e.origin === 'proposal')).toHaveLength(n - 1))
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
    await vi.waitFor(() => expect(day().entries.filter((e) => e.origin === 'proposal')).toHaveLength(n))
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
    const content = header.querySelector<HTMLElement>('[data-header-content]')!.getBoundingClientRect()
    const outer = header.getBoundingClientRect()
    expect(content.top).toBeGreaterThanOrEqual(outer.top)
    expect(content.bottom).toBeLessThanOrEqual(outer.bottom)
    // The section label (sized in rem) outgrows the 20 px gap, and the gap grows with it.
    const label = page.getByTestId('output-section-label').element()
    const labelBox = label.getBoundingClientRect()
    expect(labelBox.height).toBeGreaterThan(20)
    expect(label.querySelector('span')!.getBoundingClientRect().top).toBeGreaterThanOrEqual(labelBox.top)
    expect(Math.abs(labelBox.bottom - box('suggested').t.top)).toBeLessThan(1)
  })
})

describe('Remember this', () => {
  const REPO = 'd3bcb7a418f29e5d' // the sample's acme-api lane
  beforeEach(() => {
    worker.use(http.get('/api/repos', () => HttpResponse.json([{ id: REPO, name: 'acme-api', root: '/src/acme-api', ignored: false }])))
  })

  async function openDialog() {
    await loaded()
    const el = block(`entry:${ENTRY}`)!
    act(() => el.focus())
    await userEvent.keyboard(' ') // Space selects
    await userEvent.click(page.getByRole('button', { name: 'Remember this' }))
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
    await expect.element(page.getByRole('dialog').getByRole('alert')).toHaveTextContent('An identical rule already exists.')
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

  it('stays open while a live refetch replaces or deselects the block', async () => {
    await openDialog()
    // Another window deletes the entry: the refetch drops it, and with it the selection.
    const e = day().entries.find((x) => x.id === ENTRY)!
    db.deleteEntry(ENTRY, e.version)
    await act(() => qc.invalidateQueries())
    await vi.waitFor(() => expect(block(`entry:${ENTRY}`)).toBeNull())
    await expect.element(page.getByTestId('remember-dialog')).toBeVisible()
    expect(page.getByTestId('remember-target').element().textContent).toContain('Acme API')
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

  it('on a span of Claude activity: lists its turns, and the rule uses its turn’s repo', async () => {
    await loaded()
    // The span the fixture's commit was made in.
    const span = Array.from(page.getByTestId('timeline').element().querySelectorAll<HTMLElement>('[data-kind="span"]')).find((el) =>
      /1 commit/.test(el.getAttribute('aria-label') ?? ''),
    )!
    act(() => span.focus())
    await userEvent.keyboard(' ')
    await expect.element(page.getByRole('heading', { name: 'Turns' })).toBeVisible()
    await expect.element(page.getByRole('list', { name: 'Evidence' })).toMatchTextContent(/^Claude turn in acme-api on feature\/ABC-123, /)
    // Each turn says how much of it falls inside the bar (a turn can run past a piece).
    await expect.element(page.getByRole('list', { name: 'Evidence' })).toMatchTextContent(/ in this bar$/)
    // It says how long it was active, and lists the commit made during it.
    await expect.element(page.getByText(/^9:38–9:55\sam · 17 min active$/)).toBeVisible()
    await expect.element(page.getByRole('region', { name: 'Commits' })).toMatchTextContent(/^Commits25c21fd ABC-123: use a fake clock in TestCheckout/)
    await userEvent.click(page.getByRole('button', { name: 'Remember this' }))
    await expect.element(page.getByTestId('remember-dialog')).toBeVisible()
    expect(page.getByLabelText('When the evidence is').element()).toHaveProperty('value', 'repo')
    await vi.waitFor(() => expect(page.getByLabelText('Matching').element().tagName).toBe('SELECT'))
    await expect.element(page.getByLabelText('Matching')).toHaveValue(REPO)
  })

  it('Cancel creates nothing', async () => {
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
  })
})

describe('layout: the panel under a full-width timeline', () => {
  const area = () => page.getByTestId('timeline-area').element()
  const panel = () => page.getByTestId('selection-panel').element()
  const tracks = () => getComputedStyle(panel().querySelector('[data-testid="panel-columns"]')!).gridTemplateColumns.split(' ').length

  async function selectEntry() {
    const el = block(`entry:${ENTRY}`)!
    act(() => el.focus({ preventScroll: true }))
    await userEvent.keyboard(' ') // Space selects
    await expect.element(page.getByRole('complementary', { name: 'Selection' }).getByText('Time entry')).toBeInTheDocument()
  }

  const below = () => panel().parentElement!.dataset.panelBelow
  const cue = () => page.getByTestId('details-cue')
  /** Waits for the page to paint twice (a reveal runs in the next animation frame). */
  const frames = () => new Promise<void>((r) => requestAnimationFrame(() => requestAnimationFrame(() => r())))
  /** The page's y offset of the bottom of the timeline area. */
  const areaBottom = () => Math.ceil(area().getBoundingClientRect().bottom + window.scrollY)

  /**
   * Sets the window's height (the frame's width is 1400 unless given), scrolled to the top. With
   * `room`, the page can scroll past the panel (in the app, a short panel ends the page).
   */
  async function sizeWindow(height: number, { width = 1400, room = true } = {}) {
    await page.viewport(width, Math.round(height))
    const spacer = document.createElement('div')
    spacer.style.height = room ? '2000px' : '0'
    document.body.append(spacer)
    onTestFinished(async () => {
      spacer.remove()
      window.scrollTo(0, 0)
      await page.viewport(414, 896)
    })
    window.scrollTo(0, 0)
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
    // Nothing selected: the day summary beside the conflict cards.
    expect(panel().textContent).toContain('Day summary')
    expect(tracks()).toBe(2)
    const summary = page.getByText('Day summary').element().getBoundingClientRect()
    const conflicts = drawer().element().getBoundingClientRect()
    expect(conflicts.left).toBeGreaterThan(summary.right)
    expect(Math.abs(conflicts.top - summary.top)).toBeLessThan(40)
  })

  it('sets the panel off from the timeline with a 2px rule', async () => {
    await loaded()
    const s = getComputedStyle(panel())
    expect(parseFloat(s.borderTopWidth)).toBeGreaterThanOrEqual(2)
    expect(s.borderTopStyle).toBe('solid')
    // Stronger than the hairline borders elsewhere (the header's bottom rule).
    expect(s.borderTopColor).not.toBe(getComputedStyle(page.getByTestId('day-title').element().closest('.border-b')!).borderBottomColor)
  })

  it.each([1400, 390])('keeps the timeline in place through a save, approve, reopen, review mode and an export at %ipx', async (width) => {
    host.style.width = `${width}px`
    await loaded()
    const top = () => area().getBoundingClientRect().top
    const want = top()
    const tops: [string, number][] = []
    const at = (name: string) => tops.push([name, top()])
    // A save: the billable switch of the selected entry.
    await selectEntry()
    await userEvent.click(page.getByText('Billable', { exact: true }))
    at('saving')
    await vi.waitFor(() => expect(day().entries[0].version).toBeGreaterThan(1))
    at('saved')
    await userEvent.click(page.getByRole('button', { name: 'Approve day' }))
    await expect.element(page.getByTestId('day-status')).toHaveTextContent('Approved')
    at('approved')
    await userEvent.click(page.getByTestId('review-toggle'))
    await expect.element(page.getByTestId('review-summary')).toHaveTextContent('This day is approved')
    at('review mode, approved')
    await userEvent.click(page.getByRole('button', { name: 'Reopen day' }))
    await expect.element(page.getByTestId('day-status')).toHaveTextContent('Open')
    await vi.waitFor(() => expect(page.getByTestId('review-summary').element().textContent).toMatch(/ left$/))
    at('review mode, reopened')
    await userEvent.click(page.getByTestId('review-toggle'))
    await expect.element(page.getByTestId('review-summary')).not.toBeInTheDocument()
    at('review mode off')
    await userEvent.click(page.getByRole('button', { name: 'Export' }))
    await expect.element(page.getByText('Exported to exports/mock.csv')).toBeVisible()
    at('exported')
    expect(tops.filter(([, y]) => y !== want)).toEqual([])
  })

  it("review mode's summary sits outside the timeline area, so it does not scroll sideways with it", async () => {
    await loaded()
    await userEvent.click(page.getByTestId('review-toggle'))
    const bar = page.getByTestId('review-summary').element()
    expect(bar.closest('[data-testid="timeline-area"]')).toBeNull()
    expect(bar.getBoundingClientRect().bottom).toBeLessThanOrEqual(area().getBoundingClientRect().top + 0.5)
  })

  it('selecting a block shows its details in the panel below, in columns, without scrolling the page', async () => {
    await loaded()
    const y = window.scrollY
    await selectEntry()
    const p = page.getByRole('complementary', { name: 'Selection' })
    await expect.element(p.getByLabelText('Start', { exact: true })).toHaveValue('1:00 pm')
    await expect.element(p.getByRole('list', { name: 'Evidence' })).toBeInTheDocument()
    expect(panel().getBoundingClientRect().top).toBeGreaterThanOrEqual(area().getBoundingClientRect().bottom - 0.5)
    expect(tracks()).toBe(3)
    expect(window.scrollY).toBe(y)
  })

  it('is one column at a narrow width', async () => {
    host.style.width = '600px'
    await loaded()
    expect(tracks()).toBe(1)
    await selectEntry()
    expect(tracks()).toBe(1)
    const cols = Array.from(panel().querySelectorAll('[data-testid="panel-column"]')).map((c) => c.getBoundingClientRect())
    expect(cols.length).toBe(3)
    for (let i = 1; i < cols.length; i++) {
      expect(cols[i].left).toBeCloseTo(cols[0].left, 0)
      expect(cols[i].top).toBeGreaterThanOrEqual(cols[i - 1].bottom)
    }
  })

  it('offers "Details below" only while something is selected and the panel is out of sight; it scrolls there and focuses the heading', async () => {
    await loaded()
    await sizeWindow(areaBottom() + 40)
    // The observer has reported the panel out of sight; with nothing selected there is no cue.
    await vi.waitFor(() => expect(below()).toBe('true'))
    await frames()
    expect(cue().query()).toBeNull()
    await selectEntry()
    await expect.element(cue()).toBeVisible()
    expect(window.scrollY).toBe(0) // selecting never scrolls
    // Bottom left, over the (sticky) lane headers: not over the visible tracks, which scroll under
    // the headers (it would take drags), and clear of the toasts at the bottom right.
    const pill = cue().element().getBoundingClientRect()
    expect(pill.right).toBeLessThanOrEqual(page.getByTestId('lane-headers').element().getBoundingClientRect().right)
    expect(pill.bottom).toBeGreaterThan(window.innerHeight - 40)
    const spy = vi.spyOn(HTMLElement.prototype, 'scrollIntoView')
    onTestFinished(() => spy.mockRestore())
    await userEvent.click(cue())
    expect(spy).toHaveBeenCalledWith({ block: 'nearest', behavior: 'smooth' })
    expect(spy.mock.contexts[0]).toBe(panel())
    await vi.waitFor(() => expect(panel().getBoundingClientRect().top).toBeLessThan(window.innerHeight - 96))
    await expect.element(cue()).not.toBeInTheDocument()
    // Screen reader and keyboard users land in the panel.
    expect(document.activeElement).toBe(page.getByRole('heading', { name: 'Time entry' }).element())
  })

  it('"Details below" scrolls without animation when the user prefers reduced motion', async () => {
    const real = window.matchMedia.bind(window)
    const mm = vi
      .spyOn(window, 'matchMedia')
      .mockImplementation((q: string) => (q.includes('prefers-reduced-motion') ? ({ matches: true, media: q } as MediaQueryList) : real(q)))
    onTestFinished(() => mm.mockRestore())
    await loaded()
    await sizeWindow(areaBottom() + 40)
    await selectEntry()
    const spy = vi.spyOn(HTMLElement.prototype, 'scrollIntoView')
    onTestFinished(() => spy.mockRestore())
    await userEvent.click(cue())
    expect(spy).toHaveBeenCalledWith({ block: 'nearest', behavior: 'auto' })
    // Not animated: already there.
    expect(panel().getBoundingClientRect().bottom).toBeLessThanOrEqual(window.innerHeight + 0.5)
  })

  it('a panel scrolled past (above the window) is not "below": no cue', async () => {
    await loaded()
    await sizeWindow(areaBottom() + 40)
    await selectEntry()
    await expect.element(cue()).toBeVisible()
    window.scrollTo(0, document.documentElement.scrollHeight)
    expect(panel().getBoundingClientRect().bottom).toBeLessThan(0)
    await vi.waitFor(() => expect(below()).toBe('false'))
    await expect.element(cue()).not.toBeInTheDocument()
  })

  it('Tab into a panel out of sight shows all of it, at the bottom, when it fits', async () => {
    await loaded()
    await selectEntry()
    const h = Math.ceil(panel().getBoundingClientRect().height)
    // Just taller than the panel, so the browser's own scroll (the picker to the middle) would
    // leave the panel's bottom cut off.
    await sizeWindow(h + 20)
    expect(area().getBoundingClientRect().bottom).toBeGreaterThan(window.innerHeight - 96)
    await vi.waitFor(() => expect(below()).toBe('true'))
    // Tab from the Timesheet lane (the last lane) lands on the project picker, the panel's first control.
    await userEvent.tab()
    expect(document.activeElement).toBe(page.getByTestId('project-picker').element())
    await vi.waitFor(() => {
      const r = panel().getBoundingClientRect()
      expect(r.top).toBeGreaterThanOrEqual(-0.5)
      expect(Math.abs(r.bottom - window.innerHeight)).toBeLessThan(1)
    })
    await expect.element(cue()).not.toBeInTheDocument()
  })

  it('a panel taller than the window scrolls to its top when focus moves in', async () => {
    host.style.width = '600px' // one column: taller than the window
    await loaded()
    await sizeWindow(areaBottom() + 80)
    await selectEntry()
    await userEvent.tab()
    const picker = page.getByTestId('project-picker').element()
    expect(document.activeElement).toBe(picker)
    // Its heading and the focused picker both show, not just the picker wherever the browser puts it.
    await vi.waitFor(() => {
      const r = panel().getBoundingClientRect()
      expect(r.height).toBeGreaterThan(window.innerHeight)
      expect(r.top).toBeGreaterThanOrEqual(-0.5)
      expect(r.top).toBeLessThanOrEqual(16.5) // its scroll margin
      expect(picker.getBoundingClientRect().bottom).toBeLessThanOrEqual(window.innerHeight)
    })
  })

  it('Tab into a panel already in sight does not scroll the page', async () => {
    await loaded()
    await sizeWindow(areaBottom() + 200) // 200 px of panel show, its bottom does not
    await selectEntry()
    await vi.waitFor(() => expect(below()).toBe('false'))
    await userEvent.tab()
    expect(document.activeElement).toBe(page.getByTestId('project-picker').element())
    await frames()
    expect(window.scrollY).toBe(0)
  })

  it('focus moving within the panel does not scroll the page, even with the panel out of sight', async () => {
    await loaded()
    await selectEntry()
    await userEvent.tab() // into the panel, which is in sight in the default window
    expect(document.activeElement).toBe(page.getByTestId('project-picker').element())
    await sizeWindow(areaBottom() + 40)
    await vi.waitFor(() => expect(below()).toBe('true'))
    const start = page.getByRole('complementary', { name: 'Selection' }).getByLabelText('Start', { exact: true }).element() as HTMLElement
    act(() => start.focus({ preventScroll: true }))
    expect(document.activeElement).toBe(start)
    await frames()
    expect(window.scrollY).toBe(0)
  })

  it('a pointer press on a control in a panel peeking into view does not scroll the page', async () => {
    await loaded()
    await sizeWindow(areaBottom() + 40) // the panel's first row peeks in
    await selectEntry()
    await vi.waitFor(() => expect(below()).toBe('true'))
    const label = page.getByRole('complementary', { name: 'Selection' }).getByText('Billable', { exact: true }).element()
    expect(label.getBoundingClientRect().bottom).toBeLessThan(window.innerHeight)
    // A press on the switch's label: the pointer goes down, then its input takes the focus. (A
    // real click is not used: the test frame may sit partly outside the runner's window.)
    const input = label.closest('label')!.querySelector('input')!
    act(() => {
      label.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, pointerType: 'mouse' }))
      input.focus()
    })
    expect(document.activeElement).toBe(input)
    await frames()
    expect(window.scrollY).toBe(0)
  })

  it('keeps its height when it gets shorter at the end of the page, until the user scrolls up', async () => {
    host.style.width = '600px'
    await loaded()
    await sizeWindow(500, { width: 600, room: false })
    await selectEntry()
    window.scrollTo(0, document.documentElement.scrollHeight)
    const y = window.scrollY
    expect(y).toBeGreaterThan(100)
    await frames()
    await userEvent.keyboard('{Escape}') // the entry block still has focus: clears the selection
    await expect.element(page.getByText('Day summary')).toBeInTheDocument()
    expect(window.scrollY).toBe(y)
    const held = () => parseFloat(panel().style.minHeight || '0')
    const natural = () => panel().firstElementChild!.getBoundingClientRect().height
    expect(held()).toBeGreaterThan(natural() + 32) // the summary is shorter: the page would have jumped
    // Scrolling up gives the height back gradually (no more blank space than the page needs below
    // the window), and the page never jumps.
    const before = held()
    window.scrollTo(0, y - 50)
    await frames()
    expect(window.scrollY).toBe(y - 50)
    expect(Math.abs(held() - (before - 50))).toBeLessThanOrEqual(1)
    window.scrollTo(0, 0)
    await vi.waitFor(() => expect(panel().style.minHeight).toBe(''))
    // The next selection, away from the end of the page, holds nothing.
    await selectEntry()
    await frames()
    expect(panel().style.minHeight).toBe('')
  })
})
