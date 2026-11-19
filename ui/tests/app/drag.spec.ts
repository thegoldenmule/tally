// Pointer editing (PLAN.md §8.2): move, resize, create, cross-lane drop, multi-select, marquee,
// context menu, undo/redo and the 409 path. Pointer-capture code needs `steps` (Appendix A.3).
import { expect, test } from '@playwright/test'
import { entryBlocks, expectServerEntry, fixtureEntry, laneY, openDay, serverEntries, tracks, xAt } from './helpers'

test.beforeEach(async ({ page }) => {
  await openDay(page)
})

test('dragTo moves an entry one hour, snapped to the grid', async ({ page }) => {
  const entry = fixtureEntry(page)
  const box = (await entry.boundingBox())!
  const tbox = (await tracks(page).boundingBox())!
  // Grab the middle (13:30) and drop at 14:33: the start snaps to the nearest quarter hour.
  const target = (await xAt(page, '2026-11-02T20:33:00Z')) - tbox.x
  await entry.dragTo(tracks(page), {
    steps: 20,
    sourcePosition: { x: box.width / 2, y: box.height / 2 },
    targetPosition: { x: target, y: (await laneY(page, 'timesheet')) - tbox.y },
  })
  await expectServerEntry(page, '2026-11-02T20:00:00Z', '2026-11-02T21:00:00Z')
  await expect(entry).toHaveAttribute('aria-label', /2:00–3:00 pm/)
})

test('mouse resize snaps to the grid, and Alt gives 1-minute precision', async ({ page }) => {
  const entry = fixtureEntry(page)
  const box = (await entry.boundingBox())!
  const y = box.y + box.height / 2
  // End edge: 14:00 → 14:37 snaps to 14:30.
  await page.mouse.move(box.x + box.width - 2, y)
  await page.mouse.down()
  await page.mouse.move(await xAt(page, '2026-11-02T20:37:00Z'), y, { steps: 10 })
  await expect(page.getByTestId('timeline')).toContainText('1:00–2:30 pm')
  await page.mouse.up()
  await expectServerEntry(page, '2026-11-02T19:00:00Z', '2026-11-02T20:30:00Z')

  // Start edge with Alt held: 13:00 → 12:47 exactly.
  const b2 = (await entry.boundingBox())!
  await page.mouse.move(b2.x + 2, y)
  await page.keyboard.down('Alt')
  await page.mouse.down()
  await page.mouse.move(await xAt(page, '2026-11-02T18:47:10Z'), y, { steps: 10 })
  await page.mouse.up()
  await page.keyboard.up('Alt')
  await expectServerEntry(page, '2026-11-02T18:47:00Z', '2026-11-02T20:30:00Z')
})

test('click-drag on the empty timesheet creates an entry and focuses the project picker', async ({ page }) => {
  // 4:05 → 4:50 pm, near 5 pm and the right edge: the drag must not scroll the day away.
  const y = await laneY(page, 'timesheet')
  await page.mouse.move(await xAt(page, '2026-11-02T22:05:00Z'), y)
  await page.mouse.down()
  await page.mouse.move(await xAt(page, '2026-11-02T22:50:00Z'), y, { steps: 8 })
  await expect(page.getByTestId('create-preview')).toHaveText('4:00–5:00 pm')
  await page.mouse.up()
  await expectServerEntry(page, '2026-11-02T22:00:00Z', '2026-11-02T23:00:00Z')
  await expect(page.getByTestId('block-popover').getByTestId('project-picker')).toBeFocused()
  await page.keyboard.press('Enter')
  await page.getByRole('option', { name: 'Acme Web' }).click()
  await expect.poll(async () => (await serverEntries(page)).find((e) => e.start === '2026-11-02T22:00:00Z')?.project_id).toBe('prj-acme-web')
})

test('resizing an entry to end at 5 pm, and holding there, does not scroll the day', async ({ page }) => {
  const entry = fixtureEntry(page)
  const box = (await entry.boundingBox())!
  const y = box.y + box.height / 2
  const scrollLeft = () => page.getByTestId('timeline-scroller').evaluate((el) => el.scrollLeft)
  const before = await scrollLeft()
  await page.mouse.move(box.x + box.width - 2, y)
  await page.mouse.down()
  await page.mouse.move(await xAt(page, '2026-11-02T23:00:00Z'), y, { steps: 10 })
  await page.waitForTimeout(600)
  await expect(page.getByTestId('timeline')).toContainText('1:00–5:00 pm')
  await page.mouse.up()
  await expectServerEntry(page, '2026-11-02T19:00:00Z', '2026-11-02T23:00:00Z')
  expect(await scrollLeft()).toBe(before)
})

test('dropping a meeting on the timesheet creates an entry with its mapped project', async ({ page }) => {
  const meeting = page.locator('[data-kind="meeting"][aria-label^="Meeting: Team standup,"]')
  const tbox = (await tracks(page).boundingBox())!
  const mbox = (await meeting.boundingBox())!
  await meeting.dragTo(tracks(page), {
    steps: 15,
    targetPosition: { x: mbox.x + mbox.width / 2 - tbox.x, y: (await laneY(page, 'timesheet')) - tbox.y },
  })
  await expect.poll(async () => (await serverEntries(page)).find((e) => e.start === '2026-11-02T15:30:00Z')?.project_id).toBe('prj-internal')
  await expect(page.getByTestId('block-popover').getByTestId('project-picker')).toBeFocused()
})

test('the same outside press closes the popover and drags another entry', async ({ page }) => {
  await page.locator('[data-block-id="proposal:p-1"]').focus()
  await page.keyboard.press('a')
  await expectServerEntry(page, '2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z')
  const entry = fixtureEntry(page)
  await entry.click()
  const dialog = page.getByTestId('block-popover')
  await expect(dialog).toBeVisible()
  const earlier = entryBlocks(page).and(page.locator('[aria-label*="9:00–9:30 am"]'))
  await expect(earlier).toBeVisible()
  const box = (await earlier.boundingBox())!
  const y = box.y + box.height / 2
  await page.mouse.move(box.x + box.width / 2, y)
  await page.mouse.down()
  await expect(dialog).toHaveCount(0)
  await page.mouse.move(await xAt(page, '2026-11-02T16:15:00Z'), y, { steps: 10 })
  await page.mouse.up()
  await expectServerEntry(page, '2026-11-02T16:00:00Z', '2026-11-02T16:30:00Z')
  await expect(dialog).toHaveCount(0)
})

test('dropping a suggestion on the timesheet accepts it', async ({ page }) => {
  const suggestion = page.locator('[data-block-id="proposal:p-1"]')
  const tbox = (await tracks(page).boundingBox())!
  const sbox = (await suggestion.boundingBox())!
  await suggestion.dragTo(tracks(page), {
    steps: 15,
    sourcePosition: { x: 6, y: sbox.height / 2 },
    targetPosition: { x: sbox.x + 6 - tbox.x, y: (await laneY(page, 'timesheet')) - tbox.y },
  })
  await expectServerEntry(page, '2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z')
  await expect(suggestion).toHaveCount(0)
})

test('shift-click selects several entries and arrow keys shift them all', async ({ page }) => {
  // Blocks carry no buttons: accept the suggestion from its context menu.
  await page.getByRole('button', { name: /^Suggested: Acme Corp,/ }).first().click({ button: 'right' })
  await page.getByRole('menuitem', { name: 'Accept suggestion' }).click()
  await expect(entryBlocks(page)).toHaveCount(2)
  await fixtureEntry(page).click()
  await entryBlocks(page).first().click({ modifiers: ['Shift'] })
  await expect(page.locator('[data-kind="entry"][data-selected]')).toHaveCount(2)
  await expect(page.getByTestId('block-popover')).toHaveCount(0)
  await page.keyboard.press('Enter')
  await expect(page.getByRole('dialog', { name: '2 selected' })).toBeVisible()
  await page.keyboard.press('Escape')
  await page.keyboard.press('ArrowRight')
  await expectServerEntry(page, '2026-11-02T15:15:00Z', '2026-11-02T15:45:00Z')
  await expectServerEntry(page, '2026-11-02T19:15:00Z', '2026-11-02T20:15:00Z')
})

test('a shift-drag marquee selects the blocks it covers', async ({ page }) => {
  const y = await laneY(page, 'suggested')
  await page.keyboard.down('Shift')
  await page.mouse.move(await xAt(page, '2026-11-02T14:50:00Z'), y - 10)
  await page.mouse.down()
  await page.mouse.move(await xAt(page, '2026-11-02T16:40:00Z'), (await laneY(page, 'timesheet')) + 10, { steps: 10 })
  await expect(page.getByTestId('marquee')).toBeVisible()
  await page.mouse.up()
  await page.keyboard.up('Shift')
  await expect(page.locator('[data-kind="proposal"][data-selected]')).toHaveCount(3)
})

test('context menu splits at the cursor, then undo and redo', async ({ page }) => {
  const entry = fixtureEntry(page)
  const box = (await entry.boundingBox())!
  await page.mouse.click(await xAt(page, '2026-11-02T19:20:00Z'), box.y + box.height / 2, { button: 'right' })
  await page.getByRole('menuitem', { name: 'Split at 1:15 pm' }).click()
  await expectServerEntry(page, '2026-11-02T19:00:00Z', '2026-11-02T19:15:00Z')
  await expectServerEntry(page, '2026-11-02T19:15:00Z', '2026-11-02T20:00:00Z')
  await entryBlocks(page).first().focus()
  await page.keyboard.press('ControlOrMeta+z')
  await expect.poll(async () => (await serverEntries(page)).length).toBe(1)
  await expectServerEntry(page, '2026-11-02T19:00:00Z', '2026-11-02T20:00:00Z')
  await page.keyboard.press('ControlOrMeta+Shift+z')
  await expect.poll(async () => (await serverEntries(page)).length).toBe(2)
})

test('a stale version (409) refetches the day and explains why', async ({ page }) => {
  await page.evaluate(() => window.__tallyMock!.db.bumpVersion('01M6F4DGR04RE2FNA6Z78Y6YCF'))
  const entry = fixtureEntry(page)
  const box = (await entry.boundingBox())!
  const y = box.y + box.height / 2
  await page.mouse.move(box.x + box.width / 2, y)
  await page.mouse.down()
  await page.mouse.move(await xAt(page, '2026-11-02T20:30:00Z'), y, { steps: 10 })
  await page.mouse.up()
  await expect(page.getByText(/changed in another window/)).toBeVisible()
  await expect(entry).toHaveAttribute('aria-label', /1:00–2:00 pm/)
  await expectServerEntry(page, '2026-11-02T19:00:00Z', '2026-11-02T20:00:00Z')
})
