// Time correctness in the browser (PLAN.md §16 UI): DST days via `timezoneId` and `page.clock`.
// The browser runs in another zone on purpose: the day view must use the day's zone (Chicago).
import { expect, test } from '@playwright/test'
import { expectServerEntry, laneY, openDay, xAt } from './helpers'

test.describe('browser in Asia/Tokyo, day in America/Chicago', () => {
  test.use({ timezoneId: 'Asia/Tokyo' })

  test('fall back: a 25-hour day shows 1 am twice and creates across the repeated hour', async ({ page }) => {
    // Wide enough for both zoned labels (axis.spec.ts covers the narrow axis).
    await page.setViewportSize({ width: 2200, height: 900 })
    await openDay(page, '2026-11-01')
    await page.getByRole('radio', { name: '24 h' }).click()
    const labels = await page.locator('[data-hour]').allTextContents()
    expect(labels).toHaveLength(25)
    expect(labels.filter((l) => l.startsWith('1 am'))).toEqual(['1 am CDT', '1 am CST'])

    // Drag from just after the first 1:00 (06:00Z) to just before the second (07:00Z); the
    // created entry snaps outwards to the grid: exactly one real hour, 1:00 CDT to 1:00 CST.
    const y = await laneY(page, 'timesheet')
    await page.mouse.move(await xAt(page, '2026-11-01T06:03:00Z'), y)
    await page.mouse.down()
    await page.mouse.move(await xAt(page, '2026-11-01T06:57:00Z'), y, { steps: 12 })
    await page.mouse.up()
    await expectServerEntry(page, '2026-11-01T06:00:00Z', '2026-11-01T07:00:00Z', '2026-11-01')
    await expect(page.locator('[data-kind="entry"]')).toHaveAttribute('aria-label', /1:00 am CDT–1:00 am CST, 1 h/)
  })

  test('spring forward: a 23-hour day has no 2 am line', async ({ page }) => {
    await page.setViewportSize({ width: 1600, height: 900 })
    await openDay(page, '2026-03-08')
    await page.getByRole('radio', { name: '24 h' }).click()
    const labels = await page.locator('[data-hour]').allTextContents()
    expect(labels).toHaveLength(23)
    expect(labels).not.toContain('2 am')
    expect(labels.slice(0, 3)).toEqual(['12 am', '1 am', '3 am'])
  })
})

test.describe('browser in America/Los_Angeles with a fixed clock', () => {
  test.use({ timezoneId: 'America/Los_Angeles' })

  test('home opens today and the now-line sits at the day-zone time', async ({ page }) => {
    await page.clock.install({ time: new Date('2026-11-02T16:30:00Z') })
    await page.goto('/?scenario=sample:meeting-overlap#/')
    await expect(page).toHaveURL(/#\/day\/2026-11-02$/)
    const line = page.getByTestId('now-line')
    await expect(line).toHaveAttribute('title', 'Now 10:30 am')
    const box = (await line.boundingBox())!
    expect(Math.abs(box.x - (await xAt(page, '2026-11-02T16:30:00Z')))).toBeLessThan(3)

    // The line follows the clock.
    await page.clock.runFor(30 * 60_000)
    await expect(line).toHaveAttribute('title', 'Now 11:00 am')
  })
})
