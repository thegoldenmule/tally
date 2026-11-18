// Gaps, conflicts and review against the real daemon (WP L, PLAN.md §8.2, §8.3): fill a gap from
// the quick-fill popover, resolve an overlap conflict every way (each one undo step), and review
// mode → approve → export. Each test stages its own past weekday (approve rejects future days),
// well before any date other specs use (editing.spec.ts takes today − 21 days and later weeks,
// and 2026-11-10…16; catalog.spec.ts and lanes.spec.ts the staged 2026-11-02), a week earlier for
// each --repeat-each copy and retry. Early June 2026 is CDT (UTC−5).
import { readFileSync } from 'node:fs'
import path from 'node:path'
import { expect, test, type Page } from '@playwright/test'
import { freshDay, runDate } from './helpers'

interface Entry {
  id: string
  version: number
  start: string
  end: string
  project_id?: string
}
interface Day {
  status: string
  entries_hash?: string
  entries: Entry[]
  gaps: { start: string; end: string }[]
  gap_marks: { start: string; end: string; kind: string }[]
  conflicts: { id: string; kind: string }[]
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

async function createEntry(page: Page, start: string, end: string, extra: Record<string, unknown> = {}): Promise<Entry> {
  const r = await page.request.post('/api/entries', { data: { start, end, ...extra } })
  expect(r.status(), await r.text()).toBe(201)
  return ((await r.json()) as { entries: Entry[] }).entries[0]
}

async function aProject(page: Page): Promise<{ id: string; name: string }> {
  const ps = (await (await page.request.get('/api/projects')).json()) as { id: string; name: string; archived: boolean }[]
  const p = ps.find((x) => !x.archived)
  expect(p, 'the staged scenario has a project').toBeTruthy()
  return p!
}

async function openDay(page: Page, date: string, review = false) {
  await page.goto(`/#/day/${date}${review ? '?review=1' : ''}`)
  await expect(page.getByTestId('timeline')).toBeVisible()
}

const spans = async (page: Page, date: string) =>
  (await day(page, date)).entries.map((e) => `${e.start.slice(11, 16)}-${e.end.slice(11, 16)}`).sort()

test.beforeEach(async ({ page }) => {
  await signIn(page)
})

test('a gap is filled exactly from the quick-fill popover, and a gap mark is undone', async ({ page }, testInfo) => {
  const date = runDate(testInfo, '2026-06-02', -1)
  await freshDay(page, date) // repeatable: earlier runs left entries here
  const project = await aProject(page)
  await createEntry(page, `${date}T16:00:00Z`, `${date}T17:00:00Z`) // 11:00–12:00 CDT splits the work day
  await openDay(page, date)
  const [morning, afternoon] = (await day(page, date)).gaps
  expect(morning && afternoon, 'two gaps around the entry').toBeTruthy()

  // Book the morning to a project from the popover.
  await page.locator(`[data-block-id="gap:${morning.start}"]`).click()
  const popover = page.getByTestId('gap-popover')
  await expect(popover).toBeVisible()
  await popover.getByLabel(/project/i).selectOption(project.id)
  await popover.getByRole('button', { name: 'Book' }).click()
  await expect
    .poll(async () => (await day(page, date)).entries.find((e) => e.project_id === project.id))
    .toMatchObject({ start: morning.start, end: morning.end })

  // Mark the afternoon as a break, then undo it with the header button.
  await page.locator(`[data-block-id="gap:${afternoon.start}"]`).click()
  await popover.getByRole('button', { name: 'Break' }).click()
  await expect.poll(async () => (await day(page, date)).gap_marks).toEqual([expect.objectContaining({ start: afternoon.start, end: afternoon.end, kind: 'break' })])
  await expect(page.locator('[data-kind="gapmark"]')).toHaveCount(1)
  await page.getByRole('button', { name: 'Undo' }).click()
  await expect.poll(async () => (await day(page, date)).gap_marks).toEqual([])
  await expect(page.locator(`[data-block-id="gap:${afternoon.start}"]`)).toBeVisible()
})

test('an overlap conflict is resolved each way, each as one undo step', async ({ page }, testInfo) => {
  const date = runDate(testInfo, '2026-06-03', -1)
  await freshDay(page, date) // repeatable: earlier runs left entries here
  await createEntry(page, `${date}T14:00:00Z`, `${date}T15:00:00Z`) // A 9:00–10:00 CDT
  await createEntry(page, `${date}T14:30:00Z`, `${date}T16:00:00Z`) // B 9:30–11:00 CDT
  const before = ['14:00-15:00', '14:30-16:00']
  await openDay(page, date)
  const drawer = page.getByTestId('conflicts-drawer')
  const item = drawer.getByTestId('conflict-item').filter({ hasText: 'Overlapping entries' })
  await expect(item).toBeVisible()
  const undo = async () => {
    await page.getByRole('button', { name: 'Undo' }).click()
    await expect.poll(() => spans(page, date)).toEqual(before)
    await expect(item).toBeVisible()
  }

  await item.getByRole('button', { name: 'Give 9:30–10:00 am to No project 9:00–10:00 am' }).click()
  await expect.poll(() => spans(page, date)).toEqual(['14:00-15:00', '15:00-16:00'])
  await expect(item).toHaveCount(0)
  await undo()

  await item.getByRole('button', { name: 'Give 9:30–10:00 am to No project 9:30–11:00 am' }).click()
  await expect.poll(() => spans(page, date)).toEqual(['14:00-14:30', '14:30-16:00'])
  await undo()

  await item.getByRole('button', { name: 'Split 9:30–10:00 am evenly' }).click()
  await expect.poll(() => spans(page, date)).toEqual(['14:00-14:45', '14:45-16:00'])
  await undo()

  await item.getByRole('button', { name: 'Ignore the conflict at 9:30–10:00 am' }).click()
  await expect.poll(async () => (await day(page, date)).conflicts.filter((c) => c.kind === 'overlap')).toEqual([])
  await expect(item).toHaveCount(0)
  await page.getByRole('button', { name: 'Undo' }).click()
  await expect.poll(async () => (await day(page, date)).conflicts.filter((c) => c.kind === 'overlap')).toHaveLength(1)
  await expect(item).toBeVisible()
})

test('review mode shows what is left, then approves and exports the day', async ({ page }, testInfo) => {
  const date = runDate(testInfo, '2026-06-04', -1)
  await freshDay(page, date) // repeatable: earlier runs left entries here
  const project = await aProject(page)
  await createEntry(page, `${date}T13:00:00Z`, `${date}T17:00:00Z`, { project_id: project.id }) // 8:00–12:00 CDT
  await createEntry(page, `${date}T17:00:00Z`, `${date}T18:00:00Z`) // 12:00–13:00, no project
  await openDay(page, date, true)
  await expect(page.getByTestId('review-summary')).toContainText('1 gap and 1 entry without a project left')
  // Only unresolved items are shown: the entry with a project is hidden.
  await expect(page.locator('[data-kind="entry"]')).toHaveCount(1)

  // Settle both: leave the afternoon unknown, and give the project-less entry the project.
  const gap = (await day(page, date)).gaps[0]
  await page.locator(`[data-block-id="gap:${gap.start}"]`).click()
  await page.getByTestId('gap-popover').getByRole('button', { name: 'Leave unknown' }).click()
  await page.locator('[data-kind="entry"]').click()
  const details = page.getByTestId('block-popover')
  await details.getByTestId('project-picker').click()
  await page.getByRole('option', { name: project.name }).first().click()
  await expect(page.getByTestId('review-summary')).toContainText('Nothing left to resolve')

  await page.getByRole('button', { name: 'Approve day' }).click()
  await expect(page.getByTestId('day-status')).toHaveText('Approved')
  await expect.poll(async () => (await day(page, date)).status).toBe('approved')

  // The file's path is in the export's toast (the header has no line for it).
  await page.getByRole('button', { name: 'Export' }).click()
  await expect(page.getByText(new RegExp(`^Exported to .*tally-${date}_${date}`))).toBeVisible()
  await page.getByRole('button', { name: 'Export' }).click()
  await expect(page.getByText(new RegExp(`^Already exported: .*tally-${date}_${date}`))).toBeVisible()
})
