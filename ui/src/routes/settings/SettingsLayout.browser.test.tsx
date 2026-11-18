// Vitest browser mode: the Settings area (PLAN.md §8.1) on the app's real route tree. The top bar
// has Day, Week, Live and the Settings gear; the area's side list holds the sections; the old
// top-level addresses land on their section.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider, createMemoryHistory, createRouter } from '@tanstack/react-router'
import { http, HttpResponse } from 'msw'
import { setupWorker } from 'msw/browser'
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { page, userEvent } from 'vitest/browser'
import '@/index.css'
import type { DayModel } from '@/api/types'
import { todayLocal } from '@/lib/time'
import { scenarios } from '@/mocks/fixtures'
import { routeTree } from '@/routeTree'
;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const today: DayModel = { ...scenarios['sample:meeting-overlap'].day, date: todayLocal(), status: 'open' }

const worker = setupWorker(
  http.get('/api/days/:date', () => HttpResponse.json(today)),
  http.get('/api/settings', () => HttpResponse.json({ ...scenarios['sample:meeting-overlap'].settings, timezone: 'system' })),
  // The shell's event stream: open, and silent.
  http.get('/api/stream', () => new HttpResponse(new ReadableStream(), { headers: { 'Content-Type': 'text/event-stream' } })),
  // Every section's own data: not needed here (each page's heading shows without it).
  http.all('/api/*', () => HttpResponse.json({ title: 'Not Found', status: 404 }, { status: 404 })),
)

let root: Root | undefined
let host: HTMLDivElement | undefined

beforeAll(async () => {
  await worker.start({ onUnhandledFrame: 'error', quiet: true })
})
afterAll(() => worker.stop())

// Some tests resize the window; every test starts from the same size, whatever ran before it.
const DEFAULT_VIEWPORT = [1024, 768] as const
beforeEach(() => page.viewport(...DEFAULT_VIEWPORT))

afterEach(async () => {
  if (root) act(() => root!.unmount())
  host?.remove()
  root = undefined
  host = undefined
  await page.viewport(...DEFAULT_VIEWPORT)
})

/** Mounts the app's route tree at `path`; returns its router. */
function mount(path: string) {
  host = document.createElement('div')
  document.body.append(host)
  root = createRoot(host)
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: [path] }) })
  act(() =>
    root!.render(
      <QueryClientProvider client={qc}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    ),
  )
  return router
}

const sideList = () => page.getByRole('navigation', { name: 'Settings' })
const mainNav = () => page.getByRole('navigation', { name: 'Main' })
const linkNames = (nav: HTMLElement) => Array.from(nav.querySelectorAll('a'), (a) => a.textContent?.trim())

describe('the top bar', () => {
  it('has Day, Week and Live, then the Settings gear', async () => {
    mount('/live')
    await expect.element(mainNav()).toBeVisible()
    expect(linkNames(mainNav().element() as HTMLElement)).toEqual(['Day', 'Week', 'Live', 'Settings'])
    // Off the Settings area the gear is not current.
    expect(mainNav().getByRole('link', { name: 'Settings' }).element().getAttribute('aria-current')).toBeNull()
  })

  it('names the gear "Settings" at every width, with the word shown from sm up', async () => {
    mount('/live')
    const gear = mainNav().getByRole('link', { name: 'Settings' })
    await expect.element(gear).toBeVisible()
    const word = () => gear.element().querySelector('span')!
    await page.viewport(360, 700)
    await expect.poll(() => word().getBoundingClientRect().width).toBeLessThanOrEqual(1)
    await expect.element(gear).toHaveAccessibleName('Settings')
    await page.viewport(1024, 700)
    await expect.poll(() => word().getBoundingClientRect().width).toBeGreaterThan(20)
    await expect.element(gear).toHaveAccessibleName('Settings')
  })
})

describe('the Settings area', () => {
  it('opens on Preferences, with the gear and the side-list item current', async () => {
    const router = mount('/settings')
    await expect.element(page.getByRole('heading', { level: 1, name: 'Preferences' })).toBeVisible()
    expect(router.state.location.pathname).toBe('/settings/preferences')
    expect(mainNav().getByRole('link', { name: 'Settings' }).element().getAttribute('aria-current')).toBe('page')
    expect(sideList().getByRole('link', { name: 'Preferences' }).element().getAttribute('aria-current')).toBe('page')
  })

  it('lists its sections in order, plus the playground in development', async () => {
    mount('/settings/preferences')
    await expect.element(sideList()).toBeVisible()
    expect(linkNames(sideList().element() as HTMLElement)).toEqual(['Preferences', 'Projects', 'Rules', 'Sources', 'Integrations', 'System', 'Playground'])
  })

  it('moves between sections from the side list', async () => {
    const router = mount('/settings/preferences')
    await userEvent.click(sideList().getByRole('link', { name: 'Rules' }))
    await expect.element(page.getByRole('heading', { level: 1, name: 'Rules' })).toBeVisible()
    expect(router.state.location.pathname).toBe('/settings/rules')
    expect(sideList().getByRole('link', { name: 'Rules' }).element().getAttribute('aria-current')).toBe('page')
    expect(sideList().getByRole('link', { name: 'Preferences' }).element().getAttribute('aria-current')).toBeNull()
    expect(mainNav().getByRole('link', { name: 'Settings' }).element().getAttribute('aria-current')).toBe('page')
  })

  it('puts the side list beside the section from md up, and above it (wrapping) below', async () => {
    mount('/settings/system')
    await expect.element(page.getByRole('heading', { level: 1, name: 'System' })).toBeVisible()
    const nav = () => sideList().element().getBoundingClientRect()
    const h1 = () => page.getByRole('heading', { level: 1, name: 'System' }).element().getBoundingClientRect()
    await page.viewport(1024, 700)
    await expect.poll(() => nav().right <= h1().left).toBe(true)
    await page.viewport(320, 700)
    await expect.poll(() => nav().bottom <= h1().top).toBe(true)
    // The list wraps instead of widening the page.
    expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(320)
  })

  const moved: [string, string, string][] = [
    ['/projects', '/settings/projects', 'Projects'],
    ['/rules', '/settings/rules', 'Rules'],
    ['/sources', '/settings/sources', 'Sources'],
    ['/integrations', '/settings/integrations', 'Integrations'],
    ['/system', '/settings/system', 'System'],
    ['/dev/playground', '/settings/playground', 'Playground'],
  ]
  it.each(moved)('sends the old %s to %s, in place of the old entry', async (from, to, name) => {
    const router = mount(from)
    await expect.element(page.getByRole('heading', { level: 1, name: name === 'Playground' ? 'Developer playground' : name })).toBeVisible()
    expect(router.state.location.pathname).toBe(to)
    expect(router.history.length).toBe(1)
    expect(sideList().getByRole('link', { name }).element().getAttribute('aria-current')).toBe('page')
    expect(mainNav().getByRole('link', { name: 'Settings' }).element().getAttribute('aria-current')).toBe('page')
  })

  it.each([
    ['/settings/', '/settings/preferences', 'Preferences'],
    ['/settings/rules/', '/settings/rules', 'Rules'],
  ])('takes %s with a trailing slash to its section', async (from, to, name) => {
    const router = mount(from)
    await expect.element(page.getByRole('heading', { level: 1, name })).toBeVisible()
    expect(router.state.location.pathname.replace(/\/$/, '')).toBe(to)
    expect(sideList().getByRole('link', { name }).element().getAttribute('aria-current')).toBe('page')
  })

  it('says when an address under #/settings/ is no section, and keeps the side list', async () => {
    const router = mount('/settings/nope')
    await expect.element(page.getByRole('heading', { level: 1, name: 'No such section' })).toBeVisible()
    expect(page.getByText('#/settings/nope').element().tagName).toBe('CODE')
    expect(router.state.location.pathname).toBe('/settings/nope')
    expect(linkNames(sideList().element() as HTMLElement)).toEqual(['Preferences', 'Projects', 'Rules', 'Sources', 'Integrations', 'System', 'Playground'])
    expect(sideList().element().querySelector('[aria-current="page"]')).toBeNull()
    expect(mainNav().getByRole('link', { name: 'Settings' }).element().getAttribute('aria-current')).toBe('page')
  })

  it('replaces the entry when an old address is followed from inside the app', async () => {
    const router = mount('/live')
    await expect.element(mainNav()).toBeVisible()
    await act(() => router.history.push('/rules'))
    await expect.element(page.getByRole('heading', { level: 1, name: 'Rules' })).toBeVisible()
    expect(router.state.location.pathname).toBe('/settings/rules')
    // /live, then /settings/rules: the old address left no entry to bounce back through.
    expect(router.history.length).toBe(2)
  })
})
