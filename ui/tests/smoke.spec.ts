import { expect, test } from '@playwright/test'

test('daemon serves the embedded UI', async ({ page }) => {
  await page.goto('/')
  await expect(page).toHaveTitle('tally')
  await expect(page.getByRole('heading', { name: 'tally' })).toBeVisible()
})
