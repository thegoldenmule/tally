// The top bar and the Settings area (PLAN.md §8.1) against the MSW mock: the bar holds Day, Week,
// Live and the Settings gear; Settings has a side list of its sections; the sections' old
// top-level addresses land on the new ones without leaving a history entry behind.
import { expect, test } from '@playwright/test'
import { FIRST_LOAD_TIMEOUT, openDay } from './helpers'

const SECTIONS = ['Preferences', 'Projects', 'Rules', 'Sources', 'Integrations', 'System']

test('the top bar has Day, Week, Live and the Settings gear, and nothing else', async ({ page }) => {
  await openDay(page)
  const bar = page.getByRole('navigation', { name: 'Main' })
  await expect(bar.getByRole('link')).toHaveText(['Day', 'Week', 'Live', 'Settings'])
  await expect(bar.getByRole('link', { name: 'Settings' })).not.toHaveAttribute('aria-current', 'page')
})

test('the gear opens Settings on Preferences; the side list moves between sections', async ({ page }) => {
  await openDay(page)
  const gear = page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Settings' })
  await gear.click()
  await expect(page).toHaveURL(/#\/settings\/preferences$/)
  await expect(page.getByRole('heading', { level: 1, name: 'Preferences' })).toBeVisible()
  await expect(gear).toHaveAttribute('aria-current', 'page')

  const side = page.getByRole('navigation', { name: 'Settings' })
  // The dev server's build adds the playground.
  await expect(side.getByRole('link')).toHaveText([...SECTIONS, 'Playground'])
  await expect(side.getByRole('link', { name: 'Preferences' })).toHaveAttribute('aria-current', 'page')

  for (const name of SECTIONS.slice(1)) {
    await side.getByRole('link', { name }).click()
    await expect(page).toHaveURL(new RegExp(`#/settings/${name.toLowerCase()}$`))
    await expect(page.getByRole('heading', { level: 1, name })).toBeVisible()
    await expect(side.getByRole('link', { name })).toHaveAttribute('aria-current', 'page')
    await expect(side.locator('[aria-current="page"]')).toHaveCount(1)
    await expect(gear).toHaveAttribute('aria-current', 'page')
  }
})

for (const [from, name] of [
  ['settings', 'Preferences'],
  ['projects', 'Projects'],
  ['rules', 'Rules'],
  ['sources', 'Sources'],
  ['integrations', 'Integrations'],
  ['system', 'System'],
]) {
  test(`#/${from} lands on Settings, ${name}`, async ({ page }) => {
    await page.goto('/?scenario=sample:meeting-overlap#/live')
    await expect(page.getByRole('heading', { level: 1, name: 'Live' })).toBeVisible({ timeout: FIRST_LOAD_TIMEOUT })
    await page.goto(`/?scenario=sample:meeting-overlap#/${from}`)
    await expect(page).toHaveURL(new RegExp(`#/settings/${name.toLowerCase()}$`))
    await expect(page.getByRole('heading', { level: 1, name })).toBeVisible()
    await expect(page.getByRole('navigation', { name: 'Settings' }).getByRole('link', { name })).toHaveAttribute('aria-current', 'page')
    // Back goes to the page before, not through the old address (which would redirect again).
    await page.goBack()
    await expect(page).toHaveURL(/#\/live$/)
  })
}
