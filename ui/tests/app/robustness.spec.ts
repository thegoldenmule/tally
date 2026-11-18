// Robustness of the editing layer: Esc mid-drag, clamping and clipping, undo/redo ordering,
// multi-delete as one undo step, and typed times at the edges of a DST day.
import { expect, test } from '@playwright/test'
import { announcements, clickBlock, entryBlocks, expectServerEntry, fixtureEntry, openDay, serverEntries, tracks, xAt } from './helpers'

test.describe('fixture day', () => {
  test.beforeEach(async ({ page }) => {
    await openDay(page)
  })

  test('Esc cancels a drag even when focus is outside the timeline, and releases the pointer', async ({ page }) => {
    await page.getByRole('button', { name: 'Keyboard shortcuts' }).focus()
    const entry = fixtureEntry(page)
    const box = (await entry.boundingBox())!
    const y = box.y + box.height / 2
    await page.mouse.move(box.x + box.width / 2, y)
    await page.mouse.down()
    await page.mouse.move(await xAt(page, '2026-11-02T21:30:00Z'), y, { steps: 10 })
    const readout = page.getByTestId('time-readout')
    await expect(readout).toHaveText('3:00–4:00 pm')
    await page.keyboard.press('Escape')
    await expect(readout).toHaveCount(0)
    await expect(entry).toHaveAttribute('aria-label', /1:00–2:00 pm/)
    await page.mouse.move(await xAt(page, '2026-11-02T22:30:00Z'), y, { steps: 5 })
    await page.mouse.up()
    await expect(readout).toHaveCount(0)
    await expect(entry).toHaveAttribute('aria-label', /1:00–2:00 pm/)
    expect((await serverEntries(page))[0]).toMatchObject({ start: '2026-11-02T19:00:00Z', version: 1 })
    expect(await tracks(page).evaluate((el) => el.hasPointerCapture(1))).toBe(false)
  })

  test('a typed time without am/pm keeps the am or pm of its field; retyping the same time saves nothing', async ({ page }) => {
    const details = page.getByTestId('block-popover')
    await clickBlock(page, 'entry:01M6F4DGR04RE2FNA6Z78Y6YCF')
    const start = details.getByLabel('Start', { exact: true })
    const end = details.getByLabel('End', { exact: true })
    await expect(start).toHaveValue('1:00 pm')

    // The same time spelled another way: no save, no undo step, no announcement.
    await start.fill('1 pm')
    await start.press('Enter')
    await expect(start).toHaveValue('1:00 pm')
    expect((await serverEntries(page))[0]).toMatchObject({ start: '2026-11-02T19:00:00Z', version: 1 })
    expect(await announcements(page)).not.toContain('Times set to')

    // 2:30 over 2:00 pm is 2:30 pm, not 2:30 am.
    await end.fill('2:30')
    await end.press('Enter')
    await expectServerEntry(page, '2026-11-02T19:00:00Z', '2026-11-02T20:30:00Z')
    await expect(details.getByLabel('End', { exact: true })).toHaveValue('2:30 pm')

    // Across noon, the reading nearer the time in the field wins: 11:45 over 1:00 pm is 11:45 am
    // (11:45 pm would also follow an 11 am start), and 11:30 over 12:00 pm is 11:30 am.
    const set = async (field: 'Start' | 'End', text: string, start: string, end: string) => {
      await details.getByLabel(field, { exact: true }).fill(text)
      await details.getByLabel(field, { exact: true }).press('Enter')
      await expectServerEntry(page, start, end)
    }
    await set('Start', '11am', '2026-11-02T17:00:00Z', '2026-11-02T20:30:00Z')
    await set('End', '1 pm', '2026-11-02T17:00:00Z', '2026-11-02T19:00:00Z')
    await set('End', '11:45', '2026-11-02T17:00:00Z', '2026-11-02T17:45:00Z')
    await set('End', '1 pm', '2026-11-02T17:00:00Z', '2026-11-02T19:00:00Z')
    await set('Start', '12 pm', '2026-11-02T18:00:00Z', '2026-11-02T19:00:00Z')
    await set('Start', '11:30', '2026-11-02T17:30:00Z', '2026-11-02T19:00:00Z')

    // On a morning entry (the 10:15–11:00 am suggestion, accepted), 2:30 is 2:30 am.
    await page.keyboard.press('Escape')
    await page.locator('[data-block-id="proposal:p-3"]').focus()
    await page.keyboard.press('a')
    await expectServerEntry(page, '2026-11-02T16:15:00Z', '2026-11-02T17:00:00Z')
    await page.locator('[data-kind="entry"][aria-label*="10:15–11:00 am"]').click({ position: { x: 4, y: 4 } })
    await expect(details.getByLabel('Start', { exact: true })).toHaveValue('10:15 am')
    await details.getByLabel('Start', { exact: true }).fill('2:30')
    await details.getByLabel('Start', { exact: true }).press('Enter')
    await expectServerEntry(page, '2026-11-02T08:30:00Z', '2026-11-02T17:00:00Z')
  })

  test('drags are clamped to the day and lanes clip at the window edge', async ({ page }) => {
    await page.getByRole('radio', { name: '24 h' }).click()
    const entry = fixtureEntry(page)
    const box = (await entry.boundingBox())!
    const tbox = (await tracks(page).boundingBox())!
    const y = box.y + box.height / 2
    await page.mouse.move(box.x + box.width / 2, y)
    await page.mouse.down()
    await page.mouse.move(tbox.x + tbox.width + 300, y, { steps: 15 })
    await page.mouse.up()
    await expectServerEntry(page, '2026-11-03T05:00:00Z', '2026-11-03T06:00:00Z')
    const after = (await entry.boundingBox())!
    expect(after.x + after.width).toBeLessThanOrEqual(tbox.x + tbox.width + 1)
    expect(await tracks(page).evaluate((el) => getComputedStyle(el).overflowX)).toBe('clip')
  })

  test('two quick Cmd/Ctrl+Z undo two edits in order, and redo replays them', async ({ page }) => {
    // Slow replies so each grab starts, and each undo is pressed, while earlier writes are in flight.
    await page.evaluate(() => (window.__tallyMock!.db.latencyMs = 300))
    await fixtureEntry(page).focus()
    await page.keyboard.press('Shift+Enter')
    await page.keyboard.press('ArrowRight')
    const firstWrite = page.waitForResponse((r) => r.request().method() !== 'GET' && new URL(r.url()).pathname.startsWith('/api/'))
    await page.keyboard.press('Enter')
    // Grab again while the first write is in flight, and drop only after it has returned: the
    // version seen at grab time predates our own write, which must not count as a conflict.
    await page.keyboard.press('Shift+Enter')
    await firstWrite
    await expectServerEntry(page, '2026-11-02T19:15:00Z', '2026-11-02T20:15:00Z')
    await page.keyboard.press('ArrowRight')
    await page.keyboard.press('Enter')
    await expectServerEntry(page, '2026-11-02T19:30:00Z', '2026-11-02T20:30:00Z')
    await page.keyboard.press('ControlOrMeta+z')
    await page.keyboard.press('ControlOrMeta+z')
    await expectServerEntry(page, '2026-11-02T19:00:00Z', '2026-11-02T20:00:00Z')
    await expect(page.getByRole('button', { name: 'Undo' })).toBeDisabled()
    await page.keyboard.press('ControlOrMeta+Shift+z')
    await expectServerEntry(page, '2026-11-02T19:15:00Z', '2026-11-02T20:15:00Z')
    await page.keyboard.press('ControlOrMeta+Shift+z')
    await expectServerEntry(page, '2026-11-02T19:30:00Z', '2026-11-02T20:30:00Z')
  })

  test('a multi-delete is one undo step', async ({ page }) => {
    await page.locator('[data-block-id="proposal:p-1"]').focus()
    await page.keyboard.press('a')
    await expect(entryBlocks(page)).toHaveCount(2)
    await fixtureEntry(page).click()
    await page.keyboard.press('Escape')
    await entryBlocks(page).first().click({ modifiers: ['Shift'] })
    await page.keyboard.press('Delete')
    await expect.poll(async () => (await serverEntries(page)).length).toBe(0)
    await page.keyboard.press('ControlOrMeta+z')
    await expect.poll(async () => (await serverEntries(page)).length).toBe(2)
  })
})

test.describe('typed times on DST days', () => {
  test('end of day (12 am) and the second 1:30 am of a fall-back day are reachable without dragging', async ({ page }) => {
    await openDay(page, '2026-11-01')
    await page.locator('[role=group][data-lane-id="timesheet"]').focus()
    await page.keyboard.press('n')
    await expectServerEntry(page, '2026-11-01T05:00:00Z', '2026-11-01T05:15:00Z', '2026-11-01')
    const details = page.getByTestId('block-popover')
    const end = details.getByLabel('End', { exact: true })
    await end.fill('12 am')
    await end.press('Enter')
    await expectServerEntry(page, '2026-11-01T05:00:00Z', '2026-11-02T06:00:00Z', '2026-11-01')
    await expect(details.getByLabel('End', { exact: true })).toHaveValue('12:00 am')

    const start = details.getByLabel('Start', { exact: true })
    await start.fill('1:30')
    await start.press('Enter')
    await expectServerEntry(page, '2026-11-01T06:30:00Z', '2026-11-02T06:00:00Z', '2026-11-01')
    await details.getByLabel('Start occurrence').selectOption({ label: 'CST' })
    await expectServerEntry(page, '2026-11-01T07:30:00Z', '2026-11-02T06:00:00Z', '2026-11-01')
    await expect(page.locator('[data-kind="entry"]')).toHaveAttribute('aria-label', /^No project, 1:30 am CST–12:00 am/)
    await expect(start).toHaveValue('1:30 am')
    await expect(details.getByLabel('Start occurrence')).toHaveValue('1')

    // 24-hour input still works: 24:00 is the end of the day too.
    await end.fill('23:00')
    await end.press('Enter')
    await expectServerEntry(page, '2026-11-01T07:30:00Z', '2026-11-02T05:00:00Z', '2026-11-01')
    await end.fill('24:00')
    await end.press('Enter')
    await expectServerEntry(page, '2026-11-01T07:30:00Z', '2026-11-02T06:00:00Z', '2026-11-01')

    // Over an end of day, a time without am/pm is read nearer midnight when it fits: 11:30 is
    // 11:30 pm; 12:30 can only be 12:30 pm (12:30 am is before the start).
    await end.fill('11:30')
    await end.press('Enter')
    await expectServerEntry(page, '2026-11-01T07:30:00Z', '2026-11-02T05:30:00Z', '2026-11-01')
    await expect(end).toHaveValue('11:30 pm')
    await end.fill('12 am')
    await end.press('Enter')
    await expectServerEntry(page, '2026-11-01T07:30:00Z', '2026-11-02T06:00:00Z', '2026-11-01')
    await end.fill('12:30')
    await end.press('Enter')
    await expectServerEntry(page, '2026-11-01T07:30:00Z', '2026-11-01T18:30:00Z', '2026-11-01')
    await expect(end).toHaveValue('12:30 pm')
  })

  test('a wall time skipped by spring forward is rejected', async ({ page }) => {
    await openDay(page, '2026-03-08')
    await page.locator('[role=group][data-lane-id="timesheet"]').focus()
    await page.keyboard.press('n')
    const start = page.getByTestId('block-popover').getByLabel('Start', { exact: true })
    await start.fill('2:30')
    await start.press('Enter')
    await expect(page.getByText('That time does not exist on this day')).toBeVisible()
  })
})
