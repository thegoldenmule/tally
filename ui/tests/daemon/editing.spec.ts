// Day editing against the real daemon (WP H, PLAN.md §8.2, §9): the timeline's gestures go through
// the command queue to the real entry commands, and the results are read back from
// GET /api/days/{date}. Each test uses its own (otherwise empty) day so the tests can run in
// parallel with each other and with lanes.spec.ts, which reads 2026-11-02; runDate moves it by
// whole weeks for each --repeat-each copy and retry, and freshDay empties it first, so the spec
// can run again on the same daemon. The staged scenario's
// zone is America/Chicago (CST, UTC−6, in these weeks).
import { readFileSync } from 'node:fs'
import path from 'node:path'
import { expect, test, type Page } from '@playwright/test'
import { freshDay, runDate } from './helpers'
import { announcements, laneY, tracks, xAt } from '../app/helpers'

interface Entry {
  id: string
  version: number
  start: string
  end: string
  origin: string
  project_id?: string
}
interface Day {
  status: string
  inputs_hash: string
  entries_hash?: string
  entries: Entry[]
  proposals: { id: string; start: string; end: string }[]
}

async function signIn(page: Page) {
  const token = readFileSync(path.join(process.env.E2E_DATA_DIR!, 'auth.token'), 'utf8').trim()
  const res = await page.request.post('/auth/code', { headers: { Authorization: `Bearer ${token}` } })
  expect(res.ok()).toBeTruthy()
  const { path: signInPath } = (await res.json()) as { path: string }
  await page.goto(signInPath)
}

async function day(page: Page, date: string): Promise<Day> {
  const r = await page.request.get(`/api/days/${date}`)
  expect(r.ok()).toBeTruthy()
  return (await r.json()) as Day
}

async function ranges(page: Page, date: string): Promise<string[]> {
  return (await day(page, date)).entries.map((e) => `${e.start}/${e.end}`).sort()
}

async function createEntry(page: Page, start: string, end: string): Promise<Entry> {
  const r = await page.request.post('/api/entries', { data: { start, end } })
  expect(r.status()).toBe(201)
  return ((await r.json()) as { entries: Entry[] }).entries[0]
}

async function openDay(page: Page, date: string) {
  await page.goto(`/#/day/${date}`)
  await expect(page.getByTestId('timeline')).toBeVisible()
}

const block = (page: Page, id: string) => page.locator(`[data-block-id="entry:${id}"]`)

test.beforeEach(async ({ page }) => {
  await signIn(page)
})

test('drag moves an entry and an edge drag resizes it', async ({ page }, testInfo) => {
  const date = runDate(testInfo, '2026-11-10')
  await freshDay(page, date) // repeatable: earlier runs left entries here
  const e = await createEntry(page, `${date}T15:00:00Z`, `${date}T16:00:00Z`) // 09:00–10:00
  await openDay(page, date)
  const el = block(page, e.id)
  const box = (await el.boundingBox())!
  const tbox = (await tracks(page).boundingBox())!
  // Grab the middle (09:30) and drop at 11:32: the start snaps to 11:00.
  await el.dragTo(tracks(page), {
    steps: 20,
    sourcePosition: { x: box.width / 2, y: box.height / 2 },
    targetPosition: { x: (await xAt(page, `${date}T17:32:00Z`)) - tbox.x, y: (await laneY(page, 'timesheet')) - tbox.y },
  })
  await expect.poll(() => ranges(page, date)).toEqual([`${date}T17:00:00Z/${date}T18:00:00Z`])

  // End edge: 12:00 → 12:28 snaps to 12:30.
  const b2 = (await el.boundingBox())!
  const y = b2.y + b2.height / 2
  await page.mouse.move(b2.x + b2.width - 2, y)
  await page.mouse.down()
  await page.mouse.move(await xAt(page, `${date}T18:28:00Z`), y, { steps: 10 })
  await page.mouse.up()
  await expect.poll(() => ranges(page, date)).toEqual([`${date}T17:00:00Z/${date}T18:30:00Z`])
})

test('click-drag on the empty timesheet creates an entry', async ({ page }, testInfo) => {
  const date = runDate(testInfo, '2026-11-11')
  await freshDay(page, date) // repeatable: earlier runs left entries here
  await openDay(page, date)
  const y = await laneY(page, 'timesheet')
  await page.mouse.move(await xAt(page, `${date}T20:05:00Z`), y)
  await page.mouse.down()
  await page.mouse.move(await xAt(page, `${date}T20:50:00Z`), y, { steps: 8 })
  await page.mouse.up()
  await expect.poll(() => ranges(page, date)).toEqual([`${date}T20:00:00Z/${date}T21:00:00Z`])
  await expect(page.getByTestId('block-popover').getByTestId('project-picker')).toBeFocused()
})

test('S splits, M merges, and undo/redo replay them on the server', async ({ page }, testInfo) => {
  const date = runDate(testInfo, '2026-11-12')
  await freshDay(page, date) // repeatable: earlier runs left entries here
  const e = await createEntry(page, `${date}T15:00:00Z`, `${date}T17:00:00Z`) // 09:00–11:00
  await openDay(page, date)
  await block(page, e.id).focus()
  await page.keyboard.press('s')
  const split = [`${date}T15:00:00Z/${date}T16:00:00Z`, `${date}T16:00:00Z/${date}T17:00:00Z`]
  await expect.poll(() => ranges(page, date)).toEqual(split)
  // The server has the split before the UI has folded the reply into its cache (it announces then);
  // an M pressed in between finds only a temporary id for the second half and sends nothing.
  await expect.poll(() => announcements(page)).toContain('Entry split.')

  await block(page, e.id).focus()
  await page.keyboard.press('m')
  await expect.poll(() => ranges(page, date)).toEqual([`${date}T15:00:00Z/${date}T17:00:00Z`])

  await page.keyboard.press('ControlOrMeta+z') // undo the merge
  await expect.poll(() => ranges(page, date)).toEqual(split)
  await page.keyboard.press('ControlOrMeta+z') // undo the split
  await expect.poll(() => ranges(page, date)).toEqual([`${date}T15:00:00Z/${date}T17:00:00Z`])
  await page.keyboard.press('ControlOrMeta+Shift+z') // redo the split
  await expect.poll(() => ranges(page, date)).toEqual(split)
})

test('S, M and D pressed before any reply arrives all reach the server, one undo step each', async ({ page }, testInfo) => {
  const date = runDate(testInfo, '2026-11-14')
  await freshDay(page, date) // repeatable: earlier runs left entries here
  const e = await createEntry(page, `${date}T15:00:00Z`, `${date}T17:00:00Z`) // 09:00–11:00
  await openDay(page, date)
  // The daemon applies each command at once; its reply reaches the page only later. So M is
  // pressed while the split is unconfirmed (the second half has only a temporary id) and D while
  // the merge is. Each command waits for the one before it and acts on the ids its reply returned.
  await page.route(
    (u) => u.pathname.startsWith('/api/'),
    async (route) => {
      if (route.request().method() === 'GET') return route.fallback()
      const response = await route.fetch()
      await new Promise((r) => setTimeout(r, 400))
      await route.fulfill({ response })
    },
  )
  const whole = `${date}T15:00:00Z/${date}T17:00:00Z`
  const halves = [`${date}T15:00:00Z/${date}T16:00:00Z`, `${date}T16:00:00Z/${date}T17:00:00Z`]
  const copy = `${date}T17:00:00Z/${date}T19:00:00Z`
  await block(page, e.id).focus()
  await page.keyboard.press('s')
  await page.keyboard.press('m')
  await page.keyboard.press('d')
  await expect.poll(() => ranges(page, date)).toEqual([whole, copy])
  await expect.poll(() => announcements(page)).toContain('Entry created.')
  await expect(page.locator('[data-kind="entry"]')).toHaveCount(2)
  expect(await ranges(page, date)).toEqual([whole, copy])

  await page.keyboard.press('ControlOrMeta+z') // the duplicate
  await expect.poll(() => ranges(page, date)).toEqual([whole])
  await page.keyboard.press('ControlOrMeta+z') // the merge
  await expect.poll(() => ranges(page, date)).toEqual(halves)
  await page.keyboard.press('ControlOrMeta+z') // the split
  await expect.poll(() => ranges(page, date)).toEqual([whole])
  await page.keyboard.press('ControlOrMeta+Shift+z') // redo the split
  await expect.poll(() => ranges(page, date)).toEqual(halves)
  await page.keyboard.press('ControlOrMeta+Shift+z') // redo the merge
  await expect.poll(() => ranges(page, date)).toEqual([whole])
})

test('deleting two entries is one undo step', async ({ page }, testInfo) => {
  const date = runDate(testInfo, '2026-11-13')
  await freshDay(page, date) // repeatable: earlier runs left entries here
  const a = await createEntry(page, `${date}T15:00:00Z`, `${date}T16:00:00Z`)
  const b = await createEntry(page, `${date}T17:00:00Z`, `${date}T18:00:00Z`)
  await openDay(page, date)
  await block(page, a.id).focus()
  await page.keyboard.press('Shift+Space')
  await block(page, b.id).focus()
  await page.keyboard.press('Shift+Space')
  await page.keyboard.press('Delete')
  await expect.poll(() => ranges(page, date)).toEqual([])
  await page.keyboard.press('ControlOrMeta+z')
  await expect.poll(() => ranges(page, date)).toHaveLength(2)
  await page.keyboard.press('ControlOrMeta+Shift+z')
  await expect.poll(() => ranges(page, date)).toEqual([])
})

test('accepting a suggestion creates an entry, and undo brings the suggestion back', async ({ page }) => {
  // The staged single-repo day, the only one with suggestions; catalog.spec.ts uses it too, never
  // at the same time (the daemon project runs workers: 1; each --shard has its own daemon).
  const date = '2026-11-02'
  await expect.poll(async () => (await day(page, date)).proposals.length, { timeout: 20_000 }).toBeGreaterThan(0)
  // catalog.spec.ts (WP I) approves this shared day and leaves it approved; with one worker (CI)
  // it runs first. Reopen it for this test and approve it again afterwards, as it was found.
  const wasApproved = (await day(page, date)).status === 'approved'
  if (wasApproved) expect((await page.request.post(`/api/days/${date}/reopen`)).ok()).toBeTruthy()
  const before = await day(page, date)
  const p = before.proposals[0]
  await openDay(page, date)
  await page.getByRole('button', { name: /^Suggested: / }).first().click()
  await page.getByTestId('block-popover').getByRole('button', { name: 'Accept', exact: true }).click()
  await expect
    .poll(async () => (await day(page, date)).entries.filter((e) => e.origin === 'proposal').map((e) => `${e.start}/${e.end}`))
    .toEqual([`${p.start}/${p.end}`])
  await page.keyboard.press('ControlOrMeta+z')
  await expect.poll(async () => (await day(page, date)).entries.length).toBe(before.entries.length)
  await expect.poll(async () => (await day(page, date)).proposals.map((x) => x.id)).toContain(p.id)
  if (wasApproved) {
    const d = await day(page, date)
    expect((await page.request.post(`/api/days/${date}/approve`, { data: { entries_hash: d.entries_hash ?? '' } })).ok()).toBeTruthy()
  }
})

test('an edit made elsewhere during a drag gives a 409 toast and the latest version', async ({ page }, testInfo) => {
  const date = runDate(testInfo, '2026-11-16')
  await freshDay(page, date) // repeatable: earlier runs left entries here
  const e = await createEntry(page, `${date}T15:00:00Z`, `${date}T16:00:00Z`)
  await openDay(page, date)
  const box = (await block(page, e.id).boundingBox())!
  const y = box.y + box.height / 2
  await page.mouse.move(box.x + box.width / 2, y)
  await page.mouse.down() // the gesture captures version 1
  // Another window changes the entry meanwhile.
  const r = await page.request.patch(`/api/entries/${e.id}`, { data: { expected_version: 1, description: 'from elsewhere' } })
  expect(r.ok()).toBeTruthy()
  await page.mouse.move(await xAt(page, `${date}T18:30:00Z`), y, { steps: 10 })
  await page.mouse.up()
  await expect(page.getByText(/changed in another window/)).toBeVisible()
  // Nothing was overwritten: the server kept the other edit and the old range.
  await expect.poll(() => ranges(page, date)).toEqual([`${date}T15:00:00Z/${date}T16:00:00Z`])
  expect((await day(page, date)).entries[0]).toMatchObject({ version: 2 })
})

/** A local date (America/Chicago) `days` days before today: WP I approves only days that began. */
function pastDate(days: number): string {
  const t = new Date(Date.now() - days * 24 * 3600_000)
  return new Intl.DateTimeFormat('en-CA', { timeZone: 'America/Chicago', year: 'numeric', month: '2-digit', day: '2-digit' }).format(t)
}

test('an approved day refuses edits with 423 and offers Reopen', async ({ page }, testInfo) => {
  // A week further back for each --repeat-each copy and retry, so copies never share the day.
  const date = pastDate(21 + 7 * (testInfo.repeatEachIndex * 3 + testInfo.retry))
  await freshDay(page, date) // repeatable: earlier runs left entries here
  // 16:00Z is 10:00 or 11:00 in Chicago, whatever the season.
  const e = await createEntry(page, `${date}T16:00:00Z`, `${date}T17:00:00Z`)
  await openDay(page, date)
  const d = await day(page, date)
  const approve = await page.request.post(`/api/days/${date}/approve`, { data: { entries_hash: d.entries_hash ?? '' } })
  expect(approve.ok(), await approve.text()).toBeTruthy()
  // Every entry command is refused with a 423 problem naming the day.
  const r = await page.request.patch(`/api/entries/${e.id}`, { data: { expected_version: 1, description: 'x' } })
  expect(r.status()).toBe(423)
  const problem = (await r.json()) as { detail: string; errors: { location: string; value: string }[] }
  expect(problem.detail).toMatch(/Reopen/)
  expect(problem.errors).toContainEqual(expect.objectContaining({ location: 'date', value: date }))
  const del = await page.request.post('/api/entries/delete', { data: { entry_ids: [e.id], expected_versions: { [e.id]: 1 } } })
  expect(del.status()).toBe(423)
  // The day view shows the lock (SSE refreshed it) and reopens.
  await expect(page.getByTestId('day-status')).toHaveText('Approved')
  await page.getByRole('button', { name: 'Reopen day' }).click()
  await expect.poll(async () => (await day(page, date)).status).toBe('open')
  await expect(page.getByTestId('day-status')).toHaveText('Open')
  await expect(page.getByRole('button', { name: 'Reopen day' })).toHaveCount(0)
  const ok = await page.request.patch(`/api/entries/${e.id}`, { data: { expected_version: 1, description: 'x' } })
  expect(ok.ok()).toBeTruthy()
})

test('weekly pace shows the adjusted target below the timeline and follows earlier entries', async ({ page }, info) => {
  const mon = runDate(info, '2026-01-05')
  const tue = runDate(info, '2026-01-06')
  const wed = runDate(info, '2026-01-07')
  for (const date of [mon, tue, wed]) await freshDay(page, date)
  await createEntry(page, `${mon}T14:00:00Z`, `${mon}T22:45:00Z`)
  await createEntry(page, `${tue}T14:00:00Z`, `${tue}T23:30:00Z`)
  await createEntry(page, `${wed}T14:45:00Z`, `${wed}T15:45:00Z`)
  await page.clock.setFixedTime(new Date(`${wed}T16:15:00Z`))
  await openDay(page, wed)
  const bar = page.getByTestId('goal-bar')
  const flag = page.getByTestId('quitting-flag')
  await expect(bar).toContainText('2 h 15 min ahead')
  await expect(bar).toContainText('7 h 15 min goal')
  await expect(bar).toContainText('6 h 15 min left to log')
  await expect(bar).toContainText('Adjusted target 4:00 pm')
  await expect(flag).toHaveText('Adjusted 4:00 pm')
  const eight = page.getByTestId('eight-hour-flag')
  await expect(eight).toHaveText('8 h · 4:45 pm')
  for (const [id, time] of [['quitting-line', '22:00'], ['eight-hour-line', '22:45']]) {
    const line = page.getByTestId(id)
    await expect(line).toBeInViewport()
    const box = (await line.boundingBox())!
    expect(Math.abs(box.x + box.width / 2 - await xAt(page, `${wed}T${time}:00Z`))).toBeLessThan(1)
  }
  await bar.press('Enter')
  const panel = page.getByRole('dialog', { name: 'Weekly pace' })
  await expect(panel).toContainText('19 h 15 min / 40 h tracked')
  const strategy = panel.getByLabel('Pacing')
  await strategy.selectOption('first')
  await expect(flag).toHaveText('Adjusted 2:30 pm')
  await expect(eight).toHaveText('8 h · 4:45 pm')
  await strategy.selectOption('last')
  await expect(flag).toHaveText('Adjusted 4:45 pm')
  await expect(eight).toHaveText('8 h · 4:45 pm')
  await expect(page.getByTestId('eight-hour-line')).toHaveCount(0)
  const shared = (await page.getByTestId('quitting-line').boundingBox())!
  expect((await eight.boundingBox())!.y).toBeLessThan(shared.y)
  expect((await flag.boundingBox())!.y).toBeGreaterThanOrEqual(shared.y + shared.height)
  await strategy.selectOption('even')
  await panel.getByLabel('Start', { exact: true }).fill('08:15')
  await expect(flag).toHaveText('Adjusted 3:30 pm')
  await expect(eight).toHaveText('8 h · 4:15 pm')
  await panel.getByRole('button', { name: 'Reset start' }).click()
  await panel.getByRole('checkbox').check()
  await expect(flag).toHaveText('Adjusted 4:30 pm')
  await panel.getByRole('checkbox').uncheck()
  await page.keyboard.press('Escape')
  await expect(bar).toBeFocused()
  // A change outside the page should recalculate Wednesday without a reload.
  await createEntry(page, `${tue}T12:30:00Z`, `${tue}T13:15:00Z`)
  await expect(bar).toContainText('7 h goal')
  await expect(flag).toHaveText('Adjusted 3:45 pm')
  await bar.click()
  await strategy.selectOption('last')
  await panel.getByLabel('Start', { exact: true }).fill('08:15')
  await panel.getByRole('button', { name: 'Done' }).click()
  await page.getByRole('link', { name: 'Next day' }).click()
  await expect(bar).toContainText('8 h goal')
  await bar.click()
  await expect(strategy).toHaveValue('last')
  await expect(panel.getByLabel('Start', { exact: true })).toHaveValue('08:00')
})
