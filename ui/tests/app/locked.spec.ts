// Approved days (PLAN.md §5.2): the day view shows the lock with a "Reopen day" action, which
// reopens the day through the command queue so edits work again. (The 423 refusal and the retry
// of the refused edit are covered by commands.test.ts and, against the real daemon, by
// tests/daemon/editing.spec.ts.)
import { expect, test } from '@playwright/test'
import { FIXTURE_DATE, announcements, fixtureEntry, openDay } from './helpers'

test('an approved day shows the lock, and Reopen day reopens it', async ({ page }) => {
  await openDay(page)
  await page.evaluate((d) => {
    const db = window.__tallyMock!.db
    db.approve(d, db.getDay(d).entries_hash!)
  }, FIXTURE_DATE)
  const banner = page.getByTestId('approved-banner')
  await expect(banner).toBeVisible()
  await expect(page.getByTestId('day-status')).toHaveText('Approved')
  // An edit key says why it does nothing.
  await fixtureEntry(page).click()
  await page.keyboard.press('s')
  await expect(page.getByText('Not changed: this day is approved. Choose “Reopen day” to edit it.').first()).toBeVisible()
  await expect.poll(() => announcements(page)).toContain('Not changed: this day is approved.')
  expect(await page.evaluate((d) => window.__tallyMock!.db.getDay(d).entries.map((e) => e.version), FIXTURE_DATE)).toEqual([1])
  await banner.getByRole('button', { name: 'Reopen day' }).click()
  await expect(page.getByTestId('day-status')).toHaveText('Open')
  await expect(banner).toBeHidden()
  // Editing works again.
  await fixtureEntry(page).click()
  await page.keyboard.press('Delete')
  await expect.poll(() => page.evaluate((d) => window.__tallyMock!.db.getDay(d).entries.length, FIXTURE_DATE)).toBe(0)
})
