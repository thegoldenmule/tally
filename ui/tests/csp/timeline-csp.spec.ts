// The production bundle (with mocks compiled in for this test only) under CSP default-src 'self':
// rendering, dragging, menus, dialogs, toasts and the theme toggle must not need inline scripts or
// styles (PLAN.md §8.4).
import { expect, test } from '@playwright/test'
import { fixtureEntry, openDay, xAt } from '../app/helpers'

test('the timeline works with no CSP violations', async ({ page }) => {
  await page.addInitScript(() => {
    const w = window as unknown as { __csp: string[] }
    w.__csp = []
    document.addEventListener('securitypolicyviolation', (e) => w.__csp.push(`${e.violatedDirective} ${e.blockedURI} ${e.sourceFile}:${e.lineNumber}`))
  })
  await openDay(page)
  await expect(page.locator('meta[http-equiv="Content-Security-Policy"]')).toHaveAttribute('content', "default-src 'self'")

  // Drag (inline style *properties* via CSSOM are allowed; style attributes and <style> are not).
  const entry = fixtureEntry(page)
  const box = (await entry.boundingBox())!
  const y = box.y + box.height / 2
  await page.mouse.move(box.x + box.width / 2, y)
  await page.mouse.down()
  await page.mouse.move(await xAt(page, '2026-11-02T20:33:00Z'), y, { steps: 10 })
  await page.mouse.up()
  await expect(entry).toHaveAttribute('aria-label', /2:00–3:00 pm/)

  // Block details, context menu, select popover, dialog, toast, theme.
  await entry.click()
  await expect(page.getByTestId('block-popover')).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(entry).toBeFocused()
  await entry.click({ button: 'right' })
  await expect(page.getByRole('menu')).toBeVisible()
  await page.keyboard.press('Escape')
  await page.getByTestId('grid-select').click()
  await page.getByRole('option', { name: '30 min grid' }).click()
  await entry.focus() // the select trigger keeps printable keys for typeahead
  await page.keyboard.press('?')
  await expect(page.getByRole('dialog', { name: 'Keyboard shortcuts' })).toBeVisible()
  await page.keyboard.press('Escape')
  await page.evaluate(() => window.__tallyMock!.db.bumpVersion('01M6F4DGR04RE2FNA6Z78Y6YCF'))
  await entry.focus()
  await page.keyboard.press('d')
  await page.keyboard.press('Delete')
  await expect(page.getByText(/changed in another window/)).toBeVisible()
  await page.getByRole('button', { name: /^Theme:/ }).click()

  const violations = await page.evaluate(() => (window as unknown as { __csp: string[] }).__csp)
  expect(violations).toEqual([])
})
