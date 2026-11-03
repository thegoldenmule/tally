// Accessibility checks (PLAN.md §8.2, §16): labels, role descriptions, conflict signalling that is
// not colour alone, focus order, and the non-drag time inputs (WCAG 2.5.7).
import { expect, test } from '@playwright/test'
import { fixtureEntry, openDay } from './helpers'

test.beforeEach(async ({ page }) => {
  await openDay(page)
})

test('every block has a role description and a full label', async ({ page }) => {
  const blocks = await page.locator('[data-block-id]').evaluateAll((els) =>
    els.map((el) => ({
      id: el.getAttribute('data-block-id'),
      role: el.getAttribute('role'),
      rd: el.getAttribute('aria-roledescription'),
      label: el.getAttribute('aria-label') ?? '',
    })),
  )
  expect(blocks.length).toBeGreaterThan(10)
  for (const b of blocks) {
    expect(b.role, b.id!).toBe('button')
    expect(b.rd, b.id!).toBeTruthy()
    expect(b.label.length, b.id!).toBeGreaterThan(5)
  }
  await expect(fixtureEntry(page)).toHaveAttribute('aria-roledescription', 'time entry')
  await expect(fixtureEntry(page)).toHaveAttribute('aria-label', 'Acme API · Development, 13:00–14:00, 1 h, billable, “Code review with the team”')
  await expect(page.locator('[data-block-id="proposal:p-2"]')).toHaveAttribute('aria-label', /^Suggested: Internal meetings · Stand-ups, 9:30–10:00, low confidence, Team standup, has a conflict$/)
})

test('lanes are labelled groups', async ({ page }) => {
  for (const name of ['Calendar', 'Claude: acme-api', 'Commits', 'Suggested', 'Timesheet']) {
    await expect(page.getByRole('group', { name, exact: true })).toBeVisible()
  }
})

test('conflicts use an outline, a hatch and an icon, never colour alone', async ({ page }) => {
  const c = page.locator('[data-block-id="proposal:p-2"]')
  await expect(c).toHaveAttribute('data-conflict', 'true')
  await expect(c.getByTestId('conflict-icon')).toBeVisible()
  await expect(c.locator('.tl-conflict-hatch')).toHaveCount(1)
  const outline = await c.evaluate((el) => getComputedStyle(el).outlineStyle)
  expect(outline).toBe('solid')
})

test('every button and link has an accessible name', async ({ page }) => {
  const unnamed = await page.locator('button, a[href], [role=button], [role=radio]').evaluateAll((els) =>
    els
      .filter((el) => {
        const name = (el.getAttribute('aria-label') ?? el.textContent ?? '').trim()
        const labelledby = el.getAttribute('aria-labelledby')
        return !name && !labelledby
      })
      .map((el) => el.outerHTML.slice(0, 120)),
  )
  expect(unnamed).toEqual([])
})

test('focus order: navigation, header controls, then the timeline lanes, then the panel', async ({ page }) => {
  await page.goto('/?scenario=sample:meeting-overlap#/day/2026-11-02')
  await expect(page.getByTestId('timeline')).toBeVisible()
  const order: string[] = []
  await page.locator('body').focus()
  for (let i = 0; i < 40; i++) {
    await page.keyboard.press('Tab')
    order.push(
      await page.evaluate(() => {
        const el = document.activeElement as HTMLElement
        if (el.dataset.laneId) return `lane:${el.dataset.laneId}`
        if (el.closest('aside')) return 'panel'
        if (el.closest('nav[aria-label="Main"]')) return 'nav'
        return 'header'
      }),
    )
  }
  const firstLane = order.indexOf('lane:calendar')
  expect(order.indexOf('nav')).toBeLessThan(order.indexOf('header'))
  expect(order.indexOf('header')).toBeLessThan(firstLane)
  const lanes = order.filter((o) => o.startsWith('lane:'))
  expect(lanes.slice(0, 5)).toEqual(['lane:calendar', 'lane:claude:d3bcb7a418f29e5d', 'lane:commits', 'lane:suggested', 'lane:timesheet'])
})

test('the selection panel offers start and end inputs as the non-drag alternative', async ({ page }) => {
  await fixtureEntry(page).click()
  const panel = page.getByRole('complementary', { name: 'Selection' })
  await expect(panel.getByLabel('Start', { exact: true })).toHaveValue('13:00')
  await expect(panel.getByLabel('End', { exact: true })).toHaveValue('14:00')
  const end = panel.getByLabel('End', { exact: true })
  await end.fill('12:00')
  await end.press('Enter')
  await expect(panel.getByText('The end must be after the start.')).toBeVisible()
  await expect(panel.getByRole('list', { name: 'Evidence' })).toBeVisible()
  await expect(panel.getByRole('button', { name: 'Remember this' })).toBeVisible()
})
