// Phase 5 time correctness (WP P5-time): the browser's zone is on the other side of the date line
// from the settings zone (America/Chicago in the fixtures). Everything the UI shows and computes
// must follow the settings zone: "today", the timeline axis, entry labels, the time inputs, the
// week view and the review badge.
import { expect, test } from '@playwright/test'
import { FIRST_LOAD_TIMEOUT, clickBlock, entryBlocks, expectServerEntry, fixtureEntry, openDay } from './helpers'

test.describe('browser in Pacific/Kiritimati (UTC+14), settings in America/Chicago', () => {
  test.use({ timezoneId: 'Pacific/Kiritimati' })

  test('today, the axis, labels, inputs and the review badge follow the settings zone', async ({ page }) => {
    // Monday 2026-11-02 17:45 in Chicago is already Tuesday 13:45 in Kiritimati; review_time 17:30.
    await page.clock.install({ time: new Date('2026-11-02T23:45:00Z') })
    await page.goto('/?scenario=sample:meeting-overlap#/')
    await expect(page).toHaveURL(/#\/day\/2026-11-02$/, { timeout: FIRST_LOAD_TIMEOUT })
    await expect(page.getByTestId('timeline')).toBeVisible({ timeout: FIRST_LOAD_TIMEOUT })
    await expect(page.getByTestId('day-today')).toHaveAttribute('href', /#\/day\/2026-11-02$/)

    // Axis: the 24-hour view starts at 12 am Chicago time (wide enough to label every hour).
    await page.setViewportSize({ width: 1600, height: 900 })
    await page.getByRole('radio', { name: '24 h' }).click()
    const labels = await page.locator('[data-hour]').allTextContents()
    expect(labels).toHaveLength(24)
    expect(labels.slice(0, 2)).toEqual(['12 am', '1 am'])

    // The fixture entry is 13:00–14:00 CST: its label and the typed time fields say so.
    await expect(fixtureEntry(page)).toHaveAttribute('aria-label', /1:00–2:00 pm/)
    await fixtureEntry(page).click({ position: { x: 4, y: 4 } })
    const panel = page.getByRole('complementary', { name: 'Selection' })
    await expect(panel.getByLabel('Start', { exact: true })).toHaveValue('1:00 pm')
    await expect(panel.getByLabel('End', { exact: true })).toHaveValue('2:00 pm')

    // 17:45 in Chicago is past review_time (in Kiritimati it would be 13:45, not yet).
    await expect(page.getByTestId('ready-badge')).toHaveText('Ready for review')
    await expect(page.getByRole('link', { name: 'Day, ready for review' })).toBeVisible()
  })

  test('the review badge appears soon after the machine wakes past review_time', async ({ page }) => {
    // 16:55 in Chicago; the laptop then sleeps until 17:40. Browser timers stop during sleep, so
    // only the wall clock moves (setSystemTime fires no timers); the badge must follow within a
    // minute of waking, not 35 minutes later.
    await page.clock.install({ time: new Date('2026-11-02T22:55:00Z') })
    await page.goto('/?scenario=sample:meeting-overlap#/day/2026-11-02')
    await expect(page.getByTestId('timeline')).toBeVisible({ timeout: FIRST_LOAD_TIMEOUT })
    await expect(page.getByTestId('ready-badge')).toHaveCount(0)
    await page.clock.setSystemTime(new Date('2026-11-02T23:40:00Z'))
    await page.clock.runFor(61_000)
    await expect(page.getByTestId('ready-badge')).toHaveText('Ready for review')
    await expect(page.getByRole('link', { name: 'Day, ready for review' })).toBeVisible()
  })

  test('the week view and "This week" use the settings zone at the week boundary', async ({ page }) => {
    // Sunday 2026-11-08 14:00 in Chicago (2026-W45) is Monday 10:00 (2026-W46) in Kiritimati.
    await page.clock.install({ time: new Date('2026-11-08T20:00:00Z') })
    await page.goto('/?scenario=sample:meeting-overlap#/week/2026-W46')
    await expect(page.getByTestId('week-title')).toBeVisible({ timeout: FIRST_LOAD_TIMEOUT })
    await expect(page.getByTestId('this-week')).toHaveAttribute('href', /#\/week\/2026-W45$/)
    await page.goto('/?scenario=sample:meeting-overlap#/week/2026-W99')
    await expect(page.getByRole('alert')).toContainText('such as 2026-W45', { timeout: FIRST_LOAD_TIMEOUT })
    await page.goto('/?scenario=sample:meeting-overlap#/day/not-a-date')
    await expect(page).toHaveURL(/#\/day\/2026-11-08$/, { timeout: FIRST_LOAD_TIMEOUT })
  })

  test('ISO week 53: 2026-W53 spans the year end and steps to 2027-W01', async ({ page }) => {
    await page.goto('/?scenario=sample:meeting-overlap#/week/2026-W53')
    await expect(page.getByTestId('week-title')).toContainText('Monday, 28 December 2026', { timeout: FIRST_LOAD_TIMEOUT })
    await expect(page.getByTestId('week-title')).toContainText('Sunday, 3 January 2027')
    await page.getByRole('link', { name: 'Next week' }).click()
    await expect(page).toHaveURL(/#\/week\/2027-W01$/)
    await expect(page.getByTestId('week-title')).toContainText('Monday, 4 January 2027')
  })
})

test.describe('keyboard moves across a DST jump (browser in Asia/Tokyo)', () => {
  test.use({ timezoneId: 'Asia/Tokyo' })

  test('one grid step from 1:30 CST lands on 3:00 CDT on the 23-hour day', async ({ page }) => {
    await openDay(page, '2026-03-08', 'dst-spring-forward') // 30-minute grid, one suggestion 1:30 CST – 3:30 CDT
    await clickBlock(page, 'proposal:p-677b0aacd77d3243b0299de2002b0a06')
    await page.keyboard.press('a')
    await expectServerEntry(page, '2026-03-08T07:30:00Z', '2026-03-08T08:30:00Z', '2026-03-08')
    const entry = entryBlocks(page).first()
    await expect(entry).toHaveAttribute('aria-label', /1:30–3:30 am/)
    await entry.click({ position: { x: 4, y: 4 } })
    await page.keyboard.press('Enter')
    await page.keyboard.press('ArrowRight') // 1:30 CST → 3:00 CDT: half an hour of real time
    await page.keyboard.press('Enter')
    await expectServerEntry(page, '2026-03-08T08:00:00Z', '2026-03-08T09:00:00Z', '2026-03-08')
    await expect(entry).toHaveAttribute('aria-label', /3:00–4:00 am/)
    await page.keyboard.press('Enter')
    await page.keyboard.press('ArrowLeft') // and back again
    await page.keyboard.press('Enter')
    await expectServerEntry(page, '2026-03-08T07:30:00Z', '2026-03-08T08:30:00Z', '2026-03-08')
  })
})
