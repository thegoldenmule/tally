// Approved days (PLAN.md §5.2): the day header shows the Approved badge, and "Reopen day" in place
// of "Approve day" reopens the day through the command queue so edits work again. (The 423 refusal and the retry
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
  const reopen = page.getByRole('button', { name: 'Reopen day' })
  await expect(page.getByTestId('day-status')).toHaveText('Approved')
  await expect(reopen).toBeVisible()
  await expect(page.getByRole('button', { name: 'Approve day' })).toHaveCount(0)
  // An edit key says why it does nothing.
  await fixtureEntry(page).click()
  await page.keyboard.press('s')
  await expect(page.getByText('Not changed: this day is approved. Choose “Reopen day” to edit it.').first()).toBeVisible()
  await expect.poll(() => announcements(page)).toContain('Not changed: this day is approved.')
  expect(await page.evaluate((d) => window.__tallyMock!.db.getDay(d).entries.map((e) => e.version), FIXTURE_DATE)).toEqual([1])
  await reopen.click()
  await expect(page.getByTestId('day-status')).toHaveText('Open')
  await expect(reopen).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Approve day' })).toBeVisible()
  // Editing works again.
  await fixtureEntry(page).click()
  await page.keyboard.press('Delete')
  await expect.poll(() => page.evaluate((d) => window.__tallyMock!.db.getDay(d).entries.length, FIXTURE_DATE)).toBe(0)
})
