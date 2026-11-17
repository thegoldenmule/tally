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
    await expect.element(page.getByTestId('approved-banner')).toBeVisible()
    await expect.element(page.getByRole('button', { name: 'Give 9:30–10:00 am to Team standup' })).toBeDisabled()
    await expect.element(page.getByRole('button', { name: 'Split 9:30–10:00 am evenly' })).toBeDisabled()
    await expect.element(page.getByRole('button', { name: 'Ignore the conflict at 9:30–10:00 am' })).toBeEnabled()
  })
})

describe('review mode', () => {
  it('the toggle filters the timeline to unresolved items and offers Approve day', async () => {
    await loaded()
    expect(block(`entry:${ENTRY}`)).not.toBeNull()
    expect(block('proposal:p-4')).not.toBeNull()
    await userEvent.click(page.getByTestId('review-toggle'))
    expect(reviewChanges).toEqual([true])
    await expect.element(page.getByTestId('review-bar')).toBeVisible()
    // The entry has a project and no conflict; p-4 is high confidence: both hidden.
    expect(block(`entry:${ENTRY}`)).toBeNull()
    expect(block('proposal:p-4')).toBeNull()
    expect(block('proposal:p-2')).not.toBeNull() // low confidence, in a conflict
    expect(block('proposal:p-5')).not.toBeNull()
    const gaps = day().gaps.length
    expect(page.getByTestId('review-summary').element().textContent).toContain(`${gaps} gaps, 2 conflicts and 2 low-confidence suggestions left`)
    await userEvent.click(page.getByTestId('review-bar').getByRole('button', { name: 'Approve anyway' }))
    await vi.waitFor(() => expect(day().status).toBe('approved'))
    await expect.element(page.getByTestId('day-status')).toHaveTextContent('Approved')
    await userEvent.click(page.getByTestId('review-bar').getByRole('button', { name: 'Exit review' }))
    expect(reviewChanges).toEqual([true, false])
  })
})

describe('header actions', () => {
  it('approves with the reviewed entries_hash, reopens, and exports', async () => {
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
    await userEvent.click(page.getByTestId('approved-banner').getByRole('button', { name: 'Reopen day' }))
    await expect.element(page.getByTestId('day-status')).toHaveTextContent('Open')
    await userEvent.click(page.getByRole('button', { name: 'Export' }))
    await expect.element(page.getByTestId('export-path')).toHaveTextContent('Exported to exports/mock.csv')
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
    await expect.element(page.getByTestId('export-path')).toHaveTextContent('Already exported: /data/exports/day.csv')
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
    await userEvent.click(page.getByRole('button', { name: /^Dismiss suggestion: / }).first())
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
    await expect.element(page.getByTestId('review-bar')).toBeVisible()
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
    await expect.element(page.getByTestId('approved-banner')).toBeVisible()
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
