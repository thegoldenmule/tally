// End-of-day review in the app (WP L, PLAN.md §8.3) against the MSW mock: the "Ready for review"
// badge appears at review_time without a reload and leaves once the day is approved, review mode
// lives in the URL, and the gap popover and conflicts drawer are keyboard reachable.
import { expect, test } from '@playwright/test'
import { FIRST_LOAD_TIMEOUT, openDay } from './helpers'

test.describe('review_time badge', () => {
  test.use({ timezoneId: 'America/Chicago' })

  test('appears at review_time in the header and the nav, and leaves when the day is approved', async ({ page }) => {
    // 17:29 in Chicago on the fixture day; review_time is 17:30.
    await page.clock.install({ time: new Date('2026-11-02T23:29:00Z') })
    await page.goto('/?scenario=sample:meeting-overlap#/day/2026-11-02')
    await expect(page.getByTestId('timeline')).toBeVisible({ timeout: FIRST_LOAD_TIMEOUT })
    await expect(page.getByTestId('ready-badge')).toHaveCount(0)
    await expect(page.getByTestId('nav-review-badge')).toHaveCount(0)

    await page.clock.runFor(2 * 60_000)
    await expect(page.getByTestId('ready-badge')).toHaveText('Ready for review')
    await expect(page.getByRole('link', { name: 'Day, ready for review' })).toBeVisible()

    await page.getByRole('button', { name: 'Approve day' }).click()
    await expect(page.getByTestId('day-status')).toHaveText('Approved')
    await expect(page.getByTestId('ready-badge')).toHaveCount(0)
    await expect(page.getByTestId('nav-review-badge')).toHaveCount(0)
  })
})

test('review mode is a URL parameter: ?review=1 filters, the toggle turns it off', async ({ page }) => {
  await page.goto('/?scenario=sample:meeting-overlap#/day/2026-11-02?review=1')
  await expect(page.getByTestId('review-summary')).toContainText('left', { timeout: FIRST_LOAD_TIMEOUT })
  await expect(page.getByTestId('review-toggle')).toHaveAttribute('aria-pressed', 'true')
  await expect(page.locator('[data-block-id="entry:01M6F4DGR04RE2FNA6Z78Y6YCF"]')).toHaveCount(0)
  await page.getByTestId('review-toggle').click()
  await expect(page.getByTestId('review-summary')).toHaveCount(0)
  await expect(page).not.toHaveURL(/review=/)
  await expect(page.locator('[data-block-id="entry:01M6F4DGR04RE2FNA6Z78Y6YCF"]')).toHaveCount(1)
  await page.getByTestId('review-toggle').click()
  await expect(page).toHaveURL(/review=/)
})

test('the gap popover is a labelled dialog: focus moves in, Escape returns it to the gap', async ({ page }) => {
  await openDay(page)
  const gap = page.locator('[data-block-id="gap:2026-11-02T14:00:00Z"]')
  await gap.focus()
  await page.keyboard.press('Enter')
  const dialog = page.getByRole('dialog', { name: 'Fill gap' })
  await expect(dialog).toBeVisible()
  await expect(dialog.getByRole('button').first()).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  await expect(gap).toBeFocused()

  // Filling it from the keyboard: the new gap mark takes the focus.
  await page.keyboard.press('Enter')
  await dialog.getByRole('button', { name: 'Personal' }).focus()
  await page.keyboard.press('Enter')
  await expect(page.locator('[data-kind="gapmark"][aria-label^="Personal,"]')).toBeFocused()
})

test('the conflicts drawer is reachable by keyboard and its buttons say what they do', async ({ page }) => {
  await openDay(page)
  const drawer = page.getByTestId('conflicts-drawer')
  await expect(drawer.getByRole('listitem').filter({ hasText: 'Conflict: Claude during a meeting' })).toBeVisible()
  const give = drawer.getByRole('button', { name: 'Give 9:30–10:00 am to Internal meetings · Stand-ups' })
  await give.focus()
  await page.keyboard.press('Enter')
  await expect(drawer.getByRole('listitem').filter({ hasText: 'Claude during a meeting' })).toHaveCount(0)
  // Focus stays in the drawer (its heading), not on <body>.
  await expect(drawer.getByRole('heading')).toBeFocused()
  await page.keyboard.press('ControlOrMeta+z')
  await expect(drawer.getByRole('listitem').filter({ hasText: 'Claude during a meeting' })).toBeVisible()
})
