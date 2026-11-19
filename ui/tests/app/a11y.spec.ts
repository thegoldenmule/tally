// Accessibility checks (PLAN.md §8.2, §16): labels, role descriptions, conflict signalling that is
// not colour alone, focus order, and the non-drag time inputs (WCAG 2.5.7).
import { expect, test } from '@playwright/test'
import { fixtureEntry, openDay } from './helpers'

test.beforeEach(async ({ page }) => {
  await openDay(page)
})

test('every block has a role description and a full label, and suggestions and entries display their client label', async ({ page }) => {
  await expect(fixtureEntry(page)).toHaveText('Acme Corp')
  const blocks = await page.locator('[data-block-id]').evaluateAll((els) =>
    els.map((el) => ({
      id: el.getAttribute('data-block-id'),
      role: el.getAttribute('role'),
      rd: el.getAttribute('aria-roledescription'),
      label: el.getAttribute('aria-label') ?? '',
      text: (el as HTMLElement).innerText,
    })),
  )
  expect(blocks.length).toBeGreaterThan(10)
  for (const b of blocks) {
    expect(b.role, b.id!).toBe('button')
    expect(b.rd, b.id!).toBeTruthy()
    expect(b.label.length, b.id!).toBeGreaterThan(5)
    if (b.id?.startsWith('proposal:')) {
      expect(b.text.length).toBeGreaterThan(0)
      expect(b.label.startsWith(`Suggested: ${b.text},`)).toBe(true)
    } else {
      expect(b.text, b.id!).toBe(b.id?.startsWith('entry:') ? 'Acme Corp' : '')
    }
  }
  await expect(fixtureEntry(page)).toHaveAttribute('aria-roledescription', 'time entry')
  await expect(fixtureEntry(page)).toHaveAttribute('aria-label', 'Acme API · Development, 1:00–2:00 pm, 1 h, billable, “Code review with the team”, Acme Corp')
  await expect(page.locator('[data-block-id="proposal:p-2"]')).toHaveAttribute('aria-label', /^Suggested: Internal, Internal meetings · Stand-ups, 9:30–10:00 am, low confidence, Team standup, has a conflict$/)
  // A span names no agent; its lane does ("Claude activity in acme-api").
  const span = page.locator('[data-kind="span"]').first()
  await expect(span).toHaveAttribute('aria-roledescription', 'activity')
  await expect(span).toHaveAttribute('aria-label', /^Activity in acme-api on feature\/ABC-123, /)
})

test('lanes are labelled groups', async ({ page }) => {
  for (const name of ['Calendar', 'Claude activity in acme-api', 'Suggested', 'Timesheet']) {
    await expect(page.getByRole('group', { name, exact: true })).toBeVisible()
  }
})

test('a mixed lane’s agent rows can be disclosed with the keyboard', async ({ page }) => {
  await openDay(page, '2026-11-03', 'sample:claude-codex-mixed-lane')
  const show = page.getByRole('button', { name: 'Show Claude and Codex rows for acme-web' })
  await expect(show).toHaveAttribute('aria-expanded', 'false')
  const labels = page.locator(`[id="${await show.getAttribute('aria-controls')}"]`)
  await expect(labels).toHaveCount(1)
  await expect(labels).toBeHidden()
  await page.evaluate(() => document.fonts.ready.then(() => undefined))
  const topOf = (testId: string) => page.getByTestId(testId).evaluate((el) => el.getBoundingClientRect().top + window.scrollY)
  const timelineHeight = () => page.getByTestId('timeline-area').evaluate((el) => el.getBoundingClientRect().height)
  const headerTop = await topOf('day-title')
  const summaryTop = await topOf('day-summary-panel')
  const collapsedHeight = await timelineHeight()
  await show.focus()
  await page.keyboard.press('Enter')

  const hide = page.getByRole('button', { name: 'Hide Claude and Codex rows for acme-web' })
  await expect(hide).toBeFocused()
  await expect(hide).toHaveAttribute('aria-expanded', 'true')
  await expect(labels.getByText('Claude', { exact: true })).toBeVisible()
  await expect(labels.getByText('Codex', { exact: true })).toBeVisible()
  const web = page.getByRole('group', { name: 'Claude and Codex activity in acme-web' })
  await expect(web.getByTestId('agent-bar')).toHaveCount(3)
  await expect(web.locator('[data-testid="agent-bar"][aria-hidden="true"]')).toHaveCount(3)
  const extraHeight = (await labels.boundingBox())!.height
  expect(await timelineHeight()).toBe(collapsedHeight + extraHeight)
  expect(await topOf('day-title')).toBe(headerTop)
  expect(await topOf('day-summary-panel')).toBe(summaryTop + extraHeight)

  await page.keyboard.press('Space')
  await expect(show).toHaveAttribute('aria-expanded', 'false')
  expect(await timelineHeight()).toBe(collapsedHeight)
  expect(await topOf('day-title')).toBe(headerTop)
  expect(await topOf('day-summary-panel')).toBe(summaryTop)

  await show.press('Enter')
  await expect(hide).toHaveAttribute('aria-expanded', 'true')
  await openDay(page, '2026-11-04', 'sample:claude-codex-mixed-lane')
  await expect(page.getByRole('region', { name: 'Timeline for 2026-11-04' })).toBeVisible()
  await openDay(page, '2026-11-03', 'sample:claude-codex-mixed-lane')
  await expect(show).toHaveAttribute('aria-expanded', 'false')
})

test('Suggested and Timesheet are set apart from the evidence lanes, and Suggested offers Accept all', async ({ page }) => {
  await expect(page.getByTestId('output-section-label')).toHaveText('Your day')
  for (const id of ['calendar', 'project:/Users/me/src/acme-api']) await expect(page.getByTestId(`lane-header-${id}`)).toHaveAttribute('data-section', 'evidence')
  for (const id of ['suggested', 'timesheet']) await expect(page.getByTestId(`lane-header-${id}`)).toHaveAttribute('data-section', 'output')
  // The lane is still named by its label alone, and the button is named out of context.
  await expect(page.getByRole('group', { name: 'Suggested', exact: true })).toBeVisible()
  const header = page.getByTestId('lane-header-suggested')
  const acceptAll = header.getByRole('button', { name: 'Accept all suggestions' })
  await expect(acceptAll).toBeEnabled()
  // Not a tab stop: the toolbar's Accept all suggestions covers keyboard users.
  await expect(acceptAll).toHaveAttribute('tabindex', '-1')
  await expect(header).toContainText('Suggested')
  // Each lane header is as tall as its track and starts at the same y, so the gap above Suggested lines up.
  for (const id of ['calendar', 'suggested', 'timesheet']) {
    const h = (await page.getByTestId(`lane-header-${id}`).boundingBox())!
    const t = (await page.locator(`[role=group][data-lane-id="${id}"]`).boundingBox())!
    expect(Math.abs(h.y - t.y), id).toBeLessThan(1)
    expect(Math.abs(h.height - t.height), id).toBeLessThan(1)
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
        if (el.closest('[data-testid^="lane-header-"]')) return `lane-header:${el.getAttribute('aria-label')}`
        if (el.closest('aside')) return 'panel'
        if (el.closest('nav[aria-label="Main"]')) return 'nav'
        return 'header'
      }),
    )
  }
  const firstLane = order.indexOf('lane:calendar')
  expect(order.indexOf('nav')).toBeLessThan(order.indexOf('header'))
  expect(order.indexOf('header')).toBeLessThan(firstLane)
  // The Suggested header's Accept all is not a tab stop (the toolbar has the same button).
  expect(order.filter((o) => o.startsWith('lane-header:'))).toEqual([])
  const lanes = order.filter((o) => o.startsWith('lane:'))
  expect(lanes.slice(0, 4)).toEqual(['lane:calendar', 'lane:project:/Users/me/src/acme-api', 'lane:suggested', 'lane:timesheet'])
})

test('the entry popover offers start and end inputs as the non-drag alternative', async ({ page }) => {
  await fixtureEntry(page).click()
  const details = page.getByTestId('block-popover')
  await expect(details.getByLabel('Start', { exact: true })).toHaveValue('1:00 pm')
  await expect(details.getByLabel('End', { exact: true })).toHaveValue('2:00 pm')
  const end = details.getByLabel('End', { exact: true })
  await expect(end).toHaveAttribute('placeholder', 'e.g. 9:30 am')
  await end.fill('12 pm')
  await end.press('Enter')
  await expect(details.getByText('The end must be after the start.')).toBeVisible()
  await expect(details.getByRole('list', { name: 'Evidence' })).toBeVisible()
  await expect(details.getByRole('button', { name: 'Remember this' })).toBeVisible()
})
