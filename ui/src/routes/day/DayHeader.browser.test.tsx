// Vitest browser mode: the day header keeps one height whatever the day's state, at every width,
// so a save, an approve, a review count or review mode's summary never moves the timeline below it.
import { Outlet, RouterProvider, createMemoryHistory, createRootRoute, createRoute, createRouter } from '@tanstack/react-router'
import { act, useState } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { page } from 'vitest/browser'
import '@/index.css'
import type { DayModel } from '@/api/types'
import { scenarios } from '@/mocks/fixtures'
import type { DayCommands } from '@/timeline/commands'
import { reviewSummary, type Unresolved } from '@/timeline/review'
import { DayHeader, type DayHeaderProps } from './DayHeader'
import type { DayActions } from './dayActions'
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const sample = scenarios['sample:meeting-overlap']
const base: DayModel = sample.day
const none: Unresolved = { gaps: [], conflicts: [], needsProject: [], lowConfidence: [], count: 0 }
const actions: DayActions = { approve: async () => true, reopen: async () => true, exportDay: async () => undefined, busy: false }
const commands = { canUndo: false, canRedo: false, undo: async () => {}, redo: async () => {}, accept: async () => {} } as unknown as DayCommands

const props = (over: Partial<DayHeaderProps> = {}): DayHeaderProps => ({
  day: base,
  hiddenProposals: new Set(),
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
const summary = () => header().querySelector<HTMLElement>('[data-testid="review-summary"]')
const show = (over: Partial<DayHeaderProps>) => act(() => setProps(props(over)))

/** The room the summary's slot always reserves: its `min-w-32` (8rem), checked against the CSS below. */
const MIN_SUMMARY_PX = 128
const slot = () => header().querySelector<HTMLElement>('[data-summary-slot]')!

type Box = Pick<DOMRect, 'left' | 'right' | 'top' | 'bottom'>
const overlaps = (a: Box, b: Box) => a.left < b.right - 0.5 && b.left < a.right - 0.5 && a.top < b.bottom - 0.5 && b.top < a.bottom - 0.5

/**
 * What a fixed footprint could hide: a control cut off by the header's edge or covered by a
 * neighbour, or review mode's summary running past the header, onto a control or onto a second
 * line. (The summary may be cut with an ellipsis, never pushed.)
 */
function headerProblems(review: boolean): string[] {
  const out: string[] = []
  const h = header()
  if (h.querySelector('[data-testid="status-line"]')) out.push('has a status line under the controls')
  const box = h.getBoundingClientRect()
  const controls = Array.from(h.querySelectorAll<HTMLElement>('button, a'))
  for (const c of controls) {
    const r = c.getBoundingClientRect()
    const name = c.getAttribute('aria-label') ?? c.textContent
    if (r.left < box.left - 0.5 || r.right > box.right + 0.5) out.push(`${name} is cut off`)
    // A disabled button lets pointer events through (pointer-events: none), so the hit is then
    // what is under it: the button's own container is fine, a neighbour on top of it is not.
    const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)
    if (!hit || !(c.contains(hit) || hit.contains(c))) out.push(`${name} is covered`)
  }
  const s = summary()
  if (!review) {
    if (s) out.push('shows a review summary out of review mode')
    return out
  }
  if (!s) return [...out, 'has no review summary']
  const r = s.getBoundingClientRect()
  if (r.left < box.left - 0.5 || r.right > box.right + 0.5) out.push('the summary runs past the header')
  // Room to say something at every width, not just a wide one.
  if (r.width < MIN_SUMMARY_PX) out.push(`the summary is ${Math.round(r.width)}px wide`)
  if (s.scrollHeight > s.clientHeight + 0.5 || r.height > 28.5) out.push('the summary wraps')
  const style = getComputedStyle(s)
  if (style.overflowX !== 'hidden' || style.textOverflow !== 'ellipsis' || style.whiteSpace !== 'nowrap') out.push('the summary is not cut with an ellipsis')
  for (const c of [...controls, h.querySelector<HTMLElement>('[data-testid="day-saving"]')!]) {
    if (overlaps(r, c.getBoundingClientRect())) out.push(`the summary overlaps ${c.getAttribute('aria-label') ?? c.textContent}`)
  }
  return out
}

describe('DayHeader layout', () => {
  const count = (n: number): Unresolved => ({ ...none, count: n })
  const many = { ...count(40), gaps: Array(12).fill({}), conflicts: Array(9).fill({}), needsProject: Array(7).fill({}), lowConfidence: Array(12).fill({}) } as never
  const approvedDay: DayModel = { ...base, status: 'approved' }
  const states: [string, Partial<DayHeaderProps>][] = [
    ['saving', { pending: true, settling: true }],
    ['approved', { day: approvedDay }],
    ['ready for review', { readyForReview: true }],
    ['ready and approved', { readyForReview: true, day: approvedDay }],
    ...[1, 9, 10, 99, 100, 120].map((n): [string, Partial<DayHeaderProps>] => [`review count ${n}`, { unresolved: count(n) }]),
    ['review mode', { review: true, unresolved: { ...count(3), gaps: Array(3).fill({}) } as never }],
    ['review mode, long summary', { review: true, unresolved: many }],
    ['review mode, nothing left', { review: true, unresolved: count(0) }],
    ['review mode, approved', { review: true, day: approvedDay }],
    ['review mode, ready and approved', { review: true, readyForReview: true, day: approvedDay, unresolved: many }],
    ['busy', { actions: { ...actions, busy: true } }],
    ['review mode while saving', { review: true, unresolved: many, pending: true, settling: true }],
    ['approved and busy', { day: approvedDay, actions: { ...actions, busy: true } }],
  ]

  it("the summary's slot reserves the same room in every state", () => {
    show({})
    expect(getComputedStyle(slot()).minWidth).toBe(`${MIN_SUMMARY_PX}px`)
    show({ review: true, unresolved: many })
    expect(slot()).toBe(summary())
    expect(getComputedStyle(slot()).minWidth).toBe(`${MIN_SUMMARY_PX}px`)
  })

  // The reserved room must not cost a line where the controls fit: at common laptop and desktop
  // widths the header is its two rows of controls, each on one line.
  it.each([1024, 1280, 1440])('is two single-line rows of controls at %ipx', (width) => {
    host.style.width = `${width}px`
    for (const over of [{}, { review: true, unresolved: many }]) {
      show(over)
      const rows = Array.from(header().children) as HTMLElement[]
      expect(rows).toHaveLength(2)
      for (const row of rows) {
        const tallest = Math.max(...Array.from(row.children, (c) => (c as HTMLElement).getBoundingClientRect().height))
        expect(row.getBoundingClientRect().height).toBeCloseTo(tallest, 0)
      }
    }
  })

  // Every width from a 320px phone to a wide window, so a re-wrap at any one is caught.
  const widths = Array.from({ length: Math.floor((1440 - 320) / 8) + 1 }, (_, i) => 320 + i * 8)

  it('keeps one height at every width whatever the state, and never overflows sideways', { timeout: 60_000 }, () => {
    const failures: string[] = []
    for (const width of widths) {
      host.style.width = `${width}px`
      show({})
      // Reading offsetHeight lays the page out synchronously: no frame to wait for.
      const want = header().offsetHeight
      if (header().scrollWidth > header().clientWidth) failures.push(`${width}px: overflows sideways`)
      failures.push(...headerProblems(false).map((x) => `${width}px: ${x}`))
      for (const [name, over] of states) {
        show(over)
        if (header().offsetHeight !== want) failures.push(`${width}px ${name}: ${header().offsetHeight} != ${want}`)
        if (header().scrollWidth > header().clientWidth) failures.push(`${width}px ${name}: overflows sideways`)
        failures.push(...headerProblems(!!over.review).map((x) => `${width}px ${name}: ${x}`))
      }
    }
    expect(failures).toEqual([])
  })

  it("review mode's summary is a status line in the controls' row, the full text on hover", () => {
    host.style.width = '1280px'
    show({ review: true, unresolved: many })
    const s = summary()!
    const text = reviewSummary(many, false)
    expect(s.getAttribute('role')).toBe('status')
    expect(s.textContent).toBe(text)
    expect(s.title).toBe(text)
    // In the row with Review and Approve, not on a line of its own.
    const toggle = header().querySelector('[data-testid="review-toggle"]')!.getBoundingClientRect()
    const r = s.getBoundingClientRect()
    expect(Math.abs(r.top + r.height / 2 - (toggle.top + toggle.height / 2))).toBeLessThan(1)
    // A wide header leaves it room to say something.
    expect(r.width).toBeGreaterThan(200)
    // The long summary does not fit: it is cut, not wrapped.
    expect(s.scrollWidth).toBeGreaterThan(s.clientWidth)
  })

  it('approved: the Approved badge, Reopen day in the controls row, no notice or totals', () => {
    show({ day: { ...base, status: 'approved' } })
    expect(header().querySelector('[data-testid="day-status"]')!.textContent).toBe('Approved')
    const buttons = Array.from(header().querySelectorAll('button')).map((b) => b.textContent)
    // One Reopen, where Approve was.
    expect(buttons.filter((b) => b === 'Reopen day')).toHaveLength(1)
    expect(buttons).not.toContain('Approve day')
    expect(header().querySelector('[data-testid="approved-banner"], [data-testid="day-total"]')).toBeNull()
    expect(header().textContent).not.toMatch(/tracked|Reopen it to make changes/)
  })
})
