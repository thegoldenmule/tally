// Shared helpers for the timeline E2E tests (Vite dev server + MSW serving the C5 fixtures; the
// tests pin the illustrative sample of meeting-overlap, whose ids they name).
import { expect, type Locator, type Page } from '@playwright/test'

/** The fixture day of every C5 scenario. */
export const FIXTURE_DATE = '2026-11-02'

/** Opens a day with a fresh mock backend. */
export async function openDay(page: Page, date = FIXTURE_DATE, scenario = 'sample:meeting-overlap'): Promise<void> {
  await page.goto(`/?scenario=${scenario}#/day/${date}`)
  // The first load goes through the Vite dev server (on-demand transforms) and the MSW worker
  // start-up, which are slow under load; later expectations keep the default timeout.
  await expect(page.getByTestId('timeline')).toBeVisible({ timeout: FIRST_LOAD_TIMEOUT })
}

/** Generous bound for the first render of a page against the dev server. */
export const FIRST_LOAD_TIMEOUT = 30_000

/** The tracks element (the area every lane shares). */
export function tracks(page: Page): Locator {
  return page.getByTestId('timeline-tracks')
}

/** Client x of an instant on the axis. */
export async function xAt(page: Page, iso: string): Promise<number> {
  const el = tracks(page)
  const box = (await el.boundingBox())!
  const start = Number(await el.getAttribute('data-view-start'))
  const end = Number(await el.getAttribute('data-view-end'))
  return box.x + ((Date.parse(iso) - start) / (end - start)) * box.width
}

/** Vertical centre of a lane. */
export async function laneY(page: Page, laneId: string): Promise<number> {
  const box = (await page.locator(`[role=group][data-lane-id="${laneId}"]`).boundingBox())!
  return box.y + box.height / 2
}

/** Entries as the mock backend holds them. */
export async function serverEntries(page: Page, date = FIXTURE_DATE) {
  return page.evaluate(
    (d) => window.__tallyMock!.db.getDay(d).entries.map((e) => ({ id: e.id, start: e.start, end: e.end, project_id: e.project_id, version: e.version })),
    date,
  )
}

/** Waits until the mock backend holds an entry with this range. */
export async function expectServerEntry(page: Page, start: string, end: string, date = FIXTURE_DATE) {
  await expect.poll(async () => (await serverEntries(page, date)).map((e) => `${e.start}/${e.end}`)).toContain(`${start}/${end}`)
}

/** The entry blocks on the timesheet lane. */
export function entryBlocks(page: Page): Locator {
  return page.locator('[data-kind="entry"]')
}

/** The fixture's one user entry, 13:00–14:00 CST. */
export function fixtureEntry(page: Page): Locator {
  return page.locator('[data-block-id="entry:01M6F4DGR04RE2FNA6Z78Y6YCF"]')
}

/** Clicks a block near its left edge (suggestions have accept/dismiss buttons on the right). */
export async function clickBlock(page: Page, id: string, modifiers: ('Shift' | 'ControlOrMeta')[] = []): Promise<void> {
  const el = page.locator(`[data-block-id="${id}"]`)
  const box = (await el.boundingBox())!
  await el.click({ position: { x: 4, y: box.height / 2 }, modifiers })
}

/** The polite live region's text (React Aria's announcer). */
export async function announcements(page: Page): Promise<string> {
  return page.evaluate(() => [...document.querySelectorAll('[aria-live]')].map((n) => n.textContent ?? '').join(' | '))
}
