// Vitest browser mode: the day header keeps one height whatever the day's state, at every width,
// so a save, an approve, a review count or an export never moves the timeline below it.
import { Outlet, RouterProvider, createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { page } from 'vitest/browser'
import '@/index.css'
import type { DayModel } from '@/api/types'
import { scenarios } from '@/mocks/fixtures'
import type { DayCommands } from '@/timeline/commands'
import type { Unresolved } from '@/timeline/review'
import { DayHeader, type DayHeaderProps } from './DayHeader'
import type { DayActions } from './dayActions'
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const sample = scenarios['sample:meeting-overlap']
const base: DayModel = sample.day
const none: Unresolved = { gaps: [], conflicts: [], needsProject: [], lowConfidence: [], count: 0 }
const actions: DayActions = { approve: async () => true, reopen: async () => true, exportDay: async () => undefined, busy: false, exported: null }
const commands = { canUndo: false, canRedo: false, undo: async () => {}, redo: async () => {}, accept: async () => {} } as unknown as DayCommands

const props = (over: Partial<DayHeaderProps> = {}): DayHeaderProps => ({
  day: base,
  hiddenProposals: new Set(),
  catalog: { projects: sample.catalog.projects, tasks: sample.catalog.tasks },
  zoom: 'work',
  onZoom: () => {},
  grid: 15,
  onGrid: () => {},
  commands,
  onHelp: () => {},
  pending: false,
  settling: false,
  actions,
  readyForReview: false,
  review: false,
  onReview: () => {},
  unresolved: none,
  ...over,
})

// Wide enough for every width the sweep sets, so hit-testing reaches the whole header.
beforeAll(() => page.viewport(1500, 900))

let root: Root
let host: HTMLDivElement
let setProps: (p: DayHeaderProps) => void = () => {}

function Harness() {
  const [p, set] = useState(props)
  setProps = set
  return <DayHeader {...p} />
}

beforeEach(async () => {
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  const rootRoute = createRootRoute({ component: Outlet })
  const dayRoute = createRoute({ getParentRoute: () => rootRoute, path: '/day/$date', component: Harness })
  const router = createRouter({ routeTree: rootRoute.addChildren([dayRoute]), history: createMemoryHistory({ initialEntries: [`/day/${base.date}`] }) })
  await act(async () => {
    root.render(<RouterProvider router={router} />)
    await router.load()
  })
})
afterEach(() => {
  act(() => root.unmount())
  host.remove()
})

const header = () => host.firstElementChild as HTMLElement
const show = (over: Partial<DayHeaderProps>) => act(() => setProps(props(over)))

/**
 * What the status line's fixed height and clipping could hide: a button cut off or covered by
 * its neighbour, or text squeezed to nothing.
 */
function statusLineProblems(): string[] {
  const out: string[] = []
  const line = host.querySelector<HTMLElement>('[data-testid="status-line"]')!
  const box = line.getBoundingClientRect()
  for (const b of Array.from(line.querySelectorAll<HTMLElement>('button'))) {
    const r = b.getBoundingClientRect()
    const name = b.textContent
    if (r.left < box.left - 0.5 || r.right > box.right + 0.5) out.push(`${name} is cut off`)
    const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)
    if (!hit || !b.contains(hit)) out.push(`${name} is covered`)
  }
  const minWidth = (testid: string, min: number) => {
    const el = line.querySelector<HTMLElement>(`[data-testid="${testid}"]`)
    if (el && el.offsetParent !== null && el.getBoundingClientRect().width < min) out.push(`${testid} is ${el.getBoundingClientRect().width}px wide`)
  }
  minWidth('review-summary', 40)
  minWidth('day-total', 60)
  minWidth('export-path', 60)
  return out
}

describe('DayHeader layout', () => {
  const count = (n: number): Unresolved => ({ ...none, count: n })
  const approvedDay: DayModel = { ...base, status: 'approved' }
  const states: [string, Partial<DayHeaderProps>][] = [
    ['saving', { pending: true, settling: true }],
    ['approved', { day: approvedDay }],
    ['ready for review', { readyForReview: true }],
    ['ready and approved', { readyForReview: true, day: approvedDay }],
    ...[1, 9, 10, 99, 100, 120].map((n): [string, Partial<DayHeaderProps>] => [`review count ${n}`, { unresolved: count(n) }]),
    ['review mode', { review: true, unresolved: count(3) }],
    ['review mode, long summary', { review: true, unresolved: { ...count(40), gaps: Array(12).fill({}), conflicts: Array(9).fill({}), needsProject: Array(7).fill({}), lowConfidence: Array(12).fill({}) } as never }],
    ['review mode, nothing left', { review: true, unresolved: count(0) }],
    ['review mode, approved', { review: true, day: approvedDay }],
    ['busy', { actions: { ...actions, busy: true } }],
    [
      'review mode after an export',
      { review: true, unresolved: count(3), actions: { ...actions, exported: { artifact: `/Users/someone/exports/${'y'.repeat(60)}.csv`, reused: true } as never } },
    ],
    [
      'exported to a long path',
      { actions: { ...actions, exported: { artifact: `/Users/someone/Library/Application Support/tally/exports/${'x'.repeat(80)}.csv`, reused: false } as never } },
    ],
    [
      'many per-project totals',
      {
        day: {
          ...base,
          totals: {
            ...base.totals,
            proposed_seconds: 36000,
            gap_seconds: 7200,
            by_project: Array.from({ length: 12 }, (_, i) => ({ ...base.totals.by_project[0], project_id: `p${i}`, entry_seconds: 3600 * (i + 1) })),
          },
        },
      },
    ],
  ]

  // Every width a phone, a narrow window or a wide one can have, so a re-wrap at any one is caught.
  const widths = Array.from({ length: Math.floor((1440 - 360) / 8) + 1 }, (_, i) => 360 + i * 8)

  it('keeps one height at every width whatever the state, and never overflows sideways', { timeout: 60_000 }, () => {
    const failures: string[] = []
    for (const width of widths) {
      host.style.width = `${width}px`
      show({})
      // Reading offsetHeight lays the page out synchronously: no frame to wait for.
      const want = header().offsetHeight
      if (header().scrollWidth > header().clientWidth) failures.push(`${width}px: overflows sideways`)
      for (const [name, over] of states) {
        show(over)
        if (header().offsetHeight !== want) failures.push(`${width}px ${name}: ${header().offsetHeight} != ${want}`)
        if (header().scrollWidth > header().clientWidth) failures.push(`${width}px ${name}: overflows sideways`)
        failures.push(...statusLineProblems().map((x) => `${width}px ${name}: ${x}`))
      }
    }
    expect(failures).toEqual([])
  })
})
