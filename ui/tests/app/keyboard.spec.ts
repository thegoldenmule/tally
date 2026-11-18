// Keyboard model (PLAN.md §8.2): one tab stop per lane, arrows between blocks and lanes, Shift+Enter to
// grab, Enter to commit, Esc to cancel, S/M/D/Del/A/G/N, Cmd/Ctrl+Z, `?` help, announcements.
import { expect, test, type Page } from '@playwright/test'
import { announcements, entryBlocks, expectServerEntry, fixtureEntry, openDay, serverEntries } from './helpers'

test.beforeEach(async ({ page }) => {
  await openDay(page)
})

const focused = (page: Page) =>
  page.evaluate(() => {
    const el = document.activeElement as HTMLElement | null
    return { lane: el?.dataset.laneId, block: el?.dataset.blockId, label: el?.getAttribute('aria-label') }
  })

async function focusEntry(page: Page) {
  await fixtureEntry(page).focus()
  await expect(fixtureEntry(page)).toBeFocused()
}

test('each lane is one tab stop, in top-to-bottom order', async ({ page }) => {
  await page.locator('[data-kind="meeting"]').first().focus()
  const lanes = [(await focused(page)).lane]
  for (let i = 0; i < 3; i++) {
    await page.keyboard.press('Tab')
    lanes.push((await focused(page)).lane)
  }
  expect(lanes).toEqual(['calendar', 'project:/Users/me/src/acme-api', 'suggested', 'timesheet'])
  await page.keyboard.press('Shift+Tab')
  expect((await focused(page)).lane).toBe('suggested')
})

test('arrows move between blocks and lanes', async ({ page }) => {
  await page.locator('[data-block-id="proposal:p-1"]').focus()
  await page.keyboard.press('ArrowRight')
  expect((await focused(page)).block).toBe('proposal:p-2')
  await page.keyboard.press('ArrowUp')
  expect((await focused(page)).lane).toBe('project:/Users/me/src/acme-api')
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('ArrowDown')
  expect((await focused(page)).lane).toBe('timesheet')
  await page.keyboard.press('End')
  expect((await focused(page)).block).toMatch(/^gap:/)
})

test('Shift+Enter grabs; arrows move and resize; Enter commits', async ({ page }) => {
  await focusEntry(page)
  await page.keyboard.press('Shift+Enter')
  await expect.poll(() => announcements(page)).toContain('Grabbed')
  await page.keyboard.press('ArrowRight')
  await page.keyboard.press('ArrowRight')
  await page.keyboard.press('Shift+ArrowRight')
  await page.keyboard.press('Alt+ArrowLeft')
  await expect.poll(() => announcements(page)).toContain('1:15–2:45 pm')
  await page.keyboard.press('Enter')
  await expectServerEntry(page, '2026-11-02T19:15:00Z', '2026-11-02T20:45:00Z')
  await expect.poll(() => announcements(page)).toContain('Saved 1:15–2:45 pm')
  await expect(fixtureEntry(page)).toBeFocused()
})

test('Esc cancels a grab', async ({ page }) => {
  await focusEntry(page)
  await page.keyboard.press('Shift+Enter')
  await page.keyboard.press('ArrowLeft')
  await page.keyboard.press('Escape')
  await expect.poll(() => announcements(page)).toContain('Move cancelled')
  await expect(fixtureEntry(page)).toHaveAttribute('aria-label', /1:00–2:00 pm/)
  expect((await serverEntries(page))[0].version).toBe(1)
})

test('S splits, M merges, D duplicates, Del deletes, Cmd/Ctrl+Z undoes', async ({ page }) => {
  // The mock backend updates when it answers; the UI folds the reply into its cache (and announces
  // the result) a moment later. A key pressed in between acts on the stale cache (M finds only a
  // temporary id for the second half and sends nothing, D duplicates a pre-merge entry). So each
  // step waits for its announcement, which the UI makes only after the reply is in the cache.
  await focusEntry(page)
  await page.keyboard.press('s')
  await expect.poll(() => announcements(page)).toContain('Entry split.')
  await expectServerEntry(page, '2026-11-02T19:00:00Z', '2026-11-02T19:30:00Z')
  await expectServerEntry(page, '2026-11-02T19:30:00Z', '2026-11-02T20:00:00Z')
  await expect(entryBlocks(page)).toHaveCount(2)
  await entryBlocks(page).first().focus()
  await page.keyboard.press('m')
  await expect.poll(() => announcements(page)).toContain('Entries merged.')
  await expect.poll(async () => (await serverEntries(page)).length).toBe(1)
  await expectServerEntry(page, '2026-11-02T19:00:00Z', '2026-11-02T20:00:00Z')
  await fixtureEntry(page).focus()
  await page.keyboard.press('d')
  await expect.poll(() => announcements(page)).toContain('Entry created.')
  await expectServerEntry(page, '2026-11-02T20:00:00Z', '2026-11-02T21:00:00Z')
  await fixtureEntry(page).focus()
  await page.keyboard.press('Delete')
  await expect.poll(() => announcements(page)).toContain('Entry deleted.')
  await expect.poll(async () => (await serverEntries(page)).length).toBe(1)
  await page.keyboard.press('ControlOrMeta+z')
  await expect.poll(async () => (await serverEntries(page)).length).toBe(2)
})

test('S, M and D pressed before any reply arrives all reach the server, one undo step each', async ({ page }) => {
  // Every reply is held back, so M is pressed while the split is unconfirmed (the second half has
  // only a temporary id) and D while the merge is. Each command waits for the one before it and
  // acts on the ids its reply returned; none is dropped.
  await page.evaluate(() => (window.__tallyMock!.db.latencyMs = 400))
  const ranges = async () => (await serverEntries(page)).map((e) => `${e.start}/${e.end}`).sort()
  const whole = '2026-11-02T19:00:00Z/2026-11-02T20:00:00Z'
  const halves = ['2026-11-02T19:00:00Z/2026-11-02T19:30:00Z', '2026-11-02T19:30:00Z/2026-11-02T20:00:00Z']
  const copy = '2026-11-02T20:00:00Z/2026-11-02T21:00:00Z'
  await focusEntry(page)
  await page.keyboard.press('s')
  await page.keyboard.press('m')
  await page.keyboard.press('d')
  await expect.poll(ranges).toEqual([whole, copy])
  await expect.poll(() => announcements(page)).toContain('Entry created.')
  // Settled: no command is still queued behind the others.
  await expect(entryBlocks(page)).toHaveCount(2)
  expect(await ranges()).toEqual([whole, copy])

  await page.keyboard.press('ControlOrMeta+z') // the duplicate
  await expect.poll(ranges).toEqual([whole])
  await page.keyboard.press('ControlOrMeta+z') // the merge
  await expect.poll(ranges).toEqual(halves)
  await page.keyboard.press('ControlOrMeta+z') // the split
  await expect.poll(ranges).toEqual([whole])
  await expect(page.getByRole('button', { name: 'Undo' })).toBeDisabled()
  await page.keyboard.press('ControlOrMeta+Shift+z') // redo the split
  await expect.poll(ranges).toEqual(halves)
  await page.keyboard.press('ControlOrMeta+Shift+z') // redo the merge
  await expect.poll(ranges).toEqual([whole])
})

test('the new half’s popover survives the server id arriving and Escape focuses the confirmed half', async ({ page }) => {
  await page.evaluate(() => (window.__tallyMock!.db.latencyMs = 600))
  await focusEntry(page)
  await page.keyboard.press('s')
  await page.keyboard.press('ArrowRight') // to the new half, still under its temporary id
  expect((await focused(page)).block).toMatch(/^entry:tmp-/)
  await page.keyboard.press('Enter')
  const details = page.getByTestId('block-popover')
  await expect(details.getByTestId('entry-saving')).toHaveText('Still saving…')
  await expect(details.getByTestId('project-picker')).toBeDisabled()
  await expect.poll(() => announcements(page)).toContain('Entry split.')
  const second = (await serverEntries(page)).find((e) => e.start === '2026-11-02T19:30:00Z')!
  const block = page.locator(`[data-block-id="entry:${second.id}"]`)
  await expect(block).toHaveAttribute('data-selected')
  await expect(block).toHaveAttribute('aria-expanded', 'true')
  await expect(details.getByTestId('project-picker')).toBeEnabled()
  await expect(details.getByTestId('entry-saving')).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(block).toBeFocused()
  await page.keyboard.press('d') // the key reaches the confirmed half
  await expectServerEntry(page, '2026-11-02T20:00:00Z', '2026-11-02T20:30:00Z')
})

test('A accepts a suggestion, Del dismisses one, G snaps an entry', async ({ page }) => {
  await page.locator('[data-block-id="proposal:p-1"]').focus()
  await page.keyboard.press('a')
  await expectServerEntry(page, '2026-11-02T15:00:00Z', '2026-11-02T15:30:00Z')
  await page.locator('[data-block-id="proposal:p-3"]').focus()
  await page.keyboard.press('Delete')
  await expect(page.locator('[data-block-id="proposal:p-3"]')).toHaveCount(0)
  await expect.poll(() => page.evaluate(() => window.__tallyMock!.db.getDay('2026-11-02').proposals.map((p) => p.id))).not.toContain('p-3')

  // Make an off-grid entry with the WCAG 2.5.7 time inputs, then snap it with G.
  await focusEntry(page)
  await page.keyboard.press('Enter')
  const start = page.getByTestId('block-popover').getByLabel('Start', { exact: true })
  await start.fill('1:07p')
  await start.press('Enter')
  await expectServerEntry(page, '2026-11-02T19:07:00Z', '2026-11-02T20:00:00Z')
  await page.keyboard.press('Escape')
  await expect(fixtureEntry(page)).toBeFocused()
  await page.keyboard.press('g')
  await expectServerEntry(page, '2026-11-02T19:00:00Z', '2026-11-02T20:00:00Z')
})

test('N on the timesheet adds an entry and Shift+Space toggles selection', async ({ page }) => {
  await focusEntry(page)
  await page.keyboard.press('n')
  await expectServerEntry(page, '2026-11-02T20:00:00Z', '2026-11-02T20:15:00Z')
  await expect(page.getByTestId('block-popover').getByTestId('project-picker')).toBeFocused()
  await page.keyboard.press('Escape')
  await fixtureEntry(page).focus()
  await page.keyboard.press('Shift+Space')
  await expect(fixtureEntry(page)).toHaveAccessibleDescription(/^Selected\. Arrow keys/)
  await expect(fixtureEntry(page)).not.toHaveAttribute('aria-pressed')
  await expect(page.locator('[data-kind="entry"][data-selected]')).toHaveCount(2)
  await page.keyboard.press('Shift+Space')
  await expect(fixtureEntry(page)).toHaveAccessibleDescription(/^Arrow keys/)
})

test('? opens the shortcuts dialog', async ({ page }) => {
  await focusEntry(page)
  await page.keyboard.press('?')
  const dialog = page.getByRole('dialog', { name: 'Keyboard shortcuts' })
  await expect(dialog).toBeVisible()
  await expect(dialog).toContainText('Merge with the next entry')
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
})

test('Shift+F10 opens the context menu from the keyboard', async ({ page }) => {
  await focusEntry(page)
  await page.keyboard.press('Shift+F10')
  await expect(page.getByRole('menu')).toBeVisible()
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('Enter') // "Merge with next": there is none
  await expect.poll(() => announcements(page)).toContain('no later entry')
})
