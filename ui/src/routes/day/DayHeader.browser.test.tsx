// Vitest browser mode: the day header keeps one height whatever the day's state, at every width,
// so a save, an approve, a review count or an export never moves the timeline below it.
import { Outlet, RouterProvider, createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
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

describe('DayHeader layout', () => {
  const states: [string, Partial<DayHeaderProps>][] = [
    ['saving', { pending: true, settling: true }],
    ['approved', { day: { ...base, status: 'approved' } }],
    ['ready for review', { readyForReview: true }],
    ['review count', { review: true, unresolved: { ...none, count: 12 } }],
    ['three-digit review count', { unresolved: { ...none, count: 120 } }],
    ['busy', { actions: { ...actions, busy: true } }],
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

  for (const width of [1400, 1000, 760, 390]) {
    it(`keeps one height at ${width}px whatever the state`, async () => {
      host.style.width = `${width}px`
      await expect.poll(() => header()?.offsetHeight ?? 0).toBeGreaterThan(0)
      const want = header().offsetHeight
      for (const [name, over] of states) {
        show(over)
        await new Promise(requestAnimationFrame)
        expect([name, header().offsetHeight]).toEqual([name, want])
        show({})
        await new Promise(requestAnimationFrame)
      }
    })
  }
})
